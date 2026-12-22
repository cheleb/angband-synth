package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Step 16c (plans/anthropic-organizations.md): an admin links an organization, onboarded here or by an operator, to
// an Anthropic organization that is ready, or to none; an old catalog's own (step 17) is linked by making it an object. A user's grant
// of the organization's access needs a link (decision 8). The admission policy's part is the e2e suite's (T156).
func TestAnthropicLinks(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn)
	catalog := strings.Replace(testCatalog, `installationId: "1", privateKey: K, permissions: {contents: write`, `installationId: "1", owner: Org, privateKey: K, permissions: {contents: write`, 1)
	must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "catalog"},
		Data: map[string]string{"grants.yaml": catalog}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"angband.io"}, Resources: []string{"githubinstallations"}, Verbs: []string{"get", "create", "patch", "delete"}},
			{APIGroups: []string{"angband.io"}, Resources: []string{"users"}, Verbs: []string{"get", "list", "create", "patch", "delete"}},
		}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRoleBinding](t)(kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		Subjects: []rbacv1.Subject{{Kind: "User", Name: "angband:user:" + aliceID, APIGroup: rbacv1.GroupName}},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "admins"}}, metav1.CreateOptions{}))
	installs := dyn.Resource(v1alpha1.GitHubInstallationResource)
	must[*unstructured.Unstructured](t)(installs.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation", "metadata": map[string]any{"name": "org-b"},
		"spec": map[string]any{"owner": "org-b", "clientId": "Iv1.b", "installationId": "7", "signer": map[string]any{"transit": map[string]any{"key": "k"}}},
	}}, metav1.CreateOptions{}))
	orgs := dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	for name, status := range map[string]string{"acme": "True", "other": "False", "fresh": ""} {
		u := must[*unstructured.Unstructured](t)(orgs.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "angband.io/v1alpha1", "kind": "AnthropicOrganization", "metadata": map[string]any{"name": name},
			"spec": map[string]any{"organizationId": "org-" + name, "federationRuleId": "fdrl_" + name + "00000"},
		}}, metav1.CreateOptions{}))
		if status != "" {
			_ = unstructured.SetNestedSlice(u.Object, []any{map[string]any{"type": "Accepted", "status": status, "reason": "Refused",
				"message": "no", "observedGeneration": u.GetGeneration(), "lastTransitionTime": "2026-12-22T00:00:00Z"}}, "status", "conditions")
			must[*unstructured.Unstructured](t)(orgs.UpdateStatus(ctx, u, metav1.UpdateOptions{}))
		}
	}
	users := dyn.Resource(v1alpha1.UserResource)
	must[*unstructured.Unstructured](t)(users.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "User", "metadata": map[string]any{"name": bobID},
		"spec": map[string]any{"githubId": int64(1002), "github": "bob", "state": "active"}}}, metav1.CreateOptions{}))
	bu := must[*unstructured.Unstructured](t)(users.Get(ctx, bobID, metav1.GetOptions{}))
	_ = unstructured.SetNestedField(bu.Object, v1alpha1.UserNamespace(bobID), "status", "namespace")
	must[*unstructured.Unstructured](t)(users.UpdateStatus(ctx, bu, metav1.UpdateOptions{}))

	s, hs := testServer(t, newFakeGitHub(t), admin)
	s.Own, s.OwnDyn = kc, dyn
	s.Catalog = &Catalog{Namespace: "default", Name: "catalog"}
	s.Onboarding = &Onboarding{KeyPrefix: "github-app-test_", Keys: &fakeKeys{keys: map[string][]byte{}}, Homepage: "https://web.example"}
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	api := func(tok, method, path, body string) (int, string) {
		st, _, b := do(t, hs, call{method: method, path: path, token: tok, body: body})
		return st, string(b)
	}
	link := func(tok, owner, body string) (int, string) {
		return api(tok, "PUT", "/v1/organizations/"+owner+"/anthropic", body)
	}
	stored := func() string {
		a, _, _ := unstructured.NestedString(must[*unstructured.Unstructured](t)(installs.Get(ctx, "org-b", metav1.GetOptions{})).Object, "spec", "anthropic")
		return a
	}
	grant := func() (int, string) {
		return api(alice, "PUT", "/v1/users/"+bobID+"/federated/org-b", `{"agents":true}`)
	}

	// Unlinked: the organization's access can't be granted there; taking it back always can.
	if st, b := grant(); st != 409 || !strings.Contains(b, "org-b is linked to no Anthropic organization") {
		t.Errorf("a grant on org-b unlinked: %d %s", st, b)
	}
	if st, b := api(alice, "PUT", "/v1/users/"+bobID+"/federated/org-b", `{"agents":false}`); st != 200 {
		t.Errorf("taking it back: %d %s", st, b)
	}
	if st, b := api(alice, "PUT", "/v1/users/"+bobID+"/federated/org-z", `{"runs":true}`); st != 409 || !strings.Contains(b, "isn't installed on org-z") {
		t.Errorf("a grant where Angband isn't installed: %d %s", st, b)
	}

	for what, c := range map[string]struct {
		tok, owner, body string
		st               int
		want             string
	}{
		"Bob, no admin":        {bob, "org-b", `{"name":"acme"}`, 403, "only an Angband admin"},
		"the catalog's own":    {alice, "ORG", `{"name":"acme"}`, 409, "the catalog's own installation"},
		"unknown organization": {alice, "org-z", `{"name":"acme"}`, 404, "doesn't know org-z"},
		"an unknown Anthropic": {alice, "org-b", `{"name":"nope"}`, 409, "no Anthropic organization nope"},
		"one that was refused": {alice, "org-b", `{"name":"other"}`, 409, "other isn't ready (refused)"},
		"one not checked yet":  {alice, "org-b", `{"name":"fresh"}`, 409, "fresh isn't ready (checking)"},
		"not a name":           {alice, "org-b", `{"name":"Acme"}`, 400, "name"},
	} {
		if st, b := link(c.tok, c.owner, c.body); st != c.st || !strings.Contains(b, c.want) {
			t.Errorf("%s: %d %s, want %d %q", what, st, b, c.st, c.want)
		}
	}
	if stored() != "" {
		t.Fatalf("a refused link written: %q", stored())
	}

	st, b := link(alice, "Org-B", `{"name":"acme"}`)
	var org gen.Organization
	_ = json.Unmarshal([]byte(b), &org)
	if st != 200 || org.Anthropic == nil || org.Anthropic.State != gen.AnthropicLinkStateReady || *org.Anthropic.Name != "acme" || stored() != "acme" {
		t.Fatalf("linked: %d %s (stored %q)", st, b, stored())
	}
	if st, b := grant(); st != 200 {
		t.Errorf("a grant on org-b linked: %d %s", st, b)
	}
	st, b = api(alice, "GET", "/v1/organizations", "")
	var list gen.OrganizationList
	_ = json.Unmarshal([]byte(b), &list)
	if st != 200 || len(list.Organizations) != 2 || list.Organizations[0].Anthropic != nil ||
		!strings.Contains(deref(list.Organizations[0].Detail), "the catalog's own installation, and the catalog's Anthropic organization") ||
		*list.Organizations[1].Anthropic.Name != "acme" {
		t.Errorf("the list: %d %s", st, b)
	}
	st, b = api(alice, "GET", "/v1/anthropic-organizations", "")
	if st != 200 || !strings.Contains(b, `{"name":"acme","state":"ready"}`) || !strings.Contains(b, `"name":"fresh","state":"checking"`) ||
		!strings.Contains(b, `"name":"other","state":"refused"`) || strings.Contains(b, "org-acme") || strings.Contains(b, "fdrl_") {
		t.Errorf("the Anthropic organizations, names only: %d %s", st, b)
	}
	if st, _ := api(bob, "GET", "/v1/anthropic-organizations", ""); st != 403 {
		t.Errorf("Bob lists them: %d", st)
	}

	// The linked one gone: the list says so.
	_ = orgs.Delete(ctx, "acme", metav1.DeleteOptions{})
	_, b = api(alice, "GET", "/v1/organizations", "")
	if !strings.Contains(b, `"anthropic":{"name":"acme","state":"missing"}`) {
		t.Errorf("linked to one gone: %s", b)
	}
	if st, b := link(alice, "org-b", `{"name":null}`); st != 200 || !strings.Contains(b, `"anthropic":{"state":"none"}`) || stored() != "" {
		t.Errorf("unlinked: %d %s (stored %q)", st, b, stored())
	}
}
