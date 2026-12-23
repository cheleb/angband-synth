//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

var installationGVR = schema.GroupVersionResource{Group: "angband.io", Version: "v1alpha1", Resource: "githubinstallations"}

// installation creates a GitHubInstallation (deleted at the end of the test).
func (e *env) installation(t *testing.T, owner, clientID, id, key string) {
	t.Helper()
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation",
		"metadata": map[string]any{"name": strings.ToLower(owner)},
		"spec": map[string]any{"owner": owner, "clientId": clientID, "installationId": id,
			"signer": map[string]any{"transit": map[string]any{"key": key}}}}}
	res := e.dyn.Resource(installationGVR)
	_ = res.Delete(bg(t), u.GetName(), metav1.DeleteOptions{}) // a leftover of an earlier run
	if _, err := res.Create(bg(t), u, metav1.CreateOptions{}); err != nil {
		t.Fatalf("GitHubInstallation %s: %v", owner, err)
	}
	t.Cleanup(func() { e.deleteInstallation(t, u.GetName()) })
}

// editInstallation merge-patches an existing GitHubInstallation's spec (the first organization's, since step 17) and
// returns a function putting it back, each waiting until angband-authz has checked it again.
func (e *env) editInstallation(t *testing.T, name string, spec map[string]any) (restore func()) {
	t.Helper()
	res := e.dyn.Resource(installationGVR)
	before, err := res.Get(bg(t), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("GitHubInstallation %s: %v", name, err)
	}
	old, _, _ := unstructured.NestedMap(before.Object, "spec")
	patch := func(spec map[string]any) {
		b, _ := json.Marshal(map[string]any{"spec": spec})
		u, err := res.Patch(bg(t), name, types.MergePatchType, b, metav1.PatchOptions{})
		if err != nil {
			t.Fatalf("GitHubInstallation %s: %v", name, err)
		}
		eventually(30*time.Second, 500*time.Millisecond, func() bool {
			c, _ := res.Get(bg(t), name, metav1.GetOptions{})
			return c != nil && e.installationAccepted(t, name) != "" && c.GetGeneration() == u.GetGeneration()
		})
	}
	patch(spec)
	return func() { patch(old) }
}

func (e *env) deleteInstallation(t *testing.T, name string) {
	err := e.dyn.Resource(installationGVR).Delete(context.Background(), name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Errorf("GitHubInstallation %s not deleted: %v", name, err)
	}
}

// installationAccepted is an installation's Accepted condition as "Status/Reason" ("" if none yet).
func (e *env) installationAccepted(t *testing.T, name string) string {
	t.Helper()
	u, err := e.dyn.Resource(installationGVR).Get(bg(t), name, metav1.GetOptions{})
	if err != nil {
		return ""
	}
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == "Accepted" && m["observedGeneration"] == u.GetGeneration() {
			return fmt.Sprintf("%v/%v", m["status"], m["reason"])
		}
	}
	return ""
}

