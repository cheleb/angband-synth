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
		"an unknown runAs":           {"controller.triggers[0].runAs=anyone"},
		"labeller with no users":     {"controller.triggers[0].runAs=labeller,users=null,controller.triggers[3]=null"},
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

// Runs as the labeller (plans/phase-7g-users.md, step 4): with a labeller trigger (e2e's), the controller's rules for
// a user's namespace (a ClusterRole, which angband-users binds there: phase 8, step 5a) read their preferences; its
// config has the users; the policies bind by the agents' label and hold the user label to the namespace's. Without
// one (the control), neither the ClusterRole nor angband-users' binding.
func TestControllerLabeller(t *testing.T) {
	roles := func(objs []map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, o := range objs {
			if o["kind"] == "Role" && dig(o, "metadata", "name") == "angband-controller" {
				out[str(dig(o, "metadata", "namespace"))] = o
			}
		}
		return out
	}
	userRole := func(objs []map[string]any) (rules []byte, bound bool) {
		for _, o := range objs {
			switch {
			case o["kind"] == "ClusterRole" && dig(o, "metadata", "name") == "angband-u-controller":
				rules, _ = json.Marshal(dig(o, "rules"))
			case o["kind"] == "ConfigMap" && dig(o, "metadata", "name") == "angband-users":
				bound = strings.Contains(str(dig(o, "data", "config.yaml")), "clusterRole: angband-u-controller")
			}
		}
		return rules, bound
	}
	objs := renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1")
	if r := roles(objs); r["angband-agents"] == nil || len(r) != 2 {
		t.Errorf("controller Roles in %v, want the shared namespace and the egress one", keys(r))
	}
	if rules, bound := userRole(objs); !strings.Contains(string(rules), `"angband-user"`) || strings.Contains(string(rules), "leases") || !bound {
		t.Errorf("users' namespaces: the ClusterRole reads angband-user and holds no lease (%s); angband-users binds it: %v", rules, bound)
	}
	for _, o := range objs {
		if !strings.HasPrefix(str(dig(o, "metadata", "name")), "angband-controller") {
			continue
		}
		switch {
		case o["kind"] == "ConfigMap" && dig(o, "metadata", "name") == "angband-controller":
			var cfg struct {
				Users    []struct{ ID, GitHub string }
				Triggers []struct{ Label, RunAs string }
			}
			if err := yaml.Unmarshal([]byte(str(dig(o, "data", "config.yaml"))), &cfg); err != nil {
				t.Fatal(err)
			}
			if len(cfg.Users) != 3 || cfg.Users[0].ID != alice || cfg.Users[0].GitHub != "e2e-alice" {
				t.Errorf("config users %+v", cfg.Users)
			}
		case o["kind"] == "ValidatingAdmissionPolicyBinding":
			if l := dig(o, "spec", "matchResources", "namespaceSelector", "matchLabels", "angband.io/agents"); l != "true" {
				t.Errorf("%s: bound to %v, want the agents' label", dig(o, "metadata", "name"), dig(o, "spec", "matchResources"))
			}
		case o["kind"] == "ValidatingAdmissionPolicy":
			b, _ := json.Marshal(dig(o, "spec", "validations"))
			if !strings.Contains(string(b), "namespaceObject.metadata.?labels[?'angband.io/user']") {
				t.Errorf("%s: no check of the user label against the namespace's", dig(o, "metadata", "name"))
			}
		}
	}
	// The control: the labeller trigger made federated, only the shared namespace's Role; personal allowed, the
	// subscription joins the policy's secrets.
	if rules, bound := userRole(renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1", "--set", "controller.triggers[3].runAs=federated")); rules != nil || bound {
		t.Errorf("federated only: the users' ClusterRole %s, bound by angband-users %v", rules, bound)
	}
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1", "--set", "controller.allowPersonal=true") {
		if dig(o, "metadata", "name") == "angband-controller-policy" {
			if s := str(dig(o, "data", "secrets")); s != "ANTHROPIC_FEDERATED,CLAUDE_OAUTH,GITHUB_APP_RW" {
				t.Errorf("allowPersonal: policy secrets %q", s)
			}
		}
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
