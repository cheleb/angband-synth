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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// Server implements api/openapi.yaml (gen.StrictServerInterface).
type Server struct {
	Config  *ConfigFile
	Users   *userdir.Dir // the Users: one suspended or deleted is refused at their next call (decision 7)
	Tokens  *Tokens
	GitHub  *GitHubLogin
	Version string
	Log     *slog.Logger
	// Kube is the API's own identity. Every call a user makes goes to Kubernetes as that user (impersonation, built
	// from Kube); the API's own rights serve only to read angband-authz's logs for the user's namespace, to read the
	// Users, to create a pending one who signs up, to read the OAuth app's client secret in the store, and to write the Repositories users declare (decision 24).
	Kube *rest.Config
	// Own is a client with the API's own identity (from Kube).
	Own kubernetes.Interface
	// OwnDyn is the same, for the User and Repository objects.
	OwnDyn dynamic.Interface
	// Secrets is where the users' personal secrets go; nil in an environment without any.
	Secrets SecretStore
	// SecretsPath is where they are in the store: <env>/users, then the user's id and the secret's name.
	SecretsPath string
	// AgentsNamespace is the shared agents' namespace, where the organization's runs are; empty where nothing says it.
	AgentsNamespace string
	// Repositories is how repositories are declared; nil where they can't be, through the API.
	Repositories *Repositories
	// Web is how people log in with a browser; nil where they can't.
	Web *WebLogin
}

var _ gen.StrictServerInterface = (*Server)(nil)

// maxBody bounds a request's body: the largest, a personal secret, escaped as JSON.
const maxBody = 128 << 10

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
	return s.clientVersion(s.accessLog(http.MaxBytesHandler(mux, maxBody)))
}

// open are the operations a caller may use without a token.
var open = map[string]bool{"GetInfo": true, "StartDeviceLogin": true, "FinishDeviceLogin": true, "StartWebLogin": true, "FinishWebLogin": true, "SignUp": true}

type sessionKey struct{}

// session is an authenticated call: the user, and a client acting as them in their namespace.
type session struct {
	user   userdir.User
	agents *agent.Client
	// req is the call itself: what a handler can't get from the generated request object (Accept; the connection, for
	// a WebSocket).
	req *http.Request
}

func sessionOf(ctx context.Context) *session { s, _ := ctx.Value(sessionKey{}).(*session); return s }

