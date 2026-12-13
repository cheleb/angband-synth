package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/userdir"
)

const strangerBody = `{"loginId":"` + dcStranger + `"}`

func enableSignup(s *Server, max int) {
	c := *s.Config.Get()
	c.Signup = Signup{Enabled: true, MaxPending: max}
	s.Config.cur.Store(&c)
}

// The ids never change: one who comes back finds their namespace, and asking twice makes one User.
func TestSignupID(t *testing.T) {
	if a, b := SignupID(1), SignupID(1); a != b || a == SignupID(2) {
		t.Errorf("%s %s", a, b)
	}
	if got := SignupID(4242); got != "796bb6ce-305d-5290-b883-7cf182c623da" {
		t.Errorf("SignupID(4242) = %s: changing it would give everyone who signed up another id", got)
	}
}

func TestSignUpRefusals(t *testing.T) {
	s, hs := testServer(t, newFakeGitHub(t), nil)
	sign := func(body string) (int, http.Header, []byte) {
		return do(t, hs, call{method: "POST", path: "/v1/signup", body: body})
	}
	st, h, b := sign(strangerBody)
	problem(t, "sign-ups off", st, h, b, 403, gen.Forbidden)
	enableSignup(s, 1)
	st, h, b = sign(`{"loginId":"` + dcDenied + `"}`)
	problem(t, "refused on GitHub", st, h, b, 400, gen.LoginRefused)
	if st, _, _ := sign(`{"loginId":"` + dcPending + `"}`); st != 202 {
		t.Errorf("not approved on GitHub yet: %d", st)
	}
	s.Users.Set(userdir.User{ID: "c0000000-0000-4000-8000-000000000003", GitHubID: 3, State: v1alpha1.UserPending})
	st, h, b = sign(strangerBody)
	problem(t, "too many waiting", st, h, b, 503, gen.Unavailable)
	// Suspended: not a way back in, even with another user for the account.
	s.Users.Set(userdir.User{ID: "d0000000-0000-4000-8000-000000000004", GitHubID: 4242, State: v1alpha1.UserSuspended})
	s.Users.Set(userdir.User{ID: "e0000000-0000-4000-8000-000000000005", GitHubID: 4242, State: v1alpha1.UserActive})
	for _, p := range []string{"/v1/signup", "/v1/login/device/token"} {
		st, h, b = do(t, hs, call{method: "POST", path: p, body: strangerBody})
		problem(t, "suspended, "+p, st, h, b, 403, gen.UserSuspended)
	}
	// Two active users for one account: no one.
	s.Users.Set(userdir.User{ID: "d0000000-0000-4000-8000-000000000004", GitHubID: 4242, State: v1alpha1.UserActive})
	st, h, b = sign(strangerBody)
	problem(t, "two users", st, h, b, 403, gen.NotAUser)
}

