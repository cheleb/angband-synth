//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/execproto"
)

// angband-api's actions (plans/phase-8-api-and-web.md, step 3): T120. What the CLI does, through the API, as the
// user: start an agent (its steps as events), extend, check, exec (the WebSocket of api/exec.md), a run's output,
// stopping it, deleting the agent. Bob reaches none of Alice's.

type sseEvent struct {
	name string
	data []byte
}

// upStream starts an agent with its steps as server-sent events, and returns them all.
func (c *apiConn) upStream(t *testing.T, tok, name string, body gen.AgentStart) (int, []sseEvent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(bg(t), 5*time.Minute)
	defer cancel()
	b, _ := json.Marshal(body)
	req, _ := nethttp.NewRequestWithContext(ctx, nethttp.MethodPut, c.base+"/agents/"+name, bytes.NewReader(b))
	req.Header.Set("Angband-Client", apiClient)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := (&nethttp.Client{Transport: c.tr}).Do(req) // no timeout but ctx's: a start takes minutes
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []sseEvent
	var cur sseEvent
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			cur.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			cur.data = []byte(strings.TrimPrefix(line, "data: "))
		case line == "" && cur.name != "":
			out = append(out, cur)
			t.Logf("event %s: %s", cur.name, cur.data)
			cur = sseEvent{}
		}
	}
	return resp.StatusCode, out
}

type execResult struct {
	stdout, stderr string
	exit           execproto.ExitFrame
	handshake      int // the HTTP status, when the upgrade was refused
}

// exec runs a command in an agent over angband.exec.v1: resizes first, then (with stdin) the input given and
// close-stdin, except with a terminal, where the end of input is a hang-up: the command must end by itself.
func (c *apiConn) exec(t *testing.T, tok, name string, q url.Values, stdin []byte, resizes ...execproto.Size) execResult {
	t.Helper()
	d := websocket.Dialer{NetDialContext: c.tr.DialContext, TLSClientConfig: c.tr.TLSClientConfig,
		Subprotocols: []string{execproto.Protocol}, HandshakeTimeout: 30 * time.Second}
	h := nethttp.Header{"Authorization": {"Bearer " + tok}, "Angband-Client": {apiClient}}
	u := "wss://" + apiName + "/v1/agents/" + name + "/exec?" + q.Encode()
	conn, resp, err := d.DialContext(bg(t), u, h)
	if err != nil {
		if resp != nil {
			return execResult{handshake: resp.StatusCode}
		}
		t.Fatalf("exec: %v", err)
	}
	defer conn.Close()
	if conn.Subprotocol() != execproto.Protocol {
		t.Fatalf("the server answers the subprotocol %q", conn.Subprotocol())
	}
	frame := func(ch byte, b []byte) {
		if err := conn.WriteMessage(websocket.BinaryMessage, append([]byte{ch}, b...)); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range resizes {
		b, _ := json.Marshal(r)
		frame(execproto.Resize, b)
	}
	if q.Get("stdin") == "true" {
		frame(execproto.Stdin, stdin)
		if q.Get("tty") != "true" {
			frame(execproto.CloseStdin, nil)
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Minute))
	var res execResult
	var out, errb strings.Builder
	for {
		mt, b, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("the session closed without an exit frame: %v (stdout %q)", err, out.String())
		}
		if mt != websocket.BinaryMessage || len(b) == 0 {
			t.Fatalf("a frame that isn't binary, or empty: %d %q", mt, b)
		}
		switch b[0] {
		case execproto.Stdout:
			out.Write(b[1:])
		case execproto.Stderr:
			errb.Write(b[1:])
		case execproto.Exit:
			if err := json.Unmarshal(b[1:], &res.exit); err != nil {
				t.Fatalf("exit: %v: %s", err, b[1:])
			}
			res.stdout, res.stderr = out.String(), errb.String()
			// The server closes with 1000 after the exit frame.
			_, _, err := conn.ReadMessage()
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
				t.Errorf("after exit, want a normal close: %v", err)
			}
			return res
		default:
			t.Fatalf("a frame on channel %d", b[0])
		}
	}
}

