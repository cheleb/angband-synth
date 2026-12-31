package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// KubeRuns are runs in the cluster, through internal/agent: the same Jobs and grants as every run.
type KubeRuns struct {
	Agents *agent.Client // in the shared agents' namespace
	Users  *userdir.Dir  // the active Users, whose namespaces its runs are in
	Log    *slog.Logger
	// Repositories is the watched list's ConfigMap, in the shared namespace (<controller>-repositories): its runs'
	// grants name their repository as it does. Empty: short names.
	Repositories string
}

// in is the client for a namespace ("": the shared one).
func (k *KubeRuns) in(ns string) *agent.Client {
	if ns == "" || ns == k.Agents.Namespace {
		return k.Agents
	}
	c := *k.Agents
	c.Namespace = ns
	return &c
}

// namespaces are those its runs may be in: the shared one (runs started before step 15d), then each active user's.
func (k *KubeRuns) namespaces() []string {
	out := []string{k.Agents.Namespace}
	if k.Users != nil {
		for _, u := range k.Users.All() {
			out = append(out, agent.UserNamespace(u.ID))
		}
	}
	return out
}

// Start starts a run for the issue (its labels and annotations say which).
func (k *KubeRuns) Start(ctx context.Context, s Start) (string, error) {
	scoped, err := k.scoped(ctx, s.Owner, s.Repo)
	if err != nil {
		return "", err
	}
	return k.in(s.Namespace).StartRun(ctx, agent.RunOptions{Owner: s.Owner, Repo: s.Repo, Profile: s.Profile, Deadline: s.Deadline,
		Command: s.Command, Labels: s.Labels, Annotations: s.Annotations, Credentials: s.Credentials, Scoped: scoped})
}

// watched is the watched list (angband-users', the <controller>-repositories ConfigMap its admission policy holds
// runs to): each repository as its grant names it, owner/repo or the short name (step 14b). Nil without one.
func (k *KubeRuns) watched(ctx context.Context) ([]string, error) {
	if k.Repositories == "" {
		return nil, nil
	}
	cm, err := k.Agents.KC.CoreV1().ConfigMaps(k.Agents.Namespace).Get(ctx, k.Repositories, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("the watched repositories (ConfigMap %s): %w", k.Repositories, err)
	}
	if cm.Data["repos"] == "" {
		return nil, nil
	}
	return strings.Split(cm.Data["repos"], ","), nil
}

// scoped is how a run's grant names its repository: as the watched list does, spelling included. Not in the list:
// the short name, which the policy refuses, as before.
func (k *KubeRuns) scoped(ctx context.Context, owner, repo string) (string, error) {
	list, err := k.watched(ctx)
	if err != nil {
		return "", err
	}
	full := owner + "/" + repo
	for _, r := range list {
		if strings.EqualFold(r, full) {
			return r, nil
		}
	}
	return "", nil
}

// Named are the owners the watched list names in full, lower-cased: their calls use their own placeholder (step 14c).
func (k *KubeRuns) Named(ctx context.Context) (map[string]bool, error) {
	list, err := k.watched(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range list {
		if owner, _, ok := strings.Cut(r, "/"); ok {
			out[strings.ToLower(owner)] = true
		}
	}
	return out, nil
}

// Credentials are those of the profile's harness, read at each run (an admin may have changed the profile since the last
// one), and the user's own choices among them, in their namespace (the controller's Role there reads angband-user). A
// profile whose image agents may not run is refused here, where the refusal is written on the issue.
func (k *KubeRuns) Credentials(ctx context.Context, namespace, profile string) (agent.Credentials, map[string]string, error) {
	cfg, err := agent.LoadConfig(ctx, k.Agents.KC, k.Agents.Dyn, namespace)
	if err != nil {
		return nil, nil, err
	}
	p, err := cfg.Profile(cmp.Or(profile, agent.DefaultProfile))
	if err != nil {
		return nil, nil, err
	}
	creds, err := cfg.CredentialsOf(p)
	if err != nil {
		return nil, nil, err
	}
	if err := cfg.CheckImage(ctx, k.Agents.Dyn, p); err != nil {
		return nil, nil, err
	}
	prefs, err := agent.UserCredentials(ctx, k.Agents.KC, namespace, creds)
	var st apierrors.APIStatus
	if err != nil && !errors.As(err, &st) {
		return nil, nil, &PreferenceError{Err: err} // what the user wrote, not the API failing
	}
	return creds, prefs, err
}

// List is every run the controller started that still exists, in every namespace (Kubernetes deletes a finished
// one after its TTL).
func (k *KubeRuns) List(ctx context.Context) ([]Run, error) {
	var out []Run
	for _, ns := range k.namespaces() {
		all, err := k.in(ns).Runs(ctx, "")
		if ns != k.Agents.Namespace && apierrors.IsForbidden(err) {
			// A user just made, or just suspended: angband-users binds and unbinds the controller there in its own time.
			// One user's namespace doesn't stop the others' runs.
			k.Log.Warn("runs: not allowed in a user's namespace (yet, or no longer): skipped", "namespace", ns)
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, s := range all {
			if s.Labels[LabelCreatedBy] != CreatedBy {
				continue
			}
			owner, repo, _ := strings.Cut(s.Repo, "/")
			n, _ := strconv.Atoi(s.Labels[LabelIssue])
			r := Run{Name: s.Name, Namespace: ns, Owner: owner, Repo: repo, Issue: n, Trigger: s.Annotations[AnnotationTrigger],
				Started: s.Started, ExitCode: s.ExitCode, Reason: s.Reason, Reported: s.Annotations[AnnotationReported] == "true"}
			switch s.State {
			case "Succeeded":
				r.Ended, r.Succeeded = true, true
			case "Failed":
				r.Ended = true
			case "DeadlineExceeded":
				r.Ended, r.DeadlineHit = true, true
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// MarkReported records on the run's Job that its end is on the issue.
func (k *KubeRuns) MarkReported(ctx context.Context, r Run) error {
	c := k.in(r.Namespace)
	p := `{"metadata":{"annotations":{"` + AnnotationReported + `":"true"}}}`
	_, err := c.KC.BatchV1().Jobs(c.Namespace).Patch(ctx, r.Name, types.MergePatchType, []byte(p), metav1.PatchOptions{})
	return err
}
