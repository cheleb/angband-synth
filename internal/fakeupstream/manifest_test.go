package fakeupstream

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/store"
)

// The manifest flow (step 14e): an owner's form makes the App and sends the browser back with a code, the code buys
// the App and its key once, installing gives an installation of the account's repositories, which the key's JWT
// reaches.
func TestManifestFlow(t *testing.T) {
	f := testFake(t, "")
	f.cfg.Accounts = map[string][]string{"org-c": {"angband-spike"}}
	web := func(method, path, auth string, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://github.com"+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if auth != "" {
			req.Header.Set("Authorization", "token "+auth)
		}
		w := httptest.NewRecorder()
		f.ServeHTTP(w, req)
		return w
	}
	manifest := url.Values{"manifest": {`{"name":"angband-org-c","url":"https://web.example","hook_attributes":{"url":"https://web.example","active":false},` +
		`"redirect_url":"https://web.example/organizations/callback","setup_url":"https://web.example/organizations/setup","default_permissions":{"contents":"write"}}`}}
	if w := web("POST", "/organizations/org-c/settings/apps/new?state=S1", "", manifest); w.Code != http.StatusUnauthorized {
		t.Errorf("not signed in: %d", w.Code)
	}
	if w := web("POST", "/organizations/org-z/settings/apps/new?state=S1", "ghp_fakepat", manifest); w.Code != http.StatusNotFound {
		t.Errorf("an account the fake doesn't have: %d", w.Code)
	}
	w := web("POST", "/organizations/org-c/settings/apps/new?state=S1", "ghp_fakepat", manifest)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || loc == nil || loc.Path != "/organizations/callback" || loc.Query().Get("state") != "S1" || loc.Query().Get("code") == "" {
		t.Fatalf("the App's creation: %d %s", w.Code, w.Header().Get("Location"))
	}
	code := loc.Query().Get("code")
	if w := web("POST", "/organizations/org-c/settings/apps/new", "ghp_fakepat", manifest); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("the same name again: %d", w.Code)
	}

	st, app := do(t, f, "POST", "https://api.github.com/app-manifests/"+code+"/conversions", "", nil)
	if st != http.StatusCreated || app["owner"].(map[string]any)["login"] != "org-c" || app["pem"] == "" {
		t.Fatalf("the conversion: %d %v", st, app)
	}
	if st, _ := do(t, f, "POST", "https://api.github.com/app-manifests/"+code+"/conversions", "", nil); st != http.StatusNotFound {
		t.Errorf("the code again: %d", st)
	}
	key, err := store.ParseRSAPrivateKey([]byte(app["pem"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	clientID := app["client_id"].(string)
	if st, _ := do(t, f, "GET", "https://api.github.com/app/installations/1", "Bearer "+appJWT(t, key, clientID, 5*time.Minute), nil); st != http.StatusNotFound {
		t.Errorf("not installed yet: %d", st)
	}

	w = web("GET", "/apps/"+app["slug"].(string)+"/installations/new?state=S2", "ghp_fakepat", nil)
	loc, _ = url.Parse(w.Header().Get("Location"))
	id := loc.Query().Get("installation_id")
	if w.Code != http.StatusFound || loc.Path != "/organizations/setup" || id == "" || loc.Query().Get("state") != "S2" {
		t.Fatalf("the install: %d %s", w.Code, w.Header().Get("Location"))
	}
	st, in := do(t, f, "GET", "https://api.github.com/app/installations/"+id, "Bearer "+appJWT(t, key, clientID, 5*time.Minute), nil)
	if st != http.StatusOK || in["account"].(map[string]any)["login"] != "org-c" {
		t.Fatalf("the installation as the App: %d %v", st, in)
	}
	if st, _ := do(t, f, "GET", "https://api.github.com/app/installations/"+id, "Bearer "+appJWT(t, appKey, "Iv1.fakeclient", 5*time.Minute), nil); st != http.StatusNotFound {
		t.Errorf("as another App: %d, want 404", st)
	}
	st, tok := do(t, f, "POST", "https://api.github.com/app/installations/"+id+"/access_tokens", "Bearer "+appJWT(t, key, clientID, 5*time.Minute), nil)
	if st != http.StatusCreated {
		t.Fatalf("a token: %d %v", st, tok)
	}
	if st, _ := do(t, f, "GET", "https://api.github.com/repos/org-c/angband-spike", "token "+tok["token"].(string), nil); st != http.StatusOK {
		t.Errorf("its repository: %d", st)
	}
	if st, _ := do(t, f, "GET", "https://api.github.com/repos/angband-e2e/repo-a", "token "+tok["token"].(string), nil); st != http.StatusNotFound {
		t.Errorf("another account's: %d, want 404", st)
	}
}
