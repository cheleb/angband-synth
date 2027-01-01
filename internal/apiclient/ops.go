package apiclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Info is the API's version and how to log in (no token needed).
func (c *Client) Info(ctx context.Context) (gen.Info, error) {
	var out gen.Info
	return out, c.call(ctx, http.MethodGet, "/info", nil, nil, &out)
}

// StartLogin starts GitHub's device flow.
func (c *Client) StartLogin(ctx context.Context) (gen.DeviceLogin, error) {
	var out gen.DeviceLogin
	return out, c.call(ctx, http.MethodPost, "/login/device", nil, nil, &out)
}

// finish asks, at a path, whether the code has been approved: a token, or retry (seconds) while it hasn't.
func (c *Client) finish(ctx context.Context, path, loginID string) (tok *gen.Token, retry int, err error) {
	req, err := c.request(ctx, http.MethodPost, path, nil, gen.DeviceTokenRequest{LoginId: loginID}, "application/json")
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted {
		var p gen.LoginPending
		if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
			return nil, 0, err
		}
		return nil, max(p.RetryAfter, 1), nil
	}
	var t gen.Token
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return nil, 0, err
	}
	return &t, 0, nil
}

// Login runs GitHub's device flow through the API: show tells the person where to go and what code to type; it
// returns the token once they have approved.
func (c *Client) Login(ctx context.Context, show func(gen.DeviceLogin)) (*gen.Token, error) {
	return c.device(ctx, "/login/device/token", show)
}

// SignUp is Login for an account that isn't a user yet: it becomes one, pending.
func (c *Client) SignUp(ctx context.Context, show func(gen.DeviceLogin)) (*gen.Token, error) {
	return c.device(ctx, "/signup", show)
}

func (c *Client) device(ctx context.Context, path string, show func(gen.DeviceLogin)) (*gen.Token, error) {
	dl, err := c.StartLogin(ctx)
	if err != nil {
		return nil, err
	}
	show(dl)
	wait := time.Duration(max(dl.Interval, 1)) * time.Second
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		tok, retry, err := c.finish(ctx, path, dl.LoginId)
		if err != nil || tok != nil {
			return tok, err
		}
		wait = time.Duration(retry) * time.Second
	}
}

// Users are all the users, the pending ones first (an admin's).
func (c *Client) Users(ctx context.Context) ([]gen.User, error) {
	var l gen.UserList
	err := c.call(ctx, http.MethodGet, "/users", nil, nil, &l)
	return l.Users, err
}

// AddUser makes a GitHub account a user, active (an admin's).
func (c *Client) AddUser(ctx context.Context, handle string) (gen.User, error) {
	var out gen.User
	return out, c.call(ctx, http.MethodPost, "/users", nil, gen.UserAddition{Github: handle}, &out)
}

// SetUserState approves (active), suspends or lets back in a user (an admin's).
func (c *Client) SetUserState(ctx context.Context, id string, st gen.UserUpdateState) error {
	return c.call(ctx, http.MethodPatch, "/users/"+url.PathEscape(id), nil, gen.UserUpdate{State: st}, nil)
}

// SetUserFederated grants a user the organization's Claude access in a GitHub organization, for their agents, their
// runs, both, or neither (taken back) (an admin's).
func (c *Client) SetUserFederated(ctx context.Context, id, owner string, agents, runs bool) error {
	return c.call(ctx, http.MethodPut, "/users/"+url.PathEscape(id)+"/federated/"+url.PathEscape(owner), nil,
		gen.FederatedChange{Agents: &agents, Runs: &runs}, nil)
}

// GrantUserOrganization grants a user a GitHub organization to work in (an admin's).
func (c *Client) GrantUserOrganization(ctx context.Context, id, owner string) error {
	return c.call(ctx, http.MethodPut, "/users/"+url.PathEscape(id)+"/organizations/"+url.PathEscape(owner), nil, nil, nil)
}

