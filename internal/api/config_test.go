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
`

func TestParseConfig(t *testing.T) {
	c, err := ParseConfig([]byte(testAPIConfig))
	if err != nil {
		t.Fatal(err)
	}
	if c.GitHub.URL != "https://github.com" || c.GitHub.APIURL != "https://api.github.com" {
		t.Errorf("GitHub's defaults: %+v", c.GitHub)
	}

	bad := map[string][2]string{
		"no client id":      {"github: {clientId: Iv1.test}", "github: {}"},
		"an unknown field":  {"tokenTTL: 2h", "tokenTTL: 2h\ncolour: blue"},
		"a short token TTL": {"tokenTTL: 2h", "tokenTTL: 30s"},
		"not a version":     {"angband-cli: 1.2.0", "angband-cli: latest"},
		"users (they're the cluster's User objects)": {"tokenTTL: 2h", "tokenTTL: 2h\nusers: []"},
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

// A changed file is read again; one that no longer parses keeps the last good one.
func TestConfigFileReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(testAPIConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := LoadConfigFile(path, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(path, []byte(strings.Replace(testAPIConfig, "tokenTTL: 2h", "tokenTTL: 3h", 1)), 0o600)
	f.reload()
	if f.Get().TokenTTL != "3h" {
		t.Errorf("tokenTTL %s after the change", f.Get().TokenTTL)
	}
	_ = os.WriteFile(path, []byte("github: ["), 0o600)
	f.reload()
	if f.Get().TokenTTL != "3h" {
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
