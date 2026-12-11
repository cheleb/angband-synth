package fakeupstream

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/api"
)

// The device flow as angband-api runs it (its own GitHub client), against the fake: pending until the person
// approves, then a token that says who they are and opens nothing else; a denied login; an unknown client.
func TestDeviceFlow(t *testing.T) {
	f := New(Config{PAT: "ghp_fakepat", Owner: "angband-e2e", Repos: []string{"repo-a"}, OAuthClientID: "Iv1.oauth",
		Users: map[string]User{"ghp_alice": {Login: "e2e-alice", Permission: "write", ID: 1001}}})
	srv := httptest.NewServer(f)
	defer srv.Close()
	// Every name resolves to the fake (it routes by Host), over plain HTTP: the client is the API's own.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	g := &api.GitHubLogin{HTTP: &http.Client{Transport: tr, Timeout: 5 * time.Second}}
	gh := api.GitHub{ClientID: "Iv1.oauth", URL: "http://github.com", APIURL: "http://api.github.com"}
	ctx := context.Background()

	dc, err := g.Start(ctx, gh)
	if err != nil || dc.DeviceCode == "" || dc.UserCode == "" || dc.Interval < 5 {
		t.Fatalf("start: %+v %v", dc, err)
	}
	if p, err := g.Poll(ctx, gh, dc.DeviceCode); err != nil || !p.Pending {
		t.Fatalf("before approval: %+v %v", p, err)
	}
	approve := func(auth, code string, extra ...string) int {
		form := url.Values{"user_code": {code}}
		for i := 0; i+1 < len(extra); i += 2 {
			form.Set(extra[i], extra[i+1])
		}
		req := httptest.NewRequest(http.MethodPost, "https://github.com/login/device", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if auth != "" {
			req.Header.Set("Authorization", "token "+auth)
		}
		rec := httptest.NewRecorder()
		f.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := approve("", dc.UserCode); c != http.StatusUnauthorized {
		t.Fatalf("approval without signing in: %d", c)
	}
	if c := approve("ghp_alice", "ZZZZ-ZZZZ"); c != http.StatusNotFound {
		t.Fatalf("a wrong code: %d", c)
	}
	if c := approve("ghp_alice", strings.ToLower(dc.UserCode)); c != http.StatusOK {
		t.Fatalf("approval: %d", c)
	}
	p, err := g.Poll(ctx, gh, dc.DeviceCode)
	if err != nil || p.AccessToken == "" {
		t.Fatalf("after approval: %+v %v", p, err)
	}
	u, err := g.User(ctx, gh, p.AccessToken)
	if err != nil || u.ID != 1001 || u.Login != "e2e-alice" {
		t.Fatalf("user: %+v %v", u, err)
	}
	if p, err := g.Poll(ctx, gh, dc.DeviceCode); err == nil && p.AccessToken != "" {
		t.Fatal("a device code gave a second token")
	}
	// The person's token says who they are, and opens nothing: no repository, no git.
	if c, _ := do(t, f, http.MethodGet, "https://api.github.com/repos/angband-e2e/repo-a", "token "+p.AccessToken, nil); c != http.StatusForbidden {
		t.Fatalf("an OAuth token read a repository: %d", c)
	}
	if c, _ := do(t, f, http.MethodGet, "https://github.com/angband-e2e/repo-a.git/info/refs?service=git-upload-pack", "token "+p.AccessToken, nil); c == http.StatusOK {
		t.Fatal("an OAuth token reached git")
	}

	denied, err := g.Start(ctx, gh)
	if err != nil {
		t.Fatal(err)
	}
	if c := approve("ghp_alice", denied.UserCode, "action", "deny"); c != http.StatusOK {
		t.Fatalf("deny: %d", c)
	}
	if p, err := g.Poll(ctx, gh, denied.DeviceCode); err != nil || !p.Denied {
		t.Fatalf("denied: %+v %v", p, err)
	}
	if _, err := g.Start(ctx, api.GitHub{ClientID: "Iv1.other", URL: gh.URL, APIURL: gh.APIURL}); err == nil {
		t.Fatal("another OAuth app's client id was accepted")
	}
}
