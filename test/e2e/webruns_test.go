//go:build e2e

package e2e

import (
	"encoding/json"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cheleb/angband-synth/internal/agent"
)

// readOutput reads a run's output page from lines until ok accepts what it has so far, or the stream ends.
func readOutput(t *testing.T, lines <-chan string, d time.Duration, ok func(text string, end bool) bool) (text string, end, closed bool) {
	t.Helper()
	var event, data string
	_, found, closed := waitLine(lines, d, func(l string) bool {
		if v, is := strings.CutPrefix(l, "event:"); is {
			event = strings.TrimSpace(v)
		}
		if v, is := strings.CutPrefix(l, "data:"); is {
			data = v
		}
		if l != "" { // an event is whole at its empty line; its fields come in any order
			return false
		}
		switch event {
		case "output":
			var s string
			if err := json.Unmarshal([]byte(data), &s); err != nil {
				t.Errorf("an output we can't read: %s", data)
			}
			text += s
		case "end":
			end = true
		}
		event, data = "", ""
		return ok(text, end)
	})
	if !found && !closed {
		t.Errorf("nothing more within %s, after %q", d, trunc(text, 300))
	}
	return text, end, closed
}

// Phase 8, step 9b: the runs' pages (T132). What a run writes reaches its owner's page as it writes it.
func TestWebRuns(t *testing.T) {
	c := apiConnect(t)
	owner, _ := apiUser(t, c, "e2e-alice", aliceID)
	ac := E.agents(t)
	ac.Namespace = owner.ns
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	// Silent for longer than the web UI waits for other answers (30 s): claude -p is, until it is done.
	name := E.startRun(t, ac, agent.RunOptions{Command: []string{"sh", "-c", "sleep 35; echo t132-one; sleep 10; echo t132-two; exit 3"}})
	page := "/api/runs/" + name
	type webRun struct {
		Name, Repository, State string
		ExitCode                *int
	}
	get := func(t *testing.T) (r webRun) {
		t.Helper()
		if a := alice.call(t, nethttp.MethodGet, page, ""); a.code != nethttp.StatusOK || json.Unmarshal([]byte(a.body), &r) != nil {
			t.Fatalf("Alice's run: %s", a)
		}
		return r
	}

	t.Run("T132a Alice sees her run; Bob and a stranger don't", func(t *testing.T) {
		if r := get(t); r.Name != name || r.Repository != E.repo {
			t.Errorf("Alice's run: %+v", r)
		}
		if r := alice.call(t, nethttp.MethodGet, "/api/runs", ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, `"`+name+`"`) {
			t.Errorf("Alice's list: %s", r)
		}
		if r := bob.call(t, nethttp.MethodGet, "/api/runs", ""); r.code != nethttp.StatusOK || strings.Contains(r.body, `"`+name+`"`) {
			t.Errorf("Bob's list: %s", r)
		}
		for _, path := range []string{page, page + "/output"} {
			if r := bob.call(t, nethttp.MethodGet, path, ""); r.code != nethttp.StatusNotFound {
				t.Errorf("Bob, %s: %s", path, r)
			}
			if r := newBrowser(t, c).call(t, nethttp.MethodGet, path, ""); r.code != nethttp.StatusUnauthorized {
				t.Errorf("a stranger, %s: %s", path, r)
			}
		}
	})

	t.Run("T132b its output comes as it is written, after a long silence too, then its end", func(t *testing.T) {
		// Not before its pod runs: until then a stream may end, and the browser opens it again.
		if !eventually(90*time.Second, time.Second, func() bool { return get(t).State == "running" }) {
			t.Fatalf("not running: %+v", get(t))
		}
		lines, stop := alice.follow(t, page+"/output", "")
		defer stop()
		text, end, closed := readOutput(t, lines, 60*time.Second, func(s string, end bool) bool { return end || strings.Contains(s, "t132-one") })
		if end || closed || strings.Contains(text, "t132-two") {
			t.Fatalf("not as it is written: %q, end %v, closed %v", text, end, closed)
		}
		if text, end, closed = readOutput(t, lines, 40*time.Second, func(_ string, end bool) bool { return end }); !end || !strings.Contains(text, "t132-two") {
			t.Fatalf("the rest: %q, end %v, closed %v", text, end, closed)
		}
	})

	t.Run("T132c once it is over, the page has all of it, and how it ended", func(t *testing.T) {
		waitRun(t, ac, name, time.Minute)
		if r := get(t); r.State != "failed" || r.ExitCode == nil || *r.ExitCode != 3 {
			t.Errorf("the run: %+v", r)
		}
		lines, stop := alice.follow(t, page+"/output", "")
		defer stop()
		text, end, _ := readOutput(t, lines, 20*time.Second, func(_ string, end bool) bool { return end })
		if !end || strings.Count(text, "t132-one\n") != 1 || strings.Count(text, "t132-two\n") != 1 {
			t.Errorf("the output: %q, end %v", text, end)
		}
	})
}

