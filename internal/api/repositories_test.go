package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// appGitHub is GitHub as the App sees it: the repositories it reaches, and who is admin of which, by account.
type appGitHub struct {
	repos  []string
	admins map[string]int64
	// perms, where set for a repository, are its accounts' permissions: none for an account not there.
	perms map[string]map[int64]string
	err   error
	vias  []string // through which installation each call asked ("" the catalog's)
}

func (g *appGitHub) Installed(_ context.Context, via, r string) (string, bool, error) {
	g.vias = append(g.vias, via)
	for _, x := range g.repos {
		if strings.EqualFold(x, r) {
			return x, true, g.err
		}
	}
	return "", false, g.err
}

func (g *appGitHub) PermissionOf(_ context.Context, via, owner, repo string, id int64) (string, error) {
	g.vias = append(g.vias, via)
	if m, ok := g.perms[owner+"/"+repo]; ok {
		return cmp.Or(m[id], "none"), g.err
	}
	if g.admins[owner+"/"+repo] == id {
		return "admin", g.err
	}
	return "write", g.err
}

func (g *appGitHub) Reached(_ context.Context, via, owner string) (l []string, err error) {
	g.vias = append(g.vias, via)
	for _, x := range g.repos {
		if strings.HasPrefix(strings.ToLower(x), strings.ToLower(owner)+"/") {
			l = append(l, x)
		}
	}
	return l, g.err
}

func TestRepositoriesOff(t *testing.T) {
	s, hs := testServer(t, newFakeGitHub(t), nil)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	for _, c := range []call{{method: "GET", path: "/v1/repositories"}, {method: "POST", path: "/v1/repositories", body: `{"repository":"o/r","triggers":[]}`},
		{method: "PUT", path: "/v1/repositories/o/r", body: `{"triggers":[]}`}, {method: "DELETE", path: "/v1/repositories/o/r"},
		{method: "GET", path: "/v1/owners/org/repositories"}, {method: "GET", path: "/v1/owners/org/repositories/r/access?use=declaration"},
		{method: "GET", path: "/v1/owners/o/repositories/r/access?use=agent"}} {
		c.token = bob
		st, h, b := do(t, hs, c)
		problem(t, c.method, st, h, b, 403, gen.Forbidden)
	}
}

