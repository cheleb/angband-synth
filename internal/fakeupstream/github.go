package fakeupstream

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// githubAPI serves the REST calls the tests make, with GitHub's shapes: 401 without a valid token, 404 for a
// repository the token can't see (GitHub doesn't say "forbidden" for private repositories).
func (f *Fake) githubAPI(w http.ResponseWriter, r *http.Request) {
	p := strings.Trim(r.URL.Path, "/")
	seg := strings.Split(p, "/")
	switch {
	case r.Method == http.MethodGet && p == "zen":
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "Keep it logically awesome.")
		return
	case r.Method == http.MethodGet && p == "rate_limit":
		w.Header().Set("X-RateLimit-Remaining", "60")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(f.cfg.Now().Add(time.Hour).Unix(), 10))
		writeJSON(w, http.StatusOK, map[string]any{"rate": map[string]int{"limit": 60, "remaining": 60}})
		return
	case r.Method == http.MethodPost && len(seg) == 4 && seg[0] == "app" && seg[1] == "installations" && seg[3] == "access_tokens":
		f.installationToken(w, r, seg[2])
		return
	case r.Method == http.MethodGet && len(seg) == 3 && seg[0] == "app" && seg[1] == "installations":
		if in, ok := f.appInstallation(w, r, seg[2]); ok {
			writeJSON(w, http.StatusOK, map[string]any{"id": in.ID, "client_id": in.ClientID,
				"account": map[string]any{"login": in.Owner, "type": "Organization"}, "repository_selection": "selected"})
		}
		return
	}
	if r.Method == http.MethodPost && len(seg) == 3 && seg[0] == "app-manifests" && seg[2] == "conversions" {
		f.convertManifest(w, seg[1]) // the code is the credential
		return
	}
	if r.Method == http.MethodGet && len(seg) == 2 && seg[0] == "users" {
		f.person(w, r, seg[1])
		return
	}
	// The tests' door (with the PAT): POST /_fake/suspended/{owner} suspends that account's installation, DELETE
	// resumes it.
	if len(seg) == 3 && seg[0] == "_fake" && seg[1] == "suspended" && credential(r) == f.cfg.PAT && f.cfg.PAT != "" {
		f.mu.Lock()
		f.suspended[seg[2]] = r.Method == http.MethodPost
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"owner": seg[2], "suspended": r.Method == http.MethodPost})
		return
	}
	who, ok := f.githubCaller(r)
	if ok && who.app && f.isSuspended(who.owner) {
		writeJSON(w, http.StatusForbidden, ghError("This installation has been suspended"))
		return
	}
	if !ok {
		if credential(r) == "" && len(seg) >= 3 && seg[0] == "repos" {
			writeJSON(w, http.StatusNotFound, ghError("Not Found")) // anonymous: private repositories don't exist
			return
		}
		writeJSON(w, http.StatusUnauthorized, ghError("Bad credentials"))
		return
	}
	if r.Method == http.MethodGet && len(seg) == 4 && p == "user/memberships/orgs/"+seg[3] {
		f.membership(w, who, seg[3])
		return
	}
	if who.oauth && p != "user" {
		writeJSON(w, http.StatusForbidden, ghError("Resource not accessible by this token"))
		return
	}
	switch {
	case r.Method == http.MethodGet && p == "user":
		if who.app {
			writeJSON(w, http.StatusForbidden, ghError("Resource not accessible by integration"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"login": who.login(f), "id": f.githubID(who.login(f)), "type": "User"})
	case r.Method == http.MethodGet && len(seg) == 2 && seg[0] == "user": // by the account's number
		id, _ := strconv.ParseInt(seg[1], 10, 64)
		if login := f.githubLogin(id); login != "" {
			writeJSON(w, http.StatusOK, map[string]any{"login": login, "id": id, "type": "User"})
			return
		}
		writeJSON(w, http.StatusNotFound, ghError("Not Found"))
	case r.Method == http.MethodGet && p == "installation/repositories":
		if !who.app {
			writeJSON(w, http.StatusForbidden, ghError("You must authenticate with an installation access token in order to list repositories for an installation."))
			return
		}
		list := []map[string]any{}
		if page := r.URL.Query().Get("page"); page == "" || page == "1" {
			for _, rp := range who.repos {
				list = append(list, map[string]any{"name": rp, "full_name": who.owner + "/" + rp})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(who.repos), "repositories": list})
	case r.Method == http.MethodPost && p == "graphql":
		f.graphql(w, r, who)
	case len(seg) >= 3 && seg[0] == "repos":
		owner, repo := seg[1], seg[2]
		if !f.hasRepo(owner, repo) || !who.sees(owner, repo) {
			writeJSON(w, http.StatusNotFound, ghError("Not Found"))
			return
		}
		f.repoAPI(w, r, who, owner, repo, seg[3:])
	default:
		writeJSON(w, http.StatusNotFound, ghError("Not Found"))
	}
}

