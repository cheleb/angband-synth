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
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/cheleb/angband-synth/internal/store"
)

// GitHubAppConfig is the github-app source configuration (from the grants file).
// The token it mints is narrowed to Repositories and Permissions (it can't exceed what the App was given).
type GitHubAppConfig struct {
	ClientID       string            `json:"clientId,omitempty"`       // the App's client ID (Iv23…), or its numeric App ID
	InstallationID string            `json:"installationId,omitempty"` // the installation on the account
	PrivateKey     string            `json:"privateKey,omitempty"`     // key name of the App's PEM key in the secrets directory
	Signer         *SignerConfig     `json:"signer,omitempty"`         // or: the key is in the secret store, which signs
	Repositories   []string          `json:"repositories,omitempty"`   // repo names (without owner); empty = all of the installation's
	Permissions    map[string]string `json:"permissions,omitempty"`    // e.g. {contents: read}; empty = all of the App's
	APIURL         string            `json:"apiUrl,omitempty"`         // default https://api.github.com
	// Installation lets a grant hold the secret unscoped, for the whole installation (decision 33): GITHUB_APP_CHECK
	// only, which lists the installation's repositories with metadata: read. Without it, a grant must scope it.
	Installation bool `json:"installation,omitempty"`
	// Owner is the installation's account (an organization's login): a scope's owner/repo means this installation
	// when the owner is this one, another's GitHubInstallation otherwise (plans/several-organizations.md, decision 5).
	// Optional: without it, only short names mean it.
	Owner string `json:"owner,omitempty"`
}

const defaultGitHubAPI = "https://api.github.com"

// OwnerLogin is a GitHub account's login: letters, digits and dashes, neither first nor last (39 at most).
var OwnerLogin = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)

// Installation is an organization's GitHub App installation from a GitHubInstallation that angband-authz accepted:
// the catalog's github-app secrets reach that organization through it, each with its own permissions.
type Installation struct {
	Owner          string // as GitHub spells it
	ClientID       string
	InstallationID string
	Key            string // the Transit key that signs for its App
	Anthropic      string // its AnthropicOrganization's name ("": none, so no federation there)
	Google         string // its GoogleCloudProject's name ("": none, so no Google access there, whoever holds a grant)
}

// ownerKey is how owners are compared: GitHub logins are case-insensitive.
func ownerKey(owner string) string { return strings.ToLower(owner) }

// splitRepo reads a scope's repository: owner/repo, or a short name (owner "").
func splitRepo(r string) (owner, name string) {
	if o, n, ok := strings.Cut(r, "/"); ok {
		return o, n
	}
	return "", r
}

// SignerConfig says where the App's key is when it isn't a file: in the store's Transit engine, which signs the App's
// JWTs itself. angband-authz never holds the key.
type SignerConfig struct {
	Transit *TransitSignerConfig `json:"transit,omitempty"`
}

// TransitSignerConfig names the Transit key (github-app-<env>); the store's address and role are angband-authz's
// own settings, not the catalog's.
type TransitSignerConfig struct {
	Key string `json:"key"`
}

// AppSigner signs the GitHub App's JWTs (RS256). ID identifies the key for token caching; keyID, returned with each
// signature, is the fingerprint of the key that signed (logged with each token).
type AppSigner interface {
	ID() string
	SignRS256(ctx context.Context, signingInput []byte) (sig []byte, keyID string, err error)
}

// LocalSigner signs with a private key held in memory (from the mounted secrets).
type LocalSigner struct{ Key *rsa.PrivateKey }

func (l *LocalSigner) ID() string { return "file:" + store.KeyID(&l.Key.PublicKey) }

func (l *LocalSigner) SignRS256(_ context.Context, in []byte) ([]byte, string, error) {
	sum := sha256.Sum256(in)
	sig, err := rsa.SignPKCS1v15(rand.Reader, l.Key, crypto.SHA256, sum[:])
	return sig, store.KeyID(&l.Key.PublicKey), err
}

// TransitSigner asks the store to sign with a Transit key (its newest version).
type TransitSigner struct {
	Client *store.Client
	Key    string
}

func (t *TransitSigner) ID() string { return "transit:" + t.Key }

func (t *TransitSigner) SignRS256(ctx context.Context, in []byte) ([]byte, string, error) {
	sig, v, err := t.Client.SignPKCS1v15SHA256(ctx, t.Key, in)
	if err != nil {
		return nil, "", err
	}
	id := fmt.Sprintf("%s@v%d", t.Key, v)
	if pub, err := t.Client.PublicKey(ctx, t.Key, v); err == nil {
		id = store.KeyID(pub) // the same fingerprint as the key file it was imported from
	}
	return sig, id, nil
}

