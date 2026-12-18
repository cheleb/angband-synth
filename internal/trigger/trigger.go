// Package trigger is a Repository's triggers (plans/phase-8-api-and-web.md, decision 23), checked and ready to use:
// the label, the profile, the command's templates. angband-users checks them before it gives the controller access to
// the repository; angband-controller fills in the command for an issue.
package trigger

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/template"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// SubscriptionSecret is a person's Claude subscription: never for unattended runs (plans/phase-7d-triggers.md,
// decision 10), unless the run acts as its owner and the cluster allows it (plans/phase-7g-users.md, decision 10).
const SubscriptionSecret = "CLAUDE_OAUTH"

// Trigger is a label that starts a run: with this profile, this command. Each argument of the command is a template
// that fills in one whole argument: never shell text.
type Trigger struct {
	Label   string
	Profile string
	RunAs   v1alpha1.RunAs
	args    []*template.Template
}

// Issue is what a command's templates may use.
type Issue struct {
	Owner, Repo string
	Number      int
	Title, Body string
	URL         string
	Task        string // the title, a blank line, the body
}

// Of are a Repository's triggers, with the repository's profile where they name none. The CRD has checked their shape;
// this checks the templates.
func Of(spec *v1alpha1.RepositorySpec) ([]Trigger, error) {
	var out []Trigger
	for _, rt := range spec.Triggers {
		t := Trigger{Label: rt.Label, Profile: rt.Profile, RunAs: rt.RunAs}
		if t.Profile == "" {
			t.Profile = spec.Profile
		}
		if t.RunAs == "" {
			t.RunAs = v1alpha1.RunAsFederated
		}
		for _, a := range rt.Command {
			tpl, err := template.New("arg").Option("missingkey=error").Parse(a)
			if err != nil {
				return nil, fmt.Errorf("trigger %s: argument %q: %w", t.Label, a, err)
			}
			t.args = append(t.args, tpl)
		}
		if _, err := t.Render(Issue{Owner: "o", Repo: "r", Number: 1, Title: "t", Body: "b", URL: "u", Task: "t\n\nb"}); err != nil {
			return nil, fmt.Errorf("trigger %s: %w", t.Label, err)
		}
		out = append(out, t)
	}
	return out, nil
}

// Check holds triggers against the cluster: each profile exists, is one that triggers may use (allowed), and holds no
// person's subscription.
func Check(ts []Trigger, agents *agent.Config, allowed []string) error {
	for _, t := range ts {
		p, ok := agents.Profiles[t.Profile]
		if !ok {
			return fmt.Errorf("trigger %s: no profile %q (the cluster has %s)", t.Label, t.Profile, strings.Join(slices.Sorted(maps.Keys(agents.Profiles)), ", "))
		}
		if slices.Contains(p.Secrets, SubscriptionSecret) {
			return fmt.Errorf("trigger %s: profile %s holds %s, a person's subscription: not for unattended runs", t.Label, t.Profile, SubscriptionSecret)
		}
		if !slices.Contains(allowed, t.Profile) {
			return fmt.Errorf("trigger %s: profile %s isn't one that triggers may use here (%s): an admin adds it to controller.profiles", t.Label, t.Profile, strings.Join(allowed, ", "))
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
