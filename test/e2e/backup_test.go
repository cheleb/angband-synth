//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// Angband's own objects, backed up and restored by scripts/objects.sh, under the chart's policies and beside its
// controllers (T159, plans/drafts-only.md, step A). What the script does case by case is test/backup's.
func TestObjectsBackup(t *testing.T) {
	if E.real {
		t.Skip("deletes and restores objects: made-up ones only")
	}
	const eve = "e5e00000-0000-4000-8000-000000000159"
	objects := func(args ...string) (string, error) {
		cmd := exec.Command("scripts/objects.sh", args...)
		cmd.Dir = "../.."
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// Suspended: angband-users makes no namespace for her. No trigger: the controller watches nothing more.
	made := []struct {
		gvr        schema.GroupVersionResource
		kind, name string
		spec       map[string]any
	}{
		{userGVR, "User", eve, map[string]any{"githubId": int64(159159), "github": "t159-eve", "state": "suspended"}},
		{v1alpha1.ProfileResource, "Profile", "t159", map[string]any{"hosts": []any{"github.com"}, "secrets": []any{"GITHUB_APP_RW"}, "declaredBy": aliceID}},
		{v1alpha1.RepositoryResource, "Repository", "org-t159.app", map[string]any{"repository": "org-t159/app", "declaredBy": aliceID, "profile": "t159"}},
	}
	remove := func() {
		for _, m := range made {
			_ = E.dyn.Resource(m.gvr).Delete(bg(t), m.name, metav1.DeleteOptions{})
		}
	}
	remove() // a leftover of an earlier run
	t.Cleanup(remove)
	for _, m := range made {
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": m.kind,
			"metadata": map[string]any{"name": m.name}, "spec": m.spec}}
		if _, err := E.dyn.Resource(m.gvr).Create(bg(t), u, metav1.CreateOptions{}); err != nil {
			t.Fatalf("%s %s: %v", m.kind, m.name, err)
		}
	}
	spec := func(gvr schema.GroupVersionResource, name string) map[string]any {
		t.Helper()
		u, err := E.dyn.Resource(gvr).Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		s, _, _ := unstructured.NestedMap(u.Object, "spec")
		return s
	}
	before := map[string]map[string]any{aliceID: spec(userGVR, aliceID)}
	for _, m := range made {
		before[m.name] = spec(m.gvr, m.name)
	}
	if before[aliceID]["federated"] == nil {
		t.Fatal("Alice has no Claude access of the organization's: the control means nothing")
	}
	file := filepath.Join(t.TempDir(), "objects.json")
	if out, err := objects("export", file); err != nil {
		t.Fatalf("export: %v: %s", err, out)
	}

	t.Run("T159a deleted, then restored: the same, and the chart's user has her access back", func(t *testing.T) {
		t.Cleanup(func() {
			if err := E.federatedBaseline(bg(t)); err != nil {
				t.Error(err)
			}
		})
		remove()
		u, err := E.dyn.Resource(userGVR).Get(bg(t), aliceID, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		// All an admin decided about her: with some of it left, the restore keeps what is there.
		unstructured.RemoveNestedField(u.Object, "spec", "federated")
		unstructured.RemoveNestedField(u.Object, "spec", "organizations")
		if _, err := E.dyn.Resource(userGVR).Update(bg(t), u, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if out, err := objects("restore", "--apply", file); err != nil || !strings.Contains(out, "4 written") {
			t.Fatalf("restore: %v: %s", err, out)
		}
		if got := spec(userGVR, aliceID); !reflect.DeepEqual(got, before[aliceID]) {
			t.Errorf("Alice: %v, want %v", got, before[aliceID])
		}
		for _, m := range made {
			if got := spec(m.gvr, m.name); !reflect.DeepEqual(got, before[m.name]) {
				t.Errorf("%s %s: %v, want %v", m.kind, m.name, got, before[m.name])
			}
		}
	})

	t.Run("T159b a restore goes no further than the policies", func(t *testing.T) {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// The first profile's host becomes one no provider has.
		i := strings.Index(string(b), `"t159"`)
		at := strings.LastIndex(string(b)[:i], `"kind": "Profile"`)
		if at < 0 {
			t.Fatalf("no profile t159 in the file: %s", b)
		}
		bad := filepath.Join(t.TempDir(), "bad.json")
		s := string(b)[:at] + strings.Replace(string(b)[at:], `"github.com"`, `"exfiltrate.example.com"`, 1)
		if err := os.WriteFile(bad, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		remove()
		if out, err := objects("restore", "--apply", bad); err == nil || !strings.Contains(out, "exfiltrate.example.com is none") {
			t.Errorf("a host no provider has: %v: %s", err, out)
		}
		if _, err := E.dyn.Resource(userGVR).Get(bg(t), eve, metav1.GetOptions{}); err == nil {
			t.Error("something was written before the refusal")
		}
	})
}
