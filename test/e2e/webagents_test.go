//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
)

// follow opens a stream as the page's EventSource does, and gives its lines until it ends or stop is called.
func (b *browser) follow(t *testing.T, path, lastID string) (lines <-chan string, stop func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(bg(t), 3*time.Minute)
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, webOrigin+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	// Without the 60 seconds of the browser's other calls.
	resp, err := (&nethttp.Client{Transport: b.http.Transport, Jar: b.jar}).Do(req)
	if err != nil {
		cancel()
		t.Fatalf("%s: %v", path, err)
	}
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != nethttp.StatusOK || !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		cancel()
		t.Fatalf("%s: %d %s", path, resp.StatusCode, ct)
	}
	out := make(chan string, 1000)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		for s := bufio.NewScanner(resp.Body); s.Scan(); {
			select {
			case out <- s.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, cancel
}

// waitLine is the first line ok accepts, within d; ended says the stream was over before.
func waitLine(lines <-chan string, d time.Duration, ok func(string) bool) (line string, found, ended bool) {
	for timeout := time.After(d); ; {
		select {
		case l, more := <-lines:
			if !more {
				return "", false, true
			}
			if ok(l) {
				return l, true, false
			}
		case <-timeout:
			return "", false, false
		}
	}
}

// Phase 8, step 9a: the agents' pages (T131). What an agent asks the gateway reaches its owner's page as it happens.
func TestWebAgents(t *testing.T) {
	c := apiConnect(t)
	owner, _ := apiUser(t, c, "e2e-alice", aliceID)
	const name = "t131"
	t.Cleanup(func() { agentDown(t, owner.ns, name) })
	if r := owner.run(t, "", "up", E.repo, "--name", name, "--ttl", "20m"); r.code != 0 {
		t.Fatalf("up as Alice: %s", r)
	}
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	const page = "/api/agents/" + name
	// A placeholder where it has no business. Not a host out of the catalog: the network drops that, and there is no verdict.
	denied := func(t *testing.T, marker string) {
		t.Helper()
		if r := E.shIn(t, owner.ns, agent.PodName(name), "curl -s -m 10 -o /dev/null -w '%{http_code}' -H 'x-api-key: ANGBAND_PH_ANTHROPIC_API_KEY' https://api.github.com/"+marker); r.stdout != "403" {
			t.Fatalf("the control: the placeholder isn't stopped: %s%s, exit %d", r.stdout, r.stderr, r.exit)
		}
	}
	has := func(marker string) func(string) bool {
		return func(l string) bool { return strings.HasPrefix(l, "data:") && strings.Contains(l, marker) }
	}

	t.Run("T131a Alice sees her agent; Bob and a stranger don't", func(t *testing.T) {
		var one struct{ Name, Repository, State string }
		if r := alice.call(t, nethttp.MethodGet, page, ""); r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &one) != nil || one.Name != name || one.Repository != E.repo || one.State != "ready" {
			t.Errorf("Alice's agent: %s", r)
		}
		if r := alice.call(t, nethttp.MethodGet, "/api/agents", ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, `"`+name+`"`) {
			t.Errorf("Alice's list: %s", r)
		}
		if r := bob.call(t, nethttp.MethodGet, "/api/agents", ""); r.code != nethttp.StatusOK || strings.Contains(r.body, `"`+name+`"`) {
			t.Errorf("Bob's list: %s", r)
		}
		for _, path := range []string{page, page + "/decisions"} {
			if r := bob.call(t, nethttp.MethodGet, path, ""); r.code != nethttp.StatusNotFound {
				t.Errorf("Bob, %s: %s", path, r)
			}
			if r := newBrowser(t, c).call(t, nethttp.MethodGet, path, ""); r.code != nethttp.StatusUnauthorized {
				t.Errorf("a stranger, %s: %s", path, r)
			}
		}
	})

	var last string // the id of the last decision seen
	t.Run("T131b a request denied now is on the page now", func(t *testing.T) {
		lines, stop := alice.follow(t, page+"/decisions", "")
		defer stop()
		// Something from the stream first: it is open before the agent asks.
		if _, ok, _ := waitLine(lines, 40*time.Second, func(string) bool { return true }); !ok {
			t.Fatal("an open stream says nothing, not even a ping")
		}
		denied(t, "t131-live")
		var id string
		data, ok, ended := waitLine(lines, 20*time.Second, func(l string) bool {
			if v, is := strings.CutPrefix(l, "id:"); is {
				id = strings.TrimSpace(v)
			}
			// The agent's pod was mapped a moment ago: angband-authz's line about it isn't a request.
			if strings.HasPrefix(l, "data:") && strings.Contains(l, `"host":""`) {
				t.Errorf("a decision without a request: %s", l)
			}
			return has("t131-live")(l)
		})
		if !ok || !strings.Contains(data, `"deny"`) || !strings.Contains(data, "api.github.com") || !strings.Contains(data, `"leak":true`) {
			t.Fatalf("the decision: %q, ended: %v", data, ended)
		}
		// The id may come after the data: an event ends with an empty line.
		waitLine(lines, 5*time.Second, func(l string) bool {
			if v, is := strings.CutPrefix(l, "id:"); is {
				id = strings.TrimSpace(v)
			}
			return l == ""
		})
		if last = id; last == "" {
			t.Error("no id: the browser couldn't say where it was")
		}
	})

	t.Run("T131c opened again, the page misses nothing", func(t *testing.T) {
		denied(t, "t131-missed")
		lines, stop := alice.follow(t, page+"/decisions", last)
		defer stop()
		if _, ok, ended := waitLine(lines, 20*time.Second, has("t131-missed")); !ok {
			t.Errorf("the request made meanwhile isn't there (ended: %v)", ended)
		}
	})

	t.Run("T131d signed out, an open page hears nothing more", func(t *testing.T) {
		lines, stop := alice.follow(t, page+"/decisions", "")
		defer stop()
		if _, ok, _ := waitLine(lines, 40*time.Second, func(string) bool { return true }); !ok {
			t.Fatal("the control: the stream isn't open")
		}
		if r := alice.call(t, nethttp.MethodPost, "/api/logout", ""); r.code != nethttp.StatusOK {
			t.Fatalf("signing out: %s", r)
		}
		if _, _, ended := waitLine(lines, 30*time.Second, func(string) bool { return false }); !ended {
			t.Error("still open")
		}
	})

	t.Run("T131e no browser got an Angband token", func(t *testing.T) {
		for who, b := range map[string]*browser{"Alice": alice, "Bob": bob} {
			if got := b.got.String(); !strings.Contains(got, "__Host-angband-session=") || strings.Contains(got, "ang1.") {
				t.Errorf("%s's browser: an Angband token, or no session at all", who)
			}
		}
	})
}
