// Package controller is angband-controller (plans/phase-7d-triggers.md): it polls GitHub for open issues carrying a
// trigger label, checks who put the label on and that the issue wasn't edited since, claims the issue by swapping
// the label, starts a run (internal/agent) and reports its end on the issue. It never holds a credential: its GitHub
// calls go through the egress gateway with a placeholder, like an agent's.
package controller

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/internal/agent"
)

// The labels the controller puts on an issue as its run goes.
const (
	LabelRunning = "angband:running"
	LabelDone    = "angband:done"
	LabelFailed  = "angband:failed"
	// MaxTask is the most text (title, blank line, body) a run's task may hold.
	MaxTask = 32 << 10
	// MinPollInterval keeps a few watched repositories well within the installation's API limit.
	MinPollInterval = 15 * time.Second
	// SubscriptionSecret is a person's Claude subscription: never for unattended runs (decision 10), unless the run
	// acts as its owner and the cluster allows it (plans/phase-7g-users.md, decision 10: allowPersonal).
	SubscriptionSecret = "CLAUDE_OAUTH"
)

// A trigger's policy: whose identity its runs act with (plans/phase-7g-users.md, decision 10).
const (
	// RunAsFederated: the organization's, in the shared agents' namespace, with Config.Credentials (7d's runs).
	RunAsFederated = "federated"
	// RunAsLabeller: the label's author, who must be a user: in their namespace, with their own default credentials.
	RunAsLabeller = "labeller"
	// RunAsLabellerOrFederated: the label's author if they're a user, else federated.
	RunAsLabellerOrFederated = "labeller-or-federated"
)

// userID is a user's id: a lowercase UUID (the chart's users[].id).
var userID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// User is one of the chart's users, as the controller needs it: who a label's author is.
type User struct {
	ID     string `json:"id"`
	GitHub string `json:"github"`
}

// Config is the controller's ConfigMap (deploy/charts/angband, controller.* in the values).
type Config struct {
	PollInterval string    `json:"pollInterval"`
	MaxRuns      int       `json:"maxRuns"`
	Repositories []string  `json:"repositories"` // owner/repo
	Triggers     []Trigger `json:"triggers"`
	// Deadline, if set, is the runs' deadline (default: the agents' ConfigMap's).
	Deadline string `json:"deadline,omitempty"`
	// Credentials are the runs' credentials, provider → choice (the agents' ConfigMap's format 4); a provider left out
	// gets its default. Never a person's subscription (decision 10 of 7d).
	Credentials map[string]string `json:"credentials,omitempty"`
	// Users are the chart's users: a label's author is matched to one by GitHub handle, ignoring case.
	Users []User `json:"users,omitempty"`
	// AllowPersonal lets a labeller's run use its author's subscription (their preference): whether the subscription's
	// terms allow it is the cluster admin's call. Without it, such a run is refused.
	AllowPersonal bool `json:"allowPersonal,omitempty"`
}

// Trigger is a label that starts a run: with this profile, this command. Each argument of the command is a template
// that fills in one whole argument ({{.Task}}, {{.Number}}, {{.Title}}, {{.URL}}): never shell text.
type Trigger struct {
	Label   string   `json:"label"`
	Profile string   `json:"profile"`
	Command []string `json:"command"`
	// RunAs is whose identity its runs act with: RunAsFederated (the default), RunAsLabeller, RunAsLabellerOrFederated.
	RunAs string `json:"runAs,omitempty"`
	args  []*template.Template
}

// Issue is what a command's templates may use.
type Issue struct {
	Owner, Repo string
	Number      int
	Title, Body string
	URL         string
	Task        string // the title, a blank line, the body
}

// Interval is the polling interval.
func (c *Config) Interval() time.Duration {
	d, _ := time.ParseDuration(c.PollInterval) // checked by ParseConfig
	return d
}