// caller is who a GitHub request authenticates as: the PAT (every repository) or an installation token (its scope).
type caller struct {
	app   bool
	owner string // an installation token's account
	oauth bool   // a login's token: it reads /user, and with read:org its person's memberships, nothing else
	scope string // what an oauth token was allowed
	user  string // a User's login ("" with the PAT: the owner)
	repos []string
	perms map[string]string
}

func (c caller) sees(owner, repo string) bool {
	return !c.app || (owner == c.owner && slices.Contains(c.repos, repo))
}

func (c caller) can(perm, level string) bool {
	if !c.app {
		return true
	}
	have := c.perms[perm]
	return have == level || (level == "read" && have == "write")
}

func (f *Fake) githubCaller(r *http.Request) (caller, bool) {
	tok := credential(r)
	if tok == "" {
		return caller{}, false
	}
	if tok == f.cfg.PAT {
		return caller{}, true
	}
	if u, ok := f.cfg.Users[tok]; ok {
		return caller{user: u.Login}, true
	}
	if t, ok := f.lookup(tok, "github"); ok {
		return caller{app: true, owner: t.owner, repos: t.repos, perms: t.perms}, true
	}
	if t, ok := f.lookup(tok, "oauth"); ok { // a person's, from the device flow: who they are, nothing more here
		return caller{user: t.login, oauth: true, scope: t.scope}, true
	}
	return caller{}, false
}

func (f *Fake) repoAPI(w http.ResponseWriter, r *http.Request, who caller, owner, repo string, rest []string) {
	full := owner + "/" + repo
	if f.issuesAPI(w, r, who, owner, repo, rest) {
		return
	}
	switch {
	case len(rest) == 0 && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"full_name": full, "name": repo, "private": true, "default_branch": "main"})
	case len(rest) == 1 && rest[0] == "pulls" && r.Method == http.MethodPost:
		if !who.can("pull_requests", "write") {
			writeJSON(w, http.StatusForbidden, ghError("Resource not accessible by integration"))
			return
		}
		var in struct{ Title, Head, Base string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil || in.Title == "" || in.Head == "" {
			writeJSON(w, http.StatusUnprocessableEntity, ghError("Validation Failed"))
			return
		}
		// Like GitHub, the head must be a pushed branch (a branch deleted too early once passed here and failed
		// against the real GitHub: "Head ref must be a branch").
		if f.cfg.GitRoot != "" && !branchExists(filepath.Join(f.cfg.GitRoot, owner, repo), in.Head) {
			writeJSON(w, http.StatusUnprocessableEntity, ghError("Validation Failed: Head ref must be a branch"))
			return
		}
		n := f.addPull(full, in.Title, in.Head, who)
		writeJSON(w, http.StatusCreated, map[string]any{"number": n, "title": in.Title, "html_url": fmt.Sprintf("https://github.com/%s/pull/%d", full, n)})
	default:
		writeJSON(w, http.StatusNotFound, ghError("Not Found"))
	}
}

// appInstallation authenticates an App JWT (RS256, iss = the client ID, at most 10 minutes long) against the App it
// names, and finds that App's installation id: 401 for a JWT no App of the fake signed, 404 for an installation that
// isn't that App's (as GitHub).
func (f *Fake) appInstallation(w http.ResponseWriter, r *http.Request, id string) (Installation, bool) {
	var iss string
	if parts := strings.Split(credential(r), "."); len(parts) == 3 {
		var c claims
		_ = decodeSegment(parts[1], &c)
		iss = c.Iss
	}
	var app *Installation
	for _, in := range f.installations() {
		if in.ClientID == iss && in.PublicKey != nil {
			app = &in
			break
		}
	}
	if app == nil { // an App made from a manifest, not installed yet (manifest.go)
		f.dmu.Lock()
		for _, a := range f.apps {
			if a.clientID == iss {
				app = &Installation{ClientID: a.clientID, PublicKey: &a.key.PublicKey}
			}
		}
		f.dmu.Unlock()
	}
	c, err := verifyRS256(credential(r), func(string) (*rsa.PublicKey, error) {
		if app == nil {
			return nil, errors.New("no such App")
		}
		return app.PublicKey, nil
	}, f.cfg.Now())
	if err != nil || c.Exp-c.Iat > 600+60 {
		writeJSON(w, http.StatusUnauthorized, ghError("A JSON web token could not be decoded"))
		return Installation{}, false
	}
	for _, in := range f.installations() {
		if in.ID == id && in.ClientID == iss {
			return in, true
		}
	}
	writeJSON(w, http.StatusNotFound, ghError("Not Found"))
	return Installation{}, false
}

