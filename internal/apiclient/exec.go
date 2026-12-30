package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/execproto"
)

// Exec runs a command in the agent over angband.exec.v1 and returns its exit code: standard input until it ends
// (then close-stdin), the terminal's sizes with TTY, output and error as they come.
func (c *Client) Exec(ctx context.Context, name string, o agent.ExecOptions) (int, error) {
	q := url.Values{"command": o.Command}
	if o.Harness {
		q = url.Values{"harness": {"true"}}
	}
	if o.TTY {
		q.Set("tty", "true")
	}
	if o.Stdin != nil {
		q.Set("stdin", "true")
	}
	u := "wss" + strings.TrimPrefix(c.Base, "https") + "/v1/agents/" + url.PathEscape(name) + "/exec?" + q.Encode()
	h := http.Header{}
	if c.Agent != "" {
		h.Set("Angband-Client", c.Agent)
	}
	if c.Token != "" {
		h.Set("Authorization", "Bearer "+c.Token)
	}
	d := websocket.Dialer{NetDialContext: c.dial, TLSClientConfig: c.tls, Subprotocols: []string{execproto.Protocol},
		HandshakeTimeout: 30 * time.Second, ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10}
	conn, resp, err := d.DialContext(ctx, u, h)
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			var g gen.Problem
			if json.Unmarshal(b, &g) == nil && g.Code != "" {
				return 0, problemFrom(g)
			}
			return 0, fmt.Errorf("angband-api at %s: exec: %s", c.Base, resp.Status)
		}
		return 0, fmt.Errorf("angband-api at %s: exec: %w", c.Base, err)
	}
	defer conn.Close()
	if conn.Subprotocol() != execproto.Protocol {
		return 0, fmt.Errorf("angband-api at %s doesn't speak %s", c.Base, execproto.Protocol)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // the caller's end ends the session
		<-ctx.Done()
		_ = conn.Close()
	}()

	var wmu sync.Mutex
	send := func(ch byte, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return conn.WriteMessage(websocket.BinaryMessage, append([]byte{ch}, b...))
	}
	if o.TTY && o.Size != nil {
		go func() {
			for {
				s := o.Size.Next()
				if s == nil || ctx.Err() != nil {
					return
				}
				b, _ := json.Marshal(execproto.Size{Cols: s.Width, Rows: s.Height})
				if send(execproto.Resize, b) != nil {
					return
				}
			}
		}()
	}
	if o.Stdin != nil {
		go func() {
			buf := make([]byte, 32<<10)
			for {
				n, err := o.Stdin.Read(buf)
				if n > 0 && send(execproto.Stdin, buf[:n]) != nil {
					return
				}
				if err != nil {
					_ = send(execproto.CloseStdin, nil)
					return
				}
			}
		}()
	}
	for {
		mt, b, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			return 0, fmt.Errorf("exec in agent %s: the session ended without an exit code: %w", name, err)
		}
		if mt != websocket.BinaryMessage || len(b) == 0 {
			return 0, fmt.Errorf("exec in agent %s: angband-api sent a frame against %s", name, execproto.Protocol)
		}
		var w io.Writer
		switch b[0] {
		case execproto.Stdout:
			w = o.Stdout
		case execproto.Stderr:
			w = o.Stderr
		case execproto.Exit:
			var x execproto.ExitFrame
			if err := json.Unmarshal(b[1:], &x); err != nil {
				return 0, fmt.Errorf("exec in agent %s: its exit: %w", name, err)
			}
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
			switch {
			case x.Problem != nil:
				return 0, problemFrom(*x.Problem)
			case x.Code != nil:
				return *x.Code, nil
			}
			return 0, errors.New("exec in agent " + name + ": an exit without a code")
		default:
			return 0, fmt.Errorf("exec in agent %s: a frame on channel %s", name, strconv.Itoa(int(b[0])))
		}
		if w != nil {
			if _, err := w.Write(b[1:]); err != nil {
				return 0, err
			}
		}
	}
}
