package chart

import (
	"os/exec"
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
		{"ClusterRole", "angband-api", []string{"githubinstallations:list"}},
		{"ClusterRole", "angband-users", []string{"githubinstallations:list", "githubinstallations:watch"}},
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
