package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Several organizations (plans/several-organizations.md, step 14a): an environment's name can't hold the separator of
// its organizations' App keys (github-app-<env>_<owner>, decision 9), and angband-authz may read and check
// GitHubInstallations.
func TestEnvironmentNames(t *testing.T) {
	for env, ok := range map[string]bool{"e2e": true, "orbstack": true, "prod-eu-1": true, "e2e_x": false, "Prod": false, "a/b": false} {
		out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", e2eValues,
			"--set", "cluster.apiServer.ip=10.0.0.1", "--set", "secretStore.env="+env).CombinedOutput()
		switch {
		case ok && err != nil:
			t.Errorf("%s: refused: %.300s", env, out)
		case !ok && (err == nil || !strings.Contains(string(out), "secretStore.env")):
			t.Errorf("%s: want it refused on secretStore.env, got %.300s", env, out)
		}
	}
}

// rulesOf are the rules of the Roles or ClusterRoles of that name, as resource:verb, from a rendering; nil when it has none of that name.
func rulesOf(objs []map[string]any, kind, name string) []string {
	var got []string
	for _, o := range objs {
		if o["kind"] != kind || dig(o, "metadata", "name") != name {
			continue
		}
		if got == nil {
			got = []string{} // of every one of that name (a Role may be in several namespaces)
		}
		for _, r := range dig(o, "rules").([]any) {
			m := r.(map[string]any)
			names := ""
			if n, ok := m["resourceNames"].([]any); ok {
				for _, x := range n {
					names += "/" + x.(string)
				}
			}
			for _, res := range m["resources"].([]any) {
				for _, v := range m["verbs"].([]any) {
					got = append(got, res.(string)+":"+v.(string))
					if names != "" {
						got = append(got, res.(string)+names+":"+v.(string))
					}
				}
			}
		}
	}
	return got
}

func TestAuthzReadsInstallations(t *testing.T) {
	if got := rulesOf(renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1"), "ClusterRole", "angband-authz-pods"); got != nil {
		for _, want := range []string{"githubinstallations:list", "githubinstallations:watch", "githubinstallations/status:update"} {
			if !slices.Contains(got, want) {
				t.Errorf("angband-authz may not %s (it may %v)", want, got)
			}
		}
		for _, no := range []string{"githubinstallations:create", "githubinstallations:update", "githubinstallations:delete"} {
			if slices.Contains(got, no) {
				t.Errorf("angband-authz may %s: it only checks them", no)
			}
		}
		return
	}
	t.Fatal("no ClusterRole angband-authz-pods")
}

// Step 14b: the writers read which owners an installation names (angband-api and angband-users: the catalog and the
// GitHubInstallation objects), and the controller reads the watched list its runs' grants follow. Reading only.
func TestWritersReadInstallations(t *testing.T) {
	objs := renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1")
	for _, c := range []struct {
		kind, name string
		want       []string
	}{
		{"ClusterRole", "angband-api", []string{"githubinstallations:get", "githubinstallations:list", "googlecloudprojects:get"}},
		{"ClusterRole", "angband-users", []string{"githubinstallations:list", "githubinstallations:watch"}},
		{"ClusterRole", "angband-controller-users", []string{"githubinstallations:get", "googlecloudprojects:get"}}, // a run's project (18d3)
		{"Role", "angband-controller", []string{"configmaps/angband-agents/angband-controller-repositories:get"}},
	} {
		got := rulesOf(objs, c.kind, c.name)
		if got == nil {
			t.Errorf("no %s %s", c.kind, c.name)
			continue
		}
		for _, w := range c.want {
			if !slices.Contains(got, w) {
				t.Errorf("%s %s may not %s (it may %v)", c.kind, c.name, w, got)
			}
		}
		for _, g := range got {
			if c.name == "angband-api" && g == "githubinstallations:patch" {
				continue // what an accepted onboarder completes, held by a policy (TestOnboardingOrganizations)
			}
			if strings.HasPrefix(g, "githubinstallations") && !strings.HasSuffix(g, ":get") && !strings.HasSuffix(g, ":list") && !strings.HasSuffix(g, ":watch") {
				t.Errorf("%s %s may %s: it only reads them", c.kind, c.name, g)
			}
		}
	}
	env := map[string]string{}
	for _, o := range objs {
		if o["kind"] != "Deployment" {
			continue
		}
		cts, _ := dig(o, "spec", "template", "spec", "containers").([]any)
		for _, ct := range cts {
			list, _ := dig(ct.(map[string]any), "env").([]any)
			for _, e := range list {
				m := e.(map[string]any)
				if v, ok := m["value"].(string); ok {
					env[dig(o, "metadata", "name").(string)+" "+m["name"].(string)] = v
				}
			}
		}
	}
	for k, want := range map[string]string{
		"angband-users ANGBAND_CATALOG":                     "angband-egress/angband-grants",
		"angband-api ANGBAND_CATALOG":                       "angband-egress/angband-grants",
		"angband-controller ANGBAND_REPOSITORIES_CONFIGMAP": "angband-controller-repositories",
	} {
		if env[k] != want {
			t.Errorf("%s: %q, want %q", k, env[k], want)
		}
	}
}

