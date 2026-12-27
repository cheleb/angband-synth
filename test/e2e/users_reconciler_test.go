//go:build e2e

package e2e

import (
	"fmt"
	nethttp "net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

var userGVR = schema.GroupVersionResource{Group: "angband.io", Version: "v1alpha1", Resource: "users"}

// may asks Kubernetes whether a user (not a ServiceAccount: no groups) may do something.
func may(t *testing.T, user, verb, ns, group, resource string) bool {
	t.Helper()
	r, err := E.kc.AuthorizationV1().SubjectAccessReviews().Create(bg(t), &authv1.SubjectAccessReview{Spec: authv1.SubjectAccessReviewSpec{
		User: user, Groups: []string{"system:authenticated"},
		ResourceAttributes: &authv1.ResourceAttributes{Namespace: ns, Verb: verb, Group: group, Resource: resource},
	}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return r.Status.Allowed
}

// userReady waits for angband-users to have rendered a User.
func userReady(t *testing.T, id string) bool {
	t.Helper()
	return eventually(60*time.Second, 500*time.Millisecond, func() bool {
		got, err := E.dyn.Resource(userGVR).Get(bg(t), id, metav1.GetOptions{})
		if err != nil {
			return false
		}
		conds, _, _ := unstructured.NestedSlice(got.Object, "status", "conditions")
		for _, c := range conds {
			m := c.(map[string]any)
			if gen, _ := m["observedGeneration"].(int64); m["type"] == "Ready" && m["status"] == "True" && gen == got.GetGeneration() {
				return true
			}
		}
		return false
	})
}

func setUserState(t *testing.T, id, state string) {
	t.Helper()
	if _, err := E.dyn.Resource(userGVR).Patch(bg(t), id, "application/merge-patch+json", []byte(`{"spec":{"state":"`+state+`"}}`), metav1.PatchOptions{}); err != nil {
		t.Errorf("%s %s: %v", id, state, err)
	}
}

// asReconciler is Kubernetes as angband-users' ServiceAccount: its rights, and its admission policies.
func asReconciler(t *testing.T) *kubernetes.Clientset {
	t.Helper()
	kc, err := kubernetes.NewForConfig(reconcilerConfig())
	if err != nil {
		t.Fatal(err)
	}
	return kc
}

func reconcilerConfig() *rest.Config {
	cfg := rest.CopyConfig(E.cfg)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + E.egress + ":angband-users",
		Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + E.egress, "system:authenticated"}}
	return cfg
}

// Phase 8, step 5a: angband-users renders a User into its namespace and bindings (T122).
func TestUsersReconciler(t *testing.T) {
	const id = "d0000000-0000-4000-8000-00000000000d"
	const who = "e2e-dora@example.com"
	ns := "angband-u-" + id
	users := E.dyn.Resource(userGVR)
	t.Cleanup(func() {
		_ = users.Delete(bg(t), id, metav1.DeleteOptions{})
		_ = E.kc.CoreV1().Namespaces().Delete(bg(t), ns, metav1.DeleteOptions{}) // kept by angband-users: the test's to remove
	})
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "User", "metadata": map[string]any{"name": id},
		"spec": map[string]any{"githubId": int64(90099), "github": "e2e-dora", "kube": map[string]any{"user": who}, "state": "active"},
	}}
	ready := func(t *testing.T) bool { return userReady(t, id) }

	t.Run("T122a a new User: its namespace, the shared defaults and CA, its rights there only", func(t *testing.T) {
		if _, err := users.Create(bg(t), u, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if !ready(t) {
			t.Fatal("not Ready within 60 s")
		}
		n, err := E.kc.CoreV1().Namespaces().Get(bg(t), ns, metav1.GetOptions{})
		if err != nil || n.Labels["angband.io/user"] != id || n.Labels["angband.io/agents"] != "true" || n.Labels["pod-security.kubernetes.io/enforce"] != "restricted" {
			t.Fatalf("namespace: %v %v", n.Labels, err)
		}
		for _, cm := range []string{"angband-agents", "angband-ca"} {
			shared, err1 := E.kc.CoreV1().ConfigMaps(E.ns).Get(bg(t), cm, metav1.GetOptions{})
			own, err2 := E.kc.CoreV1().ConfigMaps(ns).Get(bg(t), cm, metav1.GetOptions{})
			if err1 != nil || err2 != nil || own.Data["ca.crt"] != shared.Data["ca.crt"] || own.Data["config.yaml"] != shared.Data["config.yaml"] {
				t.Errorf("%s: not the shared namespace's (%v, %v)", cm, err1, err2)
			}
		}
		if _, err := E.kc.NetworkingV1().NetworkPolicies(ns).Get(bg(t), "default-deny-all", metav1.GetOptions{}); err != nil {
			t.Errorf("default-deny-all: %v", err)
		}
		other := "angband-u-" + aliceID
		got := []bool{may(t, who, "create", ns, "apps", "statefulsets"), may(t, who, "create", ns, "", "pods/exec"),
			may(t, who, "create", other, "apps", "statefulsets"), may(t, who, "create", E.ns, "apps", "statefulsets")}
		if got[0] != true || got[1] != true || got[2] != false || got[3] != false {
			t.Errorf("Dora may create StatefulSets, exec in hers; in Alice's, in the shared one: %v (want true true false false)", got)
		}
	})

	t.Run("T122b suspended: no rights left, the namespace stays", func(t *testing.T) {
		if _, err := users.Patch(bg(t), id, "application/merge-patch+json", []byte(`{"spec":{"state":"suspended"}}`), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return !may(t, who, "create", ns, "apps", "statefulsets") }) {
			t.Fatal("still may create StatefulSets 30 s after the suspension")
		}
		if _, err := E.kc.CoreV1().Namespaces().Get(bg(t), ns, metav1.GetOptions{}); err != nil {
			t.Errorf("the namespace: %v", err)
		}
		if _, err := users.Patch(bg(t), id, "application/merge-patch+json", []byte(`{"spec":{"state":"active"}}`), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		if !ready(t) || !may(t, who, "create", ns, "apps", "statefulsets") {
			t.Fatal("active again: not Ready, or no rights")
		}
	})

	t.Run("T122c angband-users writes only users' namespaces (its admission policy)", func(t *testing.T) {
		as := asReconciler(t)
		dry := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}
		cm := func(ns string) error {
			_, err := as.CoreV1().ConfigMaps(ns).Create(bg(t), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "t122c",
				Labels: map[string]string{"angband.io/user": id}}}, dry)
			return err
		}
		if err := cm(ns); err != nil {
			t.Fatalf("the control, in Dora's namespace: %v", err)
		}
		for what, err := range map[string]error{
			"a ConfigMap in kube-system":          cm("kube-system"),
			"a ConfigMap in the shared namespace": cm(E.ns),
			"a ConfigMap in the egress namespace": cm(E.egress),
			"a namespace not a user's": func() error {
				_, err := as.CoreV1().Namespaces().Create(bg(t), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "t122c-x",
					Labels: map[string]string{"angband.io/user": "x", "angband.io/agents": "true", "pod-security.kubernetes.io/enforce": "restricted"}}}, dry)
				return err
			}(),
			"a user's namespace, not restricted": func() error {
				_, err := as.CoreV1().Namespaces().Create(bg(t), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "angband-u-e0000000-0000-4000-8000-00000000000e",
					Labels: map[string]string{"angband.io/user": "e0000000-0000-4000-8000-00000000000e", "angband.io/agents": "true"}}}, dry)
				return err
			}(),
			"deleting a user's namespace": as.CoreV1().Namespaces().Delete(bg(t), ns, metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}}),
		} {
			if err == nil {
				t.Errorf("%s: allowed", what)
			} else if !apierrors.IsForbidden(err) && !apierrors.IsInvalid(err) {
				t.Errorf("%s: %v", what, err)
			} else if !strings.Contains(err.Error(), "angband-users") && !strings.Contains(err.Error(), "forbidden") {
				t.Errorf("%s: %v", what, err)
			}
		}
	})

	t.Run("T122d the User deleted: its bindings go, its namespace stays", func(t *testing.T) {
		if err := users.Delete(bg(t), id, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if !eventually(60*time.Second, time.Second, func() bool { return !may(t, who, "create", ns, "apps", "statefulsets") }) {
			t.Fatal("still may create StatefulSets a minute after the User went")
		}
		if _, err := E.kc.CoreV1().Namespaces().Get(bg(t), ns, metav1.GetOptions{}); err != nil {
			t.Errorf("the namespace went too: %v", err)
		}
	})
}

