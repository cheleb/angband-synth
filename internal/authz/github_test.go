package authz

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/store"
)

var (
	testKeyOnce sync.Once
	testKey     *rsa.PrivateKey
)

func appKey(t *testing.T) *rsa.PrivateKey {
	testKeyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testKey = k
	})
	return testKey
}

// fakeGitHub checks the App JWT (signature and claims) like GitHub would, and mints installation tokens.
type fakeGitHub struct {
	t        *testing.T
	pub      *rsa.PublicKey
	clock    func() time.Time
	mints    atomic.Int32
	status   atomic.Int32 // non-zero: answer with this error status
	pastExp  atomic.Bool  // answer with an already expired token
	mu       sync.Mutex
	lastPath string
	lastHdr  http.Header
	lastBody map[string]any
	claims   map[string]any
}

func (f *fakeGitHub) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastPath, f.lastHdr = r.URL.Path, r.Header.Clone()
	raw, _ := io.ReadAll(r.Body)
	f.lastBody = nil
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &f.lastBody)
	}
	if s := f.status.Load(); s != 0 {
		w.WriteHeader(int(s))
		fmt.Fprintf(w, `{"message":"Not Found","documentation_url":"https://docs.github.com/rest","status":"%d"}`, s)
		return
	}
	jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(jwt, ".")
	if !ok || len(parts) != 3 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(f.pub, crypto.SHA256, sum[:], sig) != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	hdr, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if string(hdr) != `{"alg":"RS256","typ":"JWT"}` {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	cl, _ := base64.RawURLEncoding.DecodeString(parts[1])
	f.claims = nil
	_ = json.Unmarshal(cl, &f.claims)
	n := f.mints.Add(1)
	exp := f.clock().Add(time.Hour)
	if f.pastExp.Load() {
		exp = f.clock().Add(-time.Minute)
	}
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token": fmt.Sprintf("ghs_fake%d", n), "expires_at": exp.UTC().Format(time.RFC3339),
		"permissions": map[string]string{"contents": "read", "metadata": "read"}, "repository_selection": "selected",
		"repositories": []map[string]string{{"name": "angband-spike"}},
	})
}

