package users

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

func repository(full string, triggers ...v1alpha1.RepositoryTrigger) *v1alpha1.Repository {
	return &v1alpha1.Repository{ObjectMeta: metav1.ObjectMeta{Name: v1alpha1.RepositoryName(full)},
		Spec: v1alpha1.RepositorySpec{Repository: full, Triggers: triggers}}
}

func on(label, profile string) v1alpha1.RepositoryTrigger {
	return v1alpha1.RepositoryTrigger{Label: label, Profile: profile, Command: []string{"work", "{{.Task}}"}}
}

func TestJudge(t *testing.T) {
	agents := &agent.Config{Profiles: map[string]agent.Profile{"orca": {Secrets: []string{"GITHUB_APP_RW"}}, "mirror": {}}}
	broken := on("go", "orca")
	broken.Command = []string{"{{.Nope}}"}
	repos := []v1alpha1.Repository{*repository("o/b", on("go", "orca")), *repository("o/a", on("go", "orca")), *repository("o/none"),
		*repository("o/mirror", on("go", "mirror")), *repository("o/broken", broken)}
	v, scope := Judge(repos, agents, []string{"orca"}, nil)
	if !slices.Equal(scope, []string{"a", "b"}) {
		t.Errorf("scope %v, want a and b", scope)
	}
	var got []string
	for _, x := range v {
		got = append(got, fmt.Sprint(x.scoped, x.reason))
	}
	if want := []string{"true", "true", "false" + v1alpha1.ReasonNoTriggers, "false" + v1alpha1.ReasonInvalid, "false" + v1alpha1.ReasonInvalid}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	// Past what one grant can name, the last ones are left out, and the others stay.
	repos = nil
	for i := range v1alpha1.MaxRepositories + 1 {
		repos = append(repos, *repository(fmt.Sprintf("o/r%02d", i), on("go", "orca")))
	}
	v, scope = Judge(repos, agents, []string{"orca"}, nil)
	if len(scope) != v1alpha1.MaxRepositories || v[v1alpha1.MaxRepositories].reason != v1alpha1.ReasonTooMany || !v[0].scoped {
		t.Errorf("%d in the scope, the last one %+v", len(scope), v[v1alpha1.MaxRepositories])
	}
}

// With installations (step 14b): full names where one names the owner; an owner none names, on a catalog that names
// its own, is NotInstalled.
func TestJudgeOrganizations(t *testing.T) {
	agents := &agent.Config{Profiles: map[string]agent.Profile{"orca": {Secrets: []string{"GITHUB_APP_RW"}}}}
	repos := []v1alpha1.Repository{*repository("Org-A/x", on("go", "orca")), *repository("org-b/x", on("go", "orca")),
		*repository("org-c/y", on("go", "orca"))}
	// Only the objects name owners: a catalog without its own keeps short names for the others.
	_, scope := Judge(repos, agents, []string{"orca"}, &agent.Installations{Objects: []string{"org-b"}})
	if want := []string{"org-b/x", "x", "y"}; !slices.Equal(scope, want) {
		t.Errorf("scope %v, want %v", scope, want)
	}
	v, scope := Judge(repos, agents, []string{"orca"}, &agent.Installations{Catalog: []string{"org-a"}, Objects: []string{"org-b"}})
	if want := []string{"Org-A/x", "org-b/x"}; !slices.Equal(scope, want) {
		t.Errorf("scope %v, want %v", scope, want)
	}
	if v[2].scoped || v[2].reason != v1alpha1.ReasonNotInstalled || !strings.Contains(v[2].text, "isn't installed on org-c") {
		t.Errorf("org-c/y: %+v", v[2])
	}
	// Step 14c (decision 10): an installation angband-authz hasn't accepted leaves its owner's repositories out of the
	// grant, NotInstalled with why; the other organizations' stay.
	in := &agent.Installations{Catalog: []string{"org-a"}, Objects: []string{"org-b"}, Refused: map[string]string{"org-b": "NotFound: gone"}}
	v, scope = Judge(repos, agents, []string{"orca"}, in)
	if want := []string{"Org-A/x"}; !slices.Equal(scope, want) {
		t.Errorf("scope %v, want %v", scope, want)
	}
	if v[1].scoped || v[1].reason != v1alpha1.ReasonNotInstalled || !strings.Contains(v[1].text, "isn't accepted (NotFound: gone)") {
		t.Errorf("org-b/x: %+v", v[1])
	}
	// Step 17: a catalog with no installation of its own. Only the objects' repositories, full; the others NotInstalled.
	v, scope = Judge(repos, agents, []string{"orca"}, &agent.Installations{Template: true, Objects: []string{"org-b"}})
	if want := []string{"org-b/x"}; !slices.Equal(scope, want) {
		t.Errorf("scope %v, want %v", scope, want)
	}
	if v[0].reason != v1alpha1.ReasonNotInstalled || v[2].reason != v1alpha1.ReasonNotInstalled || !strings.Contains(v[0].text, "isn't installed on Org-A") {
		t.Errorf("Org-A/x, org-c/y: %+v %+v", v[0], v[2])
	}
}

