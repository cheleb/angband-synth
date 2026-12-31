package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// The images agents may run (plans/agent-image-list.md, step A): anyone reads them, an admin adds, inspects again and
// removes. The inspection is internal/users' test; the admission policies', the e2e suite's (T168).
func TestAgentImages(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn) // its profile repo-rw runs example.org/agent:1
	for name, x := range map[string]struct {
		subject rbacv1.Subject
		verbs   []string
	}{
		"image-readers": {rbacv1.Subject{Kind: "Group", Name: "system:authenticated", APIGroup: rbacv1.GroupName}, []string{"get", "list"}},
		"image-admins":  {rbacv1.Subject{Kind: "User", Name: "angband:user:" + aliceID, APIGroup: rbacv1.GroupName}, []string{"get", "create", "patch", "delete"}},
	} {
		must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name},
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{"angband.io"}, Resources: []string{"agentimages"}, Verbs: x.verbs}}}, metav1.CreateOptions{}))
		must[*rbacv1.ClusterRoleBinding](t)(kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name},
			Subjects: []rbacv1.Subject{x.subject}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name}}, metav1.CreateOptions{}))
	}
	s, hs := testServer(t, newFakeGitHub(t), admin)
	s.Own, s.OwnDyn = kc, dyn
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	api := func(tok, method, path, body string) (int, string) {
		t.Helper()
		st, _, b := do(t, hs, call{method: method, path: "/v1/agent-images" + path, token: tok, body: body})
		return st, string(b)
	}
	list := func(tok string) (l gen.AgentImageList) {
		t.Helper()
		if st, b := api(tok, "GET", "", ""); st != 200 || json.Unmarshal([]byte(b), &l) != nil {
			t.Fatalf("the list: %d %s", st, b)
		}
		return l
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) { // RBAC takes a moment
		if st, _ := api(bob, "GET", "", ""); st == 200 {
			break
		}
	}
	if l := list(bob); len(l.Images) != 0 || len(l.Unlisted) != 1 || l.Unlisted[0].Image != "example.org/agent:1" || l.Unlisted[0].Profiles[0] != "repo-rw" {
		t.Errorf("before any: %+v", l)
	}

	images := dyn.Resource(v1alpha1.AgentImageResource)
	judged := func(name, status, message string, harnesses ...any) {
		t.Helper()
		u := must[*unstructured.Unstructured](t)(images.Get(ctx, name, metav1.GetOptions{}))
		u.Object["status"] = map[string]any{"contract": int64(2), "harnesses": harnesses, "digest": "sha256:abc", "conditions": []any{map[string]any{"type": "Ready", "status": status,
			"reason": "Inspected", "message": message, "observedGeneration": u.GetGeneration(), "lastTransitionTime": "2026-12-30T00:00:00Z"}}}
		must[*unstructured.Unstructured](t)(images.UpdateStatus(ctx, u, metav1.UpdateOptions{}))
	}

	// Added, by its short name; then as the inspection says.
	st, b := api(alice, "POST", "", `{"image":"angband-agent-claude:dev"}`)
	var a gen.AgentImage
	if st != 201 || json.Unmarshal([]byte(b), &a) != nil || a.Image != "docker.io/library/angband-agent-claude:dev" || a.State != gen.AgentImageStateInspecting || !a.Managed {
		t.Fatalf("adding one: %d %s", st, b)
	}
	judged(a.Name, "True", "it has claude", "claude")
	if l := list(bob); len(l.Images) != 1 || l.Images[0].State != gen.AgentImageStateReady || (*l.Images[0].Harnesses)[0] != "claude" || *l.Images[0].Contract != 2 || l.Images[0].Detail != nil {
		t.Errorf("ready: %+v", l)
	}
	if st, b := api(alice, "POST", "/"+a.Name+"/inspect", ""); st != 200 || !strings.Contains(b, `"inspecting"`) {
		t.Errorf("inspected again: %d %s", st, b)
	}
	judged(a.Name, "False", "its image has no harness")
	if l := list(bob); l.Images[0].State != gen.AgentImageStateRefused || *l.Images[0].Detail != "its image has no harness" {
		t.Errorf("refused: %+v", l.Images[0])
	}

	// One a profile names, and the configuration's.
	st, b = api(alice, "POST", "", `{"image":"example.org/agent:1"}`)
	var used gen.AgentImage
	if st != 201 || json.Unmarshal([]byte(b), &used) != nil {
		t.Fatalf("the profile's: %d %s", st, b)
	}
	if l := list(alice); len(l.Unlisted) != 0 || len(l.Images) != 2 || l.Images[1].Profiles[0] != "repo-rw" {
		t.Errorf("the profile's image is listed: %+v", l)
	}
	full := "ghcr.io/acme/chart:1"
	chart := agent.ImageObjectName(full)
	must[*unstructured.Unstructured](t)(images.Create(ctx, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentImage",
		"metadata": map[string]any{"name": chart}, "spec": map[string]any{"image": full}}}, metav1.CreateOptions{}))

	for what, c := range map[string]struct {
		tok, method, path, body string
		st                      int
		want                    string
	}{
		"Bob adds":                     {bob, "POST", "", `{"image":"x:1"}`, 403, "only an Angband admin"},
		"Bob inspects":                 {bob, "POST", "/" + a.Name + "/inspect", "", 403, "only an Angband admin"},
		"Bob removes":                  {bob, "DELETE", "/" + a.Name, "", 403, "only an Angband admin"},
		"no image's name":              {alice, "POST", "", `{"image":"Not One"}`, 400, "not an image's name"},
		"there already, its full name": {alice, "POST", "", `{"image":"docker.io/library/angband-agent-claude:dev"}`, 409, "is there already"},
		"inspecting none":              {alice, "POST", "/none/inspect", "", 404, "no image none"},
		"removing none":                {alice, "DELETE", "/none", "", 404, "no image none"},
		"removing the chart's":         {alice, "DELETE", "/" + chart, "", 409, "wasn't added here"},
		"removing a profile's":         {alice, "DELETE", "/" + used.Name, "", 409, "the image of repo-rw"},
	} {
		if st, b := api(c.tok, c.method, c.path, c.body); st != c.st || !strings.Contains(b, c.want) {
			t.Errorf("%s: %d %s, want %d %q", what, st, b, c.st, c.want)
		}
	}
	if st, b := api(alice, "DELETE", "/"+a.Name, ""); st != 204 {
		t.Errorf("removing one: %d %s", st, b)
	}
}
