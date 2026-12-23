//go:build e2e

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// angband-controller (plans/phase-7d-triggers.md, step 6): the fake GitHub's labelled issues start runs. T108–T115,
// stage 1 only (stage 2 is step 7, by hand on OrbStack). The tests act on the fake as its owner (the PAT) or as a
// triager, through the API server's service proxy. deploy/values/e2e.yaml: maxRuns 1, a 15s poll, three triggers.

// gh calls the fake GitHub as a person (a token from the creds directory).
func (e *env) gh(t *testing.T, who, method, path string, body any) []byte {
	t.Helper()
	tok, err := os.ReadFile(filepath.Join(e.creds, who))
	if err != nil {
		t.Fatal(err)
	}
	req := e.kc.CoreV1().RESTClient().Verb(method).
		AbsPath("/api/v1/namespaces/angband-e2e-upstream/services/https:angband-fake-upstream:443/proxy"+path).
		SetHeader("X-Fake-Host", "api.github.com").SetHeader("X-Fake-Authorization", "token "+strings.TrimSpace(string(tok)))
	if body != nil {
		b, _ := json.Marshal(body)
		req = req.SetHeader("Content-Type", "application/json").Body(b)
	}
	out, err := req.DoRaw(bg(t))
	if err != nil {
		t.Fatalf("%s %s: %v: %s", method, path, err, trunc(string(out), 300))
	}
	return out
}

const (
	owner  = "github-token" // the fake's owner (admin)
	triage = "triage-token" // angband-triager (triage: may label, may not start runs)
)

func (e *env) newIssue(t *testing.T, title string) int {
	var out struct{ Number int }
	born := time.Now().Add(-time.Second)
	_ = json.Unmarshal(e.gh(t, owner, "POST", "/repos/"+e.repo+"/issues", map[string]string{"title": title, "body": "made by " + t.Name()}), &out)
	t.Cleanup(func() {
		e.gh(t, owner, "PATCH", fmt.Sprintf("/repos/%s/issues/%d", e.repo, out.Number), map[string]string{"state": "closed"})
	})
	bornMu.Lock()
	bornOf[fmt.Sprintf("%s#%d", e.repo, out.Number)] = born
	bornMu.Unlock()
	return out.Number
}

// When each issue was made: a fake restarted since an earlier run numbers its issues from 1 again, so a Job counts
// for an issue only if it's newer than the issue.
var (
	bornOf = map[string]time.Time{} // owner/repo#number
	bornMu sync.Mutex               // T108–T110 run in parallel
)

func (e *env) labelIssue(t *testing.T, who string, n int, label string) {
	e.gh(t, who, "POST", fmt.Sprintf("/repos/%s/issues/%d/labels", e.repo, n), map[string]any{"labels": []string{label}})
}

type issueState struct {
	labels   []string
	comments []string
}

func (e *env) issueState(t *testing.T, n int) issueState {
	var is struct{ Labels []struct{ Name string } }
	_ = json.Unmarshal(e.gh(t, owner, "GET", fmt.Sprintf("/repos/%s/issues/%d", e.repo, n), nil), &is)
	var cs []struct{ Body string }
	_ = json.Unmarshal(e.gh(t, owner, "GET", fmt.Sprintf("/repos/%s/issues/%d/comments", e.repo, n), nil), &cs)
	var s issueState
	for _, l := range is.Labels {
		s.labels = append(s.labels, l.Name)
	}
	slices.Sort(s.labels)
	for _, c := range cs {
		s.comments = append(s.comments, c.Body)
	}
	return s
}

// waitIssue waits until the issue matches (a few polls: 15s each).
func (e *env) waitIssue(t *testing.T, n int, d time.Duration, why string, ok func(issueState) bool) issueState {
	t.Helper()
	var s issueState
	if !eventually(d, 3*time.Second, func() bool { s = e.issueState(t, n); return ok(s) }) {
		t.Fatalf("issue #%d: %s, not within %s: labels %v, comments %q", n, why, d, s.labels, s.comments)
	}
	return s
}

