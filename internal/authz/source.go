package authz

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// CredentialSource produces a secret's real value on demand.
// A "file" secret has no source (its value is read when the grants load); "anthropic-wif" uses WIFSource.
type CredentialSource interface {
	Value(ctx context.Context) (string, error)
}

// TokenMinter returns a fresh Kubernetes ServiceAccount token (JWT) for the given audience.
// Each call must return a NEW token: Anthropic accepts a JWT carrying a jti only once.
type TokenMinter func(ctx context.Context, audience string) (string, error)

// WIFConfig is the anthropic-wif source configuration (from the grants file).
type WIFConfig struct {
	FederationRuleID string `json:"federationRuleId"`
	OrganizationID   string `json:"organizationId"`
	WorkspaceID      string `json:"workspaceId,omitempty"`
	ServiceAccountID string `json:"serviceAccountId,omitempty"`
	Audience         string `json:"audience,omitempty"` // default https://api.anthropic.com
	TokenURL         string `json:"tokenUrl,omitempty"` // default https://api.anthropic.com/v1/oauth/token
}

const (
	defaultWIFAudience = "https://api.anthropic.com"
	defaultWIFTokenURL = "https://api.anthropic.com/v1/oauth/token"
)

// taggedID reports whether s is "<prefix><letters/digits>", e.g. fdrl_01ABC…; placeholders like "fdrl_..." fail.
func taggedID(s, prefix string) bool {
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok || len(rest) < 8 {
		return false
	}
	for _, r := range rest {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (c WIFConfig) validate() error {
	if !taggedID(c.FederationRuleID, "fdrl_") {
		return fmt.Errorf("federationRuleId is not a fdrl_ ID (not configured?)")
	}
	if c.OrganizationID == "" || strings.HasPrefix(c.OrganizationID, "__") {
		return fmt.Errorf("organizationId is required (not configured?)")
	}
	if c.WorkspaceID != "" && !taggedID(c.WorkspaceID, "wrkspc_") {
		return fmt.Errorf("workspaceId is not a wrkspc_ ID (not configured?)")
	}
	if c.ServiceAccountID != "" && !taggedID(c.ServiceAccountID, "svac_") {
		return fmt.Errorf("serviceAccountId is not a svac_ ID (not configured?)")
	}
	return nil
}

// key identifies a configuration, so a grants reload with the same settings keeps the cached token.
func (c WIFConfig) key() string {
	b, _ := json.Marshal(c)
	return string(b)
}

// tokenCache holds one short-lived token for a minting source: one fetch at a time, renewal at 80% of the
// lifetime (at least 30 s before expiry), optionally capped by maxCache (tests force refreshes with it).
// Shared by every source that mints tokens (anthropic-wif, github-app).
type tokenCache struct {
	name     string // the secret's name, for the log
	kind     string // the source type (anthropic-wif, github-app), for metrics
	msg      string // log message on each mint, e.g. "federated token minted"
	log      *slog.Logger
	maxCache time.Duration
	now      func() time.Time
	fetch    func(ctx context.Context) (token string, ttl time.Duration, attrs []any, err error)

	mu      sync.Mutex
	token   string
	renewAt time.Time
}

// Value returns a valid token, minting a new one if needed. Errors mean "deny" for the caller:
// never a stale or empty token.
func (c *tokenCache) Value(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.now().Before(c.renewAt) {
		recordTokenCache(ctx, c.kind, true)
		return c.token, nil
	}
	recordTokenCache(ctx, c.kind, false)
	start := time.Now()
	tok, ttl, attrs, err := c.fetch(ctx)
	took := time.Since(start)
	recordMint(ctx, c.kind, took, err)
	if err != nil {
		return "", err
	}
	margin := ttl / 5
	if margin < 30*time.Second {
		margin = 30 * time.Second
	}
	life := ttl - margin
	if life < 0 {
		life = 0
	}
	if c.maxCache > 0 && life > c.maxCache {
		life = c.maxCache
	}
	// Round(0): compare the wall clock. The monotonic one stops while the machine sleeps, so a token would outlive its expiry.
	c.token, c.renewAt = tok, c.now().Add(life).Round(0)
	c.log.Info(c.msg, append([]any{"secret", c.name, "expires_in_s", int(ttl.Seconds()), "renew_in_s", int(life.Seconds()),
		"took_ms", took.Milliseconds()}, attrs...)...)
	return tok, nil
}

// WIFSource exchanges a fresh ServiceAccount token for a short-lived Anthropic access token
// (workload identity federation), caches it, and refreshes it before it expires.
type WIFSource struct {
	tokenCache
	cfg    WIFConfig
	mint   TokenMinter
	client *http.Client
}

func NewWIFSource(name string, cfg WIFConfig, mint TokenMinter, client *http.Client, log *slog.Logger, maxCache time.Duration) *WIFSource {
	if cfg.Audience == "" {
		cfg.Audience = defaultWIFAudience
	}
	if cfg.TokenURL == "" {
		cfg.TokenURL = defaultWIFTokenURL
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	w := &WIFSource{cfg: cfg, mint: mint, client: client}
	w.tokenCache = tokenCache{name: name, kind: "anthropic-wif", msg: "federated token minted", log: log, maxCache: maxCache, now: time.Now,
		fetch: func(ctx context.Context) (string, time.Duration, []any, error) {
			tok, ttl, err := w.exchange(ctx)
			return tok, ttl, nil, err
		}}
	return w
}

// exchangeError is the token endpoint's refusal, with its HTTP status.
type exchangeError struct {
	status int
	msg    string
}

func (e *exchangeError) Error() string { return e.msg }

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
}

func (w *WIFSource) exchange(ctx context.Context) (string, time.Duration, error) {
	jwt, err := w.mint(ctx, w.cfg.Audience)
	if err != nil {
		return "", 0, fmt.Errorf("minting service account token: %w", err)
	}
	body := map[string]string{
		"grant_type":         "urn:ietf:params:oauth:grant-type:jwt-bearer",
		"assertion":          jwt,
		"federation_rule_id": w.cfg.FederationRuleID,
		"organization_id":    w.cfg.OrganizationID,
	}
	if w.cfg.WorkspaceID != "" {
		body["workspace_id"] = w.cfg.WorkspaceID
	}
	if w.cfg.ServiceAccountID != "" {
		body["service_account_id"] = w.cfg.ServiceAccountID
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.TokenURL, bytes.NewReader(b))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("content-type", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("token exchange: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		// The body carries only an error type/message (never a token), but keep it short.
		return "", 0, &exchangeError{status: resp.StatusCode, msg: fmt.Sprintf("token exchange: HTTP %d: %.200s", resp.StatusCode, raw)}
	}
	var tr tokenResponse
	if err := json.Unmarshal(raw, &tr); err != nil || tr.AccessToken == "" || tr.ExpiresIn <= 0 {
		return "", 0, fmt.Errorf("token exchange: malformed response")
	}
	if !strings.EqualFold(tr.TokenType, "bearer") {
		return "", 0, fmt.Errorf("token exchange: unexpected token_type %q", tr.TokenType)
	}
	return tr.AccessToken, time.Duration(tr.ExpiresIn) * time.Second, nil
}
