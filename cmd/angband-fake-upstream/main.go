// angband-fake-upstream: GitHub, Anthropic, Gemini and an echo host for the end-to-end tests (phase 5, stage 1). A test
// fixture, never part of a real deployment.
//
// It serves HTTPS on :8443 with leaf certificates it issues at start-up from the test CA (FAKE_CA_DIR/tls.crt,
// tls.key): one for the served names, and an already expired one for FAKE_EXPIRED_HOST (the upstream-verification
// test). Credentials are test values from FAKE_SECRETS_DIR (pat, api-key, claude-oauth-<who>, gemini-key, triage-token,
// writer-token-<login>, app-public-key.pem). FAKE_OAUTH_CLIENT_ID is angband-api's OAuth app,
// FAKE_OAUTH_CALLBACK its callback URL (its client secret is the file oauth-client-secret), and
// FAKE_GITHUB_IDS gives people's account numbers, login=id,… (what angband-api matches a login on); FAKE_GITHUB_ADMINS,
// login=repository,…, who is admin of which (who may declare it: phase 8, step 7b).
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cheleb/angband-synth/internal/fakeupstream"
)

var served = []string{"api.github.com", "github.com", "api.anthropic.com", "generativelanguage.googleapis.com", "sts.googleapis.com", "aiplatform.googleapis.com", "httpbin.org",
	"repo1.maven.org", "repo.maven.apache.org", "repo.scala-sbt.org", "nexus.angband-e2e.test"}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func run(log *slog.Logger) error {
	secrets := env("FAKE_SECRETS_DIR", "/etc/fake/secrets")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(secrets, name))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	publicKey := func(name string) (*rsa.PublicKey, error) {
		p := read(name)
		if p == "" {
			return nil, nil
		}
		blk, _ := pem.Decode([]byte(p))
		if blk == nil {
			return nil, fmt.Errorf("%s: no PEM block", name)
		}
		k, err := x509.ParsePKIXPublicKey(blk.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		rk, ok := k.(*rsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("%s: not RSA", name)
		}
		return rk, nil
	}
	appKey, err := publicKey("app-public-key.pem")
	if err != nil {
		return err
	}
	// More installations (step 14a): owner:installationId:clientId:repo+repo, each App's public key in
	// app-public-key-<owner>.pem.
	var more []fakeupstream.Installation
	for _, spec := range strings.Fields(strings.ReplaceAll(os.Getenv("FAKE_INSTALLATIONS"), ",", " ")) {
		f := strings.Split(spec, ":")
		if len(f) != 4 {
			return fmt.Errorf("FAKE_INSTALLATIONS: %q is not owner:installationId:clientId:repo+repo", spec)
		}
		k, err := publicKey("app-public-key-" + f[0] + ".pem")
		if err != nil || k == nil {
			return fmt.Errorf("FAKE_INSTALLATIONS: %s's App key: %v", f[0], err)
		}
		more = append(more, fakeupstream.Installation{Owner: f[0], ID: f[1], ClientID: f[2], PublicKey: k, Repos: strings.Split(f[3], "+")})
	}
	// Accounts Angband isn't installed on yet (step 14e): owner:repo+repo, an App made there from a manifest gets them.
	accounts := map[string][]string{}
	for _, spec := range strings.Fields(strings.ReplaceAll(os.Getenv("FAKE_ACCOUNTS"), ",", " ")) {
		o, rs, ok := strings.Cut(spec, ":")
		if !ok || o == "" || rs == "" {
			return fmt.Errorf("FAKE_ACCOUNTS: %q is not owner:repo+repo", spec)
		}
		accounts[o] = strings.Split(rs, "+")
	}
	// The organizations' owners, and those closed to OAuth apps (plans/organization-requests.md).
	owners := map[string][]string{}
	for _, spec := range strings.Fields(os.Getenv("FAKE_ORG_OWNERS")) {
		o, who, ok := strings.Cut(spec, ":")
		if !ok || o == "" || who == "" {
			return fmt.Errorf("FAKE_ORG_OWNERS: %q is not owner:login+login", spec)
		}
		owners[o] = strings.Split(who, "+")
	}
	owner, repos := env("FAKE_OWNER", "angband-e2e"), strings.Split(env("FAKE_REPOS", "repo-a,repo-b"), ",")
	gitRoot := env("FAKE_GIT_ROOT", "/tmp/git")
	if err := seedRepos(gitRoot, owner, repos); err != nil {
		log.Warn("git repositories not seeded: no git service", "err", err)
		gitRoot = ""
	}
	for _, in := range more {
		if gitRoot != "" {
			if err := seedRepos(gitRoot, in.Owner, in.Repos); err != nil {
				return fmt.Errorf("seeding %s's repositories: %w", in.Owner, err)
			}
		}
	}
	for o, rs := range accounts {
		if gitRoot != "" {
			if err := seedRepos(gitRoot, o, rs); err != nil {
				return fmt.Errorf("seeding %s's repositories: %w", o, err)
			}
		}
	}
	cfg := fakeupstream.Config{
		PAT: read("pat"), AppClientID: os.Getenv("FAKE_APP_CLIENT_ID"), AppPublicKey: appKey,
		InstallationID: os.Getenv("FAKE_INSTALLATION_ID"), Owner: owner, Repos: repos, GitRoot: gitRoot, Installations: more, Accounts: accounts,
		Owners: owners, Closed: strings.Fields(os.Getenv("FAKE_ORGS_CLOSED")),
		APIKey: read("api-key"), Subscriptions: subscriptions(secrets), GeminiKeys: strings.Fields(read("gemini-key")), GoogleProviders: pairs(os.Getenv("FAKE_GOOGLE_PROVIDERS")), FederationRuleID: os.Getenv("FAKE_FEDERATION_RULE_ID"), OrganizationID: os.Getenv("FAKE_ORGANIZATION_ID"),
		Federations: pairs(os.Getenv("FAKE_FEDERATIONS")), Issuer: os.Getenv("FAKE_ISSUER"), Subject: os.Getenv("FAKE_SUBJECT"),
		MirrorCredential: read("mirror-read"), OAuthClientID: os.Getenv("FAKE_OAUTH_CLIENT_ID"),
		OAuthSecret: read("oauth-client-secret"), OAuthCallback: os.Getenv("FAKE_OAUTH_CALLBACK"),
	}
	ids := map[string]int64{}
	for _, kv := range strings.Split(os.Getenv("FAKE_GITHUB_IDS"), ",") {
		if login, n, ok := strings.Cut(strings.TrimSpace(kv), "="); ok {
			id, err := strconv.ParseInt(n, 10, 64)
			if err != nil {
				return fmt.Errorf("FAKE_GITHUB_IDS: %s: %w", kv, err)
			}
			ids[login] = id
		}
	}
	admins := map[string][]string{}
	for _, kv := range strings.Split(os.Getenv("FAKE_GITHUB_ADMINS"), ",") {
		if login, repo, ok := strings.Cut(strings.TrimSpace(kv), "="); ok {
			admins[login] = append(admins[login], repo)
		}
	}
	// Roles on some repositories, instead of write (decision 33): login=repo:role, as many as needed.
	roles := map[string]map[string]string{}
	for _, kv := range strings.Split(os.Getenv("FAKE_GITHUB_ROLES"), ",") {
		login, rr, ok := strings.Cut(strings.TrimSpace(kv), "=")
		repo, role, ok2 := strings.Cut(rr, ":")
		if !ok || !ok2 {
			continue
		}
		if roles[login] == nil {
			roles[login] = map[string]string{}
		}
		roles[login][repo] = role
	}
	// angband-controller's tests: a person who may label issues (triage) but not start runs (phase 7d), and writers
	// who may, from writer-token-<login> (7g, step 4: a user's label, and someone who isn't a user).
	cfg.Users = map[string]fakeupstream.User{}
	if tok := read("triage-token"); tok != "" {
		cfg.Users[tok] = fakeupstream.User{Login: "angband-triager", Permission: "triage", ID: ids["angband-triager"]}
	}
	writers, _ := filepath.Glob(filepath.Join(secrets, "writer-token-*"))
	for _, f := range writers {
		if tok := read(filepath.Base(f)); tok != "" {
			login := strings.TrimPrefix(filepath.Base(f), "writer-token-")
			cfg.Users[tok] = fakeupstream.User{Login: login, Permission: "write", ID: ids[login], AdminOf: admins[login], Roles: roles[login]}
		}
	}
	if jwks := clusterJWKS(); jwks != nil {
		cfg.JWKS = jwks
	}
	caDir := env("FAKE_CA_DIR", "/etc/fake/ca")
	good, expired, err := leafCerts(filepath.Join(caDir, "tls.crt"), filepath.Join(caDir, "tls.key"), env("FAKE_EXPIRED_HOST", "expired.badssl.com"))
	if err != nil {
		return err
	}
	expiredHost := env("FAKE_EXPIRED_HOST", "expired.badssl.com")
	srv := &http.Server{
		Addr:              ":8443",
		Handler:           logged(log, fakeupstream.New(cfg)),
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if h.ServerName == expiredHost {
				return expired, nil
			}
			return good, nil
		}},
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Info("serving", "addr", srv.Addr, "names", served, "expired", expiredHost, "git", gitRoot != "", "jwks", cfg.JWKS != nil)
	if err := srv.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// logged writes one line per request: host, method, path without its query, status. Never headers.
