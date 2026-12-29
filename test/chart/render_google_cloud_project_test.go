package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// A Google Cloud project by hand (plans/antigravity-harness.md, step 18d1): its object from the private IDs.
func TestRenderGoogleCloudProject(t *testing.T) {
	dir := t.TempDir()
	const ids = "GCP_PROJECT_ID=acme-gemini\nGCP_PROJECT_NUMBER=100000000001\nGCP_POOL=angband\n"
	for name, s := range map[string]string{"gcp_acme.env": ids + "GCP_PROVIDER=1234\n", "gcp_eu.env": ids + "GCP_PROVIDER=cluster\nGCP_LOCATION=eu\n",
		"gcp_noprovider.env": ids, "gcp_badnumber.env": ids + "GCP_PROVIDER=cluster\nGCP_PROJECT_NUMBER=acme-gemini\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	render := func(args ...string) (string, error) {
		cmd := exec.Command("../../scripts/render-google-cloud-project.sh", args...)
		cmd.Env = append(os.Environ(), "ANGBAND_CATALOG_DIR="+dir)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for name, want := range map[string]v1alpha1.GoogleCloudProjectSpec{
		"acme": {ProjectID: "acme-gemini", ProjectNumber: "100000000001", Pool: "angband", Provider: "1234", Location: "global"},
		"eu":   {ProjectID: "acme-gemini", ProjectNumber: "100000000001", Pool: "angband", Provider: "cluster", Location: "eu"},
	} {
		out, err := render(name)
		if err != nil {
			t.Fatalf("%s refused: %s", name, out)
		}
		var p v1alpha1.GoogleCloudProject
		if err := yaml.UnmarshalStrict([]byte(out), &p); err != nil {
			t.Fatalf("not a GoogleCloudProject: %v\n%s", err, out)
		}
		if p.APIVersion != "angband.io/v1alpha1" || p.Kind != "GoogleCloudProject" || p.Name != name || p.Spec != want {
			t.Errorf("got %+v %s %+v, want %s %+v", p.TypeMeta, p.Name, p.Spec, name, want)
		}
	}
	for name, want := range map[string]string{"nobody": "no " + dir + "/gcp_nobody.env", "noprovider": "GCP_PROVIDER missing",
		"badnumber": "GCP_PROJECT_NUMBER missing, or not a number", "Acme": "not a DNS label"} {
		if out, err := render(name); err == nil || !strings.Contains(out, want) {
			t.Errorf("%s: %v %q, want refused: %s", name, err, out, want)
		}
	}
}

// tokenHosts (step 18d1): Google's token endpoint passes through the gateway for angband-authz, and is no agent's: no
// decrypting listener, no certificate, not among the hosts a profile or an agent may name.
func TestTokenHosts(t *testing.T) {
	const host = "sts.googleapis.com"
	objs := renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1")
	var in []string
	for _, o := range objs {
		b, err := yaml.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), host) {
			in = append(in, str(o["kind"])+"/"+str(dig(o, "metadata", "name")))
		}
	}
	if got, want := strings.Join(in, " "), "Gateway/angband-egress-tokens VirtualService/token-endpoints ServiceEntry/sts-googleapis-com"; !sameWords(got, want) {
		t.Errorf("%s is in %s, want only %s", host, got, want)
	}
	v := filepath.Join(t.TempDir(), "v.yaml")
	if err := os.WriteFile(v, []byte("tokenHosts: [api.github.com]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", e2eValues,
		"--set", "cluster.apiServer.ip=10.0.0.1", "-f", v).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "tokenHosts: api.github.com is a provider") {
		t.Errorf("a provider in tokenHosts: %v %.300s", err, out)
	}
}

func sameWords(a, b string) bool {
	x, y := strings.Fields(a), strings.Fields(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// A host angband-authz answers itself (18d2): agents reach it, with a certificate, and it has no way out.
func TestAnsweredHost(t *testing.T) {
	const host = "oauth2.googleapis.com"
	objs := renderRaw(t, e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1")
	var routes int
	for _, o := range objs {
		b, err := yaml.Marshal(dig(o, "spec"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), host) {
			continue
		}
		switch o["kind"] {
		case "ServiceEntry", "DestinationRule":
			t.Errorf("%s has a way out: %s/%s", host, o["kind"], str(dig(o, "metadata", "name")))
		case "VirtualService":
			routes++
			if http := dig(o, "spec", "http").([]any); len(http) != 1 || dig(o, "spec", "http", 0, "route") != nil || dig(o, "spec", "http", 0, "directResponse", "status") == nil {
				t.Errorf("%s's route: %v, want a direct 403", host, http)
			}
		}
	}
	if routes != 1 {
		t.Errorf("%d routes for %s, want 1", routes, host)
	}
}
