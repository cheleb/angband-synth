package authz

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// TestCheckNamespaces (7g decision 4): a pod's grant is looked up in its own namespace, and only in an agents'
// namespace. A pod in any other namespace, labelled as an agent with a valid grant beside it, is denied: who may
// label a namespace (a cluster admin) decides where agents are, not who may create pods and grants.
func TestCheckNamespaces(t *testing.T) {
	p, _, _ := scopedCatalog(t)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &server{identity: NewIdentity(quiet), grants: NewGrantStore(), namespaces: NewNamespaces(), log: quiet}
	s.policy.Store(p)
	s.namespaces.Upsert(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "angband-u-alice", Labels: map[string]string{AgentNamespaceLabel: "true"}}})
	s.namespaces.Upsert(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "elsewhere"}})
	for i, ns := range []string{"angband-u-alice", "angband-u-bob", "elsewhere"} {
		s.identity.Upsert(&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "a-0", Namespace: ns, UID: types.UID(ns), Labels: map[string]string{AgentLabel: "a"}},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0." + string(rune('1'+i))},
		})
	}
	// Grants named a: Alice's, and one in the unlabelled namespace. Bob's namespace (not labelled either) has none.
	g := grant("a", []string{"GITHUB_TOKEN"}, []string{"api.github.com"}, nil)
	g.Namespace = "angband-u-alice"
	s.grants.Upsert(g)
	other := *g
	other.Namespace = "elsewhere"
	s.grants.Upsert(&other)

	check := func(ip string) (bool, string) {
		req := &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
			Source: &authv3.AttributeContext_Peer{Address: &corev3.Address{Address: &corev3.Address_SocketAddress{
				SocketAddress: &corev3.SocketAddress{Address: ip}}}},
			Request: &authv3.AttributeContext_Request{Http: &authv3.AttributeContext_HttpRequest{
				Host: "api.github.com", Method: "GET", Path: "/user",
				Headers: map[string]string{"authorization": "token ANGBAND_PH_GITHUB_TOKEN"}}},
		}}
		r, err := s.Check(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if ok := r.GetOkResponse(); ok != nil {
			return true, ""
		}
		return false, r.GetDeniedResponse().GetBody()
	}
	if ok, why := check("10.0.0.1"); !ok {
		t.Errorf("the control, Alice's agent in her labelled namespace: denied, %s", why)
	}
	if ok, why := check("10.0.0.3"); ok || !strings.Contains(why, "unknown caller") {
		t.Errorf("a labelled pod with a grant, in an unlabelled namespace: %v %q", ok, why)
	}
	if ok, why := check("10.0.0.2"); ok {
		t.Errorf("a pod whose namespace isn't an agents' one: allowed (%s)", why)
	}
	// The label removed: Alice's namespace stops being trusted at once.
	s.namespaces.Delete("angband-u-alice")
	if ok, _ := check("10.0.0.1"); ok {
		t.Error("a namespace that lost its label: still trusted")
	}
}

// A new agent's first request comes just before its pod's Running event (#470's T136c): it waits for it, and passes.
func TestCheckBeforeThePodIsKnown(t *testing.T) {
	p, _, _ := scopedCatalog(t)
	synctest.Test(t, func(t *testing.T) {
		quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
		s := &server{identity: NewIdentity(quiet), grants: NewGrantStore(), namespaces: NewNamespaces(), log: quiet}
		s.policy.Store(p)
		s.namespaces.Upsert(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "angband-u-alice", Labels: map[string]string{AgentNamespaceLabel: "true"}}})
		g := grant("a", []string{"GITHUB_TOKEN"}, []string{"api.github.com"}, nil)
		g.Namespace = "angband-u-alice"
		s.grants.Upsert(g)
		go func() {
			time.Sleep(20 * time.Millisecond)
			s.identity.Upsert(&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "a-0", Namespace: "angband-u-alice", UID: "a", Labels: map[string]string{AgentLabel: "a"}},
				Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.1"},
			})
		}()
		r, err := s.Check(t.Context(), &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
			Source: &authv3.AttributeContext_Peer{Address: &corev3.Address{Address: &corev3.Address_SocketAddress{
				SocketAddress: &corev3.SocketAddress{Address: "10.0.0.1"}}}},
			Request: &authv3.AttributeContext_Request{Http: &authv3.AttributeContext_HttpRequest{
				Host: "api.github.com", Method: "GET", Path: "/user",
				Headers: map[string]string{"authorization": "token ANGBAND_PH_GITHUB_TOKEN"}}},
		}})
		if err != nil || r.GetOkResponse() == nil {
			t.Errorf("refused: %q (%v)", r.GetDeniedResponse().GetBody(), err)
		}
		time.Sleep(time.Second) // the event, even when the check didn't wait for it
	})
}
