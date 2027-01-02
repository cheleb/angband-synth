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

// Phase 8, step 14e2: an organization onboarded from the web UI (T153). Alice opens `onboard/org-d`, whose form
// posts Angband's App manifest to (the fake) GitHub; GitHub sends her back to the web's `organizations/org-d`, whose
// page gives the code to the web, then to the installation, then back again with its ID. Removed at the end.
func TestWebOrganizations(t *testing.T) {
	c := apiConnect(t)
	apiUser(t, c, "e2e-alice", aliceID)
	apiUser(t, c, "e2e-bob", bobID)
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	const orgD = "org-d"
	forgetOrganization(t, orgD)
	t.Cleanup(func() { forgetOrganization(t, orgD) })

	type organization struct {
		Owner      string  `json:"owner"`
		Managed    bool    `json:"managed"`
		State      string  `json:"state"`
		InstallURL *string `json:"installUrl"`
	}
	find := func(t *testing.T) *organization {
		t.Helper()
		r := alice.call(t, nethttp.MethodGet, "/api/organizations", "")
		var all []organization
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &all) != nil {
			t.Fatalf("the organizations, as Alice: %s", r)
		}
		for i := range all {
			if all[i].Owner == orgD {
				return &all[i]
			}
		}
		return nil
	}
	back := webOrigin + "/organizations/" + orgD

	var formURL, manifest string
	t.Run("T153a the onboard page: a form to GitHub, with the manifest, for an admin only", func(t *testing.T) {
		if r := bob.call(t, nethttp.MethodGet, "/onboard/"+orgD, ""); r.code != nethttp.StatusForbidden || strings.Contains(r.body, "<form") {
			t.Errorf("Bob: %s, want 403 and no form", r)
		}
		if r := bob.call(t, nethttp.MethodGet, "/api/organizations", ""); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob lists: %s, want 403", r)
		}
		appName := "t153-" + strconv.FormatInt(time.Now().Unix(), 36) // the fake keeps the Apps it made for its lifetime
		r := alice.call(t, nethttp.MethodGet, "/onboard/"+orgD+"?appName="+appName, "")
		if r.code != nethttp.StatusOK {
			t.Fatalf("Alice: %s", r)
		}
		action := regexp.MustCompile(`<form action="([^"]*)"`).FindStringSubmatch(r.body)
		value := regexp.MustCompile(`name="manifest" value="([^"]*)"`).FindStringSubmatch(r.body)
		if action == nil || value == nil {
			t.Fatalf("no form in %s", r)
		}
		formURL, manifest = html.UnescapeString(action[1]), html.UnescapeString(value[1])
		u, err := url.Parse(formURL)
		if err != nil {
			t.Fatal(err)
		}
		if csp := r.hdr.Get("Content-Security-Policy"); !strings.Contains(csp, "form-action "+u.Scheme+"://"+u.Host+";") ||
			!strings.Contains(csp, "default-src 'none'") {
			t.Errorf("its policy: %q", csp)
		}
		var m struct {
			Name        string `json:"name"`
			RedirectURL string `json:"redirect_url"`
			SetupURL    string `json:"setup_url"`
		}
		if err := json.Unmarshal([]byte(manifest), &m); err != nil || m.Name != appName || m.RedirectURL != back || m.SetupURL != back {
			t.Errorf("the manifest: %s (%v)", manifest, err)
		}
	})
	if formURL == "" {
		t.FailNow()
	}

	var installURL string
	t.Run("T153b GitHub makes the App, and sends Alice back to the page, which gives the code to the web", func(t *testing.T) {
		to := asOwnerOnGitHub(t, "POST", formURL, url.Values{"manifest": {manifest}})
		if to.String() != back+"?"+to.RawQuery || to.Query().Get("code") == "" {
			t.Fatalf("GitHub sent the browser to %s", to)
		}
		if r := alice.call(t, nethttp.MethodGet, to.RequestURI(), ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, "<script") {
			t.Errorf("the page GitHub sends back to: %s", r)
		}
		body, _ := json.Marshal(map[string]string{"code": to.Query().Get("code"), "state": to.Query().Get("state")})
		if r := bob.call(t, nethttp.MethodPost, "/api/organizations/"+orgD+"/app", string(body)); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob with Alice's code: %s, want 403", r)
		}
		r := alice.call(t, nethttp.MethodPost, "/api/organizations/"+orgD+"/app", string(body))
		var o organization
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &o) != nil || o.State != "installing" || !o.Managed || o.InstallURL == nil {
			t.Fatalf("Alice: %s", r)
		}
		installURL = *o.InstallURL
	})
	if installURL == "" {
		t.FailNow()
	}

	t.Run("T153c installed: the page gives its ID, and the organization is ready", func(t *testing.T) {
		to := asOwnerOnGitHub(t, "GET", installURL+"?state=x", nil)
		id := to.Query().Get("installation_id")
		if to.Path != "/organizations/"+orgD || id == "" {
			t.Fatalf("GitHub sent the browser to %s", to)
		}
		if r := alice.call(t, nethttp.MethodPut, "/api/organizations/"+orgD+"/installation", `{"installationId":"`+id+`"}`); r.code != nethttp.StatusOK {
			t.Fatalf("the installation: %s", r)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool {
			o := find(t)
			return o != nil && o.State == "ready"
		}) {
			t.Errorf("org-d: %+v, want ready", find(t))
		}
		if got := E.installationAccepted(t, orgD); got != "True/Valid" {
			t.Errorf("org-d's installation: %q, want True/Valid", got)
		}
	})

	t.Run("T153d removed from the page: gone; one an operator applied isn't the page's to remove", func(t *testing.T) {
		if r := bob.call(t, nethttp.MethodDelete, "/api/organizations/"+orgD, ""); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob removes: %s, want 403", r)
		}
		// The first organization: an operator's object since step 17 (setup.sh), changed by hand only.
		if r := alice.call(t, nethttp.MethodDelete, "/api/organizations/angband-e2e", ""); r.code != nethttp.StatusConflict || !strings.Contains(r.body, "wasn't onboarded here") {
			t.Errorf("the operator's organization: %s, want 409", r)
		}
		if r := alice.call(t, nethttp.MethodDelete, "/api/organizations/"+orgD, ""); r.code != nethttp.StatusOK {
			t.Fatalf("Alice removes: %s", r)
		}
		if o := find(t); o != nil {
			t.Errorf("still listed: %+v", o)
		}
		for _, x := range []struct {
			who  string
			b    *browser
			want int
		}{{"Bob", bob, nethttp.StatusForbidden}, {"Alice", alice, nethttp.StatusOK}, {"Alice again", alice, nethttp.StatusNotFound}} {
			if r := x.b.call(t, nethttp.MethodDelete, "/api/organizations/"+orgD+"/key", ""); r.code != x.want {
				t.Errorf("%s deletes its App's key: %s, want %d", x.who, r, x.want)
			}
		}
	})
}
