package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// An admin grants a user the organization's Claude access per GitHub organization (step 15a of
// plans/several-organizations.md): for agents, runs or both, and takes it back. The admission policy's part (who may)
// is the e2e suite's (T149): envtest has RBAC, not the chart's policies.
func TestSetFederated(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn)
	must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"angband.io"}, Resources: []string{"users"}, Verbs: []string{"get", "list", "create", "patch", "delete"}}}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRoleBinding](t)(kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "admins"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: v1alpha1.UserIdentity(aliceID)}}}, metav1.CreateOptions{}))
	users := dyn.Resource(v1alpha1.UserResource)
	const doraID, penID = "d0a00000-0000-4000-8000-000000000004", "9e900000-0000-4000-8000-000000000005"
	for _, u := range []struct {
		id, gh string
		n      int64
		state  string
	}{{aliceID, "alice", 1001, "active"}, {doraID, "dora", 1004, "active"}, {penID, "pen", 1005, "pending"}} {
		must[*unstructured.Unstructured](t)(users.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "angband.io/v1alpha1", "kind": "User", "metadata": map[string]any{"name": u.id},
			"spec": map[string]any{"githubId": u.n, "github": u.gh, "state": u.state}}}, metav1.CreateOptions{}))
	}

	// Alice's namespace is made (angband-users' status): what the API reads back after she grants herself.
	a := must[*unstructured.Unstructured](t)(users.Get(ctx, aliceID, metav1.GetOptions{}))
	_ = unstructured.SetNestedField(a.Object, v1alpha1.UserNamespace(aliceID), "status", "namespace")
	must[*unstructured.Unstructured](t)(users.UpdateStatus(ctx, a, metav1.UpdateOptions{}))

	s, hs := testServer(t, newFakeGitHub(t), admin)
	s.Own, s.OwnDyn = kc, dyn
	s.Users.Set(userdir.User{ID: doraID, GitHub: "dora", GitHubID: 1004, State: v1alpha1.UserActive, Preparing: true})
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	dora, _ := s.Tokens.Issue(doraID, time.Hour)
	set := func(token, user, owner, body string) (int, gen.User, []byte) {
		t.Helper()
		st, _, b := do(t, hs, call{method: "PUT", path: "/v1/users/" + user + "/federated/" + owner, token: token, body: body})
		var u gen.User
		if st == 200 {
			if err := json.Unmarshal(b, &u); err != nil {
				t.Fatalf("%s: %v", b, err)
			}
		}
		return st, u, b
	}
	stored := func(id string) map[string]any {
		t.Helper()
		o := must[*unstructured.Unstructured](t)(users.Get(ctx, id, metav1.GetOptions{}))
		m, _, _ := unstructured.NestedMap(o.Object, "spec", "federated")
		return m
	}

	// Only on an organization they are granted (plans/granted-organizations.md).
	if st, _, b := set(alice, doraID, "AngbandSpikeOrg", `{"agents":true}`); st != 409 || !strings.Contains(string(b), "dora isn't granted AngbandSpikeOrg") {
		t.Errorf("before the organization: %d %s", st, b)
	}
	for _, g := range [][2]string{{doraID, "AngbandSpikeOrg"}, {doraID, "other-org"}, {aliceID, "angbandspikeorg"}} {
		if st, _, b := do(t, hs, call{method: "PUT", path: "/v1/users/" + g[0] + "/organizations/" + g[1], token: alice}); st != 200 {
			t.Fatalf("granting %v: %d %s", g, st, b)
		}
	}
	// Not an admin: Kubernetes says no.
	st, _, b := set(bob, doraID, "AngbandSpikeOrg", `{"agents":true,"runs":false}`)
	if st != 403 {
		t.Errorf("Bob: %d %s", st, b)
	}
	// Agents only, the organization lower-cased.
	st, u, b := set(alice, doraID, "AngbandSpikeOrg", `{"agents":true,"runs":false}`)
	if want := []gen.FederatedGrant{{Owner: "angbandspikeorg", Agents: true}}; st != 200 || len(u.Federated) != 1 || u.Federated[0] != want[0] {
		t.Fatalf("agents only: %d %s", st, b)
	}
	if m := stored(doraID); len(m) != 1 || m["angbandspikeorg"].(map[string]any)["agents"] != true {
		t.Errorf("stored: %v", m)
	}
	// A second organization, both; then the first changed to runs only.
	set(alice, doraID, "other-org", `{"agents":true,"runs":true}`)
	st, u, b = set(alice, doraID, "angbandspikeorg", `{"agents":false,"runs":true}`)
	if want := []gen.FederatedGrant{{Owner: "angbandspikeorg", Runs: true}, {Owner: "other-org", Agents: true, Runs: true}}; st != 200 ||
		len(u.Federated) != 2 || u.Federated[0] != want[0] || u.Federated[1] != want[1] {
		t.Errorf("two organizations: %d %s", st, b)
	}
	// They see theirs.
	st, _, b = do(t, hs, call{method: "GET", path: "/v1/me", token: dora})
	var me gen.Me
	if err := json.Unmarshal(b, &me); st != 200 || err != nil || len(me.Federated) != 2 {
		t.Errorf("their /me: %d %s", st, b)
	}
	// Neither: taken back.
	st, u, b = set(alice, doraID, "other-org", `{"agents":false,"runs":false}`)
	if m := stored(doraID); st != 200 || len(u.Federated) != 1 || len(m) != 1 || m["other-org"] != nil {
		t.Errorf("taken back: %d %s, stored %v", st, b, m)
	}
	// One left out is false: a PUT replaces.
	if st, u, b := set(alice, doraID, "angbandspikeorg", `{"agents":true}`); st != 200 || len(u.Federated) != 1 || u.Federated[0].Runs || !u.Federated[0].Agents {
		t.Errorf("runs left out: %d %s", st, b)
	}
	// An admin may grant themselves (the policy agrees: only their state is out of their reach).
	if st, _, b := set(alice, aliceID, "angbandspikeorg", `{"agents":true,"runs":true}`); st != 200 {
		t.Errorf("themselves: %d %s", st, b)
	}
	// Refused: a pending user, an owner that isn't a login, a body without both, no such user.
	for name, c := range map[string]struct {
		user, owner, body string
		want              int
	}{
		"pending":      {penID, "angbandspikeorg", `{"agents":true,"runs":false}`, 409},
		"bad owner":    {doraID, "not_a_login", `{"agents":true,"runs":false}`, 400},
		"unknown user": {"f0000000-0000-4000-8000-00000000000f", "angbandspikeorg", `{"agents":true,"runs":false}`, 404},
	} {
		if st, _, b := set(alice, c.user, c.owner, c.body); st != c.want {
			t.Errorf("%s: %d %s, want %d", name, st, b, c.want)
		}
	}
	// The organizations: granted twice, once; anyone else is refused; what isn't a login, or a pending user, too.
	org := func(token, method, user, owner string) (int, gen.User, string) {
		t.Helper()
		st, _, b := do(t, hs, call{method: method, path: "/v1/users/" + user + "/organizations/" + owner, token: token})
		var u gen.User
		if st == 200 {
			if err := json.Unmarshal(b, &u); err != nil {
				t.Fatalf("%s: %v", b, err)
			}
		}
		return st, u, string(b)
	}
	if st, u, b := org(alice, "PUT", doraID, "ANGBANDSPIKEORG"); st != 200 || !slices.Equal(u.Organizations, []string{"angbandspikeorg", "other-org"}) {
		t.Errorf("granted again: %d %s", st, b)
	}
	for _, m := range []string{"PUT", "DELETE"} {
		if st, _, b := org(bob, m, doraID, "third-org"); st != 403 {
			t.Errorf("Bob, %s: %d %s", m, st, b)
		}
		if st, _, b := org(alice, m, doraID, "not_a_login"); st != 400 {
			t.Errorf("not a login, %s: %d %s", m, st, b)
		}
		if st, _, b := org(alice, m, "f0000000-0000-4000-8000-00000000000f", "third-org"); st != 404 {
			t.Errorf("no such user, %s: %d %s", m, st, b)
		}
	}
	if st, _, b := org(alice, "PUT", penID, "third-org"); st != 409 {
		t.Errorf("a pending user: %d %s", st, b)
	}
	st, _, b = do(t, hs, call{method: "GET", path: "/v1/me", token: dora})
	me = gen.Me{}
	if err := json.Unmarshal(b, &me); st != 200 || err != nil || len(me.Organizations) != 2 {
		t.Errorf("their /me: %d %s", st, b)
	}
	// Taken back, the organization's Claude access there goes with it, and only there.
	set(alice, doraID, "other-org", `{"agents":true}`)
	if st, u, b := org(alice, "DELETE", doraID, "AngbandSpikeOrg"); st != 200 || !slices.Equal(u.Organizations, []string{"other-org"}) ||
		len(u.Federated) != 1 || u.Federated[0].Owner != "other-org" {
		t.Errorf("taken back: %d %s", st, b)
	}
	if st, u, b := org(alice, "DELETE", doraID, "other-org"); st != 200 || len(u.Organizations) != 0 || len(u.Federated) != 0 {
		t.Errorf("the last one: %d %s", st, b)
	}
	if st, _, b := org(alice, "DELETE", doraID, "other-org"); st != 200 {
		t.Errorf("taken back twice: %d %s", st, b)
	}
	// A write between the read and the write: angband-users' status (after every change), or another admin's grant.
	// Read and decided again: neither fails the change, and neither is lost.
	meanwhile := map[string]func(int){
		"a status": func(n int) {
			o := must[*unstructured.Unstructured](t)(users.Get(ctx, doraID, metav1.GetOptions{}))
			_ = unstructured.SetNestedField(o.Object, int64(1000+n), "status", "observedGeneration")
			must[*unstructured.Unstructured](t)(users.UpdateStatus(ctx, o, metav1.UpdateOptions{}))
		},
		"another admin": func(int) {
			if st, _, b := org(alice, "PUT", doraID, "other-org"); st != 200 {
				t.Errorf("the other admin's: %d %s", st, b)
			}
		},
	}
	add := func(x *v1alpha1.User) map[string]any {
		return map[string]any{"organizations": append(slices.Clone(x.Spec.Organizations), "third-org")}
	}
	for _, c := range []struct {
		name string
		want []string
	}{{"a status", []string{"third-org"}}, {"another admin", []string{"other-org", "third-org"}}} {
		n := 0
		x, err := changeUser(ctx, users, doraID, func(x *v1alpha1.User) (map[string]any, error) {
			if n++; n == 1 {
				meanwhile[c.name](n)
			}
			return add(x), nil
		})
		if err != nil || n != 2 || !slices.Equal(x.Spec.Organizations, c.want) {
			t.Errorf("%s meanwhile: %v after %d tries: %v", c.name, x, n, err)
		}
		org(alice, "DELETE", doraID, "third-org")
	}
	// It never stops changing: said so, in the end.
	n := 0
	if _, err := changeUser(ctx, users, doraID, func(x *v1alpha1.User) (map[string]any, error) {
		n++
		meanwhile["a status"](100 + n)
		return add(x), nil
	}); err == nil || !strings.Contains(err.Error(), "dora changed meanwhile") {
		t.Errorf("changed at every try: %v", err)
	}
	// The CRD holds the shape against anyone: a key that isn't a lower-cased login, an entry that covers nothing.
	for name, patch := range map[string]string{
		"upper-case key": `{"spec":{"federated":{"OrgA":{"agents":true}}}}`,
		"empty entry":    `{"spec":{"federated":{"orga":{}}}}`,
		"organization":   `{"spec":{"organizations":["OrgA"]}}`,
		"named twice":    `{"spec":{"organizations":["orga","orga"]}}`,
	} {
		if _, err := users.Patch(ctx, doraID, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); !apierrors.IsInvalid(err) {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
}
