//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/cheleb/angband-synth/internal/agent"
)

// Runs as the labeller (plans/phase-7g-users.md, steps 4–5): deploy/values/e2e.yaml's angband:e2e-me trigger runs as
// the label's author. The fake GitHub's writers: e2e-alice (a user) and e2e-dan (not one).
const (
	aliceWriter = "writer-token-e2e-alice"
	danWriter   = "writer-token-e2e-dan"
)

func TestLabeller(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only")
	}
	aliceNS := agent.UserNamespace(aliceID)
	jobsIn := func(t *testing.T, ns string, n int) []string {
		l, err := E.kc.BatchV1().Jobs(ns).List(bg(t), metav1.ListOptions{LabelSelector: fmt.Sprintf("angband.io/created-by=angband-controller,angband.io/issue=%d", n)})
		if err != nil {
			t.Fatal(err)
		}
		bornMu.Lock()
		born := bornOf[fmt.Sprintf("%s#%d", E.repo, n)]
		bornMu.Unlock()
		var out []string
		for _, j := range l.Items {
			if j.CreationTimestamp.After(born) {
				out = append(out, j.Name+" user="+j.Labels["angband.io/user"])
			}
		}
		return out
	}

	t.Run("T118a Alice's label: the run is hers, in her namespace", func(t *testing.T) {
		n := E.newIssue(t, "T118a labelled by a user")
		E.labelIssue(t, aliceWriter, n, "angband:e2e-me")
		s := E.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
		if !hasComment(s, "as @e2e-alice, in their namespace") || !hasComment(s, "succeeded") {
			t.Errorf("comments %q", s.comments)
		}
		if slices.ContainsFunc(s.comments, func(c string) bool { return strings.Contains(c, aliceID) }) {
			t.Errorf("a comment names Alice's id: %q", s.comments)
		}
		j := jobsIn(t, aliceNS, n)
		if len(j) != 1 || !strings.HasSuffix(j[0], "user="+aliceID) {
			t.Fatalf("Jobs in Alice's namespace: %v, want one with her user label", j)
		}
		// T152b: with no preference, the cluster's default, her subscription (step 15d).
		if s := E.grantSecrets(t, aliceNS, strings.Fields(j[0])[0]); !strings.Contains(s, "CLAUDE_OAUTH") || strings.Contains(s, "ANTHROPIC_FEDERATED") {
			t.Errorf("her run's grant holds %s, want her subscription", s)
		}
		if j := E.issueJobsIn(t, E.ns, n); len(j) != 0 {
			t.Errorf("%d Jobs in the shared namespace, want none", len(j))
		}
	})

	t.Run("T118d the policies hold a run's user label to its namespace's", func(t *testing.T) {
		_, dyn := controllerClients(t)
		exp := time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339)
		create := func(ns, user string) error {
			labels := map[string]any{"angband.io/created-by": "angband-controller"}
			if user != "" {
				labels["angband.io/user"] = user
			}
			u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
				"metadata": map[string]any{"name": "t118-run-ab12c", "namespace": ns, "labels": labels},
				"spec": map[string]any{"secrets": []any{"GITHUB_APP_RW"}, "hosts": []any{"api.github.com"}, "expiresAt": exp,
					"scopes": map[string]any{"GITHUB_APP_RW": map[string]any{"repositories": []any{E.scoped(t, E.repo)}}}}}}
			_, err := dyn.Resource(agent.GrantGVR).Namespace(ns).Create(bg(t), u, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
			return err
		}
		const msg = "the user label is the namespace's"
		if err := create(aliceNS, aliceID); err != nil {
			t.Errorf("the control: Alice's label in her namespace: %v", err)
		}
		for name, err := range map[string]error{
			"Bob's label in Alice's namespace": create(aliceNS, bobID),
			"no label in Alice's namespace":    create(aliceNS, ""),
			"a label in the shared namespace":  create(E.ns, aliceID),
		} {
			if err == nil || !strings.Contains(err.Error(), msg) {
				t.Errorf("%s: %v, want %q", name, err, msg)
			}
		}
	})

	t.Run("refusals", func(t *testing.T) {
		t.Run("T118b a writer who isn't a user: refused", func(t *testing.T) {
			t.Parallel()
			n := E.newIssue(t, "T118b labelled by someone who isn't a user")
			E.labelIssue(t, danWriter, n, "angband:e2e-me")
			s := E.waitIssue(t, n, time.Minute, "refused", func(s issueState) bool { return hasComment(s, "Not started") })
			if len(s.labels) != 0 || !hasComment(s, "@e2e-dan is not one of this cluster's users") || len(E.issueJobs(t, n)) != 0 {
				t.Errorf("labels %v, comments %q, jobs %d", s.labels, s.comments, len(E.issueJobs(t, n)))
			}
		})
		// A subscription the cluster doesn't allow is refused (TestLabellerRefused): e2e allows it (step 15d).
		t.Run("T118c Alice prefers the organization's access, granted to her for runs: her run has it", func(t *testing.T) {
			pref := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: agent.UserConfigMapName}, Data: map[string]string{"anthropic": "federated"}}
			if _, err := E.kc.CoreV1().ConfigMaps(aliceNS).Create(bg(t), pref, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = E.kc.CoreV1().ConfigMaps(aliceNS).Delete(bg(t), agent.UserConfigMapName, metav1.DeleteOptions{})
			})
			n := E.newIssue(t, "T118c the organization's access, preferred")
			E.labelIssue(t, aliceWriter, n, "angband:e2e-me")
			s := E.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
			j := jobsIn(t, aliceNS, n)
			if !hasComment(s, "succeeded") || len(j) != 1 {
				t.Fatalf("comments %q, jobs %v", s.comments, j)
			}
			if s := E.grantSecrets(t, aliceNS, strings.Fields(j[0])[0]); !strings.Contains(s, "ANTHROPIC_FEDERATED") || strings.Contains(s, "CLAUDE_OAUTH") {
				t.Errorf("her run's grant holds %s, want the organization's access", s)
			}
		})
	})
}
