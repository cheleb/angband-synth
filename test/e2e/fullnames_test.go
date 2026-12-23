//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/cheleb/angband-synth/internal/agent"
)

// Step 14b (plans/several-organizations.md): the e2e catalog names its installation's owner (angband-e2e), so the
// writers name repositories in full: angband-api in the users' grants, angband-users in the controller's, the
// controller in its runs'. Since step 17 the catalog has no installation of its own: a grant with a short name, from
// before, isn't accepted (OwnerRequired), and gets the full name when extended.
func TestFullNames(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: OrbStack's catalog names no owner yet (docs/installation.md)")
	}
	if E.scoped(t, E.repo) != E.repo {
		t.Fatalf("the e2e catalog names no owner (deploy/values/e2e.yaml): want %s's grants in full", E.repo)
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	aliceNS := "angband-u-" + aliceID
	_, short, _ := strings.Cut(E.repo, "/")
	const name = "t146"
	t.Cleanup(func() { agentDown(t, aliceNS, name) })
	scope := func(t *testing.T, ns, grant string) []string {
		t.Helper()
		g, err := E.dyn.Resource(agent.GrantGVR).Namespace(ns).Get(bg(t), grant, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		s, _, _ := unstructured.NestedStringSlice(g.Object, "spec", "scopes", "GITHUB_APP_RW", "repositories")
		return s
	}
	accepted := func(t *testing.T) string {
		t.Helper()
		var got string
		eventually(15*time.Second, 250*time.Millisecond, func() bool { got = E.acceptedIn(t, aliceNS, name); return got == "True/Valid" })
		return got
	}

	t.Run("T146a Alice's agent: its grant names the repository in full, and works", func(t *testing.T) {
		// up clones through the grant: the full name reaches the repository.
		if r := alice.run(t, "", "up", E.repo, "--name", name, "--ttl", "10m"); r.code != 0 {
			t.Fatalf("up: %s", r)
		}
		if s := scope(t, aliceNS, name); !slices.Equal(s, []string{E.repo}) {
			t.Errorf("the grant's scope %v, want %s", s, E.repo)
		}
		if got := accepted(t); got != "True/Valid" {
			t.Errorf("the grant: %s", got)
		}
	})

	t.Run("T146b a short name from before isn't accepted, saying why; extended, it becomes the full one", func(t *testing.T) {
		b := []byte(`{"spec":{"scopes":{"GITHUB_APP_RW":{"repositories":["` + short + `"]}}}}`)
		if _, err := E.dyn.Resource(agent.GrantGVR).Namespace(aliceNS).Patch(bg(t), name, "application/merge-patch+json", b, metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		if !eventually(15*time.Second, 250*time.Millisecond, func() bool {
			return slices.Equal(scope(t, aliceNS, name), []string{short}) && E.acceptedIn(t, aliceNS, name) == "False/OwnerRequired"
		}) {
			t.Fatalf("the short name: %v %s", scope(t, aliceNS, name), E.acceptedIn(t, aliceNS, name))
		}
		if r := alice.run(t, "", "extend", name, "--ttl", "10m"); r.code != 0 {
			t.Fatalf("extend: %s", r)
		}
		if s := scope(t, aliceNS, name); !slices.Equal(s, []string{E.repo}) {
			t.Errorf("extended, the scope %v, want %s", s, E.repo)
		}
		if got := accepted(t); got != "True/Valid" {
			t.Errorf("the grant: %s", got)
		}
	})

	t.Run("T146c the controller's grant and its run's name the repository in full", func(t *testing.T) {
		g, err := E.dyn.Resource(agent.GrantGVR).Namespace(E.ns).Get(bg(t), "angband-controller", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if s, _, _ := unstructured.NestedStringSlice(g.Object, "spec", "scopes", "GITHUB_APP_TRIGGERS", "repositories"); !slices.Contains(s, E.repo) {
			t.Errorf("the controller's grant: %v, want %s in it", s, E.repo)
		}
		n := E.newIssue(t, "T146 a run's grant")
		E.labelIssue(t, aliceWriter, n, "angband:e2e")
		s := E.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
		if !hasComment(s, "succeeded") {
			t.Fatalf("labels %v, comments %q: want it succeeded", s.labels, s.comments)
		}
		jobs := E.issueJobs(t, n)
		if len(jobs) != 1 {
			t.Fatalf("%d Jobs for the issue, want 1", len(jobs))
		}
		if s := scope(t, jobs[0].Namespace, jobs[0].Name); !slices.Equal(s, []string{E.repo}) {
			t.Errorf("the run's grant: %v, want %s", s, E.repo)
		}
	})
}
