//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// Step 18d1 (plans/antigravity-harness.md): Google Cloud projects, checked by angband-authz with one token exchange each,
// through the gateway, against the fake's provider (FAKE_GOOGLE_PROVIDERS) and one it doesn't know (T162).
func TestGoogleCloudProjects(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the provider is the fake's")
	}
	projects := E.dyn.Resource(v1alpha1.GoogleCloudProjectResource)
	const known, unknown = "t162-known", "t162-unknown"
	forget := func() {
		for _, n := range []string{known, unknown} {
			_ = projects.Delete(bg(t), n, metav1.DeleteOptions{})
		}
	}
	forget()
	t.Cleanup(forget)
	create := func(t *testing.T, name, provider string) {
		t.Helper()
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject",
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"projectId": "e2e-gemini", "projectNumber": "100000000001", "pool": "angband", "provider": provider}}}
		if _, err := projects.Create(bg(t), u, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	accepted := func(t *testing.T, name string) (state, message string) {
		t.Helper()
		u, err := projects.Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			return "", err.Error()
		}
		conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
		for _, c := range conds {
			if m, ok := c.(map[string]any); ok && m["type"] == "Accepted" && m["observedGeneration"] == u.GetGeneration() {
				return fmt.Sprintf("%v/%v", m["status"], m["reason"]), fmt.Sprint(m["message"])
			}
		}
		return "", ""
	}

	t.Run("T162a a project whose pool trusts the cluster: Valid; one Google doesn't know: Refused, saying why", func(t *testing.T) {
		create(t, known, "e2e-cluster")
		create(t, unknown, "nobody")
		var got, why string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, why = accepted(t, known); return got != "" }) || got != "True/Valid" {
			t.Errorf("%s: %q (%s), want True/Valid", known, got, why)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, why = accepted(t, unknown); return got != "" }) ||
			got != "False/Refused" || !strings.Contains(why, "invalid_target") {
			t.Errorf("%s: %q (%s), want False/Refused with Google's answer", unknown, got, why)
		}
	})

	t.Run("T162b changed to the provider that trusts us, it's checked again: Valid", func(t *testing.T) {
		if _, err := projects.Patch(bg(t), unknown, types.MergePatchType, []byte(`{"spec":{"provider":"e2e-cluster"}}`), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		var got string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, _ = accepted(t, unknown); return got == "True/Valid" }) {
			t.Errorf("%s after the change: %q, want True/Valid", unknown, got)
		}
	})

	t.Run("T162c the API's admins can't link one, nor make one; an operator links any", func(t *testing.T) {
		const owner = "t162-link"
		E.deleteInstallation(t, owner)
		t.Cleanup(func() { E.deleteInstallation(t, owner) })
		cfg := rest.CopyConfig(E.cfg)
		cfg.Impersonate = rest.ImpersonationConfig{UserName: "angband:user:" + aliceID, Groups: []string{"system:authenticated"}}
		d, err := dynamic.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		inst := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation",
			"metadata": map[string]any{"name": owner, "labels": map[string]any{"angband.io/created-by": "angband-api"}},
			"spec": map[string]any{"owner": owner, "clientId": "Iv23.t162", "google": known,
				"signer": map[string]any{"transit": map[string]any{"key": "github-app-e2e_" + owner}}}}}
		if _, err = d.Resource(installationGVR).Create(bg(t), inst, metav1.CreateOptions{}); !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "nor Google Cloud project") {
			t.Fatalf("Alice creates one linked: %v, want refused by the policy", err)
		}
		unstructured.RemoveNestedField(inst.Object, "spec", "google")
		if _, err := d.Resource(installationGVR).Create(bg(t), inst, metav1.CreateOptions{}); err != nil {
			t.Fatalf("Alice creates one unlinked: %v", err)
		}
		link := []byte(`{"spec":{"google":"` + known + `"}}`)
		if _, err := d.Resource(installationGVR).Patch(bg(t), owner, types.MergePatchType, link, metav1.PatchOptions{}); !apierrors.IsInvalid(err) {
			t.Errorf("Alice links it: %v, want refused by the policy", err)
		}
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject",
			"metadata": map[string]any{"name": "t162-alice"},
			"spec":     map[string]any{"projectId": "e2e-gemini", "projectNumber": "100000000001", "pool": "angband", "provider": "e2e-cluster"}}}
		if _, err := d.Resource(v1alpha1.GoogleCloudProjectResource).Create(bg(t), u, metav1.CreateOptions{}); !apierrors.IsForbidden(err) {
			_ = projects.Delete(bg(t), "t162-alice", metav1.DeleteOptions{})
			t.Errorf("Alice makes a GoogleCloudProject: %v, want forbidden", err)
		}
		if _, err := E.dyn.Resource(installationGVR).Patch(bg(t), owner, types.MergePatchType, link, metav1.PatchOptions{}); err != nil {
			t.Errorf("an operator links it: %v", err)
		}
	})
}
