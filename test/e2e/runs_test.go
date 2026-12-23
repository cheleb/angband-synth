//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/cheleb/angband-synth/internal/agent"
)

// Runs (plans/phase-7d-triggers.md, step 2; 7b's design): a command once, in its own pod (a Job), with its own grant
// on a fresh clone. T102–T107. angband-controller starts them in 7d; here internal/agent does, as it will.

// waitRun waits until the run has ended, and returns its state.
func waitRun(t *testing.T, ac *agent.Client, name string, d time.Duration) agent.RunStatus {
	t.Helper()
	var last agent.RunStatus
	ok := eventually(d, time.Second, func() bool {
		rs, err := ac.Runs(bg(t), name)
		if err != nil || len(rs) != 1 {
			return false
		}
		last = rs[0]
		return last.State == "Succeeded" || last.State == "Failed" || last.State == "DeadlineExceeded"
	})
	if !ok {
		t.Fatalf("run %s hasn't ended within %s: %+v", name, d, last)
	}
	return last
}

func (e *env) startRun(t *testing.T, ac *agent.Client, o agent.RunOptions) string {
	t.Helper()
	owner, repo, _ := strings.Cut(e.repo, "/")
	o.Owner, o.Repo = owner, repo
	o.Scoped = e.scoped(t, e.repo) // as the controller names it (its watched list): in full since step 17
	// The operator's, in the shared namespace: no one's subscription, so the organization's access (step 15d).
	if o.Credentials == nil && ac.Namespace == e.ns {
		o.Credentials = map[string]string{"anthropic": "federated"}
	}
	name, err := ac.StartRun(bg(t), o)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = ac.DownRun(bg(t), name) })
	return name
}

func grantGone(t *testing.T, name string) bool {
	_, err := E.dyn.Resource(agent.GrantGVR).Namespace(E.ns).Get(bg(t), name, metav1.GetOptions{})
	return apierrors.IsNotFound(err)
}

