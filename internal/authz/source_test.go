package authz

import (
	"context"
	"encoding/json"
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
)

// fakeAnthropic is a token endpoint that rejects a reused assertion (like a reused jti).
type fakeAnthropic struct {
	mu        sync.Mutex
	seen      map[string]bool
	exchanges atomic.Int32
	expiresIn int
	fail      atomic.Bool
	last      map[string]string
}

func (f *fakeAnthropic) handler(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = body
	if f.fail.Load() || body["grant_type"] != "urn:ietf:params:oauth:grant-type:jwt-bearer" || f.seen[body["assertion"]] {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"Authentication failed"}}`)
		return
	}
	f.seen[body["assertion"]] = true
	n := f.exchanges.Add(1)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": fmt.Sprintf("sk-ant-oat01-fake-%d", n), "token_type": "Bearer", "expires_in": f.expiresIn, "scope": "workspace:inference",
	})
}

func newFake(t *testing.T, expiresIn int) (*fakeAnthropic, *httptest.Server) {
	f := &fakeAnthropic{seen: map[string]bool{}, expiresIn: expiresIn}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	return f, srv
}

// minter returns a new JWT on every call (distinct "jti"), and counts calls.
func minter(calls *atomic.Int32, gotAud *atomic.Value) TokenMinter {
	return func(_ context.Context, aud string) (string, error) {
		gotAud.Store(aud)
		return fmt.Sprintf("jwt-%d", calls.Add(1)), nil
	}
}

func cfgFor(url string) WIFConfig {
	return WIFConfig{FederationRuleID: "fdrl_x", OrganizationID: "org-1", WorkspaceID: "wrkspc_y", TokenURL: url}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestWIFExchangeAndCache(t *testing.T) {
	f, srv := newFake(t, 600)
	var calls atomic.Int32
	var aud atomic.Value
	s := NewWIFSource("ANTHROPIC_FEDERATED", cfgFor(srv.URL), minter(&calls, &aud), nil, quiet(), 0)

	v1, err := s.Value(context.Background())
	if err != nil || v1 != "sk-ant-oat01-fake-1" {
		t.Fatalf("first value: %q %v", v1, err)
	}
	if aud.Load() != defaultWIFAudience {
		t.Fatalf("audience: %v", aud.Load())
	}
	if f.last["federation_rule_id"] != "fdrl_x" || f.last["organization_id"] != "org-1" || f.last["workspace_id"] != "wrkspc_y" {
		t.Fatalf("request body: %v", f.last)
	}
	if _, ok := f.last["service_account_id"]; ok {
		t.Fatal("service_account_id must be omitted when not configured")
	}
	v2, _ := s.Value(context.Background())
	if v2 != v1 || f.exchanges.Load() != 1 {
		t.Fatalf("cached value expected: %q, exchanges=%d", v2, f.exchanges.Load())
	}
}

// T34 (unit): after renewAt, a NEW service account token is minted and exchanged (a reused one would be refused).
func TestWIFRefreshUsesFreshAssertion(t *testing.T) {
	f, srv := newFake(t, 600)
	var calls atomic.Int32
	var aud atomic.Value
	s := NewWIFSource("S", cfgFor(srv.URL), minter(&calls, &aud), nil, quiet(), 0)
	clock := time.Now()
	s.now = func() time.Time { return clock }

	v1, _ := s.Value(context.Background())
	clock = clock.Add(479 * time.Second) // renew at 80% of 600 s = 480 s
	if v, _ := s.Value(context.Background()); v != v1 {
		t.Fatal("refreshed too early")
	}
	clock = clock.Add(2 * time.Second)
	v2, err := s.Value(context.Background())
	if err != nil || v2 == v1 || f.exchanges.Load() != 2 || calls.Load() != 2 {
		t.Fatalf("refresh: v2=%q err=%v exchanges=%d mints=%d", v2, err, f.exchanges.Load(), calls.Load())
	}
}

// The monotonic clock stops while the machine sleeps: renewAt must be compared by the wall clock, or a token outlives
// its expiry. Time.String shows a monotonic reading as "m=".
func TestRenewAtIsWallClock(t *testing.T) {
	c := &tokenCache{name: "S", kind: "github-app", msg: "minted", log: quiet(), now: time.Now,
		fetch: func(context.Context) (string, time.Duration, []any, error) { return "tok", time.Hour, nil, nil }}
	if _, err := c.Value(context.Background()); err != nil {
		t.Fatal(err)
	}
	if at := c.renewAt.String(); strings.Contains(at, "m=") {
		t.Fatalf("renewAt has a monotonic reading: %s", at)
	}
}

func TestWIFMaxCache(t *testing.T) {
	_, srv := newFake(t, 600)
	var calls atomic.Int32
	var aud atomic.Value
	s := NewWIFSource("S", cfgFor(srv.URL), minter(&calls, &aud), nil, quiet(), 60*time.Second)
	clock := time.Now()
	s.now = func() time.Time { return clock }
	v1, _ := s.Value(context.Background())
	clock = clock.Add(61 * time.Second)
	if v2, _ := s.Value(context.Background()); v2 == v1 {
		t.Fatal("maxCache not honoured")
	}
}

// One exchange at a time: concurrent callers share the result.
func TestWIFSingleExchangeUnderConcurrency(t *testing.T) {
	f, srv := newFake(t, 600)
	var calls atomic.Int32
	var aud atomic.Value
	s := NewWIFSource("S", cfgFor(srv.URL), minter(&calls, &aud), nil, quiet(), 0)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = s.Value(context.Background()) }()
	}
	wg.Wait()
	if f.exchanges.Load() != 1 {
		t.Fatalf("exchanges=%d, want 1", f.exchanges.Load())
	}
}

// T36 (unit): failures are errors (the caller denies), never a stale or empty token.
func TestWIFFailsClosed(t *testing.T) {
	f, srv := newFake(t, 600)
	f.fail.Store(true)
	var calls atomic.Int32
	var aud atomic.Value
	s := NewWIFSource("S", cfgFor(srv.URL), minter(&calls, &aud), nil, quiet(), 0)
	if v, err := s.Value(context.Background()); err == nil || v != "" {
		t.Fatalf("want error, got %q %v", v, err)
	}
	mintErr := NewWIFSource("S", cfgFor(srv.URL), func(context.Context, string) (string, error) {
		return "", fmt.Errorf("forbidden")
	}, nil, quiet(), 0)
	if _, err := mintErr.Value(context.Background()); err == nil {
		t.Fatal("mint failure must be an error")
	}
}

func TestWIFConfigValidate(t *testing.T) {
	ok := WIFConfig{FederationRuleID: "fdrl_01ABCDEFabcdef0123456789XY", OrganizationID: "o", WorkspaceID: "wrkspc_01JwQvzr7rXLA5AGx3HKfFUJ"}
	if err := ok.validate(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]WIFConfig{
		"unconfigured rule": {FederationRuleID: "__WIF_RULE_ID__", OrganizationID: "o"},
		"template rule":     {FederationRuleID: "fdrl_...", OrganizationID: "o"},
		"missing org":       {FederationRuleID: "fdrl_01ABCDEFabcdef0123456789XY"},
		"placeholder org":   {FederationRuleID: "fdrl_01ABCDEFabcdef0123456789XY", OrganizationID: "__WIF_ORG_ID__"},
		"bad workspace":     {FederationRuleID: "fdrl_01ABCDEFabcdef0123456789XY", OrganizationID: "o", WorkspaceID: "ws"},
	} {
		if c.validate() == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
