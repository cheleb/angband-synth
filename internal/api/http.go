package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Problem is an error as the API answers it (RFC 9457), and an error handlers return.
type Problem struct {
	Status int
	Code   gen.ProblemCode
	Detail string
	// Account is the GitHub account that logged in and isn't a user (not_a_user), for it to ask to join.
	Account *GitHubUser
}

func (p *Problem) Error() string { return string(p.Code) + ": " + p.Detail }

func (p *Problem) body() gen.Problem {
	b := gen.Problem{Status: p.Status, Code: p.Code, Title: http.StatusText(p.Status)}
	if p.Detail != "" {
		b.Detail = &p.Detail
	}
	if p.Account != nil {
		b.Account = &gen.GitHubAccount{Github: p.Account.Login, GithubId: p.Account.ID}
	}
	return b
}

func writeProblem(w http.ResponseWriter, p *Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p.body())
}

// badRequest: a request the generated code couldn't read (a parameter, the body).
func (s *Server) badRequest(w http.ResponseWriter, _ *http.Request, err error) {
	writeProblem(w, &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: err.Error()})
}

// failed answers an error a handler returned.
func (s *Server) failed(w http.ResponseWriter, r *http.Request, err error) {
	if p := s.problemOf(r.URL.Path, err); p != nil {
		writeProblem(w, p)
	}
}

// problemOf is how the API answers an error, nil if there's no one to answer (the client went away). Kubernetes'
// refusals are the user's (RBAC is the boundary): they become forbidden or not found, without Kubernetes' wording. An
// agent.Refusal says what to do, in its own words. Anything else is ours, logged, and internal.
func (s *Server) problemOf(path string, err error) *Problem {
	var p *Problem
	switch {
	case errors.As(err, &p):
		return p
	case errors.Is(err, context.Canceled):
		return nil
	case apierrors.IsForbidden(err):
		s.Log.Info("forbidden", "path", path, "err", err)
		return &Problem{Status: http.StatusForbidden, Code: gen.Forbidden, Detail: "you may not do this"}
	case apierrors.IsNotFound(err):
		return &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "not found"}
	}
	if r, ok := agent.RefusalOf(err); ok {
		s.Log.Info("refused", "path", path, "err", err)
		switch r.Kind {
		case agent.Invalid:
			return &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: r.Msg}
		case agent.Taken:
			return &Problem{Status: http.StatusConflict, Code: gen.NameTaken, Detail: r.Msg}
		case agent.Refused, agent.NotInstalled:
			return &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: r.Msg}
		case agent.Unavailable:
			return &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: r.Msg}
		case agent.TooSlow:
			return &Problem{Status: http.StatusGatewayTimeout, Code: gen.Timeout, Detail: r.Msg}
		}
	}
	switch {
	case apierrors.IsTimeout(err), apierrors.IsServerTimeout(err), errors.Is(err, context.DeadlineExceeded):
		return &Problem{Status: http.StatusGatewayTimeout, Code: gen.Timeout, Detail: "the cluster took too long: try again"}
	default:
		s.Log.Error("internal", "path", path, "err", err)
		return &Problem{Status: http.StatusInternalServerError, Code: gen.Internal, Detail: "angband-api failed: see its logs"}
	}
}

// decisionStream is a followed agent's decisions, as server-sent events: the backlog, then each new one, until the
// client goes away. A comment every 30 s keeps proxies from closing a quiet stream.
type decisionStream struct {
	ctx     context.Context
	backlog []agent.Decision
	follow  func(context.Context, func(agent.Decision)) error
	log     *slog.Logger
}

func (d decisionStream) VisitListDecisionsResponse(w http.ResponseWriter) error {
	ctx, ev := startEvents(d.ctx, w)
	defer ev.close()
	for _, x := range d.backlog {
		ev.event("decision", DecisionOf(x))
	}
	ev.write([]byte(": following\n\n"))
	if err := d.follow(ctx, func(x agent.Decision) { ev.event("decision", DecisionOf(x)) }); err != nil && ctx.Err() == nil {
		d.log.Error("decisions: follow", "err", err)
		ev.event("error", (&Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable}).body())
	}
	return nil
}

// events writes server-sent events, one at a time, each flushed. A comment every 30 s keeps proxies from closing a
// quiet stream. A write that fails (the client went away) cancels the context startEvents returns.
type events struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	rc     *http.ResponseController
	cancel context.CancelFunc
	closed bool
}

// startEvents answers 200 text/event-stream; its context ends when the client goes away or close is called.
func startEvents(ctx context.Context, w http.ResponseWriter) (context.Context, *events) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	ctx, cancel := context.WithCancel(ctx)
	e := &events{w: w, rc: http.NewResponseController(w), cancel: cancel}
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				e.write([]byte(": ping\n\n"))
			}
		}
	}()
	return ctx, e
}

func (e *events) write(b []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	if _, err := e.w.Write(b); err != nil {
		e.cancel()
		return
	}
	if err := e.rc.Flush(); err != nil {
		e.cancel()
	}
}

func (e *events) event(name string, v any) {
	b, _ := json.Marshal(v)
	e.write([]byte("event: " + name + "\ndata: " + string(b) + "\n\n"))
}

// close stops the pings. Called before the handler returns: nothing writes after.
func (e *events) close() {
	e.cancel()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
}

type logKey struct{}

type logHolder struct{ user string }

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Hijack hands the connection over (a WebSocket), and records it as 101 for the access log.
func (s *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(s.ResponseWriter).Hijack()
	if err == nil && s.status == 0 {
		s.status = http.StatusSwitchingProtocols
	}
	return c, rw, err
}

// Unwrap lets http.ResponseController reach the connection (Flush, for streams).
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// accessLog logs each call: the operation, the user, the status and how long. Never a token or a body.
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, h := time.Now(), &logHolder{}
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), logKey{}, h)))
		s.Log.Info("call", "method", r.Method, "path", r.URL.Path, "user", h.user, "status", sw.status,
			"ms", time.Since(start).Milliseconds(), "client", r.Header.Get("Angband-Client"))
	})
}
