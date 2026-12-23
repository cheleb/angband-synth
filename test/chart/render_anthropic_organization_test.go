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

// Another Anthropic organization by hand (plans/anthropic-organizations.md, step 16a): its object from the private
// IDs; --catalog, the catalog's own (wif.env), for another GitHub organization to share it.
func TestRenderAnthropicOrganization(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("wif_acme.env", "WIF_ORG_ID=3f2a9c1e-0b4d-4e8f\nWIF_RULE_ID=fdrl_01ABCDEFGH\nWIF_WORKSPACE_ID=wrkspc_01ABCDEFGH\n")
	write("wif.env", "WIF_ORG_ID=11111111-2222\nWIF_RULE_ID=fdrl_01CATALOGX\n")
	write("wif_norule.env", "WIF_ORG_ID=x-1\n")
	write("wif_badws.env", "WIF_ORG_ID=x-1\nWIF_RULE_ID=fdrl_01ABCDEFGH\nWIF_WORKSPACE_ID=ws-1\n")
	render := func(args ...string) (string, error) {
		cmd := exec.Command("../../scripts/render-anthropic-organization.sh", args...)
		cmd.Env = append(os.Environ(), "ANGBAND_CATALOG_DIR="+dir)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	parse := func(out string) v1alpha1.AnthropicOrganization {
		t.Helper()
		var o v1alpha1.AnthropicOrganization
		if err := yaml.UnmarshalStrict([]byte(out), &o); err != nil {
			t.Fatalf("not an AnthropicOrganization: %v\n%s", err, out)
		}
		return o
	}

	out, err := render("acme")
	if err != nil {
		t.Fatalf("refused: %s", out)
	}
	o := parse(out)
	want := v1alpha1.AnthropicOrganizationSpec{OrganizationID: "3f2a9c1e-0b4d-4e8f", FederationRuleID: "fdrl_01ABCDEFGH", WorkspaceID: "wrkspc_01ABCDEFGH"}
	if o.APIVersion != "angband.io/v1alpha1" || o.Kind != "AnthropicOrganization" || o.Name != "acme" || o.Spec != want {
		t.Errorf("got %+v %s %+v, want acme %+v", o.TypeMeta, o.Name, o.Spec, want)
	}
	out, err = render("--catalog", "spike")
	if err != nil {
		t.Fatalf("--catalog refused: %s", out)
	}
	if o := parse(out); o.Name != "spike" || o.Spec.FederationRuleID != "fdrl_01CATALOGX" || o.Spec.WorkspaceID != "" {
		t.Errorf("--catalog: %+v", o)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"nobody"}, "no " + dir + "/wif_nobody.env"},
		{[]string{"norule"}, "WIF_RULE_ID missing"},
		{[]string{"badws"}, "WIF_WORKSPACE_ID is not a wrkspc_ ID"},
		{[]string{"Acme"}, "not a DNS label"},
		{[]string{"acme.corp"}, "not a DNS label"},
	} {
		if out, err := render(c.args...); err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%v: want refused with %q, got %v %s", c.args, c.want, err, out)
		}
	}
}
