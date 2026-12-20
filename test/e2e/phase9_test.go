//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cheleb/angband-synth/internal/agent"
)

func iso(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }

// zen is an authenticated /zen (the placeholder in Authorization): "403" only for angband-authz's denies.
func zen(t *testing.T, pod string) string {
	h := E.curl(t, pod, `-H "Authorization: token $GH_TOKEN" https://api.github.com/zen`)
	if _, ours := DenyReason(h.body); h.code == 403 && !ours {
		return "403-upstream"
	}
	return fmt.Sprint(h.code)
}

// untilZen returns how long until zen answers want (ok=false after 30 s).
func untilZen(t *testing.T, pod, want string) (time.Duration, bool) {
	t0 := time.Now()
	ok := eventually(30*time.Second, 250*time.Millisecond, func() bool { return zen(t, pod) == want })
	return time.Since(t0), ok
}

// Phase 9: the AgentGrant CRD and a long-lived agent per repository (T59–T65).
func TestPhase9(t *testing.T) {
	top := t // cleanups that must outlive a subtest (grants and agents used by later subtests)
	pod := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	// The agents are run with the CLI by a user, logged in: through angband-api, in their own namespace (phase 8,
	// step 4b). The kubeconfig's way is the admins' (T80 checks it refuses someone without the Roles).
	op, _ := apiUser(t, apiConnect(t), "e2e-alice", aliceID)
	_, rw := appPods(t)

	t.Run("T59 the API server refuses malformed grants", func(t *testing.T) {
		api := []string{"api.github.com"}
		if err := E.dryRunGrant(t, "t59-ok", map[string]any{"secrets": []string{"GITHUB_TOKEN"}, "hosts": api}); err != nil {
			t.Fatalf("T59-: a valid grant was refused: %v", err)
		}
		many := make([]string, 33)
		for i := range many {
			many[i] = fmt.Sprintf("S%d", i)
		}
		for name, spec := range map[string]map[string]any{
			"hosts-empty":       {"secrets": []string{}, "hosts": []string{}},
			"host-scheme":       {"secrets": []string{}, "hosts": []string{"https://api.github.com"}},
			"secret-lower":      {"secrets": []string{"github_token"}, "hosts": api},
			"too-many":          {"secrets": many, "hosts": api},
			"scope-not-granted": {"secrets": []string{}, "hosts": api, "scopes": map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []string{"angband-spike"}}}},
			"bad-date":          {"secrets": []string{}, "hosts": api, "expiresAt": "tomorrow"},
		} {
			if E.dryRunGrant(t, "t59", spec) == nil {
				t.Errorf("%s was accepted", name)
			}
		}
		if E.dryRunGrant(t, "Bad_Name", map[string]any{"secrets": []string{}, "hosts": api}) == nil {
			t.Error("Bad_Name was accepted")
		}
	})

	// Scoped: an App secret is (decision 33, step 13c).
	ro := map[string]any{"secrets": []string{"GITHUB_APP_RO"}, "hosts": []string{"api.github.com"},
		"scopes": map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []string{"angband-spike"}}}}
	t.Run("T60 status: an unknown secret, then fixed", func(t *testing.T) {
		E.grant(top, "t60", map[string]any{"secrets": []string{"NOPE"}, "hosts": []string{"api.github.com"}})
		p := E.agent(t, "agent-t60", "t60", agentOpts{github: "ANGBAND_PH_GITHUB_APP_RO"})
		t.Cleanup(func() { E.deletePod(t, p) })
		if s := E.waitAccepted(t, "t60", "False/UnknownSecret"); s != "False/UnknownSecret" {
			t.Fatalf("status %s", s)
		}
		E.expectDeny(t, E.curl(t, p, `-H "Authorization: token $GH_TOKEN" https://api.github.com/zen`), "t60", "not accepted (UnknownSecret)")
		E.grant(t, "t60", ro)
		if s := E.waitAccepted(t, "t60", "True/Valid"); s != "True/Valid" {
			t.Fatalf("fixed: status %s", s)
		}
		if _, ok := untilZen(t, p, "200"); !ok {
			t.Fatal("fixed: not 200")
		}

		t.Run("T61 delete and recreate", func(t *testing.T) {
			E.deleteGrant(t, "t60")
			r1, ok1 := untilZen(t, p, "403")
			E.grant(top, "t60", ro)
			r2, ok2 := untilZen(t, p, "200")
			if !ok1 || !ok2 {
				t.Fatalf("revoke %v (%s), restore %v (%s)", ok1, r1, ok2, r2)
			}
			t.Logf("403 after %.1fs, 200 again after %.1fs", r1.Seconds(), r2.Seconds())
		})
		t.Run("T62 expiry, then extension", func(t *testing.T) {
			E.patchGrant(t, "t60", map[string]any{"expiresAt": iso(15 * time.Second)})
			time.Sleep(time.Second)
			e1 := zen(t, p)
			t0 := time.Now()
			if !eventually(40*time.Second, 250*time.Millisecond, func() bool { return zen(t, p) == "403" }) {
				t.Fatal("not expired 40 s later")
			}
			if l := E.lastDeny(t, t0, "t60"); l == nil || !strings.Contains(l.Str("reason"), "expired") {
				t.Fatalf("deny: %v", l)
			}
			E.patchGrant(t, "t60", map[string]any{"expiresAt": iso(time.Hour)})
			if _, ok := untilZen(t, p, "200"); !ok || e1 != "200" {
				t.Fatalf("before expiry %s; extended: %v", e1, ok)
			}
		})
	})

	t.Run("T64 who may manage grants", func(t *testing.T) {
		def := "system:serviceaccount:" + E.ns + ":default"
		az := "system:serviceaccount:" + E.egress + ":angband-authz"
		got := fmt.Sprint(E.canI(t, def, "create", E.ns, "agentgrants", ""), E.canI(t, az, "update", E.ns, "agentgrants", ""),
			E.canI(t, az, "update", E.ns, "agentgrants", "status"), E.canI(t, az, "list", E.ns, "agentgrants", ""))
		if got != "false false true true" {
			t.Fatalf("default create, authz update, authz update status, authz list = %s (want false false true true)", got)
		}
		if r := E.sh(t, pod, "ls /var/run/secrets/kubernetes.io/serviceaccount"); !strings.Contains(r.stderr, "No such file") {
			t.Fatalf("the agent pod has a service account token? %q %q", trunc(r.stdout, 200), trunc(r.stderr, 200))
		}
	})

	repo, other := "angband-spike", "angband-spike-other"
	t.Run("T63 a long-lived agent per repository", func(t *testing.T) {
		t0 := time.Now()
		a := agentUp(t, top, op, repo)
		t.Logf("up in %.0fs", time.Since(t0).Seconds())
		if n := E.count(t, t0, denyFor(repo)); n != 0 {
			t.Errorf("%d denies while starting", n)
		}
		a.sh(t, "echo t63-state > /workspace/t63.txt")
		if w := a.sh(t, "cat /workspace/t63.txt"); strings.TrimSpace(w.stdout) != "t63-state" {
			t.Fatalf("state: %q", trunc(w.stdout, 200))
		}
		if E.real {
			a.sh(t, fmt.Sprintf(`claude -p "Remember this code word: angband-t63-kiwi. Reply with just OK." --model %s`, model))
			if m := a.sh(t, fmt.Sprintf(`claude -p --continue "What code word did I ask you to remember? Reply with just the word." --model %s`, model)); !strings.Contains(m.stdout, "angband-t63-kiwi") {
				t.Errorf("claude --continue: %q", trunc(m.stdout, 80))
			}
		}
		ip1 := E.podIP(t, op.ns, a.pod)
		E.replacePod(t, op.ns, a.pod)
		ip2 := E.podIP(t, op.ns, a.pod)
		w2 := a.sh(t, "cat /workspace/t63.txt")
		c3 := a.sh(t, fmt.Sprintf(`curl -s -o /dev/null -w "%%{http_code}" -m 20 -H "Authorization: token $GH_TOKEN" https://api.github.com/repos/%s`, E.repo))
		p3 := a.sh(t, "git pull -q && echo pulled")
		if strings.TrimSpace(w2.stdout) != "t63-state" || ip1 == ip2 || c3.stdout != "200" || !strings.Contains(p3.stdout, "pulled") {
			t.Fatalf("after a restart (%s → %s): workspace %q, API %s, pull %q %s", ip1, ip2, trunc(w2.stdout, 100), trunc(c3.stdout, 100), trunc(p3.stdout, 100), trunc(p3.stderr, 100))
		}
	})

	t.Run("T65 each repository agent reads only its repository", func(t *testing.T) {
		agents := map[string]repoAgent{repo: {name: repo, pod: "agent-" + repo + "-0", u: op}, other: agentUp(t, top, op, other)}
		if _, err := E.kc.CoreV1().Pods(op.ns).Get(bg(t), agents[repo].pod, metav1.GetOptions{}); err != nil {
			agents[repo] = agentUp(t, top, op, repo)
		}
		owner := strings.Split(E.repo, "/")[0]
		var rr []string
		for _, a := range []string{repo, other} {
			for _, r := range []string{repo, other} {
				rr = append(rr, agents[a].sh(t, fmt.Sprintf(`curl -s -o /dev/null -w "%%{http_code}" -m 20 -H "Authorization: token $GH_TOKEN" https://api.github.com/repos/%s/%s`, owner, r)).stdout)
			}
		}
		// spike-6 has the same scope as the agent angband-spike: its request reuses that token, no new mint.
		before := E.count(t, time.Now().Add(-time.Hour), minted("GITHUB_APP_RW"))
		E.ghCode(t, rw, "/repos/"+E.repo)
		after := E.count(t, time.Now().Add(-time.Hour), minted("GITHUB_APP_RW"))
		var scopes []string
		for _, l := range E.authzLogs(t, time.Now().Add(-time.Hour)) {
			if minted("GITHUB_APP_RW")(l) {
				if s := fmt.Sprint(l["repositories"]); !slices.Contains(scopes, s) {
					scopes = append(scopes, s)
				}
			}
		}
		E.grant(t, "t65", map[string]any{"secrets": []string{"GITHUB_APP_RO"}, "hosts": []string{"api.github.com"},
			"scopes": map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []string{"not-in-ceiling"}}}})
		s65 := E.waitAccepted(t, "t65", "False/ScopeNotAllowed")
		if got := strings.Join(rr, " "); got != "200 404 404 200" || after != before ||
			!slices.Contains(scopes, "[angband-spike]") || !slices.Contains(scopes, "[angband-spike-other]") || s65 != "False/ScopeNotAllowed" {
			t.Fatalf("reads [%s] (want 200 404 404 200), mints %d→%d, scopes %v, out-of-ceiling scope %s", got, before, after, scopes, s65)
		}
	})

	cliChecks(t, top, op, repo, other)

	t.Run("T63b down: the grant and the workspace go", func(t *testing.T) {
		for _, r := range []string{repo, other} {
			if _, err := E.kc.AppsV1().StatefulSets(op.ns).Get(bg(t), "agent-"+r, metav1.GetOptions{}); err != nil {
				t.Fatalf("agent %s isn't up: nothing to take down (%v)", r, err)
			}
			t0 := time.Now()
			if d := op.run(t, "", "down", r, "--yes"); d.code != 0 {
				t.Fatalf("angband down %s: %s", r, d)
			}
			gone, pvc := downWait(t, op.ns, r)
			if !gone || !pvc {
				t.Fatalf("%s: grant gone %v, workspace gone %v", r, gone, pvc)
			}
			t.Logf("%s: down in %.1fs", r, time.Since(t0).Seconds())
		}
	})
}

