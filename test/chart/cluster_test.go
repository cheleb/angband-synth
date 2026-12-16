package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every way to the API server allows each of its addresses, and nothing more: a managed cluster may publish several, and
// a policy with one of them cuts Angband's services off from time to time.
func TestAPIServerAddresses(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	// The policies that name the API server, by the one address each of them has.
	policies := func(set ...string) map[string][]string {
		m := map[string][]string{}
		for _, o := range renderRaw(t, e2eValues, set...) {
			if o["kind"] != "NetworkPolicy" {
				continue
			}
			name := dig(o, "metadata", "namespace").(string) + "/" + dig(o, "metadata", "name").(string)
			for dir, peers := range map[string]string{"egress": "to", "ingress": "from"} {
				for _, r := range list2(dig(o, "spec", dir)) {
					var cidrs []string
					for _, p := range list2(dig(r, peers)) {
						if c, ok := dig(p, "ipBlock", "cidr").(string); ok && c != "0.0.0.0/0" {
							cidrs = append(cidrs, c)
						}
					}
					if cidrs != nil {
						m[name+" "+dir] = cidrs
					}
				}
			}
		}
		return m
	}
	one := policies("--set", "cluster.apiServer.ip=10.0.0.1")
	if len(one) != 5 {
		t.Errorf("%d rules name the API server, want 5 (out: authz, api, controller, users; in: the cache's admin port): %v", len(one), one)
	}
	for n, c := range one {
		if !slices.Equal(c, []string{"10.0.0.1/32"}) {
			t.Errorf("one address: %s: %v", n, c)
		}
	}
	// ip and ips add up, once each; a range stays one.
	several := policies("--set", "cluster.apiServer.ip=10.0.0.1", "--set", "cluster.apiServer.ips={10.0.0.1,10.0.1.1,10.0.2.0/28,fd00::1}")
	if len(several) != len(one) {
		t.Errorf("several addresses: %d rules, want %d", len(several), len(one))
	}
	for n, c := range several {
		if !slices.Equal(c, []string{"10.0.0.1/32", "10.0.1.1/32", "10.0.2.0/28", "fd00::1/128"}) {
			t.Errorf("several addresses: %s: %v", n, c)
		}
	}
	for n, c := range policies("--set", "cluster.apiServer.ip=", "--set", "cluster.apiServer.ips={10.0.1.1}") {
		if !slices.Equal(c, []string{"10.0.1.1/32"}) {
			t.Errorf("ips alone: %s: %v", n, c)
		}
	}
	for set, want := range map[string]string{
		"cluster.apiServer.ip=":                    "is required",
		"cluster.apiServer.ips={0.0.0.0/0}":        "want an address",
		"cluster.apiServer.ips={k8s.example.com}":  "want an address",
		"cluster.apiServer.ips={https://10.0.0.1}": "want an address",
	} {
		out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", e2eValues, "--set", set).CombinedOutput()
		if err == nil || !strings.Contains(string(out), want) {
			t.Errorf("%s: want it refused (%s), got %.300s", set, want, out)
		}
	}
}

// The ingress Service carries the cloud provider's annotations, and none by default.
func TestIngressAnnotations(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	get := func(extra ...string) any {
		for _, o := range renderRaw(t, e2eValues, extra...) {
			if o["kind"] == "Service" && dig(o, "metadata", "name") == "angband-ingress" {
				return dig(o, "metadata", "annotations")
			}
		}
		t.Fatal("no Service angband-ingress")
		return nil
	}
	if a := get(); a != nil {
		t.Errorf("by default: %v", a)
	}
	f := filepath.Join(t.TempDir(), "v.yaml")
	if err := os.WriteFile(f, []byte("api: {ingress: {annotations: {example.com/private: \"true\"}}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if a, _ := get("-f", f).(map[string]any); a["example.com/private"] != "true" || len(a) != 1 {
		t.Errorf("annotations: %v", a)
	}
}
