package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
)

// RunOptions say which run to start.
type RunOptions struct {
	Owner, Repo string
	Base        string // the run's name starts with it (default Name(Repo))
	Profile     string // default DefaultProfile
	Deadline    time.Duration
	Command     []string
	Labels      map[string]string // extra labels (the controller's)
	Annotations map[string]string // extra annotations on the Job (the controller's)
	Credentials map[string]string // provider → choice (format 4); a provider left out gets its default
	// Scoped is how the grant's scopes name the repository (step 14b; the controller's: as its watched list names
	// it); "" is Repo, the short name.
	Scoped string
}

// StartRun starts a run and returns its name: the grant first, Accepted before the pod starts, then the Job, which
// then owns the grant. If anything fails before the Job exists, the grant is deleted: a run leaves nothing behind.
func (c *Client) StartRun(ctx context.Context, o RunOptions) (name string, err error) {
	if o.Base == "" {
		if o.Base, err = Name(o.Repo); err != nil {
			return "", err
		}
	}
	if o.Profile == "" {
		o.Profile = DefaultProfile
	}
	cfg, err := LoadConfig(ctx, c.KC, c.Dyn, c.Namespace)
	if err != nil {
		return "", err
	}
	if o.Deadline == 0 {
		o.Deadline = cfg.RunDeadline()
	}
	profile, err := cfg.Profile(o.Profile)
	if err != nil {
		return "", err
	}
	creds, err := cfg.CredentialsOf(profile)
	if err != nil {
		return "", err
	}
	if err := cfg.CheckImage(ctx, c.Dyn, profile); err != nil {
		return "", err
	}
	project, err := c.googleEnv(ctx, creds, creds.Chosen(o.Credentials), o.Owner)
	if err != nil {
		return "", err
	}
	gw, err := c.KC.CoreV1().Services(cfg.Gateway.Namespace).Get(ctx, cfg.Gateway.Name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("the egress gateway's Service (its address goes in the run's hostAliases): %w", err)
	}
	if name, err = RunName(o.Base); err != nil {
		return "", err
	}
	r := RunSpec{
		Spec: Spec{Name: name, Namespace: c.Namespace, Owner: o.Owner, Repo: o.Repo, Profile: o.Profile,
			ExpiresAt: time.Now().Add(o.Deadline + GrantMargin), GatewayIP: gw.Spec.ClusterIP, Credentials: o.Credentials,
			Scoped: o.Scoped, Project: project},
		Deadline: o.Deadline, TTL: cfg.RunTTL(), Command: o.Command, Labels: o.Labels, Annotations: o.Annotations,
	}
	grant, err := RunGrant(cfg, r)
	if err != nil {
		return "", err
	}
	job, err := Job(cfg, r)
	if err != nil {
		return "", err
	}
	// 1. The grant, new (a run's name is fresh), and angband-authz's verdict on it.
	if err := c.applyGrant(ctx, grant); err != nil {
		return "", err
	}
	cleanup := func(err error) (string, error) {
		if derr := c.Dyn.Resource(GrantGVR).Namespace(c.Namespace).Delete(context.WithoutCancel(ctx), name, metav1.DeleteOptions{}); derr != nil && !apierrors.IsNotFound(derr) {
			err = errors.Join(err, fmt.Errorf("grant %s left behind: %w", name, derr))
		}
		return "", err
	}
	c.say("grant %s: %s, %s until %s", name, strings.Join(grant.Spec.Secrets, ", "), strings.Join(grant.Spec.Hosts, ", "),
		grant.Spec.ExpiresAt.Format(time.RFC3339))
	if err := c.waitAccepted(ctx, name, 30*time.Second); err != nil {
		return cleanup(err)
	}
	// 2. The Job.
	created, err := c.KC.BatchV1().Jobs(c.Namespace).Create(ctx, job, metav1.CreateOptions{})
	if err != nil {
		return cleanup(fmt.Errorf("run %s: %w", name, err))
	}
	// 3. The Job owns the grant: when Kubernetes deletes the finished Job (its TTL), or someone stops it, the grant
	// goes with it.
	owner := fmt.Sprintf(`{"metadata":{"ownerReferences":[{"apiVersion":"batch/v1","kind":"Job","name":%q,"uid":%q}]}}`, created.Name, created.UID)
	if _, err := c.grants().Namespace(c.Namespace).Patch(ctx, name, types.MergePatchType, []byte(owner), metav1.PatchOptions{}); err != nil {
		return name, fmt.Errorf("run %s started, but its grant has no owner (it expires at %s regardless): %w", name, grant.Spec.ExpiresAt.Format(time.RFC3339), err)
	}
	c.say("run %s: started (%s, deadline %s)", name, o.Owner+"/"+o.Repo, o.Deadline)
	return name, nil
}