// repoAgent is a long-lived agent for one repository, run by a user with the CLI.
type repoAgent struct {
	name, pod string
	u         user
}

// sh runs a script in the agent, in its clone, with angband exec.
func (a repoAgent) sh(t *testing.T, script string) result {
	t.Helper()
	r := a.u.run(t, "", "exec", a.name, "-T", "--", "sh", "-c", script)
	return result{stdout: r.stdout, stderr: r.stderr, exit: r.code}
}

// agentUp starts the agent with angband up, as the user; its removal is a cleanup of top (with the tests' own
// rights, so it happens even if the CLI is broken).
func agentUp(t, top *testing.T, u user, repo string) repoAgent {
	t.Helper()
	name, err := agent.Name(repo)
	if err != nil {
		t.Fatal(err)
	}
	top.Cleanup(func() { agentDown(top, u.ns, repo) }) // before up: a start that fails half-way leaves nothing behind
	owner := strings.Split(E.repo, "/")[0]
	// The operator's, in the shared namespace: no one's subscription, so the organization's access (step 15d).
	if r := u.run(t, "", "up", owner+"/"+repo, "--ttl", "8h", "--anthropic", "federated"); r.code != 0 {
		t.Fatalf("angband up: %s", r)
	}
	return repoAgent{name: name, pod: agent.PodName(name), u: u}
}