func (c GitHubAppConfig) isZero() bool {
	return c.ClientID == "" && c.Owner == "" && c.InstallationID == "" && c.PrivateKey == "" && c.Signer == nil &&
		len(c.Repositories) == 0 && len(c.Permissions) == 0 && c.APIURL == ""
}

func (c GitHubAppConfig) validate() error {
	if c.ClientID == "" || strings.HasPrefix(c.ClientID, "__") {
		return fmt.Errorf("clientId is required (not configured?)")
	}
	if c.InstallationID == "" || strings.Trim(c.InstallationID, "0123456789") != "" {
		return fmt.Errorf("installationId must be a number (not configured?)")
	}
	if c.Owner != "" && !OwnerLogin.MatchString(c.Owner) {
		return fmt.Errorf("owner %q is not a GitHub login", c.Owner)
	}
	transit := c.Signer != nil && c.Signer.Transit != nil
	switch {
	case c.PrivateKey == "" && !transit:
		return fmt.Errorf("privateKey (the name of the App's key file) or signer.transit is required")
	case c.PrivateKey != "" && transit:
		return fmt.Errorf("privateKey and signer.transit: one or the other")
	case c.Signer != nil && !transit:
		return fmt.Errorf("signer: only transit is supported")
	case transit && c.Signer.Transit.Key == "":
		return fmt.Errorf("signer.transit.key is required")
	}
	for p, lvl := range c.Permissions {
		if lvl != "read" && lvl != "write" && lvl != "admin" {
			return fmt.Errorf("permission %s: level %q is not read, write or admin", p, lvl)
		}
	}
	return nil
}

func (c GitHubAppConfig) key() string {
	b, _ := json.Marshal(c) // maps are marshalled with sorted keys
	return string(b)
}

// ParseGitHubAppKey reads the App's private key: PKCS#1 ("RSA PRIVATE KEY", what GitHub downloads) or PKCS#8.
func ParseGitHubAppKey(pemData string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(strings.TrimPrefix(pemData, "\uFEFF"))))
	if block == nil {
		return nil, fmt.Errorf("no PEM block")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("not an RSA private key")
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("not an RSA private key")
	}
	return rk, nil
}

// ScopedSource is a source that can be narrowed per agent (github-app: to some repositories).
type ScopedSource interface {
	CredentialSource
	Scoped(repositories []string) CredentialSource
}

// GitHubAppFamily is a github-app secret: its own source (the ceiling), and one source per scope, each with its
// own token cache. get returns the (memoized) source for a configuration.
type GitHubAppFamily struct {
	Name   string
	Cfg    GitHubAppConfig
	Signer AppSigner
	Get    func(name string, cfg GitHubAppConfig, signer AppSigner) CredentialSource
	// Transit signs for another organization's App (nil: no store, so no other installation).
	Transit func(key string) AppSigner
}

// ForInstallation is the same secret (its permissions, its API) through another organization's installation: its
// App, its installation, its key. nil when this process can't sign with a Transit key.
func (f *GitHubAppFamily) ForInstallation(in Installation) ScopedSource {
	if f.Transit == nil {
		return nil
	}
	c := f.Cfg
	c.Owner, c.ClientID, c.InstallationID = in.Owner, in.ClientID, in.InstallationID
	c.PrivateKey, c.Signer = "", &SignerConfig{Transit: &TransitSignerConfig{Key: in.Key}}
	c.Repositories = nil // the catalog's ceiling is checked by CheckGrant, by full name; the token asks for its scope
	return &GitHubAppFamily{Name: f.Name, Cfg: c, Signer: f.Transit(in.Key), Get: f.Get, Transit: f.Transit}
}

// InstallationSource is a source that other organizations' installations can take (github-app).
type InstallationSource interface {
	ForInstallation(in Installation) ScopedSource
}

func (f *GitHubAppFamily) Value(ctx context.Context) (string, error) {
	if f.Signer == nil {
		return "", errNoOwnInstallation
	}
	return f.Get(f.Name, f.Cfg, f.Signer).Value(ctx)
}

// errNoOwnInstallation: a catalog github-app secret with no installation of its own (step 17) only reaches the
// organizations' installations, through their own placeholders.
var errNoOwnInstallation = errors.New("github-app: no installation of its own: through an organization's installation only")

// failing is a source that always fails.
type failing struct{ err error }

func (f failing) Value(context.Context) (string, error) { return "", f.err }

