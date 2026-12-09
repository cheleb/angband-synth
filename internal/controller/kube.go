package controller

import (
	"context"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/cheleb/angband-synth/internal/agent"
)

// KubeRuns are runs in the cluster, through internal/agent: the same Jobs and grants as every run.
type KubeRuns struct {
	Agents      *agent.Client
	Credentials map[string]string // the runs' credentials (Config.Credentials)
}

// Start starts a run for the issue (its labels and annotations say which).
func (k *KubeRuns) Start(ctx context.Context, owner, repo, profile string, command []string, deadline time.Duration, labels, annotations map[string]string) (string, error) {
	return k.Agents.StartRun(ctx, agent.RunOptions{Owner: owner, Repo: repo, Profile: profile, Deadline: deadline, Command: command,
		Labels: labels, Annotations: annotations, Credentials: k.Credentials})
}

// List is every run the controller started that still exists (Kubernetes deletes a finished one after its TTL).
func (k *KubeRuns) List(ctx context.Context) ([]Run, error) {
	all, err := k.Agents.Runs(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []Run
	for _, s := range all {
		if s.Labels[LabelCreatedBy] != CreatedBy {
			continue
		}
		owner, repo, _ := strings.Cut(s.Repo, "/")
		n, _ := strconv.Atoi(s.Labels[LabelIssue])
		r := Run{Name: s.Name, Owner: owner, Repo: repo, Issue: n, Trigger: s.Annotations[AnnotationTrigger], Started: s.Started,
			ExitCode: s.ExitCode, Reason: s.Reason, Reported: s.Annotations[AnnotationReported] == "true"}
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
	return out, nil
}

// MarkReported records on the run's Job that its end is on the issue.
func (k *KubeRuns) MarkReported(ctx context.Context, name string) error {
	p := `{"metadata":{"annotations":{"` + AnnotationReported + `":"true"}}}`
	_, err := k.Agents.KC.BatchV1().Jobs(k.Agents.Namespace).Patch(ctx, name, types.MergePatchType, []byte(p), metav1.PatchOptions{})
	return err
}
