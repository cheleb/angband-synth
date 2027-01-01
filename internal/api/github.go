package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cheleb/angband-synth/internal/api/gen"
)

// GitHubLogin is GitHub's OAuth device flow (docs.github.com, "Authorizing OAuth apps", device flow), as the API
// runs it for a client: the client never talks to GitHub. The device code is handed to the client as its login's
// handle, as GitHub hands it to any device-flow client; the API keeps no state between the calls.
type GitHubLogin struct {
	HTTP *http.Client
}

// DeviceCode is a login in progress.
type DeviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// PollResult is one ask for the token: exactly one of AccessToken (approved), Pending (with the interval to wait),
// Expired and Denied.
type PollResult struct {
	AccessToken string
	Pending     bool
	Interval    int
	Expired     bool
	Denied      bool
}

// GitHubUser is who a token belongs to.
type GitHubUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

func (g *GitHubLogin) client() *http.Client {
	if g.HTTP != nil {
		return g.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (g *GitHubLogin) post(ctx context.Context, u string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := g.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github %s: %s", u, resp.Status)
	}
	return json.Unmarshal(b, out)
}

// Start asks GitHub for a device code. No scope: the API only needs to know who the account is.
func (g *GitHubLogin) Start(ctx context.Context, gh GitHub) (DeviceCode, error) {
	var dc DeviceCode
	err := g.post(ctx, gh.URL+"/login/device/code", url.Values{"client_id": {gh.ClientID}}, &dc)
	if err == nil && (dc.DeviceCode == "" || dc.UserCode == "") {
		err = fmt.Errorf("github: no device code in the answer")
	}
	return dc, err
}

// Poll asks GitHub whether the user has approved the login.
func (g *GitHubLogin) Poll(ctx context.Context, gh GitHub, deviceCode string) (PollResult, error) {
	var r struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Interval    int    `json:"interval"`
	}
	err := g.post(ctx, gh.URL+"/login/oauth/access_token", url.Values{
		"client_id":   {gh.ClientID},
		"device_code": {deviceCode},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
	}, &r)
	if err != nil {
		return PollResult{}, err
	}
	switch {
	case r.AccessToken != "":
		return PollResult{AccessToken: r.AccessToken}, nil
	case r.Error == "authorization_pending", r.Error == "slow_down":
		return PollResult{Pending: true, Interval: r.Interval}, nil
	case r.Error == "expired_token":
		return PollResult{Expired: true}, nil
	case r.Error == "access_denied":
		return PollResult{Denied: true}, nil
	}
	// incorrect_device_code, unsupported_grant_type, incorrect_client_credentials, device_flow_disabled…: ours or the
	// client's mistake, never the user's; the code says which.
	return PollResult{}, DeviceFlowError(r.Error)
}

// DeviceFlowError is GitHub refusing a poll for a reason that isn't the user's answer (incorrect_device_code…).
type DeviceFlowError string

func (e DeviceFlowError) Error() string { return "github: device flow: " + string(e) }

