// Package fakeupstream is the end-to-end tests' stand-in for GitHub, Anthropic, Gemini and an echo host (phase 5, stage 1).
// It implements only what the tests call, with the real response shapes, and checks credentials the way the real
// services do: tokens it issued or was configured with, the GitHub App's JWT against the App's public key, and the
// federation assertion against the cluster's JWKS. It is a test fixture: never deployed by a real values file.
package fakeupstream

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Config is what the fake accepts. Values are test values generated per run, never real credentials.
type Config struct {
	// GitHub
	PAT            string          // the static token (GITHUB_TOKEN): the owner, an admin
	Users          map[string]User // other people, by token (angband-controller's tests: a triager)
	AppClientID    string          // the App JWT's iss
	AppPublicKey   *rsa.PublicKey  // verifies the App JWT
	InstallationID string
	Owner          string   // the installation's account
	Repos          []string // the installation's repositories (names, without owner)
	// More installations, each its own App and key on another account (plans/several-organizations.md, step 14a).
	Installations []Installation
	// Accounts are organizations Angband's App isn't installed on yet, with their repositories: an App made from a
	// manifest there and installed gets them (manifest.go, step 14e).
	Accounts map[string][]string
	// Owners are the organizations' owners, by login, and Closed the organizations that let no OAuth app ask who they are
	// (GET /user/memberships/orgs/{org}).
	Owners        map[string][]string
	Closed        []string
	GitRoot       string // bare repositories: <GitRoot>/<owner>/<repo>.git ("" = no git)
	OAuthClientID string // the OAuth app angband-api logs people in with (oauth.go)
	OAuthSecret   string // its client secret (the browser's login)
	OAuthCallback string // its callback URL
	// Anthropic
	APIKey           string            // the static key (ANTHROPIC_API_KEY)
	Subscriptions    map[string]string // Claude subscriptions' tokens (CLAUDE_OAUTH), as Bearer → whose (count_tokens says)
	FederationRuleID string
	OrganizationID   string
	Federations      map[string]string // more organizations' federation rules (step 16): rule → organization
	Issuer           string            // the projected token's iss
	Subject          string            // the projected token's sub (system:serviceaccount:<ns>:<sa>)
	Audience         string            // the projected token's aud (default https://api.anthropic.com)
	JWKS             KeySource         // the cluster's signing keys
	Now              func() time.Time
	GeminiKeys       []string          // Gemini API keys (GEMINI_API_KEY)
	GoogleProviders  map[string]string // workload identity providers that trust the cluster (projects/<number>/…/providers/<provider>) → their project's ID
	// A corporate repository manager (angband-cache's external backend, phase 7f)
	MirrorCredential string // user:password it requires (Basic); "" = it refuses everything
}

// Installation is one of the fake's GitHub App installations: an App (its client ID and key) on an account.
type Installation struct {
	ID        string
	ClientID  string
	PublicKey *rsa.PublicKey
	Owner     string
	Repos     []string
}

// installations are the first (Config's own fields) and the others.
func (f *Fake) installations() []Installation {
	first := Installation{ID: f.cfg.InstallationID, ClientID: f.cfg.AppClientID, PublicKey: f.cfg.AppPublicKey, Owner: f.cfg.Owner, Repos: f.cfg.Repos}
	f.dmu.Lock()
	defer f.dmu.Unlock()
	return slices.Concat([]Installation{first}, f.cfg.Installations, f.installed)
}

// hasRepo is whether owner/repo exists (an installation's account and one of its repositories).
func (f *Fake) hasRepo(owner, repo string) bool {
	for _, in := range f.installations() {
		if in.Owner == owner && slices.Contains(in.Repos, repo) {
			return true
		}
	}
	return false
}

// Fake is the handler for every name it serves; it routes by Host.
type Fake struct {
	cfg     Config
	mu      sync.Mutex
	tokens  map[string]issued  // installation, federated and OAuth tokens it minted
	devices map[string]*device // device-flow logins, by device code (oauth.go)
	codes   map[string]*code   // browsers' logins approved and not finished, by code (oauth.go)
	issues  map[string][]issue // by owner/repo (issues.go)
	pulls   map[string][]pull
	git     http.Handler
	// suspended are installations' accounts whose tokens GitHub refuses, old and new (a suspended installation): the
	// tests' door, suspend (github.go).
	suspended map[string]bool
	// Apps made from manifests, their codes, and their installations (manifest.go), under dmu.
	dmu           sync.Mutex
	apps          []*createdApp
	manifestCodes map[string]manifestCode
	installed     []Installation
	nextApp       int64
}

