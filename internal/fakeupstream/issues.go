package fakeupstream

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Issues, labels, events, comments, permissions and pull requests: what angband-controller uses
// (plans/phase-7d-triggers.md, step 3), with GitHub's shapes, as narrowly as the controller calls them.

// User is someone other than the owner (the PAT) who acts on the repositories, by token.
type User struct {
	Login      string
	Permission string   // admin, maintain, write, triage or read (the role); the API's permission field maps it
	ID         int64    // the account's number (/user's id): what angband-api matches a login on
	AdminOf    []string // repositories where they're admin, whatever Permission says: owner/repo, or a short name of the first installation's
	// Roles are their roles on some repositories (owner/repo, or a short name of the first installation's), instead of
	// Permission: read, or none (decision 33's tests: someone the App's installation reaches who may not write).
	Roles map[string]string
}

type issue struct {
	Number     int
	Title      string
	Body       string
	URL        string
	State      string
	Labels     []string
	Author     string
	Created    time.Time
	LastEdited time.Time // the body's last edit (GraphQL lastEditedAt); zero if never
	Events     []issueEvent
	Comments   []issueComment
}

type issueEvent struct {
	Event, Label, Actor string // labeled, unlabeled or renamed
	At                  time.Time
}

type issueComment struct {
	Body, Author string
	At           time.Time
}

type pull struct {
	Number      int
	Title, Head string
	Author      string
	Bot         bool
	Created     time.Time
}

// appLogin is the App's bot account, as GitHub names it.
const appLogin = "angband-e2e[bot]"

// login is who the caller acts as.
func (c caller) login(f *Fake) string {
	switch {
	case c.app:
		return appLogin
	case c.user != "":
		return c.user
	}
	return f.cfg.Owner
}

func (i *issue) json() map[string]any {
	labels := make([]map[string]string, len(i.Labels))
	for k, l := range i.Labels {
		labels[k] = map[string]string{"name": l}
	}
	return map[string]any{"number": i.Number, "title": i.Title, "body": i.Body, "html_url": i.URL, "state": i.State,
		"labels": labels, "user": map[string]string{"login": i.Author}, "created_at": i.Created.UTC().Format(time.RFC3339)}
}