func logged(log *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &status{ResponseWriter: w, code: 200}
		h.ServeHTTP(rec, r)
		log.Info("request", "host", r.Host, "method", r.Method, "path", r.URL.Path, "status", rec.code)
	})
}

type status struct {
	http.ResponseWriter
	code int
}

func (s *status) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }

// leafCerts issues a certificate for the served names (valid a day) and one already expired for expiredHost, both
// signed by the test CA.
func leafCerts(caCertFile, caKeyFile, expiredHost string) (good, expired *tls.Certificate, err error) {
	ca, err := tls.LoadX509KeyPair(caCertFile, caKeyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("test CA: %w", err)
	}
	caCert, err := x509.ParseCertificate(ca.Certificate[0])
	if err != nil {
		return nil, nil, err
	}
	issue := func(names []string, from, to time.Time) (*tls.Certificate, error) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
		tmpl := &x509.Certificate{
			SerialNumber: serial, Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
			NotBefore: from, NotAfter: to, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, ca.PrivateKey)
		if err != nil {
			return nil, err
		}
		return &tls.Certificate{Certificate: [][]byte{der, ca.Certificate[0]}, PrivateKey: key}, nil
	}
	now := time.Now()
	if good, err = issue(served, now.Add(-time.Hour), now.Add(24*time.Hour)); err != nil {
		return nil, nil, err
	}
	if expired, err = issue([]string{expiredHost}, now.Add(-48*time.Hour), now.Add(-24*time.Hour)); err != nil {
		return nil, nil, err
	}
	return good, expired, nil
}

