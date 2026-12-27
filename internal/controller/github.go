package controller

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/trigger"
)

// GitHub is the controller's GitHub client: the REST calls and the one GraphQL query plans/phase-7d-triggers.md
// (step 1) checked, nothing else. Its token is a placeholder: angband-authz puts the real one in at the gateway.
type GitHub struct {
	BaseURL string // https://api.github.com
	Token   string // GITHUB_TOKEN: a placeholder
	HTTP    *http.Client
	// Named, if set, says which owners' calls use their own placeholder (plans/several-organizations.md, step 14c):
	// those the watched list names in full. A grant whose scope spans several owners has no plain placeholder, and
	// each owner's calls go through its own installation, so one that fails stops only its own. Lower-cased.
	Named map[string]bool
}

// token is the placeholder for a call on owner's repositories.
func (g *GitHub) token(owner string) string {
	if owner != "" && g.Named[strings.ToLower(owner)] {
		return agent.OwnerPlaceholder(g.Token, owner)
	}
	return g.Token
}

// apiError is GitHub's answer to a failed call.
type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return fmt.Sprintf("github: %d %s", e.Status, e.Msg) }

// do is a call on GitHub; a path under /repos/{owner}/ is that owner's (doAs, for one that doesn't say it).
func (g *GitHub) do(ctx context.Context, method, path string, in, out any) error {
	var owner string
	if rest, ok := strings.CutPrefix(path, "/repos/"); ok {
		owner, _, _ = strings.Cut(rest, "/")
		owner, _ = url.PathUnescape(owner)
	}
	return g.doAs(ctx, owner, method, path, in, out)
}

