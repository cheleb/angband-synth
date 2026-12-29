package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/cheleb/angband-synth/internal/cache"
)

// angband-cache (plans/phase-7f-artifact-cache.md): in every values file, the cached providers are routed to it and
// only to it, passed through on 8444 for its misses, and served by its configuration; it has no internet access of
// its own; its admin Role is bound to nobody. Without a cached provider, none of it is rendered.
func TestCache(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			objs := renderRaw(t, f)
			byKind := func(kind, name string) map[string]any {
				for _, o := range objs {
					if o["kind"] == kind && dig(o, "metadata", "name") == name {
						return o
					}
				}
				return nil
			}

			// The cached hosts, from the routes: a VirtualService on the agents' gateway sending a host to the cache.
			var cached, direct []string
			for _, o := range objs {
				if o["kind"] != "VirtualService" || dig(o, "spec", "gateways", 0) != "angband-egress" {
					continue
				}
				h, _ := dig(o, "spec", "hosts", 0).(string)
				dest, _ := dig(o, "spec", "http", 0, "route", 0, "destination", "host").(string)
				if dig(o, "spec", "http", 0, "rewrite") != nil {
					continue // an external backend (TestCacheExternal)
				}
				if dig(o, "spec", "http", 0, "directResponse") != nil {
					continue // answered by angband-authz (TestAnsweredHost)
				}
				if strings.HasPrefix(dest, "angband-cache.") {
					cached = append(cached, h)
					if p := dig(o, "spec", "http", 0, "route", 0, "destination", "port", "number"); p != float64(8080) {
						t.Errorf("%s: routed to the cache's port %v, want 8080", h, p)
					}
				} else {
					direct = append(direct, h)
				}
			}
			sort.Strings(cached)
			if want := []string{"repo.maven.apache.org", "repo.scala-sbt.org", "repo1.maven.org"}; !slices.Equal(cached, want) {
				t.Fatalf("cached hosts %v, want %v", cached, want)
			}
			for _, h := range cached {
				// No TLS origination by the gateway: no port 80, no DestinationRule. Port 443 for the pass-through.
				se := byKind("ServiceEntry", strings.ReplaceAll(h, ".", "-"))
				ports, _ := dig(se, "spec", "ports").([]any)
				if len(ports) != 1 || dig(ports[0], "number") != float64(443) || dig(ports[0], "protocol") != "TLS" {
					t.Errorf("%s: ServiceEntry ports %v, want only 443 TLS", h, ports)
				}
				if byKind("DestinationRule", strings.ReplaceAll(h, ".", "-")) != nil {
					t.Errorf("%s: a DestinationRule: the gateway would open TLS itself", h)
				}
			}
			for _, h := range direct {
				if byKind("DestinationRule", strings.ReplaceAll(h, ".", "-")) == nil {
					t.Errorf("%s: not cached, but no DestinationRule (TLS origination)", h)
				}
			}

			// The misses' way out: the pass-through Gateway and its routes name every cached host.
			pt := byKind("Gateway", "angband-egress-tokens")
			hosts, _ := dig(pt, "spec", "servers", 0, "hosts").([]any)
			for _, h := range cached {
				if !slices.Contains(hosts, any(h)) {
					t.Errorf("%s: not on the pass-through listener (%v)", h, hosts)
				}
			}

			// The cache's configuration parses with its own parser and serves exactly these hosts.
			cfgJSON, _ := dig(byKind("ConfigMap", "angband-cache"), "data", "config.json").(string)
			cfg, err := cache.ParseConfig([]byte(cfgJSON))
			if err != nil {
				t.Fatalf("config.json: %v", err)
			}
			var served []string
			for h := range cfg.Hosts {
				served = append(served, h)
			}
			sort.Strings(served)
			wantMax, wantObject := int64(16<<30), int64(1<<30) // the defaults; e2e.yaml keeps it small
			if filepath.Base(f) == "e2e.yaml" {
				wantMax, wantObject = 1<<30, 64<<20
			}
			if !slices.Equal(served, cached) || cfg.MaxBytes != wantMax || cfg.MaxObjectBytes != wantObject {
				t.Errorf("config serves %v (max %d, object %d), want %v", served, cfg.MaxBytes, cfg.MaxObjectBytes, cached)
			}

			// No internet of its own: no ipBlock out; in, the gateway on 8080 and the API server on 8081 only.
			np := byKind("NetworkPolicy", "angband-cache")
			egress, _ := dig(np, "spec", "egress").([]any)
			for _, e := range egress {
				if dig(e, "to", 0, "ipBlock") != nil {
					t.Errorf("angband-cache may reach %v", dig(e, "to", 0, "ipBlock"))
				}
			}
			if dig(np, "spec", "ingress", 0, "ports", 0, "port") != float64(8080) || dig(np, "spec", "ingress", 0, "from", 0, "podSelector", "matchLabels", "istio") == nil ||
				dig(np, "spec", "ingress", 1, "ports", 0, "port") != float64(8081) || dig(np, "spec", "ingress", 1, "from", 0, "ipBlock") == nil ||
				dig(np, "spec", "ingress", 2) != nil {
				t.Errorf("angband-cache's ingress: %v", dig(np, "spec", "ingress"))
			}

			// The test CA only in e2e.yaml; no API token.
			d := byKind("Deployment", "angband-cache")
			env, _ := dig(d, "spec", "template", "spec", "containers", 0, "env").([]any)
			extra := false
			for _, e := range env {
				extra = extra || dig(e, "name") == "ANGBAND_EXTRA_ROOTS"
			}
			if extra != (filepath.Base(f) == "e2e.yaml") {
				t.Errorf("ANGBAND_EXTRA_ROOTS set: %v", extra)
			}
			if dig(d, "spec", "template", "spec", "automountServiceAccountToken") != false {
				t.Error("angband-cache mounts an API token")
			}

			// The admin Role: the admin port's proxy, get and delete, bound to nobody.
			role := byKind("Role", "angband-cache-admin")
			if role == nil || dig(role, "rules", 1) != nil || dig(role, "rules", 0, "resources", 0) != "services/proxy" {
				t.Errorf("Role angband-cache-admin: %v", role)
			}
			for _, o := range objs {
				if o["kind"] == "RoleBinding" && dig(o, "roleRef", "name") == "angband-cache-admin" {
					t.Errorf("RoleBinding %v binds angband-cache-admin", dig(o, "metadata", "name"))
				}
			}

			// The default profile reaches the cached hosts.
			if !strings.Contains(cfgJSON, "repo1.maven.org") {
				t.Error("config without repo1.maven.org")
			}
		})
	}

	t.Run("no cached provider", func(t *testing.T) {
		v := filepath.Join(t.TempDir(), "v.yaml")
		os.WriteFile(v, []byte("providers:\n- {host: github.com}\n- {host: api.github.com, tokenEndpoint: true}\n"), 0o600)
		for _, o := range renderRaw(t, "../../deploy/values/orbstack.yaml", "-f", v) {
			if n, _ := dig(o, "metadata", "name").(string); strings.HasPrefix(n, "angband-cache") {
				t.Errorf("%s %s rendered without a cached provider", o["kind"], n)
			}
		}
	})
}