// authenticate checks the token of every operation but the open ones, and finds its user among the active ones: one
// who no longer is, is refused, whatever their token says.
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
		var u userdir.User
		if err == nil {
			if p, pending := s.Users.PendingByID(c.Subject); pending {
				if h, ok := r.Context().Value(logKey{}).(*logHolder); ok {
					h.user = p.ID
				}
				if op != "GetMe" {
					return nil, &Problem{Status: http.StatusForbidden, Code: gen.PendingApproval, Detail: waiting}
				}
				return f(context.WithValue(ctx, sessionKey{}, &session{user: p, req: r}), w, r, req)
			}
			u, ok = s.Users.ByID(c.Subject)
		}
		if err != nil || !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="angband", error="invalid_token"`)
			writeProblem(w, unauth)
			return nil, nil
		}
		if u.Preparing && op != "GetMe" {
			w.Header().Set("Retry-After", "5")
			return nil, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "you're approved, and your space is being made: try again in a few seconds"}
		}
		ac, err := s.actAs(u)
		if err != nil {
			return nil, err
		}
		if h, ok := r.Context().Value(logKey{}).(*logHolder); ok {
			h.user = u.ID
		}
		return f(context.WithValue(ctx, sessionKey{}, &session{user: u, agents: ac, req: r}), w, r, req)
	}
}

// actAs is a client that acts as the user, in their namespace (decision 9): as angband:user:<id>, which their
// bindings name, whatever else Kubernetes knows them as. The API may impersonate only those names, the active users'
// (angband-users keeps the list).
func (s *Server) actAs(u userdir.User) (*agent.Client, error) {
	cfg := rest.CopyConfig(s.Kube)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: v1alpha1.UserIdentity(u.ID)}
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

// GetInfo is the API's version and how to log in.
func (s *Server) GetInfo(context.Context, gen.GetInfoRequestObject) (gen.GetInfoResponseObject, error) {
	mins := s.Config.Get().MinClientVersions
	if mins == nil {
		mins = map[string]string{}
	}
	login := []gen.InfoLogin{gen.GithubDevice}
	if s.Web != nil {
		login = append(login, gen.GithubWeb)
	}
	return gen.GetInfo200JSONResponse{Version: s.Version, MinClientVersions: mins, Login: login}, nil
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
	gu, retry, err := s.githubAccount(ctx, req.Body)
	if err != nil {
		return nil, err
	}
	if gu == nil {
		return gen.FinishDeviceLogin202JSONResponse{RetryAfter: retry}, nil
	}
	tok, err := s.logIn(ctx, gu)
	if err != nil {
		return nil, err
	}
	return gen.FinishDeviceLogin200JSONResponse(*tok), nil
}

// logIn is the token of the user a GitHub account is; for one that isn't a user, the problem says which account.
func (s *Server) logIn(ctx context.Context, gu *GitHubUser) (*gen.Token, error) {
	u, err := s.account(gu)
	if err != nil {
		return nil, err
	}
	if u == nil {
		s.Log.Info("login: not a user", "github", gu.Login, "githubId", gu.ID)
		todo := "ask an admin"
		if s.Config.Get().Signup.Enabled {
			todo = "ask to join with angband signup"
		}
		return nil, &Problem{Status: http.StatusForbidden, Code: gen.NotAUser, Account: gu,
			Detail: "GitHub account " + gu.Login + " is not an Angband user: " + todo}
	}
	return s.token(ctx, *u)
}

// githubAccount is who a login is, once they approved it on GitHub: nil, and how long to wait, until then. GitHub's
// token is forgotten.
func (s *Server) githubAccount(ctx context.Context, body *gen.DeviceTokenRequest) (*GitHubUser, int, error) {
	if body == nil || body.LoginId == "" {
		return nil, 0, &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: "loginId is required"}
	}
	cfg := s.Config.Get()
	res, err := s.GitHub.Poll(ctx, cfg.GitHub, body.LoginId)
	switch {
	case errors.As(err, new(DeviceFlowError)):
		return nil, 0, &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: "not a login in progress: start again"}
	case err != nil:
		s.Log.Error("login: poll", "err", err)
		return nil, 0, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't answer: try again"}
	case res.Pending:
		return nil, max(res.Interval, 5), nil
	case res.Expired:
		return nil, 0, &Problem{Status: http.StatusBadRequest, Code: gen.LoginExpired, Detail: "the code expired before it was approved: start again"}
	case res.Denied:
		return nil, 0, &Problem{Status: http.StatusBadRequest, Code: gen.LoginRefused, Detail: "the login was refused on GitHub"}
	}
	gu, err := s.GitHub.User(ctx, cfg.GitHub, res.AccessToken)
	if err != nil {
		s.Log.Error("login: who is it", "err", err)
		return nil, 0, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't say who you are: try again"}
	}
	return &gu, 0, nil
}

// token issues a user's token, and says who they are.
func (s *Server) token(ctx context.Context, u userdir.User) (*gen.Token, error) {
	ttl, _ := s.Config.Get().tokenTTL()
	tok, exp := s.Tokens.Issue(u.ID, ttl)
	s.Log.Info("login", "user", u.ID, "github", u.GitHub, "state", u.State)
	ac, err := s.actAs(u)
	if err != nil {
		return nil, err
	}
	me, err := s.me(ctx, u, ac)
	if err != nil {
		return nil, err
	}
	return &gen.Token{Token: tok, ExpiresAt: exp.UTC(), User: me}, nil
}

// me is who a user is. One who is pending, or whose namespace isn't made yet, has no preferences to read.
func (s *Server) me(ctx context.Context, u userdir.User, ac *agent.Client) (gen.Me, error) {
	id, err := uuid.Parse(u.ID)
	if err != nil {
		return gen.Me{}, err
	}
	me := gen.Me{Id: id, Github: u.GitHub, State: stateOf(u.State), Preferences: gen.Preferences{Credentials: map[string]string{}}}
	if me.State != gen.UserStateActive || u.Preparing {
		return me, nil
	}
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
	if err != nil {
		return gen.Me{}, err
	}
	prefs, err := agent.UserCredentials(ctx, ac.KC, ac.Namespace, cfg.Credentials)
	if err != nil {
		return gen.Me{}, err
	}
	if prefs != nil {
		me.Preferences.Credentials = prefs
	}
	return me, nil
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
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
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
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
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
func (s *Server) ListRuns(ctx context.Context, req gen.ListRunsRequestObject) (gen.ListRunsResponseObject, error) {
	ac, err := s.runsOf(ctx, req.Params.Owner)
	if err != nil {
		return nil, err
	}
	l, err := s.runs(ctx, ac)
	if err != nil {
		return nil, err
	}
	out := gen.ListRuns200JSONResponse{Runs: []gen.Run{}}
	for _, r := range l {
		out.Runs = append(out.Runs, RunOf(r))
	}
	return out, nil
}

// runsOf is the caller's client for the runs asked for. The organization's are in the shared namespace, still read as
// the caller: the admins' Role there (the chart's api.admins) is what lets them, and Kubernetes' refusal what stops
// anyone else.
func (s *Server) runsOf(ctx context.Context, owner *gen.RunOwner) (*agent.Client, error) {
	ac := *sessionOf(ctx).agents
	if owner == nil || *owner == gen.RunOwnerMe {
		return &ac, nil
	}
	if *owner != gen.RunOwnerOrganization {
		return nil, invalid("owner: %q is neither me nor organization", *owner)
	}
	if s.AgentsNamespace == "" {
		return nil, &Problem{Status: http.StatusNotImplemented, Code: gen.NotImplemented, Detail: "this cluster doesn't show the organization's runs"}
	}
	ac.Namespace = s.AgentsNamespace
	return &ac, nil
}

// runs are those ac reads.
func (s *Server) runs(ctx context.Context, ac *agent.Client) ([]agent.RunStatus, error) {
	l, err := ac.Runs(ctx, "")
	if apierrors.IsForbidden(err) && ac.Namespace == s.AgentsNamespace {
		return nil, forbidden("the organization's runs are for Angband's admins")
	}
	return l, err
}

// GetRun is one run.
func (s *Server) GetRun(ctx context.Context, req gen.GetRunRequestObject) (gen.GetRunResponseObject, error) {
	ac, err := s.runsOf(ctx, req.Params.Owner)
	if err != nil {
		return nil, err
	}
	l, err := s.runs(ctx, ac)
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
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
	if err != nil {
		return nil, err
	}
	own := &agent.Client{KC: s.Own, Namespace: ac.Namespace}
	since := time.Now().Add(-10 * time.Minute)
	if req.Params.Since != nil {
		since = *req.Params.Since
	}
	past, err := own.DirectLogs(ctx, cfg, req.Agent, since)
	if err != nil {
		return nil, err
	}
	if req.Params.Follow == nil || !*req.Params.Follow {
		out := gen.ListDecisions200JSONResponse{Decisions: []gen.Decision{}}
		for _, d := range past.Decisions {
			out.Decisions = append(out.Decisions, DecisionOf(d))
		}
		return out, nil
	}
	return decisionStream{ctx: ctx, backlog: past.Decisions, log: s.Log,
		follow: func(ctx context.Context, emit func(agent.Decision)) error {
			return own.DirectFollow(ctx, cfg, req.Agent, past, emit)
		}}, nil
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