// RevokeUserOrganization takes one back, with the organization's Claude access there (an admin's).
func (c *Client) RevokeUserOrganization(ctx context.Context, id, owner string) error {
	return c.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(id)+"/organizations/"+url.PathEscape(owner), nil, nil, nil)
}

// RejectUser forgets a pending user (an admin's).
func (c *Client) RejectUser(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(id), nil, nil, nil)
}

// Repositories are the declared repositories, with their triggers.
func (c *Client) Repositories(ctx context.Context) ([]gen.DeclaredRepository, error) {
	var l gen.DeclaredRepositoryList
	err := c.call(ctx, http.MethodGet, "/repositories", nil, nil, &l)
	return l.Repositories, err
}

// DeclareRepository declares a repository the user is an admin of, on GitHub.
func (c *Client) DeclareRepository(ctx context.Context, d gen.RepositoryDeclaration) (gen.DeclaredRepository, error) {
	var out gen.DeclaredRepository
	return out, c.call(ctx, http.MethodPost, "/repositories", nil, d, &out)
}

func repositoryPath(owner, repo string) string {
	return "/repositories/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

// UpdateRepository replaces a declared repository's profile and triggers.
func (c *Client) UpdateRepository(ctx context.Context, owner, repo string, t gen.RepositoryTriggers) (gen.DeclaredRepository, error) {
	var out gen.DeclaredRepository
	return out, c.call(ctx, http.MethodPut, repositoryPath(owner, repo), nil, t, &out)
}

// RemoveRepository removes a declared repository.
func (c *Client) RemoveRepository(ctx context.Context, owner, repo string) error {
	return c.call(ctx, http.MethodDelete, repositoryPath(owner, repo), nil, nil, nil)
}

// Secrets are the personal secrets there are, and when the user stored theirs: never a value.
func (c *Client) Secrets(ctx context.Context) ([]gen.PersonalSecret, error) {
	var l gen.PersonalSecretList
	err := c.call(ctx, http.MethodGet, "/me/secrets", nil, nil, &l)
	return l.Secrets, err
}

// PutSecret stores the user's own value of a personal secret.
func (c *Client) PutSecret(ctx context.Context, name, value string) error {
	return c.call(ctx, http.MethodPut, "/me/secrets/"+url.PathEscape(name), nil, gen.PersonalSecretValue{Value: value}, nil)
}

// DeleteSecret removes it.
func (c *Client) DeleteSecret(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodDelete, "/me/secrets/"+url.PathEscape(name), nil, nil, nil)
}

// Me is the token's user.
func (c *Client) Me(ctx context.Context) (gen.Me, error) {
	var out gen.Me
	return out, c.call(ctx, http.MethodGet, "/me", nil, nil, &out)
}

// List is the user's agents (name == "") or one.
func (c *Client) List(ctx context.Context, name string) ([]agent.Status, error) {
	if name != "" {
		var a gen.Agent
		if err := c.call(ctx, http.MethodGet, "/agents/"+url.PathEscape(name), nil, nil, &a); err != nil {
			return nil, err
		}
		return []agent.Status{StatusOf(a)}, nil
	}
	var l gen.AgentList
	if err := c.call(ctx, http.MethodGet, "/agents", nil, nil, &l); err != nil {
		return nil, err
	}
	out := make([]agent.Status, 0, len(l.Agents))
	for _, a := range l.Agents {
		out = append(out, StatusOf(a))
	}
	return out, nil
}