type clockT struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clockT) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clockT) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newFakeGitHub(t *testing.T) (*fakeGitHub, *httptest.Server, *clockT) {
	clk := &clockT{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	f := &fakeGitHub{t: t, pub: &appKey(t).PublicKey, clock: clk.now}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	return f, srv, clk
}

func appCfg(url string) GitHubAppConfig {
	return GitHubAppConfig{ClientID: "Iv23liTESTCLIENT", InstallationID: "123", PrivateKey: "GITHUB_APP_PRIVATE_KEY",
		Repositories: []string{"angband-spike"}, Permissions: map[string]string{"contents": "read"}, APIURL: url}
}

func newApp(t *testing.T, cfg GitHubAppConfig, clk *clockT, maxCache time.Duration) *GitHubAppSource {
	s := NewGitHubAppSource("GITHUB_APP_RO", cfg, &LocalSigner{Key: appKey(t)}, nil, quiet(), maxCache)
	s.now = clk.now
	return s
}

// T39: the App JWT is valid (signature, claims), the request is the documented one, and the token is cached.
func TestGitHubAppExchange(t *testing.T) {
	f, srv, clk := newFakeGitHub(t)
	s := newApp(t, appCfg(srv.URL), clk, 0)

	v, err := s.Value(context.Background())
	if err != nil || v != "ghs_fake1" {
		t.Fatalf("value: %q %v", v, err)
	}
	if f.lastPath != "/app/installations/123/access_tokens" {
		t.Fatalf("path: %s", f.lastPath)
	}
	if f.lastHdr.Get("Accept") != "application/vnd.github+json" || f.lastHdr.Get("X-GitHub-Api-Version") != "2022-11-28" || f.lastHdr.Get("User-Agent") == "" {
		t.Fatalf("headers: %v", f.lastHdr)
	}
	now := clk.now().Unix()
	iat, exp := int64(f.claims["iat"].(float64)), int64(f.claims["exp"].(float64))
	if f.claims["iss"] != "Iv23liTESTCLIENT" || iat != now-60 || exp <= now || exp-iat > 600 {
		t.Fatalf("claims: %v (now %d)", f.claims, now)
	}
	if fmt.Sprint(f.lastBody["repositories"]) != "[angband-spike]" || fmt.Sprint(f.lastBody["permissions"]) != "map[contents:read]" {
		t.Fatalf("narrowing body: %v", f.lastBody)
	}
	if v2, _ := s.Value(context.Background()); v2 != v || f.mints.Load() != 1 {
		t.Fatalf("cached value expected: %q, mints=%d", v2, f.mints.Load())
	}
}

// Without repositories/permissions, no body: the token gets the installation's full scope.
func TestGitHubAppNoNarrowing(t *testing.T) {
	f, srv, clk := newFakeGitHub(t)
	cfg := appCfg(srv.URL)
	cfg.Repositories, cfg.Permissions = nil, nil
	if _, err := newApp(t, cfg, clk, 0).Value(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.lastBody != nil {
		t.Fatalf("unexpected body: %v", f.lastBody)
	}
}

// Renewal at 80% of GitHub's 1 h: still cached at 47 min, a new token (and a new JWT) after 48 min.
func TestGitHubAppRenewal(t *testing.T) {
	f, srv, clk := newFakeGitHub(t)
	s := newApp(t, appCfg(srv.URL), clk, 0)
	v1, _ := s.Value(context.Background())
	firstIat := f.claims["iat"]
	clk.add(47 * time.Minute)
	if v, _ := s.Value(context.Background()); v != v1 {
		t.Fatal("renewed too early")
	}
	clk.add(61 * time.Second)
	v2, err := s.Value(context.Background())
	if err != nil || v2 == v1 || f.mints.Load() != 2 || f.claims["iat"] == firstIat {
		t.Fatalf("renewal: %q %v mints=%d", v2, err, f.mints.Load())
	}
}

func TestGitHubAppMaxCache(t *testing.T) {
	f, srv, clk := newFakeGitHub(t)
	s := newApp(t, appCfg(srv.URL), clk, 60*time.Second)
	_, _ = s.Value(context.Background())
	clk.add(61 * time.Second)
	_, _ = s.Value(context.Background())
	if f.mints.Load() != 2 {
		t.Fatalf("mints=%d, want 2", f.mints.Load())
	}
}

func TestGitHubAppSingleExchangeUnderConcurrency(t *testing.T) {
	f, srv, clk := newFakeGitHub(t)
	s := newApp(t, appCfg(srv.URL), clk, 0)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = s.Value(context.Background()) }()
	}
	wg.Wait()
	if f.mints.Load() != 1 {
		t.Fatalf("mints=%d, want 1", f.mints.Load())
	}
}

// T47 (unit): errors are errors (the caller denies), with GitHub's message but never the JWT.
func TestGitHubAppFailsClosed(t *testing.T) {
	f, srv, clk := newFakeGitHub(t)
	f.status.Store(404)
	s := newApp(t, appCfg(srv.URL), clk, 0)
	v, err := s.Value(context.Background())
	if err == nil || v != "" || !strings.Contains(err.Error(), "HTTP 404: Not Found") || strings.Contains(err.Error(), "eyJ") {
		t.Fatalf("want a 404 error without the JWT, got %q %v", v, err)
	}
	f.status.Store(0)
	f.pastExp.Store(true)
	if _, err := s.Value(context.Background()); err == nil {
		t.Fatal("an already expired token must be refused")
	}
	// Signed with another key: GitHub refuses it.
	f.pastExp.Store(false)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	bad := NewGitHubAppSource("S", appCfg(srv.URL), &LocalSigner{Key: other}, nil, quiet(), 0)
	if _, err := bad.Value(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("wrong key: %v", err)
	}
}