// Signing up, approval and rejection, against a real API server with RBAC: the API's admin is a user bound to the
// chart's rules, and Kubernetes refuses anyone else.
func TestSignUp(t *testing.T) {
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
	// Alice, as the chart renders her: no state, which is active.
	users := dyn.Resource(v1alpha1.UserResource)
	a := must[*unstructured.Unstructured](t)(users.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "User", "metadata": map[string]any{"name": aliceID},
		"spec": map[string]any{"githubId": int64(1001), "github": "alice"}}}, metav1.CreateOptions{}))
	if st, _, _ := unstructured.NestedString(a.Object, "spec", "state"); st != "active" {
		t.Errorf("no state: %q, want active", st)
	}

	gh := newFakeGitHub(t)
	s, hs := testServer(t, gh, admin)
	s.Own, s.OwnDyn = kc, dyn
	enableSignup(s, 0)
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	id := SignupID(4242)
	list := func() []gen.User {
		t.Helper()
		st, _, b := do(t, hs, call{method: "GET", path: "/v1/users", token: alice})
		var l gen.UserList
		if err := json.Unmarshal(b, &l); st != 200 || err != nil {
			t.Fatalf("the users: %d %s", st, b)
		}
		return l.Users
	}
	signUp := func() gen.Token {
		t.Helper()
		st, _, b := do(t, hs, call{method: "POST", path: "/v1/signup", body: strangerBody})
		var tok gen.Token
		if err := json.Unmarshal(b, &tok); st != 200 || err != nil {
			t.Fatalf("signup: %d %s", st, b)
		}
		return tok
	}

	st, h, b := do(t, hs, call{method: "POST", path: "/v1/login/device/token", body: strangerBody})
	problem(t, "a login before signing up", st, h, b, 403, gen.NotAUser)
	tok := signUp()
	if tok.User.State != gen.UserStatePending || tok.User.Id.String() != id || tok.User.Github != "mallory" {
		t.Fatalf("signed up as %+v", tok.User)
	}
	if again := signUp(); again.User.Id != tok.User.Id || len(list()) != 2 {
		t.Errorf("asking twice: %+v, %d users", again.User, len(list()))
	}
	if l := list(); l[0].Id.String() != id || l[0].State != gen.UserStatePending || l[0].GithubId != 4242 || l[1].State != gen.UserStateActive {
		t.Errorf("the list, the pending first: %+v", l)
	}
	// Pending: who they are, and nothing else.
	if st, _, b := do(t, hs, call{method: "GET", path: "/v1/me", token: tok.Token}); st != 200 || !json.Valid(b) {
		t.Errorf("pending, /me: %d %s", st, b)
	}
	for _, p := range []string{"/v1/agents", "/v1/users", "/v1/profiles"} {
		st, h, b := do(t, hs, call{method: "GET", path: p, token: tok.Token})
		problem(t, "pending, "+p, st, h, b, 403, gen.PendingApproval)
	}
	// Not an admin: Kubernetes says no.
	for _, c := range []call{{method: "GET", path: "/v1/users"}, {method: "PATCH", path: "/v1/users/" + id, body: `{"state":"active"}`}, {method: "DELETE", path: "/v1/users/" + id}} {
		c.token = bob
		st, h, b := do(t, hs, c)
		problem(t, "Bob, "+c.method, st, h, b, 403, gen.Forbidden)
	}
	patch := func(id, state string) (int, http.Header, []byte) {
		return do(t, hs, call{method: "PATCH", path: "/v1/users/" + id, token: alice, body: `{"state":"` + state + `"}`})
	}
	st, h, b = patch(aliceID, "suspended")
	problem(t, "an admin, themselves", st, h, b, 409, gen.Conflict)
	st, h, b = patch(id, "pending")
	problem(t, "back to pending", st, h, b, 400, gen.Invalid)
	st, h, b = patch("f0000000-0000-4000-8000-00000000000f", "active")
	problem(t, "no such user", st, h, b, 404, gen.NotFound)
	// Rejected, they may ask again; approved, they can't be rejected any more.
	if st, _, b := do(t, hs, call{method: "DELETE", path: "/v1/users/" + id, token: alice}); st != 204 {
		t.Fatalf("reject: %d %s", st, b)
	}
	s.Users.Remove(id) // the watch's
	st, _, _ = do(t, hs, call{method: "GET", path: "/v1/me", token: tok.Token})
	if st != 401 {
		t.Errorf("rejected, /me: %d", st)
	}
	tok = signUp()
	if st, _, b := patch(id, "active"); st != 200 {
		t.Fatalf("approve: %d %s", st, b)
	}
	st, h, b = do(t, hs, call{method: "DELETE", path: "/v1/users/" + id, token: alice})
	problem(t, "reject an active user", st, h, b, 409, gen.Conflict)
	// Approved, their namespace still to be made: told so, not refused.
	s.Users.Set(userdir.User{ID: id, GitHub: "mallory", GitHubID: 4242, State: v1alpha1.UserActive, Preparing: true})
	st, h, b = do(t, hs, call{method: "GET", path: "/v1/agents", token: tok.Token})
	problem(t, "just approved", st, h, b, 503, gen.Unavailable)
	if st, _, _ := do(t, hs, call{method: "GET", path: "/v1/me", token: tok.Token}); st != 200 {
		t.Errorf("just approved, /me: %d", st)
	}

	// Adding someone who hasn't asked (or whom the web UI registered): GitHub says whose the handle is.
	add := func(token, body string) (int, http.Header, []byte) {
		return do(t, hs, call{method: "POST", path: "/v1/users", token: token, body: body})
	}
	before := len(list())
	n := gh.asked.Load()
	st, h, b = add(bob, `{"github":"mallory"}`)
	problem(t, "Bob adds", st, h, b, 403, gen.Forbidden)
	if gh.asked.Load() != n {
		t.Error("someone who isn't an admin made the API ask GitHub")
	}
	for what, x := range map[string]struct {
		body   string
		status int
		code   gen.ProblemCode
	}{
		"no handle":                      {`{}`, 400, gen.Invalid},
		"a path":                         {`{"github":"../user"}`, 400, gen.Invalid},
		"nobody":                         {`{"github":"nobody"}`, 404, gen.NotFound},
		"an organization":                {`{"github":"acme"}`, 404, gen.NotFound},
		"an answer about another handle": {`{"github":"moved"}`, 503, gen.Unavailable},
		"GitHub down":                    {`{"github":"down"}`, 503, gen.Unavailable},
		"another account's number":       {`{"github":"mallory","githubId":1002}`, 409, gen.Conflict},
	} {
		st, h, b := add(alice, x.body)
		problem(t, "add, "+what, st, h, b, x.status, x.code)
	}
	added := func(body string) gen.User {
		t.Helper()
		st, _, b := add(alice, body)
		var u gen.User
		if err := json.Unmarshal(b, &u); st != 200 || err != nil {
			t.Fatalf("add %s: %d %s", body, st, b)
		}
		return u
	}
	if u := added(`{"github":"mallory","githubId":4242}`); u.Id.String() != id || len(list()) != before {
		t.Errorf("already a user: %+v", u)
	}
	if u := added(`{"github":"alice"}`); u.Id.String() != aliceID || len(list()) != before {
		t.Errorf("a user of the values, whose id isn't a sign-up's: %+v", u)
	}
	for _, state := range []string{"suspended", "pending"} {
		if err := users.Delete(ctx, id, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		s.Users.Remove(id)
		must[*unstructured.Unstructured](t)(users.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "angband.io/v1alpha1", "kind": "User", "metadata": map[string]any{"name": id},
			"spec": map[string]any{"githubId": int64(4242), "github": "mallory", "state": state}}}, metav1.CreateOptions{}))
		st, h, b = add(alice, `{"github":"mallory"}`)
		problem(t, "add, "+state, st, h, b, 409, gen.Conflict)
	}
	if err := users.Delete(ctx, id, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	s.Users.Remove(id)
	enableWeb(t, s, func() (string, error) { return webSecret, nil })
	asApp := gh.askedAsApp.Load()
	u := added(`{"github":"MALLORY"}`)
	if u.Id.String() != id || u.State != gen.UserStateActive || u.Github != "Mallory" || u.GithubId != 4242 || len(list()) != before {
		t.Errorf("added: %+v", u)
	}
	if gh.askedAsApp.Load() != asApp+1 {
		t.Error("with a client secret, GitHub wasn't asked as the app")
	}
	if _, ok := s.Users.ByID(id); !ok {
		t.Error("added, and not a user until the watch says so")
	}
}