// The organization's runs (T138), in the shared namespace and no user's: Alice, an admin, reads them apart from her own.
func TestWebOrganizationRuns(t *testing.T) {
	c := apiConnect(t)
	_, _ = apiUser(t, c, "e2e-alice", aliceID)
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	ac := E.agents(t)
	name := E.startRun(t, ac, agent.RunOptions{Command: []string{"sh", "-c", "echo t138-one; sleep 5; echo t138-two"}})
	pages := "/api/organization-runs"

	t.Run("T138a an admin sees it, and not among their own", func(t *testing.T) {
		if r := alice.call(t, nethttp.MethodGet, pages, ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, `"`+name+`"`) {
			t.Errorf("the organization's: %s", r)
		}
		if r := alice.call(t, nethttp.MethodGet, "/api/runs", ""); r.code != nethttp.StatusOK || strings.Contains(r.body, `"`+name+`"`) {
			t.Errorf("her own: %s", r)
		}
		if r := alice.call(t, nethttp.MethodGet, "/api/runs/"+name, ""); r.code != nethttp.StatusNotFound {
			t.Errorf("it, as hers: %s", r)
		}
	})

	t.Run("T138b its output, to its end", func(t *testing.T) {
		waitRun(t, ac, name, 2*time.Minute)
		lines, stop := alice.follow(t, pages+"/"+name+"/output", "")
		defer stop()
		text, end, _ := readOutput(t, lines, 30*time.Second, func(_ string, end bool) bool { return end })
		if !end || !strings.Contains(text, "t138-one\n") || !strings.Contains(text, "t138-two\n") {
			t.Errorf("the output: %q, end %v", text, end)
		}
	})

	t.Run("T138c nobody else does, and an admin only reads", func(t *testing.T) {
		for _, path := range []string{pages, pages + "/" + name, pages + "/" + name + "/output"} {
			if r := bob.call(t, nethttp.MethodGet, path, ""); r.code != nethttp.StatusForbidden {
				t.Errorf("Bob, %s: %s", path, r)
			}
			if r := newBrowser(t, c).call(t, nethttp.MethodGet, path, ""); r.code != nethttp.StatusUnauthorized {
				t.Errorf("a stranger, %s: %s", path, r)
			}
		}
		bobTok := c.token(t, "e2e-bob", bobID)
		for _, path := range []string{"/runs", "/runs/" + name, "/runs/" + name + "/output"} {
			if r := c.call(t, nethttp.MethodGet, path+"?owner=organization", bobTok, nil); r.code != nethttp.StatusForbidden {
				t.Errorf("Bob, angband-api's %s: %s", path, r)
			}
		}
		if r := c.call(t, nethttp.MethodDelete, "/runs/"+name+"?owner=organization", c.token(t, "e2e-alice", aliceID), nil); r.code != nethttp.StatusNotFound {
			t.Errorf("Alice stops it: %s", r)
		}
		// Kubernetes' own answer, as her: nothing but reading.
		for _, a := range []struct{ verb, group, resource, sub string }{{"delete", "batch", "jobs", ""}, {"create", "batch", "jobs", ""}, {"create", "", "pods", "exec"}, {"get", "", "secrets", ""}} {
			r, err := E.kc.AuthorizationV1().SubjectAccessReviews().Create(bg(t), &authzv1.SubjectAccessReview{Spec: authzv1.SubjectAccessReviewSpec{User: "angband:user:" + aliceID,
				ResourceAttributes: &authzv1.ResourceAttributes{Namespace: ac.Namespace, Verb: a.verb, Group: a.group, Resource: a.resource, Subresource: a.sub}}}, metav1.CreateOptions{})
			if err != nil || r.Status.Allowed {
				t.Errorf("Alice in %s, %+v: allowed %v, %v", ac.Namespace, a, r != nil && r.Status.Allowed, err)
			}
		}
	})
}