// seedRepos creates a bare repository with one commit on main for each repo.
func seedRepos(root, owner string, repos []string) error {
	if _, err := exec.LookPath("git"); err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	gitEnv := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=fake", "GIT_AUTHOR_EMAIL=fake@example.com",
		"GIT_COMMITTER_NAME=fake", "GIT_COMMITTER_EMAIL=fake@example.com")
	git := func(dir string, args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, gitEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %v: %s", args, err, out)
		}
		return nil
	}
	for _, r := range repos {
		bare := filepath.Join(root, owner, r)
		if _, err := os.Stat(bare); err == nil {
			continue
		}
		seed, err := os.MkdirTemp("", "seed")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("# "+r+"\n"), 0o644); err != nil {
			return err
		}
		for _, step := range [][]string{{"init", "-q", "--bare", "-b", "main", bare}} {
			if err := git(root, step...); err != nil {
				return err
			}
		}
		for _, step := range [][]string{{"init", "-q", "-b", "main"}, {"add", "README.md"}, {"commit", "-q", "-m", "initial"}, {"push", "-q", bare, "main"}} {
			if err := git(seed, step...); err != nil {
				return err
			}
		}
		_ = os.RemoveAll(seed)
	}
	return nil
}

// clusterJWKS reads the API server's signing keys with the pod's own token (Kubernetes binds the issuer-discovery
// role to every service account), or nil outside a cluster.
func clusterJWKS() *fakeupstream.JWKS {
	const sa = "/var/run/secrets/kubernetes.io/serviceaccount/"
	ca, err := os.ReadFile(sa + "ca.crt")
	if err != nil {
		return nil
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	return &fakeupstream.JWKS{
		URL:    "https://kubernetes.default.svc/openid/v1/jwks",
		Client: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}},
		Headers: func() map[string]string {
			tok, _ := os.ReadFile(sa + "token") // re-read: the kubelet rotates it
			return map[string]string{"Authorization": "Bearer " + strings.TrimSpace(string(tok))}
		},
	}
}

// subscriptions reads the Claude subscriptions' tokens: each file claude-oauth-<who> (a user of the tests).
func subscriptions(dir string) map[string]string {
	out := map[string]string{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		who, ok := strings.CutPrefix(e.Name(), "claude-oauth-")
		if !ok || who == "" {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil && strings.TrimSpace(string(b)) != "" {
			out[strings.TrimSpace(string(b))] = who
		}
	}
	return out
}

// pairs reads "a:b c:d" (Google's providers and their projects; more organizations' federation rules: FAKE_FEDERATIONS="fdrl_…:org …").
func pairs(s string) map[string]string {
	out := map[string]string{}
	for _, kv := range strings.Fields(s) {
		if k, v, ok := strings.Cut(kv, ":"); ok {
			out[k] = v
		}
	}
	return out
}