// RunStatus is one run's state.
type RunStatus struct {
	Name, Repo string
	Harness    string // the coding agent it runs; empty for a run from before the record
	State      string // Pending, Running, Ending (the pod is done, the Job not yet), Succeeded, Failed, or DeadlineExceeded
	Started    time.Time
	Duration   time.Duration
	ExitCode   *int32 // the command's, or ExitWrapper; nil while it runs
	Reason     string // the wrapper's reason, when it failed before the command
	// Labels and Annotations are the Job's (the controller's own among them).
	Labels, Annotations map[string]string
}

// Runs is the state of every run in the namespace (name == "") or of one, oldest first.
func (c *Client) Runs(ctx context.Context, name string) ([]RunStatus, error) {
	sel := LabelRun + "=true"
	if name != "" {
		sel += "," + LabelAgent + "=" + name
	}
	jobs, err := c.KC.BatchV1().Jobs(c.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(jobs.Items, func(a, b batchv1.Job) int { return a.CreationTimestamp.Compare(b.CreationTimestamp.Time) })
	var out []RunStatus
	for _, j := range jobs.Items {
		st := RunStatus{Name: j.Name, Repo: j.Annotations[AnnotationRepo], Harness: j.Annotations[AnnotationHarness], State: "Pending", Labels: j.Labels, Annotations: j.Annotations}
		if j.Status.StartTime != nil {
			st.Started = j.Status.StartTime.Time
			end := time.Now()
			if t := runEnd(&j); !t.IsZero() {
				end = t
			}
			st.Duration = end.Sub(st.Started).Truncate(time.Second)
		}
		p, err := c.runPod(ctx, j.Name)
		if err != nil {
			p = nil
		}
		st.State = runState(&j, p)
		if p != nil {
			for _, cs := range p.Status.ContainerStatuses {
				if t := cs.State.Terminated; cs.Name == Container && t != nil {
					st.ExitCode = ptr.To(t.ExitCode)
					if t.ExitCode == ExitWrapper && strings.HasPrefix(t.Message, "angband: ") {
						st.Reason = strings.TrimPrefix(t.Message, "angband: ")
					}
				}
			}
		}
		out = append(out, st)
	}
	if name != "" && len(out) == 0 {
		return nil, fmt.Errorf("no run %s in %s", name, c.Namespace)
	}
	return out, nil
}

// runEnd is when the Job ended: its completion time, or for a failed Job (which has none) its condition's time.
func runEnd(j *batchv1.Job) time.Time {
	if j.Status.CompletionTime != nil {
		return j.Status.CompletionTime.Time
	}
	for _, c := range j.Status.Conditions {
		if c.Status == corev1.ConditionTrue && (c.Type == batchv1.JobFailed || c.Type == batchv1.JobFailureTarget) {
			return c.LastTransitionTime.Time
		}
	}
	return time.Time{}
}

// runState is a run's state. Only the Job says a run has ended, and how: Kubernetes stops the pod first and sets the
// Job's conditions a moment later (FailureTarget or SuccessCriteriaMet first, then Failed or Complete). A finished
// pod the Job hasn't judged yet is Ending, never Failed: at the deadline, the pod's Failed comes before the Job's
// DeadlineExceeded.
func runState(j *batchv1.Job, p *corev1.Pod) string {
	for _, cond := range j.Status.Conditions {
		if cond.Status != corev1.ConditionTrue {
			continue
		}
		switch cond.Type {
		case batchv1.JobComplete, batchv1.JobSuccessCriteriaMet:
			return "Succeeded"
		case batchv1.JobFailed, batchv1.JobFailureTarget:
			if cond.Reason == batchv1.JobReasonDeadlineExceeded {
				return "DeadlineExceeded"
			}
			return "Failed"
		}
	}
	if p == nil {
		return "Pending"
	}
	switch p.Status.Phase {
	case corev1.PodRunning:
		return "Running"
	case corev1.PodSucceeded, corev1.PodFailed:
		return "Ending"
	}
	return podState(p)
}

// runPod is the run's pod (a run has one: backoffLimit 0).
func (c *Client) runPod(ctx context.Context, name string) (*corev1.Pod, error) {
	pods, err := c.KC.CoreV1().Pods(c.Namespace).List(ctx, metav1.ListOptions{LabelSelector: LabelJobName + "=" + name + "," + LabelRun + "=true"})
	if err != nil {
		return nil, err
	}
	if len(pods.Items) == 0 {
		return nil, fmt.Errorf("run %s has no pod (not started yet, or deleted)", name)
	}
	return &pods.Items[0], nil
}

// Output writes the run's output (its pod's log) to w; with follow, until the run ends. It waits for the pod to
// start, at most a minute.
func (c *Client) Output(ctx context.Context, name string, follow bool, w io.Writer) error {
	if _, err := c.Runs(ctx, name); err != nil {
		return err
	}
	var pod *corev1.Pod
	err := wait.PollUntilContextTimeout(ctx, time.Second, time.Minute, true, func(ctx context.Context) (bool, error) {
		p, err := c.runPod(ctx, name)
		if err != nil {
			return false, nil
		}
		pod = p
		return p.Status.Phase != corev1.PodPending, nil
	})
	if err != nil {
		if pod != nil {
			return refuse(TooSlow, "run %s: its pod hasn't started: %s", name, podState(pod))
		}
		return refuse(TooSlow, "run %s has no pod after a minute", name)
	}
	rc, err := c.KC.CoreV1().Pods(c.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{Container: Container, Follow: follow}).Stream(ctx)
	if err != nil {
		return fmt.Errorf("run %s: output: %w", name, err)
	}
	defer rc.Close()
	_, err = io.Copy(w, rc)
	return err
}

// IsRun says whether name is a run (a Job of Angband's) in the namespace.
func (c *Client) IsRun(ctx context.Context, name string) (bool, error) {
	j, err := c.KC.BatchV1().Jobs(c.Namespace).Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, err
	}
	return j.Labels[LabelRun] == "true", nil
}

// DownRun stops a run, or removes a finished one: its Job, and with it the pod and the grant (owned). It waits until
// the grant is gone, as Down does for an agent.
func (c *Client) DownRun(ctx context.Context, name string) error {
	if ok, err := c.IsRun(ctx, name); err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("no run %s in %s", name, c.Namespace)
		}
		return err
	}
	if err := c.KC.BatchV1().Jobs(c.Namespace).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: ptr.To(metav1.DeletePropagationBackground)}); err != nil {
		return err
	}
	err := wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, time.Minute, true, func(ctx context.Context) (bool, error) {
		_, err := c.Dyn.Resource(GrantGVR).Namespace(c.Namespace).Get(ctx, name, metav1.GetOptions{})
		return apierrors.IsNotFound(err), nil
	})
	if err != nil {
		return fmt.Errorf("run %s deleted, but its grant is still there after a minute: delete it (kubectl delete agentgrant %s)", name, name)
	}
	return nil
}
