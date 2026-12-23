//go:build e2e

package e2e

import (
	"encoding/json"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cheleb/angband-synth/internal/agent"
)

// webStart is an agent's start, as the pages follow it.
type webStart struct {
	Steps []string
	End   *struct{ Problem string }
}

// starting follows an agent's start until enough of it is there, and closes the page.
func (b *browser) starting(t *testing.T, name string, enough func(*webStart) bool) *webStart {
	t.Helper()
	lines, stop := b.follow(t, "/api/agents/"+name+"/start", "")
	defer stop()
	var seen *webStart
	if _, ok, ended := waitLine(lines, 4*time.Minute, func(l string) bool {
		data, is := strings.CutPrefix(l, "data:")
		if !is {
			return false
		}
		seen = nil
		if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &seen); err != nil {
			t.Errorf("a start we can't read: %v: %s", err, data)
		}
		return enough(seen)
	}); !ok {
		t.Fatalf("the start of %s: %+v, ended: %v", name, seen, ended)
	}
	return seen
}

// Phase 8, step 10a: agents started, extended and stopped from the pages (T133).
func TestWebAgentActions(t *testing.T) {
	c := apiConnect(t)
	owner, _ := apiUser(t, c, "e2e-alice", aliceID)
	const name = "t133"
	t.Cleanup(func() { agentDown(t, owner.ns, name) })
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	const page = "/api/agents/" + name
	body := func(repo string) string {
		b, _ := json.Marshal(map[string]any{"repository": repo, "ttlSeconds": 1200, "credentials": map[string]string{}})
		return string(b)
	}
	start := func(t *testing.T) {
		t.Helper()
		if r := alice.call(t, nethttp.MethodPost, page+"/start", body(E.repo)); r.code != nethttp.StatusOK {
			t.Fatalf("starting: %s", r)
		}
	}
	up := func(t *testing.T) *webStart {
		t.Helper()
		s := alice.starting(t, name, func(s *webStart) bool { return s != nil && s.End != nil })
		if s.End.Problem != "" {
			t.Fatalf("the start stopped: %+v, %s", s.Steps, s.End.Problem)
		}
		return s
	}
	_, repo, _ := strings.Cut(E.repo, "/")
	cloned := func(t *testing.T) {
		t.Helper()
		if r := E.shIn(t, owner.ns, agent.PodName(name), "test -d "+agent.WorkspaceDir+"/"+repo+"/.git"); r.exit != 0 {
			t.Errorf("up, without its clone: exit %d %s", r.exit, r.stderr)
		}
	}
	const marker = agent.WorkspaceDir + "/t133-not-pushed"

	t.Run("T133a what Alice can choose", func(t *testing.T) {
		var can struct {
			DefaultProfile string
			Profiles       []struct{ Name string }
			Providers      []struct{ Name, Chosen string }
		}
		r := alice.call(t, nethttp.MethodGet, "/api/agent-choices", "")
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &can) != nil || can.DefaultProfile != agent.DefaultProfile ||
			len(can.Profiles) == 0 || len(can.Providers) == 0 || can.Providers[0].Chosen == "" {
			t.Errorf("the choices: %s", r)
		}
	})

	t.Run("T133b the start goes on without the page, which finds its steps again", func(t *testing.T) {
		start(t)
		// starting closes its page at once.
		first := alice.starting(t, name, func(s *webStart) bool { return s != nil && len(s.Steps) > 0 })
		time.Sleep(2 * time.Second)
		last := up(t)
		if len(last.Steps) < 3 || last.Steps[0] != first.Steps[0] {
			t.Errorf("the steps: %q, then %q", first.Steps, last.Steps)
		}
		if r := alice.call(t, nethttp.MethodGet, page, ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, `"ready"`) {
			t.Errorf("the agent: %s", r)
		}
		cloned(t)
	})

	t.Run("T133c the name is taken: said in words, and the agent stays as it is", func(t *testing.T) {
		r := alice.call(t, nethttp.MethodPost, page+"/start", body("someone/else"))
		if r.code != nethttp.StatusConflict || !strings.Contains(r.body, "works on "+E.repo+" already: give this one another name") {
			t.Errorf("another repository's: %s", r)
		}
	})

	t.Run("T133d Bob can't touch it", func(t *testing.T) {
		for what, r := range map[string]webResp{
			"extends": bob.call(t, nethttp.MethodPost, page+"/extend", `{"ttlSeconds":86400}`),
			"stops":   bob.call(t, nethttp.MethodDelete, page+"?keepWorkspace=false", ""),
			"looks":   bob.call(t, nethttp.MethodGet, page, ""),
		} {
			if r.code != nethttp.StatusNotFound {
				t.Errorf("Bob %s: %s", what, r)
			}
		}
		if s := bob.starting(t, name, func(*webStart) bool { return true }); s != nil {
			t.Errorf("Bob sees Alice's start: %+v", s)
		}
	})

	t.Run("T133e extended", func(t *testing.T) {
		var to struct{ ExpiresAt time.Time }
		r := alice.call(t, nethttp.MethodPost, page+"/extend", `{"ttlSeconds":7200}`)
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &to) != nil || time.Until(to.ExpiresAt) < 110*time.Minute {
			t.Errorf("extend: %s", r)
		}
	})

	t.Run("T133f stopped: her choice about its workspace", func(t *testing.T) {
		if r := E.shIn(t, owner.ns, agent.PodName(name), "touch "+marker); r.exit != 0 {
			t.Fatalf("the work nobody pushed: %s", r.stderr)
		}
		if r := alice.call(t, nethttp.MethodDelete, page, ""); r.code != nethttp.StatusBadRequest {
			t.Errorf("without saying what becomes of it: %s", r)
		}
		if r := alice.call(t, nethttp.MethodDelete, page+"?keepWorkspace=true", ""); r.code != nethttp.StatusOK {
			t.Fatalf("stopping it, the workspace kept: %s", r)
		}
		// At once, its old pod still there.
		start(t)
		up(t)
		if r := E.shIn(t, owner.ns, agent.PodName(name), "test -f "+marker); r.exit != 0 {
			t.Error("the workspace was kept, and the work isn't there")
		}
		if r := alice.call(t, nethttp.MethodDelete, page+"?keepWorkspace=false", ""); r.code != nethttp.StatusOK {
			t.Fatalf("stopping it, the workspace deleted: %s", r)
		}
		start(t)
		up(t)
		cloned(t)
		if r := E.shIn(t, owner.ns, agent.PodName(name), "test -f "+marker); r.exit != 1 {
			t.Errorf("the workspace was deleted, and the work is there: exit %d", r.exit)
		}
		if r := alice.call(t, nethttp.MethodDelete, page+"?keepWorkspace=false", ""); r.code != nethttp.StatusOK {
			t.Fatalf("stopping it at last: %s", r)
		}
		if grant, workspace := downWait(t, owner.ns, name); !grant || !workspace {
			t.Errorf("gone: its grant %v, its workspace %v", grant, workspace)
		}
	})

	t.Run("T133g a run stopped by its owner only", func(t *testing.T) {
		ac := E.agents(t)
		ac.Namespace = owner.ns
		o, r, _ := strings.Cut(E.repo, "/")
		run, err := ac.StartRun(bg(t), agent.RunOptions{Owner: o, Repo: r, Scoped: E.scoped(t, o+"/"+r), Base: name, Command: []string{"sleep", "600"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ac.DownRun(bg(t), run) })
		if r := bob.call(t, nethttp.MethodDelete, "/api/runs/"+run, ""); r.code != nethttp.StatusNotFound {
			t.Errorf("Bob stops it: %s", r)
		}
		if r := alice.call(t, nethttp.MethodDelete, "/api/runs/"+run, ""); r.code != nethttp.StatusOK {
			t.Errorf("Alice stops it: %s", r)
		}
		if _, err := E.kc.BatchV1().Jobs(owner.ns).Get(bg(t), run, metav1.GetOptions{}); err == nil {
			t.Error("its Job is still there")
		}
	})
}