// Up starts an agent, or resumes a start; each step goes to progress as it happens.
func (c *Client) Up(ctx context.Context, o agent.UpOptions, progress func(string)) error {
	name := o.Name
	if name == "" {
		n, err := agent.Name(o.Repo)
		if err != nil {
			return err
		}
		name = n
	}
	body := gen.AgentStart{Repository: o.Owner + "/" + o.Repo}
	if o.Profile != "" {
		body.Profile = &o.Profile
	}
	if o.TTL > 0 {
		body.TtlSeconds = new(int(o.TTL / time.Second))
	}
	if len(o.Credentials) > 0 {
		body.Credentials = &o.Credentials
	}
	req, err := c.request(ctx, http.MethodPut, "/agents/"+url.PathEscape(name), nil, body, "text/event-stream")
	if err != nil {
		return err
	}
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	done := false
	err = events(resp.Body, func(ev string, data []byte) error {
		switch ev {
		case "progress":
			var p gen.Progress
			if err := json.Unmarshal(data, &p); err == nil && progress != nil {
				progress(p.Message)
			}
		case "done":
			done = true
		case "error":
			return errorEvent(data)
		}
		return nil
	})
	switch {
	case err != nil:
		return err
	case !done:
		return fmt.Errorf("angband-api: the start of %s stopped without an answer: ask again to resume it", name)
	}
	return nil
}

// Extend moves the agent's grant's expiry to now + ttl.
func (c *Client) Extend(ctx context.Context, name string, ttl time.Duration) (time.Time, error) {
	var out gen.Expiry
	err := c.call(ctx, http.MethodPost, "/agents/"+url.PathEscape(name)+"/extend", nil, gen.Extension{TtlSeconds: int(ttl / time.Second)}, &out)
	return out.ExpiresAt, err
}

// Check checks the agent's image against the agent image contract.
func (c *Client) Check(ctx context.Context, name string) ([]agent.Result, error) {
	var cc gen.ContractCheck
	if err := c.call(ctx, http.MethodGet, "/agents/"+url.PathEscape(name)+"/check", nil, nil, &cc); err != nil {
		return nil, err
	}
	out := make([]agent.Result, 0, len(cc.Rules))
	for _, r := range cc.Rules {
		res := agent.Result{Rule: r.Rule, OK: r.Passed}
		if r.Detail != nil {
			res.Detail = *r.Detail
		}
		out = append(out, res)
	}
	return out, nil
}

// Down deletes the agent, and its workspace unless kept.
func (c *Client) Down(ctx context.Context, name string, keepWorkspace bool) error {
	q := url.Values{}
	if keepWorkspace {
		q.Set("keepWorkspace", "true")
	}
	return c.call(ctx, http.MethodDelete, "/agents/"+url.PathEscape(name), q, nil, nil)
}

// owner is whose runs are asked for.
func (c *Client) owner() url.Values {
	q := url.Values{}
	if c.Organization {
		q.Set("owner", string(gen.RunOwnerOrganization))
	}
	return q
}

// Runs is the user's runs (name == "") or one.
func (c *Client) Runs(ctx context.Context, name string) ([]agent.RunStatus, error) {
	if name != "" {
		var r gen.Run
		if err := c.call(ctx, http.MethodGet, "/runs/"+url.PathEscape(name), c.owner(), nil, &r); err != nil {
			return nil, err
		}
		return []agent.RunStatus{RunStatusOf(r)}, nil
	}
	var l gen.RunList
	if err := c.call(ctx, http.MethodGet, "/runs", c.owner(), nil, &l); err != nil {
		return nil, err
	}
	out := make([]agent.RunStatus, 0, len(l.Runs))
	for _, r := range l.Runs {
		out = append(out, RunStatusOf(r))
	}
	return out, nil
}

// IsRun says whether name is one of the user's runs.
func (c *Client) IsRun(ctx context.Context, name string) (bool, error) {
	_, err := c.Runs(ctx, name)
	if p, ok := ProblemOf(err); ok && p.Code == gen.NotFound {
		return false, nil
	}
	return err == nil, err
}

// DownRun stops a run, or removes a finished one.
func (c *Client) DownRun(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodDelete, "/runs/"+url.PathEscape(name), nil, nil, nil)
}

// Output writes the run's output to w; with follow, until the run ends.
func (c *Client) Output(ctx context.Context, name string, follow bool, w io.Writer) error {
	q := c.owner()
	if follow {
		q.Set("follow", "true")
	}
	req, err := c.request(ctx, http.MethodGet, "/runs/"+url.PathEscape(name)+"/output", q, nil, "text/plain")
	if err != nil {
		return err
	}
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(w, resp.Body)
	return err
}

