package authz

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/fakeupstream"

	"github.com/cheleb/angband-synth/internal/agent"
)

// orgs is a catalog over the fake GitHub's two installations (plans/several-organizations.md, step 14a): the catalog's
// own on angband-e2e (its App's key in a file), and org-b's, an accepted GitHubInstallation whose key is in Transit.
type orgs struct {
	fake *fakeupstream.Fake
	p    *Policy
	http *http.Client
}

// serveFake is a client whose every request goes to the fake, as api.github.com.
func serveFake(f *fakeupstream.Fake) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		r.Host = r.URL.Host
		f.ServeHTTP(rec, r)
		return rec.Result(), nil
	})}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newOrgs(t *testing.T) *orgs {
	t.Helper()
	bKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	f := fakeupstream.New(fakeupstream.Config{PAT: "ghp_pat", AppClientID: "Iv1.first", AppPublicKey: &appKey(t).PublicKey,
		InstallationID: "42", Owner: "angband-e2e", Repos: []string{"repo-a", "repo-b"},
		Installations: []fakeupstream.Installation{{ID: "43", ClientID: "Iv1.orgb", PublicKey: &bKey.PublicKey, Owner: "org-b", Repos: []string{"repo-a"}}}})
	client := serveFake(f)
	get := func(name string, cfg GitHubAppConfig, signer AppSigner) CredentialSource {
		return NewGitHubAppSource(name, cfg, signer, client, quiet(), 0)
	}
	transit := func(key string) AppSigner {
		if key != "github-app-test_org-b" {
			t.Errorf("signed with %s", key)
		}
		return &LocalSigner{Key: bKey}
	}
	app := func(name string, perms map[string]string, installation bool, ceiling ...string) *Secret {
		cfg := GitHubAppConfig{ClientID: "Iv1.first", InstallationID: "42", Owner: "angband-e2e", Permissions: perms, Repositories: ceiling}
		return &Secret{Name: name, Placeholder: "ANGBAND_PH_" + name, Kind: "github-app", Hosts: []string{"api.github.com"},
			Surfaces: []string{"authorization"}, Scopable: true, Installation: installation, Owner: "angband-e2e", Ceiling: ceiling,
			Source: &GitHubAppFamily{Name: name, Cfg: cfg, Signer: &LocalSigner{Key: appKey(t)}, Get: get, Transit: transit}}
	}
	p := (&Policy{Secrets: []*Secret{
		app("GITHUB_APP_RW", map[string]string{"contents": "write"}, false),
		app("GITHUB_APP_CHECK", map[string]string{"metadata": "read"}, true),
		app("GITHUB_APP_RO", map[string]string{"contents": "read"}, false, "repo-a"),
	}}).WithInstallations(map[string]Installation{
		"org-b":       {Owner: "org-b", ClientID: "Iv1.orgb", InstallationID: "43", Key: "github-app-test_org-b"},
		"angband-e2e": {Owner: "angband-e2e", ClientID: "Iv1.x", InstallationID: "1", Key: "k"}, // the catalog's: left out
	})
	return &orgs{fake: f, p: p, http: client}
}

func (o *orgs) grant(secret string, repos ...string) *AgentGrant {
	g := &AgentGrant{Namespace: "ns", Name: "a", Spec: AgentGrantSpec{Secrets: []string{secret}, Hosts: []string{"api.github.com"}}}
	if len(repos) > 0 {
		g.Spec.Scopes = map[string]Scope{secret: {Repositories: repos}}
	}
	return g
}

// reads is what the token a placeholder became reads: each repository's status.
func (o *orgs) reads(t *testing.T, g *AgentGrant, placeholder string, repos ...string) (string, Decision) {
	t.Helper()
	d := Authorize(o.p, g, time.Now(), "a", "api.github.com", map[string]string{"authorization": "token " + placeholder})
	if !d.Allow {
		return "denied", d
	}
	var out []string
	for _, r := range repos {
		req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/"+r, nil)
		req.Header.Set("authorization", d.Set["authorization"])
		resp, err := o.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		out = append(out, http.StatusText(resp.StatusCode))
	}
	return strings.Join(out, " "), d
}

