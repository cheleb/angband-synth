package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Server implements api/openapi.yaml (gen.StrictServerInterface).
type Server struct {
	Config  *ConfigFile
	Tokens  *Tokens
	GitHub  *GitHubLogin
	Version string
	Log     *slog.Logger
	// Kube is the API's own identity. Every call a user makes goes to Kubernetes as that user (impersonation, built
	// from Kube); the API's own rights serve only to read angband-authz's logs for the user's namespace.
	Kube *rest.Config
	// Own is a client with the API's own identity (from Kube).
	Own kubernetes.Interface
}

var _ gen.StrictServerInterface = (*Server)(nil)

// Handler is the API, under /v1.
func (s *Server) Handler() http.Handler {
	strict := gen.NewStrictHandlerWithOptions(s, []gen.StrictMiddlewareFunc{s.authenticate}, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  s.badRequest,
		ResponseErrorHandlerFunc: s.failed,
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "no such operation: " + r.Method + " " + r.URL.Path})
	})
	gen.HandlerWithOptions(strict, gen.StdHTTPServerOptions{BaseURL: "/v1", BaseRouter: mux, ErrorHandlerFunc: s.badRequest})
	return s.clientVersion(s.accessLog(mux))
}

// open are the operations a caller may use without a token.
var open = map[string]bool{"GetInfo": true, "StartDeviceLogin": true, "FinishDeviceLogin": true}

type sessionKey struct{}

// session is an authenticated call: the user, and a client acting as them in their namespace.
type session struct {
	user   *User
	agents *agent.Client
}

func sessionOf(ctx context.Context) *session { s, _ := ctx.Value(sessionKey{}).(*session); return s }

// authenticate checks the token of every operation but the open ones, and finds its user in the current
// configuration: a user removed from it is refused, whatever their token says.
func (s *Server) authenticate(f gen.StrictHandlerFunc, op string) gen.StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
		if open[op] {
			return f(ctx, w, r, req)
		}
		unauth := &Problem{Status: http.StatusUnauthorized, Code: gen.Unauthenticated, Detail: "log in: angband login"}
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="angband"`)
			writeProblem(w, unauth)
			return nil, nil
		}
		c, err := s.Tokens.Verify(tok)
		var u *User
		if err == nil {
			u = s.Config.Get().UserByID(c.Subject)
		}
		if u == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="angband", error="invalid_token"`)
			writeProblem(w, unauth)
			return nil, nil
		}
		ac, err := s.actAs(u)
		if err != nil {
			return nil, err
		}
		if h, ok := r.Context().Value(logKey{}).(*logHolder); ok {
			h.user = u.ID
		}
		return f(context.WithValue(ctx, sessionKey{}, &session{user: u, agents: ac}), w, r, req)
	}
}

// actAs is a client that acts as the user, in their namespace (decision 9). A user Kubernetes knows by name is
// impersonated by that name; a user it knows by group, as angband-api:<id> in that group. The API's own role allows
// impersonating only those names.
func (s *Server) actAs(u *User) (*agent.Client, error) {
	cfg := rest.CopyConfig(s.Kube)
	cfg.Impersonate = ImpersonationOf(u)
	kc, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &agent.Client{KC: kc, Dyn: dyn, REST: cfg, Namespace: agent.UserNamespace(u.ID)}, nil
}

// ImpersonationOf is who the API acts as for a user.
func ImpersonationOf(u *User) rest.ImpersonationConfig {
	if u.Kube.User != "" {
		return rest.ImpersonationConfig{UserName: u.Kube.User}
	}
	return rest.ImpersonationConfig{UserName: "angband-api:" + u.ID, Groups: []string{u.Kube.Group}}
}

// GetInfo is the API's version and how to log in.
func (s *Server) GetInfo(context.Context, gen.GetInfoRequestObject) (gen.GetInfoResponseObject, error) {
	mins := s.Config.Get().MinClientVersions
	if mins == nil {
		mins = map[string]string{}
	}
	return gen.GetInfo200JSONResponse{Version: s.Version, MinClientVersions: mins, Login: []gen.InfoLogin{gen.GithubDevice}}, nil
}

