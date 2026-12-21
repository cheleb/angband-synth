package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// A second organization by hand (plans/several-organizations.md, step 14d): scripts/render-installation.sh prints its
// GitHubInstallation from the private IDs, named after the owner lower-cased, signed by github-app-<env>_<owner>.
func TestRenderInstallation(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("github-app_world-of-scala.env", "GH_APP_CLIENT_ID=Iv23abc\nGH_APP_INSTALLATION_ID=4242\n")
	write("github-app_pending.env", "GH_APP_CLIENT_ID=123456\n")
	write("github-app_broken.env", "GH_APP_CLIENT_ID=Iv23abc\nGH_APP_INSTALLATION_ID=12a\n")
	write("github-app_noclient.env", "GH_APP_INSTALLATION_ID=12\n")
	render := func(args ...string) (string, error) {
		cmd := exec.Command("../../scripts/render-installation.sh", args...)
		cmd.Env = append(os.Environ(), "ANGBAND_CATALOG_DIR="+dir)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := render("orbstack", "World-Of-Scala")
	if err != nil {
		t.Fatalf("refused: %s", out)
	}
	var in v1alpha1.GitHubInstallation
	if err := yaml.UnmarshalStrict([]byte(out), &in); err != nil {
		t.Fatalf("not a GitHubInstallation: %v\n%s", err, out)
	}
	want := v1alpha1.GitHubInstallationSpec{Owner: "World-Of-Scala", ClientID: "Iv23abc", InstallationID: "4242",
		Signer: v1alpha1.InstallationSigner{Transit: v1alpha1.TransitKey{Key: "github-app-orbstack_world-of-scala"}}}
	if in.APIVersion != "angband.io/v1alpha1" || in.Kind != "GitHubInstallation" || in.Name != "world-of-scala" || in.Spec != want {
		t.Errorf("got %+v %+v, want world-of-scala %+v", in.TypeMeta, in.Spec, want)
	}

	// No installation yet (installed later): the object waits, NotInstalled.
	out, err = render("orbstack", "Pending")
	if err != nil || strings.Contains(out, "installationId") {
		t.Errorf("no installation ID: want an object without one, got %v %s", err, out)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"orbstack", "Nobody"}, "no " + dir + "/github-app_nobody.env"},
		{[]string{"orbstack", "Broken"}, "GH_APP_INSTALLATION_ID is a number"},
		{[]string{"orbstack", "noclient"}, "GH_APP_CLIENT_ID missing"},
		{[]string{"orbstack", "bad_owner"}, "not a GitHub login"},
		{[]string{"orbstack", "-x"}, "not a GitHub login"},
		{[]string{"orb_stack", "World-Of-Scala"}, "not an environment name"},
		{[]string{"nowhere", "World-Of-Scala"}, "no deploy/values/nowhere.yaml"},
	} {
		if out, err := render(c.args...); err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%v: want refused with %q, got %v %s", c.args, c.want, err, out)
		}
	}
}

// The first organization's owner (GH_APP_OWNER in github-app.env) lands on every github-app secret of the rendered
// catalog, needed before a second organization; without it, none has one.
func TestRenderGrantsOwner(t *testing.T) {
	owners := func(env string) (map[string]any, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "github-app.env"), []byte("GH_APP_CLIENT_ID=Iv23abc\nGH_APP_INSTALLATION_ID=4242\n"+env), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("../../scripts/render-grants.sh", "orbstack")
		cmd.Env = append(os.Environ(), "ANGBAND_CATALOG_DIR="+dir)
		out, err := cmd.Output()
		if err != nil {
			return nil, err
		}
		var cm, cat map[string]any
		if err := yaml.Unmarshal(out, &cm); err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal([]byte(str(dig(cm, "data", "grants.yaml"))), &cat); err != nil {
			t.Fatal(err)
		}
		got := map[string]any{}
		for name, s := range cat["secrets"].(map[string]any) {
			if src, _ := dig(s.(map[string]any), "source").(map[string]any); src["type"] == "github-app" {
				got[name] = src["owner"]
			}
		}
		return got, nil
	}
	with, err := owners("GH_APP_OWNER=AngbandSpikeOrg\n")
	if err != nil || len(with) < 4 {
		t.Fatalf("with an owner: %v %v", with, err)
	}
	for name, o := range with {
		if o != "AngbandSpikeOrg" {
			t.Errorf("%s's owner: %v, want AngbandSpikeOrg", name, o)
		}
	}
	without, err := owners("")
	if err != nil {
		t.Fatal(err)
	}
	for name, o := range without {
		if o != nil {
			t.Errorf("no GH_APP_OWNER: %s has owner %v", name, o)
		}
	}
	if _, err := owners("GH_APP_OWNER='a/b'\n"); err == nil {
		t.Error("GH_APP_OWNER a/b: want refused")
	}
}
