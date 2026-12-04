//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Phase 3: ext_authz substitutes the placeholder in headers (T5–T7). Stage 1 talks REST through `gh api`; gh's
// GraphQL porcelain (gh repo view, gh issue create) runs in stage 2, against the real GitHub.
func TestPhase3(t *testing.T) {
	pod := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	start := time.Now()
	top := t // cleanups that later subtests depend on: T6's branch is T7c's pull request head

	t.Run("T5 private repo with the placeholder", func(t *testing.T) {
		if h := E.curl(t, pod, `-H "Authorization: Bearer $GITHUB_TOKEN" https://api.github.com/repos/`+E.repo); h.code != 200 {
			t.Fatalf("→ %d (401 = header not substituted)", h.code)
		}
	})
	t.Run("T5b the same without credentials", func(t *testing.T) {
		if h := E.curl(t, pod, "https://api.github.com/repos/"+E.repo); h.code != 404 {
			t.Fatalf("→ %d (want 404: the repo is private)", h.code)
		}
	})

	ts := time.Now().Format("20060102-150405")
	branch, dir := "e2e-t6-"+ts, "/tmp/repo-"+ts
	t.Run("T6 clone, commit, push with the placeholder credential", func(t *testing.T) {
		r := E.sh(t, pod, fmt.Sprintf(`git clone -q https://github.com/%s %s && cd %s && git switch -q -c %s && echo t6 > t6-%s.txt && git add . && git commit -q -m t6 && git push -q origin %s`,
			E.repo, dir, dir, branch, ts, branch))
		if r.exit != 0 {
			t.Fatalf("exit %d: %s", r.exit, trunc(r.stderr, 300))
		}
		top.Cleanup(func() { E.sh(top, pod, "cd "+dir+" && git push -q origin --delete "+branch) })
	})

	t.Run("T7a gh reads the repo", func(t *testing.T) {
		cmd := "gh api repos/" + E.repo + " --jq .name"
		if E.real {
			cmd = "gh repo view " + E.repo + " --json name -q .name"
		}
		if r := E.sh(t, pod, cmd); strings.TrimSpace(r.stdout) != "angband-spike" {
			t.Fatalf("%q exit %d %s", trunc(r.stdout, 200), r.exit, trunc(r.stderr, 200))
		}
	})

	var issue, pr string
	t.Run("T7b gh creates an issue", func(t *testing.T) {
		cmd := fmt.Sprintf(`gh api repos/%s/issues -f title="e2e T7 %s" -f body="through the egress gateway" --jq .html_url`, E.repo, ts)
		if E.real {
			cmd = fmt.Sprintf(`gh issue create -R %s --title "e2e T7 %s" --body "through the egress gateway"`, E.repo, ts)
		}
		r := E.sh(t, pod, cmd)
		issue = strings.TrimSpace(r.stdout)
		if !strings.Contains(issue, "github.com/"+E.repo+"/issues/") {
			t.Fatalf("%q %s", trunc(issue, 200), trunc(r.stderr, 200))
		}
	})
	t.Run("T7c gh creates a pull request", func(t *testing.T) {
		cmd := fmt.Sprintf(`gh api repos/%s/pulls -f title="e2e T7 %s" -f head=%s -f base=main -f body=e2e --jq .html_url`, E.repo, ts, branch)
		if E.real {
			cmd = fmt.Sprintf(`cd %s && gh pr create -R %s --head %s --title "e2e T7 %s" --body e2e`, dir, E.repo, branch, ts)
		}
		r := E.sh(t, pod, cmd)
		pr = strings.TrimSpace(r.stdout)
		if !strings.Contains(pr, "/pull/") {
			t.Fatalf("%q %s", trunc(pr, 200), trunc(r.stderr, 200))
		}
	})
	// Close what was opened (through the gateway too).
	for kind, url := range map[string]string{"issues": issue, "pulls": pr} {
		if n := url[strings.LastIndex(url, "/")+1:]; url != "" {
			E.sh(t, pod, fmt.Sprintf("gh api -X PATCH repos/%s/%s/%s -f state=closed >/dev/null", E.repo, kind, n))
		}
	}

	t.Run("T7d angband-authz logged the substitutions", func(t *testing.T) {
		n := E.count(t, start, func(l LogLine) bool {
			s, _ := l["secrets"].([]any)
			return l.Str("msg") == "allow" && len(s) == 1 && s[0] == "GITHUB_TOKEN"
		})
		if n == 0 {
			t.Fatal("no allow with secrets=[GITHUB_TOKEN]")
		}
	})
}