// issuesAPI serves /repos/{o}/{r}/issues…, /collaborators/{u}/permission and /pulls; it says whether it did.
func (f *Fake) issuesAPI(w http.ResponseWriter, r *http.Request, who caller, owner, repo string, rest []string) bool {
	full := owner + "/" + repo
	need := func(perm, level string) bool {
		if who.can(perm, level) {
			return true
		}
		writeJSON(w, http.StatusForbidden, ghError("Resource not accessible by integration"))
		return false
	}
	now := f.cfg.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	get := func(n string) *issue {
		i, _ := strconv.Atoi(n)
		if i < 1 || i > len(f.issues[full]) {
			writeJSON(w, http.StatusNotFound, ghError("Not Found"))
			return nil
		}
		return &f.issues[full][i-1]
	}
	switch {
	case len(rest) == 1 && rest[0] == "issues" && r.Method == http.MethodGet:
		if !need("issues", "read") {
			return true
		}
		want := strings.Split(r.URL.Query().Get("labels"), ",")
		state := r.URL.Query().Get("state")
		if state == "" {
			state = "open"
		}
		out := []map[string]any{}
		for k := range f.issues[full] {
			i := &f.issues[full][k]
			if (state == "all" || i.State == state) && (want[0] == "" || allIn(want, i.Labels)) {
				out = append(out, i.json())
			}
		}
		writeJSON(w, http.StatusOK, out)
	case len(rest) == 1 && rest[0] == "issues" && r.Method == http.MethodPost:
		if !need("issues", "write") {
			return true
		}
		var in struct{ Title, Body string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil || in.Title == "" {
			writeJSON(w, http.StatusUnprocessableEntity, ghError("Validation Failed"))
			return true
		}
		n := len(f.issues[full]) + 1
		f.issues[full] = append(f.issues[full], issue{Number: n, Title: in.Title, Body: in.Body, State: "open", Author: who.login(f),
			Created: now, URL: fmt.Sprintf("https://github.com/%s/issues/%d", full, n)})
		writeJSON(w, http.StatusCreated, f.issues[full][n-1].json())
	case len(rest) == 2 && rest[0] == "issues" && r.Method == http.MethodGet:
		if !need("issues", "read") {
			return true
		}
		if i := get(rest[1]); i != nil {
			writeJSON(w, http.StatusOK, i.json())
		}
	case len(rest) == 2 && rest[0] == "issues" && r.Method == http.MethodPatch:
		if !need("issues", "write") {
			return true
		}
		i := get(rest[1])
		if i == nil {
			return true
		}
		var in struct{ Title, Body, State *string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, ghError("Validation Failed"))
			return true
		}
		if in.Title != nil && *in.Title != i.Title {
			i.Title = *in.Title
			i.Events = append(i.Events, issueEvent{Event: "renamed", Actor: who.login(f), At: now})
		}
		if in.Body != nil && *in.Body != i.Body {
			i.Body, i.LastEdited = *in.Body, now
		}
		if in.State != nil {
			i.State = *in.State
		}
		writeJSON(w, http.StatusOK, i.json())
	case len(rest) == 3 && rest[0] == "issues" && rest[2] == "labels" && r.Method == http.MethodPost:
		if !need("issues", "write") {
			return true
		}
		i := get(rest[1])
		if i == nil {
			return true
		}
		var in struct{ Labels []string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil || len(in.Labels) == 0 {
			writeJSON(w, http.StatusUnprocessableEntity, ghError("Validation Failed"))
			return true
		}
		for _, l := range in.Labels {
			if !slices.Contains(i.Labels, l) {
				i.Labels = append(i.Labels, l)
				i.Events = append(i.Events, issueEvent{Event: "labeled", Label: l, Actor: who.login(f), At: now})
			}
		}
		writeJSON(w, http.StatusOK, i.json()["labels"])
	case len(rest) == 4 && rest[0] == "issues" && rest[2] == "labels" && r.Method == http.MethodDelete:
		if !need("issues", "write") {
			return true
		}
		i := get(rest[1])
		if i == nil {
			return true
		}
		l, _ := url.PathUnescape(rest[3])
		k := slices.Index(i.Labels, l)
		if k < 0 {
			writeJSON(w, http.StatusNotFound, ghError("Label does not exist"))
			return true
		}
		i.Labels = slices.Delete(i.Labels, k, k+1)
		i.Events = append(i.Events, issueEvent{Event: "unlabeled", Label: l, Actor: who.login(f), At: now})
		writeJSON(w, http.StatusOK, i.json()["labels"])
	case len(rest) == 3 && rest[0] == "issues" && rest[2] == "events" && r.Method == http.MethodGet:
		if !need("issues", "read") {
			return true
		}
		i := get(rest[1])
		if i == nil {
			return true
		}
		out := []map[string]any{}
		for _, e := range i.Events {
			m := map[string]any{"event": e.Event, "actor": map[string]string{"login": e.Actor}, "created_at": e.At.UTC().Format(time.RFC3339)}
			if e.Label != "" {
				m["label"] = map[string]string{"name": e.Label}
			}
			out = append(out, m)
		}
		writeJSON(w, http.StatusOK, out)
	case len(rest) == 3 && rest[0] == "issues" && rest[2] == "comments":
		i := get(rest[1])
		if i == nil {
			return true
		}
		if r.Method == http.MethodGet {
			if !need("issues", "read") {
				return true
			}
			out := []map[string]any{}
			for _, c := range i.Comments {
				out = append(out, map[string]any{"body": c.Body, "user": map[string]string{"login": c.Author}, "created_at": c.At.UTC().Format(time.RFC3339)})
			}
			writeJSON(w, http.StatusOK, out)
			return true
		}
		if !need("issues", "write") {
			return true
		}
		var in struct{ Body string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil || in.Body == "" {
			writeJSON(w, http.StatusUnprocessableEntity, ghError("Validation Failed"))
			return true
		}
		i.Comments = append(i.Comments, issueComment{Body: in.Body, Author: who.login(f), At: now})
		writeJSON(w, http.StatusCreated, map[string]any{"body": in.Body})
	case len(rest) == 3 && rest[0] == "collaborators" && rest[2] == "permission" && r.Method == http.MethodGet:
		// GitHub's permission field has the old levels only: maintain reads write, triage reads read.
		role := "none"
		switch {
		case rest[1] == f.cfg.Owner:
			role = "admin"
		default:
			for _, u := range f.cfg.Users {
				if u.Login == rest[1] {
					role = u.Permission
					if r, ok := u.Roles[f.repoKey(u.Roles, owner, repo)]; ok {
						role = r
					}
					if slices.Contains(u.AdminOf, full) || (owner == f.cfg.Owner && slices.Contains(u.AdminOf, repo)) {
						role = "admin"
					}
				}
			}
		}
		perm := map[string]string{"admin": "admin", "maintain": "write", "write": "write", "triage": "read", "read": "read"}[role]
		if perm == "" {
			perm = "none"
		}
		writeJSON(w, http.StatusOK, map[string]any{"permission": perm, "role_name": role, "user": map[string]any{"login": rest[1], "id": f.githubID(rest[1])}})
	case len(rest) == 1 && rest[0] == "pulls" && r.Method == http.MethodGet:
		if !need("pull_requests", "read") {
			return true
		}
		out := []map[string]any{}
		for k := len(f.pulls[full]) - 1; k >= 0; k-- { // newest first, as sort=created&direction=desc
			p := f.pulls[full][k]
			typ := "User"
			if p.Bot {
				typ = "Bot"
			}
			out = append(out, map[string]any{"number": p.Number, "title": p.Title, "html_url": fmt.Sprintf("https://github.com/%s/pull/%d", full, p.Number),
				"user": map[string]string{"login": p.Author, "type": typ}, "head": map[string]string{"ref": p.Head},
				"created_at": p.Created.UTC().Format(time.RFC3339)})
		}
		writeJSON(w, http.StatusOK, out)
	default:
		return false
	}
	return true
}

// addPull records a pull request (POST /pulls) and returns its number.
func (f *Fake) addPull(full, title, head string, who caller) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.pulls[full]) + 1
	f.pulls[full] = append(f.pulls[full], pull{Number: n, Title: title, Head: head, Author: who.login(f), Bot: who.app, Created: f.cfg.Now()})
	return n
}