// A grant's scope picks the installation (decision 6): a short name is the catalog's, owner/repo that owner's; each
// token reads only its own organization's repository of the same name.
func TestOrganizationsScopes(t *testing.T) {
	o := newOrgs(t)
	both := []string{"angband-e2e/repo-a", "org-b/repo-a"}
	for name, c := range map[string]struct {
		scope       []string
		placeholder string
		want        string // what it reads of both, or the deny code
	}{
		"a short name: the catalog's":           {[]string{"repo-a"}, "ANGBAND_PH_GITHUB_APP_RW", "OK Not Found"},
		"the catalog's owner, named":            {[]string{"angband-e2e/repo-a"}, "ANGBAND_PH_GITHUB_APP_RW", "OK Not Found"},
		"another organization's":                {[]string{"org-b/repo-a"}, "ANGBAND_PH_GITHUB_APP_RW", "Not Found OK"},
		"another's, as GitHub spells it":        {[]string{"Org-B/repo-a"}, "ANGBAND_PH_GITHUB_APP_RW", "Not Found OK"},
		"its owner's placeholder":               {[]string{"org-b/repo-a"}, "ANGBAND_PH_GITHUB_APP_RW__ORG_B", "Not Found OK"},
		"an owner outside the scope":            {[]string{"repo-a"}, "ANGBAND_PH_GITHUB_APP_RW__ORG_B", DenyOwnerNotInScope},
		"an owner of no installation":           {[]string{"repo-a"}, "ANGBAND_PH_GITHUB_APP_RW__ORG_C", DenyOwnerNotInScope},
		"two owners, the plain placeholder":     {both, "ANGBAND_PH_GITHUB_APP_RW", DenyAmbiguousInstallation},
		"two owners, org-b's placeholder":       {both, "ANGBAND_PH_GITHUB_APP_RW__ORG_B", "Not Found OK"},
		"two owners, the catalog's placeholder": {both, "ANGBAND_PH_GITHUB_APP_RW__ANGBAND_E2E", "OK Not Found"},
		"another secret's owner placeholder":    {[]string{"org-b/repo-a"}, "ANGBAND_PH_GITHUB_APP_RO__ORG_B", DenySecretNotGranted},
	} {
		t.Run(name, func(t *testing.T) {
			g := o.grant("GITHUB_APP_RW", c.scope...)
			if ok, reason, msg := CheckGrant(o.p, g); !ok {
				t.Fatalf("not accepted: %s %s", reason, msg)
			}
			got, d := o.reads(t, g, c.placeholder, both...)
			if got == "denied" {
				got = d.Code
			}
			if got != c.want {
				t.Errorf("got %s (%s), want %s", got, d.Reason, c.want)
			}
		})
	}
}

