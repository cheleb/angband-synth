package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// ExecProtocol is the WebSocket subprotocol of exec (api/exec.md).
const ExecProtocol = "angband.exec.v1"

// The channels of ExecProtocol: a binary frame's first byte.
const (
	ChanStdin      byte = 0
	ChanStdout     byte = 1
	ChanStderr     byte = 2
	ChanResize     byte = 3
	ChanExit       byte = 4
	ChanCloseStdin byte = 5
)

// ExecExit is the payload of an exit frame: the command's code, or why it couldn't run.
type ExecExit struct {
	Code    *int         `json:"code,omitempty"`
	Problem *gen.Problem `json:"problem,omitempty"`
}

// ExecSize is the payload of a resize frame.
type ExecSize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

const (
	execPing     = 30 * time.Second
	execPongWait = 2*execPing + 15*time.Second // two missed pongs
	execWrite    = 30 * time.Second
	execMaxFrame = 1 << 20
)

// ExecInAgent checks everything that can be answered as a problem, then upgrades: the command runs in the agent's
// clone, as the user, relayed between the WebSocket and Kubernetes' exec.
func (s *Server) ExecInAgent(ctx context.Context, req gen.ExecInAgentRequestObject) (gen.ExecInAgentResponseObject, error) {
	p := req.Params
	if len(p.Command) == 0 || p.Command[0] == "" {
		return nil, invalid("command: at least one, not empty")
	}
	for name, v := range map[string]*int{"cols": p.Cols, "rows": p.Rows} {
		if v != nil && (*v < 1 || *v > 10000) {
			return nil, invalid("%s: %d is not in 1–10000", name, *v)
		}
	}
	r := sessionOf(ctx).req
	if !websocket.IsWebSocketUpgrade(r) {
		return nil, invalid("exec is a WebSocket (api/exec.md): ask for an upgrade")
	}
	if !slices.Contains(websocket.Subprotocols(r), ExecProtocol) {
		return nil, invalid("exec speaks the subprotocol %s (api/exec.md): offer it in Sec-WebSocket-Protocol", ExecProtocol)
	}
	st, err := s.agentStatus(ctx, req.Agent)
	if err != nil {
		return nil, err
	}
	if st.Pod != "Ready" {
		return nil, &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: "agent " + req.Agent + " is not ready: " + st.Pod}
	}
	e := execSession{s: s, ctx: ctx, name: req.Agent, command: p.Command,
		tty: p.Tty != nil && *p.Tty, stdin: p.Stdin != nil && *p.Stdin}
	if e.tty && p.Cols != nil && p.Rows != nil {
		e.size = &remotecommand.TerminalSize{Width: uint16(*p.Cols), Height: uint16(*p.Rows)}
	}
	return e, nil
}

type execSession struct {
	s          *Server
	ctx        context.Context
	name       string
	command    []string
	tty, stdin bool
	size       *remotecommand.TerminalSize
}

var execUpgrader = websocket.Upgrader{Subprotocols: []string{ExecProtocol}, ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10}

