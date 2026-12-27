package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

const testCatalog = `
secrets:
  GITHUB_APP_RW: {placeholder: ANGBAND_PH_GITHUB_APP_RW, hosts: [api.github.com], surfaces: [authorization],
    source: {type: github-app, clientId: x, installationId: "1", privateKey: K, permissions: {contents: write, pull_requests: write}}}
  GITHUB_APP_RO: {placeholder: ANGBAND_PH_GITHUB_APP_RO, hosts: [api.github.com], surfaces: [authorization],
    source: {type: github-app, clientId: x, installationId: "1", privateKey: K, permissions: {contents: read}}}
`

func TestNeeded(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	s, _ := testServer(t, nil, admin)
	s.Own = kc
	for _, c := range []struct {
		what    string
		catalog *Catalog
		scoped  []string
		want    string
	}{
		{"nothing scoped", nil, nil, "read"},
		{"no catalog to read", nil, []string{"GITHUB_APP_RO"}, "write"},
		{"a catalog not there", &Catalog{Namespace: "default", Name: "nowhere"}, []string{"GITHUB_APP_RO"}, "write"},
		{"read only", &Catalog{Namespace: "default", Name: "catalog"}, []string{"GITHUB_APP_RO"}, "read"},
		{"writes", &Catalog{Namespace: "default", Name: "catalog"}, []string{"GITHUB_APP_RO", "GITHUB_APP_RW"}, "write"},
		{"not in the catalog", &Catalog{Namespace: "default", Name: "catalog"}, []string{"GITHUB_APP_ELSE"}, "write"},
	} {
		if c.what == "read only" {
			must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "catalog"},
				Data: map[string]string{"grants.yaml": testCatalog}}, metav1.CreateOptions{}))
		}
		s.Catalog = c.catalog
		if got := s.needed(ctx, c.scoped); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
	}
	// Step 13c: a declared profile scopes its GitHub App secrets, which angband-authz refuses unscoped.
	s.Catalog = &Catalog{Namespace: "default", Name: "catalog"}
	sctx := context.WithValue(ctx, sessionKey{}, &session{})
	cfg := &agent.Config{Hosts: []string{"api.github.com"}}
	_, err := s.declaredProfile(sctx, cfg, &gen.ProfileDeclaration{Hosts: []string{"api.github.com"}, Secrets: &[]string{"GITHUB_APP_RO"}})
	if err == nil || !strings.Contains(err.Error(), "GITHUB_APP_RO is a GitHub App secret: scope it") {
		t.Errorf("an unscoped App secret: %v", err)
	}
}

