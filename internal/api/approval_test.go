package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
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

// An admin accepts Bob to onboard an organization (plans/organization-requests.md, step B): Bob, who has no right on
// these objects, makes its App and installs it, in time; nobody else does, and he does nothing else.
func TestApproval(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn)
	must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "catalog"},
		Data: map[string]string{"grants.yaml": testCatalog}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"angband.io"}, Resources: []string{"githubinstallations", "users"}, Verbs: []string{"get", "create", "patch", "delete"}}}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRoleBinding](t)(kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		Subjects: []rbacv1.Subject{{Kind: "User", Name: "angband:user:" + aliceID, APIGroup: rbacv1.GroupName}},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "admins"}}, metav1.CreateOptions{}))
	users, installs := dyn.Resource(v1alpha1.UserResource), dyn.Resource(v1alpha1.GitHubInstallationResource)
	for id, u := range map[string]struct {
		handle string
		number int64
	}{aliceID: {"alice", 1001}, bobID: {"bob", 1002}} {
		if _, err := users.Get(ctx, id, metav1.GetOptions{}); err != nil {
			must[*unstructured.Unstructured](t)(users.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "angband.io/v1alpha1", "kind": "User", "metadata": map[string]any{"name": id},
				"spec": map[string]any{"githubId": u.number, "github": u.handle, "state": "active"}}}, metav1.CreateOptions{}))
		}
		o := must[*unstructured.Unstructured](t)(users.Get(ctx, id, metav1.GetOptions{})) // their space is made (angband-users)
		_ = unstructured.SetNestedField(o.Object, "angband-u-"+id, "status", "namespace")
		must[*unstructured.Unstructured](t)(users.UpdateStatus(ctx, o, metav1.UpdateOptions{}))
	}

	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
	s, hs := testServer(t, manifestGitHub(t, pemKey), admin)
	s.Own, s.OwnDyn = kc, dyn
	s.Catalog = &Catalog{Namespace: "default", Name: "catalog"}
	keys := &fakeKeys{keys: map[string][]byte{}}
	s.Onboarding = &Onboarding{KeyPrefix: "github-app-test_", Keys: keys, Homepage: "https://web.example"}
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	// A call's status, its organization, and its problem.
	api := func(tok, method, path, body string) (int, gen.Organization, string) {
		t.Helper()
		st, _, b := do(t, hs, call{method: method, path: path, token: tok, body: body})
		var o gen.Organization
		var p gen.Problem
		_ = json.Unmarshal(b, &o)
		_ = json.Unmarshal(b, &p)
		return st, o, string(p.Code) + ": " + deref(p.Detail)
	}
	approve := func(tok, owner, user string) (int, gen.Organization, string) {
		t.Helper()
		return api(tok, "PUT", "/v1/organizations/"+owner+"/approval", `{"user":"`+user+`"}`)
	}
	start := func(tok, owner string) (int, gen.OrganizationManifest, string) {
		t.Helper()
		st, _, b := do(t, hs, call{method: "POST", path: "/v1/organizations", token: tok,
			body: `{"owner":"` + owner + `","redirectUrl":"https://web.example/cb"}`})
		var m gen.OrganizationManifest
		_ = json.Unmarshal(b, &m)
		return st, m, string(b)
	}
	finish := func(tok, owner, code, state string) (int, gen.Organization, string) {
		t.Helper()
		return api(tok, "POST", "/v1/organizations/"+owner+"/app", `{"code":"`+code+`","state":"`+state+`"}`)
	}
	granted := func() string {
		t.Helper()
		l, _, _ := unstructured.NestedStringSlice(must[*unstructured.Unstructured](t)(users.Get(ctx, bobID, metav1.GetOptions{})).Object, "spec", "organizations")
		return strings.Join(l, ",")
	}
	mine := func(tok string) []gen.Organization {
		t.Helper()
		_, _, b := do(t, hs, call{method: "GET", path: "/v1/me/onboardings", token: tok})
		var l gen.OrganizationList
		if err := json.Unmarshal(b, &l); err != nil {
			t.Fatal(err)
		}
		return l.Organizations
	}

	if st, _, _ := start(bob, "Org-F"); st != 403 {
		t.Errorf("Bob, not accepted: %d, want 403", st)
	}
	if st, _, why := approve(bob, "Org-F", bobID); st != 403 {
		t.Errorf("Bob accepts himself: %d %s, want 403", st, why)
	}
	if st, _, why := approve(alice, "Org-F", "d0000000-0000-4000-8000-00000000000d"); st != 409 || !strings.Contains(why, "isn't an active user") {
		t.Errorf("no such user: %d %s, want 409", st, why)
	}
	before := granted()
	st, o, why := approve(alice, "Org-F", bobID)
	if st != 200 || o.Owner != "Org-F" || o.State != gen.OrganizationStateApproved || o.Onboarder == nil || o.Onboarder.String() != bobID ||
		o.ExpiresAt == nil || time.Until(*o.ExpiresAt) > time.Hour || time.Until(*o.ExpiresAt) < 50*time.Minute || o.App != nil {
		t.Fatalf("Alice accepts Bob: %d %+v %s", st, o, why)
	}
	if got := granted(); !strings.Contains(got, "org-f") {
		t.Errorf("Bob is granted %q: want org-f too", got)
	}
	if st, _, why := approve(alice, "org-f", bobID); st != 200 {
		t.Errorf("again: %d %s, want 200", st, why)
	}
	if st, _, why := approve(alice, "org-f", aliceID); st != 409 || !strings.Contains(why, "someone else") {
		t.Errorf("someone else meanwhile: %d %s, want 409", st, why)
	}
	if l := mine(bob); len(l) != 1 || l[0].Owner != "Org-F" || l[0].State != gen.OrganizationStateApproved || l[0].Anthropic != nil {
		t.Errorf("Bob's onboardings: %+v", l)
	}
	if l := mine(alice); len(l) != 0 {
		t.Errorf("Alice's onboardings: %+v, want none", l)
	}
	if st, _, _ := start(alice, "org-f"); st != 409 {
		t.Errorf("Alice onboards it over Bob: %d, want 409", st)
	}
	if st, _, _ := api(bob, "PUT", "/v1/organizations/org-f/installation", `{"installationId":"9"}`); st != 409 {
		t.Errorf("installed without its App: %d, want 409", st)
	}

	st, m, body := start(bob, "org-f")
	if st != 200 || m.State == "" {
		t.Fatalf("Bob starts: %d %s", st, body)
	}
	if st, _, why := finish(alice, "org-f", "c-org-f", m.State); st == 201 {
		t.Errorf("Alice with Bob's code: %d %s", st, why)
	}
	if st, _, why := finish(bob, "org-f", "c-someone", m.State); st != 409 || !strings.Contains(why, "created the App on someone") {
		t.Errorf("the App on another account: %d %s, want 409", st, why)
	}
	if st, _, why := finish(bob, "org-g", "c-org-g", m.State); st != 403 {
		t.Errorf("another organization, with org-f's state: %d %s, want 403", st, why)
	}
	st, o, why = finish(bob, "org-f", "c-org-f", m.State)
	if st != 201 || o.State != gen.OrganizationStateInstalling || o.InstallUrl == nil || deref(o.App) != "Iv23.org-f" || o.ExpiresAt != nil {
		t.Fatalf("Bob's App: %d %+v %s", st, o, why)
	}
	if string(keys.keys["github-app-test_org-f"]) != pemKey {
		t.Error("the key isn't in the store")
	}
	if st, _, why := finish(bob, "org-f", "c-org-f", m.State); st != 409 {
		t.Errorf("a second App: %d %s, want 409", st, why)
	}
	for what, c := range map[string]struct {
		id   string
		want int
	}{"installed": {"123", 200}, "the same page again": {"123", 200}} {
		if st, _, why := api(bob, "PUT", "/v1/organizations/org-f/installation", `{"installationId":"`+c.id+`"}`); st != c.want {
			t.Errorf("%s: %d %s, want %d", what, st, why, c.want)
		}
	}
	if st, _, why := api(bob, "PUT", "/v1/organizations/org-f/installation", `{"installationId":"456"}`); st != 403 {
		t.Errorf("another installation: %d %s, want 403: an admin's", st, why)
	}
	u := must[*unstructured.Unstructured](t)(installs.Get(ctx, "org-f", metav1.GetOptions{}))
	id, _, _ := unstructured.NestedString(u.Object, "spec", "installationId")
	if id != "123" || u.GetAnnotations()[approvedByAnno] != aliceID || u.GetAnnotations()[onboardedByAnno] != bobID {
		t.Errorf("the object: %v", u.Object)
	}
	if st, _, _ := api(bob, "DELETE", "/v1/organizations/org-f", ""); st != 403 {
		t.Errorf("Bob removes it: %d, want 403", st)
	}

	// Withdrawn: the object and the grant go, and the App can't be made any more.
	if st, _, why := approve(alice, "org-h", bobID); st != 200 {
		t.Fatalf("org-h: %d %s", st, why)
	}
	_, m, _ = start(bob, "org-h")
	if st, _, why := api(alice, "DELETE", "/v1/organizations/org-h", ""); st != 204 {
		t.Errorf("withdrawing: %d %s", st, why)
	}
	if got := granted(); strings.Contains(got, "org-h") || !strings.Contains(got, "org-f") {
		t.Errorf("after the withdrawal, Bob is granted %q", got)
	}
	if st, _, why := finish(bob, "org-h", "c-org-h", m.State); st != 403 || keys.keys["github-app-test_org-h"] != nil {
		t.Errorf("after the withdrawal: %d %s, want 403 and no key", st, why)
	}

	// Over: nothing is made any more, until an admin accepts again, someone else if they like.
	if st, _, why := approve(alice, "org-i", bobID); st != 200 {
		t.Fatalf("org-i: %d %s", st, why)
	}
	_, m, _ = start(bob, "org-i")
	ttl := approvalTTL
	approvalTTL = 0
	t.Cleanup(func() { approvalTTL = ttl })
	if st, _, _ := start(bob, "org-i"); st != 409 {
		t.Errorf("starting too late: %d, want 409", st)
	}
	if st, _, why := finish(bob, "org-i", "c-org-i", m.State); st != 409 || !strings.Contains(why, "is over") || keys.keys["github-app-test_org-i"] != nil {
		t.Errorf("finishing too late: %d %s, want 409 and no key", st, why)
	}
	if l := mine(bob); len(l) != 2 || l[1].State != gen.OrganizationStateExpired {
		t.Errorf("Bob's onboardings, too late: %+v", l)
	}
	if st, _, why := approve(alice, "org-i", aliceID); st != 200 {
		t.Errorf("accepting someone else after: %d %s", st, why)
	}
	if got := granted(); strings.Contains(got, "org-i") {
		t.Errorf("Bob is still granted org-i: %q (before: %q)", got, before)
	}
	approvalTTL = ttl
	if st, _, body := start(alice, "org-i"); st != 200 {
		t.Errorf("Alice, accepted: %d %s", st, body)
	}
}

