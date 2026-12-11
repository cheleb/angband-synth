package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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
}

func (p *Problem) Error() string { return string(p.Code) + ": " + p.Detail }

func writeProblem(w http.ResponseWriter, p *Problem) {
	body := gen.Problem{Status: p.Status, Code: p.Code, Title: http.StatusText(p.Status)}
	if p.Detail != "" {
		body.Detail = &p.Detail
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(body)
}

// badRequest: a request the generated code couldn't read (a parameter, the body).
func (s *Server) badRequest(w http.ResponseWriter, _ *http.Request, err error) {
	writeProblem(w, &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: err.Error()})
}

// failed answers an error a handler returned. Kubernetes' refusals are the user's (RBAC is the boundary): they
// become forbidden or not found, without Kubernetes' wording. Anything else is ours, logged, and internal.
func (s *Server) failed(w http.ResponseWriter, r *http.Request, err error) {
	var p *Problem
	switch {
	case errors.As(err, &p):
	case errors.Is(err, context.Canceled):
		return // the client went away
	case apierrors.IsForbidden(err):
		s.Log.Info("forbidden", "path", r.URL.Path, "err", err)
		p = &Problem{Status: http.StatusForbidden, Code: gen.Forbidden, Detail: "you may not do this"}
	case apierrors.IsNotFound(err):
		p = &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "not found"}
	case apierrors.IsTimeout(err), apierrors.IsServerTimeout(err), errors.Is(err, context.DeadlineExceeded):
		p = &Problem{Status: http.StatusGatewayTimeout, Code: gen.Timeout, Detail: "the cluster took too long: try again"}
	default:
		s.Log.Error("internal", "path", r.URL.Path, "err", err)
		p = &Problem{Status: http.StatusInternalServerError, Code: gen.Internal, Detail: "angband-api failed: see its logs"}
	}
	writeProblem(w, p)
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
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	ctx, cancel := context.WithCancel(d.ctx)
	defer cancel()
	var mu sync.Mutex
	write := func(b []byte) {
		mu.Lock()
		defer mu.Unlock()
		if _, err := w.Write(b); err != nil {
			cancel()
			return
		}
		if err := rc.Flush(); err != nil {
			cancel()
		}
	}
	event := func(name string, v any) {
		b, _ := json.Marshal(v)
		write([]byte("event: " + name + "\ndata: " + string(b) + "\n\n"))
	}
	for _, x := range d.backlog {
		event("decision", DecisionOf(x))
	}
	write([]byte(": following\n\n"))
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				write([]byte(": ping\n\n"))
			}
		}
	}()
	if err := d.follow(ctx, func(x agent.Decision) { event("decision", DecisionOf(x)) }); err != nil && ctx.Err() == nil {
		d.log.Error("decisions: follow", "err", err)
		event("error", gen.Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Title: "Service Unavailable"})
	}
	return nil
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
