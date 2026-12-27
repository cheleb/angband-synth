//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	nethttp "net/http"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

type webTrigger struct {
	Label   string   `json:"label"`
	Command []string `json:"command"`
	RunAs   string   `json:"runAs"`
}

type webSettings struct {
	Profile  string       `json:"profile,omitempty"`
	Triggers []webTrigger `json:"triggers"`
}

type webRepository struct {
	Repository string
	Mine       bool
	Saved      *struct {
		ID, AddedBy string
		Settings    webSettings
	}
	Up *struct {
		State    string
		Running  []int
		Settings webSettings
	}
}

// Phase 8, step 10b: a repository onboarded on the web UI (T136). Saved in its database first, then put up and down. On
// the fake, Bob is admin of angband-spike-other on GitHub, and nobody else is; Alice is the Angband admin.
func TestWebRepositories(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake GitHub's second repository")
	}
	c := apiConnect(t)
	repos := E.dyn.Resource(v1alpha1.RepositoryResource)
	other := *E
	other.repo = E.repo + "-other"
	name := v1alpha1.RepositoryName(other.repo)
	const first, second = "angband:e2e-onboarded", "angband:e2e-changed"
	clean := func() {
		sql(t, "DELETE FROM repositories")
		_ = repos.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{})
	}
	clean()
	t.Cleanup(clean)
	_, _ = apiUser(t, c, "e2e-alice", aliceID)
	bobCLI, _ := apiUser(t, c, "e2e-bob", bobID)
	_, _ = apiUser(t, c, "e2e-carol", carolID)
	alice, bob, carol := newBrowser(t, c), newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	carol.login(t, "e2e-carol", "")

	settings := func(label string) webSettings {
		return webSettings{Profile: "repo-rw", Triggers: []webTrigger{{label, []string{"sh", "-c", "sleep 20; echo onboarded"}, "labeller"}}}
	}
	toJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// seen is the repository as someone's page shows it; nil if it doesn't.
	seen := func(t *testing.T, b *browser) *webRepository {
		t.Helper()
		r := b.call(t, nethttp.MethodGet, "/api/repositories", "")
		var all []webRepository
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &all) != nil {
			t.Fatalf("the repositories: %s", r)
		}
		for _, x := range all {
			if x.Repository == other.repo {
				return &x
			}
		}
		return nil
	}
	must := func(t *testing.T, b *browser, method, path, body string) {
		t.Helper()
		if r := b.call(t, method, path, body); r.code != nethttp.StatusOK {
			t.Fatalf("%s %s: %s", method, path, r)
		}
	}
	refused := func(t *testing.T, b *browser, method, path string, code int, want string) {
		t.Helper()
		if r := b.call(t, method, path, ""); r.code != code || !strings.Contains(r.body, want) {
			t.Errorf("%s %s: %s; want %d, %q", method, path, r, code, want)
		}
	}
	// saved is the path of what waits, on someone's page.
	saved := func(t *testing.T, b *browser) string {
		t.Helper()
		r := seen(t, b)
		if r == nil || !r.Mine || r.Saved == nil {
			t.Fatalf("saved, and shown as %+v", r)
		}
		return "/api/repositories/" + r.Saved.ID
	}
	save := func(t *testing.T, b *browser) (path string) {
		t.Helper()
		must(t, b, nethttp.MethodPost, "/api/repositories", toJSON(map[string]any{"repository": other.repo, "settings": settings(first)}))
		return saved(t, b)
	}
	// change begins changes to what is up.
	change := func(t *testing.T, b *browser, from, to string) (path string) {
		t.Helper()
		must(t, b, nethttp.MethodPost, "/api/repositories", toJSON(map[string]any{"repository": other.repo, "settings": settings(to), "startedFrom": settings(from)}))
		return saved(t, b)
	}
	const down = "/api/repositories/down"
	theOther := toJSON(map[string]any{"repository": other.repo})
	refusedDown := func(t *testing.T, b *browser, code int, want string) {
		t.Helper()
		if r := b.call(t, nethttp.MethodPost, down, theOther); r.code != code || !strings.Contains(r.body, want) {
			t.Errorf("down: %s; want %d, %q", r, code, want)
		}
	}
	// labels are those of the cluster's Repository; nil without one.
	labels := func(t *testing.T) []string {
		t.Helper()
		o, err := repos.Get(bg(t), name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		l := []string{}
		triggers, _, _ := unstructured.NestedSlice(o.Object, "spec", "triggers")
		for _, x := range triggers {
			l = append(l, fmt.Sprint(x.(map[string]any)["label"]))
		}
		return l
	}
	watched := func(t *testing.T) {
		t.Helper()
		if !eventually(30*time.Second, time.Second, func() bool { r := seen(t, bob); return r != nil && r.Up != nil && r.Up.State == "watched" }) {
			t.Fatalf("not watched: %+v", seen(t, bob))
		}
	}
	has := func(label string) func(issueState) bool {
		return func(s issueState) bool { return slices.Contains(s.labels, label) }
	}
	var mine string

	t.Run("T136a saved: nothing in the cluster, and only Bob and an admin see it", func(t *testing.T) {
		mine = save(t, bob)
		if l := labels(t); l != nil {
			t.Errorf("a Repository already, with %v", l)
		}
		if r := seen(t, carol); r != nil {
			t.Errorf("Carol sees %+v", r)
		}
		if r := seen(t, alice); r == nil || r.Mine || r.Saved == nil || r.Saved.AddedBy != "e2e-bob" {
			t.Errorf("Alice sees %+v", r)
		}
		for _, x := range []struct{ method, path string }{{nethttp.MethodPost, mine + "/up"}, {nethttp.MethodDelete, mine}} {
			refused(t, carol, x.method, x.path, nethttp.StatusNotFound, "isn't among yours")
			refused(t, newBrowser(t, c), x.method, x.path, nethttp.StatusUnauthorized, "")
		}
		refusedDown(t, newBrowser(t, c), nethttp.StatusUnauthorized, "")
		refused(t, alice, nethttp.MethodPost, mine+"/up", nethttp.StatusNotFound, "") // in whose name?
	})

	t.Run("T136f the form: the organization's repositories, and whether one may be used", func(t *testing.T) {
		owner, repo, _ := strings.Cut(E.repo, "/")
		const list = "/api/owners/repositories?owner="
		if r := bob.call(t, nethttp.MethodGet, list+owner, ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, `"`+repo+`"`) || !strings.Contains(r.body, `"`+repo+`-other"`) {
			t.Errorf("the repositories: %s", r)
		}
		refused(t, bob, nethttp.MethodGet, list+"nowhere-org", nethttp.StatusConflict, "isn't installed on nowhere-org")
		refused(t, newBrowser(t, c), nethttp.MethodGet, list+owner, nethttp.StatusUnauthorized, "")
		of := func(full, use string) string { return "/api/owners/access?repository=" + full + "&use=" + use }
		for _, path := range []string{of(strings.ToUpper(other.repo), "declaration"), of(strings.ToUpper(other.repo), "agent&profile=repo-rw")} {
			if r := bob.call(t, nethttp.MethodGet, path, ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, `"`+other.repo+`"`) {
				t.Errorf("%s: %s", path, r)
			}
		}
		refused(t, carol, nethttp.MethodGet, of(other.repo, "declaration"), nethttp.StatusForbidden, "aren't an admin of")
		refused(t, bob, nethttp.MethodGet, of(owner+"/nowhere", "agent"), nethttp.StatusConflict, "has no access to")
		refused(t, bob, nethttp.MethodGet, of(owner+"/..", "agent"), nethttp.StatusBadRequest, "owner/name")
	})

	t.Run("T136b the database says what it wants: GitHub knows who is its admin", func(t *testing.T) {
		hers := save(t, carol)
		refused(t, carol, nethttp.MethodPost, hers+"/up", nethttp.StatusForbidden, "aren't an admin of")
		// Changed behind the web UI's back, the row gives him nothing more.
		sql(t, "UPDATE repositories SET triggers = jsonb_set(triggers, '{0,runAs}', '\"federated\"') WHERE added_by = '"+bobID+"'")
		refused(t, bob, nethttp.MethodPost, mine+"/up", nethttp.StatusForbidden, "only an Angband admin")
		if l := labels(t); l != nil {
			t.Fatalf("up all the same, with %v", l)
		}
		must(t, bob, nethttp.MethodPut, mine, toJSON(settings(first)))
		must(t, bob, nethttp.MethodPost, mine+"/up", "")
		refused(t, carol, nethttp.MethodPost, hers+"/up", nethttp.StatusConflict, "e2e-bob declared it")
		refusedDown(t, carol, nethttp.StatusNotFound, "isn't among yours")
		must(t, carol, nethttp.MethodDelete, hers, "")
		if l := labels(t); !slices.Equal(l, []string{first}) {
			t.Errorf("up with %v", l)
		}
		if r := seen(t, bob); r == nil || r.Up == nil || r.Saved != nil {
			t.Errorf("up, something still waits: %+v", r)
		}
	})

	t.Run("T136c changed, the old trigger still runs, and nothing puts it down meanwhile", func(t *testing.T) {
		watched(t)
		mine = change(t, bob, first, second)
		if l := labels(t); !slices.Equal(l, []string{first}) {
			t.Fatalf("changed without Apply: %v", l)
		}
		n := other.newIssue(t, "T136 labelled by Alice")
		other.labelIssue(t, aliceWriter, n, first)
		other.waitIssue(t, n, 2*time.Minute, "running", has("angband:running"))
		if r := seen(t, bob); r.Up == nil || !slices.Equal(r.Up.Running, []int{n}) {
			t.Errorf("the page's runs: %+v", r.Up)
		}
		going := fmt.Sprintf("has a run going (issue #%d)", n)
		refusedDown(t, bob, nethttp.StatusConflict, going)
		refusedDown(t, alice, nethttp.StatusConflict, going)
		if r := bobCLI.run(t, "", "repositories", "remove", other.repo, "--yes"); r.code == 0 || !strings.Contains(r.stderr, going) {
			t.Errorf("the CLI: %s", r)
		}
		other.waitIssue(t, n, 3*time.Minute, "done", has("angband:done"))
		must(t, bob, nethttp.MethodPost, mine+"/up", "") // Apply
		if l := labels(t); !slices.Equal(l, []string{second}) {
			t.Errorf("applied: %v", l)
		}
	})

	t.Run("T136d down, its settings are saved and its label starts nothing; up again, it does", func(t *testing.T) {
		if r := seen(t, bob); r == nil || r.Up == nil || r.Saved != nil {
			t.Fatalf("applied, something still waits: %+v", r)
		}
		must(t, bob, nethttp.MethodPost, down, theOther)
		if l := labels(t); l != nil {
			t.Fatalf("still there, with %v", l)
		}
		if r := seen(t, bob); r == nil || r.Up != nil || r.Saved == nil || r.Saved.Settings.Triggers[0].Label != second {
			t.Fatalf("what was saved: %+v", r)
		}
		mine = saved(t, bob)
		n := other.newIssue(t, "T136 labelled while it's down")
		other.labelIssue(t, aliceWriter, n, second)
		if eventually(40*time.Second, 2*time.Second, func() bool { return !has(second)(other.issueState(t, n)) }) {
			t.Fatalf("someone took its label: %+v", other.issueState(t, n))
		}
		must(t, bob, nethttp.MethodPost, mine+"/up", "")
		other.waitIssue(t, n, 3*time.Minute, "done", has("angband:done"))
	})

	t.Run("T136e the changes that wait lost, and restored from the backup; what is up never was; an admin puts it down", func(t *testing.T) {
		db := func(script string) {
			t.Helper()
			if r := E.exec(t, webNS, webPod(t, "angband-web-db"), "sh", "-ec", script); r.exit != 0 {
				t.Fatalf("%s: %s%s", script, r.stdout, r.stderr)
			}
		}
		mine = change(t, bob, second, first)
		// docs/guide/16-web.md, "The database's backup".
		db("pg_dump -U angband_web --clean --if-exists angband_web > /tmp/web.sql")
		t.Cleanup(func() { db("rm -f /tmp/web.sql") })
		sql(t, "DELETE FROM repositories")
		// Without it, what is up stays up, and nothing waits.
		if r := seen(t, bob); r == nil || r.Saved != nil || r.Up == nil || !r.Mine {
			t.Errorf("without the database's row: %+v", r)
		}
		db("psql -U angband_web -d angband_web -v ON_ERROR_STOP=1 --single-transaction -qf /tmp/web.sql")
		if r := seen(t, bob); r == nil || r.Saved == nil || "/api/repositories/"+r.Saved.ID != mine {
			t.Fatalf("restored: %+v", r)
		}
		must(t, bob, nethttp.MethodDelete, mine, "")       // the changes, discarded
		must(t, alice, nethttp.MethodPost, down, theOther) // an admin may
		if r := seen(t, bob); r == nil || r.Up != nil || r.Saved == nil || r.Saved.Settings.Triggers[0].Label != second {
			t.Errorf("put down by Alice, its settings are Bob's: %+v", r)
		}
		must(t, bob, nethttp.MethodDelete, saved(t, bob), "")
		if l := labels(t); l != nil || seen(t, bob) != nil {
			t.Errorf("still there: %v, %+v", l, seen(t, bob))
		}
	})
}