// doAs is a call on owner's repositories, with its placeholder.
func (g *GitHub) doAs(ctx context.Context, owner, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(g.BaseURL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token(owner))
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var m struct{ Message string }
		_ = json.Unmarshal(b, &m)
		if m.Message == "" {
			m.Message = strings.TrimSpace(string(b[:min(len(b), 200)]))
		}
		return &apiError{Status: resp.StatusCode, Msg: m.Message}
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func repoPath(owner, repo string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

// LabelledIssues are the open issues carrying a label (pull requests left out: GitHub lists them as issues too).
func (g *GitHub) LabelledIssues(ctx context.Context, owner, repo, label string) ([]trigger.Issue, error) {
	var raw []struct {
		Number      int
		Title, Body string
		HTMLURL     string    `json:"html_url"`
		PullRequest *struct{} `json:"pull_request"`
	}
	q := url.Values{"labels": {label}, "state": {"open"}, "per_page": {"100"}}
	if err := g.do(ctx, http.MethodGet, repoPath(owner, repo)+"/issues?"+q.Encode(), nil, &raw); err != nil {
		return nil, err
	}
	var out []trigger.Issue
	for _, r := range raw {
		if r.PullRequest == nil {
			out = append(out, trigger.Issue{Owner: owner, Repo: repo, Number: r.Number, Title: r.Title, Body: r.Body, URL: r.HTMLURL})
		}
	}
	return out, nil
}

// Event is one entry of an issue's events: a label put on or taken off, or a title change.
type Event struct {
	Event, Label, Actor string
	At                  time.Time
}

// Events are an issue's events, oldest first.
func (g *GitHub) Events(ctx context.Context, owner, repo string, n int) ([]Event, error) {
	var raw []struct {
		Event     string
		Actor     struct{ Login string }
		Label     struct{ Name string }
		CreatedAt time.Time `json:"created_at"`
	}
	if err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/issues/%d/events?per_page=100", repoPath(owner, repo), n), nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Event, len(raw))
	for i, r := range raw {
		out[i] = Event{Event: r.Event, Label: r.Label.Name, Actor: r.Actor.Login, At: r.CreatedAt}
	}
	return out, nil
}

// LastEdited is when the issue's body was last edited (GraphQL's lastEditedAt), zero if never. The REST API's
// updated_at also moves with a label, so it can't tell (plans/phase-7d-triggers.md, step 1).
func (g *GitHub) LastEdited(ctx context.Context, owner, repo string, n int) (time.Time, error) {
	in := map[string]any{
		"query":     "query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){issue(number:$number){lastEditedAt}}}",
		"variables": map[string]any{"owner": owner, "name": repo, "number": n},
	}
	var out struct {
		Data struct {
			Repository *struct {
				Issue *struct {
					LastEditedAt *time.Time `json:"lastEditedAt"`
				}
			}
		}
		Errors []struct{ Message string }
	}
	if err := g.doAs(ctx, owner, http.MethodPost, "/graphql", in, &out); err != nil {
		return time.Time{}, err
	}
	if len(out.Errors) > 0 || out.Data.Repository == nil || out.Data.Repository.Issue == nil {
		msg := "no such issue"
		if len(out.Errors) > 0 {
			msg = out.Errors[0].Message
		}
		return time.Time{}, fmt.Errorf("github graphql: %s#%d: %s", owner+"/"+repo, n, msg)
	}
	if t := out.Data.Repository.Issue.LastEditedAt; t != nil {
		return *t, nil
	}
	return time.Time{}, nil
}

// Permission is the user's permission on the repository: admin, write, read or none (GitHub's permission field,
// where maintain reads write and triage reads read).
func (g *GitHub) Permission(ctx context.Context, owner, repo, user string) (string, error) {
	var out struct{ Permission string }
	err := g.do(ctx, http.MethodGet, repoPath(owner, repo)+"/collaborators/"+url.PathEscape(user)+"/permission", nil, &out)
	if e, ok := err.(*apiError); ok && e.Status == http.StatusNotFound {
		return "none", nil
	}
	return out.Permission, err
}

// Installed finds a repository, ignoring case, among those this token reaches: the App is installed on it (and the
// catalog's ceiling, if the secret has one, includes it). It returns owner/repo as GitHub spells it. Asking about the repository itself wouldn't
// do: a public one answers whether the App is installed or not.
func (g *GitHub) Installed(ctx context.Context, repository string) (string, bool, error) {
	var found string
	err := g.reached(ctx, func(r installedRepository) bool {
		if strings.EqualFold(r.FullName, repository) {
			found = r.FullName
		}
		return found == ""
	})
	if err != nil {
		return "", false, err
	}
	return found, found != "", nil
}

// Reached are the owner's repositories this token reaches, as owner/repo, without the archived ones: nothing is
// written there any more.
func (g *GitHub) Reached(ctx context.Context, owner string) ([]string, error) {
	var out []string
	err := g.reached(ctx, func(r installedRepository) bool {
		if o, _, _ := strings.Cut(r.FullName, "/"); !r.Archived && strings.EqualFold(o, owner) {
			out = append(out, r.FullName)
		}
		return true
	})
	if err != nil { // never a part of them, as if it were all
		return nil, err
	}
	return out, nil
}

type installedRepository struct {
	FullName string `json:"full_name"`
	Archived bool
}

// reached gives f each repository this token reaches, page after page, until f says false.
func (g *GitHub) reached(ctx context.Context, f func(installedRepository) bool) error {
	const perPage = 100
	for page := 1; ; page++ {
		var out struct{ Repositories []installedRepository }
		if err := g.do(ctx, http.MethodGet, fmt.Sprintf("/installation/repositories?per_page=%d&page=%d", perPage, page), nil, &out); err != nil {
			return err
		}
		for _, r := range out.Repositories {
			if !f(r) {
				return nil
			}
		}
		if len(out.Repositories) < perPage {
			return nil
		}
	}
}

// PermissionOf is an account's permission on the repository, like Permission, by the account's number: a handle can be
// renamed, then taken by someone else.
func (g *GitHub) PermissionOf(ctx context.Context, owner, repo string, id int64) (string, error) {
	var u struct{ Login string }
	if err := g.doAs(ctx, owner, http.MethodGet, fmt.Sprintf("/user/%d", id), nil, &u); err != nil {
		return "", err
	}
	var out struct {
		Permission string
		User       struct{ ID int64 }
	}
	err := g.do(ctx, http.MethodGet, repoPath(owner, repo)+"/collaborators/"+url.PathEscape(u.Login)+"/permission", nil, &out)
	if e, ok := err.(*apiError); ok && e.Status == http.StatusNotFound {
		return "none", nil
	}
	if err != nil {
		return "", err
	}
	if out.User.ID != id { // renamed between the two calls
		return "none", nil
	}
	return out.Permission, nil
}

// RemoveLabel takes a label off; it says whether this call removed it (false: it wasn't there, someone else took it).
func (g *GitHub) RemoveLabel(ctx context.Context, owner, repo string, n int, label string) (bool, error) {
	err := g.do(ctx, http.MethodDelete, fmt.Sprintf("%s/issues/%d/labels/%s", repoPath(owner, repo), n, url.PathEscape(label)), nil, nil)
	if e, ok := err.(*apiError); ok && e.Status == http.StatusNotFound {
		return false, nil
	}
	return err == nil, err
}

// AddLabel puts a label on.
func (g *GitHub) AddLabel(ctx context.Context, owner, repo string, n int, label string) error {
	return g.do(ctx, http.MethodPost, fmt.Sprintf("%s/issues/%d/labels", repoPath(owner, repo), n), map[string]any{"labels": []string{label}}, nil)
}

// Comment comments on the issue.
func (g *GitHub) Comment(ctx context.Context, owner, repo string, n int, body string) error {
	return g.do(ctx, http.MethodPost, fmt.Sprintf("%s/issues/%d/comments", repoPath(owner, repo), n), map[string]string{"body": body}, nil)
}

// Comments are the bodies of an issue's comments, oldest first (the first 100).
func (g *GitHub) Comments(ctx context.Context, owner, repo string, n int) ([]string, error) {
	var raw []struct{ Body string }
	if err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/issues/%d/comments?per_page=100", repoPath(owner, repo), n), nil, &raw); err != nil {
		return nil, err
	}
	out := make([]string, len(raw))
	for i, r := range raw {
		out[i] = r.Body
	}
	return out, nil
}

// BotPullsSince are the URLs of the pull requests a bot (the App) opened on the repository since a time: the run's
// PRs, best effort (the App's PRs from another run at the same time would show too).
func (g *GitHub) BotPullsSince(ctx context.Context, owner, repo string, since time.Time) ([]string, error) {
	var raw []struct {
		HTMLURL   string    `json:"html_url"`
		CreatedAt time.Time `json:"created_at"`
		User      struct{ Type string }
	}
	q := url.Values{"state": {"all"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {"30"}}
	if err := g.do(ctx, http.MethodGet, repoPath(owner, repo)+"/pulls?"+q.Encode(), nil, &raw); err != nil {
		return nil, err
	}
	var out []string
	for _, p := range raw {
		if p.User.Type == "Bot" && !p.CreatedAt.Before(since.Truncate(time.Second)) {
			out = append(out, p.HTMLURL)
		}
	}
	return out, nil
}

// GatewayClient is the controller's HTTP client: every connection goes to the egress gateway (gateway, host:port),
// and TLS keeps the URL's host name and verifies it against Angband's CA (caFile) only, as an agent's would. The
// gateway then routes by SNI, and angband-authz puts the token in place of the placeholder.
func GatewayClient(gateway, caFile string) (*http.Client, error) {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("the gateway's CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("the gateway's CA (%s): no certificate", caFile)
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	t := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, gateway)
		},
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        4,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &http.Client{Transport: t, Timeout: 30 * time.Second}, nil
}

// WaitForGateway waits until a TCP connection to the gateway opens, at most d: a new pod's network may not be ready
// at its first instant (7d's step 7: the controller's first poll was refused "after 0 ms"). It says how long it
// waited, or that it gave up (the polls then report their own errors).
func WaitForGateway(ctx context.Context, addr string, d time.Duration) (time.Duration, error) {
	start := time.Now()
	for {
		c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", addr)
		if err == nil {
			c.Close()
			return time.Since(start), nil
		}
		if time.Since(start) >= d || ctx.Err() != nil {
			return time.Since(start), fmt.Errorf("the gateway (%s) not reachable after %s: %w", addr, d, err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
}
