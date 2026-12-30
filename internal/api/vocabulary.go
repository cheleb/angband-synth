package api

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/controller"
)

// Kubernetes' states, in Angband's words (decision 3). What doesn't map to a state of the contract's goes in a
// free-text detail.

// failingReasons are the waiting reasons of a container that won't start by itself.
var failingReasons = []string{"CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "InvalidImageName",
	"CreateContainerConfigError", "CreateContainerError", "RunContainerError", "Failed", "Succeeded"}

// AgentOf is an agent's state (agent.Status) as the API says it.
func AgentOf(st agent.Status) gen.Agent {
	a := gen.Agent{Name: st.Name, Repository: st.Repo}
	if st.Harness != "" {
		a.Harness = ptr(st.Harness)
	}
	switch reason, _, _ := strings.Cut(st.Pod, ":"); {
	case st.Pod == "Ready":
		a.State = gen.AgentStateReady
	case st.Pod == "missing":
		a.State = gen.AgentStateMissing
	case contains(failingReasons, reason):
		a.State, a.Detail = gen.AgentStateFailing, ptr(strings.TrimSuffix(strings.TrimSpace(st.Pod), ":"))
	default:
		a.State, a.Detail = gen.AgentStateStarting, ptr(strings.TrimSuffix(strings.TrimSpace(st.Pod), ":"))
	}
	switch st.Grant {
	case "Accepted":
		a.Grant.State = gen.GrantStateAccepted
	case "pending":
		a.Grant.State = gen.GrantStatePending
	case "missing":
		a.Grant.State = gen.GrantStateMissing
	default:
		a.Grant.State, a.Grant.Reason = gen.GrantStateRefused, ptr(st.Grant)
	}
	if !st.ExpiresAt.IsZero() {
		a.Grant.ExpiresAt = ptr(st.ExpiresAt.UTC())
	}
	if st.Grant != "missing" {
		a.Grant.Secrets, a.Grant.Hosts = ptr(orEmpty(st.Secrets)), ptr(orEmpty(st.Hosts))
	}
	switch st.Workspace {
	case "Bound":
		a.Workspace.State = gen.AgentWorkspaceStateReady
	case "Pending":
		a.Workspace.State = gen.AgentWorkspaceStatePending
	case "Lost":
		a.Workspace.State = gen.AgentWorkspaceStateLost
	default:
		a.Workspace.State = gen.AgentWorkspaceStateMissing
	}
	return a
}

// RunOf is a run's state (agent.RunStatus) as the API says it.
func RunOf(r agent.RunStatus) gen.Run {
	out := gen.Run{Name: r.Name, Repository: r.Repo}
	if r.Harness != "" {
		out.Harness = ptr(r.Harness)
	}
	switch r.State {
	case "Running":
		out.State = gen.RunStateRunning
	case "Ending":
		out.State = gen.RunStateEnding
	case "Succeeded":
		out.State = gen.RunStateSucceeded
	case "Failed":
		out.State = gen.RunStateFailed
	case "DeadlineExceeded":
		out.State = gen.RunStateDeadlineExceeded
	default:
		out.State = gen.RunStatePending
	}
	if !r.Started.IsZero() {
		out.StartedAt = ptr(r.Started.UTC())
		out.DurationSeconds = ptr(int(r.Duration / time.Second))
	}
	if r.ExitCode != nil {
		out.ExitCode = ptr(int(*r.ExitCode))
	}
	if r.Reason != "" {
		out.Reason = ptr(r.Reason)
	}
	if label := r.Annotations[controller.AnnotationTrigger]; label != "" {
		if n, err := strconv.Atoi(r.Labels[controller.LabelIssue]); err == nil {
			out.Trigger = &struct {
				Issue int    `json:"issue"`
				Label string `json:"label"`
			}{Issue: n, Label: label}
		}
	}
	return out
}

// DecisionOf is one of angband-authz's records as the API says it: the request and the verdict, never where it
// came from inside the cluster (the record's namespace, pod and address stay out).
func DecisionOf(d agent.Decision) gen.Decision {
	str := func(k string) string { s, _ := d.Record[k].(string); return s }
	out := gen.Decision{Time: d.Time.UTC(), Method: str("method"), Host: str("host"), Path: str("path"),
		Verdict: gen.DecisionVerdict(str("msg"))}
	if out.Verdict != gen.Allow {
		out.Verdict = gen.Deny // anything but an allow is a deny: fail closed in what we report too
	}
	if s, ok := d.Record["secrets"].([]any); ok && len(s) > 0 {
		names := make([]string, 0, len(s))
		for _, x := range s {
			names = append(names, fmt.Sprint(x))
		}
		out.Secrets = &names
	}
	if r := str("reason"); r != "" {
		out.Reason = &r
	}
	if x := str("detail"); x != "" {
		out.Detail = &x
	}
	if l, ok := d.Record["leak"].(bool); ok && out.Verdict == gen.Deny {
		out.Leak = &l
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