// TestRepositories runs the reconciler against a real API server, the test answering for angband-authz.
func TestRepositories(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("KUBEBUILDER_ASSETS not set: the envtest tests must run in CI")
		}
		t.Skip("KUBEBUILDER_ASSETS not set (run through the Makefile)")
	}
	_, file, _, _ := runtime.Caller(0)
	env := &envtest.Environment{
		CRDInstallOptions:     envtest.CRDInstallOptions{Paths: []string{filepath.Join(filepath.Dir(file), "..", "..", "deploy", "crds")}},
		ErrorIfCRDPathMissing: true,
	}
	rc, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	scheme := kruntime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	c, err := client.New(rc, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	const ns = "angband-agents"
	must(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	must(t, c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: agent.ConfigMapName}, Data: map[string]string{agent.ConfigKey: `
version: 5
image: example.org/agent:1
caBundle: angband-ca
gateway: {namespace: angband-egress, name: angband-egress}
hosts: [github.com]
authz: {namespace: angband-egress, labels: {app: angband-authz}}
forge: https://github.com
workspace: {size: 1Gi}
`}}))
	// The profiles are objects (format version 5): triggers may use those that say so, whatever the policy's older
	// list holds.
	profile := func(name string, triggers bool) *v1alpha1.Profile {
		return &v1alpha1.Profile{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ProfileSpec{Secrets: []string{"GITHUB_APP_RW"},
			Hosts: []string{"github.com"}, Env: []v1alpha1.ProfileEnv{{Name: "GITHUB_TOKEN", Placeholder: "ANGBAND_PH_GITHUB_APP_RW"}}, Triggers: triggers}}
	}
	must(t, c.Create(ctx, profile("orca", true)))
	must(t, c.Create(ctx, profile("mirror", false)))
	policy := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "angband-controller-policy"}, Data: map[string]string{"profiles": "mirror"}}
	must(t, c.Create(ctx, policy))
	mgr, err := ctrl.NewManager(rc, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&RepositoryReconciler{Client: mgr.GetClient(), Namespace: ns, Controller: "angband-controller", Secret: "GITHUB_APP_TRIGGERS"}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()

	grant := func() *v1alpha1.AgentGrant {
		var g v1alpha1.AgentGrant
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "angband-controller"}, &g); err != nil {
			if !apierrors.IsNotFound(err) {
				t.Fatal(err)
			}
			return nil
		}
		return &g
	}
	scoped := func(want ...string) {
		t.Helper()
		eventually(t, fmt.Sprintf("the grant and the policy's list: %v", want), func() bool {
			var cm corev1.ConfigMap
			_ = c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "angband-controller-repositories"}, &cm)
			g := grant()
			if g == nil {
				return len(want) == 0 && cm.Data != nil && cm.Data["repos"] == ""
			}
			return slices.Equal(g.Spec.Scopes["GITHUB_APP_TRIGGERS"].Repositories, want) && cm.Data["repos"] == strings.Join(want, ",")
		})
	}
	answer := func(st metav1.ConditionStatus, msg string) { // angband-authz's
		t.Helper()
		g := grant()
		meta.SetStatusCondition(&g.Status.Conditions, metav1.Condition{Type: "Accepted", Status: st, Reason: "Test", Message: msg, ObservedGeneration: g.Generation})
		must(t, c.Status().Update(ctx, g))
	}
	reads := func(name, reason string) {
		t.Helper()
		eventually(t, name+" "+reason, func() bool {
			var r v1alpha1.Repository
			if c.Get(ctx, types.NamespacedName{Name: name}, &r) != nil || r.Status.ObservedGeneration != r.Generation {
				return false
			}
			cond := meta.FindStatusCondition(r.Status.Conditions, "Ready")
			return cond != nil && cond.Reason == reason
		})
	}

	must(t, c.Create(ctx, repository("Org/One", on("go", "orca"))))
	scoped("One")
	reads("org.one", v1alpha1.ReasonWaitingForGrant)
	answer(metav1.ConditionTrue, "")
	reads("org.one", v1alpha1.ReasonWatched)
	if g := grant(); !slices.Equal(g.Spec.Secrets, []string{"GITHUB_APP_TRIGGERS"}) || !slices.Equal(g.Spec.Hosts, []string{"api.github.com"}) || g.Spec.ExpiresAt != nil {
		t.Errorf("the grant %+v", g.Spec)
	}

	// A second one waits for the answer; the first stays watched meanwhile.
	must(t, c.Create(ctx, repository("org/a_b", on("go", "orca"))))
	scoped("One", "a_b")
	reads("org.a--b", v1alpha1.ReasonWaitingForGrant)
	reads("org.one", v1alpha1.ReasonWatched)
	answer(metav1.ConditionFalse, "repository a_b is outside the ceiling")
	reads("org.a--b", v1alpha1.ReasonGrantNotAccepted)
	reads("org.one", v1alpha1.ReasonGrantNotAccepted) // one grant: its refusal is everyone's
	must(t, c.Delete(ctx, repository("org/a_b")))
	scoped("One")
	answer(metav1.ConditionTrue, "")
	reads("org.one", v1alpha1.ReasonWatched)

	// One that isn't valid here gets no access, until it is: its profile now says triggers may use it.
	must(t, c.Create(ctx, repository("org/two", on("go", "mirror"))))
	reads("org.two", v1alpha1.ReasonInvalid)
	scoped("One")
	var mirror v1alpha1.Profile
	must(t, c.Get(ctx, types.NamespacedName{Name: "mirror"}, &mirror))
	mirror.Spec.Triggers = true
	must(t, c.Update(ctx, &mirror))
	scoped("One", "two")
	eventually(t, "the runs' limits hold mirror's secret", func() bool {
		var cm corev1.ConfigMap
		_ = c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "angband-controller-limits"}, &cm)
		return cm.Data["profiles"] == "mirror,orca" && cm.Data["images"] == "example.org/agent:1"
	})
	answer(metav1.ConditionTrue, "")
	reads("org.two", v1alpha1.ReasonWatched)
	must(t, c.Delete(ctx, repository("org/two")))
	scoped("One")
	answer(metav1.ConditionTrue, "")
	reads("org.one", v1alpha1.ReasonWatched)

	// The grant widened or deleted by hand: put back.
	for _, widen := range []func(*v1alpha1.AgentGrantSpec){
		func(s *v1alpha1.AgentGrantSpec) { s.Scopes = nil },
		func(s *v1alpha1.AgentGrantSpec) { // a set: an apply would leave it
			s.Scopes["GITHUB_APP_TRIGGERS"] = v1alpha1.Scope{Repositories: []string{"One", "other"}}
		},
		func(s *v1alpha1.AgentGrantSpec) { s.Secrets = append(s.Secrets, "GITHUB_APP_RW") },
	} {
		g := grant()
		widen(&g.Spec)
		must(t, c.Update(ctx, g))
		eventually(t, "the grant put back", func() bool { x := grant(); return x.Generation > g.Generation && len(x.Spec.Secrets) == 1 })
		scoped("One")
	}
	must(t, c.Delete(ctx, grant()))
	scoped("One")

	// The last one gone: no access left.
	must(t, c.Delete(ctx, repository("org/one")))
	scoped()

	t.Run("the CRD refuses a malformed Repository", func(t *testing.T) {
		for name, mod := range map[string]func(*v1alpha1.Repository){
			"another name":                 func(r *v1alpha1.Repository) { r.Name = "mine" },
			"not owner/repo":               func(r *v1alpha1.Repository) { r.Spec.Repository, r.Name = "repo", "repo" },
			"a label twice":                func(r *v1alpha1.Repository) { r.Spec.Triggers = append(r.Spec.Triggers, r.Spec.Triggers[0]) },
			"the controller's own label":   func(r *v1alpha1.Repository) { r.Spec.Triggers[0].Label = "angband:running" },
			"two labels in one":            func(r *v1alpha1.Repository) { r.Spec.Triggers[0].Label = "a,b" },
			"no profile anywhere":          func(r *v1alpha1.Repository) { r.Spec.Triggers[0].Profile = "" },
			"no command":                   func(r *v1alpha1.Repository) { r.Spec.Triggers[0].Command = []string{} },
			"an unknown runAs":             func(r *v1alpha1.Repository) { r.Spec.Triggers[0].RunAs = "anyone" },
			"declared by someone's handle": func(r *v1alpha1.Repository) { r.Spec.DeclaredBy = "alice" },
		} {
			r := repository("Some_Org/a.Repo", on("go", "orca"))
			if err := c.Create(ctx, r.DeepCopy(), client.DryRunAll); err != nil {
				t.Fatalf("the control: %v", err)
			}
			mod(r)
			if err := c.Create(ctx, r, client.DryRunAll); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
	})
}