// Declaring a repository, against a real API server with RBAC: Alice is an Angband admin (the chart's rules), Bob is
// not; on GitHub, Bob is admin of two, Alice of one.
func TestRepositories(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn)
	must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"angband.io"}, Resources: []string{"repositories"}, Verbs: []string{"get", "update", "delete"}}}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRoleBinding](t)(kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "admins"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: v1alpha1.UserIdentity(aliceID)}}}, metav1.CreateOptions{}))
	s, hs := testServer(t, newFakeGitHub(t), admin)
	s.Own, s.OwnDyn = kc, dyn
	gh := &appGitHub{repos: []string{"Org/Bobs_App", "Org/alices", "Org/values", "Org/plain"},
		admins: map[string]int64{"Org/Bobs_App": 1002, "Org/plain": 1002, "Org/alices": 1001}}
	s.Repositories = &Repositories{GitHub: gh, Profiles: []string{"repo-rw"}}
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	const trig = `{"label":"go","profile":"repo-rw","command":["sh","-c","echo {{.Number}}"]`
	body := func(repo, rest string) string { return `{"repository":"` + repo + `","triggers":[` + rest + `]}` }
	post := func(tok, b string) (int, http.Header, []byte) {
		return do(t, hs, call{method: "POST", path: "/v1/repositories", token: tok, body: b})
	}
	put := func(tok, repo, triggers string) (int, http.Header, []byte) {
		return do(t, hs, call{method: "PUT", path: "/v1/repositories/" + repo, token: tok, body: `{"triggers":[` + triggers + `]}`})
	}
	del := func(tok, repo string) (int, http.Header, []byte) {
		return do(t, hs, call{method: "DELETE", path: "/v1/repositories/" + repo, token: tok})
	}
	repos := dyn.Resource(v1alpha1.RepositoryResource)
	list := func() []gen.DeclaredRepository {
		t.Helper()
		st, _, b := do(t, hs, call{method: "GET", path: "/v1/repositories", token: bob})
		var l gen.DeclaredRepositoryList
		if err := json.Unmarshal(b, &l); st != 200 || err != nil {
			t.Fatalf("list: %d %s", st, b)
		}
		return l.Repositories
	}

	// The check of one (plans/granted-organizations.md, step D) says what a declaration does.
	mayDeclare := func(tok, repo string) (int, http.Header, []byte) {
		return do(t, hs, call{method: "GET", path: "/v1/owners/org/repositories/" + repo + "/access?use=declaration", token: tok})
	}
	same := func(what, repo string, code gen.ProblemCode) {
		t.Helper()
		st, h, b := mayDeclare(bob, repo)
		st2, _, b2 := post(bob, body("org/"+repo, trig+"}"))
		problem(t, what+", checked", st, h, b, st2, code)
		var p, p2 gen.Problem
		_, _ = json.Unmarshal(b, &p), json.Unmarshal(b2, &p2)
		if p.Detail == nil || p2.Detail == nil || *p.Detail != *p2.Detail {
			t.Errorf("%s: checked %s, declared %s", what, b, b2)
		}
	}
	same("not its admin on GitHub", "alices", gen.Forbidden)
	same("the App doesn't reach it", "elsewhere", gen.Conflict)
	same("a name too long", strings.Repeat("x", 130), gen.Invalid)
	if st, _, b := mayDeclare(bob, "bobs_app"); st != 200 || !strings.Contains(string(b), `"Org/Bobs_App"`) {
		t.Errorf("bob may declare his: %d %s", st, b)
	}

	// Refused, and nothing made.
	for what, c := range map[string]struct {
		body   string
		status int
		code   gen.ProblemCode
	}{
		"not its admin on GitHub":    {body("org/alices", trig+"}"), 403, gen.Forbidden},
		"the App doesn't reach it":   {body("org/elsewhere", trig+"}"), 409, gen.Conflict},
		"the organization's access":  {body("org/bobs_app", trig+`,"runAs":"federated"}`), 403, gen.Forbidden},
		"or maybe":                   {body("org/bobs_app", trig+`,"runAs":"labeller-or-federated"}`), 403, gen.Forbidden},
		"no such runAs":              {body("org/bobs_app", trig+`,"runAs":"root"}`), 400, gen.Invalid},
		"not a repository":           {body("bobs_app", ""), 400, gen.Invalid},
		"no profile":                 {body("org/bobs_app", `{"label":"go","command":["x"]}`), 400, gen.Invalid},
		"a profile not for triggers": {body("org/bobs_app", `{"label":"go","profile":"other","command":["x"]}`), 400, gen.Invalid},
		"no command":                 {body("org/bobs_app", `{"label":"go","profile":"repo-rw","command":[]}`), 400, gen.Invalid},
		"a bad template":             {body("org/bobs_app", `{"label":"go","profile":"repo-rw","command":["{{.Secret}}"]}`), 400, gen.Invalid},
		"a label twice":              {body("org/bobs_app", trig+"},"+trig+"}"), 400, gen.Invalid},
		"the controller's label":     {body("org/bobs_app", `{"label":"angband:done","profile":"repo-rw","command":["x"]}`), 400, gen.Invalid},
	} {
		st, h, b := post(bob, c.body)
		problem(t, what, st, h, b, c.status, c.code)
		if strings.Contains(string(b), "angband.io") {
			t.Errorf("%s: Kubernetes' words: %s", what, b)
		}
	}
	gh.err = errors.New("down")
	st, h, b := post(bob, body("org/bobs_app", trig+"}"))
	problem(t, "GitHub down", st, h, b, 503, gen.Unavailable)
	same("GitHub down", "bobs_app", gen.Unavailable)
	gh.err = nil
	if l := list(); len(l) != 0 {
		t.Fatalf("declared all the same: %+v", l)
	}

	// Declared: in Bob's name, as GitHub spells it, running as the labeller.
	if st, _, b := post(bob, body("org/bobs_app", trig+"}")); st != 201 {
		t.Fatalf("declare: %d %s", st, b)
	}
	same("declared already", "bobs_app", gen.Conflict)
	o := must[*unstructured.Unstructured](t)(repos.Get(ctx, "org.bobs--app", metav1.GetOptions{}))
	r := must[*v1alpha1.Repository](t)(repositoryObject(o))
	if r.Spec.Repository != "Org/Bobs_App" || r.Spec.DeclaredBy != bobID || len(r.Spec.Triggers) != 1 || r.Spec.Triggers[0].RunAs != v1alpha1.RunAsLabeller {
		t.Errorf("the object: %+v", r.Spec)
	}
	l := list()
	if len(l) != 1 || l[0].DeclaredBy == nil || *l[0].DeclaredBy != "bob" || l[0].State != gen.DeclaredRepositoryStatePreparing || *l[0].Triggers[0].RunAs != gen.Labeller {
		t.Errorf("the list: %+v", l)
	}
	st, h, b = post(bob, body("org/BOBS_APP", ""))
	problem(t, "twice", st, h, b, 409, gen.Conflict)
	if st, _, b := post(bob, body("org/plain", "")); st != 201 {
		t.Errorf("without triggers: %d %s", st, b)
	}

	// Its state, as angband-users says it, for this generation only.
	status := func(status, reason, msg string) gen.DeclaredRepository {
		t.Helper()
		o := must[*unstructured.Unstructured](t)(repos.Get(ctx, "org.bobs--app", metav1.GetOptions{}))
		_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"type": "Ready", "status": status, "reason": reason, "message": msg,
			"observedGeneration": o.GetGeneration(), "lastTransitionTime": "2026-12-13T00:00:00Z"}}, "status", "conditions")
		must[*unstructured.Unstructured](t)(repos.UpdateStatus(ctx, o, metav1.UpdateOptions{}))
		return list()[0]
	}
	if x := status("False", v1alpha1.ReasonInvalid, "why not"); x.State != gen.DeclaredRepositoryStateRefused || x.Detail == nil || *x.Detail != "why not" {
		t.Errorf("refused: %+v", x)
	}
	if x := status("True", v1alpha1.ReasonWatched, "ok"); x.State != gen.DeclaredRepositoryStateWatched || x.Detail != nil {
		t.Errorf("watched: %+v", x)
	}

	// Changed by who declared it, while they're its admin on GitHub; or by an Angband admin.
	two := strings.Replace(trig, `"go"`, `"two"`, 1)
	if st, _, b := put(bob, "org/bobs_app", trig+"},"+two+"}"); st != 200 {
		t.Errorf("Bob, his: %d %s", st, b)
	}
	if x := list()[0]; x.State != gen.DeclaredRepositoryStatePreparing || len(x.Triggers) != 2 {
		t.Errorf("after a change: %+v", x)
	}
	st, h, b = put(bob, "org/bobs_app", trig+`,"runAs":"federated"}`)
	problem(t, "Bob, the organization's access", st, h, b, 403, gen.Forbidden)
	// An organization taken back: nothing declared or changed there, by an admin either.
	organizations := func(id string, orgs ...string) {
		u, _ := s.Users.ByID(id)
		u.Organizations = orgs
		s.Users.Set(u)
	}
	organizations(bobID)
	organizations(aliceID)
	for what, f := range map[string]func() (int, http.Header, []byte){
		"declaring, not granted":          func() (int, http.Header, []byte) { return post(bob, body("org/another", "")) },
		"changing, not granted":           func() (int, http.Header, []byte) { return put(bob, "org/bobs_app", trig+"}") },
		"an admin changing, not granted":  func() (int, http.Header, []byte) { return put(alice, "org/bobs_app", trig+"}") },
		"an admin declaring, not granted": func() (int, http.Header, []byte) { return post(alice, body("org/another", "")) },
	} {
		st, h, b = f()
		problem(t, what, st, h, b, 403, gen.Forbidden)
		if !strings.Contains(strings.ToLower(string(b)), "an admin hasn't granted you org:") {
			t.Errorf("%s: %s", what, b)
		}
	}
	if x := list(); len(x[0].Triggers) != 2 {
		t.Errorf("changed all the same: %+v", x[0])
	}
	organizations(bobID, "org")
	organizations(aliceID, "org")
	gh.admins["Org/Bobs_App"] = 0
	st, h, b = put(bob, "org/bobs_app", "")
	problem(t, "Bob, no longer its admin on GitHub", st, h, b, 403, gen.Forbidden)
	if st, _, b := put(alice, "org/bobs_app", trig+`,"runAs":"federated"}`); st != 200 {
		t.Errorf("an admin, the organization's access: %d %s", st, b)
	}
	if st, _, b := post(alice, body("org/alices", trig+`,"runAs":"federated"}`)); st != 201 {
		t.Errorf("an admin declares with the organization's access: %d %s", st, b)
	}
	for _, f := range []func() (int, http.Header, []byte){func() (int, http.Header, []byte) { return put(bob, "org/alices", "") }, func() (int, http.Header, []byte) { return del(bob, "org/alices") }} {
		st, h, b = f()
		problem(t, "Bob, Alice's", st, h, b, 403, gen.Forbidden)
	}
	st, h, b = put(bob, "org/nowhere", "")
	problem(t, "not declared", st, h, b, 404, gen.NotFound)

	// The values' own: no one's here.
	must[*unstructured.Unstructured](t)(repos.Create(ctx, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "Repository",
		"metadata": map[string]any{"name": "org.values"}, "spec": map[string]any{"repository": "Org/values"}}}, metav1.CreateOptions{}))
	st, h, b = del(alice, "org/values")
	problem(t, "the configuration's, an admin", st, h, b, 409, gen.Conflict)
	st, h, b = del(bob, "org/values")
	problem(t, "the configuration's, Bob", st, h, b, 403, gen.Forbidden)

	// While a run is going, its controller needs the repository: not removed, nor left without a trigger, by anyone.
	running := func(issues string) {
		t.Helper()
		must[*unstructured.Unstructured](t)(repos.Patch(ctx, "org.bobs--app", types.MergePatchType, []byte(`{"status":{"running":`+issues+`}}`), metav1.PatchOptions{}, "status"))
	}
	gh.admins["Org/Bobs_App"] = 1002
	running("[16,21]")
	for _, x := range list() {
		if want := x.Repository == "Org/Bobs_App"; slices.Equal(x.Running, []int{16, 21}) != want || x.Running == nil {
			t.Errorf("%s: running %v", x.Repository, x.Running)
		}
	}
	for what, f := range map[string]func() (int, http.Header, []byte){
		"Bob removes it":         func() (int, http.Header, []byte) { return del(bob, "org/bobs_app") },
		"an admin removes it":    func() (int, http.Header, []byte) { return del(alice, "org/bobs_app") },
		"Bob takes its triggers": func() (int, http.Header, []byte) { return put(bob, "org/bobs_app", "") },
	} {
		st, h, b = f()
		problem(t, what+", a run going", st, h, b, 409, gen.Conflict)
		if !strings.Contains(string(b), "issue #16, #21") {
			t.Errorf("%s: %s", what, b)
		}
	}
	if st, _, b := put(bob, "org/bobs_app", trig+"}"); st != 200 {
		t.Errorf("another trigger, a run going: %d %s", st, b)
	}
	running("null")

	// Removed: by who declared it even if they left the repository, or by an admin.
	gh.admins["Org/Bobs_App"] = 0
	if st, _, b := del(bob, "Org/Bobs_App"); st != 204 {
		t.Errorf("Bob removes his: %d %s", st, b)
	}
	if st, _, b := del(alice, "org/plain"); st != 204 {
		t.Errorf("an admin removes Bob's: %d %s", st, b)
	}
	if l := list(); len(l) != 2 {
		t.Errorf("left: %+v", l)
	}
}
