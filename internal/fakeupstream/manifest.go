package fakeupstream

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// GitHub's App manifest flow (plans/several-organizations.md, step 14e), as the tests drive it: an owner of an account
// posts Angband's manifest (the PAT stands for their browser's session); the fake creates the App, with a key of its
// own, and sends the browser back with a one-time code; the code is exchanged once for the App and its key; installing
// the App on its account gives an installation of the account's repositories (Config.Accounts).

// createdApp is an App made from a manifest.
type createdApp struct {
	id                             int64
	slug, name, clientID, owner    string
	redirectURL, setupURL, htmlURL string
	key                            *rsa.PrivateKey
	perms                          map[string]string
}

type manifestCode struct {
	app     *createdApp
	expires time.Time
}

// manifestWeb serves github.com's side: the form, and the install page. It says whether it did.
func (f *Fake) manifestWeb(w http.ResponseWriter, r *http.Request) bool {
	seg := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodPost && len(seg) == 5 && seg[0] == "organizations" && seg[2] == "settings" && seg[3] == "apps" && seg[4] == "new":
		f.newApp(w, r, seg[1])
	case r.Method == http.MethodGet && len(seg) == 4 && seg[0] == "apps" && seg[2] == "installations" && seg[3] == "new":
		f.installApp(w, r, seg[1])
	default:
		return false
	}
	return true
}

func (f *Fake) newApp(w http.ResponseWriter, r *http.Request, account string) {
	if credential(r) != f.cfg.PAT || f.cfg.PAT == "" {
		http.Error(w, "Sign in to GitHub: an owner of the organization", http.StatusUnauthorized)
		return
	}
	if _, ok := f.cfg.Accounts[account]; !ok {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	var m struct {
		Name           string            `json:"name"`
		URL            string            `json:"url"`
		RedirectURL    string            `json:"redirect_url"`
		SetupURL       string            `json:"setup_url"`
		Public         bool              `json:"public"`
		Permissions    map[string]string `json:"default_permissions"`
		HookAttributes *struct {
			URL    string `json:"url"`
			Active *bool  `json:"active"`
		} `json:"hook_attributes"`
	}
	if err := json.Unmarshal([]byte(r.PostForm.Get("manifest")), &m); err != nil || m.URL == "" || m.RedirectURL == "" ||
		(m.HookAttributes != nil && m.HookAttributes.URL == "") {
		http.Error(w, "Invalid GitHub App configuration", http.StatusUnprocessableEntity)
		return
	}
	redirect, err := url.Parse(m.RedirectURL)
	if err != nil {
		http.Error(w, "Invalid redirect_url", http.StatusUnprocessableEntity)
		return
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		http.Error(w, "key", http.StatusInternalServerError)
		return
	}
	slug := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(m.Name), " ", "-"))
	f.dmu.Lock()
	for _, a := range f.apps {
		if a.slug == slug {
			f.dmu.Unlock()
			http.Error(w, "Name is already in use", http.StatusUnprocessableEntity)
			return
		}
	}
	f.nextApp++
	app := &createdApp{id: 1000 + f.nextApp, slug: slug, name: m.Name, owner: account, clientID: "Iv1.app" + strconv.FormatInt(1000+f.nextApp, 10),
		redirectURL: m.RedirectURL, setupURL: m.SetupURL, htmlURL: "https://github.com/apps/" + slug, key: key, perms: m.Permissions}
	f.apps = append(f.apps, app)
	code := f.mintID("mc_")
	f.manifestCodes[code] = manifestCode{app: app, expires: f.cfg.Now().Add(time.Hour)}
	f.dmu.Unlock()
	q := redirect.Query()
	q.Set("code", code)
	if st := r.URL.Query().Get("state"); st != "" {
		q.Set("state", st)
	}
	redirect.RawQuery = q.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

func (f *Fake) installApp(w http.ResponseWriter, r *http.Request, slug string) {
	if credential(r) != f.cfg.PAT || f.cfg.PAT == "" {
		http.Error(w, "Sign in to GitHub: an owner of the organization", http.StatusUnauthorized)
		return
	}
	f.dmu.Lock()
	i := slices.IndexFunc(f.apps, func(a *createdApp) bool { return a.slug == slug })
	if i < 0 {
		f.dmu.Unlock()
		http.NotFound(w, r)
		return
	}
	app := f.apps[i]
	f.nextApp++
	in := Installation{ID: strconv.FormatInt(5000+f.nextApp, 10), ClientID: app.clientID, PublicKey: &app.key.PublicKey,
		Owner: app.owner, Repos: slices.Clone(f.cfg.Accounts[app.owner])}
	f.installed = append(f.installed, in)
	f.dmu.Unlock()
	if app.setupURL == "" {
		writeJSON(w, http.StatusOK, map[string]any{"installation_id": in.ID})
		return
	}
	setup, err := url.Parse(app.setupURL)
	if err != nil {
		http.Error(w, "Invalid setup_url", http.StatusInternalServerError)
		return
	}
	q := setup.Query()
	q.Set("installation_id", in.ID)
	q.Set("setup_action", "install")
	if st := r.URL.Query().Get("state"); st != "" {
		q.Set("state", st)
	}
	setup.RawQuery = q.Encode()
	http.Redirect(w, r, setup.String(), http.StatusFound)
}

// convertManifest is POST /app-manifests/{code}/conversions: the code, once, within the hour, for the App and its key.
func (f *Fake) convertManifest(w http.ResponseWriter, code string) {
	f.dmu.Lock()
	c, ok := f.manifestCodes[code]
	delete(f.manifestCodes, code)
	f.dmu.Unlock()
	if !ok || !f.cfg.Now().Before(c.expires) {
		writeJSON(w, http.StatusNotFound, ghError("Not Found"))
		return
	}
	a := c.app
	p := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(a.key)})
	writeJSON(w, http.StatusCreated, map[string]any{"id": a.id, "slug": a.slug, "node_id": "A_" + a.slug, "name": a.name,
		"client_id": a.clientID, "client_secret": f.mintID("cs_"), "webhook_secret": nil, "pem": string(p),
		"html_url": a.htmlURL, "owner": map[string]any{"login": a.owner, "type": "Organization"}, "permissions": a.perms, "events": []string{}})
}