// Onboarding organizations (step 14e): the admins may write GitHubInstallations through the API, held by a policy to
// those the API onboards; angband-api gets the environment's name, the Transit mount and its App's homepage. Off, none
// of it; on without Transit, refused.
func TestOnboardingOrganizations(t *testing.T) {
	objs := renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1")
	got := rulesOf(objs, "ClusterRole", "angband-api-admins")
	for _, w := range []string{"githubinstallations:get", "githubinstallations:create", "githubinstallations:patch", "githubinstallations:delete"} {
		if !slices.Contains(got, w) {
			t.Errorf("the admins may not %s (they may %v)", w, got)
		}
	}
	if slices.Contains(rulesOf(objs, "ClusterRole", "angband-api"), "githubinstallations:create") {
		t.Error("angband-api itself may create GitHubInstallations: only as an admin")
	}
	var policy map[string]any
	env := map[string]string{}
	for _, o := range objs {
		if o["kind"] == "ValidatingAdmissionPolicy" && dig(o, "metadata", "name") == "angband-api-installations" {
			policy = o
		}
		if o["kind"] == "Deployment" && dig(o, "metadata", "name") == "angband-api" {
			for _, e := range dig(o, "spec", "template", "spec", "containers").([]any)[0].(map[string]any)["env"].([]any) {
				m := e.(map[string]any)
				env[str(m["name"])] = str(m["value"])
			}
		}
	}
	if policy == nil || !strings.Contains(str(dig(policy, "spec", "validations").([]any)[2].(map[string]any)["expression"]), "'github-app-e2e_' + object.metadata.name") {
		t.Errorf("the policy on what the admins write: %v", policy)
	}
	// The link to an Anthropic organization (step 16c): not at creation; after, alone, on any organization.
	if v := dig(policy, "spec", "validations").([]any); !strings.Contains(str(v[2].(map[string]any)["expression"]), "!has(object.spec.anthropic)") ||
		!strings.Contains(str(v[3].(map[string]any)["expression"]), "variables.linkOnly ||") ||
		!strings.Contains(str(v[3].(map[string]any)["expression"]), "object.spec.?anthropic == oldObject.spec.?anthropic") {
		t.Errorf("the policy on spec.anthropic: %v", v)
	}
	// The link to a Google Cloud project (step 18e): the same.
	if v := dig(policy, "spec", "validations").([]any); !strings.Contains(str(v[2].(map[string]any)["expression"]), "!has(object.spec.google)") ||
		!strings.Contains(str(v[3].(map[string]any)["expression"]), "object.spec.?google == oldObject.spec.?google") {
		t.Errorf("the policy on spec.google: %v", v)
	}
	linkOnly := ""
	for _, v := range dig(policy, "spec", "variables").([]any) {
		if m := v.(map[string]any); m["name"] == "linkOnly" {
			linkOnly = str(m["expression"])
		}
	}
	if !strings.Contains(linkOnly, "!variables.itself") || strings.Contains(linkOnly, "anthropic") || strings.Contains(linkOnly, "google") {
		t.Errorf("linkOnly is an admin's, and compares everything but the links: %s", linkOnly)
	}
	// An accepted onboarder's organization (plans/organization-requests.md): angband-api itself patches, and only that.
	if v := dig(policy, "spec", "validations").([]any); len(v) != 5 || !strings.HasPrefix(str(v[4].(map[string]any)["expression"]), "!variables.itself ||") {
		t.Errorf("the policy on what angband-api itself writes: %v", v)
	}
	for _, no := range []string{"create", "update", "delete"} {
		if slices.Contains(rulesOf(objs, "ClusterRole", "angband-api"), "githubinstallations:"+no) {
			t.Errorf("angband-api itself may %s GitHubInstallations: only complete one", no)
		}
	}
	if !slices.Contains(rulesOf(objs, "ClusterRole", "angband-api"), "anthropicorganizations:list") {
		t.Error("angband-api may not list the Anthropic organizations")
	}
	if !slices.Contains(rulesOf(objs, "ClusterRole", "angband-api"), "googlecloudprojects:list") {
		t.Error("angband-api may not list the Google Cloud projects")
	}
	if admins := rulesOf(objs, "ClusterRole", "angband-api-admins"); !slices.Contains(admins, "googlecloudprojects:create") || slices.Contains(admins, "googlecloudprojects:patch") {
		t.Errorf("the admins add Google Cloud projects, and change none: %v", admins)
	}
	for k, want := range map[string]string{"ANGBAND_STORE_ENV": "e2e", "ANGBAND_STORE_TRANSIT": "transit", "ANGBAND_HOMEPAGE": "https://web.angband-e2e.test", "ANGBAND_STORE_ROLE": "angband-e2e-api"} {
		if env[k] != want {
			t.Errorf("angband-api's %s: %q, want %q", k, env[k], want)
		}
	}

	objs = renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1", "--set", "api.organizations.enabled=false")
	if slices.Contains(rulesOf(objs, "ClusterRole", "angband-api-admins"), "githubinstallations:create") {
		t.Error("off: the admins may still create GitHubInstallations")
	}
	if slices.Contains(rulesOf(objs, "ClusterRole", "angband-api"), "githubinstallations:patch") {
		t.Error("off: angband-api may still patch GitHubInstallations")
	}
	for _, o := range objs {
		if dig(o, "metadata", "name") == "angband-api-installations" {
			t.Error("off: the policy is still there")
		}
	}
	out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", e2eValues,
		"--set", "cluster.apiServer.ip=10.0.0.1", "--set", "secretStore.transit.enabled=false").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "api.organizations") {
		t.Errorf("without Transit: want refused on api.organizations, got %v %.300s", err, out)
	}
}

// A dotted key in a values file is one key, which the chart never reads: `organizations.enabled: true` under api left
// onboarding off on OrbStack, silently (installation.md part V). The chart refuses one in its first two levels.
func TestDottedValuesRefused(t *testing.T) {
	for what, c := range map[string][2]string{
		"second level": {"api:\n  organizations.enabled: true\n", `api."organizations.enabled" is one key with a dot`},
		"first level":  {"api.organizations: {enabled: true}\n", `"api.organizations" is one key with a dot`},
	} {
		f := filepath.Join(t.TempDir(), "dotted.yaml")
		if err := os.WriteFile(f, []byte(c[0]), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", e2eValues,
			"--set", "cluster.apiServer.ip=10.0.0.1", "-f", f).CombinedOutput()
		if err == nil || !strings.Contains(string(out), c[1]) {
			t.Errorf("%s: %v %s", what, err, string(out))
		}
	}
}