// agents is internal/agent's client, with the tests' (admin) rights.
func (e *env) agents(t *testing.T) *agent.Client {
	return &agent.Client{KC: e.kc, Dyn: e.dyn, REST: e.cfg, Namespace: e.ns, Progress: func(f string, a ...any) { t.Logf(f, a...) }}
}

// agentDown deletes the agent in ns with the tests' rights, and reports whether its grant and workspace went.
func agentDown(t *testing.T, ns, repo string) (grantGone, workspaceGone bool) {
	name := strings.ToLower(repo)
	ac := E.agents(t)
	ac.Namespace = ns
	if err := ac.Down(bg(t), name, false); err != nil && !strings.Contains(err.Error(), "not found") {
		t.Errorf("down %s: %v", name, err)
	}
	return downWait(t, ns, name)
}

// downWait reports whether the agent's grant (garbage-collected) and workspace volume (retention policy, once the
// pod is gone) went.
func downWait(t *testing.T, ns, name string) (grantGone, workspaceGone bool) {
	grantGone = eventually(30*time.Second, 250*time.Millisecond, func() bool { return E.acceptedIn(t, ns, name) == "missing" })
	workspaceGone = eventually(2*time.Minute, time.Second, func() bool {
		l, err := E.kc.CoreV1().PersistentVolumeClaims(ns).List(bg(t), metav1.ListOptions{LabelSelector: "angband.io/agent=" + name})
		return err == nil && len(l.Items) == 0
	})
	return grantGone, workspaceGone
}