func TestRuns(t *testing.T) {
	ac := E.agents(t)

	t.Run("T102 a run clones, uses its credentials, and exits 0", func(t *testing.T) {
		branch := fmt.Sprintf("t102-%d", time.Now().UnixNano())
		// Push a branch to the repository, then delete it: the clone is there and the grant's token can write.
		cmd := fmt.Sprintf(`git switch -q -c %[1]s && git commit -q --allow-empty -m t102 && git push -q origin %[1]s && git push -q origin --delete %[1]s && echo t102-done in "$(basename "$PWD")"`, branch)
		t0 := time.Now()
		name := E.startRun(t, ac, agent.RunOptions{Command: []string{"sh", "-c", cmd}})
		st := waitRun(t, ac, name, 3*time.Minute)
		var out strings.Builder
		if err := ac.Output(bg(t), name, false, &out); err != nil {
			t.Fatal(err)
		}
		_, repo, _ := strings.Cut(E.repo, "/")
		if st.State != "Succeeded" || st.ExitCode == nil || *st.ExitCode != 0 || !strings.Contains(out.String(), "t102-done in "+repo) {
			t.Fatalf("state %s, exit %v, reason %q, output %q", st.State, st.ExitCode, st.Reason, trunc(out.String(), 300))
		}
		if _, ok := E.waitLog(t, t0, func(l LogLine) bool {
			s, _ := l["secrets"].([]any)
			return l.Str("msg") == "allow" && l.Str("agent") == name && len(s) == 1 && s[0] == "GITHUB_APP_RW"
		}); !ok {
			t.Error("no allow with GITHUB_APP_RW for the run in angband-authz's log")
		}

		t.Run("T104 once it has ended, its pod loses all access, and its grant goes with the Job", func(t *testing.T) {
			if _, ok := E.waitLogFor(t, t0, time.Minute, func(l LogLine) bool { return l.Str("msg") == "pod removed" && l.Str("agent") == name }); !ok {
				t.Error("angband-authz never unmapped the finished run's pod")
			}
			if grantGone(t, name) {
				t.Fatal("the control: the grant is gone before its Job")
			}
			// The ConfigMap's ttlAfterFinished is an hour: shorten this Job's, as Kubernetes would act on it.
			if _, err := E.kc.BatchV1().Jobs(E.ns).Patch(bg(t), name, types.MergePatchType, []byte(`{"spec":{"ttlSecondsAfterFinished":1}}`), metav1.PatchOptions{}); err != nil {
				t.Fatal(err)
			}
			if !eventually(2*time.Minute, time.Second, func() bool { return grantGone(t, name) }) {
				t.Fatal("the Job's time to live passed, and its grant is still there")
			}
		})
	})

	t.Run("T103 a failing command: its exit code, and no wrapper reason", func(t *testing.T) {
		name := E.startRun(t, ac, agent.RunOptions{Command: []string{"sh", "-c", "exit 7"}})
		st := waitRun(t, ac, name, 3*time.Minute)
		if st.State != "Failed" || st.ExitCode == nil || *st.ExitCode != 7 || st.Reason != "" {
			t.Fatalf("state %s, exit %v, reason %q (want Failed, 7, none)", st.State, st.ExitCode, st.Reason)
		}
	})

	t.Run("T105 the deadline kills the run, and the grant expires 5 minutes after it", func(t *testing.T) {
		t0 := time.Now()
		name := E.startRun(t, ac, agent.RunOptions{Command: []string{"sleep", "600"}, Deadline: 20 * time.Second})
		g, err := E.dyn.Resource(agent.GrantGVR).Namespace(E.ns).Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		exp, _ := time.Parse(time.RFC3339, g.Object["spec"].(map[string]any)["expiresAt"].(string))
		if d := exp.Sub(t0); d < 5*time.Minute || d > 5*time.Minute+20*time.Second+time.Minute {
			t.Errorf("grant expires %s after the start, want the deadline + 5m", d)
		}
		st := waitRun(t, ac, name, 2*time.Minute)
		if st.State != "DeadlineExceeded" {
			t.Fatalf("state %s, want DeadlineExceeded", st.State)
		}
	})

	t.Run("T106 an image without a supported contract: the wrapper's exit code and reason, no command", func(t *testing.T) {
		if E.real {
			t.Skip("stage 1 only: the broken images are built for kind")
		}
		name := E.startRun(t, ac, agent.RunOptions{Profile: "broken-version", Command: []string{"sh", "-c", "echo the-command-ran"}})
		st := waitRun(t, ac, name, 3*time.Minute)
		var out strings.Builder
		_ = ac.Output(bg(t), name, false, &out)
		if st.ExitCode == nil || *st.ExitCode != agent.ExitWrapper || !strings.Contains(st.Reason, "contract (99") || strings.Contains(out.String(), "the-command-ran") {
			t.Fatalf("exit %v, reason %q, output %q", st.ExitCode, st.Reason, trunc(out.String(), 300))
		}
	})

	t.Run("T107 down stops a running run, with its pod and grant", func(t *testing.T) {
		name := E.startRun(t, ac, agent.RunOptions{Command: []string{"sleep", "600"}})
		if !eventually(2*time.Minute, time.Second, func() bool {
			rs, err := ac.Runs(bg(t), name)
			return err == nil && len(rs) == 1 && rs[0].State == "Running"
		}) {
			t.Fatal("the run never ran")
		}
		if grantGone(t, name) {
			t.Fatal("the control: no grant while it runs")
		}
		if err := ac.DownRun(bg(t), name); err != nil {
			t.Fatal(err)
		}
		if _, err := E.kc.BatchV1().Jobs(E.ns).Get(bg(t), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("the Job is still there: %v", err)
		}
		if !grantGone(t, name) {
			t.Error("the grant is still there")
		}
	})
}
