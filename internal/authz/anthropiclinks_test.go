package authz

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// anthropicServer is a token endpoint whose token names the organization it was exchanged for.
func anthropicServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasPrefix(body["federation_rule_id"], "fdrl_down") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-" + body["organization_id"], "token_type": "Bearer", "expires_in": 600})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// linkedPolicy is a catalog whose installation is org-a's, with org-b linked to the Anthropic organization second,
// org-c linked to none, and org-d to one that isn't accepted.
func linkedPolicy(t *testing.T, catalogOwner string) *Policy {
	srv := anthropicServer(t)
	var calls atomic.Int32
	var aud atomic.Value
	mint := minter(&calls, &aud)
	wif := func(name string, cfg WIFConfig) CredentialSource {
		return NewWIFSource(name, cfg, mint, srv.Client(), quiet(), 0)
	}
	cat := WIFConfig{FederationRuleID: "fdrl_catalog01", OrganizationID: "org-1", TokenURL: srv.URL, Audience: "https://api.anthropic.com"}
	p := &Policy{newWIF: wif, Secrets: []*Secret{
		{Name: "ANTHROPIC_FEDERATED", Placeholder: "ANGBAND_PH_ANTHROPIC_FEDERATED", Kind: "anthropic-wif", Hosts: []string{"api.anthropic.com"},
			Surfaces: []string{"authorization"}, WIF: &cat, Source: wif("ANTHROPIC_FEDERATED", cat)},
		{Name: "GITHUB_APP_CHECK", Kind: "github-app", Installation: true, Owner: catalogOwner},
	}}
	return p.WithInstallations(map[string]Installation{
		"org-b": {Owner: "org-b", Anthropic: "second"},
		"org-c": {Owner: "org-c"},
		"org-d": {Owner: "Org-D", Anthropic: "gone"},
	}).WithAnthropic(map[string]WIFConfig{
		"second": {FederationRuleID: "fdrl_second01", OrganizationID: "org-2"},
	})
}

// A grant's federated tokens are its repository's organization's Anthropic organization (step 16b, decision 4).
func TestAnthropicOrganizationOfRepository(t *testing.T) {
	for name, c := range map[string]struct {
		catalogOwner, repo string
		want               string // the token, or the refusal's words
	}{
		"the catalog's organization":            {"org-a", "org-a/spike", "tok-org-1"},
		"the catalog's, as GitHub spells it":    {"org-a", "Org-A/spike", "tok-org-1"},
		"a linked organization":                 {"org-a", "org-b/spike", "tok-org-2"},
		"no repository: the catalog's":          {"org-a", "", "tok-org-1"},
		"unlinked":                              {"org-a", "org-c/spike", "org-c is linked to no Anthropic organization"},
		"linked to one that isn't accepted":     {"org-a", "org-d/spike", "Anthropic organization gone, which isn't accepted"},
		"no installation":                       {"org-a", "org-e/spike", "no accepted installation on org-e"},
		"a catalog naming no owner, as before":  {"", "org-e/spike", "tok-org-1"},
		"a catalog naming no owner, and a link": {"", "org-b/spike", "tok-org-2"},
	} {
		t.Run(name, func(t *testing.T) {
			p := linkedPolicy(t, c.catalogOwner)
			g := &AgentGrant{Namespace: "ns", Name: "a", Repo: c.repo,
				Spec: AgentGrantSpec{Secrets: []string{"ANTHROPIC_FEDERATED"}, Hosts: []string{"api.anthropic.com"}}}
			ok, reason, msg := CheckGrant(p, g)
			if !strings.HasPrefix(c.want, "tok-") {
				if ok || reason != ReasonNoAnthropicOrganization || !strings.Contains(msg, c.want) {
					t.Fatalf("got %v %s: %s, want NoAnthropicOrganization with %q", ok, reason, msg, c.want)
				}
				return
			}
			if !ok {
				t.Fatalf("refused: %s: %s", reason, msg)
			}
			d := Authorize(p, g, time.Now(), "a", "api.anthropic.com", map[string]string{"authorization": "Bearer ANGBAND_PH_ANTHROPIC_FEDERATED"})
			if !d.Allow || d.Set["authorization"] != "Bearer "+c.want {
				t.Fatalf("got %v %q (%s %s), want %s", d.Allow, d.Set["authorization"], d.Reason, d.Detail, c.want)
			}
		})
	}
}

