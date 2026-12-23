package trigger

import (
	"slices"
	"strings"
	"testing"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

func spec(command ...string) *v1alpha1.RepositorySpec {
	return &v1alpha1.RepositorySpec{Repository: "o/r", Profile: "orca", Triggers: []v1alpha1.RepositoryTrigger{{Label: "go", Command: command}}}
}

func TestOf(t *testing.T) {
	ts, err := Of(spec("orca", "{{.Task}}"))
	if err != nil || len(ts) != 1 || ts[0].Profile != "orca" || ts[0].RunAs != v1alpha1.RunAsLabeller {
		t.Fatalf("%+v, %v: want the repository's profile, as the labeller (step 15d)", ts, err)
	}
	// Whatever the issue's text holds stays one argument, unread: a template in it isn't one.
	got, err := ts[0].Render(Issue{Task: "$(rm -rf /) {{.Number}}"})
	if err != nil || !slices.Equal(got, []string{"orca", "$(rm -rf /) {{.Number}}"}) {
		t.Errorf("%q, %v", got, err)
	}
	s := spec("x")
	s.Triggers[0].Profile, s.Triggers[0].RunAs = "own", v1alpha1.RunAsLabeller
	if ts, _ = Of(s); ts[0].Profile != "own" || ts[0].RunAs != v1alpha1.RunAsLabeller {
		t.Errorf("%+v: want the trigger's own", ts[0])
	}
	for name, arg := range map[string]string{"a broken template": "{{.Task", "an unknown field": "{{.Secret}}"} {
		if _, err := Of(spec(arg)); err == nil || !strings.Contains(err.Error(), "trigger go") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheck(t *testing.T) {
	agents := &agent.Config{Profiles: map[string]agent.Profile{
		"orca": {Secrets: []string{"GITHUB_APP_RW"}}, "mirror": {Secrets: []string{"MIRROR_READ"}}, "sub": {Secrets: []string{SubscriptionSecret}}}}
	for _, c := range []struct{ profile, want string }{
		{"orca", ""}, {"gone", "no profile"}, {"sub", "subscription"}, {"mirror", "usable by triggers"},
	} {
		s := spec("x")
		s.Profile = c.profile
		ts, _ := Of(s)
		err := Check(ts, agents, []string{"orca", "sub"})
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.profile, err, c.want)
		}
	}
}
