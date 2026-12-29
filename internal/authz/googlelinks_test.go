package authz

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

const googlePH = "ANGBAND_PH_GOOGLE_FEDERATED"

// googlePolicy is a catalog as an operator writes it, with org-b linked to an accepted project, org-c to none, org-d to one
// that isn't accepted; org-a is the catalog's own installation. minted counts the exchanges; each token names its project.
func googlePolicy(t *testing.T, minted *atomic.Int32) *Policy {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		minted.Add(1)
		_ = r.ParseForm()
		number, _, _ := strings.Cut(strings.TrimPrefix(r.PostForm.Get("audience"), "//iam.googleapis.com/projects/"), "/")
		if number == "100000000009" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ya29." + number, "token_type": "Bearer", "expires_in": 3599})
	}))
	t.Cleanup(srv.Close)
	var calls atomic.Int32
	var aud atomic.Value
	made := map[string]CredentialSource{}
	p, err := ParseGrants([]byte(`secrets:
  GOOGLE_FEDERATED: {placeholder: `+googlePH+`, hosts: [aiplatform.googleapis.com], surfaces: [authorization], source: {type: google-wif}}
  ANTHROPIC_API_KEY: {placeholder: ANGBAND_PH_ANTHROPIC_API_KEY, hosts: [api.anthropic.com], surfaces: [x-api-key]}
`), func(string) (string, error) { return "v", nil }, Sources{Google: func(name string, cfg GoogleConfig) CredentialSource {
		k := name + cfg.audience()
		if made[k] == nil {
			made[k] = NewGoogleSource(name, cfg, minter(&calls, &aud), srv.Client(), quiet(), 0, srv.URL)
		}
		return made[k]
	}})
	if err != nil {
		t.Fatal(err)
	}
	p.Secrets = append(p.Secrets, &Secret{Name: "GITHUB_APP_CHECK", Kind: "github-app", Installation: true, Owner: "org-a"})
	return p.WithInstallations(map[string]Installation{
		"org-b": {Owner: "org-b", Google: "second"},
		"org-c": {Owner: "org-c", Anthropic: "second"},
		"org-d": {Owner: "Org-D", Google: "gone"},
		"org-f": {Owner: "org-f", Google: "third"},
		"org-g": {Owner: "org-g", Google: "down"},
	}).WithGoogle(map[string]GoogleConfig{
		"second": {ProjectNumber: "100000000002", Pool: "angband", Provider: "cluster"},
		"third":  {ProjectNumber: "100000000003", Pool: "angband", Provider: "cluster"},
		"down":   {ProjectNumber: "100000000009", Pool: "angband", Provider: "cluster"},
	})
}

func googleGrant(user, repo string, hosts ...string) *AgentGrant {
	if len(hosts) == 0 {
		hosts = []string{"aiplatform.googleapis.com", "oauth2.googleapis.com"}
	}
	g := &AgentGrant{Namespace: "ns", Name: "a", User: user, Repo: repo, Spec: AgentGrantSpec{Secrets: []string{"GOOGLE_FEDERATED"}, Hosts: hosts}}
	if user != "" { // an admin granted them the organization's access everywhere
		g.Federated = map[string]v1alpha1.FederatedAccess{}
		for _, o := range []string{"org-a", "org-b", "org-c", "org-d", "org-e", "org-f", "org-g"} {
			g.Federated[o] = v1alpha1.FederatedAccess{Agents: true, Runs: true}
		}
	}
	return g
}

var bearerPH = map[string]string{"authorization": "Bearer " + googlePH}