// danID is a user the tests make while everything runs; their personal value is in the store already (setup.sh).
const danID = "da400000-0000-4000-8000-000000000004"

// Phase 8, step 5b: a user with no Kubernetes account, made while everything runs: nothing restarts (T123).
func TestUserWithoutKubernetes(t *testing.T) {
	c := apiConnect(t)
	ns, name := "angband-u-"+danID, "t123"
	users := E.dyn.Resource(userGVR)
	t.Cleanup(func() {
		agentDown(t, ns, name)
		_ = users.Delete(bg(t), danID, metav1.DeleteOptions{})
		_ = E.kc.CoreV1().Namespaces().Delete(bg(t), ns, metav1.DeleteOptions{}) // kept by angband-users: the test's to remove
	})
	pods := func() string {
		var out []string
		for ns, app := range map[string]string{E.egress: "angband-authz", apiNS: "angband-api"} {
			l, err := E.kc.CoreV1().Pods(ns).List(bg(t), metav1.ListOptions{LabelSelector: "app=" + app})
			if err != nil || len(l.Items) == 0 {
				t.Fatalf("%s's pods: %v", app, err)
			}
			for _, p := range l.Items {
				out = append(out, string(p.UID))
			}
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	before := pods()
	// Whom the API may act as, as Kubernetes decides it.
	apiMayBe := func(resource, who string) bool {
		r, err := E.kc.AuthorizationV1().SubjectAccessReviews().Create(bg(t), &authv1.SubjectAccessReview{Spec: authv1.SubjectAccessReviewSpec{
			User: "system:serviceaccount:" + apiNS + ":angband-api", Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + apiNS, "system:authenticated"},
			ResourceAttributes: &authv1.ResourceAttributes{Verb: "impersonate", Resource: resource, Name: who},
		}}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return r.Status.Allowed
	}
	dir := t.TempDir() // the parent's: a subtest's goes with it
	dan := user{name: "e2e-dan", kubeconfig: filepath.Join(dir, "none"), ns: ns, login: filepath.Join(dir, "dan.json")}

	t.Run("T123a made while everything runs: Dan logs in and starts an agent with his own credential, nothing restarted", func(t *testing.T) {
		if r := c.login(t, "e2e-dan"); r.code != nethttp.StatusForbidden {
			t.Fatalf("the control, not a user yet: %s", r)
		}
		// With the organization to work in (plans/granted-organizations.md: without it, nothing starts there).
		owner, _, _ := strings.Cut(E.repo, "/")
		if _, err := users.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "angband.io/v1alpha1", "kind": "User", "metadata": map[string]any{"name": danID},
			"spec": map[string]any{"githubId": int64(90004), "github": "e2e-dan", "state": "active",
				"organizations": []any{strings.ToLower(owner)}},
		}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if !userReady(t, danID) {
			t.Fatal("not Ready within 60 s")
		}
		if r := cliLogin(t, c, "e2e-dan", dan.login); r.code != 0 {
			t.Fatalf("login: %s", r)
		}
		// The first up may be ahead of the store's sync (External Secrets, about a second).
		var r cliResult
		if !eventually(60*time.Second, 2*time.Second, func() bool {
			r = dan.run(t, "", "up", E.repo, "--name", name, "--anthropic", "personal", "--ttl", "20m")
			return r.code == 0 || !strings.Contains(r.stdout+r.stderr, "NoPersonalValue")
		}) || r.code != 0 {
			t.Fatalf("up as Dan: %s", r)
		}
		h := E.curlIn(t, ns, "agent-"+name+"-0", fmt.Sprintf(`-m 30 -H "Authorization: Bearer $CLAUDE_CODE_OAUTH_TOKEN" -H '%s' -H 'content-type: application/json' -d '{"model":"%s","messages":[]}' https://api.anthropic.com/v1/messages/count_tokens`, anthropicVersion, model))
		if h.code != 200 {
			t.Errorf("count_tokens from Dan's agent: %d %q", h.code, trunc(h.body, 200))
		}
		if after := pods(); after != before {
			t.Errorf("a new user restarted something: pods %s, were %s", after, before)
		}
	})

	t.Run("T123b whom angband-api may act as: the active users, no one else", func(t *testing.T) {
		for _, id := range []string{aliceID, bobID, carolID, danID} {
			if !apiMayBe("users", "angband:user:"+id) {
				t.Errorf("not %s", id)
			}
		}
		for _, who := range []string{"", "e2e-alice", "system:admin", "system:serviceaccount:" + E.ns + ":e2e-alice", "angband:user:e0000000-0000-4000-8000-00000000000e"} {
			if apiMayBe("users", who) {
				t.Errorf("the API may act as %q", who)
			}
		}
		if apiMayBe("groups", "system:masters") || apiMayBe("serviceaccounts", "e2e-alice") {
			t.Error("the API may impersonate groups or ServiceAccounts")
		}
	})

	t.Run("T123c angband-users can put no one else in that list (its admission policy)", func(t *testing.T) {
		as := asReconciler(t)
		rule := func(names ...string) rbacv1.PolicyRule {
			return rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"users"}, Verbs: []string{"impersonate"}, ResourceNames: names}
		}
		write := func(change func(*rbacv1.ClusterRole)) error {
			cr, err := E.kc.RbacV1().ClusterRoles().Get(bg(t), "angband-api-users", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			cr.ResourceVersion = "" // angband-users may write it meanwhile
			change(cr)
			_, err = as.RbacV1().ClusterRoles().Update(bg(t), cr, metav1.UpdateOptions{DryRun: []string{metav1.DryRunAll}})
			return err
		}
		other := rule("angband:user:" + aliceID)
		if err := write(func(cr *rbacv1.ClusterRole) { cr.Rules = []rbacv1.PolicyRule{other} }); err != nil {
			t.Fatalf("the control, a user's name: %v", err)
		}
		groups, sas, all, extra := other, other, other, other
		groups.Resources, sas.Resources = []string{"groups"}, []string{"serviceaccounts"}
		all.Verbs = []string{"*"}
		extra.APIGroups = []string{"", "authentication.k8s.io"}
		for what, rules := range map[string][]rbacv1.PolicyRule{
			"everyone (no names)": {rule()}, "an admin": {rule("system:admin")}, "an admin among users": {rule("angband:user:"+aliceID, "kubernetes-admin")},
			"not an id": {rule("angband:user:*")}, "groups": {groups}, "ServiceAccounts": {sas}, "every verb": {all}, "another API group": {extra},
			"a second rule, reading Secrets": {other, {APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}},
		} {
			if err := write(func(cr *rbacv1.ClusterRole) { cr.Rules = rules }); err == nil {
				t.Errorf("%s: allowed", what)
			} else if !strings.Contains(err.Error(), "only impersonating users named") {
				t.Errorf("%s: refused, but not by the policy: %v", what, err)
			}
		}
		if err := write(func(cr *rbacv1.ClusterRole) {
			cr.AggregationRule = &rbacv1.AggregationRule{ClusterRoleSelectors: []metav1.LabelSelector{{}}}
		}); err == nil {
			t.Error("aggregated: allowed")
		}
		// Any other ClusterRole: no right at all.
		_, err := as.RbacV1().ClusterRoles().Create(bg(t), &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "t123c"}, Rules: []rbacv1.PolicyRule{other}},
			metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
		if !apierrors.IsForbidden(err) {
			t.Errorf("another ClusterRole: %v", err)
		}
	})

	t.Run("T123d suspended: refused, and off the list", func(t *testing.T) {
		if r := dan.run(t, "", "status"); r.code != 0 || !strings.Contains(r.stdout, name) {
			t.Fatalf("the control, Dan's status: %s", r)
		}
		setUserState(t, danID, "suspended")
		var r cliResult
		if !eventually(30*time.Second, time.Second, func() bool {
			r = dan.run(t, "", "status")
			return r.code != 0 && !apiMayBe("users", "angband:user:"+danID)
		}) {
			t.Fatalf("30 s after the suspension, status: %s; may the API act as Dan: %v", r, apiMayBe("users", "angband:user:"+danID))
		}
		if !apiMayBe("users", "angband:user:"+aliceID) {
			t.Error("the control: Alice went too")
		}
	})
}