// An unscoped installation: true secret (GITHUB_APP_CHECK): its plain placeholder is the catalog's installation, and
// each accepted organization's placeholder its whole installation.
func TestOrganizationsUnscoped(t *testing.T) {
	o := newOrgs(t)
	g := o.grant("GITHUB_APP_CHECK")
	list := func(placeholder string) string {
		d := Authorize(o.p, g, time.Now(), "a", "api.github.com", map[string]string{"authorization": "token " + placeholder})
		if !d.Allow {
			return d.Code
		}
		req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/installation/repositories", nil)
		req.Header.Set("authorization", d.Set["authorization"])
		resp, err := o.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if got := list("ANGBAND_PH_GITHUB_APP_CHECK"); !strings.Contains(got, "angband-e2e/repo-a") || strings.Contains(got, "org-b/") {
		t.Errorf("plain: %s", got)
	}
	if got := list("ANGBAND_PH_GITHUB_APP_CHECK__ORG_B"); !strings.Contains(got, "org-b/repo-a") || strings.Contains(got, "angband-e2e/") {
		t.Errorf("org-b's: %s", got)
	}
	if got := list("ANGBAND_PH_GITHUB_APP_CHECK__ORG_C"); got != DenyOwnerNotInScope {
		t.Errorf("org-c's: %s", got)
	}
}

// A grant naming an owner with no accepted installation isn't accepted; ceilings compare short and full names.
func TestOrganizationsGrantChecks(t *testing.T) {
	o := newOrgs(t)
	for name, c := range map[string]struct {
		g    *AgentGrant
		want string
	}{
		"an owner with no installation":       {o.grant("GITHUB_APP_RW", "org-c/repo-a"), ReasonUnknownInstallation},
		"the catalog's owner, in the ceiling": {o.grant("GITHUB_APP_RO", "angband-e2e/repo-a"), ReasonValid},
		"a short name, in the ceiling":        {o.grant("GITHUB_APP_RO", "repo-a"), ReasonValid},
		"another's, outside the ceiling":      {o.grant("GITHUB_APP_RO", "org-b/repo-a"), ReasonScopeNotAllowed},
		"no installation without the objects": {o.grant("GITHUB_APP_RW", "org-b/repo-a"), ReasonValid},
	} {
		p := o.p
		if name == "no installation without the objects" {
			p, c.want = (&Policy{Secrets: o.p.Secrets}).WithInstallations(nil), ReasonUnknownInstallation
		}
		if _, reason, msg := CheckGrant(p, c.g); reason != c.want {
			t.Errorf("%s: %s (%s), want %s", name, reason, msg, c.want)
		}
	}
}

// angband-authz accepts a GitHubInstallation only when GitHub, asked as its App, says the installation is its owner's
// (decision 3).
func TestInstallationCheck(t *testing.T) {
	o := newOrgs(t)
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	c := &InstallationChecker{Log: quiet(), Policy: func() *Policy { return o.p }, Client: o.http, Now: time.Now,
		Signer: func(key string) AppSigner {
			if key == "wrong" {
				return &LocalSigner{Key: otherKey}
			}
			return o.p.Secrets[0].Source.(*GitHubAppFamily).Transit(key)
		}}
	spec := func(owner, id, key string) v1alpha1.GitHubInstallationSpec {
		return v1alpha1.GitHubInstallationSpec{Owner: owner, ClientID: "Iv1.orgb", InstallationID: id,
			Signer: v1alpha1.InstallationSigner{Transit: v1alpha1.TransitKey{Key: key}}}
	}
	for name, c2 := range map[string]struct {
		spec v1alpha1.GitHubInstallationSpec
		want string
	}{
		"org-b's":                        {spec("org-b", "43", "github-app-test_org-b"), InstallationValid},
		"as GitHub spells it":            {spec("Org-B", "43", "github-app-test_org-b"), InstallationValid},
		"another account's installation": {spec("org-c", "43", "github-app-test_org-b"), InstallationWrongAccount},
		"not the App's installation":     {spec("org-b", "42", "github-app-test_org-b"), InstallationNotFound},
		"another App's key":              {spec("org-b", "43", "wrong"), InstallationUnauthorized},
		"the catalog's own":              {spec("angband-e2e", "43", "github-app-test_org-b"), InstallationDuplicate},
		"not installed yet":              {spec("org-b", "", "github-app-test_org-b"), InstallationNotInstalled},
		"no App yet":                     {v1alpha1.GitHubInstallationSpec{Owner: "org-b", Onboarder: "u"}, InstallationAwaitingApp},
	} {
		ok, reason, msg := c.Check(context.Background(), c2.spec)
		if reason != c2.want || ok != (c2.want == InstallationValid) {
			t.Errorf("%s: %v %s (%s), want %s", name, ok, reason, msg, c2.want)
		}
	}
	c.Signer = nil
	if _, reason, _ := c.Check(context.Background(), spec("org-b", "43", "k")); reason != InstallationNoSigner {
		t.Errorf("no store: %s", reason)
	}
}

// angband-api and the controller write an owner's placeholder with agent.OwnerPlaceholder: it must be this one's.
func TestOwnerPlaceholderAgrees(t *testing.T) {
	for _, owner := range []string{"org-b", "Org-A", "x", "a-b-c"} {
		if a, b := OwnerPlaceholder("ANGBAND_PH_GITHUB_APP_CHECK", owner), agent.OwnerPlaceholder("ANGBAND_PH_GITHUB_APP_CHECK", owner); a != b {
			t.Errorf("%s: angband-authz %s, agent %s", owner, a, b)
		}
	}
}