// Decisions are what the gateway decided for the agent's requests since since; with follow, then each new one,
// until ctx ends.
func (c *Client) Decisions(ctx context.Context, name string, since time.Time, follow bool, emit func(agent.Decision)) error {
	q := url.Values{"since": {since.UTC().Format(time.RFC3339)}}
	path := "/agents/" + url.PathEscape(name) + "/decisions"
	if !follow {
		var l gen.DecisionList
		if err := c.call(ctx, http.MethodGet, path, q, nil, &l); err != nil {
			return err
		}
		for _, d := range l.Decisions {
			emit(DecisionOf(d))
		}
		return nil
	}
	q.Set("follow", "true")
	req, err := c.request(ctx, http.MethodGet, path, q, nil, "text/event-stream")
	if err != nil {
		return err
	}
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	err = events(resp.Body, func(ev string, data []byte) error {
		switch ev {
		case "decision":
			var d gen.Decision
			if err := json.Unmarshal(data, &d); err != nil {
				return fmt.Errorf("angband-api: a decision: %w", err)
			}
			emit(DecisionOf(d))
		case "error":
			return errorEvent(data)
		}
		return nil
	})
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// StatusOf is an agent as internal/agent says it: the words the CLI has always printed.
func StatusOf(a gen.Agent) agent.Status {
	st := agent.Status{Name: a.Name, Repo: a.Repository}
	if a.Harness != nil {
		st.Harness = *a.Harness
	}
	detail := func(fallback string) string {
		if a.Detail != nil && *a.Detail != "" {
			return *a.Detail
		}
		return fallback
	}
	switch a.State {
	case gen.AgentStateReady:
		st.Pod = "Ready"
	case gen.AgentStateMissing:
		st.Pod = "missing"
	default:
		st.Pod = detail(string(a.State))
	}
	switch a.Grant.State {
	case gen.GrantStateAccepted:
		st.Grant = "Accepted"
	case gen.GrantStatePending:
		st.Grant = "pending"
	case gen.GrantStateMissing:
		st.Grant = "missing"
	default:
		st.Grant = "refused"
		if a.Grant.Reason != nil {
			st.Grant = *a.Grant.Reason
		}
	}
	if a.Grant.ExpiresAt != nil {
		st.ExpiresAt = *a.Grant.ExpiresAt
	}
	if a.Grant.Secrets != nil {
		st.Secrets = *a.Grant.Secrets
	}
	if a.Grant.Hosts != nil {
		st.Hosts = *a.Grant.Hosts
	}
	switch a.Workspace.State {
	case gen.AgentWorkspaceStateReady:
		st.Workspace = "Bound"
	case gen.AgentWorkspaceStatePending:
		st.Workspace = "Pending"
	case gen.AgentWorkspaceStateLost:
		st.Workspace = "Lost"
	default:
		st.Workspace = "missing"
	}
	return st
}

var runStates = map[gen.RunState]string{gen.RunStatePending: "Pending", gen.RunStateRunning: "Running", gen.RunStateEnding: "Ending",
	gen.RunStateSucceeded: "Succeeded", gen.RunStateFailed: "Failed", gen.RunStateDeadlineExceeded: "DeadlineExceeded"}

// RunStatusOf is a run as internal/agent says it.
func RunStatusOf(r gen.Run) agent.RunStatus {
	out := agent.RunStatus{Name: r.Name, Repo: r.Repository, State: runStates[r.State]}
	if out.State == "" {
		out.State = string(r.State)
	}
	if r.Harness != nil {
		out.Harness = *r.Harness
	}
	if r.StartedAt != nil {
		out.Started = *r.StartedAt
	}
	if r.DurationSeconds != nil {
		out.Duration = time.Duration(*r.DurationSeconds) * time.Second
	}
	if r.ExitCode != nil {
		out.ExitCode = new(int32(*r.ExitCode))
	}
	if r.Reason != nil {
		out.Reason = *r.Reason
	}
	if r.Trigger != nil {
		out.Labels = map[string]string{"angband.io/issue": strconv.Itoa(r.Trigger.Issue)}
		out.Annotations = map[string]string{"angband.io/trigger": r.Trigger.Label}
	}
	return out
}

// DecisionOf is a decision as a record: the API's own fields (verdict, method, host, path, secrets, reason,
// detail, leak), which the CLI prints in one line or as JSON.
func DecisionOf(d gen.Decision) agent.Decision {
	rec := map[string]any{"time": d.Time.Format(time.RFC3339Nano), "verdict": string(d.Verdict), "method": d.Method, "host": d.Host, "path": d.Path}
	if d.Secrets != nil {
		s := make([]any, 0, len(*d.Secrets))
		for _, x := range *d.Secrets {
			s = append(s, x)
		}
		rec["secrets"] = s
	}
	for k, v := range map[string]*string{"reason": d.Reason, "detail": d.Detail} {
		if v != nil && strings.TrimSpace(*v) != "" {
			rec[k] = *v
		}
	}
	if d.Leak != nil {
		rec["leak"] = *d.Leak
	}
	return agent.Decision{Time: d.Time, Record: rec}
}

// Organizations are the GitHub organizations Angband works in (an admin's).
func (c *Client) Organizations(ctx context.Context) ([]gen.Organization, error) {
	var l gen.OrganizationList
	err := c.call(ctx, http.MethodGet, "/organizations", nil, nil, &l)
	return l.Organizations, err
}

// StartOrganization starts onboarding one: what the browser posts to GitHub (an admin's).
func (c *Client) StartOrganization(ctx context.Context, s gen.OrganizationStart) (gen.OrganizationManifest, error) {
	var out gen.OrganizationManifest
	return out, c.call(ctx, http.MethodPost, "/organizations", nil, s, &out)
}

// FinishOrganizationApp hands GitHub's code over: the App's key goes into the store.
func (c *Client) FinishOrganizationApp(ctx context.Context, owner, code, state string) (gen.Organization, error) {
	var out gen.Organization
	return out, c.call(ctx, http.MethodPost, "/organizations/"+url.PathEscape(owner)+"/app", nil, gen.OrganizationApp{Code: code, State: state}, &out)
}

// SetOrganizationInstallation says where the App was installed; angband-authz checks it.
func (c *Client) SetOrganizationInstallation(ctx context.Context, owner, id string) (gen.Organization, error) {
	var out gen.Organization
	return out, c.call(ctx, http.MethodPut, "/organizations/"+url.PathEscape(owner)+"/installation", nil, gen.OrganizationInstallation{InstallationId: id}, &out)
}

// ApproveOrganization accepts a user, by id, as an organization's onboarder (an admin's).
func (c *Client) ApproveOrganization(ctx context.Context, owner, user string) (gen.Organization, error) {
	id, err := uuid.Parse(user)
	if err != nil {
		return gen.Organization{}, err
	}
	var out gen.Organization
	return out, c.call(ctx, http.MethodPut, "/organizations/"+url.PathEscape(owner)+"/approval", nil, gen.OrganizationApproval{User: id}, &out)
}

// Onboardings are the organizations an admin accepted the user to onboard.
func (c *Client) Onboardings(ctx context.Context) ([]gen.Organization, error) {
	var l gen.OrganizationList
	err := c.call(ctx, http.MethodGet, "/me/onboardings", nil, nil, &l)
	return l.Organizations, err
}

// SetOrganizationAnthropic links an organization to an Anthropic organization, or to none ("").
func (c *Client) SetOrganizationAnthropic(ctx context.Context, owner, name string) (gen.Organization, error) {
	var out gen.Organization
	body := gen.OrganizationAnthropic{}
	if name != "" {
		body.Name = &name
	}
	return out, c.call(ctx, http.MethodPut, "/organizations/"+url.PathEscape(owner)+"/anthropic", nil, body, &out)
}

// AnthropicOrganizations are those an organization may be linked to (an admin's).
func (c *Client) AnthropicOrganizations(ctx context.Context) ([]gen.AnthropicOrganization, error) {
	var l gen.AnthropicOrganizationList
	err := c.call(ctx, http.MethodGet, "/anthropic-organizations", nil, nil, &l)
	return l.AnthropicOrganizations, err
}

// AddAnthropicOrganization adds one, with its IDs; angband-authz checks it (an admin's).
func (c *Client) AddAnthropicOrganization(ctx context.Context, o gen.AnthropicOrganizationNew) (gen.AnthropicOrganization, error) {
	var out gen.AnthropicOrganization
	return out, c.call(ctx, http.MethodPost, "/anthropic-organizations", nil, o, &out)
}

// RemoveAnthropicOrganization removes one added through the API, that no organization links.
func (c *Client) RemoveAnthropicOrganization(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodDelete, "/anthropic-organizations/"+url.PathEscape(name), nil, nil, nil)
}