// The link protects the project (decision 11): no link, no Google access, whoever holds a grant; and a linked organization's
// token is its own project's.
func TestGoogleLinkProtectsAccess(t *testing.T) {
	for name, c := range map[string]struct {
		repo, reason, want string // want: the token, or the refusal's words
	}{
		"linked":                            {"org-b/spike", "", "ya29.100000000002"},
		"as GitHub spells it":               {"Org-B/spike", "", "ya29.100000000002"},
		"another, linked to another":        {"org-f/spike", "", "ya29.100000000003"},
		"unlinked, linked to Anthropic":     {"org-c/spike", ReasonNoGoogleCloudProject, "org-c is linked to no Google Cloud project"},
		"linked to one that isn't accepted": {"org-d/spike", ReasonNoGoogleCloudProject, "project gone, which isn't accepted"},
		"no installation":                   {"org-e/spike", ReasonNoGoogleCloudProject, "no accepted installation on org-e"},
		"the catalog's own installation":    {"org-a/spike", ReasonNoGoogleCloudProject, "the catalog's own installation"},
	} {
		for _, user := range []string{"alice", ""} { // granted by an admin, and the shared namespace's (not checked for one)
			var minted atomic.Int32
			p := googlePolicy(t, &minted)
			g := googleGrant(user, c.repo)
			ok, reason, msg := CheckGrant(p, g)
			d := Authorize(p, g, time.Now(), "a", "aiplatform.googleapis.com", bearerPH)
			if c.reason != "" {
				if ok || reason != c.reason || !strings.Contains(msg, c.want) {
					t.Errorf("%s (%q): %v %s: %s, want %s with %q", name, user, ok, reason, msg, c.reason, c.want)
				}
				a := Authorize(p, g, time.Now(), "a", "oauth2.googleapis.com", map[string]string{":method": "POST", ":path": "/token"})
				if d.Allow || a.Allow || a.Answer != "" || minted.Load() != 0 {
					t.Errorf("%s (%q): allowed %v, answered %q, %d tokens minted", name, user, d.Allow, a.Answer, minted.Load())
				}
				continue
			}
			if !ok || !d.Allow || d.Set["authorization"] != "Bearer "+c.want {
				t.Errorf("%s (%q): %v %s; %v %q, want %s", name, user, ok, msg, d.Allow, d.Set["authorization"], c.want)
			}
		}
	}
	var minted atomic.Int32
	p := googlePolicy(t, &minted)
	if ok, reason, _ := CheckGrant(p, googleGrant("", "")); ok || reason != ReasonNoRepository {
		t.Errorf("no repository: %v %s, want %s", ok, reason, ReasonNoRepository)
	}
	// The admin's grant is still needed, for agents and runs apart.
	g := googleGrant("bob", "org-b/spike")
	g.Federated = map[string]v1alpha1.FederatedAccess{"org-b": {Runs: true}}
	if ok, reason, _ := CheckGrant(p, g); ok || reason != ReasonFederatedNotGranted {
		t.Errorf("granted for runs, an agent's: %v %s, want %s", ok, reason, ReasonFederatedNotGranted)
	}
	g.CreatedBy = ControllerGrant
	if ok, reason, msg := CheckGrant(p, g); !ok {
		t.Errorf("granted for runs, a run's: %s %s", reason, msg)
	}
}

// One exchange serves an organization's calls, and a project Google fails on denies them without saying why to the agent.
func TestGoogleTokenCachedAndDenied(t *testing.T) {
	var minted atomic.Int32
	p := googlePolicy(t, &minted)
	for range 3 {
		if d := Authorize(p, googleGrant("alice", "org-b/spike"), time.Now(), "a", "aiplatform.googleapis.com", bearerPH); !d.Allow {
			t.Fatal(d.Reason, d.Detail)
		}
	}
	if n := minted.Load(); n != 1 {
		t.Errorf("%d exchanges for 3 calls, want 1", n)
	}
	d := Authorize(p, googleGrant("alice", "org-g/spike"), time.Now(), "a", "aiplatform.googleapis.com", bearerPH)
	if d.Allow || d.Code != DenyCredentialUnavailable || strings.Contains(d.Reason, "503") || !strings.Contains(d.Detail, "503") {
		t.Errorf("Google down: %+v", d)
	}
}