// installationToken is POST /app/installations/{id}/access_tokens: the App JWT buys a token for some or all of the
// installation's repositories.
func (f *Fake) installationToken(w http.ResponseWriter, r *http.Request, id string) {
	inst, ok := f.appInstallation(w, r, id)
	if !ok {
		return
	}
	if f.isSuspended(inst.Owner) {
		writeJSON(w, http.StatusForbidden, ghError("This installation has been suspended"))
		return
	}
	var in struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, ghError("Problems parsing JSON"))
			return
		}
	}
	repos := inst.Repos
	if len(in.Repositories) > 0 {
		for _, rp := range in.Repositories {
			if !slices.Contains(inst.Repos, rp) {
				writeJSON(w, http.StatusUnprocessableEntity, ghError("There is at least one repository that does not exist or is not accessible to the parent installation."))
				return
			}
		}
		repos = in.Repositories
	}
	// The App's own permissions (like the real test App's, with issues: write for angband-controller, phase 7d). A
	// token can ask for less, never more.
	perms := maps.Clone(AppPermissions)
	if len(in.Permissions) > 0 {
		for k, v := range in.Permissions {
			if have := AppPermissions[k]; have == "" || (v == "write" && have != "write") {
				writeJSON(w, http.StatusUnprocessableEntity, ghError("The permissions requested are not granted to this installation."))
				return
			}
		}
		perms = in.Permissions
	}
	exp := f.cfg.Now().Add(time.Hour).UTC().Truncate(time.Second)
	tok := f.mint("ghs_", issued{kind: "github", owner: inst.Owner, repos: slices.Clone(repos), perms: perms, expires: exp})
	list := make([]map[string]string, 0, len(repos))
	for _, rp := range repos {
		list = append(list, map[string]string{"name": rp, "full_name": inst.Owner + "/" + rp})
	}
	writeJSON(w, http.StatusCreated, map[string]any{"token": tok, "expires_at": exp.Format(time.RFC3339), "permissions": perms, "repositories": list})
}

// AppPermissions is what the fake App is installed with.
var AppPermissions = map[string]string{"contents": "write", "pull_requests": "write", "issues": "write", "metadata": "read"}

func ghError(msg string) map[string]string {
	return map[string]string{"message": msg, "documentation_url": "https://docs.github.com/rest", "status": ""}
}

// githubWeb is github.com: git's smart HTTP (clone, fetch, push) behind the same credentials as the API.
func (f *Fake) githubWeb(w http.ResponseWriter, r *http.Request) {
	if f.deviceFlow(w, r) || f.manifestWeb(w, r) {
		return
	}
	seg := strings.SplitN(strings.Trim(r.URL.Path, "/"), "/", 3)
	if f.git == nil || len(seg) < 3 {
		http.NotFound(w, r)
		return
	}
	owner, repo := seg[0], strings.TrimSuffix(seg[1], ".git")
	if !f.hasRepo(owner, repo) {
		http.NotFound(w, r)
		return
	}
	who, ok := f.githubCaller(r)
	if !ok {
		// git retries with credentials after a 401 with a Basic challenge (as GitHub does for private repos).
		w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
		http.Error(w, "Authentication required", http.StatusUnauthorized)
		return
	}
	if who.oauth {
		http.Error(w, "Permission denied", http.StatusForbidden)
		return
	}
	push := r.URL.Query().Get("service") == "git-receive-pack" || strings.HasSuffix(r.URL.Path, "/git-receive-pack")
	switch {
	case who.app && f.isSuspended(who.owner):
		http.Error(w, "This installation has been suspended", http.StatusForbidden)
	case !who.sees(owner, repo):
		http.NotFound(w, r)
	case push && !who.can("contents", "write"):
		http.Error(w, "Permission to "+owner+"/"+repo+".git denied", http.StatusForbidden)
	case !who.can("contents", "read"):
		http.Error(w, "Permission to "+owner+"/"+repo+".git denied", http.StatusForbidden)
	default:
		// Bare repositories live at <root>/<owner>/<repo>: clients ask for either "repo" or "repo.git".
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + owner + "/" + repo + "/" + seg[2]
		f.git.ServeHTTP(w, r2)
	}
}

func (f *Fake) isSuspended(owner string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.suspended[owner]
}