func hasComment(s issueState, part string) bool {
	return slices.ContainsFunc(s.comments, func(c string) bool { return strings.Contains(c, part) })
}

func countComments(s issueState, part string) int {
	n := 0
	for _, c := range s.comments {
		if strings.Contains(c, part) {
			n++
		}
	}
	return n
}

// issueJobs are the controller's Jobs for an issue, in every namespace: since step 15d, its labeller's.
func (e *env) issueJobs(t *testing.T, n int) []batchv1.Job {
	return e.issueJobsIn(t, metav1.NamespaceAll, n)
}

// issueJobsIn are the controller's Jobs for an issue in one namespace.
func (e *env) issueJobsIn(t *testing.T, ns string, n int) []batchv1.Job {
	l, err := e.kc.BatchV1().Jobs(ns).List(bg(t), metav1.ListOptions{LabelSelector: fmt.Sprintf("angband.io/created-by=angband-controller,angband.io/issue=%d", n)})
	if err != nil {
		t.Fatal(err)
	}
	var out []batchv1.Job
	for _, j := range l.Items {
		bornMu.Lock()
		born := bornOf[fmt.Sprintf("%s#%d", e.repo, n)]
		bornMu.Unlock()
		if j.CreationTimestamp.After(born) && j.Annotations[agent.AnnotationRepo] == e.repo {
			out = append(out, j)
		}
	}
	return out
}

