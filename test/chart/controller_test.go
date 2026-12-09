package chart

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

const e2eValues = "../../deploy/values/e2e.yaml"

// angband-controller (plans/phase-7d-triggers.md, step 5): off by default; when on, its identity is an agent's (a
// placeholder, its own grant), its policies' parameters come from the trigger profiles, and the values it can't run
// with don't render.
func TestControllerOffByDefault(t *testing.T) {
	// kind.yaml says nothing of the controller: the chart's default shows (OrbStack opts in, since step 7).
	for _, v := range []string{"../../deploy/values/kind.yaml"} {
		for _, o := range renderRaw(t, v, "--set", "cluster.apiServer.ip=10.0.0.1") {
			if n, _ := dig(o, "metadata", "name").(string); strings.HasPrefix(n, "angband-controller") {
				t.Errorf("%s: %s %s rendered with the controller off", v, o["kind"], n)
			}
		}
	}
}

func TestControllerOn(t *testing.T) {
	kinds := map[string]map[string]any{}
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1") {
		if n, _ := dig(o, "metadata", "name").(string); strings.HasPrefix(n, "angband-controller") {
			kinds[o["kind"].(string)+"/"+n+"/"+str(dig(o, "metadata", "namespace"))] = o
		}
	}
	for _, k := range []string{
		"ServiceAccount/angband-controller/angband-agents", "ConfigMap/angband-controller/angband-agents",
		"ConfigMap/angband-controller-policy/angband-agents", "Role/angband-controller/angband-agents", "Role/angband-controller/angband-egress",
		"AgentGrant/angband-controller/angband-agents", "Deployment/angband-controller/angband-agents",
		"NetworkPolicy/angband-controller-api-server/angband-agents",
		"ValidatingAdmissionPolicy/angband-controller-grants/", "ValidatingAdmissionPolicyBinding/angband-controller-grants/",
		"ValidatingAdmissionPolicy/angband-controller-jobs/", "ValidatingAdmissionPolicyBinding/angband-controller-jobs/",
	} {
		if kinds[k] == nil {
			t.Errorf("missing %s", k)
		}
	}
	// It holds a placeholder only, and is an agent to angband-authz.
	d := kinds["Deployment/angband-controller/angband-agents"]
	if l := dig(d, "spec", "template", "metadata", "labels", "angband.io/agent"); l != "angband-controller" {
		t.Errorf("pod label angband.io/agent = %v", l)
	}
	env := map[string]string{}
	for _, e := range dig(d, "spec", "template", "spec", "containers", 0, "env").([]any) {
		m := e.(map[string]any)
		if m["valueFrom"] != nil && m["name"] != "POD_NAME" {
			t.Errorf("env %s from a source: only placeholders", m["name"])
		}
		env[m["name"].(string)], _ = m["value"].(string)
	}
	if env["GITHUB_TOKEN"] != "ANGBAND_PH_GITHUB_APP_TRIGGERS" {
		t.Errorf("GITHUB_TOKEN = %q, want the placeholder", env["GITHUB_TOKEN"])
	}
	g := kinds["AgentGrant/angband-controller/angband-agents"]
	// kubeconform has no schema for our CRD (make chart skips it): its Go type, strictly, instead.
	raw, _ := json.Marshal(g)
	var typed v1alpha1.AgentGrant
	if err := yaml.UnmarshalStrict(raw, &typed); err != nil {
		t.Errorf("the controller's grant doesn't decode strictly as an AgentGrant: %v", err)
	}
	if s := dig(g, "spec", "secrets"); str(dig(s, 0)) != "GITHUB_APP_TRIGGERS" || len(s.([]any)) != 1 ||
		str(dig(g, "spec", "scopes", "GITHUB_APP_TRIGGERS", "repositories", 0)) != "angband-spike" || dig(g, "spec", "expiresAt") != nil {
		t.Errorf("grant %v", dig(g, "spec"))
	}
	// The policies' parameters: the trigger profiles' secrets and images, the watched repositories, the deadline.
	p := kinds["ConfigMap/angband-controller-policy/angband-agents"]
	for k, want := range map[string]string{"secrets": "ANTHROPIC_FEDERATED,GITHUB_APP_RW", "repos": "angband-spike",
		"images": "angband-e2e-agent:e2e", "deadline": "10m"} {
		if got := str(dig(p, "data", k)); got != want {
			t.Errorf("policy %s = %q, want %q", k, got, want)
		}
	}
	// The policies are bound to the controller's ServiceAccount only.
	for _, n := range []string{"grants", "jobs"} {
		vap := kinds["ValidatingAdmissionPolicy/angband-controller-"+n+"/"]
		if e := str(dig(vap, "spec", "matchConditions", 0, "expression")); !strings.Contains(e, "'system:serviceaccount:angband-agents:angband-controller'") {
			t.Errorf("%s: match %q", n, e)
		}
		if f := dig(vap, "spec", "failurePolicy"); f != "Fail" {
			t.Errorf("%s: failurePolicy %v", n, f)
		}
	}
}

func TestControllerRefusedValues(t *testing.T) {
	for name, set := range map[string][]string{
		"polls too often":            {"controller.pollInterval=5s"},
		"no run at all":              {"controller.maxRuns=0"},
		"not a duration":             {"controller.pollInterval=soon"},
		"no repositories":            {"controller.repositories=null"},
		"an unknown profile":         {"controller.triggers[0].profile=admin"},
		"a subscription, unattended": {"controller.credentials.anthropic=personal"},
		"a subscription as default":  {"agents.credentials.anthropic.default=personal,controller.credentials=null"},
	} {
		args := append([]string{"template", "angband", "../../deploy/charts/angband", "-f", e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1"}, "--set", set[0])
		if out, err := exec.Command("helm", args...).CombinedOutput(); err == nil {
			t.Errorf("%s: rendered", name)
		} else if !strings.Contains(string(out), "controller.") {
			t.Errorf("%s: failed, but not on the controller's values: %s", name, out)
		}
	}
}

func str(v any) string { s, _ := v.(string); return s }