// Several organizations, angband-authz's part (plans/several-organizations.md, step 14a; T145): a second
// organization's installation is accepted only when GitHub says it's that organization's, and a grant's scope picks
// the installation, never the request. The fake GitHub has org-b, its own App and key, and a repository with the
// same name as the first organization's (angband-spike).
func TestInstallations(t *testing.T) {
	_, rw := appPods(t) // spike-6: GITHUB_APP_RW, no ceiling
	first := strings.Split(E.repo, "/")[0]
	both := []string{first + "/angband-spike", "org-b/angband-spike"}
	t.Cleanup(func() { E.restoreGrants(t) })
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")
	// org-b's installation, said to be org-c's: GitHub says whose it is.
	E.installation(t, "org-c", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")

	// reads is what a placeholder reads of each repository (HTTP codes, as GitHub answers).
	reads := func(t *testing.T, placeholder string, repos ...string) string {
		var out []string
		for _, r := range repos {
			out = append(out, fmt.Sprint(E.curl(t, rw, `-H "Authorization: token `+placeholder+`" https://api.github.com/repos/`+r).code))
		}
		return strings.Join(out, " ")
	}
	scope := func(t *testing.T, repos ...string) {
		t.Helper()
		E.patchGrant(t, "spike-6", map[string]any{"scopes": map[string]any{"GITHUB_APP_RW": map[string]any{"repositories": repos}}})
		if got := E.waitAccepted(t, "spike-6", "True/Valid"); got != "True/Valid" {
			t.Fatalf("spike-6 scoped to %v: %s", repos, got)
		}
	}
	const plain = "ANGBAND_PH_GITHUB_APP_RW"

	t.Run("T145a an organization's installation is accepted; one that is another account's isn't", func(t *testing.T) {
		var b, c string
		eventually(60*time.Second, time.Second, func() bool {
			b, c = E.installationAccepted(t, "org-b"), E.installationAccepted(t, "org-c")
			return b == "True/Valid" && c == "False/WrongAccount"
		})
		if b != "True/Valid" || c != "False/WrongAccount" {
			t.Fatalf("org-b %q (want True/Valid), org-c %q (want False/WrongAccount)", b, c)
		}
	})

	t.Run("T145b a grant for org-b's repository reads it, not the first organization's of the same name", func(t *testing.T) {
		scope(t, "org-b/angband-spike")
		var got string
		eventually(20*time.Second, time.Second, func() bool { got = reads(t, plain, both...); return got == "404 200" })
		if got != "404 200" {
			t.Fatalf("reads %v: %s (want 404 200)", both, got)
		}
	})

	t.Run("T145c the reverse: the first organization's, named by its owner", func(t *testing.T) {
		scope(t, first+"/angband-spike")
		var got string
		eventually(20*time.Second, time.Second, func() bool { got = reads(t, plain, both...); return got == "200 404" })
		if got != "200 404" {
			t.Fatalf("reads %v: %s (want 200 404)", both, got)
		}
	})

	t.Run("T145d two owners: the plain placeholder is denied, each owner's reads its own", func(t *testing.T) {
		scope(t, both...)
		h := E.curl(t, rw, `-H "Authorization: token `+plain+`" https://api.github.com/repos/`+both[1])
		l := E.lastDeny(t, h.at, "spike-6")
		ownB, ownFirst := reads(t, plain+"__ORG_B", both...), reads(t, plain+"__"+strings.ToUpper(strings.ReplaceAll(first, "-", "_")), both...)
		if h.code != 403 || l == nil || !strings.Contains(l.Str("reason"), "its scope spans") || ownB != "404 200" || ownFirst != "200 404" {
			t.Fatalf("plain → %d (deny %v); org-b's reads %s (want 404 200), the catalog's %s (want 200 404)", h.code, l, ownB, ownFirst)
		}
	})

	t.Run("T145e an owner outside the scope is denied", func(t *testing.T) {
		scope(t, first+"/angband-spike")
		h := E.curl(t, rw, `-H "Authorization: token `+plain+`__ORG_B" https://api.github.com/repos/org-b/angband-spike`)
		l := E.lastDeny(t, h.at, "spike-6")
		if h.code != 403 || l == nil || !strings.Contains(l.Str("reason"), "names an owner outside") {
			t.Fatalf("→ %d, deny %v", h.code, l)
		}
	})

	t.Run("T145f a grant naming an owner with no installation isn't accepted", func(t *testing.T) {
		E.grant(t, "t145", map[string]any{"secrets": []string{"GITHUB_APP_RW"}, "hosts": []string{"api.github.com"},
			"scopes": map[string]any{"GITHUB_APP_RW": map[string]any{"repositories": []string{"org-z/angband-spike"}}}})
		if got := E.waitAccepted(t, "t145", "False/UnknownInstallation"); got != "False/UnknownInstallation" {
			t.Fatalf("org-z: %s", got)
		}
	})

	t.Run("T145g the installation removed: its grants aren't accepted any more", func(t *testing.T) {
		scope(t, "org-b/angband-spike")
		E.deleteInstallation(t, "org-b")
		got := E.waitAccepted(t, "spike-6", "False/UnknownInstallation")
		h := E.curl(t, rw, `-H "Authorization: token `+plain+`" https://api.github.com/repos/org-b/angband-spike`)
		if got != "False/UnknownInstallation" || h.code != 403 {
			t.Fatalf("spike-6 %s (want False/UnknownInstallation), org-b's repository → %d", got, h.code)
		}
	})
}