type issued struct {
	kind    string // "github", "oauth" (a person's, from the device flow) or "anthropic"
	owner   string // a github token's installation's account; an anthropic token's organization
	login   string // an oauth token's person
	scope   string // and what they let the app ask
	repos   []string
	perms   map[string]string
	expires time.Time
}

// New returns the fake. cfg.Now defaults to time.Now.
func New(cfg Config) *Fake {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Audience == "" {
		cfg.Audience = "https://api.anthropic.com"
	}
	f := &Fake{cfg: cfg, tokens: map[string]issued{}, devices: map[string]*device{}, codes: map[string]*code{}, issues: map[string][]issue{}, pulls: map[string][]pull{}, suspended: map[string]bool{}, manifestCodes: map[string]manifestCode{}}
	if cfg.GitRoot != "" {
		f.git = gitHandler(cfg.GitRoot)
	}
	return f
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The tests' own calls, through the API server's service proxy (angband-controller's e2e tests act as the owner
	// or a triager): the proxy keeps neither Host nor Authorization, so they come as X-Fake-Host and
	// X-Fake-Authorization. A test fixture's door, never a real deployment's.
	if h := r.Header.Get("X-Fake-Host"); h != "" {
		r.Host = h
		r.Header.Set("Authorization", r.Header.Get("X-Fake-Authorization"))
		r.URL.Path = "/" + strings.TrimPrefix(r.URL.Path, "/")
	}
	host := r.Host
	if i := strings.LastIndexByte(host, ':'); i > 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	switch host {
	case "api.github.com":
		f.githubAPI(w, r)
	case "github.com":
		f.githubWeb(w, r)
	case "api.anthropic.com":
		f.anthropic(w, r)
	case "generativelanguage.googleapis.com":
		f.gemini(w, r)
	case "sts.googleapis.com":
		f.googleSTS(w, r)
	case "aiplatform.googleapis.com":
		f.vertex(w, r)
	case "httpbin.org":
		echo(w, r)
	case "repo1.maven.org", "repo.maven.apache.org":
		maven(w, r, "/maven2/")
	case "repo.scala-sbt.org":
		maven(w, r, "/scalasbt/")
	case "nexus.angband-e2e.test":
		f.manager(w, r)
	default:
		http.Error(w, "fake upstream: unknown host "+host, http.StatusMisdirectedRequest)
	}
}

// mint records a token the fake issued and returns it.
func (f *Fake) mint(prefix string, t issued) string {
	tok := f.mintID(prefix)
	f.mu.Lock()
	f.tokens[tok] = t
	f.mu.Unlock()
	return tok
}

// mintID is a random identifier.
func (f *Fake) mintID(prefix string) string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// lookup returns a live issued token.
func (f *Fake) lookup(tok, kind string) (issued, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tokens[tok]
	if !ok || t.kind != kind || !f.cfg.Now().Before(t.expires) {
		return issued{}, false
	}
	return t, true
}

// credential extracts a token from Authorization: "token X", "Bearer X", or Basic with the token as password
// (git's x-access-token:X).
func credential(r *http.Request) string {
	a := r.Header.Get("Authorization")
	switch {
	case len(a) > 6 && strings.EqualFold(a[:6], "token "):
		return strings.TrimSpace(a[6:])
	case len(a) > 7 && strings.EqualFold(a[:7], "bearer "):
		return strings.TrimSpace(a[7:])
	case len(a) > 6 && strings.EqualFold(a[:6], "basic "):
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(a[6:]))
		if err != nil {
			return ""
		}
		if _, pw, ok := strings.Cut(string(raw), ":"); ok {
			return pw
		}
	}
	return ""
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// echo answers like httpbin.org: /status/<code>, and the request (method, url, headers) as JSON for anything else.
func echo(w http.ResponseWriter, r *http.Request) {
	if code, ok := strings.CutPrefix(r.URL.Path, "/status/"); ok {
		n := 0
		for _, c := range code {
			if c < '0' || c > '9' {
				n = 0
				break
			}
			n = n*10 + int(c-'0')
		}
		if n >= 100 && n <= 599 {
			w.WriteHeader(n)
			return
		}
	}
	h := map[string]string{}
	for k, v := range r.Header {
		h[k] = strings.Join(v, ",")
	}
	writeJSON(w, http.StatusOK, map[string]any{"method": r.Method, "url": "https://" + r.Host + r.URL.RequestURI(), "headers": h})
}
