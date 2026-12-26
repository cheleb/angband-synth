//go:build e2e

package e2e

import (
	nethttp "net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/api"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Phase 8, step 6a: a GitHub account asks to join and an admin (Alice, api.admins) decides (T124).
func TestSignUp(t *testing.T) {
	c := apiConnect(t)
	id := api.SignupID(90004)
	ns, name := "angband-u-"+id, "t124"
	users := E.dyn.Resource(userGVR)
	clean := func() {
		agentDown(t, ns, name)
		_ = users.Delete(bg(t), id, metav1.DeleteOptions{})
		_ = E.kc.CoreV1().Namespaces().Delete(bg(t), ns, metav1.DeleteOptions{}) // kept by angband-users: the test's to remove
	}
	t.Cleanup(clean)
	dir := t.TempDir() // the parent's: a subtest's goes with it
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	dan := user{name: "e2e-dan", kubeconfig: filepath.Join(dir, "none"), ns: ns, login: filepath.Join(dir, "dan.json")}
	state := func() string {
		u, err := users.Get(bg(t), id, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		s, _, _ := unstructured.NestedString(u.Object, "spec", "state")
		return s
	}

	t.Run("T124a angband signup: pending, and nothing else allowed", func(t *testing.T) {
		if r := cliDevice(t, c, "signup", "e2e-dan", dan.login); r.code != 0 || !strings.Contains(r.stdout, "an admin has to approve you") {
			t.Fatalf("signup: %s", r)
		}
		if s := state(); s != "pending" {
			t.Fatalf("the User's state: %q", s)
		}
		for _, args := range [][]string{{"status"}, {"up", E.repo, "--name", name}, {"users"}, {"users", "approve", "e2e-dan"}} {
			if r := dan.run(t, "", args...); r.code == 0 || !strings.Contains(r.stderr, "an admin has to approve you") {
				t.Errorf("pending, %v: %s", args, r)
			}
		}
		if _, err := E.kc.CoreV1().Namespaces().Get(bg(t), ns, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("a pending user has a namespace: %v", err)
		}
	})

	t.Run("T124b only an admin sees and approves them", func(t *testing.T) {
		for _, args := range [][]string{{"users"}, {"users", "approve", id}} {
			if r := bob.run(t, "", args...); r.code == 0 || strings.Contains(r.stdout, "e2e-dan") {
				t.Errorf("Bob, %v: %s", args, r)
			}
		}
		if r := c.call(t, nethttp.MethodPatch, "/users/"+id, c.token(t, "e2e-bob", bobID), gen.UserUpdate{State: gen.UserUpdateStateActive}); r.code != nethttp.StatusForbidden || state() != "pending" {
			t.Errorf("Bob approves: %s; the state is %q", r, state())
		}
		if r := alice.run(t, "", "users"); r.code != 0 || !strings.Contains(r.stdout, "e2e-dan") {
			t.Errorf("Alice's list: %s", r)
		}
	})

	t.Run("T124c the API can't make a user active by itself, nor an admin anything else (the admission policy)", func(t *testing.T) {
		as := func(who string, groups ...string) dynamic.ResourceInterface {
			cfg := rest.CopyConfig(E.cfg)
			cfg.Impersonate = rest.ImpersonationConfig{UserName: who, Groups: append(groups, "system:authenticated")}
			d, err := dynamic.NewForConfig(cfg)
			if err != nil {
				t.Fatal(err)
			}
			return d.Resource(userGVR)
		}
		itself := as("system:serviceaccount:"+apiNS+":angband-api", "system:serviceaccounts", "system:serviceaccounts:"+apiNS)
		dry := []string{metav1.DryRunAll}
		create := func(spec map[string]any) error {
			s := map[string]any{"githubId": int64(90077), "github": "e2e-eve"}
			for k, v := range spec {
				s[k] = v
			}
			_, err := itself.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "User",
				"metadata": map[string]any{"name": "e7e00000-0000-4000-8000-00000000000e"}, "spec": s}}, metav1.CreateOptions{DryRun: dry})
			return err
		}
		if err := create(map[string]any{"state": "pending"}); err != nil {
			t.Fatalf("the control, a pending one: %v", err)
		}
		admin := as("angband:user:" + aliceID)
		add := func(r dynamic.ResourceInterface, spec map[string]any) error {
			spec["githubId"], spec["github"] = int64(90078), "e2e-eve"
			_, err := r.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "User",
				"metadata": map[string]any{"name": "e7e00000-0000-4000-8000-00000000000f"}, "spec": spec}}, metav1.CreateOptions{DryRun: dry})
			return err
		}
		if err := add(admin, map[string]any{"state": "active"}); err != nil {
			t.Fatalf("the control, Alice adds a user: %v", err)
		}
		patch := func(r dynamic.ResourceInterface, id, p string) error {
			_, err := r.Patch(bg(t), id, types.MergePatchType, []byte(p), metav1.PatchOptions{DryRun: dry})
			return err
		}
		if err := patch(admin, id, `{"spec":{"state":"active"}}`); err != nil {
			t.Fatalf("the control, Alice approves: %v", err)
		}
		del := func(id string) error { return admin.Delete(bg(t), id, metav1.DeleteOptions{DryRun: dry}) }
		if err := del(id); err != nil {
			t.Fatalf("the control, Alice rejects: %v", err)
		}
		for what, x := range map[string]struct {
			err  error
			want string
		}{
			"the API: an active user":                   {create(map[string]any{"state": "active"}), "only create a pending user"},
			"the API: no state, which is active":        {create(nil), "only create a pending user"},
			"the API: a kube subject":                   {create(map[string]any{"state": "pending", "kube": map[string]any{"user": "system:admin"}}), "only create a pending user"},
			"the API: approving":                        {patch(itself, id, `{"spec":{"state":"active"}}`), "cannot patch"},
			"an admin: adding one, with a kube subject": {add(admin, map[string]any{"state": "active", "kube": map[string]any{"user": "system:admin"}}), "only make a user active or suspended"},
			"an admin: adding a pending one":            {add(admin, map[string]any{"state": "pending"}), "only make a user active or suspended"},
			"Bob: adding one":                           {add(as("angband:user:"+bobID), map[string]any{"state": "active"}), "cannot create"},
			"an admin: a kube subject":                  {patch(admin, id, `{"spec":{"state":"active","kube":{"user":"system:admin"}}}`), "only make a user active or suspended"},
			"an admin: another GitHub account":          {patch(admin, bobID, `{"spec":{"githubId":90001}}`), "only make a user active or suspended"},
			"an admin: back to pending":                 {patch(admin, bobID, `{"spec":{"state":"pending"}}`), "only make a user active or suspended"},
			"an admin: themselves":                      {patch(admin, aliceID, `{"spec":{"state":"suspended"}}`), "their own state"},
			"an admin: deleting an active user":         {del(bobID), "or delete a pending one"},
			"Bob: approving":                            {patch(as("angband:user:"+bobID), id, `{"spec":{"state":"active"}}`), "cannot patch"},
		} {
			if x.err == nil {
				t.Errorf("%s: allowed", what)
			} else if !strings.Contains(x.err.Error(), x.want) {
				t.Errorf("%s: %v, want %q", what, x.err, x.want)
			}
		}
	})

	t.Run("T124d rejected, they may ask again; approved, they start an agent", func(t *testing.T) {
		if r := alice.run(t, "", "users", "reject", "e2e-dan"); r.code != 0 || state() != "" {
			t.Fatalf("reject: %s; the state is %q", r, state())
		}
		if !eventually(30*time.Second, time.Second, func() bool {
			r := dan.run(t, "", "status")
			return r.code != 0 && !strings.Contains(r.stderr, "approve")
		}) {
			t.Error("rejected, still told to wait")
		}
		if r := cliDevice(t, c, "signup", "e2e-dan", dan.login); r.code != 0 || state() != "pending" {
			t.Fatalf("signup again: %s", r)
		}
		if r := alice.run(t, "", "users", "approve", "e2e-dan"); r.code != 0 || state() != "active" {
			t.Fatalf("approve: %s", r)
		}
		// The organization's access, the default credential, is the grant's (step 15b): an admin gives it with the
		// approval.
		owner, _, _ := strings.Cut(E.repo, "/")
		if r := alice.run(t, "", "users", "organizations", "e2e-dan", owner, "grant"); r.code != 0 {
			t.Fatalf("grant the organization: %s", r)
		}
		if r := alice.run(t, "", "users", "federated", "e2e-dan", owner, "agents"); r.code != 0 {
			t.Fatalf("grant: %s", r)
		}
		// The same login: no need to log in again.
		var r cliResult
		if !eventually(60*time.Second, time.Second, func() bool { r = dan.run(t, "", "status"); return r.code == 0 }) {
			t.Fatalf("approved, status: %s", r)
		}
		// Granted the organization's access above; his signup id has no subscription stored (step 15d's default).
		if r := dan.run(t, "", "up", E.repo, "--name", name, "--ttl", "20m", "--anthropic", "federated"); r.code != 0 {
			t.Fatalf("up as Dan: %s", r)
		}
	})

	t.Run("T124e suspended: refused, and signing up isn't a way back in", func(t *testing.T) {
		if r := alice.run(t, "", "users", "suspend", "--yes", "e2e-dan"); r.code != 0 {
			t.Fatalf("suspend: %s", r)
		}
		if !eventually(30*time.Second, time.Second, func() bool { return dan.run(t, "", "status").code != 0 }) {
			t.Error("suspended, still in")
		}
		if r := cliDevice(t, c, "signup", "e2e-dan", filepath.Join(dir, "again.json")); r.code == 0 || !strings.Contains(r.stderr, "suspended") || state() != "suspended" {
			t.Errorf("signup once suspended: %s; the state is %q", r, state())
		}
	})
}
