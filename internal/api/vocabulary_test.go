package api

import (
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

func TestAgentOf(t *testing.T) {
	exp := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		st        agent.Status
		state     gen.AgentState
		detail    string
		grant     gen.GrantState
		workspace gen.AgentWorkspaceState
	}{
		{"ready", agent.Status{Pod: "Ready", Grant: "Accepted", Workspace: "Bound", ExpiresAt: exp}, gen.AgentStateReady, "", gen.GrantStateAccepted, gen.AgentWorkspaceStateReady},
		{"creating", agent.Status{Pod: "ContainerCreating: ", Grant: "pending", Workspace: "Pending"}, gen.AgentStateStarting, "ContainerCreating", gen.GrantStatePending, gen.AgentWorkspaceStatePending},
		{"crash loop", agent.Status{Pod: "CrashLoopBackOff: back-off 5m0s", Grant: "Accepted", Workspace: "Bound"}, gen.AgentStateFailing, "CrashLoopBackOff: back-off 5m0s", gen.GrantStateAccepted, gen.AgentWorkspaceStateReady},
		{"bad image", agent.Status{Pod: "ImagePullBackOff: not found", Grant: "Accepted", Workspace: "Bound"}, gen.AgentStateFailing, "ImagePullBackOff: not found", gen.GrantStateAccepted, gen.AgentWorkspaceStateReady},
		{"running, not ready", agent.Status{Pod: "Running", Grant: "Accepted", Workspace: "Bound"}, gen.AgentStateStarting, "Running", gen.GrantStateAccepted, gen.AgentWorkspaceStateReady},
		{"gone", agent.Status{Pod: "missing", Grant: "missing", Workspace: "missing"}, gen.AgentStateMissing, "", gen.GrantStateMissing, gen.AgentWorkspaceStateMissing},
		{"refused", agent.Status{Pod: "Ready", Grant: "Refused: host evil.example is not allowed", Workspace: "Lost"}, gen.AgentStateReady, "", gen.GrantStateRefused, gen.AgentWorkspaceStateLost},
	}
	for _, c := range cases {
		c.st.Name, c.st.Repo, c.st.Secrets = "orca", "cheleb/angband-orca", []string{"GITHUB_APP_RW"}
		a := AgentOf(c.st)
		if a.State != c.state || deref(a.Detail) != c.detail || a.Grant.State != c.grant || a.Workspace.State != c.workspace {
			t.Errorf("%s: %s %q, grant %s, workspace %s; want %s %q, %s, %s", c.name, a.State, deref(a.Detail), a.Grant.State,
				a.Workspace.State, c.state, c.detail, c.grant, c.workspace)
		}
		if c.grant == gen.GrantStateRefused && deref(a.Grant.Reason) != c.st.Grant {
			t.Errorf("%s: reason %q", c.name, deref(a.Grant.Reason))
		}
		if c.grant != gen.GrantStateMissing && (a.Grant.Secrets == nil || (*a.Grant.Secrets)[0] != "GITHUB_APP_RW" || a.Grant.Hosts == nil) {
			t.Errorf("%s: the grant's secrets and hosts are missing", c.name)
		}
	}
}

func TestRunOf(t *testing.T) {
	code := int32(3)
	r := RunOf(agent.RunStatus{Name: "orca-x1y2z", Repo: "cheleb/angband-orca", State: "DeadlineExceeded",
		Started: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), Duration: 90 * time.Second, ExitCode: &code,
		Labels: map[string]string{"angband.io/issue": "42"}, Annotations: map[string]string{"angband.io/trigger": "angband:orca"}})
	if r.State != gen.RunStateDeadlineExceeded || *r.DurationSeconds != 90 || *r.ExitCode != 3 || r.Trigger == nil ||
		r.Trigger.Issue != 42 || r.Trigger.Label != "angband:orca" {
		t.Errorf("RunOf = %+v", r)
	}
	if p := RunOf(agent.RunStatus{Name: "x", State: "Pending"}); p.State != gen.RunStatePending || p.StartedAt != nil || p.Trigger != nil {
		t.Errorf("a pending run: %+v", p)
	}
}

func TestDecisionOf(t *testing.T) {
	at := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	allow := DecisionOf(agent.Decision{Time: at, Record: map[string]any{"msg": "allow", "method": "GET", "host": "api.github.com",
		"path": "/user", "secrets": []any{"GITHUB_APP_RW"}, "namespace": "angband-u-x", "pod": "agent-orca-0", "source": "10.0.0.1"}})
	if allow.Verdict != gen.Allow || allow.Host != "api.github.com" || allow.Secrets == nil || (*allow.Secrets)[0] != "GITHUB_APP_RW" || allow.Leak != nil {
		t.Errorf("allow: %+v", allow)
	}
	deny := DecisionOf(agent.Decision{Time: at, Record: map[string]any{"msg": "deny", "method": "POST", "host": "evil.example",
		"path": "/", "reason": "placeholder on a host it isn't allowed on", "leak": true}})
	if deny.Verdict != gen.Deny || deref(deny.Reason) == "" || deny.Leak == nil || !*deny.Leak {
		t.Errorf("deny: %+v", deny)
	}
	if odd := DecisionOf(agent.Decision{Time: at, Record: map[string]any{"msg": "maybe"}}); odd.Verdict != gen.Deny {
		t.Errorf("an unknown verdict reported as %s, want deny", odd.Verdict)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