// StartDeviceLogin asks GitHub for a device code; its device code is the login's handle.
func (s *Server) StartDeviceLogin(ctx context.Context, _ gen.StartDeviceLoginRequestObject) (gen.StartDeviceLoginResponseObject, error) {
	dc, err := s.GitHub.Start(ctx, s.Config.Get().GitHub)
	if err != nil {
		s.Log.Error("login: start", "err", err)
		return nil, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't answer: try again"}
	}
	return gen.StartDeviceLogin200JSONResponse{
		LoginId: dc.DeviceCode, UserCode: dc.UserCode, VerificationUri: dc.VerificationURI,
		Interval: max(dc.Interval, 5), ExpiresAt: time.Now().Add(time.Duration(dc.ExpiresIn) * time.Second).UTC().Truncate(time.Second),
	}, nil
}

// FinishDeviceLogin asks GitHub whether the user has approved; once they have, it finds the account among the users
// by its number, forgets GitHub's token, and issues the API's own.
func (s *Server) FinishDeviceLogin(ctx context.Context, req gen.FinishDeviceLoginRequestObject) (gen.FinishDeviceLoginResponseObject, error) {
	if req.Body == nil || req.Body.LoginId == "" {
		return nil, &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: "loginId is required"}
	}
	cfg := s.Config.Get()
	res, err := s.GitHub.Poll(ctx, cfg.GitHub, req.Body.LoginId)
	switch {
	case errors.As(err, new(DeviceFlowError)):
		return nil, &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: "not a login in progress: start again"}
	case err != nil:
		s.Log.Error("login: poll", "err", err)
		return nil, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't answer: try again"}
	case res.Pending:
		return gen.FinishDeviceLogin202JSONResponse{RetryAfter: max(res.Interval, 5)}, nil
	case res.Expired:
		return nil, &Problem{Status: http.StatusBadRequest, Code: gen.LoginExpired, Detail: "the code expired before it was approved: start again"}
	case res.Denied:
		return nil, &Problem{Status: http.StatusBadRequest, Code: gen.LoginRefused, Detail: "the login was refused on GitHub"}
	}
	gu, err := s.GitHub.User(ctx, cfg.GitHub, res.AccessToken)
	if err != nil {
		s.Log.Error("login: who is it", "err", err)
		return nil, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't say who you are: try again"}
	}
	u := cfg.UserByGitHubID(gu.ID)
	if u == nil {
		s.Log.Info("login: not a user", "github", gu.Login, "githubId", gu.ID)
		return nil, &Problem{Status: http.StatusForbidden, Code: gen.NotAUser, Detail: "GitHub account " + gu.Login + " is not an Angband user: ask an admin"}
	}
	ttl, _ := cfg.tokenTTL()
	tok, exp := s.Tokens.Issue(u.ID, ttl)
	s.Log.Info("login", "user", u.ID, "github", gu.Login)
	ac, err := s.actAs(u)
	if err != nil {
		return nil, err
	}
	me, err := s.me(ctx, u, ac)
	if err != nil {
		return nil, err
	}
	return gen.FinishDeviceLogin200JSONResponse{Token: tok, ExpiresAt: exp.UTC(), User: me}, nil
}

func (s *Server) me(ctx context.Context, u *User, ac *agent.Client) (gen.Me, error) {
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Namespace)
	if err != nil {
		return gen.Me{}, err
	}
	prefs, err := agent.UserCredentials(ctx, ac.KC, ac.Namespace, cfg.Credentials)
	if err != nil {
		return gen.Me{}, err
	}
	if prefs == nil {
		prefs = map[string]string{}
	}
	id, err := uuid.Parse(u.ID)
	if err != nil {
		return gen.Me{}, err
	}
	return gen.Me{Id: id, Github: u.GitHub, Preferences: gen.Preferences{Credentials: prefs}}, nil
}

// GetMe is the token's user.
func (s *Server) GetMe(ctx context.Context, _ gen.GetMeRequestObject) (gen.GetMeResponseObject, error) {
	ss := sessionOf(ctx)
	me, err := s.me(ctx, ss.user, ss.agents)
	if err != nil {
		return nil, err
	}
	return gen.GetMe200JSONResponse(me), nil
}

