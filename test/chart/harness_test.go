package chart

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/cheleb/angband-synth/internal/agent"
)

// The harnesses (plans/profile-harness.md, step 6b): the chart writes them for the CLI, the API and the controller, and
// the names for the Profiles' admission policy.
func TestHarnesses(t *testing.T) {
	var cfg, names, harness string
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1") {
		switch str(o["kind"]) + "/" + str(dig(o, "metadata", "name")) {
		case "ConfigMap/" + agent.ConfigMapName:
			cfg = str(dig(o, "data", agent.ConfigKey))
		case "ConfigMap/angband-profiles":
			names = str(dig(o, "data", "harnesses"))
		case "Profile/antigravity":
			harness = str(dig(o, "spec", "harness"))
		case "Profile/repo-rw":
			if h := dig(o, "spec", "harness"); h != nil {
				t.Errorf("repo-rw: harness %v, want none", h)
			}
		}
	}
	if names != "antigravity,claude" || harness != "antigravity" {
		t.Errorf("the policy's harnesses %q, the profile antigravity's %q", names, harness)
	}
	c, err := agent.ParseConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// 7 only where the list of images is enforced (TestImagesEnforced).
	if c.Version != 6 || c.EnforcesImages() {
		t.Errorf("format %d, enforced %v; want 6, not", c.Version, c.EnforcesImages())
	}
	for name, want := range map[string]struct{ provider, image string }{
		"":            {"anthropic", "angband-e2e-agent:e2e"},
		"antigravity": {"gemini", "angband-e2e-agent-antigravity:e2e"},
	} {
		p := agent.Profile{Harness: name}
		creds, err := c.CredentialsOf(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := keys(creds); !slices.Equal(got, []string{want.provider}) {
			t.Errorf("harness %q: credentials %v, want %s's", name, got, want.provider)
		}
		if image, err := c.ImageOf(p); err != nil || image != want.image {
			t.Errorf("harness %q: image %q (%v), want %q", name, image, err, want.image)
		}
	}
}

func TestHarnessesRefusedValues(t *testing.T) {
	for name, c := range map[string]struct{ set, want string }{
		"no claude":             {"agents.harnesses.claude=null", "claude, the default one, is missing"},
		"an unknown credential": {"agents.harnesses.antigravity.credentials={nobodys}", "nobodys is not in agents.credentials"},
		"not a name":            {"agents.harnesses.Other.image=x", "is not a name"},
		"a profile's unknown":   {"agents.profiles.mirror.harness=nobodys", "no harness nobodys"},
		"no image anywhere":     {"agents.harnesses.antigravity.image=null", "harness antigravity has no image"},
	} {
		args := []string{"template", "angband", "../../deploy/charts/angband", "-f", e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1", "--set", c.set}
		if out, err := exec.Command("helm", args...).CombinedOutput(); err == nil {
			t.Errorf("%s: rendered", name)
		} else if !strings.Contains(string(out), c.want) {
			t.Errorf("%s: want %q: %s", name, c.want, out)
		}
	}
}
