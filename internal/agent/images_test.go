package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFullImage(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	for in, want := range map[string]string{
		"angband-agent-claude:dev":                         "docker.io/library/angband-agent-claude:dev",
		" angband-agent-claude ":                           "docker.io/library/angband-agent-claude:latest",
		"docker.io/angband-agent-claude:dev":               "docker.io/library/angband-agent-claude:dev",
		"index.docker.io/library/angband-agent-claude:dev": "docker.io/library/angband-agent-claude:dev",
		"cheleb/agent:1":                                   "docker.io/cheleb/agent:1",
		"ghcr.io/cheleb/angband-agent-claude@" + d:         "ghcr.io/cheleb/angband-agent-claude@" + d,
		"ghcr.io/cheleb/angband-agent-claude:main@" + d:    "ghcr.io/cheleb/angband-agent-claude:main@" + d,
		"localhost:5000/agent:1":                           "localhost:5000/agent:1",
		"localhost/agent":                                  "localhost/agent:latest",
		"registry:5000/team/agent":                         "registry:5000/team/agent:latest",
	} {
		if got, err := FullImage(in); err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", in, got, err, want)
		}
		if got, err := FullImage(want); err != nil || got != want {
			t.Errorf("a full name changed: %q, %v", got, err)
		}
	}
	for _, in := range []string{"", "Agent:1", "a b", "ghcr.io/", "ghcr.io//x:1", "x:", "x@sha256:abc", "x@", "ghcr.io/x/../y:1", "-x/y:1", "https://ghcr.io/x/y", "x:1:2", "ghcr.io/x:" + strings.Repeat("t", 129), "x\ny:1"} {
		if got, err := FullImage(in); err == nil {
			t.Errorf("%q: taken as %q", in, got)
		}
	}
}

func TestImageObjectName(t *testing.T) {
	a, b := ImageObjectName("docker.io/library/angband-agent-claude:dev"), ImageObjectName("ghcr.io/x/angband-agent-claude:dev")
	if a == b || !strings.HasPrefix(a, "angband-agent-claude-dev-") {
		t.Errorf("%s, %s", a, b)
	}
	for _, n := range []string{a, b, ImageObjectName("ghcr.io/x/" + strings.Repeat("long-", 30) + "y:V1.0_x")} {
		if !harnessNameRE.MatchString(n) {
			t.Errorf("%q isn't a DNS label", n)
		}
	}
}

func TestImageAllowed(t *testing.T) {
	for _, x := range []struct {
		entry, image string
		want         bool
	}{
		{"ghcr.io/cheleb", "ghcr.io/cheleb/agent:1", true},
		{"ghcr.io/cheleb", "ghcr.io/cheleb/deep/agent:1", true},
		{"ghcr.io/cheleb", "ghcr.io/cheleb-evil/agent:1", false},
		{"ghcr.io/cheleb/agent", "ghcr.io/cheleb/agent:1", true},
		{"ghcr.io/cheleb/agent", "ghcr.io/cheleb/agent@sha256:" + strings.Repeat("a", 64), true},
		{"ghcr.io/cheleb/agent", "ghcr.io/cheleb/agent-evil:1", false},
		{"ghcr.io", "ghcr.io/x/y:1", true},
		{"ghcr.io", "ghcr.io.evil.test/x/y:1", false},
		{"ghcr.io", "ghcr.io:8443/x/y:1", false},
		{"localhost", "localhost:5000/x:1", false},
	} {
		if got := ImageAllowed([]string{"quay.io/z", x.entry}, x.image); got != x.want {
			t.Errorf("%s from %s: %v", x.image, x.entry, got)
		}
	}
	if !ImageAllowed(nil, "evil.test/x:1") {
		t.Error("no registry listed allows any")
	}
}

// The inspection's command, run by a shell on directories that stand for an image's.
func TestInspectImage(t *testing.T) {
	for _, x := range []struct {
		name, contract string
		programs       []string
		want           string // the harnesses, or the refusal
	}{
		{"one harness", "2\n", []string{"antigravity"}, "antigravity"},
		{"two, sorted", "2", []string{"claude", "antigravity"}, "antigravity claude"},
		{"none", "2\n", nil, "has no harness"},
		{"version 1", "1\n", nil, "names no harness"},
		{"another version", "99\n", []string{"claude"}, "contract version 99"},
		{"no number", "two\n", []string{"claude"}, "unreadable contract version"},
		{"no contract", "", []string{"claude"}, "declares no agent image contract"},
		{"a name that isn't one", "2\n", []string{"Bad Name", "claude"}, "claude"},
	} {
		dir := t.TempDir()
		c := InspectImage()
		out := filepath.Join(dir, "out")
		must := func(err error) {
			if err != nil {
				t.Fatal(err)
			}
		}
		if x.contract != "" {
			must(os.WriteFile(filepath.Join(dir, "contract"), []byte(x.contract), 0o600))
		}
		must(os.Mkdir(filepath.Join(dir, "harnesses"), 0o700))
		must(os.WriteFile(filepath.Join(dir, "harnesses", "not-a-program"), nil, 0o600))
		for _, p := range x.programs {
			must(os.WriteFile(filepath.Join(dir, "harnesses", p), nil, 0o700)) //nolint:gosec // a program
		}
		cmd := exec.Command(c[0], c[1], strings.ReplaceAll(c[2], "/dev/termination-log", out), filepath.Join(dir, "contract"), filepath.Join(dir, "harnesses")) //nolint:gosec // our own script
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", x.name, err, b)
		}
		msg, _ := os.ReadFile(out) //nolint:gosec // the test's
		got, err := ParseInspection(string(msg))
		said := strings.Join(got.Harnesses, " ")
		if err != nil {
			said = err.Error()
		}
		if err == nil && said != x.want || err != nil && !strings.Contains(said, x.want) {
			t.Errorf("%s: %q, want %q (message %q)", x.name, said, x.want, msg)
		}
	}
	if got, err := ParseInspection("harness=claude\nnonsense\nharness=claude\ncontract=2\n"); err != nil || !slices.Equal(got.Harnesses, []string{"claude"}) {
		t.Errorf("%+v, %v", got, err)
	}
}