// The store has the accepted organizations, for their current generation, IDs only.
func TestAnthropicOrgStore(t *testing.T) {
	obj := func(name string, gen, observed int64, status string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "angband.io/v1alpha1", "kind": "AnthropicOrganization",
			"metadata": map[string]any{"name": name, "generation": gen},
			"spec":     map[string]any{"organizationId": "org-2", "federationRuleId": "fdrl_second01"},
			"status": map[string]any{"conditions": []any{map[string]any{"type": "Accepted", "status": status, "reason": "x",
				"observedGeneration": observed, "lastTransitionTime": "2026-12-22T00:00:00Z"}}},
		}}
		return u
	}
	s := NewAnthropicOrgStore()
	if s.Upsert(obj("refused", 1, 1, "False")) || s.Upsert(obj("stale", 2, 1, "True")) {
		t.Error("a refused or stale one changed the accepted ones")
	}
	if !s.Upsert(obj("second", 1, 1, "True")) || s.Upsert(obj("second", 1, 1, "True")) {
		t.Error("accepted: a change once, then none")
	}
	if got := s.Accepted(); len(got) != 1 || got["second"] != (WIFConfig{FederationRuleID: "fdrl_second01", OrganizationID: "org-2"}) {
		t.Errorf("accepted: %v", got)
	}
	if !s.Upsert(obj("second", 2, 1, "True")) || len(s.Accepted()) != 0 {
		t.Error("a new generation, not checked yet: no longer accepted")
	}
	s.Upsert(obj("second", 2, 2, "True"))
	if !s.Delete("second") || s.Delete("second") {
		t.Error("delete: a change once")
	}
}

// Anthropic unreachable doesn't take an accepted organization away; a new generation is checked anew.
func TestAnthropicOrgUnreachableKeepsAccepted(t *testing.T) {
	srv := anthropicServer(t)
	cat := WIFConfig{FederationRuleID: "fdrl_catalog01", OrganizationID: "org-1", TokenURL: srv.URL}
	p := &Policy{Secrets: []*Secret{{Name: "ANTHROPIC_FEDERATED", Kind: "anthropic-wif", WIF: &cat}}}
	scheme := runtime.NewScheme()
	gvk := schema.GroupVersionKind{Group: "angband.io", Version: "v1alpha1", Kind: "AnthropicOrganization"}
	scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gvk.GroupVersion().WithKind("AnthropicOrganizationList"), &unstructured.UnstructuredList{})
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "AnthropicOrganization",
		"metadata": map[string]any{"name": "second", "generation": int64(1)},
		"spec":     map[string]any{"organizationId": "org-2", "federationRuleId": "fdrl_down0001"},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Accepted", "status": "True", "reason": "Valid",
			"message": "ok", "observedGeneration": int64(1), "lastTransitionTime": "2026-12-22T00:00:00Z"}}},
	}}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{v1alpha1.AnthropicOrganizationResource: "AnthropicOrganizationList"}, u)
	var calls atomic.Int32
	var aud atomic.Value
	c := &AnthropicOrgChecker{Dyn: dyn, Log: quiet(), Policy: func() *Policy { return p }, Mint: minter(&calls, &aud),
		Client: srv.Client(), Now: time.Now}
	get := func() map[string]any {
		got, err := dyn.Resource(v1alpha1.AnthropicOrganizationResource).Get(context.Background(), "second", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return acceptedCondition(got)
	}
	c.Sync(context.Background(), u)
	if cond := get(); cond["status"] != "True" {
		t.Fatalf("unreachable: %v, want still accepted", cond)
	}
	u2 := u.DeepCopy()
	u2.SetGeneration(2)
	c.Sync(context.Background(), u2)
	if cond := get(); cond["status"] != "False" || cond["reason"] != AnthropicOrgUnreachable {
		t.Fatalf("a new generation, unreachable: %v", cond)
	}
}
