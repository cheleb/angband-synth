package agent

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// format6 is format5 with a second provider, gemini, and three harnesses: claude's, other's with an image, and bare's
// without one.
var format6 = strings.Replace(strings.Replace(format5, "version: 5\n", "version: 6\n", 1), "image: example.org/agent:1\n", `  gemini:
    default: personal
    choices:
      personal: {secret: GEMINI_API_KEY, env: {GEMINI_API_KEY: ANGBAND_PH_GEMINI_API_KEY}, hosts: [generativelanguage.googleapis.com]}
harnesses:
  claude: {credentials: [anthropic]}
  other: {image: "example.org/other:1", credentials: [gemini]}
  bare: {credentials: []}
image: example.org/agent:1
`, 1)

func harnessed(t *testing.T) *Config {
	t.Helper()
	c := mustConfig(t, format6)
	base := v1alpha1.ProfileSpec{Hosts: []string{"github.com"}}
	object := func(name, harness, image string) v1alpha1.Profile {
		s := base
		s.Harness, s.Image = harness, image
		return *profileObject(name, s)
	}
	c, err := c.WithProfiles([]v1alpha1.Profile{object("repo-rw", "", ""), object("named", "claude", ""), object("other", "other", ""),
		object("own-image", "other", "example.org/mine:1"), object("bare", "bare", ""), object("bare-image", "bare", "example.org/bare:1"),
		object("gone", "gone", "")})
	if err != nil {
		t.Fatal(err) // a profile whose harness is gone doesn't stop the others
	}
	return c
}

// An agent gets its harness's credentials and image, and nothing of another harness's.
func TestHarness(t *testing.T) {
	c := harnessed(t)
	claude, gemini := []string{"ANTHROPIC_FEDERATED", "ANTHROPIC_AUTH_TOKEN", "api.anthropic.com"}, []string{"GEMINI_API_KEY", "GEMINI_API_KEY", "generativelanguage.googleapis.com"}
	for profile, want := range map[string]struct {
		image     string
		has, not  []string
		nothingOf bool // no credential at all
	}{
		"repo-rw":    {image: "example.org/agent:1", has: claude, not: gemini},
		"named":      {image: "example.org/agent:1", has: claude, not: gemini},
		"other":      {image: "example.org/other:1", has: gemini, not: claude},
		"own-image":  {image: "example.org/mine:1", has: gemini, not: claude},
		"bare-image": {image: "example.org/bare:1", nothingOf: true},
	} {
		t.Run(profile, func(t *testing.T) {
			s := spec()
			s.Profile = profile
			g, err := Grant(c, s)
			if err != nil {
				t.Fatal(err)
			}
			sts, err := StatefulSet(c, s)
			if err != nil {
				t.Fatal(err)
			}
			r := runSpec()
			r.Profile = profile
			j, err := Job(c, r)
			if err != nil {
				t.Fatal(err)
			}
			for what, pod := range map[string]struct {
				image string
				env   []string
			}{
				"agent": {sts.Spec.Template.Spec.Containers[0].Image, envNames(sts.Spec.Template.Spec.Containers[0].Env)},
				"run":   {j.Spec.Template.Spec.Containers[0].Image, envNames(j.Spec.Template.Spec.Containers[0].Env)},
			} {
				if pod.image != want.image {
					t.Errorf("%s: image %s, want %s", what, pod.image, want.image)
				}
				has := func(x []string) []bool {
					return []bool{slices.Contains(g.Spec.Secrets, x[0]), slices.Contains(pod.env, x[1]), slices.Contains(g.Spec.Hosts, x[2])}
				}
				if want.nothingOf {
					if slices.Contains(append(has(claude), has(gemini)...), true) {
						t.Errorf("%s: a credential of a harness that has none: %v %v %v", what, g.Spec.Secrets, g.Spec.Hosts, pod.env)
					}
					continue
				}
				if slices.Contains(has(want.has), false) || slices.Contains(has(want.not), true) {
					t.Errorf("%s: secrets %v, hosts %v, env %v: want %v and nothing of %v", what, g.Spec.Secrets, g.Spec.Hosts, pod.env, want.has, want.not)
				}
			}
		})
	}
}

