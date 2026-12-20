//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/retry"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// Phase 8, step 7b: whoever is admin of a repository on GitHub declares it through the API, and changes its triggers
// (T127). On the fake, Bob is admin of angband-spike-other (FAKE_GITHUB_ADMINS) and the others write; Alice is the
// Angband admin.
func TestDeclareRepository(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake GitHub's second repository")
	}
	c := apiConnect(t)
	repos := E.dyn.Resource(v1alpha1.RepositoryResource)
	other := *E
	other.repo = E.repo + "-other"
	name := v1alpha1.RepositoryName(other.repo)
	const label = "angband:e2e-declared"
	t.Cleanup(func() { _ = repos.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{}) })
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	carol, _ := apiUser(t, c, "e2e-carol", carolID)
	refused := func(t *testing.T, u user, want string, args ...string) {
		t.Helper()
		if r := u.run(t, "", append([]string{"repositories"}, args...)...); r.code == 0 || !strings.Contains(r.stderr, want) {
			t.Errorf("%s, %v: %s; want %q", u.name, args, r, want)
		}
	}
	exists := func(t *testing.T) bool {
		t.Helper()
		l, err := repos.List(bg(t), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(l.Items, func(u unstructured.Unstructured) bool { return u.GetName() == name })
	}
	trigger := []string{"trigger", other.repo, label, "--profile", "repo-rw"}
	command := []string{"--", "sh", "-c", "sleep 20; echo declared"}

	t.Run("T127a only its admin on GitHub declares it, and only where the App is", func(t *testing.T) {
		refused(t, carol, "aren't an admin of", "declare", other.repo)
		refused(t, alice, "aren't an admin of", "declare", other.repo) // an Angband admin is no exception
		refused(t, bob, "has no access to", "declare", E.repo+"-nowhere")
		if exists(t) {
			t.Fatal("declared all the same")
		}
		if r := bob.run(t, "", "repositories", "declare", strings.ToUpper(other.repo)); r.code != 0 || !strings.Contains(r.stdout, other.repo+": declared") {
			t.Fatalf("Bob: %s", r)
		}
		refused(t, bob, "declared already", "declare", other.repo)
	})

	t.Run("T127b its label starts its own trigger, as the labeller", func(t *testing.T) {
		if r := bob.run(t, "", slices.Concat([]string{"repositories"}, trigger, command)...); r.code != 0 {
			t.Fatalf("trigger: %s", r)
		}
		if !eventually(30*time.Second, time.Second, func() bool {
			r := carol.run(t, "", "repositories") // everyone sees them
			return slices.ContainsFunc(strings.Split(r.stdout, "\n"), func(l string) bool {
				return slices.Equal(strings.Fields(l), []string{other.repo, "e2e-bob", "watched", label, "repo-rw", "labeller"})
			})
		}) {
			t.Fatalf("not watched: %s", carol.run(t, "", "repositories"))
		}
		n := other.newIssue(t, "T127 labelled by Alice")
		other.labelIssue(t, aliceWriter, n, label)
		// Meanwhile, nobody takes the controller's access away: it couldn't report the run's end.
		other.waitIssue(t, n, 2*time.Minute, "running", func(s issueState) bool { return slices.Contains(s.labels, "angband:running") })
		going := fmt.Sprintf("has a run going (issue #%d)", n)
		refused(t, bob, going, "remove", other.repo, "--yes")
		refused(t, alice, going, "remove", other.repo, "--yes")
		refused(t, bob, going, "untrigger", other.repo, label)
		s := other.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
		if !hasComment(s, "as @e2e-alice, in their namespace") || !hasComment(s, "succeeded") || len(other.issueJobsIn(t, other.ns, n)) != 0 {
			t.Errorf("comments %q, %d Jobs in the shared namespace", s.comments, len(other.issueJobsIn(t, other.ns, n)))
		}
	})

	t.Run("T127c no one else changes it, nor gives it the organization's access, but an Angband admin", func(t *testing.T) {
		refused(t, carol, "isn't yours to change", slices.Concat(trigger, command)...)
		refused(t, carol, "isn't yours to change", "remove", other.repo, "--yes")
		refused(t, bob, "only an Angband admin", slices.Concat(trigger, []string{"--run-as", "federated"}, command)...)
		refused(t, bob, "isn't yours to change", "remove", E.repo, "--yes")
		refused(t, alice, "comes from Angband's configuration", "remove", E.repo, "--yes")
		if r := alice.run(t, "", slices.Concat([]string{"repositories"}, trigger, []string{"--run-as", "federated"}, command)...); r.code != 0 {
			t.Errorf("Alice: %s", r)
		}
	})

	t.Run("T127d the API can give itself nothing more (its admission policy), and its GitHub access is its own", func(t *testing.T) {
		as := func(who string, groups ...string) dynamic.ResourceInterface {
			cfg := rest.CopyConfig(E.cfg)
			cfg.Impersonate = rest.ImpersonationConfig{UserName: who, Groups: append(groups, "system:authenticated")}
			d, err := dynamic.NewForConfig(cfg)
			if err != nil {
				t.Fatal(err)
			}
			return d.Resource(v1alpha1.RepositoryResource)
		}
		itself := as("system:serviceaccount:"+apiNS+":angband-api", "system:serviceaccounts", "system:serviceaccounts:"+apiNS)
		admin, notAdmin := as("angband:user:"+aliceID), as("angband:user:"+bobID)
		dry := []string{metav1.DryRunAll}
		object := func(by, runAs string) *unstructured.Unstructured {
			spec := map[string]any{"repository": "angband-e2e/t127", "profile": "repo-rw",
				"triggers": []any{map[string]any{"label": label, "command": []any{"true"}, "runAs": runAs}}}
			if by != "" {
				spec["declaredBy"] = by
			}
			return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "Repository",
				"metadata": map[string]any{"name": "angband-e2e.t127"}, "spec": spec}}
		}
		create := func(r dynamic.ResourceInterface, o *unstructured.Unstructured) error {
			_, err := r.Create(bg(t), o, metav1.CreateOptions{DryRun: dry})
			return err
		}
		// Read again when angband-users wrote its status meanwhile: the version is the object's, status included.
		update := func(r dynamic.ResourceInterface, name string, change func(spec map[string]any)) error {
			return retry.RetryOnConflict(retry.DefaultRetry, func() error {
				o, err := repos.Get(bg(t), name, metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				change(o.Object["spec"].(map[string]any))
				_, err = r.Update(bg(t), o, metav1.UpdateOptions{DryRun: dry})
				return err
			})
		}
		del := func(r dynamic.ResourceInterface, name string) error {
			return r.Delete(bg(t), name, metav1.DeleteOptions{DryRun: dry})
		}
		labeller := func(s map[string]any) { s["triggers"].([]any)[0].(map[string]any)["runAs"] = "labeller" }
		same := func(map[string]any) {}
		chart := v1alpha1.RepositoryName(E.repo)
		for what, err := range map[string]error{
			"a user's, as the labeller":      create(itself, object(bobID, "labeller")),
			"an admin's, the organization's": create(itself, object(aliceID, "federated")),
			"changing a user's":              update(itself, name, labeller),
			"an admin changing a user's":     update(admin, name, same),
			"an admin removing a user's":     del(admin, name),
		} {
			if err != nil {
				t.Errorf("a control, %s: %v", what, err)
			}
		}
		for what, x := range map[string]struct {
			err  error
			want string
		}{
			"in no one's name":                   {create(itself, object("", "labeller")), "declared by a user"},
			"a user's, the organization's":       {create(itself, object(bobID, "federated")), "run as the labeller"},
			"a user's, maybe the organization's": {create(itself, object(bobID, "labeller-or-federated")), "run as the labeller"},
			"keeping the organization's":         {update(itself, name, same), "run as the labeller"},
			"taking it over":                     {update(itself, name, func(s map[string]any) { labeller(s); s["declaredBy"] = aliceID }), "who declared it, can't change"},
			"the values' own":                    {update(itself, chart, labeller), "declared by a user"},
			"removing the values' own":           {del(itself, chart), "declared by a user"},
			"an admin, the values' own":          {update(admin, chart, same), "declared by a user"},
			"an admin, creating directly":        {create(admin, object(aliceID, "labeller")), "cannot create"},
			"Bob, directly":                      {update(notAdmin, name, same), "cannot update"},
		} {
			if x.err == nil || !strings.Contains(x.err.Error(), x.want) {
				t.Errorf("%s: %v, want %q", what, x.err, x.want)
			}
		}
		// Its one grant: the metadata-only secret.
		g, err := E.dyn.Resource(agent.GrantGVR).Namespace(apiNS).List(bg(t), metav1.ListOptions{})
		if err != nil || len(g.Items) != 1 {
			t.Fatalf("grants in %s: %d %v", apiNS, len(g.Items), err)
		}
		if s, _, _ := unstructured.NestedStringSlice(g.Items[0].Object, "spec", "secrets"); !slices.Equal(s, []string{"GITHUB_APP_CHECK"}) {
			t.Errorf("its grant's secrets: %v", s)
		}
	})

	t.Run("T127e removed by who declared it", func(t *testing.T) {
		// Its run's end is on the issue: the controller says so at the same poll.
		if r := bob.run(t, "", "repositories", "remove", other.repo, "--yes"); r.code != 0 || exists(t) {
			t.Errorf("Bob: %s; still there: %v", r, exists(t))
		}
	})
}
