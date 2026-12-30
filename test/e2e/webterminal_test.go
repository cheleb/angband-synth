//go:build e2e

package e2e

import (
	"encoding/json"
	nethttp "net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/execproto"
)

// terminal opens the web UI's terminal (step 10c) as its page does: through the ingress gateway, with the browser's
// cookie, an Origin, and angband.exec.v1. Refused before the upgrade, it returns the HTTP status.
func (b *browser) terminal(t *testing.T, c *apiConn, name, origin string, q url.Values) (*websocket.Conn, int) {
	t.Helper()
	d := websocket.Dialer{NetDialContext: c.tr.DialContext, TLSClientConfig: c.tr.TLSClientConfig, Jar: b.jar,
		Subprotocols: []string{execproto.Protocol}, HandshakeTimeout: 30 * time.Second}
	h := nethttp.Header{}
	if origin != "" {
		h.Set("Origin", origin)
	}
	conn, resp, err := d.DialContext(bg(t), "wss://web.angband-e2e.test/api/agents/"+name+"/terminal?"+q.Encode(), h)
	if err != nil {
		if resp != nil {
			return nil, resp.StatusCode
		}
		t.Fatalf("the terminal: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if conn.Subprotocol() != execproto.Protocol {
		t.Fatalf("the web UI answers the subprotocol %q", conn.Subprotocol())
	}
	return conn, nethttp.StatusSwitchingProtocols
}

type termRead struct {
	out    string
	exit   *execproto.ExitFrame
	closed *websocket.CloseError // how it closed, when it did
}

// typeIn sends what the person types; readUntil reads the terminal until enough of it, an exit, or the end.
func typeIn(t *testing.T, conn *websocket.Conn, ch byte, b []byte) {
	t.Helper()
	if err := conn.WriteMessage(websocket.BinaryMessage, append([]byte{ch}, b...)); err != nil {
		t.Fatal(err)
	}
}

func readUntil(t *testing.T, conn *websocket.Conn, d time.Duration, enough func(string) bool) termRead {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(d))
	var r termRead
	for {
		mt, b, err := conn.ReadMessage()
		if err != nil {
			if ce, ok := err.(*websocket.CloseError); ok {
				r.closed = ce
			} else {
				t.Logf("reading the terminal: %v", err)
			}
			return r
		}
		if mt != websocket.BinaryMessage || len(b) == 0 {
			t.Fatalf("a frame that isn't binary, or empty: %d %q", mt, b)
		}
		switch b[0] {
		case execproto.Stdout, execproto.Stderr:
			r.out += string(b[1:])
			if enough(r.out) {
				return r
			}
		case execproto.Exit:
			r.exit = &execproto.ExitFrame{}
			if err := json.Unmarshal(b[1:], r.exit); err != nil {
				t.Fatalf("exit: %v: %s", err, b[1:])
			}
		default:
			t.Fatalf("a frame on channel %d", b[0])
		}
	}
}