func TestHarnessRefusals(t *testing.T) {
	c := harnessed(t)
	for name, x := range map[string]struct {
		profile, want string
		asked         map[string]string
	}{
		"another harness's credential": {"repo-rw", "credential gemini: the profile's harness, claude, doesn't use it (it uses anthropic)", map[string]string{"gemini": "personal"}},
		"the reverse":                  {"other", "credential anthropic: the profile's harness, other, doesn't use it (it uses gemini)", map[string]string{"anthropic": "personal"}},
		"one that uses none":           {"bare-image", "(it uses none)", map[string]string{"anthropic": "personal"}},
		"no such provider":             {"bare-image", "credential mistral: no such provider (the cluster has anthropic, gemini)", map[string]string{"mistral": "personal"}},
		"no image anywhere":            {"bare", "harness bare has no image", nil},
		"a harness that's gone":        {"gone", `no harness "gone" (the cluster has bare, claude, other)`, nil},
	} {
		s := spec()
		s.Profile, s.Credentials = x.profile, x.asked
		_, err := Grant(c, s)
		if _, refusal := RefusalOf(err); !refusal || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v, want a refusal with %q", name, err, x.want)
		}
	}
	// Before it's saved, too; and a claude profile still can't name the other's secret.
	for want, p := range map[string]Profile{
		"no harness":        {Harness: "gone", Hosts: []string{"github.com"}},
		"has no image":      {Harness: "bare", Hosts: []string{"github.com"}},
		"gemini credential": {Hosts: []string{"github.com"}, Secrets: []string{"GEMINI_API_KEY"}},
	} {
		if err := c.CheckProfile(p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckProfile %+v: %v, want %q", p, err, want)
		}
	}
	if err := c.CheckProfile(Profile{Harness: "other", Hosts: []string{"github.com"}}); err != nil {
		t.Errorf("the control: %v", err)
	}
}

// Before format 6: one harness, claude's, with every credential, as it was.
func TestHarnessBeforeFormat6(t *testing.T) {
	c := mustConfig(t, format5)
	creds, err := c.CredentialsOf(Profile{})
	if err != nil || !reflect.DeepEqual(creds, c.Credentials) {
		t.Errorf("credentials %v, %v: want all of them", creds, err)
	}
	if img, err := c.ImageOf(Profile{Harness: "claude"}); err != nil || img != "example.org/agent:1" {
		t.Errorf("claude, named: %s, %v", img, err)
	}
	if _, err := c.CredentialsOf(Profile{Harness: "other"}); err == nil || !strings.Contains(err.Error(), "upgrade the chart") {
		t.Errorf("another harness: %v", err)
	}
}

func TestParseHarnesses(t *testing.T) {
	for want, s := range map[string]string{
		"harnesses needs format version 6":                      strings.Replace(format6, "version: 6\n", "version: 5\n", 1),
		"claude, the default one, is missing":                   strings.Replace(format6, "  claude: {credentials: [anthropic]}\n", "", 1),
		`harnesses.other: "mistral" is not one of the credenti`: strings.Replace(format6, "credentials: [gemini]", "credentials: [mistral]", 1),
	} {
		if _, err := ParseConfig(s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
}

// LoadConfig reads a Profile's harness.
func TestLoadConfigReadsTheHarness(t *testing.T) {
	kc, dyn := clients(t, format6, profileObject("other", v1alpha1.ProfileSpec{Harness: "other", Hosts: []string{"github.com"}}))
	c, err := LoadConfig(context.Background(), kc, dyn, "angband-agents")
	if err != nil || c.Profiles["other"].Harness != "other" {
		t.Errorf("%+v, %v", c, err)
	}
}

func envNames(env []corev1.EnvVar) []string {
	var out []string
	for _, e := range env {
		out = append(out, e.Name)
	}
	return out
}

// The telemetry hosts lead nowhere, for a harness other than the default one: claude's pods stay as they were. A host
// the cluster has as a provider goes to the gateway, whatever it is.
func TestPointlessHosts(t *testing.T) {
	aliases := func(harness string, hosts ...string) []corev1.HostAlias {
		return hostAliases(&Config{Hosts: hosts}, Profile{Harness: harness}, "10.96.0.10")
	}
	for _, h := range []string{"", DefaultHarness} {
		if a := aliases(h, "github.com"); len(a) != 1 || a[0].IP != "10.96.0.10" {
			t.Errorf("harness %q: %+v", h, a)
		}
	}
	if a := aliases("other", "github.com"); len(a) != 2 || a[1].IP != "127.0.0.1" || !slices.Equal(a[1].Hostnames, pointlessHosts) {
		t.Errorf("another harness: %+v", a)
	}
	if a := aliases("other", "play.googleapis.com"); !slices.Equal(a[0].Hostnames, []string{"play.googleapis.com"}) || slices.Contains(a[1].Hostnames, "play.googleapis.com") {
		t.Errorf("a provider's host: %+v", a)
	}
}