// graphql serves the one query angband-controller makes: an issue's lastEditedAt (the body's last edit).
func (f *Fake) graphql(w http.ResponseWriter, r *http.Request, who caller) {
	var in struct {
		Query     string
		Variables struct {
			Owner, Name string
			Number      int
		}
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil || !strings.Contains(in.Query, "lastEditedAt") {
		writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "fake upstream: only an issue's lastEditedAt"}}})
		return
	}
	v := in.Variables
	full := v.Owner + "/" + v.Name
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasRepo(v.Owner, v.Name) || !who.sees(v.Owner, v.Name) || v.Number < 1 || v.Number > len(f.issues[full]) ||
		!who.can("issues", "read") {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"repository": nil},
			"errors": []map[string]string{{"type": "NOT_FOUND", "message": "Could not resolve to a Repository"}}})
		return
	}
	var edited any
	if i := f.issues[full][v.Number-1]; !i.LastEdited.IsZero() {
		edited = i.LastEdited.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"repository": map[string]any{"issue": map[string]any{"lastEditedAt": edited}}}})
}

// allIn says whether every wanted label is in have.
func allIn(want, have []string) bool {
	for _, l := range want {
		if !slices.Contains(have, strings.TrimSpace(l)) {
			return false
		}
	}
	return true
}

// InstallationToken mints an installation token for tests that don't go through the App's JWT (angband-controller's
// unit tests): on the first installation, for these repositories, with these permissions, an hour long.
func (f *Fake) InstallationToken(repos []string, perms map[string]string) string {
	return f.mint("ghs_", issued{kind: "github", owner: f.cfg.Owner, repos: slices.Clone(repos), perms: perms, expires: f.cfg.Now().Add(time.Hour)})
}

// repoKey is the key of m that names owner/repo: owner/repo itself, else the short name for the first installation's
// account (the tests from before several organizations name repositories short).
func (f *Fake) repoKey(m map[string]string, owner, repo string) string {
	if _, ok := m[owner+"/"+repo]; ok || owner != f.cfg.Owner {
		return owner + "/" + repo
	}
	return repo
}
