package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Logging in with a browser (plans/phase-8-api-and-web.md, decision 27): GitHub's authorization code flow, with state
// and PKCE. The web backend makes both, keeps them with the browser's login in progress, and checks the state when
// GitHub sends the browser back to it; the API holds the OAuth app's client secret, and keeps nothing between the two calls.

// WebLogin is how people log in with a browser here.
type WebLogin struct {
	callback string
	secret   func(context.Context) (string, error)
}

// NewWebLogin is the login that comes back to callback, the address the OAuth app has too. secret reads the app's
// client secret.
func NewWebLogin(callback string, secret func(context.Context) (string, error)) (*WebLogin, error) {
	u, err := url.Parse(callback)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the web login's callback %q: want https://<host>/<path>", callback)
	}
	return &WebLogin{callback: callback, secret: secret}, nil
}

var (
	stateRE     = regexp.MustCompile(`^[A-Za-z0-9_-]{22,128}$`)
	challengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	verifierRE  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

func noWebLogin() error {
	return &Problem{Status: http.StatusNotImplemented, Code: gen.NotImplemented, Detail: "logging in with a browser isn't set up here"}
}

// clientSecret is the app's client secret, "" without one or when the store doesn't answer: for what works without it.
func (s *Server) clientSecret(ctx context.Context) string {
	if s.Web == nil {
		return ""
	}
	v, err := s.Web.secret(ctx)
	if err != nil {
		s.Log.Warn("the OAuth app's client secret: asking GitHub without it", "err", err)
		return ""
	}
	return strings.TrimSpace(v)
}

// checkWebLogin checks a browser's login, as the web backend starts it.
func checkWebLogin(b *gen.WebLoginRequest) error {
	if b == nil || !stateRE.MatchString(b.State) {
		return invalid("state: 22 to 128 letters, digits, - and _")
	}
	if !challengeRE.MatchString(b.CodeChallenge) {
		return invalid("codeChallenge: the verifier's SHA-256, in base64url without padding")
	}
	return nil
}

// StartWebLogin is where to send the browser.
func (s *Server) StartWebLogin(_ context.Context, req gen.StartWebLoginRequestObject) (gen.StartWebLoginResponseObject, error) {
	if s.Web == nil {
		return nil, noWebLogin()
	}
	if err := checkWebLogin(req.Body); err != nil {
		return nil, err
	}
	return gen.StartWebLogin200JSONResponse{
		AuthorizationUrl: s.GitHub.AuthorizeURL(s.Config.Get().GitHub, s.Web.callback, req.Body.State, req.Body.CodeChallenge, "")}, nil
}

// FinishWebLogin turns GitHub's code into the API's own token, as FinishDeviceLogin does an approved device code.
func (s *Server) FinishWebLogin(ctx context.Context, req gen.FinishWebLoginRequestObject) (gen.FinishWebLoginResponseObject, error) {
	if s.Web == nil {
		return nil, noWebLogin()
	}
	_, gu, err := s.exchange(ctx, req.Body)
	if err != nil {
		return nil, err
	}
	t, err := s.logIn(ctx, &gu)
	if err != nil {
		return nil, err
	}
	return gen.FinishWebLogin200JSONResponse(*t), nil
}

// exchange turns GitHub's code into GitHub's token, and says whose it is. The caller keeps neither.
func (s *Server) exchange(ctx context.Context, b *gen.WebTokenRequest) (string, GitHubUser, error) {
	if b == nil || b.Code == "" || len(b.Code) > 256 {
		return "", GitHubUser{}, invalid("code: what GitHub gave the browser")
	}
	if !verifierRE.MatchString(b.CodeVerifier) {
		return "", GitHubUser{}, invalid("codeVerifier: 43 to 128 letters, digits, and - . _ ~")
	}
	secret, err := s.Web.secret(ctx)
	if secret = strings.TrimSpace(secret); err != nil || secret == "" {
		s.Log.Error("web login: the OAuth app's client secret", "err", err)
		return "", GitHubUser{}, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "angband-api can't read its GitHub app's secret: try again, or tell an admin"}
	}
	gh := s.Config.Get().GitHub
	tok, err := s.GitHub.Exchange(ctx, gh, secret, s.Web.callback, b.Code, b.CodeVerifier)
	var refused CodeError
	switch {
	case errors.As(err, &refused) && (refused == "incorrect_client_credentials" || refused == "redirect_uri_mismatch"):
		s.Log.Error("web login: the GitHub app's client secret or callback is wrong", "err", err, "callback", s.Web.callback)
		return "", GitHubUser{}, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "this Angband's GitHub app isn't set up right: tell an admin"}
	case errors.As(err, &refused):
		s.Log.Info("web login: refused", "err", err)
		return "", GitHubUser{}, &Problem{Status: http.StatusBadRequest, Code: gen.LoginExpired, Detail: "this login is over, or was used already: start again"}
	case err != nil:
		s.Log.Error("web login", "err", err)
		return "", GitHubUser{}, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't answer: try again"}
	}
	gu, err := s.GitHub.User(ctx, gh, tok)
	if err != nil {
		s.Log.Error("login: who is it", "err", err)
		return "", GitHubUser{}, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't say who you are: try again"}
	}
	return tok, gu, nil
}