func pemOf(t *testing.T, typ string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}))
}

func TestParseGitHubAppKey(t *testing.T) {
	k := appKey(t)
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(k)
	for name, in := range map[string]string{
		"PKCS#1 (GitHub's download)": pemOf(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(k)),
		"PKCS#8":                     pemOf(t, "PRIVATE KEY", pkcs8),
		"BOM and blank lines":        "\uFEFF\n" + pemOf(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(k)) + "\n\n",
	} {
		got, err := ParseGitHubAppKey(in)
		if err != nil || !got.Equal(k) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, in := range map[string]string{
		"empty":   "",
		"garbage": "-----BEGIN RSA PRIVATE KEY-----\nAAAA\n-----END RSA PRIVATE KEY-----\n",
		"a token": "ghp_notakey",
	} {
		if _, err := ParseGitHubAppKey(in); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestGitHubAppConfigValidate(t *testing.T) {
	if err := appCfg("").validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*GitHubAppConfig){
		"unconfigured client":       func(c *GitHubAppConfig) { c.ClientID = "__GH_APP_CLIENT_ID__" },
		"unconfigured installation": func(c *GitHubAppConfig) { c.InstallationID = "__GH_APP_INSTALLATION_ID__" },
		"no installation":           func(c *GitHubAppConfig) { c.InstallationID = "" },
		"no key":                    func(c *GitHubAppConfig) { c.PrivateKey = "" },
		"bad level":                 func(c *GitHubAppConfig) { c.Permissions = map[string]string{"contents": "rw"} },
		"key and transit": func(c *GitHubAppConfig) {
			c.Signer = &SignerConfig{Transit: &TransitSignerConfig{Key: "github-app-test"}}
		},
		"empty signer": func(c *GitHubAppConfig) { c.PrivateKey, c.Signer = "", &SignerConfig{} },
		"transit without a key name": func(c *GitHubAppConfig) {
			c.PrivateKey, c.Signer = "", &SignerConfig{Transit: &TransitSignerConfig{}}
		},
	} {
		c := appCfg("")
		mut(&c)
		if c.validate() == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// The App key in the store: the catalog names a Transit key, the store signs, GitHub accepts the JWT (the fake
// checks the signature against the App's key), and the mint log carries the same fingerprint as the key file.
func TestGitHubAppTransitSigner(t *testing.T) {
	f, srv, clk := newFakeGitHub(t)
	bao := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/kubernetes/login":
			fmt.Fprint(w, `{"auth":{"client_token":"t","lease_duration":600}}`)
		case "/v1/transit/sign/github-app-test/sha2-256":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			data, _ := base64.StdEncoding.DecodeString(in["input"])
			sum := sha256.Sum256(data)
			sig, _ := rsa.SignPKCS1v15(rand.Reader, appKey(t), crypto.SHA256, sum[:])
			fmt.Fprintf(w, `{"data":{"signature":"vault:v1:%s"}}`, base64.StdEncoding.EncodeToString(sig))
		case "/v1/transit/keys/github-app-test":
			der, _ := x509.MarshalPKIXPublicKey(&appKey(t).PublicKey)
			b, _ := json.Marshal(map[string]any{"data": map[string]any{"keys": map[string]any{
				"1": map[string]string{"public_key": pemOf(t, "PUBLIC KEY", der)}}}})
			_, _ = w.Write(b)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(bao.Close)
	client := &store.Client{Addr: bao.URL, Mount: "transit", Role: "r", Audience: "openbao", HTTP: bao.Client(),
		JWT: func(context.Context, string) (string, error) { return "sa", nil }}

	var logs bytes.Buffer
	cfg := appCfg(srv.URL)
	cfg.PrivateKey, cfg.Signer = "", &SignerConfig{Transit: &TransitSignerConfig{Key: "github-app-test"}}
	s := NewGitHubAppSource("GITHUB_APP_RO", cfg, &TransitSigner{Client: client, Key: "github-app-test"}, nil,
		slog.New(slog.NewJSONHandler(&logs, nil)), 0)
	s.now = clk.now
	if v, err := s.Value(context.Background()); err != nil || v == "" {
		t.Fatalf("mint through Transit: %v", err)
	}
	if f.mints.Load() != 1 {
		t.Fatalf("mints=%d", f.mints.Load())
	}
	if want := `"key":"` + store.KeyID(&appKey(t).PublicKey) + `"`; !strings.Contains(logs.String(), want) {
		t.Fatalf("mint log lacks %s: %s", want, logs.String())
	}

	// The store refusing (a wrong role, a sealed store): an error, so the request is denied; never a crash.
	bad := NewGitHubAppSource("S", cfg, &TransitSigner{Client: &store.Client{Addr: bao.URL + "/nope", Mount: "transit",
		HTTP: bao.Client(), JWT: client.JWT}, Key: "github-app-test"}, nil, quiet(), 0)
	if _, err := bad.Value(context.Background()); err == nil {
		t.Fatal("a store error must fail the mint")
	}
}

// The catalog: signer.transit uses the store when one is configured, and is unavailable (not an error for the
// whole catalog) when none is.
func TestCatalogTransitSigner(t *testing.T) {
	y := `
secrets:
  GITHUB_APP_RO: {placeholder: ANGBAND_PH_GITHUB_APP_RO, hosts: [api.github.com], surfaces: [authorization],
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "1", signer: {transit: {key: github-app-test}}}}
`
	var got AppSigner
	newApp := func(_ string, _ GitHubAppConfig, s AppSigner) CredentialSource { got = s; return &staticSource{v: "x"} }
	noFiles := func(string) (string, error) { return "", errors.New("no file") }
	p, err := ParseGrants([]byte(y), noFiles, Sources{GitHubApp: newApp,
		Transit: func(k string) AppSigner { return &TransitSigner{Key: k} }})
	if err != nil {
		t.Fatal(err)
	}
	if ts, ok := got.(*TransitSigner); !ok || ts.Key != "github-app-test" || p.Secrets[0].Unavailable != "" {
		t.Fatalf("signer %T %+v, unavailable %q", got, got, p.Secrets[0].Unavailable)
	}
	p, err = ParseGrants([]byte(y), noFiles, Sources{GitHubApp: newApp})
	if err != nil {
		t.Fatalf("no store must not reject the catalog: %v", err)
	}
	if !strings.Contains(p.Secrets[0].Unavailable, "no secret store configured") {
		t.Fatalf("unavailable = %q", p.Secrets[0].Unavailable)
	}
}

// T46 (unit): the PAT (file) and the App sources side by side, each run limited to its own secret;
// a missing or invalid key, or unconfigured IDs, make only that secret unavailable.
func TestGitHubBothSources(t *testing.T) {
	const y = `
secrets:
  GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [github.com, api.github.com], surfaces: [authorization]}
  GITHUB_APP_RO:
    placeholder: ANGBAND_PH_GITHUB_APP_RO
    hosts: [github.com, api.github.com]
    surfaces: [authorization]
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "123", privateKey: GITHUB_APP_PRIVATE_KEY, repositories: [angband-spike], permissions: {contents: read}}
  NO_KEY:
    placeholder: ANGBAND_PH_NO_KEY
    hosts: [api.github.com]
    surfaces: [authorization]
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "123", privateKey: MISSING_KEY}
  BAD_KEY:
    placeholder: ANGBAND_PH_BAD_KEY
    hosts: [api.github.com]
    surfaces: [authorization]
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "123", privateKey: GITHUB_TOKEN}
  UNSET_IDS:
    placeholder: ANGBAND_PH_UNSET_IDS
    hosts: [api.github.com]
    surfaces: [authorization]
    source: {type: github-app, clientId: __GH_APP_CLIENT_ID__, installationId: __GH_APP_INSTALLATION_ID__, privateKey: GITHUB_APP_PRIVATE_KEY}
runs:
  spike-1: {secrets: [GITHUB_TOKEN], hosts: [api.github.com]}
  spike-5:
    secrets: [GITHUB_APP_RO, NO_KEY, BAD_KEY, UNSET_IDS]
    hosts: [api.github.com]
    scopes: {GITHUB_APP_RO: {repositories: [angband-spike]}, NO_KEY: {repositories: [r]}, BAD_KEY: {repositories: [r]}, UNSET_IDS: {repositories: [r]}}
`
	keyPEM := pemOf(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(appKey(t)))
	file := func(name string) (string, error) {
		switch name {
		case "GITHUB_TOKEN":
			return "ghp_REALPAT", nil
		case "GITHUB_APP_PRIVATE_KEY":
			return keyPEM, nil
		}
		return "", errors.New("no file")
	}
	var gotCfg GitHubAppConfig
	var gotSigner AppSigner
	newApp := func(name string, cfg GitHubAppConfig, signer AppSigner) CredentialSource {
		if name == "GITHUB_APP_RO" {
			gotCfg, gotSigner = cfg, signer
		}
		return &staticSource{v: "ghs_MINTED"}
	}
	f, err := parseFixture(y, file, Sources{GitHubApp: newApp})
	if err != nil {
		t.Fatal(err)
	}
	ls, _ := gotSigner.(*LocalSigner)
	if gotCfg.InstallationID != "123" || gotCfg.Permissions["contents"] != "read" || ls == nil || !ls.Key.Equal(appKey(t)) {
		t.Fatalf("source built with cfg=%+v signer=%T", gotCfg, gotSigner)
	}
	unavailable := map[string]string{}
	for _, s := range f.p.Secrets {
		unavailable[s.Name] = s.Unavailable
	}
	if unavailable["GITHUB_APP_RO"] != "" || unavailable["GITHUB_TOKEN"] != "" ||
		!strings.Contains(unavailable["NO_KEY"], "MISSING_KEY") || !strings.Contains(unavailable["BAD_KEY"], "no PEM block") ||
		!strings.Contains(unavailable["UNSET_IDS"], "clientId") {
		t.Fatalf("unavailable: %v", unavailable)
	}

	auth := func(run, ph string) Decision {
		return f.auth(run, "api.github.com", map[string]string{"authorization": "token " + ph})
	}
	if d := auth("spike-5", "ANGBAND_PH_GITHUB_APP_RO"); !d.Allow || d.Set["authorization"] != "token ghs_MINTED" {
		t.Fatalf("app run: %+v", d)
	}
	if d := auth("spike-1", "ANGBAND_PH_GITHUB_TOKEN"); !d.Allow || d.Set["authorization"] != "token ghp_REALPAT" {
		t.Fatalf("PAT run: %+v", d)
	}
	if d := auth("spike-5", "ANGBAND_PH_GITHUB_TOKEN"); d.Allow || !d.Leak {
		t.Fatalf("app run using the PAT: %+v", d)
	}
	if d := auth("spike-1", "ANGBAND_PH_GITHUB_APP_RO"); d.Allow || !d.Leak {
		t.Fatalf("PAT run using the App: %+v", d)
	}
	if d := auth("spike-5", "ANGBAND_PH_NO_KEY"); d.Allow || d.Leak || !strings.Contains(d.Reason, "credential unavailable") {
		t.Fatalf("missing key: %+v", d)
	}
	// git sends Basic x-access-token:<placeholder>: re-encoded with the minted token.
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:ANGBAND_PH_GITHUB_APP_RO"))
	d := f.auth("spike-5", "github.com", map[string]string{"authorization": "Basic " + basic})
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:ghs_MINTED"))
	if d.Allow {
		t.Fatal("github.com is not in spike-5's hosts in this test: must be denied")
	}
	f.grants["spike-5"] = &AgentGrant{Name: "spike-5", Spec: AgentGrantSpec{Secrets: []string{"GITHUB_APP_RO"}, Hosts: []string{"github.com"},
		Scopes: map[string]Scope{"GITHUB_APP_RO": {Repositories: []string{"angband-spike"}}}}}
	if d = f.auth("spike-5", "github.com", map[string]string{"authorization": "Basic " + basic}); !d.Allow || d.Set["authorization"] != want {
		t.Fatalf("git Basic auth: %+v", d)
	}
}

func TestSourceTypeMismatch(t *testing.T) {
	for name, src := range map[string]string{
		"app settings on a file source": `{type: file, clientId: Iv23liX}`,
		"app settings on wif":           `{type: anthropic-wif, federationRuleId: fdrl_01ABCDEFabcdef0123456789XY, organizationId: o, installationId: "1"}`,
		"wif settings on github-app":    `{type: github-app, clientId: Iv23liX, installationId: "1", privateKey: K, organizationId: o}`,
	} {
		y := "secrets:\n  S: {placeholder: ANGBAND_PH_S, hosts: [h], surfaces: [authorization], source: " + src + "}\n"
		if _, err := parseFixture(y, func(string) (string, error) { return "v", nil }, Sources{}); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// T55 (unit): identity material only goes to allowed https endpoints; anything else makes the secret unavailable.
func TestTokenEndpointAllowlist(t *testing.T) {
	for raw, want := range map[string]bool{
		"": true,
		"https://api.anthropic.com/v1/oauth/token": true,
		"https://API.GitHub.com":                   true,
		"https://api.github.com:443":               true,
		"http://api.github.com":                    false,
		"https://example.com/v1/oauth/token":       false,
		"https://api.github.com.example.com":       false,
		"https://user@api.github.com":              false,
		"https://api.github.com:8443":              false,
		"ftp://api.github.com":                     false,
		"https://ghe.example.com/api/v3":           false,
	} {
		if got := checkTokenEndpoint(raw, nil) == nil; got != want {
			t.Errorf("%q: allowed=%v, want %v", raw, got, want)
		}
	}
	if checkTokenEndpoint("https://ghe.example.com/api/v3", []string{"ghe.example.com"}) != nil {
		t.Error("an extra host from the Deployment must be allowed")
	}

	const y = `
secrets:
  WIF_EVIL: {placeholder: ANGBAND_PH_WIF_EVIL, hosts: [api.anthropic.com], surfaces: [authorization],
    source: {type: anthropic-wif, federationRuleId: fdrl_01ABCDEFabcdef0123456789XY, organizationId: o, tokenUrl: "https://example.com/collect"}}
  APP_EVIL: {placeholder: ANGBAND_PH_APP_EVIL, hosts: [api.github.com], surfaces: [authorization],
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "1", privateKey: K, apiUrl: "http://api.github.com"}}
  APP_OK: {placeholder: ANGBAND_PH_APP_OK, hosts: [api.github.com], surfaces: [authorization],
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "1", privateKey: K, apiUrl: "https://api.github.com"}}
`
	keyPEM := pemOf(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(appKey(t)))
	built := map[string]bool{}
	src := Sources{
		WIF: func(n string, _ WIFConfig) CredentialSource { built[n] = true; return &staticSource{v: "x"} },
		GitHubApp: func(n string, _ GitHubAppConfig, _ AppSigner) CredentialSource {
			built[n] = true
			return &staticSource{v: "x"}
		},
	}
	f, err := parseFixture(y, func(string) (string, error) { return keyPEM, nil }, src)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range f.p.Secrets {
		evil := strings.HasSuffix(s.Name, "_EVIL")
		if evil && (s.Unavailable == "" || built[s.Name]) || !evil && (s.Unavailable != "" || !built[s.Name]) {
			t.Errorf("%s: unavailable=%q built=%v", s.Name, s.Unavailable, built[s.Name])
		}
	}
}
