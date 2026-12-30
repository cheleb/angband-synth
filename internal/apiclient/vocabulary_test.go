package apiclient

import (
	"reflect"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api"
)

// The CLI prints what internal/agent says. Through the API, the same words must come back: the API's vocabulary
// (internal/api) then this package's inverse give the status the kubeconfig's way would have printed.
func TestRoundTrip(t *testing.T) {
	exp := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, st := range []agent.Status{
		{Name: "orca", Repo: "cheleb/angband-orca", Harness: "antigravity", Pod: "Ready", Grant: "Accepted", ExpiresAt: exp, Workspace: "Bound",
			Secrets: []string{"GITHUB_APP_RW"}, Hosts: []string{"api.github.com"}},
		{Name: "orca", Repo: "cheleb/angband-orca", Pod: "missing", Grant: "missing", Workspace: "missing"},
		{Name: "orca", Repo: "cheleb/angband-orca", Pod: "ImagePullBackOff: back-off pulling", Grant: "pending", Workspace: "Pending",
			Secrets: []string{}, Hosts: []string{}},
		{Name: "orca", Repo: "cheleb/angband-orca", Pod: "ContainerCreating", Grant: "UnknownSecret: no secret X", Workspace: "Lost",
			Secrets: []string{}, Hosts: []string{}},
	} {
		if got := StatusOf(api.AgentOf(st)); !reflect.DeepEqual(got, st) {
			t.Errorf("agent:\n got %+v\nwant %+v", got, st)
		}
	}
	code := int32(3)
	for _, r := range []agent.RunStatus{
		{Name: "orca-x1", Repo: "cheleb/angband-orca", State: "Pending"},
		{Name: "orca-x1", Repo: "cheleb/angband-orca", Harness: "claude", State: "Failed", Started: exp, Duration: 90 * time.Second, ExitCode: &code, Reason: "NoContract"},
		{Name: "orca-x1", Repo: "cheleb/angband-orca", State: "Succeeded", Started: exp, Duration: time.Second, ExitCode: new(int32(0)),
			Labels: map[string]string{"angband.io/issue": "42"}, Annotations: map[string]string{"angband.io/trigger": "angband:orca"}},
	} {
		if got := RunStatusOf(api.RunOf(r)); !reflect.DeepEqual(got, r) {
			t.Errorf("run:\n got %+v\nwant %+v", got, r)
		}
	}
	// A decision: its one line is the same, whichever record it came from.
	authz := agent.Decision{Time: exp, Record: map[string]any{"msg": "deny", "method": "POST", "host": "api.github.com", "path": "/graphql",
		"reason": "host not allowed", "secrets": []any{"GITHUB_APP_RW"}, "namespace": "angband-u-x", "pod": "agent-orca-0"}}
	if got, want := DecisionOf(api.DecisionOf(authz)).Line(), authz.Line(); got != want {
		t.Errorf("decision:\n got %q\nwant %q", got, want)
	}
}