func TestLimits(t *testing.T) {
	agents := &agent.Config{Image: "example.org/agent:1", Profiles: map[string]agent.Profile{
		"orca":   {Image: "angband/orca:dev", Secrets: []string{"GITHUB_APP_RW"}},
		"plain":  {Secrets: []string{"GITHUB_APP_RO", "E2E_MIRROR_READ"}},
		"people": {Secrets: []string{"CLAUDE_OAUTH"}}, // not a trigger profile: none of its secrets
	}}
	policy := map[string]string{"secrets": "ANTHROPIC_FEDERATED,GITHUB_APP_RW", "images": "angband/orca:dev", "deadline": "2h", "profiles": "orca"}
	got := Limits(policy, agents, []string{"orca", "plain", "gone"})
	want := map[string]string{"secrets": "ANTHROPIC_FEDERATED,E2E_MIRROR_READ,GITHUB_APP_RO,GITHUB_APP_RW",
		"images": "angband/orca:dev,example.org/agent:1", "profiles": "orca,plain,gone", "deadline": "2h"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("limits:\n got %v\nwant %v", got, want)
	}
	// Format 6: a profile without an image runs its harness's; one that can't run allows no image.
	six := &agent.Config{Version: 6, Image: "example.org/agent:1", Harnesses: map[string]agent.Harness{"claude": {}, "other": {Image: "example.org/other:1"}, "bare": {}},
		Profiles: map[string]agent.Profile{"plain": {}, "other": {Harness: "other"}, "bare": {Harness: "bare"}, "gone": {Harness: "gone"}}}
	if got := Limits(map[string]string{}, six, []string{"bare", "gone", "other", "plain"}); got["images"] != "example.org/agent:1,example.org/other:1" {
		t.Errorf("format 6: images %q", got["images"])
	}
	if got := Limits(map[string]string{"deadline": "1h"}, agents, nil); got["secrets"] != "" || got["images"] != "" {
		t.Errorf("no trigger profile: %v", got)
	}
}