func TestWebTerminal(t *testing.T) {
	c := apiConnect(t)
	owner, _ := apiUser(t, c, "e2e-alice", aliceID)
	const name = "t134"
	t.Cleanup(func() { agentDown(t, owner.ns, name) })
	if r := owner.run(t, "", "up", E.repo, "--name", name, "--ttl", "20m"); r.code != 0 {
		t.Fatalf("up as Alice: %s", r)
	}
	alice, bob, stranger := newBrowser(t, c), newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	shell := url.Values{"command": {"bash"}, "cols": {"100"}, "rows": {"30"}}

	t.Run("T134a Alice types a command and reads its answer and exit code; the size follows the window", func(t *testing.T) {
		conn, code := alice.terminal(t, c, name, webOrigin, shell)
		if conn == nil {
			t.Fatalf("Alice's terminal: %d", code)
		}
		typeIn(t, conn, execproto.Stdin, []byte("echo t134-$((6*7))\r"))
		if r := readUntil(t, conn, time.Minute, func(s string) bool { return strings.Contains(s, "t134-42") }); !strings.Contains(r.out, "t134-42") {
			t.Fatalf("the answer: %q, exit %v, closed %v", r.out, r.exit, r.closed)
		}
		size := func(want string) {
			t.Helper()
			// A size applies beside the command (api/exec.md): ask again until it shows.
			for range 10 {
				typeIn(t, conn, execproto.Stdin, []byte("stty size\r"))
				if r := readUntil(t, conn, 3*time.Second, func(s string) bool { return strings.Contains(s, want) }); strings.Contains(r.out, want) {
					return
				}
			}
			t.Errorf("the size never became %q", want)
		}
		size("30 100")
		b, _ := json.Marshal(execproto.Size{Cols: 120, Rows: 40})
		typeIn(t, conn, execproto.Resize, b)
		size("40 120")
		typeIn(t, conn, execproto.Stdin, []byte("exit 3\r"))
		r := readUntil(t, conn, time.Minute, func(string) bool { return false })
		if r.exit == nil || r.exit.Code == nil || *r.exit.Code != 3 {
			t.Errorf("the exit: %+v", r.exit)
		}
		if r.closed == nil || r.closed.Code != websocket.CloseNormalClosure {
			t.Errorf("after the exit, want a normal close: %v", r.closed)
		}
	})

	t.Run("T134b Bob, a stranger, and another site's page are refused", func(t *testing.T) {
		conn, code := bob.terminal(t, c, name, webOrigin, shell)
		if conn == nil {
			t.Fatalf("Bob's terminal: refused before the upgrade, %d: want the problem as an exit frame", code)
		}
		r := readUntil(t, conn, time.Minute, func(string) bool { return false })
		if r.exit == nil || r.exit.Problem == nil || r.exit.Problem.Status != nethttp.StatusNotFound || r.out != "" {
			t.Errorf("Bob on Alice's agent: exit %+v, output %q", r.exit, r.out)
		}
		if _, code := stranger.terminal(t, c, name, webOrigin, shell); code != nethttp.StatusUnauthorized {
			t.Errorf("a stranger: %d", code)
		}
		for _, origin := range []string{"https://evil.test", "null", ""} {
			if _, code := alice.terminal(t, c, name, origin, shell); code != nethttp.StatusForbidden {
				t.Errorf("Alice's cookie from the Origin %q: %d", origin, code)
			}
		}
	})

	t.Run("T134c only the terminal's page lets styles be written", func(t *testing.T) {
		page := alice.call(t, nethttp.MethodGet, "/terminal/"+name, "")
		if page.code != nethttp.StatusOK || !strings.Contains(page.body, "terminal") ||
			!strings.Contains(page.hdr.Get("Content-Security-Policy"), "style-src 'self' 'unsafe-inline'") {
			t.Errorf("the terminal's page: %d %q", page.code, page.hdr.Get("Content-Security-Policy"))
		}
		if p := alice.call(t, nethttp.MethodGet, "/agents/"+name, "").hdr.Get("Content-Security-Policy"); p == "" || strings.Contains(p, "unsafe-inline") {
			t.Errorf("the agent's page: %q", p)
		}
	})

	t.Run("T134d signed out, it closes", func(t *testing.T) {
		conn, code := alice.terminal(t, c, name, webOrigin, shell)
		if conn == nil {
			t.Fatalf("Alice's terminal: %d", code)
		}
		typeIn(t, conn, execproto.Stdin, []byte("echo t134-$((7*7))\r"))
		if r := readUntil(t, conn, time.Minute, func(s string) bool { return strings.Contains(s, "t134-49") }); !strings.Contains(r.out, "t134-49") {
			t.Fatalf("before signing out: %q", r.out)
		}
		if r := alice.call(t, nethttp.MethodPost, "/api/logout", ""); r.code >= 300 {
			t.Fatalf("signing out: %s", r)
		}
		start := time.Now()
		r := readUntil(t, conn, 20*time.Second, func(string) bool { return false })
		if r.closed == nil || r.closed.Code != websocket.ClosePolicyViolation {
			t.Errorf("signed out: closed %v", r.closed)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("closed after %s", d)
		}
	})
}

// The web UI opens the harness an agent runs, whatever its program's name, and shows which one (plans/agent-harness.md,
// step C).
func TestWebHarness(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the images are built for kind")
	}
	c := apiConnect(t)
	owner, _ := apiUser(t, c, "e2e-alice", aliceID)
	const name = "t167"
	t.Cleanup(func() { agentDown(t, owner.ns, name) })
	if r := owner.run(t, "", "up", E.repo, "--name", name, "--profile", "both-antigravity", "--ttl", "10m"); r.code != 0 {
		t.Fatalf("up as Alice: %s", r)
	}
	alice := newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	harness := url.Values{"harness": {"true"}, "cols": {"100"}, "rows": {"30"}}
	open := func(t *testing.T) termRead {
		t.Helper()
		conn, code := alice.terminal(t, c, name, webOrigin, harness)
		if conn == nil {
			t.Fatalf("Alice's terminal: %d", code)
		}
		return readUntil(t, conn, time.Minute, func(string) bool { return false })
	}
	recorded := func(t *testing.T) string {
		t.Helper()
		var a struct{ Harness string }
		r := alice.call(t, nethttp.MethodGet, "/api/agents/"+name, "")
		if err := json.Unmarshal([]byte(r.body), &a); r.code != nethttp.StatusOK || err != nil {
			t.Fatalf("the agent: %s, %v", r, err)
		}
		return a.Harness
	}

	t.Run("T167a an agent on antigravity: the page is told so, and opens its program", func(t *testing.T) {
		if h := recorded(t); h != "antigravity" {
			t.Errorf("the harness: %q", h)
		}
		if r := open(t); !strings.Contains(r.out, "e2e-agy in /workspace/") || r.exit == nil || r.exit.Code == nil || *r.exit.Code != 0 {
			t.Errorf("opened: %q, exit %+v", r.out, r.exit)
		}
	})

	t.Run("T167b with no record: none to offer, and the terminal says why", func(t *testing.T) {
		patch := []byte(`{"metadata":{"annotations":{"` + agent.AnnotationHarness + `":null}}}`)
		if _, err := E.kc.AppsV1().StatefulSets(owner.ns).Patch(bg(t), agent.StatefulSetName(name), types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		if h := recorded(t); h != "" {
			t.Errorf("the harness: %q", h)
		}
		r := open(t)
		if r.exit == nil || r.exit.Problem == nil || r.exit.Problem.Status != nethttp.StatusConflict ||
			!strings.Contains(r.exit.Problem.Title, "before Angband recorded harnesses") {
			t.Errorf("opened: %q, exit %+v", r.out, r.exit)
		}
	})
}
