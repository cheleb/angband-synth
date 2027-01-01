package fakeupstream

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// GitHub's OAuth device flow (angband-api's login, phase 8): github.com/login/device/code starts a login,
// github.com/login/oauth/access_token is polled for its token, and that token is a person's on api.github.com/user.
// The person's own step, typing the code on github.com/login/device while signed in, is the tests' door: a POST
// there with that person's token (a writer-token-<login>) and the user code approves the login as them, or denies
// it with action=deny.

//
// The browser's login (authorization code, PKCE) is login/oauth/authorize: GitHub's page, where a signed-in person
// says yes. The tests' door is the same address, POSTed with that person's token: it sends them back to the app's
// callback with a code, or with an error for action=deny. The code then buys a token at login/oauth/access_token, once.

const (
	deviceTTL = 15 * time.Minute
	codeTTL   = 10 * time.Minute
)

// code is a browser's login that a person approved.
type code struct {
	login, challenge, redirect, scope string
	expires                           time.Time
}

type device struct {
	userCode string
	expires  time.Time
	login    string // who approved it ("" while pending)
	denied   bool
}

// deviceFlow serves github.com's login paths; false for any other path.
func (f *Fake) deviceFlow(w http.ResponseWriter, r *http.Request) bool {
	if p := strings.Trim(r.URL.Path, "/"); p == "login/oauth/authorize" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
		f.authorize(w, r)
		return true
	}
	if r.Method != http.MethodPost {
		return false
	}
	switch strings.Trim(r.URL.Path, "/") {
	case "login/device/code":
		f.deviceCode(w, r)
	case "login/oauth/access_token":
		f.accessToken(w, r)
	case "login/device":
		f.approve(w, r)
	default:
		return false
	}
	return true
}

func (f *Fake) deviceCode(w http.ResponseWriter, r *http.Request) {
	if f.cfg.OAuthClientID == "" || r.PostFormValue("client_id") != f.cfg.OAuthClientID {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "incorrect_client_credentials"})
		return
	}
	dc := f.mintID("dc_")
	uc := strings.ToUpper(dc[3:7] + "-" + dc[7:11])
	f.mu.Lock()
	f.devices[dc] = &device{userCode: uc, expires: f.cfg.Now().Add(deviceTTL)}
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"device_code": dc, "user_code": uc,
		"verification_uri": "https://github.com/login/device", "expires_in": int(deviceTTL / time.Second), "interval": 5})
}

// accessToken answers as GitHub does: 200 with an error field while the login isn't approved.
func (f *Fake) accessToken(w http.ResponseWriter, r *http.Request) {
	if r.PostFormValue("code") != "" {
		f.codeToken(w, r)
		return
	}
	if r.PostFormValue("client_id") != f.cfg.OAuthClientID || r.PostFormValue("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" {
		writeJSON(w, http.StatusOK, map[string]string{"error": "incorrect_client_credentials"})
		return
	}
	f.mu.Lock()
	d, ok := f.devices[r.PostFormValue("device_code")]
	var e, login string
	switch {
	case !ok:
		e = "incorrect_device_code"
	case !f.cfg.Now().Before(d.expires):
		e = "expired_token"
	case d.denied:
		e = "access_denied"
	case d.login == "":
		e = "authorization_pending"
	default:
		login = d.login
		delete(f.devices, r.PostFormValue("device_code")) // a device code gives one token
	}
	f.mu.Unlock()
	if e != "" {
		writeJSON(w, http.StatusOK, map[string]string{"error": e})
		return
	}
	tok := f.mint("gho_", issued{kind: "oauth", login: login, expires: f.cfg.Now().Add(8 * time.Hour)})
	writeJSON(w, http.StatusOK, map[string]string{"access_token": tok, "token_type": "bearer", "scope": ""})
}

var challengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// authorize is GitHub's page for a browser's login, and the person's answer. Like GitHub, it sends the browser nowhere
// but to the app's own callback.
func (f *Fake) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	back, err := url.Parse(q.Get("redirect_uri"))
	if f.cfg.OAuthClientID == "" || q.Get("client_id") != f.cfg.OAuthClientID {
		http.NotFound(w, r)
		return
	}
	if err != nil || f.cfg.OAuthCallback == "" || q.Get("redirect_uri") != f.cfg.OAuthCallback {
		http.Error(w, "The redirect_uri is not associated with this application.", http.StatusBadRequest)
		return
	}
	// GitHub takes a login without PKCE or a state; ours never goes without: the fake insists.
	if q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || !challengeRE.MatchString(q.Get("code_challenge")) {
		http.Error(w, "fake GitHub: a state, and a PKCE challenge (S256), are required", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!doctype html><title>Fake GitHub</title><p>Authorize this app? A test answers with a POST here, as a person.\n")
		return
	}
	who, ok := f.githubCaller(r)
	if !ok || who.app || who.oauth {
		writeJSON(w, http.StatusUnauthorized, ghError("Requires authentication"))
		return
	}
	out := url.Values{"state": {q.Get("state")}}
	if r.PostFormValue("action") == "deny" {
		out.Set("error", "access_denied")
	} else {
		c := f.mintID("")
		f.mu.Lock()
		f.codes[c] = &code{login: who.login(f), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), scope: q.Get("scope"), expires: f.cfg.Now().Add(codeTTL)}
		f.mu.Unlock()
		out.Set("code", c)
	}
	back.RawQuery = out.Encode()
	w.Header().Set("Location", back.String())
	w.WriteHeader(http.StatusFound)
}