// ParseConfig reads and checks the controller's configuration.
func ParseConfig(data []byte) (*Config, error) {
	var c Config
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return nil, fmt.Errorf("controller config: %w", err)
	}
	if d, err := time.ParseDuration(c.PollInterval); err != nil || d < MinPollInterval {
		return nil, fmt.Errorf("controller config: pollInterval %q: want a duration of at least %s", c.PollInterval, MinPollInterval)
	}
	if c.MaxRuns < 1 {
		return nil, fmt.Errorf("controller config: maxRuns %d: want at least 1", c.MaxRuns)
	}
	if c.Deadline != "" {
		if d, err := time.ParseDuration(c.Deadline); err != nil || d <= 0 {
			return nil, fmt.Errorf("controller config: deadline %q: want a positive duration", c.Deadline)
		}
	}
	if len(c.Repositories) == 0 {
		return nil, fmt.Errorf("controller config: no repositories to watch")
	}
	for _, r := range c.Repositories {
		if _, _, err := agent.ParseRepo(r); err != nil {
			return nil, fmt.Errorf("controller config: repositories: %w", err)
		}
	}
	if len(c.Triggers) == 0 {
		return nil, fmt.Errorf("controller config: no triggers")
	}
	ids, handles := map[string]bool{}, map[string]bool{}
	for i, u := range c.Users {
		switch h := strings.ToLower(u.GitHub); {
		case !userID.MatchString(u.ID):
			return nil, fmt.Errorf("controller config: users[%d].id %q: want a lowercase UUID", i, u.ID)
		case ids[u.ID]:
			return nil, fmt.Errorf("controller config: users[%d].id %s: twice", i, u.ID)
		case h == "":
			return nil, fmt.Errorf("controller config: users[%d] (%s): no github handle", i, u.ID)
		case handles[h]:
			return nil, fmt.Errorf("controller config: users[%d] (%s): github %s is another user's", i, u.ID, u.GitHub)
		default:
			ids[u.ID], handles[h] = true, true
		}
	}
	labels := map[string]bool{}
	for i := range c.Triggers {
		t := &c.Triggers[i]
		switch {
		case t.Label == "" || t.Profile == "" || len(t.Command) == 0:
			return nil, fmt.Errorf("controller config: trigger %d: label, profile and command are required", i)
		case labels[t.Label]:
			return nil, fmt.Errorf("controller config: label %s triggers twice", t.Label)
		case slices.Contains([]string{LabelRunning, LabelDone, LabelFailed}, t.Label):
			return nil, fmt.Errorf("controller config: label %s is the controller's own", t.Label)
		}
		labels[t.Label] = true
		switch t.RunAs {
		case "":
			t.RunAs = RunAsFederated
		case RunAsFederated, RunAsLabellerOrFederated:
		case RunAsLabeller:
			if len(c.Users) == 0 {
				return nil, fmt.Errorf("controller config: trigger %s: runAs %s, but there are no users", t.Label, t.RunAs)
			}
		default:
			return nil, fmt.Errorf("controller config: trigger %s: runAs %q: want %s, %s or %s", t.Label, t.RunAs,
				RunAsFederated, RunAsLabeller, RunAsLabellerOrFederated)
		}
		for _, a := range t.Command {
			tpl, err := template.New("arg").Option("missingkey=error").Parse(a)
			if err != nil {
				return nil, fmt.Errorf("controller config: trigger %s: argument %q: %w", t.Label, a, err)
			}
			t.args = append(t.args, tpl)
		}
		if _, err := t.Render(Issue{Owner: "o", Repo: "r", Number: 1, Title: "t", Body: "b", URL: "u", Task: "t\n\nb"}); err != nil {
			return nil, fmt.Errorf("controller config: trigger %s: %w", t.Label, err)
		}
	}
	return &c, nil
}

// UserOf is the user a GitHub handle is, ignoring case (GitHub's handles are).
func (c *Config) UserOf(login string) (User, bool) {
	for _, u := range c.Users {
		if strings.EqualFold(u.GitHub, login) {
			return u, true
		}
	}
	return User{}, false
}

// Labeller says whether a trigger may run as its label's author: the controller then works in the users'
// namespaces too.
func (c *Config) Labeller() bool {
	return slices.ContainsFunc(c.Triggers, func(t Trigger) bool { return t.RunAs != RunAsFederated })
}

// Namespaces are the namespaces the controller's runs may be in: the shared one, then each user's when a trigger
// may run as its labeller.
func (c *Config) Namespaces(shared string) []string {
	out := []string{shared}
	if c.Labeller() {
		for _, u := range c.Users {
			out = append(out, agent.UserNamespace(u.ID))
		}
	}
	return out
}

// Check holds the triggers against the cluster's profiles and credentials: each profile must exist, and neither a
// profile nor the runs' credentials, as resolved (asked for, else the default), may be a person's subscription
// (decision 10 of 7d: unattended runs use the organization's access).
func (c *Config) Check(agents *agent.Config) error {
	for _, prov := range slices.Sorted(maps.Keys(agents.Credentials)) {
		pr := agents.Credentials[prov]
		choice := c.Credentials[prov]
		if choice == "" {
			choice = pr.Default
		}
		cr, ok := pr.Choices[choice]
		if !ok {
			return fmt.Errorf("credentials: %s=%s is not one of the cluster's choices", prov, choice)
		}
		if cr.Secret == SubscriptionSecret {
			return fmt.Errorf("credentials: %s=%s is %s, a person's subscription: not for unattended runs (set controller.credentials.%s)", prov, choice, SubscriptionSecret, prov)
		}
	}
	for prov := range c.Credentials {
		if _, ok := agents.Credentials[prov]; !ok {
			return fmt.Errorf("credentials: no provider %s in the cluster's %s", prov, agent.ConfigMapName)
		}
	}
	for _, t := range c.Triggers {
		p, ok := agents.Profiles[t.Profile]
		if !ok {
			return fmt.Errorf("trigger %s: no profile %q (the cluster has %s)", t.Label, t.Profile, strings.Join(slices.Sorted(maps.Keys(agents.Profiles)), ", "))
		}
		if slices.Contains(p.Secrets, SubscriptionSecret) {
			return fmt.Errorf("trigger %s: profile %s holds %s, a person's subscription: not for unattended runs", t.Label, t.Profile, SubscriptionSecret)
		}
	}
	return nil
}

// Render is the trigger's command for an issue: one argument per template, whatever the issue's text holds.
func (t *Trigger) Render(is Issue) ([]string, error) {
	out := make([]string, len(t.args))
	for i, tpl := range t.args {
		var b bytes.Buffer
		if err := tpl.Execute(&b, is); err != nil {
			return nil, fmt.Errorf("argument %d: %w", i, err)
		}
		out[i] = b.String()
	}
	return out, nil
}
