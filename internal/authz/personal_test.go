package authz

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Personal secrets (plans/phase-7g-users.md, decisions 5 and 8): one catalog entry, each user's own value.

const (
	alice = "a11ce000-0000-4000-8000-000000000001"
	bob   = "b0b00000-0000-4000-8000-000000000002"
	carol = "ca401000-0000-4000-8000-000000000003" // a user with no value
)

const personalCatalog = `
secrets:
  CLAUDE_OAUTH: {placeholder: ANGBAND_PH_CLAUDE_OAUTH, hosts: [api.anthropic.com], surfaces: [authorization], scope: user}
  GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [api.github.com], surfaces: [authorization]}
`

func personalPolicy(t *testing.T, values map[string]string) *Policy {
	t.Helper()
	// A shared file of the same name is never a personal secret's value.
	p, err := ParseGrants([]byte(personalCatalog), func(n string) (string, error) { return "SHARED_" + n, nil },
		Sources{UserValues: func(n string) map[string]string {
			if n != "CLAUDE_OAUTH" {
				t.Errorf("values asked for %s", n)
			}
			return values
		}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func userGrant(ns, user string, secrets ...string) *AgentGrant {
	return &AgentGrant{Namespace: ns, Name: "a", Generation: 1, User: user,
		Spec: AgentGrantSpec{Secrets: secrets, Hosts: []string{"api.anthropic.com", "api.github.com"}}}
}

func TestPersonalSecretTakesTheUsersValue(t *testing.T) {
	p := personalPolicy(t, map[string]string{alice: "sk-alice\n", bob: "sk-bob", "../etc": "x", carol: "  "})
	ph := map[string]string{"authorization": "Bearer ANGBAND_PH_CLAUDE_OAUTH"}
	for user, want := range map[string]string{alice: "Bearer sk-alice", bob: "Bearer sk-bob"} {
		g := userGrant("angband-u-"+user, user, "CLAUDE_OAUTH")
		if ok, reason, msg := CheckGrant(p, g); !ok {
			t.Fatalf("%s: not accepted: %s %s", user, reason, msg)
		}
		d := Authorize(p, g, time.Now(), "a", "api.anthropic.com", ph)
		if !d.Allow || d.Set["authorization"] != want {
			t.Errorf("%s: %+v, want %q", user, d, want)
		}
	}
	if s := p.Secrets[0]; len(s.PerUser) != 2 {
		t.Errorf("values kept: %d (an id that isn't one, or an empty value, is none)", len(s.PerUser))
	}
	// A shared secret in the same request is unchanged by the user.
	g := userGrant("angband-u-a", alice, "CLAUDE_OAUTH", "GITHUB_TOKEN")
	if d := Authorize(p, g, time.Now(), "a", "api.github.com", map[string]string{"authorization": "token ANGBAND_PH_GITHUB_TOKEN"}); !d.Allow || d.Set["authorization"] != "token SHARED_GITHUB_TOKEN" {
		t.Errorf("shared secret: %+v", d)
	}
}

func TestPersonalSecretRefusedWithoutAValue(t *testing.T) {
	p := personalPolicy(t, map[string]string{alice: "sk-alice"})
	for _, c := range []struct {
		g    *AgentGrant
		want string
	}{
		{userGrant("angband-agents", "", "CLAUDE_OAUTH"), "namespace angband-agents has no user"},
		{userGrant("angband-u-c", carol, "CLAUDE_OAUTH"), "no CLAUDE_OAUTH for user " + carol + ": store it with scripts/store.sh put --env <env> --user " + carol},
	} {
		ok, reason, msg := CheckGrant(p, c.g)
		if ok || reason != ReasonNoPersonalValue || !strings.Contains(msg, c.want) {
			t.Errorf("%s: %v %s %q, want %q", c.g.Namespace, ok, reason, msg, c.want)
		}
		// Not accepted: every request of the agent is denied, never served with someone else's value.
		if d := Authorize(p, c.g, time.Now(), "a", "api.anthropic.com", map[string]string{"authorization": "Bearer ANGBAND_PH_CLAUDE_OAUTH"}); d.Allow || d.Code != DenyGrantNotAccepted {
			t.Errorf("%s: %+v", c.g.Namespace, d)
		}
	}
	// Not granted, the personal placeholder is a leak, as any other.
	g := userGrant("angband-u-a", alice, "GITHUB_TOKEN")
	if d := Authorize(p, g, time.Now(), "a", "api.anthropic.com", map[string]string{"authorization": "Bearer ANGBAND_PH_CLAUDE_OAUTH"}); d.Allow || d.Code != DenySecretNotGranted {
		t.Errorf("not granted: %+v", d)
	}
}

func TestPersonalSecretForUser(t *testing.T) {
	s := &Secret{Name: "CLAUDE_OAUTH", Personal: true, PerUser: map[string]string{alice: "v"}}
	if c := s.forUser(alice); c.Value != "v" || c.Unavailable != "" || c.PerUser != nil {
		t.Errorf("alice: %+v", c)
	}
	if c := s.forUser(bob); c.Value != "" || !strings.Contains(c.Unavailable, bob) {
		t.Errorf("bob: %+v", c)
	}
	if c := s.forUser(""); c.Value != "" || c.Unavailable == "" {
		t.Errorf("no user: %+v", c)
	}
	if s.PerUser[alice] != "v" {
		t.Error("forUser changed the catalog's secret")
	}
}

func TestPersonalScopeRefusals(t *testing.T) {
	for _, c := range []struct{ yaml, want string }{
		{`secrets: {X: {placeholder: ANGBAND_PH_X, hosts: [h], surfaces: [authorization], scope: team}}`, `scope "team"`},
		{`secrets: {X: {placeholder: ANGBAND_PH_X, hosts: [h], surfaces: [authorization], scope: user, source: {type: anthropic-wif}}}`, "has a file source, not anthropic-wif"},
	} {
		if _, err := ParseGrants([]byte(c.yaml), func(string) (string, error) { return "", nil }, Sources{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.yaml, err, c.want)
		}
	}
}

func TestGrantStoreSetsTheNamespacesUser(t *testing.T) {
	users := map[string]string{"angband-u-a": alice}
	s := NewGrantStore()
	s.UserOf = func(ns string) string { return users[ns] }
	s.Upsert(&AgentGrant{Namespace: "angband-u-a", Name: "a"})
	s.Upsert(&AgentGrant{Namespace: "angband-agents", Name: "b"})
	if g := s.Get("angband-u-a", "a"); g.User != alice {
		t.Errorf("Get: user %q", g.User)
	}
	users["angband-u-a"] = bob // the label changed: the grant follows the namespace
	if g := s.Get("angband-u-a", "a"); g.User != bob {
		t.Errorf("after the change: user %q", g.User)
	}
	for _, g := range s.All() {
		if g.User != users[g.Namespace] {
			t.Errorf("All: %s user %q", g.Namespace, g.User)
		}
	}
	if s.Get("angband-agents", "x") != nil {
		t.Error("a missing grant")
	}
}

func TestReadUserValues(t *testing.T) {
	k := &kubeletDir{t: t, dir: t.TempDir()}
	k.write(map[string]string{"GITHUB_TOKEN": "g",
		"users/" + alice + "/CLAUDE_OAUTH": "sk-alice", "users/" + bob + "/OTHER": "o", "users/not-an-id/CLAUDE_OAUTH": "x"})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if got := readUserValues(k.dir, "CLAUDE_OAUTH", log); !reflect.DeepEqual(got, map[string]string{alice: "sk-alice"}) {
		t.Errorf("%v", got)
	}
	if got := readUserValues(t.TempDir(), "CLAUDE_OAUTH", log); len(got) != 0 {
		t.Errorf("no users/: %v", got)
	}
	// The name is a file name only.
	if err := os.WriteFile(filepath.Join(k.dir, "SECRET"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readUserValues(k.dir, "../../SECRET", log); len(got) != 0 {
		t.Errorf("a path: %v", got)
	}
}

func TestWatchValuesSeesAUsersValue(t *testing.T) {
	k := &kubeletDir{t: t, dir: t.TempDir()}
	k.write(map[string]string{"GITHUB_TOKEN": "g"})
	c := startWatch(t, k.dir)
	k.write(map[string]string{"GITHUB_TOKEN": "g", "users/" + alice + "/CLAUDE_OAUTH": "sk-alice"})
	settle()
	if got := c.all(); !reflect.DeepEqual(got, [][]string{{"users/" + alice + "/CLAUDE_OAUTH"}}) {
		t.Fatalf("got %v", got)
	}
}
