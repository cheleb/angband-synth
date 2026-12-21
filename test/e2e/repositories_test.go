//go:build e2e

package e2e

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// Phase 8, step 7a: the controller watches Repository objects, each with its own triggers (T126). angband-spike's is the
// chart's; the tests make angband-spike-other's while everything runs.
func TestRepositoryObjects(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake GitHub's second repository")
	}
	repos := E.dyn.Resource(v1alpha1.RepositoryResource)
	other := *E
	other.repo = E.repo + "-other"
	name := v1alpha1.RepositoryName(other.repo)
	const label = "angband:e2e-own"
	t.Cleanup(func() { _ = repos.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{}) })

	ready := func(t *testing.T, name, reason string) {
		t.Helper()
		var c *metav1.Condition
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool {
			u, err := repos.Get(bg(t), name, metav1.GetOptions{})
			if err != nil {
				return false
			}
			var r v1alpha1.Repository
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &r); err != nil {
				t.Fatal(err)
			}
			c = meta.FindStatusCondition(r.Status.Conditions, "Ready")
			return c != nil && c.Reason == reason && c.ObservedGeneration == r.Generation
		}) {
			t.Fatalf("%s: %+v, want %s", name, c, reason)
		}
	}
	scope := func(t *testing.T) []string {
		t.Helper()
		g, err := E.dyn.Resource(agentGrantGVR).Namespace(E.ns).Get(bg(t), "angband-controller", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		s, _, _ := unstructured.NestedStringSlice(g.Object, "spec", "scopes", "GITHUB_APP_TRIGGERS", "repositories")
		return s
	}
	short := strings.SplitN(E.repo, "/", 2)[1]
	watched, watchedOther := E.scoped(t, E.repo), E.scoped(t, E.repo+"-other") // as the grant names them (step 14b)

	t.Run("T126a the chart's repository is watched, and only it", func(t *testing.T) {
		ready(t, v1alpha1.RepositoryName(E.repo), "Watched")
		if s := scope(t); !slices.Equal(s, []string{watched}) {
			t.Errorf("the controller's grant is for %v", s)
		}
	})

	t.Run("T126b a profile triggers may not use here: not watched, and why", func(t *testing.T) {
		if _, err := repos.Create(bg(t), repositoryObject(name, other.repo, label, "mirror"), metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		ready(t, name, "Invalid")
		if s := scope(t); !slices.Equal(s, []string{watched}) {
			t.Errorf("the controller's grant is for %v", s)
		}
	})

	t.Run("T126c declared while everything runs: its label starts its own trigger, not the other repository's", func(t *testing.T) {
		u, err := repos.Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		u.Object["spec"] = repositoryObject(name, other.repo, label, "repo-rw").Object["spec"]
		if _, err := repos.Update(bg(t), u, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		ready(t, name, "Watched")
		ready(t, v1alpha1.RepositoryName(E.repo), "Watched")
		if s := scope(t); !slices.Equal(s, []string{watched, watchedOther}) {
			t.Errorf("the controller's grant is for %v", s)
		}
		// The controls: each repository with the other's label.
		notOwn := other.newIssue(t, "T126 the other repository's label")
		other.labelIssue(t, owner, notOwn, "angband:e2e")
		notHere := E.newIssue(t, "T126 a label that isn't this repository's")
		E.labelIssue(t, owner, notHere, label)
		n := other.newIssue(t, "T126 its own trigger")
		other.labelIssue(t, aliceWriter, n, label) // a user: since step 15d the run is hers
		s := other.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
		if !hasComment(s, "Started run `"+short+"-other-") || len(other.issueJobs(t, n)) != 1 {
			t.Errorf("comments %q, %d Jobs", s.comments, len(other.issueJobs(t, n)))
		}
		for e, n := range map[*env]int{&other: notOwn, E: notHere} {
			if s := e.issueState(t, n); len(s.comments) != 0 || len(e.issueJobs(t, n)) != 0 {
				t.Errorf("%s#%d: comments %q, %d Jobs: want nothing", e.repo, n, s.comments, len(e.issueJobs(t, n)))
			}
		}
	})

	t.Run("T126d removed: the controller's access goes with it", func(t *testing.T) {
		if err := repos.Delete(bg(t), name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return slices.Equal(scope(t), []string{watched}) }) {
			t.Errorf("the controller's grant is still for %v", scope(t))
		}
	})

	t.Run("T126e angband-users can give the controller nothing more (its admission policy)", func(t *testing.T) {
		as, err := dynamic.NewForConfig(reconcilerConfig())
		if err != nil {
			t.Fatal(err)
		}
		write := func(name string, change func(spec map[string]any)) error {
			spec := map[string]any{"secrets": []any{"GITHUB_APP_TRIGGERS"}, "hosts": []any{"api.github.com"},
				"scopes": map[string]any{"GITHUB_APP_TRIGGERS": map[string]any{"repositories": []any{watched}}}}
			change(spec)
			g := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
				"metadata": map[string]any{"name": name, "namespace": E.ns}, "spec": spec}}
			_, err := as.Resource(agentGrantGVR).Namespace(E.ns).Apply(bg(t), name, g, metav1.ApplyOptions{FieldManager: "angband-users", Force: true, DryRun: []string{metav1.DryRunAll}})
			return err
		}
		if err := write("angband-controller", func(map[string]any) {}); err != nil {
			t.Fatalf("the control: %v", err)
		}
		for what, change := range map[string]func(map[string]any){
			"another secret": func(s map[string]any) { s["secrets"] = []any{"GITHUB_APP_TRIGGERS", "GITHUB_APP_RW"} },
			"another host":   func(s map[string]any) { s["hosts"] = []any{"api.github.com", "example.com"} },
		} {
			if err := write("angband-controller", change); err == nil || !strings.Contains(err.Error(), "only GITHUB_APP_TRIGGERS, scoped") {
				t.Errorf("%s: %v", what, err)
			}
		}
		if err := write("t126-agent", func(map[string]any) {}); err == nil || !strings.Contains(err.Error(), "forbidden") {
			t.Errorf("another agent's grant: %v", err)
		}
	})
}

func repositoryObject(name, repo, label, profile string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "Repository",
		"metadata": map[string]any{"name": name},
		"spec": map[string]any{"repository": repo, "profile": profile,
			"triggers": []any{map[string]any{"label": label, "command": []any{"sh", "-c", "echo its own trigger"}}}}}}
}