// codeToken is a code's token: for the app's secret, the same callback and the challenge's verifier, once.
func (f *Fake) codeToken(w http.ResponseWriter, r *http.Request) {
	refuse := func(e string) { writeJSON(w, http.StatusOK, map[string]string{"error": e}) }
	if f.cfg.OAuthSecret == "" || r.PostFormValue("client_id") != f.cfg.OAuthClientID || r.PostFormValue("client_secret") != f.cfg.OAuthSecret {
		refuse("incorrect_client_credentials")
		return
	}
	k := r.PostFormValue("code")
	f.mu.Lock()
	c, ok := f.codes[k]
	delete(f.codes, k) // once, whatever comes of it
	f.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	switch {
	case !ok, !f.cfg.Now().Before(c.expires), base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge:
		refuse("bad_verification_code")
		return
	case r.PostFormValue("redirect_uri") != c.redirect:
		refuse("redirect_uri_mismatch")
		return
	}
	tok := f.mint("gho_", issued{kind: "oauth", login: c.login, scope: c.scope, expires: f.cfg.Now().Add(8 * time.Hour)})
	writeJSON(w, http.StatusOK, map[string]string{"access_token": tok, "token_type": "bearer", "scope": c.scope})
}

// person is GET /users/<handle>: anyone may ask, and the OAuth app with its secret. The installation's owner is an
// organization here.
func (f *Fake) person(w http.ResponseWriter, r *http.Request, handle string) {
	if id, secret, ok := r.BasicAuth(); ok && (f.cfg.OAuthSecret == "" || id != f.cfg.OAuthClientID || secret != f.cfg.OAuthSecret) {
		writeJSON(w, http.StatusUnauthorized, ghError("Bad credentials"))
		return
	}
	if strings.EqualFold(handle, f.cfg.Owner) {
		writeJSON(w, http.StatusOK, map[string]any{"login": f.cfg.Owner, "id": 1, "type": "Organization"})
		return
	}
	for _, u := range f.cfg.Users {
		if strings.EqualFold(u.Login, handle) && u.ID != 0 {
			writeJSON(w, http.StatusOK, map[string]any{"login": u.Login, "id": u.ID, "type": "User"})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, ghError("Not Found"))
}

// membership is GET /user/memberships/orgs/{org}: the person's role, for a token they let ask (read:org). An organization
// closed to OAuth apps refuses, and one they aren't in doesn't exist, as on GitHub.
func (f *Fake) membership(w http.ResponseWriter, who caller, org string) {
	i := slices.IndexFunc(slices.Collect(maps.Keys(f.cfg.Accounts)), func(o string) bool { return strings.EqualFold(o, org) })
	switch {
	case !who.oauth || who.scope != "read:org":
		writeJSON(w, http.StatusForbidden, ghError("You need at least read:org scope or user scope to view your organization memberships."))
	case slices.ContainsFunc(f.cfg.Closed, func(o string) bool { return strings.EqualFold(o, org) }):
		writeJSON(w, http.StatusForbidden, ghError("Although you appear to have the correct authorization credentials, the `"+org+"` organization has enabled OAuth App access restrictions"))
	case i < 0 && !strings.EqualFold(org, f.cfg.Owner):
		writeJSON(w, http.StatusNotFound, ghError("Not Found"))
	default:
		role := "member"
		if slices.Contains(f.cfg.Owners[strings.ToLower(org)], who.login(f)) {
			role = "admin"
		}
		writeJSON(w, http.StatusOK, map[string]any{"state": "active", "role": role, "organization": map[string]any{"login": org}})
	}
}

// approve is the person typing the code while signed in to GitHub (the tests' door).
func (f *Fake) approve(w http.ResponseWriter, r *http.Request) {
	who, ok := f.githubCaller(r)
	if !ok || who.app || who.oauth {
		writeJSON(w, http.StatusUnauthorized, ghError("Requires authentication"))
		return
	}
	code := strings.ToUpper(strings.TrimSpace(r.PostFormValue("user_code")))
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range f.devices {
		if d.userCode == code && f.cfg.Now().Before(d.expires) && d.login == "" && !d.denied {
			if r.PostFormValue("action") == "deny" {
				d.denied = true
			} else {
				d.login = who.login(f)
			}
			writeJSON(w, http.StatusOK, map[string]string{"login": who.login(f)})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, ghError(fmt.Sprintf("no login waiting for code %s", code)))
}

// githubID is an account's number: the configured one, 1 for the owner (the PAT).
func (f *Fake) githubID(login string) int64 {
	if login == f.cfg.Owner {
		return 1
	}
	for _, u := range f.cfg.Users {
		if u.Login == login {
			return u.ID
		}
	}
	return 0
}

// githubLogin is the account with a number, "" if there is none.
func (f *Fake) githubLogin(id int64) string {
	if id == 1 {
		return f.cfg.Owner
	}
	for _, u := range f.cfg.Users {
		if id != 0 && u.ID == id {
			return u.Login
		}
	}
	return ""
}