// The opt-in external backend (decision 12): the gateway rewrites to the manager and verifies it against its CA;
// angband-cache no longer serves those hosts, nor does the pass-through listener; a manager on a private network
// is opened on its ports. Mistakes fail the render.
func TestCacheExternal(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	const base = "../../deploy/values/orbstack.yaml"
	write := func(t *testing.T, s string) string {
		v := filepath.Join(t.TempDir(), "v.yaml")
		if err := os.WriteFile(v, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return v
	}
	const ext = `providers:
- {host: github.com}
- {host: api.github.com, tokenEndpoint: true}
- {host: repo1.maven.org, cache: {backend: external, url: "https://nexus.corp.example/repository/maven-central/", pathPrefix: /maven2/, caSecret: corp-ca}}
- {host: repo.maven.apache.org, cache: {backend: external, url: "https://nexus.corp.example/repository/maven-central/", pathPrefix: /maven2/, caSecret: corp-ca}}
- {host: repo.scala-sbt.org, cache: true}
cache: {externalCIDRs: [10.20.0.0/16]}
`
	objs := renderRaw(t, base, "-f", write(t, ext))
	find := func(kind, name string) map[string]any {
		for _, o := range objs {
			if o["kind"] == kind && dig(o, "metadata", "name") == name {
				return o
			}
		}
		return nil
	}
	vs := find("VirtualService", "repo1-maven-org")
	if dig(vs, "spec", "http", 0, "match", 0, "uri", "prefix") != "/maven2/" ||
		dig(vs, "spec", "http", 0, "rewrite", "uri") != "/repository/maven-central/" ||
		dig(vs, "spec", "http", 0, "rewrite", "authority") != "nexus.corp.example" ||
		dig(vs, "spec", "http", 0, "route", 0, "destination", "host") != "nexus.corp.example" || dig(vs, "spec", "http", 1) != nil {
		t.Errorf("route: %v", dig(vs, "spec", "http"))
	}
	if find("ServiceEntry", "repo1-maven-org") != nil || find("DestinationRule", "repo1-maven-org") != nil {
		t.Error("an external host still has its own ServiceEntry or DestinationRule: nothing may go to it")
	}
	// One manager, named twice: one ServiceEntry and DestinationRule, verified against its CA.
	n := 0
	for _, o := range objs {
		if dig(o, "spec", "host") == "nexus.corp.example" || dig(o, "spec", "hosts", 0) == "nexus.corp.example" {
			n++
		}
	}
	dr := find("DestinationRule", "manager-nexus-corp-example")
	if n != 2 || dig(dr, "spec", "trafficPolicy", "portLevelSettings", 0, "tls", "credentialName") != "corp-ca" ||
		dig(dr, "spec", "trafficPolicy", "portLevelSettings", 0, "tls", "sni") != "nexus.corp.example" {
		t.Errorf("%d manager objects; DestinationRule %v", n, dig(dr, "spec"))
	}
	// Neither angband-cache nor the pass-through listener serves the external hosts.
	cfg, _ := dig(find("ConfigMap", "angband-cache"), "data", "config.json").(string)
	pt, _ := dig(find("Gateway", "angband-egress-tokens"), "spec", "servers", 0, "hosts").([]any)
	if strings.Contains(cfg, "repo1.maven.org") || !strings.Contains(cfg, "repo.scala-sbt.org") || slices.Contains(pt, any("repo1.maven.org")) {
		t.Errorf("config %s, pass-through %v", cfg, pt)
	}
	// The private network, on the manager's port.
	gw := find("NetworkPolicy", "gateway")
	egress, _ := dig(gw, "spec", "egress").([]any)
	found := false
	for _, e := range egress {
		found = found || (dig(e, "to", 0, "ipBlock", "cidr") == "10.20.0.0/16" && dig(e, "ports", 0, "port") == float64(443) && dig(e, "ports", 1) == nil)
	}
	if !found {
		t.Errorf("no rule for 10.20.0.0/16:443 in %v", egress)
	}

	for name, c := range map[string]struct{ values, want string }{
		"http":                    {`- {host: repo1.maven.org, cache: {backend: external, url: "http://nexus.corp.example/r/"}}`, "must be https"},
		"credentials in url":      {`- {host: repo1.maven.org, cache: {backend: external, url: "https://u:p@nexus.corp.example/r/"}}`, "without credentials"},
		"no url":                  {`- {host: repo1.maven.org, cache: {backend: external}}`, "cache.url is required"},
		"unknown backend":         {`- {host: repo1.maven.org, cache: {backend: nexus}}`, `cache.backend "nexus"`},
		"prefix without slash":    {`- {host: repo1.maven.org, cache: {backend: external, url: "https://n.example/r/", pathPrefix: maven2}}`, "must start and end with /"},
		"a port without CIDRs":    {`- {host: repo1.maven.org, cache: {backend: external, url: "https://n.example:8443/r/"}}`, "needs cache.externalCIDRs"},
		"two CAs for one manager": {"- {host: repo1.maven.org, cache: {backend: external, url: \"https://n.example/r/\", caSecret: a}}\n- {host: repo.maven.apache.org, cache: {backend: external, url: \"https://n.example/r/\", caSecret: b}}", "different ports or CAs"},
		"manager is a provider with its CA in cache": {"- {host: n.example}\n- {host: repo1.maven.org, cache: {backend: external, url: \"https://n.example/r/\", caSecret: a}}", "set caSecret on the provider"},
	} {
		t.Run(name, func(t *testing.T) {
			v := write(t, "providers:\n- {host: github.com}\n- {host: api.github.com, tokenEndpoint: true}\n"+c.values+"\n")
			out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", base, "-f", v).CombinedOutput()
			if err == nil || !strings.Contains(string(out), c.want) {
				t.Errorf("want an error with %q, got %v:\n%.300s", c.want, err, out)
			}
		})
	}
}
