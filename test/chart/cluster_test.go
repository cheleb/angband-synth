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

// api.internal takes angband-api off the public Service: a port of its own, a ClusterIP Service, open to the cluster's
// pods only, with a certificate from Angband's CA whatever the web UI's. Off, there is none of it.
func TestInternalAPI(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	const ns = "angband-ingress"
	for _, internal := range []bool{true, false} {
		t.Run(map[bool]string{true: "internal", false: "published"}[internal], func(t *testing.T) {
			o := apiObjects(t, "--set", "api.internal="+map[bool]string{true: "true", false: "false"}[internal],
				"--set", "api.ingress.serviceType=LoadBalancer", "--set", "api.ingress.issuer=public")
			ports := map[string]any{} // name -> the Gateway port it is served on
			for _, s := range list2(dig(o[objKey{"Gateway", ns, "angband-ingress"}], "spec", "servers")) {
				for _, h := range strs(dig(s, "hosts")) {
					ports[h] = dig(s, "port", "number")
				}
			}
			apiPort, apiIssuer := any(float64(443)), "public"
			if internal {
				apiPort, apiIssuer = float64(8444), "angband-ca"
			}
			if len(ports) != 2 || ports["api.angband-e2e.test"] != apiPort || ports["web.angband-e2e.test"] != float64(443) {
				t.Errorf("the names' ports: %v", ports)
			}
			for cert, want := range map[string]string{"angband-api-tls": apiIssuer, "angband-web-tls": "public"} {
				if got := dig(o[objKey{"Certificate", ns, cert}], "spec", "issuerRef", "name"); got != want {
					t.Errorf("%s's issuer: %v, want %s", cert, got, want)
				}
			}
			pub := o[objKey{"Service", ns, "angband-ingress"}]
			if dig(pub, "spec", "type") != "LoadBalancer" || dig(pub, "spec", "ports", 0, "port") != float64(443) || dig(pub, "spec", "ports", 1) != nil {
				t.Errorf("the public Service: %v", dig(pub, "spec"))
			}
			in, has := o[objKey{"Service", ns, "angband-ingress-internal"}]
			if has != internal || (has && (dig(in, "spec", "type") != "ClusterIP" || dig(in, "spec", "ports", 0, "port") != float64(8444))) {
				t.Errorf("the internal Service: %v", dig(in, "spec"))
			}
			var open bool // 8444, to the cluster's pods and no one else
			for _, r := range list2(dig(o[objKey{"NetworkPolicy", ns, "gateway"}], "spec", "ingress")) {
				if dig(r, "ports", 0, "port") != float64(8444) {
					continue
				}
				from := list2(dig(r, "from"))
				if open = len(from) == 1 && dig(from[0], "namespaceSelector") != nil && dig(from[0], "ipBlock") == nil; !open {
					t.Errorf("8444 is open to %v", from)
				}
			}
			if open != internal {
				t.Errorf("8444 open to the cluster: %v", open)
			}
		})
	}
	// Without the web UI nothing is left to publish: no load balancer to pay for.
	for internal, want := range map[string]bool{"true": false, "false": true} {
		o := apiObjects(t, "--set", "api.internal="+internal, "--set", "web.enabled=false")
		if _, has := o[objKey{"Service", ns, "angband-ingress"}]; has != want {
			t.Errorf("internal %s, no web UI: the public Service there: %v, want %v", internal, has, want)
		}
	}
}