// agy's own token request (decision 8): answered with the placeholder for a grant holding the secret, refused otherwise.
func TestGoogleTokenAnswer(t *testing.T) {
	post := map[string]string{":method": "POST", ":path": "/token"}
	with := func(k, v string) map[string]string {
		return map[string]string{":method": post[":method"], ":path": post[":path"], k: v}
	}
	other := googleGrant("alice", "org-b/spike")
	other.Spec.Secrets = []string{"ANTHROPIC_API_KEY"}
	expired := googleGrant("alice", "org-b/spike")
	past := time.Now().Add(-time.Minute)
	expired.Spec.ExpiresAt = &past
	for name, c := range map[string]struct {
		g       *AgentGrant
		host    string
		headers map[string]string
		code    string // "": answered
	}{
		"granted":                      {googleGrant("alice", "org-b/spike"), "oauth2.googleapis.com", post, ""},
		"with a query":                 {googleGrant("alice", "org-b/spike"), "OAuth2.googleapis.com.", with(":path", "/token?alt=json"), ""},
		"without the secret":           {other, "oauth2.googleapis.com", post, DenyNotAnswered},
		"another path":                 {googleGrant("alice", "org-b/spike"), "oauth2.googleapis.com", with(":path", "/revoke"), DenyNotAnswered},
		"a GET":                        {googleGrant("alice", "org-b/spike"), "oauth2.googleapis.com", with(":method", "GET"), DenyNotAnswered},
		"a placeholder sent there":     {googleGrant("alice", "org-b/spike"), "oauth2.googleapis.com", with("authorization", "Bearer "+googlePH), DenySecretWrongHost},
		"a host that isn't in a grant": {googleGrant("alice", "org-b/spike", "aiplatform.googleapis.com"), "oauth2.googleapis.com", post, DenyHostNotAllowed},
		"an expired grant":             {expired, "oauth2.googleapis.com", post, DenyGrantExpired},
		"no grant":                     {nil, "oauth2.googleapis.com", post, DenyNoGrant},
	} {
		var minted atomic.Int32
		d := Authorize(googlePolicy(t, &minted), c.g, time.Now(), "a", c.host, c.headers)
		if d.Code != c.code || d.Allow != (c.code == "") || (d.Answer != "") != (c.code == "") {
			t.Errorf("%s: %+v, want %q", name, d, c.code)
		}
		if minted.Load() != 0 {
			t.Errorf("%s: a real token was minted", name)
		}
		if c.code != "" {
			continue
		}
		var out struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
			ExpiresIn   int    `json:"expires_in"`
		}
		if err := json.Unmarshal([]byte(d.Answer), &out); err != nil || out.AccessToken != googlePH || out.TokenType != "Bearer" || out.ExpiresIn <= 0 {
			t.Errorf("%s: %q (%v)", name, d.Answer, err)
		}
	}
}

// The store has the accepted projects, for their current generation.
func TestGoogleProjectStore(t *testing.T) {
	obj := func(name string, gen, observed int64, status, pool string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject",
			"metadata": map[string]any{"name": name, "generation": gen},
			"spec":     map[string]any{"projectId": "acme-gemini", "projectNumber": "100000000001", "pool": pool, "provider": "cluster"},
			"status": map[string]any{"conditions": []any{map[string]any{"type": "Accepted", "status": status, "reason": "x",
				"observedGeneration": observed, "lastTransitionTime": "2026-12-29T00:00:00Z"}}}}}
	}
	s := NewGoogleProjectStore()
	if s.Upsert(obj("refused", 1, 1, "False", "pool")) || s.Upsert(obj("stale", 2, 1, "True", "pool")) || len(s.Accepted()) != 0 {
		t.Error("a refused or stale one is accepted")
	}
	if !s.Upsert(obj("a", 1, 1, "True", "pool")) || s.Upsert(obj("a", 1, 1, "True", "pool")) || !s.Upsert(obj("a", 2, 2, "True", "other")) {
		t.Error("a change once, then none, then a changed spec's")
	}
	if got := s.Accepted()["a"]; got != (GoogleConfig{ProjectNumber: "100000000001", Pool: "other", Provider: "cluster"}) {
		t.Errorf("accepted: %+v", got)
	}
	if !s.Upsert(obj("a", 3, 2, "True", "other")) || len(s.Accepted()) != 0 {
		t.Error("changed and not checked yet: still accepted")
	}
}
