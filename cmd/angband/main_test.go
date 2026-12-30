package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// kubeconfig writes a kubeconfig whose server nothing listens on: a command that reaches the cluster fails loudly.
func kubeconfig(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "config")
	err := os.WriteFile(f, []byte(`apiVersion: v1
kind: Config
current-context: test
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {token: not-a-real-token}}]
contexts:
- {name: test, context: {cluster: c, user: u}}
- {name: with-ns, context: {cluster: c, user: u, namespace: team-a}}
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestMain hides the developer's own kubeconfig: a test must not pass locally only because a context exists there
// (CI has none). A test that wants one sets KUBECONFIG or --kubeconfig itself.
func TestMain(m *testing.M) {
	os.Setenv("KUBECONFIG", filepath.Join(os.TempDir(), "angband-test-no-kubeconfig"))
	os.Unsetenv("HOME")
	os.Setenv("ANGBAND_LOGIN", filepath.Join(os.TempDir(), "angband-test-no-login.json")) // never the user's
	os.Exit(m.Run())
}

func runCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestParse(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	ttl := fs.String("ttl", "", "")
	n := fs.String("n", "", "")
	pos, err := parse(fs, []string{"o/r", "--ttl", "2h", "-n", "x"})
	if err != nil || !slices.Equal(pos, []string{"o/r"}) || *ttl != "2h" || *n != "x" {
		t.Fatalf("pos %v ttl %q n %q err %v", pos, *ttl, *n, err)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}, {"up"}, {"up", "a/b", "c/d"}, {"exec", "a"}, {"open"}, {"open", "a", "--", "x"}, {"down"}, {"extend", "a", "b"},
		{"cache"}, {"cache", "nope"}, {"cache", "rm"}, {"cache", "stats", "x"}, {"cache", "rm", "x", "--all"}, {"cache", "ls", "--all"}, {"cache", "a", "b", "c"}} {
		if code, _, errs := runCLI(t, "", args...); code != 2 || !strings.Contains(errs, "usage") {
			t.Errorf("%v: exit %d %q, want 2 and the usage", args, code, errs)
		}
	}
	cfg := kubeconfig(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"up", "not-a-repo", "--kubeconfig", cfg}, "want owner/repo"},
		{[]string{"up", "o/r;rm", "--kubeconfig", cfg}, "want owner/repo"},
		{[]string{"up", "o/r", "--name", "Bad_Name", "--kubeconfig", cfg}, "DNS label"},
		{[]string{"logs", "a", "--since", "yesterday", "--kubeconfig", cfg}, "--since"},
	} {
		if code, _, errs := runCLI(t, "", c.args...); code != 1 || !strings.Contains(errs, c.want) {
			t.Errorf("%v: exit %d %q, want 1 and %q", c.args, code, errs, c.want)
		}
	}
}

// down asks first, says where, and deletes nothing without a yes. The kubeconfig's server doesn't exist: an
// attempt to delete would fail with a connection error instead of "nothing deleted".
func TestDownAsks(t *testing.T) {
	cfg := kubeconfig(t)
	for _, answer := range []string{"", "\n", "n\n", "no\n", "maybe\n"} {
		code, _, errs := runCLI(t, answer, "down", "my-agent", "--kubeconfig", cfg)
		if code != 1 || !strings.Contains(errs, "nothing deleted") || !strings.Contains(errs, "context test, namespace angband-agents") {
			t.Errorf("answer %q: exit %d %q", answer, code, errs)
		}
		if strings.Contains(errs, "127.0.0.1") {
			t.Errorf("answer %q: it reached for the cluster: %q", answer, errs)
		}
	}
	// The control: with a yes it does go to the cluster (and fails there, since there is none).
	code, _, errs := runCLI(t, "y\n", "down", "my-agent", "--kubeconfig", cfg)
	if code != 1 || !strings.Contains(errs, "127.0.0.1") {
		t.Errorf("answer y: exit %d %q, want an attempt to reach the cluster", code, errs)
	}
}

func TestNamespaceAndContext(t *testing.T) {
	cfg := kubeconfig(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "context test, namespace angband-agents"},
		{[]string{"--context", "with-ns"}, "context with-ns, namespace team-a"},
		{[]string{"--context", "with-ns", "-n", "other"}, "context with-ns, namespace other"},
		{[]string{"--namespace", "other"}, "context test, namespace other"},
	} {
		args := append([]string{"down", "a", "--kubeconfig", cfg}, c.args...)
		if _, _, errs := runCLI(t, "", args...); !strings.Contains(errs, c.want) {
			t.Errorf("%v: %q, want %q", c.args, errs, c.want)
		}
	}
	// As kubectl: the global flags may come before the command too.
	for _, args := range [][]string{
		{"-n", "other", "--kubeconfig", cfg, "down", "a"},
		{"--namespace=other", "--kubeconfig=" + cfg, "down", "a"},
		{"--context", "with-ns", "-n", "other", "down", "a", "--kubeconfig", cfg},
	} {
		if _, _, errs := runCLI(t, "", args...); !strings.Contains(errs, "namespace other") {
			t.Errorf("%v: %q, want namespace other", args, errs)
		}
	}
	if code, _, errs := runCLI(t, "", "-n", "other"); code != 2 || !strings.Contains(errs, "usage") {
		t.Errorf("flags and no command: exit %d %q, want 2 and the usage", code, errs)
	}
	if code, _, errs := runCLI(t, "", "--ttl", "2h", "down", "a"); code != 2 || !strings.Contains(errs, "unknown command") {
		t.Errorf("a command's flag before the command: exit %d %q, want unknown command", code, errs)
	}
	// Without a login, a user command needs a kubectl flag for the kubeconfig's way (an admin's): KUBECONFIG alone
	// isn't one, and the refusal points at angband login (plans/phase-8-api-and-web.md, decision 14).
	t.Setenv("KUBECONFIG", cfg)
	if code, _, errs := runCLI(t, "", "down", "a"); code != 1 || !strings.Contains(errs, "angband login") || strings.Contains(errs, "context test,") {
		t.Errorf("no login, no kubectl flag: exit %d %q, want a refusal pointing at angband login", code, errs)
	}
	if _, _, errs := runCLI(t, "", "down", "a", "--context", "test"); !strings.Contains(errs, "context test,") {
		t.Errorf("KUBECONFIG not used: %q", errs)
	}
	if code, _, errs := runCLI(t, "", "down", "a", "--context", "missing"); code != 1 || strings.Contains(errs, "nothing deleted") {
		t.Errorf("an unknown context: exit %d %q, want a refusal before any question", code, errs)
	}
}

func TestHuman(t *testing.T) {
	for b, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536: "1.5 KiB", 16 << 30: "16.0 GiB", 20<<30 + 512<<20: "20.5 GiB"} {
		if got := human(b); got != want {
			t.Errorf("%d: %q, want %q", b, got, want)
		}
	}
}
