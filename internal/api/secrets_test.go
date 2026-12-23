package api

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/store"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// memStore is the store in memory.
type memStore struct {
	m    map[string]string
	fail error
}

var storedAt = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func (m *memStore) PutKV(_ context.Context, p, v string) (time.Time, error) {
	if m.fail == nil {
		m.m[p] = v
	}
	return storedAt, m.fail
}

func (m *memStore) KVUpdated(_ context.Context, p string) (time.Time, error) {
	if _, ok := m.m[p]; !ok && m.fail == nil {
		return time.Time{}, store.ErrNotFound
	}
	return storedAt, m.fail
}

func (m *memStore) DeleteKV(_ context.Context, p string) error {
	delete(m.m, p)
	return m.fail
}

func (m *memStore) GetKV(_ context.Context, p string) (string, error) {
	if m.fail != nil {
		return "", m.fail
	}
	v, ok := m.m[p]
	if !ok {
		return "", store.ErrNotFound
	}
	return v, nil
}

// Personal secrets go in, under the caller's own id, and don't come out: not in an answer, not in the log.
func TestPersonalSecrets(t *testing.T) {
	s, hs := testServer(t, nil, nil)
	var log bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&log, nil))
	c := *s.Config.Get()
	c.PersonalSecrets = []string{"CLAUDE_OAUTH", "A_KEY"}
	s.Config.cur.Store(&c)
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	const value, path = "the-value-itself", "/v1/me/secrets/CLAUDE_OAUTH"
	body := `{"value":"` + value + `"}`

	// No store: nothing to list, nowhere to put one.
	if st, _, b := do(t, hs, call{method: "GET", path: "/v1/me/secrets", token: alice}); st != 200 || strings.TrimSpace(string(b)) != `{"secrets":[]}` {
		t.Errorf("no store: %d %s", st, b)
	}
	st, h, b := do(t, hs, call{method: "PUT", path: path, token: alice, body: body})
	problem(t, "no store, put", st, h, b, 404, gen.NotFound)

	m := &memStore{m: map[string]string{}}
	s.Secrets, s.SecretsPath = m, "test/users"
	list := func(tok string) string {
		t.Helper()
		st, _, b := do(t, hs, call{method: "GET", path: "/v1/me/secrets", token: tok})
		var l gen.PersonalSecretList
		if err := json.Unmarshal(b, &l); st != 200 || err != nil || strings.Contains(string(b), value) {
			t.Fatalf("list: %d %s", st, b)
		}
		var out []string
		for _, x := range l.Secrets {
			out = append(out, fmt.Sprintf("%s:%v", x.Name, x.UpdatedAt != nil && x.UpdatedAt.Equal(storedAt)))
		}
		return strings.Join(out, " ")
	}
	if got := list(alice); got != "A_KEY:false CLAUDE_OAUTH:false" {
		t.Errorf("nothing stored: %s", got)
	}
	if st, _, b := do(t, hs, call{method: "PUT", path: path, token: alice, body: body}); st != 200 || strings.Contains(string(b), value) || !strings.Contains(string(b), "updatedAt") {
		t.Errorf("put: %d %s", st, b)
	}
	if len(m.m) != 1 || m.m["test/users/"+aliceID+"/CLAUDE_OAUTH"] != value {
		t.Errorf("stored: %v", m.m)
	}
	if a, b := list(alice), list(bob); a != "A_KEY:false CLAUDE_OAUTH:true" || b != "A_KEY:false CLAUDE_OAUTH:false" {
		t.Errorf("Alice's %s, Bob's %s", a, b)
	}
	for what, x := range map[string]struct {
		path, body string
		status     int
		code       gen.ProblemCode
	}{
		"not a personal secret": {"/v1/me/secrets/GITHUB_TOKEN", body, 404, gen.NotFound},
		"a path":                {"/v1/me/secrets/..%2f" + bobID + "%2fCLAUDE_OAUTH", body, 404, gen.NotFound},
		"empty":                 {path, `{"value":" \n"}`, 400, gen.Invalid},
		"no value":              {path, `{}`, 400, gen.Invalid},
		"too long":              {path, `{"value":"` + strings.Repeat("x", maxSecret+1) + `"}`, 400, gen.Invalid},
		"a body without end":    {path, `{"value":"` + strings.Repeat("x", maxBody) + `"}`, 400, gen.Invalid},
	} {
		st, h, b := do(t, hs, call{method: "PUT", path: x.path, token: alice, body: x.body})
		problem(t, what, st, h, b, x.status, x.code)
	}
	if len(m.m) != 1 || m.m["test/users/"+aliceID+"/CLAUDE_OAUTH"] != value {
		t.Errorf("a refused one was stored: %v", m.m)
	}
	// Bob's delete is of his own: nothing, and no error.
	for tok, left := range map[string]int{bob: 1} {
		if st, _, b := do(t, hs, call{method: "DELETE", path: path, token: tok}); st != 204 || len(m.m) != left {
			t.Errorf("delete: %d %s, %d left", st, b, len(m.m))
		}
	}
	if st, _, _ := do(t, hs, call{method: "DELETE", path: path, token: alice}); st != 204 || len(m.m) != 0 {
		t.Errorf("Alice's delete: %d, left %v", st, m.m)
	}
	// The store down, or not set up: said so, without its words.
	m.fail = errors.New("store auth/kubernetes/login: HTTP 400: role not found")
	for _, c := range []call{{method: "GET", path: "/v1/me/secrets"}, {method: "PUT", path: path, body: body}, {method: "DELETE", path: path}} {
		c.token = alice
		st, h, b := do(t, hs, c)
		problem(t, "store down, "+c.method, st, h, b, 503, gen.Unavailable)
		if strings.Contains(string(b), "kubernetes") {
			t.Errorf("the store's own words: %s", b)
		}
	}
	// A pending user has none yet.
	const eve = "e0000000-0000-4000-8000-000000000005"
	s.Users.Set(userdir.User{ID: eve, GitHub: "eve", GitHubID: 5, State: v1alpha1.UserPending})
	tok, _ := s.Tokens.Issue(eve, time.Hour)
	st, h, b = do(t, hs, call{method: "PUT", path: path, token: tok, body: body})
	problem(t, "pending", st, h, b, 403, gen.PendingApproval)
	if strings.Contains(log.String(), value) || !strings.Contains(log.String(), "personal secret stored") {
		t.Errorf("the log: %s", log.String())
	}
}

