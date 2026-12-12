package users

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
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
)

// TestReconcile runs angband-users against a real API server (envtest: no garbage collector, so deleting a User is
// the e2e tests'). The personal ExternalSecrets need ESO's CRD: not here, e2e too.
func TestReconcile(t *testing.T) {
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

	// What the chart makes: the shared namespace's copied objects, the egress namespace and the gateway's Role.
	for _, n := range []string{"angband-agents", "angband-egress"} {
		must(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: n}}))
	}
	must(t, c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "angband-agents", Name: "angband-agents"}, Data: map[string]string{"config.yaml": "version: 4"}}))
	must(t, c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "angband-agents", Name: "angband-ca"},
		Data: map[string]string{"ca.crt": "PEM-1"}, BinaryData: map[string][]byte{"ca.p12": {1, 2, 3}}}))
	must(t, c.Create(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "angband-agents", Name: "default-deny-all"},
		Spec: networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}}}))
	must(t, c.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "angband-egress", Name: "angband-agent-logs"}}))
	for _, r := range []string{"angband-u-agents", "angband-u-preferences", "angband-u-controller"} {
		must(t, c.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: r}}))
	}

	cfg, err := ParseConfig([]byte(testCfg))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Personal = nil
	mgr, err := ctrl.NewManager(rc, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&Reconciler{Client: mgr.GetClient(), Config: cfg}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()

	ns := v1alpha1.UserNamespace(aliceID)
	// A cluster set up before step 5a: the namespace exists (7g's chart), with trust-manager's bundle in it, which its
	// Bundle controls. angband-users takes both over.
	must(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"}}}))
	yes := true
	must(t, c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "angband-ca",
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "trust.cert-manager.io/v1alpha1", Kind: "Bundle", Name: "angband-ca", UID: "bundle-uid", Controller: &yes}}},
		Data: map[string]string{"ca.crt": "OLD"}}))
	u := alice()
	u.UID = ""
	must(t, c.Create(ctx, u))
	ready := func() *v1alpha1.User {
		var got v1alpha1.User
		eventually(t, "Ready", func() bool {
			return c.Get(ctx, types.NamespacedName{Name: aliceID}, &got) == nil && meta.IsStatusConditionTrue(got.Status.Conditions, "Ready")
		})
		return &got
	}
	if got := ready(); got.Status.Namespace != ns || got.Status.ObservedGeneration != got.Generation {
		t.Fatalf("status %+v", got.Status)
	}
	var n corev1.Namespace
	must(t, c.Get(ctx, types.NamespacedName{Name: ns}, &n))
	if n.Labels[LabelUser] != aliceID || n.Labels["angband.io/agents"] != "true" {
		t.Errorf("namespace labels %v", n.Labels)
	}
	var ca corev1.ConfigMap
	must(t, c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "angband-ca"}, &ca))
	if c := metav1.GetControllerOf(&ca); c == nil || c.Kind != "User" {
		t.Errorf("the bundle's copy is controlled by %v, want the User", c)
	}
	if ca.Data["ca.crt"] != "PEM-1" || len(ca.BinaryData["ca.p12"]) != 3 {
		t.Errorf("the CA bundle's copy: %v %v", ca.Data, ca.BinaryData)
	}
	for _, k := range []types.NamespacedName{{Namespace: ns, Name: "angband-u-agents"}, {Namespace: ns, Name: "angband-u-preferences"},
		{Namespace: ns, Name: "angband-u-controller"}, {Namespace: "angband-egress", Name: "angband-agent-logs-" + aliceID}} {
		must(t, c.Get(ctx, k, &rbacv1.RoleBinding{}))
	}

	// Whom angband-api may act as (decision 9): asked of Kubernetes, for a ServiceAccount bound to the list as the chart
	// binds it.
	must(t, c.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "angband-api-users"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "angband-api-users"},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "angband-api", Name: "angband-api"}}}))
	mayBe := func(resource, name string) bool {
		r := &authv1.SubjectAccessReview{Spec: authv1.SubjectAccessReviewSpec{User: "system:serviceaccount:angband-api:angband-api",
			ResourceAttributes: &authv1.ResourceAttributes{Verb: "impersonate", Resource: resource, Name: name}}}
		must(t, c.Create(ctx, r))
		return r.Status.Allowed
	}
	onlyAlice := func(t *testing.T, want bool) {
		t.Helper()
		eventually(t, "impersonating alice", func() bool { return mayBe("users", v1alpha1.UserIdentity(aliceID)) == want })
		for _, n := range []string{v1alpha1.UserIdentity("b0b00000-0000-4000-8000-000000000002"), "alice", "system:admin", ""} {
			if mayBe("users", n) {
				t.Errorf("angband-api may act as %q", n)
			}
		}
		if mayBe("groups", "system:masters") {
			t.Error("angband-api may act in system:masters")
		}
	}
	onlyAlice(t, true)

	t.Run("the impersonation list edited or deleted by hand: put back", func(t *testing.T) {
		var cr rbacv1.ClusterRole
		must(t, c.Get(ctx, types.NamespacedName{Name: "angband-api-users"}, &cr))
		cr.Rules[0].ResourceNames = nil // anyone
		must(t, c.Update(ctx, &cr))
		eventually(t, "the list", func() bool { return !mayBe("users", "system:admin") })
		onlyAlice(t, true)
		must(t, c.Delete(ctx, &cr))
		onlyAlice(t, true)
	})

	t.Run("the shared namespace's CA changes: the copy follows", func(t *testing.T) {
		var src corev1.ConfigMap
		must(t, c.Get(ctx, types.NamespacedName{Namespace: "angband-agents", Name: "angband-ca"}, &src))
		src.Data["ca.crt"] = "PEM-2"
		must(t, c.Update(ctx, &src))
		eventually(t, "the copy", func() bool {
			var cp corev1.ConfigMap
			return c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "angband-ca"}, &cp) == nil && cp.Data["ca.crt"] == "PEM-2"
		})
	})

	t.Run("a copy deleted by hand comes back", func(t *testing.T) {
		must(t, c.Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "angband-agents"}}))
		eventually(t, "the copy", func() bool {
			return c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "angband-agents"}, &corev1.ConfigMap{}) == nil
		})
	})

	t.Run("suspended: the bindings go, the namespace and copies stay", func(t *testing.T) {
		var got v1alpha1.User
		must(t, c.Get(ctx, types.NamespacedName{Name: aliceID}, &got))
		got.Spec.State = v1alpha1.UserSuspended
		must(t, c.Update(ctx, &got))
		eventually(t, "no bindings", func() bool {
			var l rbacv1.RoleBindingList
			return c.List(ctx, &l, client.MatchingLabels{LabelUser: aliceID}) == nil && len(l.Items) == 0
		})
		must(t, c.Get(ctx, types.NamespacedName{Name: ns}, &corev1.Namespace{}))
		must(t, c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "angband-agents"}, &corev1.ConfigMap{}))
		must(t, c.Get(ctx, types.NamespacedName{Name: aliceID}, &got))
		if cond := meta.FindStatusCondition(got.Status.Conditions, "Ready"); cond == nil || cond.Reason != ReasonNotActive {
			t.Errorf("condition %+v", cond)
		}
		onlyAlice(t, false) // no user at all: no rule, not a rule for everyone
		got.Spec.State = v1alpha1.UserActive
		must(t, c.Update(ctx, &got))
		ready()
		onlyAlice(t, true)
	})

	t.Run("a pending user gets nothing", func(t *testing.T) {
		p := alice()
		p.Name, p.UID, p.Spec.GitHubID, p.Spec.GitHub, p.Spec.State = "b0b00000-0000-4000-8000-000000000002", "", 1002, "bob", v1alpha1.UserPending
		must(t, c.Create(ctx, p))
		eventually(t, "NotActive", func() bool {
			var got v1alpha1.User
			return c.Get(ctx, types.NamespacedName{Name: p.Name}, &got) == nil && meta.FindStatusCondition(got.Status.Conditions, "Ready") != nil
		})
		if err := c.Get(ctx, types.NamespacedName{Name: v1alpha1.UserNamespace(p.Name)}, &corev1.Namespace{}); !apierrors.IsNotFound(err) {
			t.Errorf("a pending user's namespace: %v", err)
		}
		onlyAlice(t, true) // not Bob
	})

	t.Run("the CRD refuses a malformed User", func(t *testing.T) {
		for name, mod := range map[string]func(*v1alpha1.User){
			"name not a UUID":  func(u *v1alpha1.User) { u.Name = "alice" },
			"kube user+group":  func(u *v1alpha1.User) { u.Spec.Kube = &v1alpha1.UserKube{User: "a", Group: "b"} },
			"unknown state":    func(u *v1alpha1.User) { u.Spec.State = "approved" },
			"githubId missing": func(u *v1alpha1.User) { u.Spec.GitHubID = 0 },
			"handle with /":    func(u *v1alpha1.User) { u.Spec.GitHub = "a/b" },
		} {
			x := alice()
			x.Name, x.UID = "c0000000-0000-4000-8000-000000000009", ""
			mod(x)
			if err := c.Create(ctx, x, client.DryRunAll); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("%s: not within 20s", what)
}
