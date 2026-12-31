package chart

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/internal/agent"
)

// The images the values name are AgentImages, under the names the code gives them (plans/agent-image-list.md, step A).
func TestAgentImages(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	// Every shape a name has, so that the chart's reading of it is the code's.
	named := []string{"x:dev", "cheleb/agent", "docker.io/one:1", "index.docker.io/library/two:1", "localhost:5000/a/b:V1.0_x", "localhost/c",
		"registry:5000/d", "ghcr.io/x/y@" + d, "ghcr.io/x/y:main@" + d, "ghcr.io/x/" + strings.Repeat("long-", 14) + "z:1", "x:dev"}
	profiles := map[string]any{}
	for i, n := range named {
		profiles["p"+string(rune('a'+i))] = map[string]any{"image": n, "hosts": []string{"github.com"}}
	}
	b, err := yaml.Marshal(map[string]any{"agents": map[string]any{"profiles": profiles}})
	if err != nil {
		t.Fatal(err)
	}
	file := t.TempDir() + "/values.yaml"
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1,agents.images.registries=null", "-f", file) {
		if o["kind"] == "AgentImage" {
			got[str(dig(o, "spec", "image"))] = str(dig(o, "metadata", "name"))
		}
	}
	for _, n := range append(named, "angband-e2e-agent:e2e", "angband-e2e-agent-antigravity:e2e") {
		full, err := agent.FullImage(n)
		if err != nil {
			t.Fatal(err)
		}
		if name, ok := got[full]; !ok || name != agent.ImageObjectName(full) {
			t.Errorf("%s: the chart has %q for %s, want %q", n, name, full, agent.ImageObjectName(full))
		}
	}
}

func TestAgentImageRegistries(t *testing.T) {
	render := func(sets ...string) (string, error) {
		args := []string{"template", "angband", "../../deploy/charts/angband", "-f", e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1"}
		for _, s := range sets {
			args = append(args, "--set", s)
		}
		out, err := exec.Command("helm", args...).CombinedOutput() //nolint:gosec // the test's own
		return string(out), err
	}
	for _, ok := range []string{"docker.io/library", "docker.io", "docker.io/library,localhost:5000,ghcr.io/acme/agents"} {
		if out, err := render("agents.images.registries={" + ok + "}"); err != nil {
			t.Errorf("%s: %s", ok, out)
		}
	}
	for set, want := range map[string]string{
		"ghcr.io/acme":                       "is from none of agents.images.registries (ghcr.io/acme)",
		"docker.io/lib":                      "is from none of agents.images.registries", // no part of a name
		"docker.io/library,cheleb":           "names no registry",
		"docker.io/library,https://ghcr.io":  "want a registry",
		"docker.io/library,ghcr.io/x/":       "want a registry",
		"docker.io/library,ghcr.io/x:latest": "want a registry",
	} {
		if out, err := render("agents.images.registries={" + set + "}"); err == nil || !strings.Contains(out, want) {
			t.Errorf("%s: want it refused with %q, got %v: %s", set, want, err, out[:min(len(out), 300)])
		}
	}
}

// Who may do what with the inspections: only angband-users starts a pod, in a namespace that isn't the agents'.
func TestInspectionsRights(t *testing.T) {
	const ns = "angband-images"
	n := 0
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1") {
		kind, name := str(o["kind"]), str(dig(o, "metadata", "name"))
		switch {
		case kind == "Namespace" && name == ns:
			n++
			l, _ := dig(o, "metadata", "labels").(map[string]any)
			if l["pod-security.kubernetes.io/enforce"] != "restricted" || l["angband.io/agents"] != nil || l["istio-injection"] != "disabled" {
				t.Errorf("the namespace's labels: %v", l)
			}
		case str(dig(o, "metadata", "namespace")) == ns:
			n++
			if !slices.Contains([]string{"Role/angband-users", "RoleBinding/angband-users", "NetworkPolicy/default-deny-all"}, kind+"/"+name) {
				t.Errorf("%s/%s is in the inspections' namespace: nothing else should be", kind, name)
			}
		}
	}
	if n != 4 {
		t.Errorf("%d objects about %s, want 4", n, ns)
	}
}

// The rule on images is written only when it's on: older services and CLIs refuse the format that has it.
func TestImagesEnforced(t *testing.T) {
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1,agents.images.enforce=true") {
		if o["kind"] != "ConfigMap" || dig(o, "metadata", "name") != agent.ConfigMapName {
			continue
		}
		c, err := agent.ParseConfig(str(dig(o, "data", agent.ConfigKey)))
		if err != nil || c.Version != 7 || !c.EnforcesImages() {
			t.Errorf("%+v, %v", c, err)
		}
		return
	}
	t.Error("no agents' ConfigMap")
}

// What the policy on profiles is told: the credentials' secrets and variables, the hosts of other harnesses, and those
// without an image.
func TestProfilesPolicyParams(t *testing.T) {
	want := map[string]string{
		"credentialSecrets": "ANTHROPIC_FEDERATED,CLAUDE_OAUTH,GEMINI_API_KEY,GOOGLE_FEDERATED",
		"credentialEnv":     "ANTHROPIC_AUTH_TOKEN,CLAUDE_CODE_OAUTH_TOKEN,CLOUDSDK_AUTH_ACCESS_TOKEN,GEMINI_API_KEY",
		"imageless":         "bare", "foreign.antigravity": "api.anthropic.com",
		"foreign.claude": "aiplatform.googleapis.com,generativelanguage.googleapis.com,oauth2.googleapis.com",
		"foreign.bare":   "aiplatform.googleapis.com,api.anthropic.com,generativelanguage.googleapis.com,oauth2.googleapis.com",
	}
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1,agents.harnesses.bare.credentials=null") {
		if o["kind"] == "ConfigMap" && dig(o, "metadata", "name") == "angband-profiles" {
			for k, v := range want {
				if got := str(dig(o, "data", k)); got != v {
					t.Errorf("%s: %q, want %q", k, got, v)
				}
			}
			return
		}
	}
	t.Error("no ConfigMap angband-profiles")
}
