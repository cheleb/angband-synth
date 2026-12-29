package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// The operations that change things (plans/phase-8-api-and-web.md, step 3): each as the user, as the CLI does them.

// defaultTTL is a grant's lifetime when a start names none (the CLI's --ttl default).
const defaultTTL = 8 * time.Hour

func invalid(format string, a ...any) error {
	return &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: fmt.Sprintf(format, a...)}
}

func ttlOf(seconds int) (time.Duration, error) {
	if seconds < 60 {
		return 0, invalid("ttlSeconds: %d is under a minute", seconds)
	}
	return time.Duration(seconds) * time.Second, nil
}

// UpAgent starts an agent, or resumes a start: as JSON once it's up, or as server-sent events while it happens.
func (s *Server) UpAgent(ctx context.Context, req gen.UpAgentRequestObject) (gen.UpAgentResponseObject, error) {
	if err := agent.CheckName(req.Agent); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("a body is required")
	}
	owner, repo, err := agent.ParseRepo(req.Body.Repository)
	if err != nil {
		return nil, err
	}
	o := agent.UpOptions{Owner: owner, Repo: repo, Name: req.Agent, TTL: defaultTTL}
	if req.Body.TtlSeconds != nil {
		if o.TTL, err = ttlOf(*req.Body.TtlSeconds); err != nil {
			return nil, err
		}
	}
	if req.Body.Profile != nil {
		o.Profile = *req.Body.Profile
	}
	if req.Body.Credentials != nil {
		o.Credentials = *req.Body.Credentials
	}
	// GitHub decides (decision 33): the caller's access, before anything is made. The repository as GitHub spells it.
	if o.Owner, o.Repo, err = s.upAccess(ctx, o.Owner, o.Repo, o.Profile); err != nil {
		return nil, err
	}
	ss := sessionOf(ctx)
	if ss.agents.Installations, err = s.installations(ctx); err != nil {
		return nil, err
	}
	// The organization's access only with an admin's grant on the repository's organization (step 15b), and only
	// where that organization has an Anthropic organization (plans/anthropic-organizations.md, decision 8). Up itself
	// checks the link to a Google Cloud project, as it needs the project.
	o.Granted = func(prov, choice string, pr agent.Provider) error {
		if err := mayUseFederated(ss.user, o.Owner, prov, choice, pr); err != nil || pr.Choices[choice].Google() {
			return err
		}
		return noAnthropic(ss.agents.Installations, o.Owner, prov, choice)
	}
	if strings.Contains(ss.req.Header.Get("Accept"), "text/event-stream") {
		return upStream{s: s, ctx: ctx, opts: o}, nil
	}
	if err := ss.agents.Up(ctx, o); err != nil {
		return nil, err
	}
	st, err := s.agentStatus(ctx, req.Agent)
	if err != nil {
		return nil, err
	}
	return gen.UpAgent200JSONResponse(AgentOf(st)), nil
}

// upStream is a start as server-sent events: progress, then done or error.
type upStream struct {
	s    *Server
	ctx  context.Context
	opts agent.UpOptions
}

func (u upStream) VisitUpAgentResponse(w http.ResponseWriter) error {
	ctx, ev := startEvents(u.ctx, w)
	defer ev.close()
	ac := sessionOf(u.ctx).agents
	ac.Progress = func(format string, a ...any) { ev.event("progress", gen.Progress{Message: fmt.Sprintf(format, a...)}) }
	err := ac.Up(ctx, u.opts)
	var st agent.Status
	if err == nil {
		st, err = u.s.agentStatus(ctx, u.opts.Name)
	}
	if err != nil {
		if p := u.s.problemOf(sessionOf(u.ctx).req.URL.Path, err); p != nil {
			ev.event("error", p.body())
		}
		return nil
	}
	ev.event("done", AgentOf(st))
	return nil
}

// DownAgent deletes an agent, and its workspace unless kept.
func (s *Server) DownAgent(ctx context.Context, req gen.DownAgentRequestObject) (gen.DownAgentResponseObject, error) {
	if _, err := s.agentStatus(ctx, req.Agent); err != nil {
		return nil, err
	}
	keep := req.Params.KeepWorkspace != nil && *req.Params.KeepWorkspace
	if err := sessionOf(ctx).agents.Down(ctx, req.Agent, keep); err != nil {
		return nil, err
	}
	return gen.DownAgent204Response{}, nil
}

// ExtendAgent moves the agent's grant's expiry.
func (s *Server) ExtendAgent(ctx context.Context, req gen.ExtendAgentRequestObject) (gen.ExtendAgentResponseObject, error) {
	if req.Body == nil {
		return nil, invalid("a body is required")
	}
	ttl, err := ttlOf(req.Body.TtlSeconds)
	if err != nil {
		return nil, err
	}
	st, err := s.agentStatus(ctx, req.Agent)
	if err != nil {
		return nil, err
	}
	if err := s.extendAccess(ctx, st); err != nil {
		return nil, err
	}
	ac := sessionOf(ctx).agents
	if ac.Installations, err = s.installations(ctx); err != nil {
		return nil, err
	}
	if err := s.extendFederated(ctx, st); err != nil {
		return nil, err
	}
	at, err := ac.Extend(ctx, req.Agent, ttl)
	if err != nil {
		return nil, err
	}
	return gen.ExtendAgent200JSONResponse{ExpiresAt: at}, nil
}

