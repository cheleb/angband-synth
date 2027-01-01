package fakeupstream

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/api"
	"github.com/cheleb/angband-synth/internal/api/gen"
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

// A browser's login, as angband-api runs it, against the fake: the page, the person's yes or no, and a code that works
// once, for its own verifier, the app's secret and its callback.
func TestWebFlow(t *testing.T) {
	const cb = "https://web.test/login/callback"
	f := New(Config{PAT: "ghp_fakepat", Owner: "angband-e2e", OAuthClientID: "Iv1.oauth", OAuthSecret: "s3cret", OAuthCallback: cb,
		Users: map[string]User{"ghp_alice": {Login: "e2e-alice", Permission: "write", ID: 1001}}})
	srv := httptest.NewServer(f)
	defer srv.Close()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	g := &api.GitHubLogin{HTTP: &http.Client{Transport: tr, Timeout: 5 * time.Second}}
	gh := api.GitHub{ClientID: "Iv1.oauth", URL: "http://github.com", APIURL: "http://api.github.com"}
	ctx := context.Background()
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	page := g.AuthorizeURL(gh, cb, "the-state", challenge, "")
	ask := func(method, u, auth, action string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, u, strings.NewReader(url.Values{"action": {action}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if auth != "" {
			req.Header.Set("Authorization", "token "+auth)
		}
		rec := httptest.NewRecorder()
		f.ServeHTTP(rec, req)
		return rec
	}
	back := func(action string) url.Values {
		t.Helper()
		rec := ask(http.MethodPost, page, "ghp_alice", action)
		u, err := url.Parse(rec.Header().Get("Location"))
		if rec.Code != http.StatusFound || err != nil || u.Scheme+"://"+u.Host+u.Path != cb || u.Query().Get("state") != "the-state" {
			t.Fatalf("back to the app: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		return u.Query()
	}
	if c := ask(http.MethodGet, page, "", "").Code; c != http.StatusOK {
		t.Errorf("the page: %d", c)
	}
	if c := ask(http.MethodPost, page, "", "").Code; c != http.StatusUnauthorized {
		t.Errorf("yes, without signing in: %d", c)
	}
	for what, u := range map[string]string{
		"another callback": g.AuthorizeURL(gh, "https://evil.test/", "s", challenge, ""),
		"no PKCE":          g.AuthorizeURL(gh, cb, "s", "", ""),
		"no state":         g.AuthorizeURL(gh, cb, "", challenge, ""),
		"another app":      g.AuthorizeURL(api.GitHub{ClientID: "Iv1.other", URL: gh.URL}, cb, "s", challenge, ""),
	} {
		if rec := ask(http.MethodPost, u, "ghp_alice", ""); rec.Code < 400 || rec.Header().Get("Location") != "" {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Header().Get("Location"))
		}
	}
	if q := back("deny"); q.Get("error") != "access_denied" || q.Get("code") != "" {
		t.Errorf("denied: %v", q)
	}
	refused := func(what, want, secret, callback, v string) {
		t.Helper()
		code := back("").Get("code")
		var e api.CodeError
		if _, err := g.Exchange(ctx, gh, secret, callback, code, v); !errors.As(err, &e) || string(e) != want {
			t.Errorf("%s: %v, want %s", what, err, want)
		}
	}
	refused("a wrong secret", "incorrect_client_credentials", "no", cb, verifier)
	refused("another verifier", "bad_verification_code", "s3cret", cb, strings.Repeat("w", 50))
	refused("another callback", "redirect_uri_mismatch", "s3cret", "https://web.test/other", verifier)
	code := back("").Get("code")
	tok, err := g.Exchange(ctx, gh, "s3cret", cb, code, verifier)
	if err != nil {
		t.Fatal(err)
	}
	if u, err := g.User(ctx, gh, tok); err != nil || u.ID != 1001 {
		t.Errorf("user: %+v %v", u, err)
	}
	if _, err := g.Exchange(ctx, gh, "s3cret", cb, code, verifier); err == nil {
		t.Error("a code gave a second token")
	}
	// Whose a handle is.
	for secret, ok := range map[string]bool{"": true, "s3cret": true, "no": false} {
		if u, err := g.Person(ctx, gh, secret, "E2E-Alice"); (err == nil) != ok || ok && (u.ID != 1001 || u.Login != "e2e-alice") {
			t.Errorf("the handle, secret %q: %+v %v", secret, u, err)
		}
	}
	for _, h := range []string{"nobody", "angband-e2e"} { // the second is an organization
		if _, err := g.Person(ctx, gh, "", h); err == nil {
			t.Errorf("%s is a person", h)
		}
	}
}

// Someone's role in an organization, as angband-api asks it: with read:org only, and not where OAuth apps may not ask.
func TestMembership(t *testing.T) {
	const cb = "https://web.test/login/callback"
	f := New(Config{PAT: "ghp_fakepat", Owner: "angband-e2e", OAuthClientID: "Iv1.oauth", OAuthSecret: "s3cret", OAuthCallback: cb,
		Accounts: map[string][]string{"org-f": nil, "org-g": nil}, Owners: map[string][]string{"org-f": {"e2e-bob"}}, Closed: []string{"org-g"},
		Users: map[string]User{"ghp_alice": {Login: "e2e-alice", ID: 1001}, "ghp_bob": {Login: "e2e-bob", ID: 1002}}})
	g := &api.GitHubLogin{HTTP: serveFakeOver(f)}
	gh := api.GitHub{ClientID: "Iv1.oauth", URL: "https://github.com", APIURL: "https://api.github.com"}
	ctx := context.Background()
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	token := func(who, scope string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, g.AuthorizeURL(gh, cb, "s", base64.RawURLEncoding.EncodeToString(sum[:]), scope), nil)
		req.Header.Set("Authorization", "token "+who)
		rec := httptest.NewRecorder()
		f.ServeHTTP(rec, req)
		back, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		tok, err := g.Exchange(ctx, gh, "s3cret", cb, back.Query().Get("code"), verifier)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	for what, c := range map[string]struct {
		who, scope, org, spelled string
		want                     gen.OwnershipRole
	}{
		"an owner":               {"ghp_bob", "read:org", "org-f", "org-f", gen.OwnershipRoleOwner},
		"a member":               {"ghp_alice", "read:org", "org-f", "org-f", gen.OwnershipRoleNotOwner},
		"no such organization":   {"ghp_bob", "read:org", "org-z", "org-z", gen.OwnershipRoleNotOwner},
		"closed to OAuth apps":   {"ghp_bob", "read:org", "org-g", "org-g", gen.OwnershipRoleUnknown},
		"a login's token, as is": {"ghp_bob", "", "org-f", "org-f", gen.OwnershipRoleUnknown},
	} {
		m, err := g.Membership(ctx, gh, token(c.who, c.scope), c.org)
		if err != nil || m.Role != c.want || m.Organization != c.spelled {
			t.Errorf("%s: %+v %v, want %s", what, m, err, c.want)
		}
	}
}

// serveFakeOver is a client whose every request goes to the fake, by its host.
func serveFakeOver(f *Fake) *http.Client {
	return &http.Client{Transport: overFake{f}}
}

type overFake struct{ f *Fake }

func (o overFake) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	r.Host = r.URL.Host
	o.f.ServeHTTP(rec, r)
	return rec.Result(), nil
}
