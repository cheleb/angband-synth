//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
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
	ready := func(t *testing.T) bool {
		return eventually(60*time.Second, 500*time.Millisecond, func() bool {
			got, err := users.Get(bg(t), id, metav1.GetOptions{})
			if err != nil {
				return false
			}
			conds, _, _ := unstructured.NestedSlice(got.Object, "status", "conditions")
			for _, c := range conds {
				if m := c.(map[string]any); m["type"] == "Ready" && m["status"] == "True" {
					return true
				}
			}
			return false
		})
	}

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
		cfg := rest.CopyConfig(E.cfg)
		cfg.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + E.egress + ":angband-users",
			Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + E.egress, "system:authenticated"}}
		as, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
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
