// Package image tests what the agent image adds around its tools (images/agent).
package image

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// claude-wrapper.sh marks claude's first-run setup done, whose login step calls platform.claude.com, which agents can't
// reach; it keeps the rest of ~/.claude.json, leaves a file it can't read as JSON alone, and runs the real claude with
// the same arguments.
func TestClaudeWrapper(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("no jq here (the image has it)")
	}
	wrapper, _ := filepath.Abs("../../images/agent/claude-wrapper.sh")
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"real claude: $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, home string, env ...string) string {
		t.Helper()
		cmd := exec.Command(wrapper, "-p", "hello world")
		cmd.Env = append([]string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "ANGBAND_CLAUDE_BIN=" + bin, "TMPDIR=" + t.TempDir()}, env...)
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "real claude: -p hello world" {
			t.Fatalf("the wrapper: %v %q", err, out)
		}
		return home
	}
	read := func(t *testing.T, f string) map[string]any {
		t.Helper()
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s: %v %q", f, err, b)
		}
		return m
	}

	t.Run("a fresh HOME", func(t *testing.T) {
		home := run(t, t.TempDir())
		f := filepath.Join(home, ".claude.json")
		if m := read(t, f); m["hasCompletedOnboarding"] != true {
			t.Errorf("%v", m)
		}
		if st, _ := os.Stat(f); st.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, want 0600", st.Mode().Perm())
		}
	})
	t.Run("claude's own file, kept", func(t *testing.T) {
		home := t.TempDir()
		f := filepath.Join(home, ".claude.json")
		_ = os.WriteFile(f, []byte(`{"numStartups": 3, "projects": {"/workspace": {"allowedTools": []}}}`), 0o600)
		run(t, home)
		if m := read(t, f); m["hasCompletedOnboarding"] != true || m["numStartups"] != float64(3) || m["projects"] == nil {
			t.Errorf("%v", m)
		}
	})
	t.Run("CLAUDE_CONFIG_DIR", func(t *testing.T) {
		dir := t.TempDir()
		run(t, t.TempDir(), "CLAUDE_CONFIG_DIR="+dir)
		if m := read(t, filepath.Join(dir, ".claude.json")); m["hasCompletedOnboarding"] != true {
			t.Errorf("%v", m)
		}
	})
	t.Run("not JSON: left alone", func(t *testing.T) {
		home := t.TempDir()
		f := filepath.Join(home, ".claude.json")
		_ = os.WriteFile(f, []byte("not json"), 0o600)
		run(t, home)
		if b, _ := os.ReadFile(f); string(b) != "not json" {
			t.Errorf("%q", b)
		}
	})
}
