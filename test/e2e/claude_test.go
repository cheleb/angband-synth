//go:build e2e

package e2e

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The claude CLI's checks: stage 2 only (the real API; the stage-1 agent image has no claude).

func claudeT24(t *testing.T, pod string) {
	dir := fmt.Sprintf("/tmp/claude-%d", time.Now().Unix())
	r := E.sh(t, pod, fmt.Sprintf("mkdir -p %s && cd %s && claude -p 'Reply with exactly: angband-ok' --model %s --debug 2>%s/debug.log", dir, dir, model, dir))
	if !strings.Contains(r.stdout, "angband-ok") {
		t.Fatalf("claude -p → %q | %s", trunc(r.stdout, 200), trunc(E.sh(t, pod, "tail -c 300 "+dir+"/debug.log").stdout, 300))
	}
	t.Run("T24b claude only contacts api.anthropic.com", func(t *testing.T) {
		log := E.sh(t, pod, "cat "+dir+"/debug.log").stdout
		var others []string
		for _, u := range regexp.MustCompile(`https?://[a-zA-Z0-9.-]+`).FindAllString(log, -1) {
			if h := u[strings.Index(u, "//")+2:]; h != "api.anthropic.com" && !slices.Contains(others, h) {
				others = append(others, h)
			}
		}
		if len(others) > 0 {
			t.Fatalf("other hosts: %v", others)
		}
	})
}

func claudeT25(t *testing.T, pod string) {
	dir := fmt.Sprintf("/tmp/claude-t25-%d", time.Now().Unix())
	r := E.sh(t, pod, fmt.Sprintf("mkdir -p %s && cd %s && claude -p 'Create a file named hello.txt whose entire content is the single word angband.' --model %s --allowedTools Write --permission-mode acceptEdits >/dev/null 2>&1; cat hello.txt", dir, dir, model))
	if !strings.Contains(r.stdout, "angband") {
		t.Fatalf("hello.txt: %q", trunc(r.stdout, 200))
	}
}

func claudeT33(t *testing.T, pod string) {
	r := E.sh(t, pod, fmt.Sprintf("env | grep -c '^ANTHROPIC_API_KEY='; mkdir -p /tmp/c33 && cd /tmp/c33 && claude -p 'Reply with exactly: angband-wif-ok' --model %s 2>&1", model))
	if !strings.HasPrefix(r.stdout, "0") || !strings.Contains(r.stdout, "angband-wif-ok") {
		t.Fatalf("%q", trunc(r.stdout, 200))
	}
}