// AuthorizeURL is where a browser starts logging in (the authorization code flow, with PKCE). No scope ("") to log in,
// as above.
func (g *GitHubLogin) AuthorizeURL(gh GitHub, callback, state, challenge, scope string) string {
	q := url.Values{"client_id": {gh.ClientID}, "redirect_uri": {callback}, "state": {state},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	if scope != "" {
		q.Set("scope", scope)
	}
	return gh.URL + "/login/oauth/authorize?" + q.Encode()
}

// CodeError is GitHub refusing a browser login's code: bad_verification_code (used, expired, or not ours),
// incorrect_client_credentials, redirect_uri_mismatch…
type CodeError string

func (e CodeError) Error() string { return "github: code: " + string(e) }

// Exchange turns a browser login's code into GitHub's token.
func (g *GitHubLogin) Exchange(ctx context.Context, gh GitHub, secret, callback, code, verifier string) (string, error) {
	var r struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := g.post(ctx, gh.URL+"/login/oauth/access_token", url.Values{"client_id": {gh.ClientID}, "client_secret": {secret},
		"code": {code}, "redirect_uri": {callback}, "code_verifier": {verifier}}, &r); err != nil {
		return "", err
	}
	if r.AccessToken == "" {
		return "", CodeError(r.Error)
	}
	return r.AccessToken, nil
}

var errNoSuchPerson = errors.New("github: no such person")

// Person asks GitHub whose a handle is: anyone may ask. With the OAuth app's secret, the app asks: 5000 an hour
// instead of 60 for everyone behind our address. An organization isn't a person.
func (g *GitHubLogin) Person(ctx context.Context, gh GitHub, secret, handle string) (GitHubUser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gh.APIURL+"/users/"+url.PathEscape(handle), nil)
	if err != nil {
		return GitHubUser{}, err
	}
	if secret != "" {
		req.SetBasicAuth(gh.ClientID, secret)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := g.client().Do(req)
	if err != nil {
		return GitHubUser{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return GitHubUser{}, errNoSuchPerson
	}
	if resp.StatusCode != http.StatusOK {
		return GitHubUser{}, fmt.Errorf("github: who is %s: %s", handle, resp.Status)
	}
	var u struct {
		GitHubUser
		Type string `json:"type"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u); err != nil {
		return GitHubUser{}, err
	}
	if u.Type != "User" {
		return GitHubUser{}, errNoSuchPerson
	}
	if u.ID <= 0 || !strings.EqualFold(u.Login, handle) {
		return GitHubUser{}, fmt.Errorf("github: who is %s: an answer about %q, account %d", handle, u.Login, u.ID)
	}
	return u.GitHubUser, nil
}

// User asks GitHub who a token belongs to.
func (g *GitHubLogin) User(ctx context.Context, gh GitHub, token string) (GitHubUser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gh.APIURL+"/user", nil)
	if err != nil {
		return GitHubUser{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := g.client().Do(req)
	if err != nil {
		return GitHubUser{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return GitHubUser{}, fmt.Errorf("github: who is this token: %s", resp.Status)
	}
	var u GitHubUser
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u); err != nil {
		return GitHubUser{}, err
	}
	if u.ID <= 0 {
		return GitHubUser{}, fmt.Errorf("github: who is this token: no id")
	}
	return u, nil
}

// Membership is someone's role in an organization, as GitHub says it: Unknown when the organization doesn't let OAuth
// apps ask.
type Membership struct {
	Organization string // as GitHub spells it, when it said
	Role         gen.OwnershipRole
}

// Membership asks GitHub what the token's person is in an organization (read:org): an owner is its "admin", active
// (one only invited isn't yet). GitHub answers 403 for an organization that restricts OAuth apps, or wants SAML, and
// 404 for one they aren't in.
func (g *GitHubLogin) Membership(ctx context.Context, gh GitHub, token, org string) (Membership, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gh.APIURL+"/user/memberships/orgs/"+url.PathEscape(org), nil)
	if err != nil {
		return Membership{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := g.client().Do(req)
	if err != nil {
		return Membership{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	out := Membership{Organization: org}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		out.Role = gen.OwnershipRoleNotOwner
		return out, nil
	case resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") != "0" && resp.Header.Get("Retry-After") == "":
		out.Role = gen.OwnershipRoleUnknown
		return out, nil
	case resp.StatusCode != http.StatusOK:
		return Membership{}, fmt.Errorf("github: the role in %s: %s", org, resp.Status)
	}
	var m struct {
		State        string `json:"state"`
		Role         string `json:"role"`
		Organization struct {
			Login string `json:"login"`
		} `json:"organization"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return Membership{}, err
	}
	if !strings.EqualFold(m.Organization.Login, org) {
		return Membership{}, fmt.Errorf("github: the role in %s: an answer about %q", org, m.Organization.Login)
	}
	out.Organization, out.Role = m.Organization.Login, gen.OwnershipRoleNotOwner
	if m.State == "active" && m.Role == "admin" {
		out.Role = gen.OwnershipRoleOwner
	}
	return out, nil
}

// CreatedApp is a GitHub App made from Angband's manifest (step 14e of plans/several-organizations.md), as GitHub
// gives it once: its key is in PEM, and its secrets angband-api doesn't keep aren't read.
type CreatedApp struct {
	ID       int64  `json:"id"`
	Slug     string `json:"slug"`
	ClientID string `json:"client_id"`
	HTMLURL  string `json:"html_url"`
	PEM      string `json:"pem"`
	Owner    struct {
		Login string `json:"login"`
	} `json:"owner"`
}

// ConvertManifest exchanges a manifest flow's code for the App GitHub created: anyone holding the code may, once,
// within the hour. A code GitHub doesn't know (used, expired, never) is CodeError("bad_code").
func (g *GitHubLogin) ConvertManifest(ctx context.Context, gh GitHub, code string) (CreatedApp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gh.APIURL+"/app-manifests/"+url.PathEscape(code)+"/conversions", nil)
	if err != nil {
		return CreatedApp{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := g.client().Do(req)
	if err != nil {
		return CreatedApp{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity:
		return CreatedApp{}, CodeError("bad_code")
	case resp.StatusCode != http.StatusCreated:
		return CreatedApp{}, fmt.Errorf("github: the App's manifest conversion: %s", resp.Status)
	}
	var a CreatedApp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&a); err != nil {
		return CreatedApp{}, err
	}
	if a.ClientID == "" || a.PEM == "" || a.Owner.Login == "" {
		return CreatedApp{}, errors.New("github: the App's manifest conversion: no client_id, pem or owner")
	}
	return a, nil
}