func (f *GitHubAppFamily) Scoped(repositories []string) CredentialSource {
	if f.Signer == nil {
		return failing{errNoOwnInstallation}
	}
	c := f.Cfg
	c.Repositories = slices.Sorted(slices.Values(repositories)) // same scope → same key → shared token
	return f.Get(f.Name, c, f.Signer)
}

// GitHubAppSource mints GitHub App installation tokens: it has a short JWT signed with the App's key and exchanges it
// at POST /app/installations/{id}/access_tokens. Tokens are cached and renewed like federated ones.
type GitHubAppSource struct {
	tokenCache
	cfg    GitHubAppConfig
	signer AppSigner
	client *http.Client
}

func NewGitHubAppSource(name string, cfg GitHubAppConfig, signer AppSigner, client *http.Client, log *slog.Logger, maxCache time.Duration) *GitHubAppSource {
	if cfg.APIURL == "" {
		cfg.APIURL = defaultGitHubAPI
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	g := &GitHubAppSource{cfg: cfg, signer: signer, client: client}
	g.tokenCache = tokenCache{name: name, kind: "github-app", msg: "github app token minted", log: log, maxCache: maxCache, now: time.Now, fetch: g.exchange}
	return g
}

// appJWT is the App's own credential: RS256, iss = client ID, iat backdated 60 s for clock skew, exp 9 min later
// (GitHub's maximum is 10 min). A new one for each exchange. It returns the fingerprint of the key that signed.
func (g *GitHubAppSource) appJWT(ctx context.Context) (jwt, keyID string, err error) {
	now := g.now()
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"iat": now.Add(-60 * time.Second).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": g.cfg.ClientID})
	signing := header + "." + enc.EncodeToString(claims)
	sig, keyID, err := g.signer.SignRS256(ctx, []byte(signing))
	if err != nil {
		return "", "", err
	}
	return signing + "." + enc.EncodeToString(sig), keyID, nil
}

type installationToken struct {
	Token        string            `json:"token"`
	ExpiresAt    time.Time         `json:"expires_at"`
	Permissions  map[string]string `json:"permissions"`
	Repositories []struct {
		Name string `json:"name"`
	} `json:"repositories"`
	RepositorySelection string `json:"repository_selection"`
}

func (g *GitHubAppSource) exchange(ctx context.Context) (string, time.Duration, []any, error) {
	jwt, keyID, err := g.appJWT(ctx)
	if err != nil {
		return "", 0, nil, fmt.Errorf("signing the App JWT: %w", err)
	}
	var body io.Reader = http.NoBody
	if len(g.cfg.Repositories) > 0 || len(g.cfg.Permissions) > 0 {
		narrow := map[string]any{}
		if len(g.cfg.Repositories) > 0 {
			narrow["repositories"] = g.cfg.Repositories
		}
		if len(g.cfg.Permissions) > 0 {
			narrow["permissions"] = g.cfg.Permissions
		}
		b, _ := json.Marshal(narrow)
		body = bytes.NewReader(b)
	}
	url := strings.TrimSuffix(g.cfg.APIURL, "/") + "/app/installations/" + g.cfg.InstallationID + "/access_tokens"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
	if err != nil {
		return "", 0, nil, err
	}
	req.Header.Set("authorization", "Bearer "+jwt)
	req.Header.Set("accept", "application/vnd.github+json")
	req.Header.Set("x-github-api-version", "2022-11-28")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("user-agent", "angband-authz")
	resp, err := g.client.Do(req)
	if err != nil {
		return "", 0, nil, fmt.Errorf("installation token: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode != http.StatusCreated {
		// GitHub's error body is {"message", "documentation_url", "status"}: no token. Keep only the message.
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		return "", 0, nil, fmt.Errorf("installation token: HTTP %d: %.200s", resp.StatusCode, e.Message)
	}
	var t installationToken
	if err := json.Unmarshal(raw, &t); err != nil || t.Token == "" || t.ExpiresAt.IsZero() {
		return "", 0, nil, fmt.Errorf("installation token: malformed response")
	}
	ttl := t.ExpiresAt.Sub(g.now())
	if ttl <= 0 {
		return "", 0, nil, fmt.Errorf("installation token: already expired (clock skew?)")
	}
	repos := make([]string, 0, len(t.Repositories))
	for _, r := range t.Repositories {
		repos = append(repos, r.Name)
	}
	sort.Strings(repos)
	perms := make([]string, 0, len(t.Permissions))
	for p, l := range t.Permissions {
		perms = append(perms, p+":"+l)
	}
	sort.Strings(perms)
	return t.Token, ttl, []any{"owner", g.cfg.Owner, "installation", g.cfg.InstallationID, "key", keyID, "repository_selection", t.RepositorySelection, "repositories", repos, "permissions", perms}, nil
}