func (e execSession) VisitExecInAgentResponse(w http.ResponseWriter) error {
	ss := sessionOf(e.ctx)
	conn, err := execUpgrader.Upgrade(w, ss.req, nil)
	if err != nil {
		return nil // the upgrader has answered
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()

	var wmu sync.Mutex
	send := func(ch byte, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(execWrite))
		return conn.WriteMessage(websocket.BinaryMessage, append([]byte{ch}, b...))
	}
	closeWith := func(code int, text string) {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), time.Now().Add(time.Second))
	}

	o := agent.ExecOptions{Command: e.command, TTY: e.tty,
		Stdout: frameWriter{ChanStdout, send}, Stderr: frameWriter{ChanStderr, send}}
	var pw *io.PipeWriter
	if e.stdin {
		var pr *io.PipeReader
		pr, pw = io.Pipe()
		defer pw.Close()
		o.Stdin = pr
	}
	var sizes *sizeQueue
	if e.tty {
		sizes = &sizeQueue{ctx: ctx, c: make(chan remotecommand.TerminalSize, 4)}
		if e.size != nil {
			sizes.push(*e.size)
		}
		o.Size = sizes
	}

	// The client's frames, until it goes away or breaks the protocol: either ends the session.
	conn.SetReadLimit(execMaxFrame)
	_ = conn.SetReadDeadline(time.Now().Add(execPongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(execPongWait)) })
	read := make(chan struct{})
	go func() {
		defer close(read)
		defer cancel()
		stdinOpen := e.stdin
		for {
			mt, b, err := conn.ReadMessage()
			if err != nil {
				if pw != nil {
					pw.CloseWithError(io.ErrUnexpectedEOF)
				}
				return
			}
			if mt != websocket.BinaryMessage || len(b) == 0 {
				closeWith(websocket.CloseProtocolError, "binary frames only")
				return
			}
			switch b[0] {
			case ChanStdin:
				if !stdinOpen {
					closeWith(websocket.CloseProtocolError, "no standard input")
					return
				}
				if len(b) > 1 {
					if _, err := pw.Write(b[1:]); err != nil {
						return
					}
				}
			case ChanCloseStdin:
				if !stdinOpen {
					closeWith(websocket.CloseProtocolError, "no standard input")
					return
				}
				stdinOpen = false
				_ = pw.Close()
			case ChanResize:
				var sz ExecSize
				if err := json.Unmarshal(b[1:], &sz); err != nil || sz.Cols == 0 || sz.Rows == 0 {
					closeWith(websocket.CloseProtocolError, "resize: want {\"cols\": n, \"rows\": n}")
					return
				}
				if sizes != nil {
					sizes.push(remotecommand.TerminalSize{Width: sz.Cols, Height: sz.Rows})
				}
			default:
				closeWith(websocket.CloseProtocolError, "no such channel")
				return
			}
		}
	}()
	go func() {
		t := time.NewTicker(execPing)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(execWrite)); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	code, err := ss.agents.Exec(ctx, e.name, o)
	if ctx.Err() != nil {
		return nil // the client went away, or broke the protocol: no one to tell
	}
	var exit ExecExit
	if err != nil {
		exit.Problem = ptr(e.cutOff(err).body())
	} else {
		exit.Code = &code
	}
	b, _ := json.Marshal(exit)
	if send(ChanExit, b) == nil {
		closeWith(websocket.CloseNormalClosure, "")
		select { // the client's close, answering ours
		case <-read:
		case <-time.After(time.Second):
		}
	}
	return nil
}

// cutOff is why a command couldn't run, or stopped without an exit code: the agent is gone, or something between
// isn't answering.
func (e execSession) cutOff(err error) *Problem {
	path := sessionOf(e.ctx).req.URL.Path
	if _, gone := e.s.agentStatus(e.ctx, e.name); gone != nil {
		if p := e.s.problemOf(path, gone); p != nil && p.Code == gen.NotFound {
			return p
		}
	}
	if p := e.s.problemOf(path, err); p != nil && (p.Code == gen.Forbidden || p.Code == gen.NotFound) {
		return p
	}
	e.s.Log.Info("exec: cut off", "agent", e.name, "err", err)
	return &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "the command was cut off before it ended: try again"}
}

// frameWriter sends what it's given as frames of one channel.
type frameWriter struct {
	ch   byte
	send func(byte, []byte) error
}

func (f frameWriter) Write(b []byte) (int, error) {
	for rest := b; len(rest) > 0; {
		n := min(len(rest), execMaxFrame-1)
		if err := f.send(f.ch, rest[:n]); err != nil {
			return len(b) - len(rest), err
		}
		rest = rest[n:]
	}
	return len(b), nil
}

// sizeQueue gives Kubernetes the terminal's sizes, newest first if it falls behind.
type sizeQueue struct {
	ctx context.Context
	c   chan remotecommand.TerminalSize
}

func (q *sizeQueue) push(s remotecommand.TerminalSize) {
	for {
		select {
		case q.c <- s:
			return
		default:
			select { // full: drop the oldest
			case <-q.c:
			default:
			}
		}
	}
}

func (q *sizeQueue) Next() *remotecommand.TerminalSize {
	select {
	case s := <-q.c:
		return &s
	case <-q.ctx.Done():
		return nil
	}
}