// The store's CA and our token are read when needed: before an admin has set them up, the API runs and says the store
// doesn't answer; once they're there, it works, without a restart.
func TestSecretStoreSetUpLater(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/kubernetes/login" {
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["jwt"] != "our-token" || in["role"] != "angband-test-api" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			fmt.Fprint(w, `{"auth":{"client_token":"tok","lease_duration":600}}`)
			return
		}
		fmt.Fprint(w, `{"data":{"created_time":"2026-12-12T10:00:00Z"}}`)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca, token := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "token")
	st := NewSecretStore(StoreConfig{Addr: srv.URL, Mount: "angband", Role: "angband-test-api", Audience: "openbao", CAFile: ca, TokenFile: token})
	put := func() error { _, err := st.PutKV(context.Background(), "test/users/u/K", "v"); return err }
	write := func(p string, b []byte) {
		t.Helper()
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := put(); err == nil {
		t.Fatal("no token: no error")
	}
	write(token, []byte("our-token\n"))
	if err := put(); err == nil || !strings.Contains(err.Error(), "store CA") {
		t.Fatalf("no CA: %v", err)
	}
	write(ca, []byte("not a certificate"))
	if err := put(); err == nil || !strings.Contains(err.Error(), "no certificate") {
		t.Fatalf("a bad CA: %v", err)
	}
	write(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	if err := put(); err != nil {
		t.Fatalf("set up: %v", err)
	}
}
