//go:build e2e

package e2e

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// Several organizations, angband-api's and the controller's part (plans/several-organizations.md, step 14c; T147).
// The fake GitHub has org-b, its own App, and a repository named as the catalog's (angband-spike): Alice writes both
// and is org-b's repository's admin; Bob has no access to org-b's (FAKE_GITHUB_ROLES).
func TestOrganizations(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake GitHub's second organization")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	aliceNS := agent.UserNamespace(aliceID)
	orgB := *E
	orgB.repo = "org-b/angband-spike"
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")
	if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return E.installationAccepted(t, "org-b") == "True/Valid" }) {
		t.Fatalf("org-b's installation: %q, want True/Valid", E.installationAccepted(t, "org-b"))
	}
	scope := func(t *testing.T, name string) []string {
		t.Helper()
		g, err := E.dyn.Resource(agent.GrantGVR).Namespace(aliceNS).Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		s, _, _ := unstructured.NestedStringSlice(g.Object, "spec", "scopes", "GITHUB_APP_RW", "repositories")
		return s
	}
	reads := func(t *testing.T, name string, repos ...string) []int {
		var out []int
		for _, r := range repos {
			out = append(out, E.curlIn(t, aliceNS, agent.PodName(name), `-H "Authorization: token $GH_TOKEN" https://api.github.com/repos/`+r).code)
		}
		return out
	}

	t.Run("T147a Alice's agents on each organization's angband-spike, each reaching only its own", func(t *testing.T) {
		for name, repo := range map[string]string{"t147a": E.repo, "t147b": orgB.repo} {
			t.Cleanup(func() { agentDown(t, aliceNS, name) })
			// up clones: through its owner's installation.
			if r := alice.run(t, "", "up", repo, "--name", name, "--ttl", "10m"); r.code != 0 {
				t.Fatalf("up %s: %s", repo, r)
			}
			if s := scope(t, name); !slices.Equal(s, []string{repo}) {
				t.Errorf("%s's grant: %v, want %s", name, s, repo)
			}
		}
		if got := reads(t, "t147a", E.repo, orgB.repo); !slices.Equal(got, []int{200, 404}) {
			t.Errorf("t147a reads %v, want its own only (200 404)", got)
		}
		if got := reads(t, "t147b", E.repo, orgB.repo); !slices.Equal(got, []int{404, 200}) {
			t.Errorf("t147b reads %v, want its own only (404 200)", got)
		}
	})

	t.Run("T147b Bob, with no access on org-b, is refused there", func(t *testing.T) {
		if r := bob.run(t, "", "up", orgB.repo, "--name", "t147-bob", "--ttl", "5m"); r.code == 0 || !strings.Contains(r.stderr, "you have no access to org-b/angband-spike") {
			t.Errorf("Bob on org-b: %s", r)
		}
	})

	t.Run("T147c an organization Angband isn't installed on: refused, and why", func(t *testing.T) {
		if r := alice.run(t, "", "up", "org-z/angband-spike", "--name", "t147-z", "--ttl", "5m"); r.code == 0 || !strings.Contains(r.stderr, "Angband isn't installed on org-z") {
			t.Errorf("org-z: %s", r)
		}
		if r := alice.run(t, "", "repositories", "declare", "org-z/angband-spike"); r.code == 0 || !strings.Contains(r.stderr, "Angband isn't installed on org-z") {
			t.Errorf("declaring org-z's: %s", r)
		}
	})

	repos := E.dyn.Resource(v1alpha1.RepositoryResource)
	const label = "angband:t147"
	name := v1alpha1.RepositoryName(orgB.repo)
	t.Cleanup(func() { _ = repos.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{}) })
	ran := func(t *testing.T, e *env, label string) {
		t.Helper()
		n := e.newIssue(t, "T147 a label on "+e.repo)
		e.labelIssue(t, aliceWriter, n, label)
		s := e.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
		if !hasComment(s, "succeeded") {
			t.Errorf("%s: comments %q, want it succeeded", e.repo, s.comments)
		}
	}
	ready := func(t *testing.T, repo string) string {
		r, err := repos.Get(bg(t), v1alpha1.RepositoryName(repo), metav1.GetOptions{})
		if err != nil {
			return err.Error()
		}
		conds, _, _ := unstructured.NestedSlice(r.Object, "status", "conditions")
		for _, c := range conds {
			if m, _ := c.(map[string]any); m["type"] == "Ready" {
				return m["reason"].(string)
			}
		}
		return "none"
	}

	t.Run("T147d declared in org-b, a label in each organization starts a run", func(t *testing.T) {
		if r := alice.run(t, "", "repositories", "declare", orgB.repo); r.code != 0 {
			t.Fatalf("declare: %s", r)
		}
		if r := alice.run(t, "", "repositories", "trigger", orgB.repo, label, "--profile", "repo-rw", "--", "sh", "-c", "echo t147"); r.code != 0 {
			t.Fatalf("trigger: %s", r)
		}
		if !eventually(30*time.Second, time.Second, func() bool { return ready(t, orgB.repo) == v1alpha1.ReasonWatched }) {
			t.Fatalf("org-b's repository: %s, want Watched", ready(t, orgB.repo))
		}
		ran(t, &orgB, label)
		ran(t, E, "angband:e2e-me")
	})

	t.Run("T147e org-b's installation suspended: org-a's repositories still watched and run", func(t *testing.T) {
		E.gh(t, owner, "POST", "/_fake/suspended/org-b", nil)
		t.Cleanup(func() { E.gh(t, owner, "DELETE", "/_fake/suspended/org-b", nil) })
		ran(t, E, "angband:e2e-me")
		if got := ready(t, E.repo); got != v1alpha1.ReasonWatched {
			t.Errorf("%s: %s, want Watched", E.repo, got)
		}
	})

	t.Run("T147f org-b's installation not accepted: its repository NotInstalled, org-a's watched", func(t *testing.T) {
		E.deleteInstallation(t, "org-b")
		if !eventually(30*time.Second, time.Second, func() bool { return ready(t, orgB.repo) == v1alpha1.ReasonNotInstalled }) {
			t.Errorf("org-b's repository: %s, want NotInstalled", ready(t, orgB.repo))
		}
		if !eventually(30*time.Second, time.Second, func() bool { return ready(t, E.repo) == v1alpha1.ReasonWatched }) {
			t.Errorf("%s: %s, want Watched", E.repo, ready(t, E.repo))
		}
	})
}