// GitHub decides (decision 33, T142's unit half): a start and an extension ask GitHub for the caller's access to the
// repository, as much as the agent's repository-scoped secrets need. On GitHub, Alice (1001) writes Org/rw and reads
// Org/ro-only; Bob (1002) reads Org/rw and has no access to Org/ro-only.
func TestGitHubAccess(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn)
	must[*unstructured.Unstructured](t)(dyn.Resource(v1alpha1.ProfileResource).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "Profile", "metadata": map[string]any{"name": "repo-ro"},
		"spec": map[string]any{"secrets": []any{"GITHUB_APP_RO"}, "hosts": []any{"github.com", "api.github.com"}, "repoScoped": []any{"GITHUB_APP_RO"}},
	}}, metav1.CreateOptions{}))
	must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "catalog"},
		Data: map[string]string{"grants.yaml": testCatalog}}, metav1.CreateOptions{}))
	s, hs := testServer(t, newFakeGitHub(t), admin)
	s.Own, s.OwnDyn = kc, dyn
	s.Catalog = &Catalog{Namespace: "default", Name: "catalog"}
	gh := &appGitHub{repos: []string{"Org/rw", "Org/ro-only", "cheleb/angband-orca"}, perms: map[string]map[int64]string{
		"Org/rw":              {1001: "write", 1002: "read"},
		"Org/ro-only":         {1001: "read"},
		"cheleb/angband-orca": {1001: "read"},
	}}
	s.Repositories = &Repositories{GitHub: gh}
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)

	// What's refused says so, with GitHub's words; what passes fails later here (no gateway, no rights to write), never
	// on GitHub's account.
	type answer struct {
		status int
		p      gen.Problem
		detail string
	}
	ask := func(c call) answer {
		t.Helper()
		st, _, b := do(t, hs, c)
		var p gen.Problem
		_ = json.Unmarshal(b, &p)
		a := answer{status: st, p: p}
		if p.Detail != nil {
			a.detail = *p.Detail
		}
		return a
	}
	start := func(tok, repo, profile string) answer {
		body := `{"repository":"` + repo + `"`
		if profile != "" {
			body += `,"profile":"` + profile + `"`
		}
		return ask(call{method: "PUT", path: "/v1/agents/t142", token: tok, body: body + "}"})
	}
	// The check of one (plans/granted-organizations.md, step D) agrees with each start: the same refusal, or 200 when
	// GitHub isn't why the start fails.
	up := func(tok, repo, profile string) answer {
		t.Helper()
		a := start(tok, repo, profile)
		owner, name, _ := strings.Cut(repo, "/")
		q := "?use=agent"
		if profile != "" {
			q += "&profile=" + profile
		}
		c := ask(call{method: "GET", path: "/v1/owners/" + owner + "/repositories/" + name + "/access" + q, token: tok})
		if c.status != 200 && (c.status != a.status || c.p.Code != a.p.Code || c.detail != a.detail) ||
			c.status == 200 && (strings.Contains(a.detail, "GitHub") || strings.Contains(a.detail, "no profile")) {
			t.Errorf("%s with %q: checked %d %s, started %d %s", repo, profile, c.status, c.detail, a.status, a.detail)
		}
		return a
	}
	extend := func(tok string) answer {
		return ask(call{method: "POST", path: "/v1/agents/orca/extend", token: tok, body: `{"ttlSeconds":600}`})
	}
	passed := func(what string, a answer) {
		t.Helper()
		if strings.Contains(a.detail, "GitHub") {
			t.Errorf("%s: refused on GitHub's account: %d %s", what, a.status, a.detail)
		}
	}
	refused := func(what string, a answer, status int, code gen.ProblemCode, words string) {
		t.Helper()
		if a.status != status || a.p.Code != code || !strings.Contains(a.detail, words) {
			t.Errorf("%s: %d %s %s, want %d %s with %q", what, a.status, a.p.Code, a.detail, status, code, words)
		}
	}

	// The organizations an admin granted them (plans/granted-organizations.md, step C): without it, refused whatever
	// their access on GitHub, which isn't asked.
	organizations := func(id string, orgs ...string) {
		u, _ := s.Users.ByID(id)
		u.Organizations = orgs
		s.Users.Set(u)
	}
	organizations(aliceID)
	const noOrg = "an admin hasn't granted you "
	gh.vias = nil
	refused("Alice writes on GitHub, no grant", up(alice, "Org/rw", ""), 403, gen.Forbidden, noOrg+"Org: ask one (angband users organizations alice Org grant)")
	refused("Alice's agent, no grant", extend(alice), 403, gen.Forbidden, noOrg+"cheleb")
	organizations(aliceID, "another")
	refused("granted another", up(alice, "Org/rw", ""), 403, gen.Forbidden, noOrg)
	if len(gh.vias) != 0 {
		t.Errorf("GitHub asked %d times about an organization that isn't granted", len(gh.vias))
	}
	organizations(aliceID, "org", "cheleb", "alice")
	organizations(bobID, "org")

	refused("Bob reads, the default profile writes", up(bob, "org/rw", ""), 403, gen.Forbidden, "you have read access to Org/rw on GitHub; this agent needs write")
	passed("Bob reads, a read-only profile", up(bob, "org/rw", "repo-ro"))
	refused("Bob has no access", up(bob, "Org/ro-only", "repo-ro"), 403, gen.Forbidden, "you have no access to Org/ro-only")
	refused("another owner's repository of the same name", up(alice, "alice/rw", ""), 409, gen.Conflict, "has no access to alice/rw")
	passed("Alice writes", up(alice, "Org/rw", ""))
	refused("a name too long to declare, not for an agent", up(alice, "Org/"+strings.Repeat("x", 130), ""), 409, gen.Conflict, "has no access to")
	refused("an unknown profile", up(bob, "Org/ro-only", "nowhere"), 400, gen.Invalid, `no profile "nowhere"`)
	gh.err = errors.New("down")
	refused("GitHub down", up(alice, "Org/rw", ""), 503, gen.Unavailable, "couldn't be asked about Org/rw")
	gh.err = nil
	for q, want := range map[string]string{"?use=other": `use "other"`, "": ""} {
		refused("a check for "+q, ask(call{method: "GET", path: "/v1/owners/Org/repositories/rw/access" + q, token: alice}), 400, gen.Invalid, want)
	}
	if st, _, b := do(t, hs, call{method: "GET", path: "/v1/owners/org/repositories/RW/access?use=agent", token: alice}); st != 200 || !strings.Contains(string(b), `"Org/rw"`) {
		t.Errorf("as GitHub spells it: %d %s", st, b)
	}

	// An extension: what the grant's scopes need. Unscoped, read is enough; scoped to GITHUB_APP_RW, write.
	passed("an unscoped grant, Alice reads", extend(alice))
	must[*unstructured.Unstructured](t)(dyn.Resource(agent.GrantGVR).Namespace(agent.UserNamespace(aliceID)).Patch(ctx, "orca", types.MergePatchType,
		[]byte(`{"spec":{"scopes":{"GITHUB_APP_RW":{"repositories":["angband-orca"]}}}}`), metav1.PatchOptions{}))
	refused("Alice lost write", extend(alice), 403, gen.Forbidden, "needs write")
	gh.perms["cheleb/angband-orca"][1001] = "admin"
	passed("Alice is admin", extend(alice))

	// The organization's access (a choice marked byGrant) only with an admin's grant on the repository's
	// organization, for agents (step 15b): asked before anything is made, the owner as GitHub spells it.
	grant := func(id string, fed map[string]v1alpha1.FederatedAccess) {
		u, _ := s.Users.ByID(id)
		u.Federated = fed
		s.Users.Set(u)
	}
	const noGrant = "the organization's access, and an admin hasn't granted it to you"
	refused("Bob, no grant", up(bob, "org/rw", "repo-ro"), 403, gen.Forbidden, noGrant+" on Org for your agents")
	if a := ask(call{method: "PUT", path: "/v1/agents/t142", token: bob, body: `{"repository":"org/rw","profile":"repo-ro","credentials":{"anthropic":"personal"}}`}); strings.Contains(a.detail, noGrant) {
		t.Errorf("Bob, his subscription: %s", a.detail)
	}
	grant(bobID, map[string]v1alpha1.FederatedAccess{"org": {Runs: true}})
	refused("Bob, granted for runs only", up(bob, "org/rw", "repo-ro"), 403, gen.Forbidden, noGrant)
	grant(bobID, map[string]v1alpha1.FederatedAccess{"org": {Agents: true}})
	if a := up(bob, "org/rw", "repo-ro"); strings.Contains(a.detail, noGrant) {
		t.Errorf("Bob, granted for agents: %s", a.detail)
	}
	// An extension of an agent holding it: the grant still there.
	must[*unstructured.Unstructured](t)(dyn.Resource(agent.GrantGVR).Namespace(agent.UserNamespace(aliceID)).Patch(ctx, "orca", types.MergePatchType,
		[]byte(`{"spec":{"secrets":["GITHUB_APP_RW","ANTHROPIC_FEDERATED"]}}`), metav1.PatchOptions{}))
	refused("Alice's agent, no grant", extend(alice), 403, gen.Forbidden, noGrant+" on cheleb")
	grant(aliceID, map[string]v1alpha1.FederatedAccess{"cheleb": {Agents: true}})
	if a := extend(alice); a.status != 200 {
		t.Errorf("Alice's agent, granted: %d %s", a.status, a.detail)
	}

	gh.err = errors.New("GitHub is down")
	refused("GitHub can't be asked", up(alice, "Org/rw", ""), 503, gen.Unavailable, "GitHub couldn't be asked about Org/rw")
	gh.err = nil

	// Without GitHub to ask (repositories off), the catalog's ceilings are the limit, as before; and the admin's grant.
	s.Repositories = nil
	passed("not asked", up(bob, "Org/ro-only", ""))
	organizations(bobID)
	organizations(aliceID)
	refused("not asked, no grant", up(bob, "Org/ro-only", ""), 403, gen.Forbidden, noOrg+"Org")
	refused("not asked, no grant, an extension", extend(alice), 403, gen.Forbidden, noOrg+"cheleb")
}
