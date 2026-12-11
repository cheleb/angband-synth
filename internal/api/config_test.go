package api

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testAPIConfig = `
github: {clientId: Iv1.test}
tokenTTL: 2h
minClientVersions: {angband-cli: 1.2.0}
personalSecrets: [CLAUDE_OAUTH]
users:
- {id: a11ce000-0000-4000-8000-000000000001, github: alice, githubId: 1001, kube: {user: alice@example.com}}
- {id: b0b00000-0000-4000-8000-000000000002, github: bob, githubId: 1002, kube: {group: team-bob}}
`

func TestParseConfig(t *testing.T) {
	c, err := ParseConfig([]byte(testAPIConfig))
	if err != nil {
		t.Fatal(err)
	}
	if c.GitHub.URL != "https://github.com" || c.GitHub.APIURL != "https://api.github.com" {
		t.Errorf("GitHub's defaults: %+v", c.GitHub)
	}
	if u := c.UserByGitHubID(1002); u == nil || u.GitHub != "bob" {
		t.Errorf("UserByGitHubID(1002) = %+v", u)
	}
	if c.UserByGitHubID(9) != nil || c.UserByID("nobody") != nil {
		t.Error("found a user who isn't there")
	}

	bad := map[string][2]string{
		"no client id":       {"github: {clientId: Iv1.test}", "github: {}"},
		"an unknown field":   {"tokenTTL: 2h", "tokenTTL: 2h\ncolour: blue"},
		"a short token TTL":  {"tokenTTL: 2h", "tokenTTL: 30s"},
		"not a version":      {"angband-cli: 1.2.0", "angband-cli: latest"},
		"an id not a UUID":   {"id: a11ce000-0000-4000-8000-000000000001", "id: alice"},
		"an id twice":        {"id: b0b00000-0000-4000-8000-000000000002", "id: a11ce000-0000-4000-8000-000000000001"},
		"no githubId":        {"githubId: 1001, ", ""},
		"a githubId twice":   {"githubId: 1002", "githubId: 1001"},
		"kube: neither":      {"kube: {user: alice@example.com}", "kube: {}"},
		"kube: both":         {"kube: {group: team-bob}", "kube: {group: team-bob, user: bob}"},
		"an upper-case UUID": {"id: a11ce000-0000-4000-8000-000000000001", "id: A11CE000-0000-4000-8000-000000000001"},
	}
	for name, r := range bad {
		if !strings.Contains(testAPIConfig, r[0]) {
			t.Fatalf("%s: %q not in the config", name, r[0])
		}
		if _, err := ParseConfig([]byte(strings.Replace(testAPIConfig, r[0], r[1], 1))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A user removed from the file is gone at the next read; a file that no longer parses keeps the last good one.
func TestConfigFileReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(testAPIConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := LoadConfigFile(path, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Get().Users) != 2 {
		t.Fatalf("users: %d", len(f.Get().Users))
	}
	i := strings.Index(testAPIConfig, "- {id: b0b0")
	_ = os.WriteFile(path, []byte(testAPIConfig[:i]), 0o600)
	f.reload()
	if f.Get().UserByID("b0b00000-0000-4000-8000-000000000002") != nil {
		t.Error("bob still there after his removal")
	}
	_ = os.WriteFile(path, []byte("users: ["), 0o600)
	f.reload()
	if f.Get().UserByID("a11ce000-0000-4000-8000-000000000001") == nil {
		t.Error("a broken file replaced the last good configuration")
	}
}

func TestVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{{"1.2.3", "1.2.3", 0}, {"v1.10.0", "1.9.9", 1}, {"1.2.0-rc.1", "1.2.0", 0}, {"0.9.0", "1.0.0", -1}}
	for _, c := range cases {
		a, okA := parseVersion(c.a)
		b, okB := parseVersion(c.b)
		if !okA || !okB || compareVersions(a, b) != c.want {
			t.Errorf("compare(%s, %s) = %d, want %d", c.a, c.b, compareVersions(a, b), c.want)
		}
	}
	for _, s := range []string{"1.2", "a.b.c", "", "1.-2.3"} {
		if _, ok := parseVersion(s); ok {
			t.Errorf("parseVersion(%q): ok", s)
		}
	}
}
