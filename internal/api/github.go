package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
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
