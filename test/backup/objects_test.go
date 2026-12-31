// Package backup tests scripts/objects.sh, the backup of Angband's own objects (plans/drafts-only.md, step A), against a
// real API server with the CRDs. The e2e tests (T159) run it where the chart's policies and controllers are.
package backup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

const (
	chartUser = "a11ce000-0000-4000-8000-000000000001"
	webUser   = "b0b00000-0000-4000-8000-000000000002"
)

type cluster struct {
	dyn        dynamic.Interface
	kubeconfig string
}

func start(t *testing.T) cluster {
	t.Helper()
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("KUBEBUILDER_ASSETS not set: the envtest tests must run in CI")
		}
		t.Skip("KUBEBUILDER_ASSETS not set (run through the Makefile)")
	}
	t.Setenv("PATH", assets+string(os.PathListSeparator)+os.Getenv("PATH")) // its kubectl: the server's version
	env := &envtest.Environment{
		CRDInstallOptions:     envtest.CRDInstallOptions{Paths: []string{"../../deploy/crds"}},
		ErrorIfCRDPathMissing: true,
	}
	if _, err := env.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	admin, err := env.AddUser(envtest.User{Name: "admin", Groups: []string{"system:masters"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	kc, err := admin.KubeConfig()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(file, kc, 0o600); err != nil {
		t.Fatal(err)
	}
	return cluster{dynamic.NewForConfigOrDie(env.Config), file}
}

func (c cluster) resource(kind string) dynamic.ResourceInterface {
	plural := map[string]string{"User": "users", "Profile": "profiles", "AgentImage": "agentimages", "Repository": "repositories",
		"GitHubInstallation": "githubinstallations", "AnthropicOrganization": "anthropicorganizations", "GoogleCloudProject": "googlecloudprojects"}[kind]
	return c.dyn.Resource(schema.GroupVersionResource{Group: "angband.io", Version: "v1alpha1", Resource: plural})
}

func (c cluster) create(t *testing.T, kind, name string, labels, annotations map[string]string, spec map[string]any) {
	t.Helper()
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": kind, "spec": spec}}
	u.SetName(name)
	u.SetLabels(labels)
	u.SetAnnotations(annotations)
	if _, err := c.resource(kind).Create(t.Context(), u, metav1.CreateOptions{}); err != nil {
		t.Fatalf("%s %s: %v", kind, name, err)
	}
}

func (c cluster) get(t *testing.T, kind, name string) *unstructured.Unstructured {
	t.Helper()
	u, err := c.resource(kind).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("%s %s: %v", kind, name, err)
	}
	return u
}

func (c cluster) delete(t *testing.T, kind, name string) {
	t.Helper()
	if err := c.resource(kind).Delete(t.Context(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatalf("%s %s: %v", kind, name, err)
	}
}

// setSpec changes one field of a spec; nil removes it.
func (c cluster) setSpec(t *testing.T, kind, name, field string, value any) {
	t.Helper()
	u := c.get(t, kind, name)
	if value == nil {
		unstructured.RemoveNestedField(u.Object, "spec", field)
	} else if err := unstructured.SetNestedField(u.Object, value, "spec", field); err != nil {
		t.Fatal(err)
	}
	if _, err := c.resource(kind).Update(t.Context(), u, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("%s %s: %v", kind, name, err)
	}
}

func (c cluster) run(t *testing.T, args ...string) (string, bool) {
	t.Helper()
	cmd := exec.Command("../../scripts/objects.sh", args...)
	cmd.Env = append(os.Environ(), "KUBECONFIG="+c.kubeconfig)
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

func (c cluster) ok(t *testing.T, args ...string) string {
	t.Helper()
	out, ok := c.run(t, args...)
	if !ok {
		t.Fatalf("objects.sh %v: %s", args, out)
	}
	return out
}

func (c cluster) refused(t *testing.T, want string, args ...string) {
	t.Helper()
	if out, ok := c.run(t, args...); ok || !strings.Contains(out, want) {
		t.Errorf("objects.sh %v: want it refused with %q, got (ok %v): %s", args, want, ok, out)
	}
}

func contains(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in: %s", w, out)
		}
	}
}

// In order: each subtest starts from what the one before left.
func TestObjects(t *testing.T) {
	c := start(t)
	helm := map[string]string{"app.kubernetes.io/managed-by": "Helm", "app.kubernetes.io/part-of": "angband"}
	federated := map[string]any{"org-a": map[string]any{"agents": true}}

	c.create(t, "AnthropicOrganization", "anth", nil, nil, map[string]any{"organizationId": "org-1", "federationRuleId": "fdrl_12345678"})
	c.create(t, "GoogleCloudProject", "gcp", nil, nil, map[string]any{"projectId": "acme-gemini", "projectNumber": "100000000001", "pool": "angband", "provider": "cluster"})
	c.create(t, "GitHubInstallation", "org-a", map[string]string{"angband.io/created-by": "angband-api", "other.example/label": "x"},
		map[string]string{"angband.io/app-url": "https://github.com/apps/x", "other.example/note": "y"},
		map[string]any{"owner": "Org-A", "clientId": "Iv23x", "installationId": "12", "anthropic": "anth", "google": "gcp",
			"signer": map[string]any{"transit": map[string]any{"key": "github-app-e_org-a"}}})
	c.create(t, "User", chartUser, helm, nil, map[string]any{"githubId": int64(1), "github": "alice", "federated": federated, "organizations": []any{"org-a", "org-b"}})
	c.create(t, "User", "c0c00000-0000-4000-8000-000000000003", helm, nil, map[string]any{"githubId": int64(3), "github": "carol"})
	c.create(t, "User", webUser, nil, nil, map[string]any{"githubId": int64(2), "github": "bob", "state": "suspended"})
	c.create(t, "Profile", "from-chart", helm, nil, map[string]any{"hosts": []any{"github.com"}})
	c.create(t, "Profile", "declared", nil, nil, map[string]any{"hosts": []any{"github.com"}, "declaredBy": chartUser})
	c.create(t, "AgentImage", "chart-image", helm, nil, map[string]any{"image": "docker.io/library/chart:dev"})
	c.create(t, "AgentImage", "added", map[string]string{"angband.io/created-by": "angband-api"}, nil, map[string]any{"image": "ghcr.io/acme/agent:v1"})
	// An argument with what a shell or a line-by-line reader would spoil.
	command := []any{"claude", "-p", "{{.Task}}\n\"it's\" $HOME \\n é"}
	c.create(t, "Repository", "org-a.app", nil, nil, map[string]any{"repository": "Org-A/app", "declaredBy": webUser, "profile": "declared",
		"triggers": []any{map[string]any{"label": "go", "command": command}}})

	declared := [][2]string{{"AnthropicOrganization", "anth"}, {"GoogleCloudProject", "gcp"}, {"GitHubInstallation", "org-a"}, {"User", webUser}, {"AgentImage", "added"}, {"Profile", "declared"}, {"Repository", "org-a.app"}}
	before := map[string]*unstructured.Unstructured{}
	for _, d := range declared {
		before[d[0]] = c.get(t, d[0], d[1])
	}
	file := filepath.Join(t.TempDir(), "objects.json")

	t.Run("export: what was declared, and what was decided on the chart's", func(t *testing.T) {
		c.ok(t, "export", file)
		if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("the file: %v, %v; want mode 600", st.Mode(), err)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var l struct{ Items []unstructured.Unstructured }
		if err := json.Unmarshal(b, &l); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, o := range l.Items {
			got = append(got, o.GetKind()+"/"+o.GetName())
			if o.GetResourceVersion() != "" || o.GetUID() != "" || o.Object["status"] != nil {
				t.Errorf("%s: the cluster's own fields are in the file", o.GetName())
			}
		}
		want := []string{"AnthropicOrganization/anth", "GoogleCloudProject/gcp", "GitHubInstallation/org-a", "User/" + chartUser, "User/" + webUser, "AgentImage/added", "Profile/declared", "Repository/org-a.app"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("exported %v, want %v", got, want)
		}
		if s := string(b); strings.Contains(s, "alice") || strings.Contains(s, "other.example") {
			t.Errorf("more than Angband's, or than what was decided: %s", s)
		}
		c.refused(t, "exists already", "export", file)
	})

	t.Run("restore: nothing to do on the same cluster", func(t *testing.T) {
		if out := c.ok(t, "restore", file); strings.Count(out, "  same ") != 8 {
			t.Errorf("want 8 the same: %s", out)
		}
	})

	t.Run("restore: what is gone comes back, once asked to", func(t *testing.T) {
		for _, d := range declared {
			c.delete(t, d[0], d[1])
		}
		c.setSpec(t, "User", chartUser, "federated", nil) // as the chart makes it, on a new cluster
		c.setSpec(t, "User", chartUser, "organizations", nil)
		contains(t, c.ok(t, "restore", file), "create   Repository/org-a.app", "replace  User/"+chartUser, "Nothing written")
		if l, err := c.resource("Repository").List(t.Context(), metav1.ListOptions{}); err != nil || len(l.Items) != 0 {
			t.Fatalf("a preview wrote: %v, %v", l, err)
		}
		contains(t, c.ok(t, "restore", "--apply", file), "8 written")
		for _, d := range declared {
			now := c.get(t, d[0], d[1])
			if !reflect.DeepEqual(now.Object["spec"], before[d[0]].Object["spec"]) {
				t.Errorf("%s: %v, want %v", d[0], now.Object["spec"], before[d[0]].Object["spec"])
			}
		}
		if o := c.get(t, "GitHubInstallation", "org-a"); o.GetLabels()["angband.io/created-by"] != "angband-api" || o.GetAnnotations()["angband.io/app-url"] == "" {
			t.Errorf("Angband's labels and annotations: %v, %v", o.GetLabels(), o.GetAnnotations())
		}
		u := c.get(t, "User", chartUser)
		if got, _, _ := unstructured.NestedMap(u.Object, "spec", "federated"); !reflect.DeepEqual(got, federated) {
			t.Errorf("the chart's user: federated %v, want %v", got, federated)
		}
		if got, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "organizations"); !reflect.DeepEqual(got, []string{"org-a", "org-b"}) {
			t.Errorf("the chart's user: organizations %v", got)
		}
		if u.GetLabels()["app.kubernetes.io/managed-by"] != "Helm" || len(u.GetAnnotations()) != 0 {
			t.Errorf("it is the chart's still: %v, %v", u.GetLabels(), u.GetAnnotations())
		}
	})

	t.Run("restore: what changed since is kept, unless --overwrite", func(t *testing.T) {
		c.setSpec(t, "Profile", "declared", "hosts", []any{"api.github.com"})
		c.setSpec(t, "User", chartUser, "state", "suspended")
		contains(t, c.ok(t, "restore", "--apply", file), "kept     Profile/declared", "kept     User/"+chartUser, "0 written")
		if h, _, _ := unstructured.NestedStringSlice(c.get(t, "Profile", "declared").Object, "spec", "hosts"); h[0] != "api.github.com" {
			t.Errorf("replaced without --overwrite: %v", h)
		}
		contains(t, c.ok(t, "restore", "--apply", "--overwrite", file), "2 written")
		if h, _, _ := unstructured.NestedStringSlice(c.get(t, "Profile", "declared").Object, "spec", "hosts"); h[0] != "github.com" {
			t.Errorf("not replaced: %v", h)
		}
		if s, _, _ := unstructured.NestedString(c.get(t, "User", chartUser).Object, "spec", "state"); s != "active" {
			t.Errorf("the chart's user: %s, want active", s)
		}
	})

	t.Run("restore: not under a run, nor over the chart's", func(t *testing.T) {
		c.setSpec(t, "Repository", "org-a.app", "triggers", nil)
		r := c.get(t, "Repository", "org-a.app")
		r.Object["status"] = map[string]any{"running": []any{int64(7)}}
		if _, err := c.resource("Repository").UpdateStatus(t.Context(), r, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		p := c.get(t, "Profile", "declared")
		p.SetLabels(helm)
		unstructured.RemoveNestedField(p.Object, "spec", "declaredBy")
		if _, err := c.resource("Profile").Update(t.Context(), p, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		contains(t, c.ok(t, "restore", "--apply", "--overwrite", file), "has a run going", "the chart makes it now", "0 written")
	})

	t.Run("restore: one refused, nothing written", func(t *testing.T) {
		c.delete(t, "AnthropicOrganization", "anth")
		c.delete(t, "GitHubInstallation", "org-a")
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		bad := filepath.Join(t.TempDir(), "bad.json")
		if err := os.WriteFile(bad, []byte(strings.Replace(string(b), `"Iv23x"`, `"not valid"`, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		c.refused(t, "REFUSED  GitHubInstallation/org-a", "restore", "--apply", bad)
		if l, err := c.resource("AnthropicOrganization").List(t.Context(), metav1.ListOptions{}); err != nil || len(l.Items) != 0 {
			t.Errorf("written before the refusal: %v, %v", l, err)
		}
		c.delete(t, "User", chartUser)
		c.refused(t, "install the chart first", "restore", "--apply", file)
	})

	t.Run("restore: only a file of its own", func(t *testing.T) {
		for _, s := range []string{"", "{}", `{"kind":"List","items":[{"apiVersion":"v1","kind":"Secret","metadata":{"name":"x"},"spec":{}}]}`} {
			f := filepath.Join(t.TempDir(), "f.json")
			if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
			c.refused(t, "not a file that", "restore", "--apply", f)
		}
	})
}