// SetOrganizationGoogle links an organization to a Google Cloud project, or to none ("").
func (c *Client) SetOrganizationGoogle(ctx context.Context, owner, name string) (gen.Organization, error) {
	var out gen.Organization
	body := gen.OrganizationGoogle{}
	if name != "" {
		body.Name = &name
	}
	return out, c.call(ctx, http.MethodPut, "/organizations/"+url.PathEscape(owner)+"/google", nil, body, &out)
}

// GoogleCloudProjects are those an organization may be linked to (an admin's).
func (c *Client) GoogleCloudProjects(ctx context.Context) ([]gen.GoogleCloudProject, error) {
	var l gen.GoogleCloudProjectList
	err := c.call(ctx, http.MethodGet, "/google-cloud-projects", nil, nil, &l)
	return l.GoogleCloudProjects, err
}

// AddGoogleCloudProject adds one, with its IDs; angband-authz checks it (an admin's).
func (c *Client) AddGoogleCloudProject(ctx context.Context, p gen.GoogleCloudProjectNew) (gen.GoogleCloudProject, error) {
	var out gen.GoogleCloudProject
	return out, c.call(ctx, http.MethodPost, "/google-cloud-projects", nil, p, &out)
}

// RemoveGoogleCloudProject removes one added through the API, that no organization links.
func (c *Client) RemoveGoogleCloudProject(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodDelete, "/google-cloud-projects/"+url.PathEscape(name), nil, nil, nil)
}