// ListProfiles is the profiles of the user's namespace's configuration.
func (s *Server) ListProfiles(ctx context.Context, _ gen.ListProfilesRequestObject) (gen.ListProfilesResponseObject, error) {
	ac := sessionOf(ctx).agents
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Namespace)
	if err != nil {
		return nil, err
	}
	out := gen.ListProfiles200JSONResponse{Default: agent.DefaultProfile, Profiles: []gen.Profile{}}
	names := make([]string, 0, len(cfg.Profiles))
	for n := range cfg.Profiles {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		p := cfg.Profiles[n]
		img, size := p.Image, cfg.Workspace.Size
		if img == "" {
			img = cfg.Image
		}
		if p.Workspace != nil && p.Workspace.Size != "" {
			size = p.Workspace.Size
		}
		gp := gen.Profile{Name: n, Image: img, Secrets: orEmpty(p.Secrets), Hosts: orEmpty(p.Hosts), WorkspaceSize: size}
		if len(p.RepoScoped) > 0 {
			gp.RepositoryScoped = ptr(slices.Clone(p.RepoScoped))
		}
		out.Profiles = append(out.Profiles, gp)
	}
	return out, nil
}

// ListCredentials is the credentials of the user's namespace's configuration.
func (s *Server) ListCredentials(ctx context.Context, _ gen.ListCredentialsRequestObject) (gen.ListCredentialsResponseObject, error) {
	ac := sessionOf(ctx).agents
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Namespace)
	if err != nil {
		return nil, err
	}
	personal := s.Config.Get().PersonalSecrets
	out := gen.ListCredentials200JSONResponse{Providers: []gen.CredentialProvider{}}
	provs := make([]string, 0, len(cfg.Credentials))
	for p := range cfg.Credentials {
		provs = append(provs, p)
	}
	slices.Sort(provs)
	for _, p := range provs {
		pr := cfg.Credentials[p]
		gp := gen.CredentialProvider{Name: p, Default: pr.Default, Choices: []gen.CredentialChoice{}}
		choices := make([]string, 0, len(pr.Choices))
		for c := range pr.Choices {
			choices = append(choices, c)
		}
		slices.Sort(choices)
		for _, c := range choices {
			ch := pr.Choices[c]
			gp.Choices = append(gp.Choices, gen.CredentialChoice{Name: c, Secret: ch.Secret, Hosts: orEmpty(ch.Hosts),
				Personal: ptr(slices.Contains(personal, ch.Secret))})
		}
		out.Providers = append(out.Providers, gp)
	}
	return out, nil
}

// ListAgents is the user's agents.
func (s *Server) ListAgents(ctx context.Context, _ gen.ListAgentsRequestObject) (gen.ListAgentsResponseObject, error) {
	l, err := sessionOf(ctx).agents.List(ctx, "")
	if err != nil {
		return nil, err
	}
	out := gen.ListAgents200JSONResponse{Agents: []gen.Agent{}}
	for _, st := range l {
		out.Agents = append(out.Agents, AgentOf(st))
	}
	return out, nil
}

// GetAgent is one of the user's agents.
func (s *Server) GetAgent(ctx context.Context, req gen.GetAgentRequestObject) (gen.GetAgentResponseObject, error) {
	st, err := s.agentStatus(ctx, req.Agent)
	if err != nil {
		return nil, err
	}
	return gen.GetAgent200JSONResponse(AgentOf(st)), nil
}

// agentStatus finds one of the user's agents, or says there is none.
func (s *Server) agentStatus(ctx context.Context, name string) (agent.Status, error) {
	l, err := sessionOf(ctx).agents.List(ctx, "")
	if err != nil {
		return agent.Status{}, err
	}
	for _, st := range l {
		if st.Name == name {
			return st, nil
		}
	}
	return agent.Status{}, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "no agent " + name}
}

// ListRuns is the user's runs.
func (s *Server) ListRuns(ctx context.Context, _ gen.ListRunsRequestObject) (gen.ListRunsResponseObject, error) {
	l, err := sessionOf(ctx).agents.Runs(ctx, "")
	if err != nil {
		return nil, err
	}
	out := gen.ListRuns200JSONResponse{Runs: []gen.Run{}}
	for _, r := range l {
		out.Runs = append(out.Runs, RunOf(r))
	}
	return out, nil
}

// GetRun is one of the user's runs.
func (s *Server) GetRun(ctx context.Context, req gen.GetRunRequestObject) (gen.GetRunResponseObject, error) {
	l, err := sessionOf(ctx).agents.Runs(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, r := range l {
		if r.Name == req.Run {
			return gen.GetRun200JSONResponse(RunOf(r)), nil
		}
	}
	return nil, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "no run " + req.Run}
}

