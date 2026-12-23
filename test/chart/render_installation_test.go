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

	// Linked to an Anthropic organization (step 17).
	out, err = render("--anthropic", "acme", "orbstack", "World-Of-Scala")
	if err != nil || yaml.UnmarshalStrict([]byte(out), &in) != nil || in.Spec.Anthropic != "acme" {
		t.Errorf("--anthropic acme: %v %s", err, out)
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
		{[]string{"--anthropic", "Acme", "orbstack", "World-Of-Scala"}, "not a DNS label"},
		{[]string{"--nope", "orbstack", "World-Of-Scala"}, "usage"},
	} {
		if out, err := render(c.args...); err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%v: want refused with %q, got %v %s", c.args, c.want, err, out)
		}
	}
}

// --with-ids (the rollback, step 17): the first organization's owner (GH_APP_OWNER in github-app.env) lands on every
// github-app secret of the rendered catalog, needed before a second organization; without it, none has one.
func TestRenderGrantsOwner(t *testing.T) {
	owners := func(env string) (map[string]any, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "github-app.env"), []byte("GH_APP_CLIENT_ID=Iv23abc\nGH_APP_INSTALLATION_ID=4242\n"+env), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("../../scripts/render-grants.sh", "--with-ids", "orbstack")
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

// The first organization, once the catalog's own installation (step 17): from github-app.env, with the catalog's
// Transit key, its owner the one GH_APP_OWNER names.
func TestRenderFirstInstallation(t *testing.T) {
	render := func(env string, args ...string) (string, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "github-app.env"), []byte(env), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("../../scripts/render-installation.sh", append([]string{"--first"}, args...)...)
		cmd.Env = append(os.Environ(), "ANGBAND_CATALOG_DIR="+dir)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	const env = "GH_APP_CLIENT_ID=Iv23abc\nGH_APP_INSTALLATION_ID=4242\nGH_APP_SIGNER=transit:github-app-orbstack\nGH_APP_OWNER=AngbandSpikeOrg\n"
	out, err := render(env, "--anthropic", "cheleb", "orbstack", "AngbandSpikeOrg")
	if err != nil {
		t.Fatalf("refused: %s", out)
	}
	var in v1alpha1.GitHubInstallation
	if err := yaml.UnmarshalStrict([]byte(out), &in); err != nil {
		t.Fatalf("not a GitHubInstallation: %v\n%s", err, out)
	}
	want := v1alpha1.GitHubInstallationSpec{Owner: "AngbandSpikeOrg", ClientID: "Iv23abc", InstallationID: "4242", Anthropic: "cheleb",
		Signer: v1alpha1.InstallationSigner{Transit: v1alpha1.TransitKey{Key: "github-app-orbstack"}}}
	if in.Name != "angbandspikeorg" || in.Spec != want {
		t.Errorf("got %s %+v, want angbandspikeorg %+v", in.Name, in.Spec, want)
	}
	for _, c := range []struct {
		env, owner, want string
	}{
		{strings.Replace(env, "GH_APP_SIGNER=transit:github-app-orbstack\n", "", 1), "AngbandSpikeOrg", "GH_APP_SIGNER=transit:<key> needed"},
		{env, "SomeoneElse", "GH_APP_OWNER is AngbandSpikeOrg, not SomeoneElse"},
		{strings.Replace(env, "GH_APP_INSTALLATION_ID=4242\n", "", 1), "AngbandSpikeOrg", "GH_APP_INSTALLATION_ID missing"},
	} {
		if out, err := render(c.env, "orbstack", c.owner); err == nil || !strings.Contains(out, c.want) {
			t.Errorf("want refused with %q, got %v %s", c.want, err, out)
		}
	}
}

// Step 17: by default, the catalog holds no private ID and needs no file: no installation, no Anthropic organization
// of its own (each github-app secret a template, the anthropic-wif secret its endpoint only).
func TestRenderGrantsWithoutIDs(t *testing.T) {
	cmd := exec.Command("../../scripts/render-grants.sh", "orbstack")
	cmd.Env = append(os.Environ(), "ANGBAND_CATALOG_DIR="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "_ID__") || strings.Contains(string(out), "privateKey: ") {
		t.Errorf("a placeholder or a key left:\n%s", out)
	}
	var cm, cat map[string]any
	if err := yaml.Unmarshal(out, &cm); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte(str(dig(cm, "data", "grants.yaml"))), &cat); err != nil {
		t.Fatal(err)
	}
	apps := 0
	for name, s := range cat["secrets"].(map[string]any) {
		src, _ := dig(s.(map[string]any), "source").(map[string]any)
		switch src["type"] {
		case "github-app":
			apps++
			for _, k := range []string{"clientId", "installationId", "privateKey", "signer", "owner"} {
				if src[k] != nil {
					t.Errorf("%s: %s %v", name, k, src[k])
				}
			}
			if src["permissions"] == nil {
				t.Errorf("%s: no permissions", name)
			}
		case "anthropic-wif":
			for _, k := range []string{"federationRuleId", "organizationId", "workspaceId"} {
				if src[k] != nil {
					t.Errorf("%s: %s %v", name, k, src[k])
				}
			}
		}
	}
	if apps < 4 {
		t.Errorf("%d github-app secrets", apps)
	}
}
