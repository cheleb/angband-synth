package logsvc

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const (
	aliceNS = "angband-u-alice"
	bobNS   = "angband-u-bob"
)

// fakeLogs are two replicas' logs: decisions from both users' namespaces, and lines that aren't decisions.
type fakeLogs map[string]string

func (f fakeLogs) Pods(context.Context) ([]string, error) { return []string{"authz-a", "authz-b"}, nil }
func (f fakeLogs) Open(_ context.Context, pod string, _ time.Time, _ bool) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(f[pod])), nil
}

func decision(t time.Time, msg, ns, agent string) string {
	return `{"time":"` + t.Format(time.RFC3339Nano) + `","level":"INFO","msg":"` + msg + `","namespace":"` + ns + `","pod":"agent-` + agent + `-0","agent":"` + agent + `","host":"api.github.com","path":"/user"}`
}

// server: the tokens alice-token and bob-token; each may read pod logs in their own namespace only.
func server(t *testing.T) *Server {
	t.Helper()
	kc := fake.NewClientset()
	kc.PrependReactor("create", "tokenreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		tr := a.(k8stesting.CreateAction).GetObject().(*authnv1.TokenReview)
		if name, ok := strings.CutSuffix(tr.Spec.Token, "-token"); ok {
			tr.Status = authnv1.TokenReviewStatus{Authenticated: true, User: authnv1.UserInfo{Username: name, Groups: []string{"system:authenticated"}}}
		}
		return true, tr, nil
	})
	kc.PrependReactor("create", "subjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		sar := a.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		ra := sar.Spec.ResourceAttributes
		sar.Status.Allowed = ra.Verb == "get" && ra.Resource == "pods" && ra.Subresource == "log" && ra.Namespace == "angband-u-"+sar.Spec.User
		return true, sar, nil
	})
	t0 := time.Now().Add(-time.Minute)
	return &Server{KC: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Logs: fakeLogs{
		"authz-a": strings.Join([]string{decision(t0.Add(2*time.Second), "allow", aliceNS, "web"), decision(t0, "deny", bobNS, "web"),
			`{"time":"x","msg":"pod mapped","namespace":"` + aliceNS + `"}`, "not json"}, "\n"),
		"authz-b": strings.Join([]string{decision(t0.Add(time.Second), "deny", aliceNS, "api"), decision(t0.Add(3*time.Second), "allow", aliceNS, "web")}, "\n"),
	}}
}

func get(t *testing.T, s *Server, token, query string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, Path+"?"+query, nil)
	if token != "" {
		r.Header.Set(TokenHeader, token)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestDecisions(t *testing.T) {
	s := server(t)
	since := "since=" + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)

	// The control: Alice, her namespace: her three decisions, from both replicas, in time order; nothing of Bob's.
	code, body := get(t, s, "alice-token", "namespace="+aliceNS+"&"+since)
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if code != http.StatusOK || len(lines) != 3 || strings.Contains(body, bobNS) || strings.Contains(body, "pod mapped") {
		t.Fatalf("Alice, her namespace: %d %q", code, body)
	}
	if !strings.Contains(lines[0], `"agent":"api"`) || !strings.Contains(lines[2], `"msg":"allow"`) {
		t.Errorf("order: %q", lines)
	}
	if code, body := get(t, s, "alice-token", "namespace="+aliceNS+"&agent=web&"+since); code != http.StatusOK || strings.Count(body, "\n") != 2 || strings.Contains(body, `"agent":"api"`) {
		t.Errorf("Alice, one agent: %d %q", code, body)
	}
	if code, body := get(t, s, "bob-token", "namespace="+bobNS+"&"+since); code != http.StatusOK || strings.Count(body, "\n") != 1 || strings.Contains(body, aliceNS) {
		t.Errorf("Bob, his namespace: %d %q", code, body)
	}

	for name, c := range map[string]struct {
		token, query string
		code         int
		body         string
	}{
		"Alice asks about Bob's namespace": {"alice-token", "namespace=" + bobNS, http.StatusForbidden, "may not read pods' logs in " + bobNS},
		"not a token":                      {"forged", "namespace=" + aliceNS, http.StatusForbidden, "not a valid token"},
		"no token (a client certificate)":  {"", "namespace=" + aliceNS, http.StatusBadRequest, CodeNoToken},
		"no namespace":                     {"alice-token", "agent=web", http.StatusBadRequest, "namespace is required"},
	} {
		if code, body := get(t, s, c.token, c.query); code != c.code || !strings.Contains(body, c.body) || strings.Contains(body, `"msg":"allow"`) {
			t.Errorf("%s: %d %q", name, code, body)
		}
	}
}

func TestMatch(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		line, ns, agent string
		ok              bool
	}{
		"allow":              {decision(now, "allow", aliceNS, "web"), aliceNS, "", true},
		"deny, its agent":    {decision(now, "deny", aliceNS, "web"), aliceNS, "web", true},
		"another agent":      {decision(now, "deny", aliceNS, "web"), aliceNS, "api", false},
		"another namespace":  {decision(now, "allow", bobNS, "web"), aliceNS, "", false},
		"no namespace asked": {decision(now, "allow", aliceNS, "web"), "", "", false},
		"an older line":      {`{"time":"` + now.Format(time.RFC3339Nano) + `","msg":"allow","agent":"web"}`, aliceNS, "web", false},
		"not a decision":     {`{"time":"` + now.Format(time.RFC3339Nano) + `","msg":"pod mapped","namespace":"` + aliceNS + `"}`, aliceNS, "", false},
		"not json":           {"panic: x", aliceNS, "", false},
	} {
		if _, ok := Match(c.line, c.ns, c.agent); ok != c.ok {
			t.Errorf("%s: %v", name, ok)
		}
	}
}