// ListDecisions is angband-authz's decisions for one of the user's agents. The agent is looked up as the user
// first: a user can only ask about their own. The logs are then read with the API's own rights, for the user's
// namespace only (decision 10).
func (s *Server) ListDecisions(ctx context.Context, req gen.ListDecisionsRequestObject) (gen.ListDecisionsResponseObject, error) {
	if _, err := s.agentStatus(ctx, req.Agent); err != nil {
		return nil, err
	}
	ac := sessionOf(ctx).agents
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Namespace)
	if err != nil {
		return nil, err
	}
	own := &agent.Client{KC: s.Own, Namespace: ac.Namespace}
	since := time.Now().Add(-10 * time.Minute)
	if req.Params.Since != nil {
		since = *req.Params.Since
	}
	backlog, err := own.DirectLogs(ctx, cfg, req.Agent, since)
	if err != nil {
		return nil, err
	}
	if req.Params.Follow == nil || !*req.Params.Follow {
		out := gen.ListDecisions200JSONResponse{Decisions: []gen.Decision{}}
		for _, d := range backlog {
			out.Decisions = append(out.Decisions, DecisionOf(d))
		}
		return out, nil
	}
	return decisionStream{ctx: ctx, backlog: backlog, log: s.Log,
		follow: func(ctx context.Context, emit func(agent.Decision)) error {
			return own.DirectFollow(ctx, cfg, req.Agent, emit)
		}}, nil
}

// The operations of step 3 (plans/phase-8-api-and-web.md): not in this version.

func notYet(op string) error {
	return &Problem{Status: http.StatusNotImplemented, Code: gen.NotImplemented, Detail: op + " is not in this version of angband-api yet"}
}

func (s *Server) UpAgent(context.Context, gen.UpAgentRequestObject) (gen.UpAgentResponseObject, error) {
	return nil, notYet("starting an agent")
}

func (s *Server) DownAgent(context.Context, gen.DownAgentRequestObject) (gen.DownAgentResponseObject, error) {
	return nil, notYet("deleting an agent")
}

func (s *Server) ExtendAgent(context.Context, gen.ExtendAgentRequestObject) (gen.ExtendAgentResponseObject, error) {
	return nil, notYet("extending an agent")
}

func (s *Server) CheckAgent(context.Context, gen.CheckAgentRequestObject) (gen.CheckAgentResponseObject, error) {
	return nil, notYet("checking an agent's image")
}

func (s *Server) ExecInAgent(context.Context, gen.ExecInAgentRequestObject) (gen.ExecInAgentResponseObject, error) {
	return nil, notYet("exec")
}

func (s *Server) PutPreferences(context.Context, gen.PutPreferencesRequestObject) (gen.PutPreferencesResponseObject, error) {
	return nil, notYet("changing preferences")
}

func (s *Server) DownRun(context.Context, gen.DownRunRequestObject) (gen.DownRunResponseObject, error) {
	return nil, notYet("stopping a run")
}

func (s *Server) GetRunOutput(context.Context, gen.GetRunOutputRequestObject) (gen.GetRunOutputResponseObject, error) {
	return nil, notYet("a run's output")
}

// clientVersion refuses a client older than the configuration accepts (Angband-Client: name/version). A request
// without the header (curl) is served.
func (s *Server) clientVersion(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, v, ok := strings.Cut(r.Header.Get("Angband-Client"), "/"); ok {
			if min, ok := s.Config.Get().MinClientVersions[name]; ok {
				have, okH := parseVersion(v)
				want, _ := parseVersion(min)
				if !okH || compareVersions(have, want) < 0 {
					writeProblem(w, &Problem{Status: http.StatusUpgradeRequired, Code: gen.ClientTooOld,
						Detail: name + " " + v + " is too old for this API: " + min + " or later"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// parseVersion reads 1.2.3 (a leading v and a -suffix are ignored).
func parseVersion(s string) ([3]int, bool) {
	s = strings.TrimPrefix(s, "v")
	s, _, _ = strings.Cut(s, "-")
	parts := strings.Split(s, ".")
	var out [3]int
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func compareVersions(a, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func ptr[T any](v T) *T { return &v }

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}
