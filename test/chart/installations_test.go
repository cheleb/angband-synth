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

func TestAuthzReadsInstallations(t *testing.T) {
	for _, o := range renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1") {
		if o["kind"] != "ClusterRole" || dig(o, "metadata", "name") != "angband-authz-pods" {
			continue
		}
		var got []string
		for _, r := range dig(o, "rules").([]any) {
			m := r.(map[string]any)
			for _, res := range m["resources"].([]any) {
				for _, v := range m["verbs"].([]any) {
					got = append(got, res.(string)+":"+v.(string))
				}
			}
		}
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
