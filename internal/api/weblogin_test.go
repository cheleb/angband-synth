package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/userdir"
)

const (
	webSecret   = "the-app-s-client-secret"
	webCallback = "https://web.angband.test/login/callback"
	webVerifier = "a-verifier-of-at-least-forty-three-characters-long"
)

// enableWeb sets the browser login up; the secret's error, or its value, is what f returns.
func enableWeb(t *testing.T, s *Server, f func() (string, error)) {
	t.Helper()
	w, err := NewWebLogin(webCallback, func(context.Context) (string, error) { return f() })
	if err != nil {
		t.Fatal(err)
	}
	s.Web = w
}

func TestWebLoginCallback(t *testing.T) {
	for cb, ok := range map[string]bool{webCallback: true, "http://web.angband.test/cb": false, "https:///cb": false,
		"https://web.angband.test/cb?x=1": false, "https://web.angband.test/cb#x": false, "": false} {
		if _, err := NewWebLogin(cb, nil); (err == nil) != ok {
			t.Errorf("%q: %v", cb, err)
		}
	}
}

// A browser's login: where to send it, then GitHub's code for the API's token. The app's secret and GitHub's token show
// nowhere, and an account that isn't a user is told, with which account it is.
func TestWebLogin(t *testing.T) {
	s, hs := testServer(t, newFakeGitHub(t), nil)
	var log bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&log, nil))
	start := func(body string) call { return call{method: "POST", path: "/v1/login/web", body: body} }
	finish := func(code, verifier string) call {
		b, _ := json.Marshal(gen.WebTokenRequest{Code: code, CodeVerifier: verifier})
		return call{method: "POST", path: "/v1/login/web/token", body: string(b)}
	}
	state, challenge := strings.Repeat("s", 32), strings.Repeat("c", 43)
	good := `{"state":"` + state + `","codeChallenge":"` + challenge + `"}`
	methods := func() string {
		_, _, b := do(t, hs, call{method: "GET", path: "/v1/info"})
		var i gen.Info
		_ = json.Unmarshal(b, &i)
		var out []string
		for _, m := range i.Login {
			out = append(out, string(m))
		}
		return strings.Join(out, " ")
	}

	// Not set up: said so, and not offered.
	for _, c := range []call{start(good), finish("c-alice", webVerifier)} {
		st, h, b := do(t, hs, c)
		problem(t, "off, "+c.path, st, h, b, 501, gen.NotImplemented)
	}
	if m := methods(); m != "github-device" {
		t.Errorf("off, the login methods: %s", m)
	}
	secret, secretErr := webSecret+"\n", error(nil)
	enableWeb(t, s, func() (string, error) { return secret, secretErr })
	if m := methods(); m != "github-device github-web" {
		t.Errorf("on, the login methods: %s", m)
	}

	st, _, b := do(t, hs, start(good))
	var wl gen.WebLogin
	if err := json.Unmarshal(b, &wl); st != 200 || err != nil {
		t.Fatalf("start: %d %s", st, b)
	}
	u, err := url.Parse(wl.AuthorizationUrl)
	if err != nil || u.Path != "/login/oauth/authorize" {
		t.Fatalf("where to: %s", wl.AuthorizationUrl)
	}
	q := u.Query()
	for k, want := range map[string]string{"client_id": "Iv1.test", "redirect_uri": webCallback, "state": state,
		"code_challenge": challenge, "code_challenge_method": "S256", "scope": "", "client_secret": ""} {
		if q.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, q.Get(k), want)
		}
	}
	for what, body := range map[string]string{
		"no body":         `{}`,
		"a short state":   `{"state":"x","codeChallenge":"` + challenge + `"}`,
		"an odd state":    `{"state":"` + strings.Repeat("&", 32) + `","codeChallenge":"` + challenge + `"}`,
		"no challenge":    `{"state":"` + state + `"}`,
		"a long one":      `{"state":"` + state + `","codeChallenge":"` + challenge + `c"}`,
		"a padded digest": `{"state":"` + state + `","codeChallenge":"` + challenge[1:] + `="}`,
	} {
		st, h, b := do(t, hs, start(body))
		problem(t, what, st, h, b, 400, gen.Invalid)
	}

	// Mallory isn't a user: which account it is, for the registration.
	st, h, b := do(t, hs, finish("c-stranger", webVerifier))
	problem(t, "not a user", st, h, b, 403, gen.NotAUser)
	var p gen.Problem
	if err := json.Unmarshal(b, &p); err != nil || p.Account == nil || p.Account.GithubId != 4242 || p.Account.Github != "mallory" {
		t.Errorf("which account: %s", b)
	}
	for what, c := range map[string]struct {
		call   call
		status int
		code   gen.ProblemCode
	}{
		"a code used, or made up":  {finish("c-other", webVerifier), 400, gen.LoginExpired},
		"another login's verifier": {finish("c-alice", strings.Repeat("x", 43)), 400, gen.LoginExpired},
		"no code":                  {finish("", webVerifier), 400, gen.Invalid},
		"a huge code":              {finish(strings.Repeat("c", 257), webVerifier), 400, gen.Invalid},
		"a short verifier":         {finish("c-alice", "x"), 400, gen.Invalid},
	} {
		st, h, b := do(t, hs, c.call)
		problem(t, what, st, h, b, c.status, c.code)
	}
	// Two users for one account is an admin's mistake, not someone who may register.
	s.Users.Set(userdir.User{ID: "d0000000-0000-4000-8000-000000000004", GitHubID: 4242})
	s.Users.Set(userdir.User{ID: "e0000000-0000-4000-8000-000000000005", GitHubID: 4242})
	_, _, b = do(t, hs, finish("c-stranger", webVerifier))
	if p = (gen.Problem{}); json.Unmarshal(b, &p) != nil || p.Code != gen.NotAUser || p.Account != nil {
		t.Errorf("two users for an account: %s", b)
	}
	// The secret wrong, missing, or out of reach: an admin's to fix, and not said which to the browser.
	for what, f := range map[string]func(){
		"wrong":  func() { secret = "old" },
		"empty":  func() { secret = "" },
		"denied": func() { secret, secretErr = "", errors.New("store angband/data/test/api/X: HTTP 403") },
	} {
		secret, secretErr = webSecret, nil
		f()
		st, h, b := do(t, hs, finish("c-alice", webVerifier))
		problem(t, "the secret, "+what, st, h, b, 503, gen.Unavailable)
		if strings.Contains(string(b), "store") || strings.Contains(string(b), "client_credentials") {
			t.Errorf("the secret, %s: too much said: %s", what, b)
		}
	}
	if l := log.String(); strings.Contains(l, webSecret) || strings.Contains(l, "gho_") || strings.Contains(l, webVerifier) {
		t.Errorf("a secret in the log: %s", l)
	}
}
