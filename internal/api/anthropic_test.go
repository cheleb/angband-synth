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
	"k8s.io/apimachinery/pkg/types"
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
			{APIGroups: []string{"angband.io"}, Resources: []string{"anthropicorganizations", "googlecloudprojects"}, Verbs: []string{"get", "create", "delete"}},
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
	// The organization first (plans/granted-organizations.md): one Angband knows only, linked or not.
	if st, b := api(alice, "PUT", "/v1/users/"+bobID+"/organizations/org-z", ""); st != 409 || !strings.Contains(b, "isn't installed on org-z") {
		t.Errorf("granting an organization Angband doesn't know: %d %s", st, b)
	}
	if st, b := api(alice, "PUT", "/v1/users/"+bobID+"/organizations/Org-B", ""); st != 200 {
		t.Fatalf("granting org-b: %d %s", st, b)
	}
	grant := func() (int, string) {
		return api(alice, "PUT", "/v1/users/"+bobID+"/federated/org-b", `{"agents":true}`)
	}

	// Unlinked: the organization's access can't be granted there; taking it back always can.
	if st, b := grant(); st != 409 || !strings.Contains(b, "org-b is linked to no Anthropic organization") {
		t.Errorf("a grant on org-b unlinked: %d %s", st, b)
	}
	// A Google Cloud project alone is enough (plans/antigravity-harness.md, step 18d3), once it's accepted.
	google := func(v string) {
		must[*unstructured.Unstructured](t)(installs.Patch(ctx, "org-b", types.MergePatchType, []byte(`{"spec":{"google":`+v+`}}`), metav1.PatchOptions{}))
	}
	google(`"gcp"`)
	projects := dyn.Resource(v1alpha1.GoogleCloudProjectResource)
	gcp := must[*unstructured.Unstructured](t)(projects.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject", "metadata": map[string]any{"name": "gcp"},
		"spec": map[string]any{"projectId": "acme-gemini", "projectNumber": "100000000001", "pool": "angband", "provider": "cluster"}}}, metav1.CreateOptions{}))
	if st, b := grant(); st != 409 || !strings.Contains(b, "Google Cloud project gcp, which isn't ready") {
		t.Errorf("a grant on org-b, its Google Cloud project not checked: %d %s", st, b)
	}
	_ = unstructured.SetNestedSlice(gcp.Object, []any{map[string]any{"type": "Accepted", "status": "True", "reason": "Valid",
		"message": "ok", "observedGeneration": gcp.GetGeneration(), "lastTransitionTime": "2026-12-29T00:00:00Z"}}, "status", "conditions")
	must[*unstructured.Unstructured](t)(projects.UpdateStatus(ctx, gcp, metav1.UpdateOptions{}))
	if st, b := grant(); st != 200 {
		t.Errorf("a grant on org-b, linked to a Google Cloud project only: %d %s", st, b)
	}
	google("null")
	googleAdmin(t, api, alice, bob, dyn)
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
	if st != 200 || !strings.Contains(b, `{"linkedBy":["org-b"],"managed":false,"name":"acme","state":"ready"}`) || !strings.Contains(b, `"name":"fresh","state":"checking"`) ||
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

	// Step 17e (plans/catalog-free-organizations.md, decision 7): an admin adds one, with its IDs, written as the
	// API's; removes one of the API's that no organization links. The admission policy's part is T158's.
	add := func(tok, body string) (int, string) { return api(tok, "POST", "/v1/anthropic-organizations", body) }
	remove := func(tok, name string) (int, string) {
		return api(tok, "DELETE", "/v1/anthropic-organizations/"+name, "")
	}
	beta := `{"name":"beta","organizationId":"org-beta","federationRuleId":"fdrl_beta0000","workspaceId":"wrkspc_beta0000"}`
	for what, c := range map[string]struct {
		tok, body string
		st        int
		want      string
	}{
		"Bob, no admin":         {bob, beta, 403, "only an Angband admin"},
		"a name taken":          {alice, `{"name":"other","organizationId":"o","federationRuleId":"fdrl_other000"}`, 409, "knows an Anthropic organization other already"},
		"not a name":            {alice, `{"name":"Beta","organizationId":"o","federationRuleId":"fdrl_beta0000"}`, 400, "name"},
		"not a federation rule": {alice, `{"name":"beta","organizationId":"o","federationRuleId":"rule"}`, 400, "federationRuleId"},
		"not a workspace":       {alice, `{"name":"beta","organizationId":"o","federationRuleId":"fdrl_beta0000","workspaceId":"w"}`, 400, "workspaceId"},
	} {
		if st, b := add(c.tok, c.body); st != c.st || !strings.Contains(b, c.want) {
			t.Errorf("adding, %s: %d %s, want %d %q", what, st, b, c.st, c.want)
		}
	}
	if st, b := add(alice, beta); st != 201 || b != `{"linkedBy":[],"managed":true,"name":"beta","state":"checking"}`+"\n" {
		t.Fatalf("added: %d %q", st, b)
	}
	u := must[*unstructured.Unstructured](t)(orgs.Get(ctx, "beta", metav1.GetOptions{}))
	if id, _, _ := unstructured.NestedString(u.Object, "spec", "organizationId"); id != "org-beta" ||
		u.GetLabels()[createdByLabel] != "angband-api" || u.GetAnnotations()[onboardedByAnno] != aliceID {
		t.Errorf("the object written: %v", u.Object)
	}
	if _, found, _ := unstructured.NestedString(u.Object, "spec", "tokenUrl"); found {
		t.Errorf("an endpoint written: %v", u.Object)
	}
	_ = unstructured.SetNestedSlice(u.Object, []any{map[string]any{"type": "Accepted", "status": "True", "reason": "Valid",
		"message": "ok", "observedGeneration": u.GetGeneration(), "lastTransitionTime": "2026-12-23T00:00:00Z"}}, "status", "conditions")
	must[*unstructured.Unstructured](t)(orgs.UpdateStatus(ctx, u, metav1.UpdateOptions{}))
	if st, b := link(alice, "org-b", `{"name":"beta"}`); st != 200 {
		t.Fatalf("linked to beta: %d %s", st, b)
	}
	for what, c := range map[string]struct {
		tok, name string
		st        int
		want      string
	}{
		"Bob, no admin":     {bob, "beta", 403, "only an Angband admin"},
		"linked":            {alice, "beta", 409, "beta is linked by org-b: unlink it first"},
		"an operator's":     {alice, "other", 409, "other wasn't added here"},
		"one Angband lacks": {alice, "nope", 404, "no Anthropic organization nope"},
	} {
		if st, b := remove(c.tok, c.name); st != c.st || !strings.Contains(b, c.want) {
			t.Errorf("removing, %s: %d %s, want %d %q", what, st, b, c.st, c.want)
		}
	}
	if _, b := api(alice, "GET", "/v1/anthropic-organizations", ""); !strings.Contains(b, `{"linkedBy":["org-b"],"managed":true,"name":"beta","state":"ready"}`) {
		t.Errorf("listed: %s", b)
	}
	_, _ = link(alice, "org-b", `{"name":null}`)
	if st, b := remove(alice, "beta"); st != 204 {
		t.Fatalf("removed: %d %s", st, b)
	}
	if _, err := orgs.Get(ctx, "beta", metav1.GetOptions{}); err == nil {
		t.Error("beta still there")
	}
}

