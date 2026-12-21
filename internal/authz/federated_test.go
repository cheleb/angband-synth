package authz

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// The organization's access (an anthropic-wif secret) in a user's namespace needs their grant on the repository's
// organization: for agents, or for runs when the controller wrote the grant (step 15b).
func TestFederatedNotGranted(t *testing.T) {
	p := &Policy{Secrets: []*Secret{
		{Name: "ANTHROPIC_FEDERATED", Kind: "anthropic-wif"},
		{Name: "CLAUDE_OAUTH", Kind: "file"},
		{Name: "GITHUB_APP_RW", Kind: "github-app", Scopable: true, Installation: false, Owner: "org-a"}, // the catalog names its owner (14a)
	}}
	agents := map[string]v1alpha1.FederatedAccess{"org-a": {Agents: true}}
	runs := map[string]v1alpha1.FederatedAccess{"org-a": {Runs: true}}
	grant := func(user, by, repo string, fed map[string]v1alpha1.FederatedAccess, secrets ...string) *AgentGrant {
		return &AgentGrant{Namespace: "ns", Name: "a", User: user, CreatedBy: by, Repo: repo, Federated: fed,
			Spec: AgentGrantSpec{Secrets: append([]string{"GITHUB_APP_RW"}, secrets...),
				Scopes: map[string]Scope{"GITHUB_APP_RW": {Repositories: []string{"angband-spike"}}}}}
	}
	for name, c := range map[string]struct {
		g    *AgentGrant
		want string // "": accepted; else in the refusal
	}{
		"an agent, granted for agents":         {grant("u1", "angband-api", "org-a/angband-spike", agents, "ANTHROPIC_FEDERATED"), ""},
		"the owner as GitHub spells it":        {grant("u1", "angband-api", "Org-A/angband-spike", agents, "ANTHROPIC_FEDERATED"), ""},
		"an agent, granted for runs only":      {grant("u1", "angband-api", "org-a/angband-spike", runs, "ANTHROPIC_FEDERATED"), "on org-a for agents"},
		"a run, granted for runs":              {grant("u1", ControllerGrant, "org-a/angband-spike", runs, "ANTHROPIC_FEDERATED"), ""},
		"a run, granted for agents only":       {grant("u1", ControllerGrant, "org-a/angband-spike", agents, "ANTHROPIC_FEDERATED"), "on org-a for runs"},
		"by hand, no grant":                    {grant("u1", "", "org-a/angband-spike", nil, "ANTHROPIC_FEDERATED"), "no admin granted user u1"},
		"another organization":                 {grant("u1", "angband-api", "org-b/angband-spike", agents, "ANTHROPIC_FEDERATED"), "on org-b"},
		"no repository named":                  {grant("u1", "angband-api", "", agents, "ANTHROPIC_FEDERATED"), "names no repository"},
		"a scope that isn't the repository":    {grant("u1", "angband-api", "org-a/other", agents, "ANTHROPIC_FEDERATED"), "names angband-spike"},
		"a subscription needs no grant":        {grant("u1", "angband-api", "", nil, "CLAUDE_OAUTH"), "no CLAUDE_OAUTH"},
		"the shared namespace isn't a user's":  {grant("", ControllerGrant, "", nil, "ANTHROPIC_FEDERATED"), ""},
		"a scope with the owner, and the repo": {grant("u1", "angband-api", "org-a/angband-spike", agents, "ANTHROPIC_FEDERATED"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "a scope with the owner, and the repo" {
				c.g.Spec.Scopes["GITHUB_APP_RW"] = Scope{Repositories: []string{"org-a/angband-spike"}}
			}
			if name == "a subscription needs no grant" {
				// A personal secret with no value: refused for that, never for the organization's access.
				p.Secrets[1].Personal, p.Secrets[1].PerUser = true, map[string]string{}
				defer func() { p.Secrets[1].Personal, p.Secrets[1].PerUser = false, nil }()
			}
			ok, reason, msg := CheckGrant(p, c.g)
			switch {
			case c.want == "" && !ok:
				t.Errorf("refused: %s: %s", reason, msg)
			case c.want != "" && name == "a subscription needs no grant":
				if reason == ReasonFederatedNotGranted || !strings.Contains(msg, c.want) {
					t.Errorf("got %v %s: %s", ok, reason, msg)
				}
			case c.want != "" && (ok || reason != ReasonFederatedNotGranted || !strings.Contains(msg, c.want)):
				t.Errorf("got %v %s: %s, want FederatedNotGranted with %q", ok, reason, msg, c.want)
			}
		})
	}
}

// The store reads the Users' grants and says when they changed (a new look at the grants' status).
func TestFederatedStore(t *testing.T) {
	f := NewFederated()
	user := func(fed map[string]any) *unstructured.Unstructured {
		spec := map[string]any{"github": "bob", "githubId": int64(2)}
		if fed != nil {
			spec["federated"] = fed
		}
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "User",
			"metadata": map[string]any{"name": "u1"}, "spec": spec}}
	}
	if f.Upsert(user(nil)) || f.Of("u1") != nil {
		t.Fatal("a user with no grant changed something")
	}
	if !f.Upsert(user(map[string]any{"org-a": map[string]any{"agents": true}})) || !f.Of("u1")["org-a"].Agents {
		t.Fatalf("a grant given: %v", f.Of("u1"))
	}
	if f.Upsert(user(map[string]any{"org-a": map[string]any{"agents": true}})) {
		t.Error("the same grant again: a change")
	}
	if !f.Upsert(user(map[string]any{"org-a": map[string]any{"runs": true}})) || f.Of("u1")["org-a"].Agents {
		t.Errorf("a grant changed: %v", f.Of("u1"))
	}
	if !f.Upsert(user(nil)) || f.Of("u1") != nil {
		t.Error("a grant taken back")
	}
	f.Upsert(user(map[string]any{"org-a": map[string]any{"runs": true}}))
	if !f.Delete("u1") || f.Of("u1") != nil {
		t.Error("a user removed")
	}
}
