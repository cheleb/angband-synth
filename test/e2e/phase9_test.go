//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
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

	ro := map[string]any{"secrets": []string{"GITHUB_APP_RO"}, "hosts": []string{"api.github.com"}}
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
		a := agentUp(t, top, repo)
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
		ip1 := E.podIP(t, E.ns, a.pod)
		E.replacePod(t, a.pod)
		ip2 := E.podIP(t, E.ns, a.pod)
		w2 := a.sh(t, "cat /workspace/t63.txt")
		c3 := a.sh(t, fmt.Sprintf(`curl -s -o /dev/null -w "%%{http_code}" -m 20 -H "Authorization: token $GH_TOKEN" https://api.github.com/repos/%s`, E.repo))
		p3 := a.sh(t, "git pull -q && echo pulled")
		if strings.TrimSpace(w2.stdout) != "t63-state" || ip1 == ip2 || c3.stdout != "200" || !strings.Contains(p3.stdout, "pulled") {
			t.Fatalf("after a restart (%s → %s): workspace %q, API %s, pull %q %s", ip1, ip2, trunc(w2.stdout, 100), trunc(c3.stdout, 100), trunc(p3.stdout, 100), trunc(p3.stderr, 100))
		}
	})

	t.Run("T65 each repository agent reads only its repository", func(t *testing.T) {
		agents := map[string]repoAgent{repo: {name: repo, pod: "agent-" + repo + "-0"}, other: agentUp(t, top, other)}
		if _, err := E.kc.CoreV1().Pods(E.ns).Get(bg(t), agents[repo].pod, metav1.GetOptions{}); err != nil {
			agents[repo] = agentUp(t, top, repo)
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

	t.Run("T63b down: the grant and the workspace go", func(t *testing.T) {
		for _, r := range []string{repo, other} {
			if _, err := E.kc.AppsV1().StatefulSets(E.ns).Get(bg(t), "agent-"+r, metav1.GetOptions{}); err != nil {
				t.Fatalf("agent %s isn't up: nothing to take down (%v)", r, err)
			}
			t0 := time.Now()
			gone, pvc := agentDown(t, r)
			if !gone || !pvc {
				t.Fatalf("%s: grant gone %v, workspace gone %v", r, gone, pvc)
			}
			t.Logf("%s: down in %.1fs", r, time.Since(t0).Seconds())
		}
	})
}

// repoAgent is a long-lived agent for one repository (the spike's scripts/agent.sh): a StatefulSet with a
// workspace volume, and its AgentGrant (GITHUB_APP_RW scoped to the repo, federated Anthropic), owned by it.
type repoAgent struct{ name, pod string }

// sh runs a script in the agent, in its clone.
func (a repoAgent) sh(t *testing.T, script string) result {
	t.Helper()
	return E.exec(t, E.ns, a.pod, "sh", "-c", `cd "/workspace/`+a.name+`" 2>/dev/null || cd /workspace; `+script)
}

// agentUp starts the agent; its removal is a cleanup of top.
func agentUp(t, top *testing.T, repo string) repoAgent {
	t.Helper()
	name, sts := strings.ToLower(repo), "agent-"+strings.ToLower(repo)
	a := repoAgent{name: name, pod: sts + "-0"}
	labels := map[string]string{"app": "angband-agent", "angband.io/agent": name}
	// 1. The grant first, accepted before the agent starts: it never sees a 403.
	g := map[string]any{"secrets": []string{"GITHUB_APP_RW", "ANTHROPIC_FEDERATED"}, "hosts": []string{"github.com", "api.github.com", "api.anthropic.com"},
		"expiresAt": iso(8 * time.Hour), "scopes": map[string]any{"GITHUB_APP_RW": map[string]any{"repositories": []string{repo}}}}
	E.grant(top, name, g)
	if _, err := E.dyn.Resource(agentGrantGVR).Namespace(E.ns).Patch(bg(t), name, types.MergePatchType,
		[]byte(fmt.Sprintf(`{"metadata":{"labels":{"app":"angband-agent","angband.io/agent":%q}}}`, name)), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if s := E.waitAccepted(t, name, "True/Valid"); s != "True/Valid" {
		t.Fatalf("grant %s: %s", name, s)
	}
	// 2. The agent: the test agent pod, with a workspace volume holding the clone and HOME.
	pod := E.agentPod(t, a.pod, name, agentOpts{anthropicFederated: true, github: "ANGBAND_PH_GITHUB_APP_RW"})
	spec := pod.Spec
	c := &spec.Containers[0]
	c.Env = slices.DeleteFunc(c.Env, func(e corev1.EnvVar) bool { return e.Name == "HOME" })
	c.Env = append(c.Env, corev1.EnvVar{Name: "HOME", Value: "/workspace/home"})
	c.VolumeMounts = slices.DeleteFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == "home" })
	c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: "workspace", MountPath: "/workspace"})
	c.Command = []string{"sh", "-c", `mkdir -p /workspace/home; trap "exit 0" TERM; sleep infinity & wait`}
	spec.Volumes = slices.DeleteFunc(spec.Volumes, func(v corev1.Volume) bool { return v.Name == "home" })
	set := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: sts, Namespace: E.ns, Labels: labels},
		Spec: appsv1.StatefulSetSpec{
			Replicas: ptr.To[int32](1), ServiceName: "angband-agents",
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"angband.io/agent": name}},
			PersistentVolumeClaimRetentionPolicy: &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
				WhenDeleted: appsv1.DeletePersistentVolumeClaimRetentionPolicyType, WhenScaled: appsv1.RetainPersistentVolumeClaimRetentionPolicyType},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: spec},
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{{
				ObjectMeta: metav1.ObjectMeta{Name: "workspace", Labels: labels},
				Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}},
			}},
		},
	}
	created, err := E.kc.AppsV1().StatefulSets(E.ns).Create(bg(t), set, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	top.Cleanup(func() { agentDown(top, repo) })
	// 3. The StatefulSet owns the grant: deleting the agent deletes its grant (garbage collection).
	owner := fmt.Sprintf(`{"metadata":{"ownerReferences":[{"apiVersion":"apps/v1","kind":"StatefulSet","name":%q,"uid":%q}]}}`, sts, created.UID)
	if _, err := E.dyn.Resource(agentGrantGVR).Namespace(E.ns).Patch(bg(t), name, types.MergePatchType, []byte(owner), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if !eventually(3*time.Minute, time.Second, func() bool {
		p, err := E.kc.CoreV1().Pods(E.ns).Get(bg(t), a.pod, metav1.GetOptions{})
		return err == nil && slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool { return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue })
	}) {
		t.Fatalf("agent %s not ready", name)
	}
	// 4. The clone, once (the workspace persists).
	owner = strings.Split(E.repo, "/")[0]
	if r := a.sh(t, fmt.Sprintf("cd /workspace && { [ -d %s/.git ] || git clone -q https://github.com/%s/%s %s; } && git -C %s log --oneline -1", repo, owner, repo, repo, repo)); r.exit != 0 {
		t.Fatalf("clone: %s", trunc(r.stderr, 200))
	}
	return a
}

// agentDown deletes the agent's StatefulSet and reports whether its grant (garbage-collected) and its
// workspace volume (retention policy, once the pod is gone) went.
func agentDown(t *testing.T, repo string) (grantGone, workspaceGone bool) {
	name := strings.ToLower(repo)
	err := E.kc.AppsV1().StatefulSets(E.ns).Delete(bg(t), "agent-"+name, metav1.DeleteOptions{PropagationPolicy: ptr.To(metav1.DeletePropagationBackground)})
	if err != nil && !strings.Contains(err.Error(), "not found") {
		t.Errorf("delete agent %s: %v", name, err)
	}
	grantGone = eventually(30*time.Second, 250*time.Millisecond, func() bool { return E.accepted(t, name) == "missing" })
	workspaceGone = eventually(2*time.Minute, time.Second, func() bool {
		l, err := E.kc.CoreV1().PersistentVolumeClaims(E.ns).List(bg(t), metav1.ListOptions{LabelSelector: "angband.io/agent=" + name})
		return err == nil && len(l.Items) == 0
	})
	return grantGone, workspaceGone
}