// CheckAgent checks the agent's image against the contract: every rule, passed or not.
func (s *Server) CheckAgent(ctx context.Context, req gen.CheckAgentRequestObject) (gen.CheckAgentResponseObject, error) {
	if _, err := s.agentStatus(ctx, req.Agent); err != nil {
		return nil, err
	}
	rs, err := sessionOf(ctx).agents.Check(ctx, req.Agent)
	if err != nil {
		return nil, err
	}
	out := gen.CheckAgent200JSONResponse{Passed: true}
	out.Rules = make([]struct {
		Detail *string `json:"detail,omitempty"`
		Passed bool    `json:"passed"`
		Rule   string  `json:"rule"`
	}, len(rs))
	for i, r := range rs {
		out.Rules[i].Rule, out.Rules[i].Passed = r.Rule, r.OK
		if r.Detail != "" {
			out.Rules[i].Detail = ptr(r.Detail)
		}
		out.Passed = out.Passed && r.OK
	}
	return out, nil
}

// PutPreferences replaces the user's credential choices.
func (s *Server) PutPreferences(ctx context.Context, req gen.PutPreferencesRequestObject) (gen.PutPreferencesResponseObject, error) {
	if req.Body == nil {
		return nil, invalid("a body is required")
	}
	ac := sessionOf(ctx).agents
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
	if err != nil {
		return nil, err
	}
	prefs := req.Body.Credentials
	if prefs == nil {
		prefs = map[string]string{}
	}
	stored, err := agent.SetUserCredentials(ctx, ac.KC, ac.Namespace, cfg.Credentials, prefs)
	if err != nil {
		return nil, err
	}
	return gen.PutPreferences200JSONResponse{Credentials: stored}, nil
}

// runExists says there is no such run among those ac reads, as a problem.
func (s *Server) runExists(ctx context.Context, ac *agent.Client, name string) error {
	l, err := s.runs(ctx, ac)
	if err != nil {
		return err
	}
	for _, r := range l {
		if r.Name == name {
			return nil
		}
	}
	return &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "no run " + name}
}

// DownRun stops a run, or removes a finished one.
func (s *Server) DownRun(ctx context.Context, req gen.DownRunRequestObject) (gen.DownRunResponseObject, error) {
	if err := s.runExists(ctx, sessionOf(ctx).agents, req.Run); err != nil {
		return nil, err
	}
	if err := sessionOf(ctx).agents.DownRun(ctx, req.Run); err != nil {
		return nil, err
	}
	return gen.DownRun204Response{}, nil
}

// GetRunOutput is a run's output; with follow, until the run ends.
func (s *Server) GetRunOutput(ctx context.Context, req gen.GetRunOutputRequestObject) (gen.GetRunOutputResponseObject, error) {
	ac, err := s.runsOf(ctx, req.Params.Owner)
	if err != nil {
		return nil, err
	}
	if err := s.runExists(ctx, ac, req.Run); err != nil {
		return nil, err
	}
	return runOutput{s: s, ctx: ctx, agents: ac, name: req.Run, follow: req.Params.Follow != nil && *req.Params.Follow}, nil
}

// runOutput streams the output as it comes. It answers 200 with the first byte: until then (the pod not started yet)
// an error is still a problem.
type runOutput struct {
	s      *Server
	ctx    context.Context
	agents *agent.Client
	name   string
	follow bool
}

func (o runOutput) VisitGetRunOutputResponse(w http.ResponseWriter) error {
	lw := &lazyText{w: w, rc: http.NewResponseController(w)}
	err := o.agents.Output(o.ctx, o.name, o.follow, lw)
	switch {
	case err != nil && !lw.started:
		if p := o.s.problemOf(sessionOf(o.ctx).req.URL.Path, err); p != nil {
			writeProblem(w, p)
		}
	case err != nil:
		if o.ctx.Err() == nil {
			o.s.Log.Error("output: follow", "run", o.name, "err", err)
		}
	case !lw.started:
		lw.start()
	}
	return nil
}

// lazyText answers 200 text/plain at its first write, and flushes each one.
type lazyText struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	started bool
}

func (l *lazyText) start() {
	l.started = true
	l.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	l.w.Header().Set("Cache-Control", "no-cache")
	l.w.Header().Set("X-Accel-Buffering", "no")
	l.w.WriteHeader(http.StatusOK)
}

func (l *lazyText) Write(b []byte) (int, error) {
	if !l.started {
		l.start()
	}
	n, err := l.w.Write(b)
	if err == nil {
		err = l.rc.Flush()
	}
	return n, err
}