// AgentImages are the images agents may run.
func (c *Client) AgentImages(ctx context.Context) (gen.AgentImageList, error) {
	var l gen.AgentImageList
	return l, c.call(ctx, http.MethodGet, "/agent-images", nil, nil, &l)
}

// AddAgentImage adds one; angband-users inspects it (an admin's).
func (c *Client) AddAgentImage(ctx context.Context, image string) (gen.AgentImage, error) {
	var out gen.AgentImage
	return out, c.call(ctx, http.MethodPost, "/agent-images", nil, gen.AgentImageNew{Image: image}, &out)
}

// InspectAgentImage has one inspected again, by its name in the list (an admin's).
func (c *Client) InspectAgentImage(ctx context.Context, name string) (gen.AgentImage, error) {
	var out gen.AgentImage
	return out, c.call(ctx, http.MethodPost, "/agent-images/"+url.PathEscape(name)+"/inspect", nil, nil, &out)
}

// RemoveAgentImage removes one added through the API, that no profile names.
func (c *Client) RemoveAgentImage(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodDelete, "/agent-images/"+url.PathEscape(name), nil, nil, nil)
}

// RemoveOrganization stops working in an organization onboarded through the API.
func (c *Client) RemoveOrganization(ctx context.Context, owner string) error {
	return c.call(ctx, http.MethodDelete, "/organizations/"+url.PathEscape(owner), nil, nil, nil)
}