// Whether someone owns an organization on GitHub: asked with read:org, as themselves, for one Angband doesn't know.
func TestOwnership(t *testing.T) {
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, context.Background(), kc, dyn)
	s, hs := testServer(t, newFakeGitHub(t), admin)
	s.Own, s.OwnDyn = kc, dyn
	s.Onboarding = &Onboarding{KeyPrefix: "github-app-test_", Keys: &fakeKeys{keys: map[string][]byte{}}, Homepage: "https://web.example"}
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	begin := func(tok, owner string) (int, []byte) {
		st, _, b := do(t, hs, call{method: "POST", path: "/v1/organizations/" + owner + "/ownership", token: tok,
			body: `{"state":"` + strings.Repeat("s", 32) + `","codeChallenge":"` + strings.Repeat("c", 43) + `"}`})
		return st, b
	}
	if st, _ := begin(alice, "org-f"); st != 501 {
		t.Errorf("without a browser's login: %d, want 501", st)
	}
	enableWeb(t, s, func() (string, error) { return webSecret, nil })
	if st, _ := begin("", "org-f"); st != 401 {
		t.Errorf("without a token: %d, want 401", st)
	}
	if st, b := begin(alice, "org-f"); st != 200 || !strings.Contains(string(b), "scope=read%3Aorg") {
		t.Errorf("where to: %d %s", st, b)
	}
	answer := func(tok, owner, code string) (int, gen.Ownership, string) {
		st, _, b := do(t, hs, call{method: "POST", path: "/v1/organizations/" + owner + "/ownership/answer", token: tok,
			body: `{"code":"` + code + `","codeVerifier":"` + webVerifier + `"}`})
		var o gen.Ownership
		_ = json.Unmarshal(b, &o)
		return st, o, string(b)
	}
	for owner, want := range map[string]gen.OwnershipRole{"org-f": gen.OwnershipRoleOwner, "org-member": gen.OwnershipRoleNotOwner,
		"org-invited": gen.OwnershipRoleNotOwner, "org-none": gen.OwnershipRoleNotOwner, "org-closed": gen.OwnershipRoleUnknown} {
		if st, o, b := answer(alice, owner, "c-alice"); st != 200 || o.Role != want {
			t.Errorf("%s: %d %s, want %s", owner, st, b, want)
		}
	}
	if st, o, _ := answer(alice, "org-f", "c-alice"); st != 200 || o.Owner != "Org-F" {
		t.Errorf("as GitHub spells it: %q", o.Owner)
	}
	if st, _, b := answer(alice, "org-limited", "c-alice"); st != 503 {
		t.Errorf("GitHub's rate limit is no answer: %d %s, want 503", st, b)
	}
	if st, _, b := answer(bob, "org-f", "c-alice"); st != 403 || !strings.Contains(b, "sign in to GitHub as bob") {
		t.Errorf("Alice's account for Bob: %d %s, want 403", st, b)
	}
	if st, _, b := answer(alice, "org-f", "c-other"); st != 400 {
		t.Errorf("a code GitHub doesn't know: %d %s, want 400", st, b)
	}
}

// memberships is GitHub's GET /user/memberships/orgs/{org} for the tests, for any token.
func memberships(w http.ResponseWriter, r *http.Request) {
	org, role, state := r.PathValue("org"), "admin", "active"
	switch org {
	case "org-none":
		http.NotFound(w, r)
		return
	case "org-limited":
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
		return
	case "org-closed":
		w.WriteHeader(http.StatusForbidden)
		return
	case "org-member":
		role = "member"
	case "org-invited":
		state = "pending"
	case "org-f":
		org = "Org-F"
	}
	_, _ = io.WriteString(w, `{"state":"`+state+`","role":"`+role+`","organization":{"login":"`+org+`"}}`)
}
