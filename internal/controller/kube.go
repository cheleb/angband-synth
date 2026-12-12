package controller

import (
	"context"
	"errors"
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
	Agents      *agent.Client // in the shared agents' namespace
	Users       *userdir.Dir  // the active Users, whose namespaces its runs may be in too (nil: the shared one only)
	Log         *slog.Logger
	Credentials map[string]string // the federated runs' credentials (Config.Credentials)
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

// namespaces are those its runs may be in: the shared one, then each active user's when a trigger may run as its
// labeller.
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
	creds := s.Credentials
	if creds == nil {
		creds = k.Credentials
	}
	return k.in(s.Namespace).StartRun(ctx, agent.RunOptions{Owner: s.Owner, Repo: s.Repo, Profile: s.Profile, Deadline: s.Deadline,
		Command: s.Command, Labels: s.Labels, Annotations: s.Annotations, Credentials: creds})
}

// Preferences are a user's own choices, in their namespace (the controller's Role there reads angband-user).
func (k *KubeRuns) Preferences(ctx context.Context, namespace string) (map[string]string, error) {
	cfg, err := agent.LoadConfig(ctx, k.Agents.KC, namespace)
	if err != nil {
		return nil, err
	}
	prefs, err := agent.UserCredentials(ctx, k.Agents.KC, namespace, cfg.Credentials)
	var st apierrors.APIStatus
	if err != nil && !errors.As(err, &st) {
		return nil, &PreferenceError{Err: err} // what the user wrote, not the API failing
	}
	return prefs, err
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
