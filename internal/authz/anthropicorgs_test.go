package authz

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// An Anthropic organization is checked with one exchange, at the catalog's token endpoint (step 16a).
func TestAnthropicOrgCheck(t *testing.T) {
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		got.Store(body)
		switch {
		case strings.HasPrefix(body["federation_rule_id"], "fdrl_down"):
			w.WriteHeader(http.StatusServiceUnavailable)
		case body["federation_rule_id"] != "fdrl_known0001" || body["organization_id"] != "org-2":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"assertion rejected"}}`)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "sk-ant-oat01-x", "token_type": "Bearer", "expires_in": 600})
		}
	}))
	t.Cleanup(srv.Close)
	var calls atomic.Int32
	var aud atomic.Value
	p := &Policy{Secrets: []*Secret{
		{Name: "GITHUB_TOKEN", Kind: "file"},
		{Name: "ANTHROPIC_FEDERATED", Kind: "anthropic-wif", WIF: &WIFConfig{FederationRuleID: "fdrl_catalog01", OrganizationID: "org-1",
			TokenURL: srv.URL, Audience: "https://api.anthropic.com"}},
	}}
	c := &AnthropicOrgChecker{Log: quiet(), Policy: func() *Policy { return p }, Mint: minter(&calls, &aud), Client: srv.Client(), Now: time.Now}
	spec := func(rule, org string) v1alpha1.AnthropicOrganizationSpec {
		return v1alpha1.AnthropicOrganizationSpec{FederationRuleID: rule, OrganizationID: org, WorkspaceID: "wrkspc_second01"}
	}
	for name, tc := range map[string]struct {
		spec v1alpha1.AnthropicOrganizationSpec
		want string
	}{
		"its rule trusts us":           {spec("fdrl_known0001", "org-2"), AnthropicOrgValid},
		"an unknown rule":              {spec("fdrl_other0001", "org-2"), AnthropicOrgRefused},
		"the rule of another org":      {spec("fdrl_known0001", "org-3"), AnthropicOrgRefused},
		"Anthropic down":               {spec("fdrl_down00001", "org-2"), AnthropicOrgUnreachable},
		"IDs that can't be the rule's": {spec("fdrl_x", "org-2"), AnthropicOrgRefused},
	} {
		ok, reason, msg := c.Check(context.Background(), tc.spec)
		if reason != tc.want || ok != (tc.want == AnthropicOrgValid) {
			t.Errorf("%s: %v %s (%s), want %s", name, ok, reason, msg, tc.want)
		}
	}
	// The exchange names the object's IDs, never the catalog's, with a fresh assertion for the catalog's audience.
	c.Check(context.Background(), spec("fdrl_known0001", "org-2"))
	if b := got.Load().(map[string]string); b["organization_id"] != "org-2" || b["workspace_id"] != "wrkspc_second01" || b["assertion"] == "" {
		t.Errorf("the exchange: %v", b)
	}
	if aud.Load() != "https://api.anthropic.com" {
		t.Errorf("audience: %v", aud.Load())
	}
	p = &Policy{Secrets: []*Secret{{Name: "GITHUB_TOKEN", Kind: "file"}}}
	if _, reason, _ := c.Check(context.Background(), spec("fdrl_known0001", "org-2")); reason != AnthropicOrgNoCatalog {
		t.Errorf("no anthropic-wif secret: %s", reason)
	}
}

// The endpoint is the catalog's anthropic-wif secret's, when it may be called, configured or not yet.
func TestWIFEndpoint(t *testing.T) {
	parse := func(yaml string) *Policy {
		t.Helper()
		p, err := ParseGrants([]byte(yaml), func(string) (string, error) { return "v", nil },
			Sources{WIF: func(string, WIFConfig) CredentialSource { return nil }})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := parse(`secrets:
  B_FEDERATED: {placeholder: ANGBAND_PH_B, hosts: [api.anthropic.com], surfaces: [authorization], source: {type: anthropic-wif, federationRuleId: __WIF_RULE_ID__, organizationId: __WIF_ORG_ID__}}
  A_FEDERATED: {placeholder: ANGBAND_PH_A, hosts: [api.anthropic.com], surfaces: [authorization], source: {type: anthropic-wif, federationRuleId: fdrl_e2etest0001, organizationId: o, audience: aud-a}}
`)
	if e, ok := p.WIFEndpoint(); !ok || e.Audience != "aud-a" || e.FederationRuleID != "" || e.OrganizationID != "" {
		t.Errorf("endpoint: %+v %v, want A_FEDERATED's audience and no IDs", e, ok)
	}
	p = parse(`secrets:
  X_FEDERATED: {placeholder: ANGBAND_PH_X, hosts: [api.anthropic.com], surfaces: [authorization], source: {type: anthropic-wif, federationRuleId: fdrl_e2etest0001, organizationId: o, tokenUrl: "https://elsewhere.example/token"}}
`)
	if _, ok := p.WIFEndpoint(); ok {
		t.Error("an endpoint angband-authz may not call")
	}
	// The check says why (17c, e2e's T55): the secret is there, its endpoint isn't one to call.
	c := &AnthropicOrgChecker{Log: quiet(), Policy: func() *Policy { return p }, Now: time.Now}
	if _, reason, msg := c.Check(context.Background(), v1alpha1.AnthropicOrganizationSpec{FederationRuleID: "fdrl_known0001", OrganizationID: "o"}); reason != AnthropicOrgNoCatalog ||
		!strings.Contains(msg, "X_FEDERATED: anthropic-wif: ") || !strings.Contains(msg, "elsewhere.example") {
		t.Errorf("an endpoint angband-authz may not call: %s %q", reason, msg)
	}
}
