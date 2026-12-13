package fakeupstream

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// GitHub's OAuth device flow (angband-api's login, phase 8): github.com/login/device/code starts a login,
// github.com/login/oauth/access_token is polled for its token, and that token is a person's on api.github.com/user.
// The person's own step, typing the code on github.com/login/device while signed in, is the tests' door: a POST
// there with that person's token (a writer-token-<login>) and the user code approves the login as them, or denies
// it with action=deny.

const deviceTTL = 15 * time.Minute

type device struct {
	userCode string
	expires  time.Time
	login    string // who approved it ("" while pending)
	denied   bool
}

// deviceFlow serves github.com's three device-flow paths; false for any other path.
func (f *Fake) deviceFlow(w http.ResponseWriter, r *http.Request) bool {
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
