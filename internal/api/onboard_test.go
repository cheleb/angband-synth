package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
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
	"github.com/cheleb/angband-synth/internal/store"
)

// fakeKeys is the store's Transit engine: a new key only, and deleting one.
type fakeKeys struct {
	mu   sync.Mutex
	keys map[string][]byte
}

func (f *fakeKeys) ImportKey(_ context.Context, name string, p []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys[name] != nil {
		return "", store.ErrKeyExists
	}
	f.keys[name] = append([]byte(nil), p...)
	return "fp", nil
}

func (f *fakeKeys) DeleteKey(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys[name] == nil {
		return store.ErrNoKey
	}
	delete(f.keys, name)
	return nil
}

// manifestGitHub converts codes, each once: c-<owner> makes an App on <owner>.
func manifestGitHub(t *testing.T, pemKey string) *fakeGitHub {
	var mu sync.Mutex
	used := map[string]bool{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app-manifests/{code}/conversions", func(w http.ResponseWriter, r *http.Request) {
		code := r.PathValue("code")
		mu.Lock()
		defer mu.Unlock()
		owner, ok := strings.CutPrefix(code, "c-")
		if !ok || used[code] || r.Header.Get("Authorization") != "" {
			http.NotFound(w, r)
			return
		}
		used[code] = true
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 9, "slug": "angband-" + owner, "client_id": "Iv23." + owner,
			"client_secret": "never-kept", "webhook_secret": nil, "pem": pemKey, "html_url": "https://github.com/apps/angband-" + owner,
			"owner": map[string]any{"login": owner}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &fakeGitHub{Server: srv}
}

// Step 14e: an admin onboards an organization. Its App's key goes to the store at once, the object is the admin's
// write, and only what the API onboarded may it change or remove.
func TestOnboarding(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn)
	catalog := strings.Replace(testCatalog, `installationId: "1", privateKey: K, permissions: {contents: write`, `installationId: "1", owner: Org, privateKey: K, permissions: {contents: write`, 1)
	must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "catalog"},
		Data: map[string]string{"grants.yaml": catalog}}, metav1.CreateOptions{}))
	// Alice is an admin (the chart's angband-api-admins); Bob isn't.
	must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"angband.io"}, Resources: []string{"githubinstallations"}, Verbs: []string{"get", "create", "patch", "delete"}}}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRoleBinding](t)(kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		Subjects: []rbacv1.Subject{{Kind: "User", Name: "angband:user:" + aliceID, APIGroup: rbacv1.GroupName}},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "admins"}}, metav1.CreateOptions{}))
	installs := dyn.Resource(v1alpha1.GitHubInstallationResource)
	must[*unstructured.Unstructured](t)(installs.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation", "metadata": map[string]any{"name": "org-b"},
		"spec": map[string]any{"owner": "org-b", "clientId": "Iv1.b", "installationId": "7", "signer": map[string]any{"transit": map[string]any{"key": "k"}}},
	}}, metav1.CreateOptions{}))

	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
	gh := manifestGitHub(t, pemKey)
	s, hs := testServer(t, gh, admin)
	s.Own, s.OwnDyn = kc, dyn
	s.Catalog = &Catalog{Namespace: "default", Name: "catalog"}
	keys := &fakeKeys{keys: map[string][]byte{"github-app-test_org-e": []byte("someone's")}}
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	type res struct {
		st   int
		body []byte
	}
	api := func(tok, method, path, body string) res {
		st, _, b := do(t, hs, call{method: method, path: path, token: tok, body: body})
		return res{st, b}
	}
	detail := func(r res) string {
		var p gen.Problem
		_ = json.Unmarshal(r.body, &p)
		if p.Detail == nil {
			return string(p.Code)
		}
		return string(p.Code) + ": " + *p.Detail
	}
	start := func(owner string) gen.OrganizationManifest {
		t.Helper()
		r := api(alice, "POST", "/v1/organizations", `{"owner":"`+owner+`","redirectUrl":"http://127.0.0.1:5555/cb","setupUrl":"https://web.example/organizations/setup"}`)
		if r.st != 200 {
			t.Fatalf("start %s: %d %s", owner, r.st, detail(r))
		}
		var m gen.OrganizationManifest
		_ = json.Unmarshal(r.body, &m)
		return m
	}

	// Off, every call says so, to anyone: not a 403 an admin would read as about them.
	for _, c := range [][3]string{{"POST", "/v1/organizations", `{"owner":"org-c","redirectUrl":"http://127.0.0.1:5555/cb"}`},
		{"GET", "/v1/organizations", ""}, {"DELETE", "/v1/organizations/org-b", ""}, {"DELETE", "/v1/organizations/org-b/key", ""}} {
		for _, who := range []string{alice, bob} {
			if r := api(who, c[0], c[1], c[2]); r.st != 501 || !strings.Contains(detail(r), "api.organizations.enabled") {
				t.Errorf("off, %s %s: %d %s, want 501", c[0], c[1], r.st, detail(r))
			}
		}
	}
	s.Onboarding = &Onboarding{KeyPrefix: "github-app-test_", Keys: keys, Homepage: "https://web.example"}

	for what, c := range map[string]struct {
		tok, body string
		st        int
		want      string
	}{
		"Bob, no admin":        {bob, `{"owner":"org-c","redirectUrl":"https://web.example/cb"}`, 403, "only an Angband admin"},
		"the catalog's own":    {alice, `{"owner":"ORG","redirectUrl":"https://web.example/cb"}`, 409, "the catalog's own installation"},
		"one known already":    {alice, `{"owner":"org-b","redirectUrl":"https://web.example/cb"}`, 409, "knows org-b already"},
		"plain http elsewhere": {alice, `{"owner":"org-c","redirectUrl":"http://web.example/cb"}`, 400, "redirectUrl"},
		"a bad login":          {alice, `{"owner":"org_c","redirectUrl":"https://web.example/cb"}`, 400, "owner"},
	} {
		if r := api(c.tok, "POST", "/v1/organizations", c.body); r.st != c.st || !strings.Contains(detail(r), c.want) {
			t.Errorf("%s: %d %s, want %d %q", what, r.st, detail(r), c.st, c.want)
		}
	}

	m := start("org-c")
	var manifest map[string]any
	if err := json.Unmarshal([]byte(m.Manifest), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest["name"] != "angband-org-c" || manifest["redirect_url"] != "http://127.0.0.1:5555/cb" || manifest["setup_url"] != "https://web.example/organizations/setup" ||
		manifest["url"] != "https://web.example" || manifest["public"] != false || manifest["hook_attributes"].(map[string]any)["active"] != false {
		t.Errorf("the manifest: %s", m.Manifest)
	}
	if p := manifest["default_permissions"].(map[string]any); len(p) != 4 || p["contents"] != "write" || p["workflows"] != nil {
		t.Errorf("the App's permissions: %v", p)
	}
	if u, _ := url.Parse(m.FormUrl); u == nil || u.Path != "/organizations/org-c/settings/apps/new" || u.Query().Get("state") != m.State {
		t.Errorf("the form's URL: %s", m.FormUrl)
	}

	// A forged state: one character of its signature changed.
	sig := strings.LastIndexByte(m.State, '.') + 10
	forged := m.State[:sig] + map[bool]string{true: "B", false: "A"}[m.State[sig] == 'A'] + m.State[sig+1:]
	finish := func(tok, owner, code, state string) res {
		return api(tok, "POST", "/v1/organizations/"+owner+"/app", `{"code":"`+code+`","state":"`+state+`"}`)
	}
	for what, c := range map[string]struct {
		tok, owner, code, state string
		st                      int
		want                    string
	}{
		"Bob":                        {bob, "org-c", "c-org-c", m.State, 403, "only an Angband admin"},
		"a forged state":             {alice, "org-c", "c-org-c", forged, 400, "login_expired"},
		"another owner's state":      {alice, "org-d", "c-org-d", m.State, 400, "login_expired"},
		"an access token":            {alice, "org-c", "c-org-c", alice, 400, "login_expired"},
		"the App on someone":         {alice, "org-c", "c-someone", m.State, 409, "created the App on someone, not org-c"},
		"a code GitHub doesn't know": {alice, "org-c", "nope", m.State, 400, "GitHub refused the code"},
	} {
		if r := finish(c.tok, c.owner, c.code, c.state); r.st != c.st || !strings.Contains(detail(r), c.want) {
			t.Errorf("%s: %d %s, want %d %q", what, r.st, detail(r), c.st, c.want)
		}
	}

	r := finish(alice, "org-c", "c-org-c", m.State)
	var org gen.Organization
	_ = json.Unmarshal(r.body, &org)
	if r.st != 201 || org.Owner != "org-c" || !org.Managed || org.State != gen.OrganizationStateInstalling || org.InstallUrl == nil ||
		*org.InstallUrl != "https://github.com/apps/angband-org-c/installations/new" || *org.App != "Iv23.org-c" {
		t.Fatalf("the App kept: %d %s", r.st, r.body)
	}
	if string(keys.keys["github-app-test_org-c"]) != pemKey {
		t.Error("the key isn't in the store")
	}
	o := must[*unstructured.Unstructured](t)(installs.Get(ctx, "org-c", metav1.GetOptions{}))
	if o.GetLabels()[createdByLabel] != "angband-api" || o.GetAnnotations()[onboardedByAnno] != aliceID ||
		o.Object["spec"].(map[string]any)["signer"].(map[string]any)["transit"].(map[string]any)["key"] != "github-app-test_org-c" ||
		strings.Contains(string(must[[]byte](t)(json.Marshal(o.Object))), "never-kept") {
		t.Errorf("the object: %v", o.Object)
	}
	if r := finish(alice, "org-c", "c-org-c", m.State); r.st != 409 {
		t.Errorf("the same state again: %d %s, want 409", r.st, detail(r))
	}

	if r := api(alice, "PUT", "/v1/organizations/ORG-C/installation", `{"installationId":"123"}`); r.st != 200 || !strings.Contains(string(r.body), `"state":"checking"`) {
		t.Errorf("its installation: %d %s", r.st, r.body)
	}
	if id, _, _ := unstructured.NestedString(must[*unstructured.Unstructured](t)(installs.Get(ctx, "org-c", metav1.GetOptions{})).Object, "spec", "installationId"); id != "123" {
		t.Errorf("installationId %q, want 123", id)
	}
	r = api(alice, "GET", "/v1/organizations", "")
	var list gen.OrganizationList
	_ = json.Unmarshal(r.body, &list)
	if r.st != 200 || len(list.Organizations) != 3 || list.Organizations[0].Owner != "org" || list.Organizations[0].State != gen.OrganizationStateReady ||
		list.Organizations[1].Owner != "org-b" || list.Organizations[1].Managed || list.Organizations[2].Owner != "org-c" || !list.Organizations[2].Managed {
		t.Errorf("the list: %d %s", r.st, r.body)
	}
	if r := api(bob, "GET", "/v1/organizations", ""); r.st != 403 {
		t.Errorf("Bob lists: %d", r.st)
	}

	// An operator's, by hand: not the API's to change.
	if r := api(alice, "PUT", "/v1/organizations/org-b/installation", `{"installationId":"9"}`); r.st != 409 {
		t.Errorf("org-b's installation: %d %s, want 409", r.st, detail(r))
	}
	if r := api(alice, "DELETE", "/v1/organizations/org-b", ""); r.st != 409 {
		t.Errorf("removing org-b: %d %s, want 409", r.st, detail(r))
	}
	if r := api(bob, "DELETE", "/v1/organizations/org-c", ""); r.st != 403 {
		t.Errorf("Bob removes: %d", r.st)
	}
	if r := api(alice, "DELETE", "/v1/organizations/org-c/key", ""); r.st != 409 || keys.keys["github-app-test_org-c"] == nil {
		t.Errorf("the key of an organization still here: %d %s, want 409 and the key kept", r.st, detail(r))
	}
	if r := api(alice, "DELETE", "/v1/organizations/org-c", ""); r.st != 204 {
		t.Errorf("removing org-c: %d %s", r.st, detail(r))
	}
	if r := api(alice, "DELETE", "/v1/organizations/org-c", ""); r.st != 404 {
		t.Errorf("removing it again: %d", r.st)
	}
	// Its key stays until an admin deletes it, once; the others' stay.
	if keys.keys["github-app-test_org-c"] == nil {
		t.Error("org-c's key went with the organization")
	}
	if r := api(bob, "DELETE", "/v1/organizations/org-c/key", ""); r.st != 403 || keys.keys["github-app-test_org-c"] == nil {
		t.Errorf("Bob deletes the key: %d, want 403", r.st)
	}
	if r := api(alice, "DELETE", "/v1/organizations/ORG-C/key", ""); r.st != 204 || keys.keys["github-app-test_org-c"] != nil || keys.keys["github-app-test_org-e"] == nil {
		t.Errorf("Alice deletes org-c's key: %d %s", r.st, detail(r))
	}
	for path, want := range map[string]int{"org-c": 404, "org-b": 409, "..%2Fx": 400, "-x": 400} {
		if r := api(alice, "DELETE", "/v1/organizations/"+path+"/key", ""); r.st != want {
			t.Errorf("the key of %s: %d %s, want %d", path, r.st, detail(r), want)
		}
	}
	// Onboarding it again stops at the key, and leaves nothing behind.
	m = start("org-c")
	if r := finish(alice, "org-c", "c-org-c", m.State); r.st != 400 {
		t.Errorf("a used code: %d %s, want 400", r.st, detail(r))
	}
	m = start("org-e")
	if r := finish(alice, "org-e", "c-org-e", m.State); r.st != 409 || !strings.Contains(detail(r), "github-app-test_org-e") {
		t.Errorf("a key of that name: %d %s, want 409", r.st, detail(r))
	}
	if _, err := installs.Get(ctx, "org-e", metav1.GetOptions{}); err == nil {
		t.Error("org-e's object stayed without its key")
	}
	if string(keys.keys["github-app-test_org-e"]) != "someone's" {
		t.Error("the key in the store was replaced")
	}
}