func TestController(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: stage 2 is plans/phase-7d-triggers.md step 7, on OrbStack by hand")
	}
	if _, err := E.kc.AppsV1().Deployments(E.ns).Get(bg(t), "angband-controller", metav1.GetOptions{}); err != nil {
		t.Fatalf("angband-controller isn't deployed (controller.enabled in deploy/values/e2e.yaml): %v", err)
	}
	var t108 int

	// T108–T110 in parallel: only T108 starts a run (T109 and T110 are refused), and each waits for a poll. The group
	// ends before T111, which needs no other run (maxRuns 1).
	t.Run("labels", func(t *testing.T) {
		// The labels are Alice's: since step 15d a run is its labeller's, who must be a user (TestLabeller).
		t.Run("T108 a label by a writer: a run, its PR, its end on the issue", func(t *testing.T) {
			t.Parallel()
			t108 = E.newIssue(t, "T108 a triggered run")
			E.labelIssue(t, aliceWriter, t108, "angband:e2e")
			s := E.waitIssue(t, t108, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
			if !slices.Equal(s.labels, []string{"angband:done"}) || !hasComment(s, "Started run `") || !hasComment(s, "succeeded") || !hasComment(s, "/pull/") {
				t.Fatalf("labels %v, comments %q: want done, started, succeeded with its PR", s.labels, s.comments)
			}
			if j := E.issueJobs(t, t108); len(j) != 1 {
				t.Fatalf("%d Jobs for the issue, want 1", len(j))
			}
		})

		t.Run("T109 a label by a triager: refused, the label removed, and why", func(t *testing.T) {
			t.Parallel()
			n := E.newIssue(t, "T109 labelled by a triager")
			E.labelIssue(t, triage, n, "angband:e2e")
			s := E.waitIssue(t, n, time.Minute, "refused", func(s issueState) bool { return hasComment(s, "Not started") })
			if len(s.labels) != 0 || !hasComment(s, "@angband-triager") || !hasComment(s, "`read` permission") || len(E.issueJobs(t, n)) != 0 {
				t.Fatalf("labels %v, comments %q, jobs %d", s.labels, s.comments, len(E.issueJobs(t, n)))
			}
		})

		t.Run("T151 what ran is the text vouched for, and the comment says which", func(t *testing.T) {
			t.Parallel()
			const title = "T151 the text vouched for"
			n := E.newIssue(t, title)
			const body = "the text it runs"
			E.gh(t, owner, "PATCH", fmt.Sprintf("/repos/%s/issues/%d", E.repo, n), map[string]string{"body": body})
			time.Sleep(1100 * time.Millisecond) // GitHub's times are to the second: an edit in the label's second counts
			// Edited after the label, by its author: refused (T110), and labelled again, it runs.
			E.labelIssue(t, aliceWriter, n, "angband:e2e-fail")
			E.gh(t, owner, "PATCH", fmt.Sprintf("/repos/%s/issues/%d", E.repo, n), map[string]string{"title": title + "!"})
			E.waitIssue(t, n, time.Minute, "refused", func(s issueState) bool { return hasComment(s, "edited after the label") })
			time.Sleep(1100 * time.Millisecond)
			E.labelIssue(t, aliceWriter, n, "angband:e2e-fail")
			s := E.waitIssue(t, n, 2*time.Minute, "started", func(s issueState) bool { return hasComment(s, "Started run `") })
			sum := sha256.Sum256([]byte(title + "!\n\n" + body))
			task := hex.EncodeToString(sum[:])
			if !hasComment(s, "; SHA-256 `"+task[:12]+"`)") || !hasComment(s, "(last edited 20") {
				t.Errorf("the Started comment doesn't give the text's hash %s and its last edit: %q", task[:12], s.comments)
			}
			if j := E.issueJobs(t, n); len(j) != 1 || j[0].Annotations["angband.io/task-sha256"] != task {
				t.Errorf("the run's Job: %d, want one with the text's hash %s", len(j), task)
			}
		})

		t.Run("T110 an issue edited after its label: refused", func(t *testing.T) {
			t.Parallel()
			n := E.newIssue(t, "T110 edited after the label")
			E.labelIssue(t, aliceWriter, n, "angband:e2e")
			E.gh(t, owner, "PATCH", fmt.Sprintf("/repos/%s/issues/%d", E.repo, n), map[string]string{"body": "something else to do"})
			s := E.waitIssue(t, n, time.Minute, "refused", func(s issueState) bool { return hasComment(s, "Not started") })
			if len(s.labels) != 0 || !hasComment(s, "edited after the label") || len(E.issueJobs(t, n)) != 0 {
				t.Fatalf("labels %v, comments %q, jobs %d", s.labels, s.comments, len(E.issueJobs(t, n)))
			}
		})

	})

	t.Run("T111 maxRuns 1: the second issue waits, then runs; T112 its failure is on the issue; T114 a controller restart mid-run", func(t *testing.T) {
		a := E.newIssue(t, "T111 a long run")
		E.labelIssue(t, aliceWriter, a, "angband:e2e-sleep")
		E.waitIssue(t, a, time.Minute, "running", func(s issueState) bool { return slices.Contains(s.labels, "angband:running") })
		b := E.newIssue(t, "T111 waits, then fails")
		E.labelIssue(t, aliceWriter, b, "angband:e2e-fail")
		E.waitIssue(t, b, time.Minute, "told to wait", func(s issueState) bool { return hasComment(s, "Waiting") })
		if len(E.issueJobs(t, b)) != 0 {
			t.Fatal("a second run while maxRuns is 1")
		}
		// T114: the controller's pod goes, mid-run; the new one finds the run from its Job, doesn't start it again,
		// and still reports its end.
		pods, err := E.kc.CoreV1().Pods(E.ns).List(bg(t), metav1.ListOptions{LabelSelector: "app=angband-controller"})
		if err != nil || len(pods.Items) == 0 {
			t.Fatalf("the controller's pod: %v", err)
		}
		for _, p := range pods.Items {
			if err := E.kc.CoreV1().Pods(E.ns).Delete(bg(t), p.Name, metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		sa := E.waitIssue(t, a, 4*time.Minute, "done after the restart", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
		if countComments(sa, "Started run") != 1 || countComments(sa, "succeeded") != 1 || len(E.issueJobs(t, a)) != 1 {
			t.Fatalf("issue A after a restart: comments %q, jobs %d: want one start, one end, one Job", sa.comments, len(E.issueJobs(t, a)))
		}
		sb := E.waitIssue(t, b, 3*time.Minute, "failed", func(s issueState) bool { return slices.Contains(s.labels, "angband:failed") })
		if !hasComment(sb, "failed (exit code 7)") || countComments(sb, "Waiting") != 1 {
			t.Fatalf("issue B: comments %q", sb.comments)
		}
	})

	t.Run("T113 the controller's rights: what RBAC allows, the policies narrow", func(t *testing.T) {
		kc, dyn := controllerClients(t)
		exp := time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339) // within the e2e deadline (10m)
		grant := func(name string, labelled bool, secrets []any, scopes map[string]any, expires string) *unstructured.Unstructured {
			spec := map[string]any{"secrets": secrets, "hosts": []any{"api.github.com"}}
			if scopes != nil {
				spec["scopes"] = scopes
			}
			if expires != "" {
				spec["expiresAt"] = expires
			}
			u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
				"metadata": map[string]any{"name": name, "namespace": E.ns}, "spec": spec}}
			if labelled {
				u.SetLabels(map[string]string{"angband.io/created-by": "angband-controller"})
			}
			return u
		}
		rw := map[string]any{"GITHUB_APP_RW": map[string]any{"repositories": []any{E.scoped(t, E.repo)}}} // as the watched list names it
		create := func(d dynamic.Interface, u *unstructured.Unstructured) error {
			_, err := d.Resource(agent.GrantGVR).Namespace(E.ns).Create(bg(t), u.DeepCopy(), metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
			return err
		}
		refused := func(name string, err error, msg string) {
			t.Helper()
			if err == nil || !strings.Contains(err.Error(), msg) {
				t.Errorf("%s: %v, want a refusal (%q)", name, err, msg)
			}
		}
		if err := create(dyn, grant("t113-run-ab12c", true, []any{"GITHUB_APP_RW"}, rw, exp)); err != nil {
			t.Fatalf("the control: a run's grant is refused: %v", err)
		}
		refused("a secret outside the profiles", create(dyn, grant("t113-run-ab12c", true, []any{"GITHUB_TOKEN"}, nil, exp)), "a secret outside the trigger profiles")
		if err := create(E.dyn, grant("t113-run-ab12c", true, []any{"GITHUB_TOKEN"}, nil, exp)); err != nil {
			t.Errorf("the control: the same grant as admin: %v", err)
		}
		refused("no expiry", create(dyn, grant("t113-run-ab12c", true, []any{"ANTHROPIC_FEDERATED"}, nil, "")), "an expiresAt is required")
		refused("a far expiry", create(dyn, grant("t113-run-ab12c", true, []any{"ANTHROPIC_FEDERATED"}, nil, time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339))), "past the runs' deadline")
		refused("a repository not watched", create(dyn, grant("t113-run-ab12c", true, []any{"GITHUB_APP_RW"},
			map[string]any{"GITHUB_APP_RW": map[string]any{"repositories": []any{"angband-spike-other"}}}, exp)), "one watched repository")
		refused("not its label", create(dyn, grant("t113-run-ab12c", false, []any{"ANTHROPIC_FEDERATED"}, nil, exp)), "only grants it created")
		// Its own grant (angband-users') and anyone else's: not its to change or delete.
		err := dyn.Resource(agent.GrantGVR).Namespace(E.ns).Delete(bg(t), "angband-controller", metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}})
		refused("deleting its own grant", err, "only grants it created")
		// Nor what it watches (phase 8, step 7a): the list its policy reads, and the Repositories.
		if _, err := kc.CoreV1().ConfigMaps(E.ns).Patch(bg(t), "angband-controller-repositories", types.MergePatchType,
			[]byte(`{"data":{"repos":"angband-spike,angband-spike-other"}}`), metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}}); !apierrors.IsForbidden(err) {
			t.Errorf("widening the watched list: %v, want forbidden", err)
		}
		if err := dyn.Resource(v1alpha1.RepositoryResource).Delete(bg(t), v1alpha1.RepositoryName(E.repo), metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}}); !apierrors.IsForbidden(err) {
			t.Errorf("deleting a Repository: %v, want forbidden", err)
		}
		// A Job: each change below to a run's Job is refused; the control, a run's Job as it is, is accepted.
		job := func(change func(*corev1.PodSpec)) *batchv1.Job {
			pod := corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: ptr.To(false),
				Containers: []corev1.Container{{Name: "agent", Image: "angband-e2e-agent:e2e", Command: []string{"true"}}}}
			if change != nil {
				change(&pod)
			}
			return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "t113-run-ab12c", Namespace: E.ns,
				Labels: map[string]string{"angband.io/created-by": "angband-controller", "angband.io/issue": "1"}},
				Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: pod}}}
		}
		createJob := func(j *batchv1.Job) error {
			_, err := kc.BatchV1().Jobs(E.ns).Create(bg(t), j, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
			return err
		}
		refused("a privileged Job", createJob(job(func(p *corev1.PodSpec) {
			p.Containers[0].SecurityContext = &corev1.SecurityContext{Privileged: ptr.To(true)}
		})), "a privileged container")
		// No identity in the cluster: another ServiceAccount, by either field (a dry run never checks it exists), or a
		// token of the default one, mounted or projected.
		refused("a Job with a ServiceAccount", createJob(job(func(p *corev1.PodSpec) { p.ServiceAccountName = "angband-controller" })),
			"a ServiceAccount other than default")
		//lint:ignore SA1019 the old field on purpose: the policy must refuse it too (deprecated in k8s.io/api 0.38)
		refused("a Job with the deprecated serviceAccount", createJob(job(func(p *corev1.PodSpec) { p.DeprecatedServiceAccount = "angband-controller" })),
			"a ServiceAccount other than default")
		refused("a Job mounting a token", createJob(job(func(p *corev1.PodSpec) { p.AutomountServiceAccountToken = nil })),
			"a mounted ServiceAccount token")
		refused("a Job projecting a token", createJob(job(func(p *corev1.PodSpec) {
			p.Volumes = []corev1.Volume{{Name: "token", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
				Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token"}}}}}}}
		})), "a projected ServiceAccount token")
		// (Pod Security restricted refuses the control's pod spec at the pod, not the Job: the Job itself is accepted.)
		if err := createJob(job(nil)); err != nil {
			t.Errorf("the control: a run's Job: %v", err)
		}
		if err := createJob(job(func(p *corev1.PodSpec) { p.ServiceAccountName = "default" })); err != nil {
			t.Errorf("the control: a run's Job naming the default ServiceAccount: %v", err)
		}
		// The same Jobs are the admin's to create: the policy binds the controller alone.
		if _, err := E.kc.BatchV1().Jobs(E.ns).Create(bg(t), job(func(p *corev1.PodSpec) { p.ServiceAccountName = "angband-controller" }),
			metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}); err != nil {
			t.Errorf("the control: a Job with a ServiceAccount, as admin: %v", err)
		}
		// And RBAC still bounds it: no Secrets.
		if _, err := kc.CoreV1().Secrets(E.ns).List(bg(t), metav1.ListOptions{}); !apierrors.IsForbidden(err) {
			t.Errorf("listing Secrets: %v, want forbidden", err)
		}
	})

	t.Run("T115 a triggered run carries no ArgoCD marker", func(t *testing.T) {
		jobs := E.issueJobs(t, t108)
		if len(jobs) != 1 {
			t.Skipf("T108's Job: %d (its TTL may have passed)", len(jobs))
		}
		j := jobs[0]
		for _, m := range []string{"argocd.argoproj.io/tracking-id", "app.kubernetes.io/instance"} {
			if _, ok := j.Labels[m]; ok {
				t.Errorf("Job label %s", m)
			}
			if _, ok := j.Annotations[m]; ok {
				t.Errorf("Job annotation %s", m)
			}
		}
	})
}

// controllerClients are clients with angband-controller's ServiceAccount's token: its own rights, no more.
func controllerClients(t *testing.T) (kubernetes.Interface, dynamic.Interface) {
	t.Helper()
	tok, err := E.kc.CoreV1().ServiceAccounts(E.ns).CreateToken(context.WithoutCancel(t.Context()), "angband-controller",
		&authnv1.TokenRequest{Spec: authnv1.TokenRequestSpec{ExpirationSeconds: ptr.To[int64](600)}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := rest.AnonymousClientConfig(E.cfg)
	cfg.BearerToken = tok.Status.Token
	kc, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return kc, dyn
}