func TestAPIActions(t *testing.T) {
	c := apiConnect(t)
	_, _ = chartUser(t, "e2e-alice", aliceID)
	_, _ = chartUser(t, "e2e-bob", bobID)
	aliceNS := "angband-u-" + aliceID
	const name = "t120"
	aliceTok := c.token(t, "e2e-alice", aliceID)
	bobTok := c.token(t, "e2e-bob", bobID)
	aliceAgents := &agent.Client{KC: E.kc, Dyn: E.dyn, REST: E.cfg, Namespace: aliceNS}
	t.Cleanup(func() { _ = aliceAgents.Down(bg(t), name, false) })
	_, repo, _ := strings.Cut(E.repo, "/")

	t.Run("T120a Alice starts an agent through the API, its steps as events", func(t *testing.T) {
		code, evs := c.upStream(t, aliceTok, name, gen.AgentStart{Repository: E.repo, TtlSeconds: new(1200)})
		if code != nethttp.StatusOK || len(evs) == 0 {
			t.Fatalf("up: %d, %d events", code, len(evs))
		}
		last := evs[len(evs)-1]
		if last.name != "done" {
			t.Fatalf("the last event: %s %s", last.name, last.data)
		}
		var a gen.Agent
		if err := json.Unmarshal(last.data, &a); err != nil || a.Name != name || a.State != gen.AgentStateReady || a.Grant.State != gen.GrantStateAccepted {
			t.Errorf("done: %v %s", err, last.data)
		}
		var msgs []string
		for _, e := range evs[:len(evs)-1] {
			var p gen.Progress
			if e.name != "progress" || json.Unmarshal(e.data, &p) != nil {
				t.Errorf("before done, an event %s %s", e.name, e.data)
			}
			msgs = append(msgs, p.Message)
		}
		for _, want := range []string{"grant " + name + ":", "agent " + name + ": created", "contract version", "agent " + name + " up:"} {
			if !slices.ContainsFunc(msgs, func(m string) bool { return strings.Contains(m, want) }) {
				t.Errorf("no step %q in %q", want, msgs)
			}
		}
	})

	t.Run("T120b asking again resumes, harmlessly; the name is the repository's", func(t *testing.T) {
		r := c.callLong(t, nethttp.MethodPut, "/agents/"+name, aliceTok, gen.AgentStart{Repository: E.repo})
		if a := decode[gen.Agent](t, r); r.code != nethttp.StatusOK || a.State != gen.AgentStateReady {
			t.Errorf("up again: %s", r)
		}
		// Another repository the App reaches, which Alice writes: an unreachable one is refused first (step 13a).
		if r := c.call(t, nethttp.MethodPut, "/agents/"+name, aliceTok, gen.AgentStart{Repository: E.otherRepo()}); r.code != nethttp.StatusConflict || r.problem() != "name_taken" {
			t.Errorf("another repository: %s", r)
		}
	})

	t.Run("T120c extend and check", func(t *testing.T) {
		r := c.call(t, nethttp.MethodPost, "/agents/"+name+"/extend", aliceTok, gen.Extension{TtlSeconds: 3600})
		if ex := decode[gen.Expiry](t, r); r.code != nethttp.StatusOK || time.Until(ex.ExpiresAt) < 59*time.Minute {
			t.Errorf("extend: %s", r)
		}
		r = c.callLong(t, nethttp.MethodGet, "/agents/"+name+"/check", aliceTok, nil)
		if cc := decode[gen.ContractCheck](t, r); r.code != nethttp.StatusOK || !cc.Passed || len(cc.Rules) < 2 {
			t.Errorf("check: %s", r)
		}
	})

	t.Run("T120d exec: input, output, error and the exit code, in the clone", func(t *testing.T) {
		q := url.Values{"command": {"sh", "-c", `pwd; cat; echo oops >&2; exit 3`}, "stdin": {"true"}}
		res := c.exec(t, aliceTok, name, q, []byte("hello from the API\n"))
		if res.exit.Code == nil || *res.exit.Code != 3 || res.stdout != agent.WorkspaceDir+"/"+repo+"\nhello from the API\n" || res.stderr != "oops\n" {
			t.Errorf("exec: exit %+v, stdout %q, stderr %q", res.exit, res.stdout, res.stderr)
		}
		// A terminal: its first size from the query, then a resize. Kubernetes applies a size beside the command, not
		// before it starts: the command waits a little.
		q = url.Values{"command": {"sh", "-c", `sleep 2; stty size`}, "tty": {"true"}, "cols": {"100"}, "rows": {"30"}}
		if res := c.exec(t, aliceTok, name, q, nil); deref(res.exit.Code) != 0 || strings.TrimSpace(res.stdout) != "30 100" {
			t.Errorf("a terminal's first size: exit %v %+v, stdout %q", deref(res.exit.Code), res.exit.Problem, res.stdout)
		}
		if res := c.exec(t, aliceTok, name, q, nil, execproto.Size{Cols: 120, Rows: 40}); deref(res.exit.Code) != 0 || strings.TrimSpace(res.stdout) != "40 120" {
			t.Errorf("a terminal resized: exit %v %+v, stdout %q", deref(res.exit.Code), res.exit.Problem, res.stdout)
		}
	})

	t.Run("T120d2 a frame against the protocol closes the session with 1002", func(t *testing.T) {
		d := websocket.Dialer{NetDialContext: c.tr.DialContext, TLSClientConfig: c.tr.TLSClientConfig, Subprotocols: []string{execproto.Protocol}}
		h := nethttp.Header{"Authorization": {"Bearer " + aliceTok}, "Angband-Client": {apiClient}}
		conn, _, err := d.DialContext(bg(t), "wss://"+apiName+"/v1/agents/"+name+"/exec?command=sleep&command=30", h)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		// Standard input, when the session said it has none.
		if err := conn.WriteMessage(websocket.BinaryMessage, []byte{execproto.Stdin, 'x'}); err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		for {
			_, b, err := conn.ReadMessage()
			if err != nil {
				if !websocket.IsCloseError(err, websocket.CloseProtocolError) {
					t.Errorf("want a close 1002: %v", err)
				}
				return
			}
			if len(b) > 0 && b[0] == execproto.Exit {
				t.Errorf("an exit frame: %s", b[1:])
			}
		}
	})

	t.Run("T120e Bob reaches none of Alice's agent", func(t *testing.T) {
		if res := c.exec(t, bobTok, name, url.Values{"command": {"id"}}, nil); res.handshake != nethttp.StatusNotFound {
			t.Errorf("Bob's exec into Alice's agent: %+v", res)
		}
		for _, x := range []struct {
			method, path string
			body         any
		}{
			{nethttp.MethodPost, "/agents/" + name + "/extend", gen.Extension{TtlSeconds: 3600}},
			{nethttp.MethodGet, "/agents/" + name + "/check", nil},
			{nethttp.MethodDelete, "/agents/" + name, nil},
		} {
			if r := c.call(t, x.method, x.path, bobTok, x.body); r.code != nethttp.StatusNotFound {
				t.Errorf("Bob %s %s: %s", x.method, x.path, r)
			}
		}
		// Bob's own name, the same: his own agent, in his namespace, not Alice's (refused before it starts: no profile).
		if r := c.call(t, nethttp.MethodPut, "/agents/"+name, bobTok, gen.AgentStart{Repository: E.repo, Profile: new("none")}); r.code != nethttp.StatusBadRequest {
			t.Errorf("Bob's start with no such profile: %s", r)
		}
	})

	t.Run("T120f a run's output, followed; then stopped", func(t *testing.T) {
		owner, repo, _ := strings.Cut(E.repo, "/")
		run, err := aliceAgents.StartRun(bg(t), agent.RunOptions{Owner: owner, Repo: repo, Scoped: E.scoped(t, owner+"/"+repo), Base: "t120",
			Command: []string{"sh", "-c", "echo first; sleep 3; echo last"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = aliceAgents.DownRun(bg(t), run) })
		r := c.callLong(t, nethttp.MethodGet, "/runs/"+run+"/output?follow=true", aliceTok, nil)
		if r.code != nethttp.StatusOK || !strings.Contains(string(r.body), "first\n") || !strings.Contains(string(r.body), "last\n") {
			t.Errorf("output, followed: %s", r)
		}
		if r := c.call(t, nethttp.MethodGet, "/runs/"+run+"/output", bobTok, nil); r.code != nethttp.StatusNotFound {
			t.Errorf("Bob reads Alice's run: %s", r)
		}
		if r := c.call(t, nethttp.MethodDelete, "/runs/"+run, bobTok, nil); r.code != nethttp.StatusNotFound {
			t.Errorf("Bob stops Alice's run: %s", r)
		}
		if r := c.callLong(t, nethttp.MethodDelete, "/runs/"+run, aliceTok, nil); r.code != nethttp.StatusNoContent {
			t.Errorf("Alice stops her run: %s", r)
		}
		if _, err := E.kc.BatchV1().Jobs(aliceNS).Get(bg(t), run, metav1.GetOptions{}); err == nil {
			t.Error("the run's Job is still there")
		}
	})

	t.Run("T120g Alice deletes her agent; its grant is gone when the API answers", func(t *testing.T) {
		if r := c.callLong(t, nethttp.MethodDelete, "/agents/"+name, aliceTok, nil); r.code != nethttp.StatusNoContent {
			t.Fatalf("down: %s", r)
		}
		if _, err := E.dyn.Resource(agent.GrantGVR).Namespace(aliceNS).Get(bg(t), name, metav1.GetOptions{}); err == nil {
			t.Error("the grant is still there")
		}
		if r := c.call(t, nethttp.MethodGet, "/agents/"+name, aliceTok, nil); r.code != nethttp.StatusNotFound {
			t.Errorf("the agent, after down: %s", r)
		}
	})
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// callLong is call with minutes to answer (a start, a check, a followed output, a down).
func (c *apiConn) callLong(t *testing.T, method, path, token string, body any) apiResp {
	t.Helper()
	long := *c
	long.http = &nethttp.Client{Transport: c.tr, Timeout: 5 * time.Minute}
	return long.call(t, method, path, token, body)
}
