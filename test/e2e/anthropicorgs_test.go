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

// Step 16a (plans/anthropic-organizations.md): Anthropic organizations, checked by angband-authz with one token
// exchange each, against the fake's second organization (FAKE_FEDERATIONS) and a rule it doesn't know (T154). Nothing
// reads a link yet; the API's admins can't write one.
func TestAnthropicOrganizations(t *testing.T) {
	orgs := E.dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	const second, unknown = "t154-second", "t154-unknown"
	forget := func() {
		for _, n := range []string{second, unknown} {
			_ = orgs.Delete(bg(t), n, metav1.DeleteOptions{})
		}
	}
	forget()
	t.Cleanup(forget)
	create := func(t *testing.T, name, rule, org string) {
		t.Helper()
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AnthropicOrganization",
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"organizationId": org, "federationRuleId": rule, "workspaceId": "wrkspc_e2etest02"}}}
		if _, err := orgs.Create(bg(t), u, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	accepted := func(t *testing.T, name string) (state, message string) {
		t.Helper()
		u, err := orgs.Get(bg(t), name, metav1.GetOptions{})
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

	t.Run("T154a an organization whose rule trusts the cluster: Valid; one the fake doesn't know: Refused, saying why", func(t *testing.T) {
		create(t, second, "fdrl_e2etest0002", "e2e-org-0002")
		create(t, unknown, "fdrl_e2etest0099", "e2e-org-0002")
		var got, why string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, _ = accepted(t, second); return got != "" }) || got != "True/Valid" {
			t.Errorf("%s: %q, want True/Valid", second, got)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, why = accepted(t, unknown); return got != "" }) ||
			got != "False/Refused" || !strings.Contains(why, "unknown federation rule") {
			t.Errorf("%s: %q (%s), want False/Refused with the fake's answer", unknown, got, why)
		}
	})

	t.Run("T154b changed to the fake's rule, it's checked again: Valid", func(t *testing.T) {
		u, err := orgs.Get(bg(t), unknown, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_ = unstructured.SetNestedField(u.Object, "fdrl_e2etest0002", "spec", "federationRuleId")
		if _, err := orgs.Update(bg(t), u, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		var got string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, _ = accepted(t, unknown); return got == "True/Valid" }) {
			t.Errorf("%s after the change: %q, want True/Valid", unknown, got)
		}
	})

	t.Run("T154c the API's admins can't link an organization yet (16c)", func(t *testing.T) {
		const owner = "t154-link"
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
			"spec": map[string]any{"owner": owner, "clientId": "Iv23.t154", "anthropic": second,
				"signer": map[string]any{"transit": map[string]any{"key": "github-app-e2e_" + owner}}}}}
		_, err = d.Resource(installationGVR).Create(bg(t), inst, metav1.CreateOptions{})
		if !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "nor Anthropic organization") {
			t.Fatalf("Alice creates one linked: %v, want refused by the policy", err)
		}
		unstructured.RemoveNestedField(inst.Object, "spec", "anthropic")
		if _, err := d.Resource(installationGVR).Create(bg(t), inst, metav1.CreateOptions{}); err != nil {
			t.Fatalf("Alice creates one unlinked: %v", err)
		}
		// A patch, as angband-api writes (the admins may patch, not update): the policy refuses it.
		link := []byte(`{"spec":{"anthropic":"` + second + `"}}`)
		if _, err := d.Resource(installationGVR).Patch(bg(t), owner, types.MergePatchType, link, metav1.PatchOptions{}); !apierrors.IsInvalid(err) {
			t.Errorf("Alice links it: %v, want refused by the policy", err)
		}
		// An operator may: the link is theirs until 16c, and nothing reads it before 16b.
		if _, err := E.dyn.Resource(installationGVR).Patch(bg(t), owner, types.MergePatchType, link, metav1.PatchOptions{}); err != nil {
			t.Errorf("an operator links it: %v", err)
		}
	})
}
