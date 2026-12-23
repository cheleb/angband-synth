//go:build e2e

package e2e

import (
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Step 15d of plans/several-organizations.md: a person's own subscription is the default, for agents and runs. A
// labelled run on it is T118a (TestLabeller); the organization's access asked for is T150 (TestFederatedRequired).
func TestPersonalDefault(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the users' subscriptions are made up")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	carol, _ := apiUser(t, c, "e2e-carol", carolID)

	t.Run("T152a with no --anthropic, Alice's agent has her subscription", func(t *testing.T) {
		const name = "t152a"
		t.Cleanup(func() { agentDown(t, alice.ns, name) })
		r := alice.run(t, "", "up", E.repo, "--name", name, "--ttl", "5m")
		if r.code != 0 || strings.Contains(r.stdout, "your preference") {
			t.Fatalf("Alice's up, with no preference: %s", r)
		}
		if s := E.grantSecrets(t, alice.ns, name); !strings.Contains(s, "CLAUDE_OAUTH") || strings.Contains(s, "ANTHROPIC_FEDERATED") {
			t.Errorf("her agent's grant holds %s, want her subscription", s)
		}
	})

	t.Run("T152c Carol, with no subscription: refused, saying what to do", func(t *testing.T) {
		const name = "t152c"
		t.Cleanup(func() { agentDown(t, carol.ns, name) })
		r := carol.run(t, "", "up", E.repo, "--name", name, "--ttl", "5m")
		if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, "store it with angband secrets set CLAUDE_OAUTH") {
			t.Fatalf("Carol's up, with no subscription: %s", r)
		}
		if _, err := E.kc.AppsV1().StatefulSets(carol.ns).Get(bg(t), "agent-"+name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("an agent started anyway: %v", err)
		}
	})
}
