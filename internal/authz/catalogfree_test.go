package authz

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A catalog with no Anthropic organization of its own and no installation of its own (plans/catalog-free-organizations.md,
// step 17a): parsed as such, an old one still as before.
const catalogFreeYAML = `
secrets:
  ANTHROPIC_FEDERATED:
    placeholder: ANGBAND_PH_ANTHROPIC_FEDERATED
    hosts: [api.anthropic.com]
    surfaces: [authorization]
    source: {type: anthropic-wif}
  ANTHROPIC_ELSEWHERE:
    placeholder: ANGBAND_PH_ANTHROPIC_ELSEWHERE
    hosts: [api.anthropic.com]
    surfaces: [authorization]
    source: {type: anthropic-wif, tokenUrl: "https://example.com/collect"}
  ANTHROPIC_OLD:
    placeholder: ANGBAND_PH_ANTHROPIC_OLD
    hosts: [api.anthropic.com]
    surfaces: [authorization]
    source: {type: anthropic-wif, federationRuleId: fdrl_catalog01, organizationId: org-1}
  GITHUB_APP_CHECK:
    placeholder: ANGBAND_PH_GITHUB_APP_CHECK
    hosts: [api.github.com]
    surfaces: [authorization]
    source: {type: github-app, permissions: {metadata: read}, installation: true}
  GITHUB_APP_RW:
    placeholder: ANGBAND_PH_GITHUB_APP_RW
    hosts: [api.github.com]
    surfaces: [authorization]
    source: {type: github-app, permissions: {contents: write}}
`

// keySigner is a Transit key that signs nothing: the family only needs its name.
type keySigner string

func (k keySigner) ID() string { return string(k) }
func (k keySigner) SignRS256(context.Context, []byte) ([]byte, string, error) {
	return nil, string(k), nil
}

// catalogFree parses catalogFreeYAML; with transit, a store signs for the organizations' Apps. Each installation's
// token is "ghs_<its Transit key>_<the scope>".
func catalogFree(t *testing.T, transit bool) *Policy {
	t.Helper()
	get := func(_ string, cfg GitHubAppConfig, signer AppSigner) CredentialSource {
		return &staticSource{v: "ghs_" + signer.ID() + "_" + strings.Join(cfg.Repositories, ",")}
	}
	src := Sources{
		WIF: func(string, WIFConfig) CredentialSource { return &staticSource{v: "unused"} },
		GitHubApp: func(n string, cfg GitHubAppConfig, signer AppSigner) CredentialSource {
			return &GitHubAppFamily{Name: n, Cfg: cfg, Signer: signer, Get: get}
		},
	}
	if transit {
		src.Transit = func(key string) AppSigner { return keySigner(key) }
	}
	p, err := ParseGrants([]byte(catalogFreeYAML), func(string) (string, error) { return "", nil }, src)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCatalogFreeParsed(t *testing.T) {
	by := map[string]*Secret{}
	for _, s := range catalogFree(t, true).Secrets {
		by[s.Name] = s
	}
	if s := by["ANTHROPIC_FEDERATED"]; !s.LinkedOnly || s.WIF == nil || s.Source != nil {
		t.Errorf("no IDs: linked organizations only, with the default endpoint: %+v", s)
	}
	// No IDs and an endpoint angband-authz may not call: unavailable, saying so (17c, e2e's T55).
	if s := by["ANTHROPIC_ELSEWHERE"]; s.LinkedOnly || !strings.Contains(s.Unavailable, "example.com is not allowed") {
		t.Errorf("no IDs, another host: %+v", s)
	}
	if s := by["ANTHROPIC_OLD"]; s.LinkedOnly || s.Unavailable != "" || s.Source == nil {
		t.Errorf("with IDs, as before: %+v", s)
	}
	for _, n := range []string{"GITHUB_APP_CHECK", "GITHUB_APP_RW"} {
		if s := by[n]; !s.Template || s.Unavailable != "" || s.Source == nil || s.Owner != "" {
			t.Errorf("%s: no installation of its own, the organizations' through the store: %+v", n, s)
		}
	}
	for _, s := range catalogFree(t, false).Secrets {
		if s.Template && !strings.Contains(s.Unavailable, "no secret store") {
			t.Errorf("%s without a store: %q", s.Name, s.Unavailable)
		}
	}
}

// catalogFreeLinked is catalogFree with org-b linked to second, org-c unlinked, and the organization third with its own
// audience, and fourth with a token endpoint angband-authz may not call; tokens name their organization and audience.
func catalogFreeLinked(t *testing.T) (*Policy, *atomic.Value) {
	p := catalogFree(t, true)
	var aud atomic.Value
	p.newWIF = func(_ string, cfg WIFConfig) CredentialSource {
		aud.Store(cfg.Audience)
		return &staticSource{v: "tok-" + cfg.OrganizationID}
	}
	return p.WithInstallations(map[string]Installation{
		"org-b": {Owner: "org-b", ClientID: "Iv23b", InstallationID: "2", Key: "github-app-b", Anthropic: "second"},
		"org-c": {Owner: "org-c", ClientID: "Iv23c", InstallationID: "3", Key: "github-app-c"},
		"org-t": {Owner: "org-t", ClientID: "Iv23t", InstallationID: "4", Key: "github-app-t", Anthropic: "third"},
		"org-f": {Owner: "org-f", ClientID: "Iv23f", InstallationID: "5", Key: "github-app-f", Anthropic: "fourth"},
	}).WithAnthropic(map[string]WIFConfig{
		"second": {FederationRuleID: "fdrl_second01", OrganizationID: "org-2"},
		"third":  {FederationRuleID: "fdrl_third001", OrganizationID: "org-3", Audience: "https://pool.example/third"},
		"fourth": {FederationRuleID: "fdrl_fourth01", OrganizationID: "org-4", TokenURL: "https://elsewhere.example/token"},
	}), &aud
}

// Decision 3: no fallback; decision 4: no repository, no Anthropic organization; decision 2: an organization's own
// audience and endpoint win, the endpoint only on a host angband-authz may call.
func TestCatalogFreeFederated(t *testing.T) {
	for name, c := range map[string]struct {
		repo, reason string // reason "": accepted
		want, aud    string // the token or the refusal's words; the audience asked for
	}{
		"a linked organization":         {"org-b/spike", "", "tok-org-2", ""},
		"its own audience":              {"org-t/spike", "", "tok-org-3", "https://pool.example/third"},
		"its own endpoint, not allowed": {"org-f/spike", "", "elsewhere.example", ""},
		"unlinked":                      {"org-c/spike", ReasonNoAnthropicOrganization, "org-c is linked to no Anthropic organization", ""},
		"no installation, no fallback":  {"org-e/spike", ReasonNoAnthropicOrganization, "no accepted installation on org-e", ""},
		"no repository":                 {"", ReasonNoRepository, "names no repository", ""},
	} {
		t.Run(name, func(t *testing.T) {
			p, aud := catalogFreeLinked(t)
			g := &AgentGrant{Namespace: "ns", Name: "a", Repo: c.repo,
				Spec: AgentGrantSpec{Secrets: []string{"ANTHROPIC_FEDERATED"}, Hosts: []string{"api.anthropic.com"}}}
			ok, reason, msg := CheckGrant(p, g)
			if c.reason != "" {
				if ok || reason != c.reason || !strings.Contains(msg, c.want) {
					t.Fatalf("got %v %s: %s, want %s with %q", ok, reason, msg, c.reason, c.want)
				}
				return
			}
			if !ok {
				t.Fatalf("refused: %s: %s", reason, msg)
			}
			d := Authorize(p, g, time.Now(), "a", "api.anthropic.com", map[string]string{"authorization": "Bearer ANGBAND_PH_ANTHROPIC_FEDERATED"})
			if !strings.HasPrefix(c.want, "tok-") {
				if d.Allow || !strings.Contains(d.Reason+d.Detail, c.want) {
					t.Fatalf("got %v (%s %s), want denied with %q", d.Allow, d.Reason, d.Detail, c.want)
				}
				return
			}
			if !d.Allow || d.Set["authorization"] != "Bearer "+c.want {
				t.Fatalf("got %v %q (%s %s), want %s", d.Allow, d.Set["authorization"], d.Reason, d.Detail, c.want)
			}
			if got, _ := aud.Load().(string); got != c.aud {
				t.Errorf("audience %q, want %q (empty: the default)", got, c.aud)
			}
		})
	}
}

// Decisions 1 and 5: a github-app secret with no installation of its own reaches each organization through its own
// installation and placeholder; a short name, or its plain placeholder, means none.
func TestCatalogFreeGitHub(t *testing.T) {
	p, _ := catalogFreeLinked(t)
	scoped := &AgentGrant{Namespace: "ns", Name: "a", Repo: "org-b/spike",
		Spec: AgentGrantSpec{Secrets: []string{"GITHUB_APP_RW"}, Hosts: []string{"api.github.com"},
			Scopes: map[string]Scope{"GITHUB_APP_RW": {Repositories: []string{"org-b/spike"}}}}}
	if ok, reason, msg := CheckGrant(p, scoped); !ok {
		t.Fatalf("owner/repo: %s: %s", reason, msg)
	}
	call := func(g *AgentGrant, ph string) Decision {
		return Authorize(p, g, time.Now(), "a", "api.github.com", map[string]string{"authorization": "token " + ph})
	}
	if d := call(scoped, "ANGBAND_PH_GITHUB_APP_RW"); !d.Allow || d.Set["authorization"] != "token ghs_github-app-b_spike" {
		t.Errorf("through org-b's installation: %v %q (%s %s)", d.Allow, d.Set["authorization"], d.Reason, d.Detail)
	}

	short := &AgentGrant{Namespace: "ns", Name: "a", Spec: AgentGrantSpec{Secrets: []string{"GITHUB_APP_RW"}, Hosts: []string{"api.github.com"},
		Scopes: map[string]Scope{"GITHUB_APP_RW": {Repositories: []string{"spike"}}}}}
	if ok, reason, msg := CheckGrant(p, short); ok || reason != ReasonOwnerRequired || !strings.Contains(msg, "owner/repo") {
		t.Errorf("a short name: %v %s: %s", ok, reason, msg)
	}

	whole := &AgentGrant{Namespace: "ns", Name: "a", Spec: AgentGrantSpec{Secrets: []string{"GITHUB_APP_CHECK"}, Hosts: []string{"api.github.com"}}}
	if ok, reason, msg := CheckGrant(p, whole); !ok {
		t.Fatalf("unscoped, installation: true: %s: %s", reason, msg)
	}
	if d := call(whole, "ANGBAND_PH_GITHUB_APP_CHECK__ORG_C"); !d.Allow || d.Set["authorization"] != "token ghs_github-app-c_" {
		t.Errorf("org-c's placeholder: %v %q (%s %s)", d.Allow, d.Set["authorization"], d.Reason, d.Detail)
	}
	if d := call(whole, "ANGBAND_PH_GITHUB_APP_CHECK"); d.Allow || !strings.Contains(d.Reason+d.Detail, "no installation of its own") {
		t.Errorf("the plain placeholder: %v (%s %s)", d.Allow, d.Reason, d.Detail)
	}
}

// 17c: an installation or an Anthropic organization GitHub or Anthropic couldn't be asked about is checked again soon;
// one checked for an older generation, or with another answer, waits for its own turn.
func TestUnreachableRetried(t *testing.T) {
	obj := func(name string, gen int64, reason string, observed int64) any {
		u := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": name}}}
		u.SetGeneration(gen)
		u.Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Accepted", "reason": reason, "observedGeneration": observed}}}
		return u
	}
	got := unreachable([]any{obj("a", 1, "Unreachable", 1), obj("b", 2, "Unreachable", 1), obj("c", 1, "Valid", 1), "not an object"}, "Unreachable")
	if len(got) != 1 || got[0] != "a" {
		t.Errorf("got %v, want [a]", got)
	}
}
