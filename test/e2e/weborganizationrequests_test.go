//go:build e2e

package e2e

import (
	"encoding/json"
	"html"
	nethttp "net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// An organization its owner asks for on the web UI (plans/organization-requests.md, step C; T173). Bob, who owns org-f
// on the fake GitHub, asks for it; Alice accepts on the web UI; he makes the App and installs it from his own pages.
// T172 tries the same through the API alone.
func TestWebOrganizationRequests(t *testing.T) {
	c := apiConnect(t)
	apiUser(t, c, "e2e-alice", aliceID)
	apiUser(t, c, "e2e-bob", bobID)
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	aliceTok := c.token(t, "e2e-alice", aliceID)

	type organization struct {
		Owner      string  `json:"owner"`
		State      string  `json:"state"`
		InstallURL *string `json:"installUrl"`
	}
	type request struct {
		ID       string `json:"id"`
		Owner    string `json:"owner"`
		Verified bool   `json:"verified"`
		Refused  bool   `json:"refused"`
		Reason   string `json:"reason"`
	}
	type onboardings struct {
		Requests []request      `json:"requests"`
		Accepted []organization `json:"accepted"`
	}
	read := func(t *testing.T, b *browser, path string, into any) {
		t.Helper()
		if r := b.call(t, nethttp.MethodGet, path, ""); r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), into) != nil {
			t.Fatalf("%s: %s", path, r)
		}
	}
	mine := func(t *testing.T) (m onboardings) { t.Helper(); read(t, bob, "/api/onboardings", &m); return }
	waiting := func(t *testing.T, owner string) *request {
		t.Helper()
		var all []request
		read(t, alice, "/api/organization-requests", &all)
		for i := range all {
			if all[i].Owner == owner {
				return &all[i]
			}
		}
		return nil
	}
	const orgF, orgG = "org-f", "org-g"
	clean := func() {
		for _, r := range mine(t).Requests {
			bob.call(t, nethttp.MethodDelete, "/api/organization-requests/"+r.ID, "")
		}
		_ = c.call(t, "DELETE", "/users/"+bobID+"/organizations/"+orgF, aliceTok, nil)
		forgetOrganization(t, orgF)
	}
	clean()
	t.Cleanup(clean)

	// Bob asks, says yes on GitHub, and GitHub sends him back: where the web then sends him.
	ask := func(t *testing.T, owner string) string {
		t.Helper()
		r := bob.call(t, nethttp.MethodPost, "/api/organization-requests", `{"owner":"`+owner+`","message":"let me in"}`)
		var page struct {
			URL string `json:"url"`
		}
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &page) != nil {
			t.Fatalf("Bob asks for %s: %s", owner, r)
		}
		r = bob.call(t, nethttp.MethodGet, onGitHub(t, page.URL, "e2e-bob", "").RequestURI(), "")
		if r.code != nethttp.StatusFound {
			t.Fatalf("back from GitHub: %s", r)
		}
		return r.hdr.Get("Location")
	}

	t.Run("T173a asked for: GitHub's word is shown to the admin; refused, Bob reads why", func(t *testing.T) {
		if to := ask(t, orgG); to != "/onboardings" {
			t.Fatalf("sent to %s", to)
		}
		r := waiting(t, orgG)
		if r == nil || r.Verified {
			t.Fatalf("org-g, which GitHub says nothing of: %+v", r)
		}
		if got := bob.call(t, nethttp.MethodPost, "/api/organization-requests/"+r.ID+"/accept", ""); got.code != nethttp.StatusForbidden {
			t.Errorf("Bob accepts himself: %s, want 403", got)
		}
		if got := alice.call(t, nethttp.MethodPost, "/api/organization-requests/"+r.ID+"/refuse", `{"reason":"not this one"}`); got.code != nethttp.StatusOK {
			t.Fatalf("Alice refuses: %s", got)
		}
		if m := mine(t); len(m.Requests) != 1 || !m.Requests[0].Refused || m.Requests[0].Reason != "not this one" {
			t.Errorf("what Bob reads: %+v", m)
		}
	})

	t.Run("T173b accepted: Bob makes the App from his own page, installs it, and it's ready", func(t *testing.T) {
		ask(t, orgF)
		r := waiting(t, orgF)
		if r == nil || !r.Verified {
			t.Fatalf("org-f, which Bob owns: %+v", r)
		}
		if got := alice.call(t, nethttp.MethodPost, "/api/organization-requests/"+r.ID+"/accept", ""); got.code != nethttp.StatusOK {
			t.Fatalf("Alice accepts: %s", got)
		}
		if waiting(t, orgF) != nil {
			t.Error("accepted, and still waiting")
		}
		if got := bob.call(t, nethttp.MethodGet, "/api/session", ""); !strings.Contains(got.body, `"onboarding":["org-f"]`) {
			t.Errorf("Bob isn't reminded: %s", got)
		}

		back := webOrigin + "/onboardings/" + orgF
		name := "t173-" + strconv.FormatInt(time.Now().Unix(), 36) // the fake keeps the Apps it made for its lifetime
		page := bob.call(t, nethttp.MethodGet, "/onboard/"+orgF+"?from=onboardings&appName="+name, "")
		action := regexp.MustCompile(`<form action="([^"]*)"`).FindStringSubmatch(page.body)
		value := regexp.MustCompile(`name="manifest" value="([^"]*)"`).FindStringSubmatch(page.body)
		if page.code != nethttp.StatusOK || action == nil || value == nil {
			t.Fatalf("Bob's onboard page: %s", page)
		}
		to := asOwnerOnGitHub(t, "POST", html.UnescapeString(action[1]), url.Values{"manifest": {html.UnescapeString(value[1])}})
		if to.String() != back+"?"+to.RawQuery {
			t.Fatalf("GitHub sent the browser to %s", to)
		}
		if got := bob.call(t, nethttp.MethodGet, to.RequestURI(), ""); got.code != nethttp.StatusOK || !strings.Contains(got.body, "<script") {
			t.Errorf("the page GitHub sends back to: %s", got)
		}
		body, _ := json.Marshal(map[string]string{"code": to.Query().Get("code"), "state": to.Query().Get("state")})
		got := bob.call(t, nethttp.MethodPost, "/api/organizations/"+orgF+"/app", string(body))
		var o organization
		if got.code != nethttp.StatusOK || json.Unmarshal([]byte(got.body), &o) != nil || o.InstallURL == nil {
			t.Fatalf("Bob's App: %s", got)
		}
		id := asOwnerOnGitHub(t, "GET", *o.InstallURL+"?state=x", nil).Query().Get("installation_id")
		if got := bob.call(t, nethttp.MethodPut, "/api/organizations/"+orgF+"/installation", `{"installationId":"`+id+`"}`); got.code != nethttp.StatusOK {
			t.Fatalf("the installation: %s", got)
		}
		ready := func() bool { a := mine(t).Accepted; return len(a) == 1 && a[0].State == "ready" }
		if !eventually(30*time.Second, 500*time.Millisecond, ready) {
			t.Errorf("Bob's onboardings: %+v, want org-f ready", mine(t))
		}
	})
}