// Step 18e (plans/antigravity-harness.md): an admin adds Google Cloud projects and links organizations to them, as with
// Anthropic organizations. In: org-b, unlinked, and gcp, an operator's, accepted. The admission policy's part is T165's.
func googleAdmin(t *testing.T, api func(tok, method, path, body string) (int, string), alice, bob string, dyn dynamic.Interface) {
	t.Helper()
	ctx := context.Background()
	projects, installs := dyn.Resource(v1alpha1.GoogleCloudProjectResource), dyn.Resource(v1alpha1.GitHubInstallationResource)
	stored := func() string {
		g, _, _ := unstructured.NestedString(must[*unstructured.Unstructured](t)(installs.Get(ctx, "org-b", metav1.GetOptions{})).Object, "spec", "google")
		return g
	}
	beta := `{"name":"gcp-b","projectId":"beta-gemini","projectNumber":"100000000002","pool":"angband","provider":"cluster"}`
	const all, link = "/v1/google-cloud-projects", "/v1/organizations/org-b/google"
	try := func(what, tok, method, path, body string, want int, says string) {
		t.Helper()
		if st, b := api(tok, method, path, body); st != want || !strings.Contains(b, says) {
			t.Errorf("%s: %d %s, want %d %q", what, st, b, want, says)
		}
	}
	try("Bob lists them", bob, "GET", all, "", 403, "only an Angband admin")
	try("Bob adds one", bob, "POST", all, beta, 403, "only an Angband admin")
	try("a name taken", alice, "POST", all, strings.Replace(beta, "gcp-b", "gcp", 1), 409, "knows a Google Cloud project gcp already")
	try("not a name", alice, "POST", all, strings.Replace(beta, "gcp-b", "Gcp", 1), 400, "name")
	try("not a project", alice, "POST", all, strings.Replace(beta, "beta-gemini", "Beta", 1), 400, "projectId")
	try("not a number", alice, "POST", all, strings.Replace(beta, "100000000002", "one", 1), 400, "projectNumber")
	try("not a pool", alice, "POST", all, strings.Replace(beta, `"angband"`, `"a/b"`, 1), 400, "pool")
	try("not a provider", alice, "POST", all, strings.Replace(beta, `"cluster"`, `""`, 1), 400, "provider")
	try("added", alice, "POST", all, beta, 201, `{"linkedBy":[],"managed":true,"name":"gcp-b","state":"checking"}`)
	u := must[*unstructured.Unstructured](t)(projects.Get(ctx, "gcp-b", metav1.GetOptions{}))
	if n, _, _ := unstructured.NestedString(u.Object, "spec", "projectNumber"); n != "100000000002" ||
		u.GetLabels()[createdByLabel] != "angband-api" || u.GetAnnotations()[onboardedByAnno] != aliceID {
		t.Errorf("the project written: %v", u.Object)
	}

	try("Bob links", bob, "PUT", link, `{"name":"gcp"}`, 403, "only an Angband admin")
	try("to one not checked", alice, "PUT", link, `{"name":"gcp-b"}`, 409, "gcp-b isn't ready (checking)")
	try("to an unknown one", alice, "PUT", link, `{"name":"nope"}`, 409, "no Google Cloud project nope")
	try("not a project's name", alice, "PUT", link, `{"name":"G"}`, 400, "name")
	try("an unknown organization", alice, "PUT", "/v1/organizations/org-z/google", `{"name":"gcp"}`, 404, "doesn't know org-z")
	try("the catalog's own", alice, "PUT", "/v1/organizations/ORG/google", `{"name":"gcp"}`, 409, "the catalog's own installation")
	if stored() != "" {
		t.Fatalf("a refused link written: %q", stored())
	}
	_ = unstructured.SetNestedSlice(u.Object, []any{map[string]any{"type": "Accepted", "status": "True", "reason": "Valid",
		"message": "ok", "observedGeneration": u.GetGeneration(), "lastTransitionTime": "2026-12-30T00:00:00Z"}}, "status", "conditions")
	must[*unstructured.Unstructured](t)(projects.UpdateStatus(ctx, u, metav1.UpdateOptions{}))
	try("linked", alice, "PUT", link, `{"name":"gcp-b"}`, 200, `"google":{"name":"gcp-b","state":"ready"}`)
	if stored() != "gcp-b" {
		t.Errorf("stored: %q", stored())
	}
	try("the organizations", alice, "GET", "/v1/organizations", "", 200, `"google":{"name":"gcp-b","state":"ready"}`)
	try("the projects", alice, "GET", all, "", 200, `{"linkedBy":["org-b"],"managed":true,"name":"gcp-b","state":"ready"}`)
	if _, b := api(alice, "GET", all, ""); strings.Contains(b, "beta-gemini") || strings.Contains(b, "100000000002") {
		t.Errorf("their IDs are listed: %s", b)
	}
	try("removed while linked", alice, "DELETE", all+"/gcp-b", "", 409, "gcp-b is linked by org-b: unlink it first")
	try("unlinked", alice, "PUT", link, `{}`, 200, `"google":{"state":"none"}`)
	if stored() != "" {
		t.Errorf("unlinked, still stored: %q", stored())
	}
	try("Bob removes", bob, "DELETE", all+"/gcp-b", "", 403, "only an Angband admin")
	try("an operator's", alice, "DELETE", all+"/gcp", "", 409, "gcp wasn't added here")
	try("one Angband lacks", alice, "DELETE", all+"/nope", "", 404, "no Google Cloud project nope")
	try("removed", alice, "DELETE", all+"/gcp-b", "", 204, "")
}
