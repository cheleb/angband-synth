package chart

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/controller"
	"github.com/cheleb/angband-synth/internal/trigger"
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
		if n, _ := dig(o, "metadata", "name").(string); strings.HasPrefix(n, "angband-controller") || o["kind"] == "Repository" {
			kinds[o["kind"].(string)+"/"+n+"/"+str(dig(o, "metadata", "namespace"))] = o
		}
	}
	for _, k := range []string{
		"ServiceAccount/angband-controller/angband-agents", "ConfigMap/angband-controller/angband-agents",
		"ConfigMap/angband-controller-policy/angband-agents", "Role/angband-controller/angband-agents", "Role/angband-controller/angband-egress",
		"Repository/angband-e2e.angband-spike/", "Deployment/angband-controller/angband-agents",
		"NetworkPolicy/angband-controller-api-server/angband-agents",
		"ValidatingAdmissionPolicy/angband-controller-grants/", "ValidatingAdmissionPolicyBinding/angband-controller-grants/",
		"ValidatingAdmissionPolicy/angband-controller-jobs/", "ValidatingAdmissionPolicyBinding/angband-controller-jobs/",
		"ValidatingAdmissionPolicy/angband-controller-repositories/", "ValidatingAdmissionPolicyBinding/angband-controller-repositories/",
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
	// Its grant is angband-users', from the Repositories (step 7a): the chart's would be put back at each sync.
	if kinds["AgentGrant/angband-controller/angband-agents"] != nil {
		t.Error("the chart renders the controller's grant")
	}
	// kubeconform has no schema for our CRD (make chart skips it): its Go type, strictly, instead.
	raw, _ := json.Marshal(kinds["Repository/angband-e2e.angband-spike/"])
	var rp v1alpha1.Repository
	if err := yaml.UnmarshalStrict(raw, &rp); err != nil {
		t.Errorf("the Repository doesn't decode strictly: %v", err)
	}
	if rp.Name != v1alpha1.RepositoryName(rp.Spec.Repository) || rp.Spec.DeclaredBy != "" || len(rp.Spec.Triggers) != 6 ||
		rp.Spec.Triggers[1].RunAs != v1alpha1.RunAsLabeller || rp.Spec.Triggers[3].RunAs != v1alpha1.RunAsLabeller {
		t.Errorf("Repository %s: %+v", rp.Name, rp.Spec)
	}
	if ts, err := trigger.Of(&rp.Spec); err != nil || len(ts) != 6 {
		t.Errorf("its triggers: %v", err)
	}
	// The configuration is one the controller reads.
	if _, err := controller.ParseConfig([]byte(str(dig(kinds["ConfigMap/angband-controller/angband-agents"], "data", "config.yaml")))); err != nil {
		t.Error(err)
	}
	// The policies' parameters: the trigger profiles, their secrets and images, the deadline. A subscription too: the
	// e2e values allow it (step 15d).
	p := kinds["ConfigMap/angband-controller-policy/angband-agents"]
	for k, want := range map[string]string{"secrets": "ANTHROPIC_FEDERATED,CLAUDE_OAUTH,GEMINI_API_KEY,GITHUB_APP_RW,GOOGLE_FEDERATED", "profiles": "antigravity,repo-rw",
		"images": "angband-e2e-agent-antigravity:e2e,angband-e2e-agent:e2e", "deadline": "10m"} {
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

// What angband-users may do for the controller (step 7a): write its one grant, held to its one secret by a policy, and
// it's told which in the environment, which an older image ignores. Without the controller, none of it.
func TestControllerAccess(t *testing.T) {
	find := func(extra ...string) (role, policy string, env map[string]string) {
		env = map[string]string{}
		for _, o := range renderRaw(t, e2eValues, append([]string{"--set", "cluster.apiServer.ip=10.0.0.1"}, extra...)...) {
			b, _ := json.Marshal(o)
			switch str(o["kind"]) + "/" + str(dig(o, "metadata", "name")) {
			case "Role/angband-users-repositories":
				role = string(b)
			case "ValidatingAdmissionPolicy/angband-users-repositories":
				policy = string(b)
			case "Deployment/angband-users":
				for _, e := range dig(o, "spec", "template", "spec", "containers", 0, "env").([]any) {
					env[str(dig(e, "name"))] = str(dig(e, "value"))
				}
			}
		}
		return role, policy, env
	}
	role, policy, env := find()
	if !strings.Contains(role, `"resourceNames":["angband-controller"]`) || !strings.Contains(role, `"namespace":"angband-agents"`) {
		t.Errorf("Role %s: want one grant, by name", role)
	}
	if !strings.Contains(policy, "object.spec.secrets == ['GITHUB_APP_TRIGGERS']") {
		t.Errorf("policy %s", policy)
	}
	if env["ANGBAND_CONTROLLER"] != "angband-controller" || env["ANGBAND_CONTROLLER_SECRET"] != "GITHUB_APP_TRIGGERS" {
		t.Errorf("angband-users' environment: %v", env)
	}
	if role, policy, env := find("--set", "controller.enabled=false,api.repositories.enabled=false"); role != "" || policy != "" || env["ANGBAND_CONTROLLER"] != "" {
		t.Errorf("no controller: %s %s %v", role, policy, env)
	}
}

func TestControllerRefusedValues(t *testing.T) {
	for name, set := range map[string][]string{
		"polls too often":            {"controller.pollInterval=5s"},
		"no run at all":              {"controller.maxRuns=0"},
		"not a duration":             {"controller.pollInterval=soon"},
		"triggers, no repositories":  {"controller.repositories=null"},
		"repositories, no triggers":  {"controller.triggers=null"},
		"an unknown profile":         {"controller.triggers[0].profile=admin"},
		"an unknown allowed profile": {"controller.profiles={admin}"},
		"the runs' own credentials":  {"controller.credentials.anthropic=federated"}, // gone since step 15d
		"an unknown runAs":           {"controller.triggers[0].runAs=anyone"},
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

// Runs as the labeller (plans/phase-7g-users.md, step 4): the controller's rules for a user's namespace (a ClusterRole,
// which angband-users binds there: phase 8, step 5a) read their preferences; the policies bind by the agents' label and
// hold the user label to the namespace's.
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
		case o["kind"] == "ValidatingAdmissionPolicyBinding":
			if l := dig(o, "spec", "matchResources", "namespaceSelector", "matchLabels", "angband.io/agents"); l != "true" {
				t.Errorf("%s: bound to %v, want the agents' label", dig(o, "metadata", "name"), dig(o, "spec", "matchResources"))
			}
		case o["kind"] == "ValidatingAdmissionPolicy" && dig(o, "metadata", "name") != "angband-controller-repositories": // that one is about scopes only
			b, _ := json.Marshal(dig(o, "spec", "validations"))
			if !strings.Contains(string(b), "namespaceObject.metadata.?labels[?'angband.io/user']") {
				t.Errorf("%s: no check of the user label against the namespace's", dig(o, "metadata", "name"))
			}
		}
	}
	// Whatever the chart's own triggers (step 7a): a Repository made later may have one that runs as its labeller. The
	// control: no controller, no rights in the users' namespaces.
	if rules, bound := userRole(renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1", "--set", "controller.triggers=null,controller.repositories=null,controller.profiles={repo-rw}")); rules == nil || !bound {
		t.Errorf("no trigger yet: the users' ClusterRole %s, bound by angband-users %v", rules, bound)
	}
	if rules, bound := userRole(renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1", "--set", "controller.enabled=false,api.repositories.enabled=false")); rules != nil || bound {
		t.Errorf("no controller: the users' ClusterRole %s, bound by angband-users %v", rules, bound)
	}
	// Personal allowed, the subscription joins the policy's secrets.
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1", "--set", "controller.allowPersonal=true") {
		if dig(o, "metadata", "name") == "angband-controller-policy" {
			if s := str(dig(o, "data", "secrets")); s != "ANTHROPIC_FEDERATED,CLAUDE_OAUTH,GEMINI_API_KEY,GITHUB_APP_RW,GOOGLE_FEDERATED" {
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

// The controller reads its configuration once, at start: a new one must restart its pod, or a changed value (such as
// allowPersonal) waits for the next restart, unseen (learning 84).
func TestControllerRestartsOnNewConfig(t *testing.T) {
	sum := func(extra ...string) string {
		for _, o := range renderRaw(t, e2eValues, append([]string{"--set", "cluster.apiServer.ip=10.0.0.1"}, extra...)...) {
			if o["kind"] == "Deployment" && dig(o, "metadata", "name") == "angband-controller" {
				return str(dig(o, "spec", "template", "metadata", "annotations", "checksum/config"))
			}
		}
		t.Fatal("no angband-controller Deployment")
		return ""
	}
	on, off := sum(), sum("--set", "controller.allowPersonal=false")
	if on == "" || on == off {
		t.Errorf("checksum/config = %q with allowPersonal on, %q off: want two different values", on, off)
	}
}
