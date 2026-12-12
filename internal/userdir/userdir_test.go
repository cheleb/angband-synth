package userdir

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

const (
	alice = "a11ce000-0000-4000-8000-000000000001"
	bob   = "b0b00000-0000-4000-8000-000000000002"
	carol = "ca401000-0000-4000-8000-000000000003"
)

func TestFind(t *testing.T) {
	d := Static(User{ID: alice, GitHub: "Alice", GitHubID: 1}, User{ID: bob, GitHub: "bob", GitHubID: 2})
	if u, ok := d.ByHandle("aLiCe"); !ok || u.ID != alice {
		t.Errorf("ByHandle, ignoring case: %v %v", u, ok)
	}
	if u, ok := d.ByGitHubID(2); !ok || u.ID != bob {
		t.Errorf("ByGitHubID: %v %v", u, ok)
	}
	if _, ok := d.ByID("nobody"); ok {
		t.Error("found someone who isn't there")
	}
	// Two Users naming one account: neither, not whichever comes first.
	d.Set(User{ID: carol, GitHub: "ALICE", GitHubID: 2})
	if u, ok := d.ByHandle("alice"); ok {
		t.Errorf("an ambiguous handle is %s", u.ID)
	}
	if u, ok := d.ByGitHubID(2); ok {
		t.Errorf("an ambiguous account is %s", u.ID)
	}
	if a := d.All(); len(a) != 3 || a[0].ID != alice || a[2].ID != carol {
		t.Errorf("All: %v", a)
	}
}

func TestWatch(t *testing.T) {
	obj := func(id, state string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "User",
			"metadata": map[string]any{"name": id}, "spec": map[string]any{"github": "g-" + id[:3], "githubId": int64(len(id)), "state": state}}}
	}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{v1alpha1.UserResource: "UserList"},
		obj(alice, "active"), obj(bob, "pending"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, err := Watch(ctx, dyn, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	// Read by the time Watch returns.
	if u, ok := d.ByID(alice); !ok || u.GitHub != "g-a11" || u.GitHubID != 36 || len(d.All()) != 1 {
		t.Fatalf("at the start: %v", d.All())
	}
	is := func(what, id string, want bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, ok := d.ByID(id); ok == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s: found %v, want %v", what, !want, want)
			}
		}
	}
	us := dyn.Resource(v1alpha1.UserResource)
	if _, err := us.Update(ctx, obj(bob, "active"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	is("approved", bob, true)
	if _, err := us.Update(ctx, obj(alice, "suspended"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	is("suspended", alice, false)
	if err := us.Delete(ctx, bob, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	is("deleted", bob, false)
}

// Only active users are found by a login's account, a label's handle or a token's id; signing up sees the others.
func TestStates(t *testing.T) {
	d := Static(User{ID: alice, GitHub: "alice", GitHubID: 1, State: v1alpha1.UserActive},
		User{ID: bob, GitHub: "bob", GitHubID: 2, State: v1alpha1.UserPending}, User{ID: carol, GitHub: "carol", GitHubID: 3, State: v1alpha1.UserSuspended})
	for _, u := range []struct {
		id, gh string
		n      int64
		active bool
	}{{alice, "alice", 1, true}, {bob, "bob", 2, false}, {carol, "carol", 3, false}} {
		_, a := d.ByID(u.id)
		_, b := d.ByGitHubID(u.n)
		_, c := d.ByHandle(u.gh)
		if a != u.active || b != u.active || c != u.active {
			t.Errorf("%s: found %v %v %v, want %v", u.gh, a, b, c, u.active)
		}
		if l := d.Accounts(u.n); len(l) != 1 || l[0].ID != u.id {
			t.Errorf("%s's accounts: %v", u.gh, l)
		}
	}
	if _, ok := d.PendingByID(bob); !ok || d.Pending() != 1 || len(d.All()) != 1 {
		t.Errorf("pending: %d, active: %d", d.Pending(), len(d.All()))
	}
	if _, ok := d.PendingByID(carol); ok {
		t.Error("a suspended user is pending")
	}
	// What the watch said wins over what the API just made.
	d.Add(User{ID: bob, State: v1alpha1.UserActive})
	if _, ok := d.PendingByID(bob); !ok {
		t.Error("Add replaced what was known")
	}
}

func TestOf(t *testing.T) {
	u := &v1alpha1.User{}
	if x := Of(u); x.State != v1alpha1.UserActive || !x.Preparing {
		t.Errorf("no state, no namespace yet: %+v", x)
	}
	u.Status.Namespace = "angband-u-x"
	if Of(u).Preparing {
		t.Error("its namespace is made")
	}
	u.Spec.State, u.Status.Namespace = v1alpha1.UserPending, ""
	if x := Of(u); x.State != v1alpha1.UserPending || x.Preparing {
		t.Errorf("pending: %+v", x)
	}
}
