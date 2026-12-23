// Package chart checks the rendered Angband chart: properties that span several templates.
// Runs only with CHART_TEST=1 (make chart), since it needs helm.
package chart

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/authz"
	"sigs.k8s.io/yaml"
)

type object struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Spec struct {
		DNSNames []string `json:"dnsNames"`
		Servers  []struct {
			Port struct {
				Protocol string `json:"protocol"`
			} `json:"port"`
			Hosts []string `json:"hosts"`
		} `json:"servers"`
		// ExternalSecret
		Target struct {
			Name string `json:"name"`
		} `json:"target"`
		Data []struct {
			SecretKey string `json:"secretKey"`
			RemoteRef struct {
				Key string `json:"key"`
			} `json:"remoteRef"`
		} `json:"data"`
		// Deployment
		Template struct {
			Metadata struct {
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				Volumes []struct {
					Name   string `json:"name"`
					Secret *struct {
						SecretName string `json:"secretName"`
					} `json:"secret"`
					Projected *struct {
						Sources []struct {
							Secret *struct {
								Name     string `json:"name"`
								Optional *bool  `json:"optional"`
							} `json:"secret"`
						} `json:"sources"`
					} `json:"projected"`
				} `json:"volumes"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
}

func render(t *testing.T, values string) []object {
	t.Helper()
	out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", values).Output()
	if err != nil {
		t.Fatalf("helm template -f %s: %v", values, err)
	}
	var objs []object
	for _, doc := range bytes.Split(out, []byte("\n---")) {
		var o object
		if err := yaml.Unmarshal(doc, &o); err != nil {
			t.Fatalf("%s: %v", values, err)
		}
		if o.Kind != "" {
			objs = append(objs, o)
		}
	}
	return objs
}

// The gateway certificate names exactly the hosts the gateway decrypts. A host missing from the certificate fails
// TLS for agents (curl exit 60); an extra one would be a name the gateway signs for but doesn't serve.
func TestCertificateCoversDecryptedHosts(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	if len(files) == 0 {
		t.Fatal("no values files")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			var https, dns []string
			certs := 0
			for _, o := range render(t, f) {
				// The egress gateway's (the ingress gateway, angband-api's, has its own name and certificate).
				switch {
				case o.Kind == "Gateway" && o.Metadata.Name == "angband-egress":
					for _, s := range o.Spec.Servers {
						if s.Port.Protocol == "HTTPS" {
							https = append(https, s.Hosts...)
						}
					}
				case o.Kind == "Certificate" && o.Metadata.Name == "angband-mitm":
					certs++
					dns = append(dns, o.Spec.DNSNames...)
				}
			}
			switch certs {
			case 0:
				t.Logf("no gateway Certificate (pki.gatewayCertificate false: a takeover in progress)")
				return
			case 1:
			default:
				t.Fatalf("%d Certificates, want 1", certs)
			}
			slices.Sort(https)
			slices.Sort(dns)
			if len(https) == 0 || !slices.Equal(https, dns) {
				t.Errorf("decrypted hosts %v\ncertificate names %v", https, dns)
			}
			t.Logf("%d hosts: %s", len(dns), strings.Join(dns, " "))
		})
	}
}

// The ExternalSecret writes the Secret angband-authz mounts, one entry per key, each from angband/<env>/<KEY>.
// A different name would leave angband-authz on a Secret nobody updates. The users' personal values aren't mounted: they're
// watched (TestPersonalSecrets).
func TestExternalSecretFeedsAuthz(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			var mounted []string
			var es []object
			for _, o := range render(t, f) {
				switch {
				case o.Kind == "Deployment" && o.Spec.Template.Metadata.Labels["app"] == "angband-authz":
					for _, v := range o.Spec.Template.Spec.Volumes {
						if v.Secret != nil {
							mounted = append(mounted, v.Secret.SecretName)
						}
						if v.Projected != nil {
							for _, src := range v.Projected.Sources {
								if src.Secret != nil && src.Secret.Optional == nil {
									mounted = append(mounted, src.Secret.Name)
								}
							}
						}
					}
				case o.Kind == "ExternalSecret" && o.Metadata.Namespace == "angband-egress": // the web UI has its own
					es = append(es, o)
				}
			}
			if len(mounted) != 1 {
				t.Fatalf("angband-authz mounts Secrets %v, want exactly one", mounted)
			}
			switch len(es) {
			case 0:
				t.Logf("no ExternalSecret (secretStore.externalSecret false: a takeover in progress); authz mounts %s", mounted[0])
				return
			case 1:
			default:
				t.Fatalf("%d ExternalSecrets, want 1", len(es))
			}
			e := es[0]
			if e.Spec.Target.Name != mounted[0] {
				t.Errorf("the ExternalSecret writes %q, angband-authz mounts %q", e.Spec.Target.Name, mounted[0])
			}
			seen := map[string]bool{}
			for _, d := range e.Spec.Data {
				if seen[d.SecretKey] {
					t.Errorf("key %s twice", d.SecretKey)
				}
				seen[d.SecretKey] = true
				if _, k, ok := strings.Cut(d.RemoteRef.Key, "/"); !ok || k != d.SecretKey {
					t.Errorf("key %s comes from %q, want <env>/%s", d.SecretKey, d.RemoteRef.Key, d.SecretKey)
				}
			}
			if len(seen) == 0 {
				t.Error("the ExternalSecret has no keys")
			}
			t.Logf("%s ← %d keys", e.Spec.Target.Name, len(seen))
		})
	}
}

func renderRaw(t *testing.T, values string, extra ...string) []map[string]any {
	t.Helper()
	args := append([]string{"template", "angband", "../../deploy/charts/angband", "-f", values}, extra...)
	out, err := exec.Command("helm", args...).Output()
	if err != nil {
		t.Fatalf("helm template -f %s: %v", values, err)
	}
	var objs []map[string]any
	for _, doc := range bytes.Split(out, []byte("\n---")) {
		var o map[string]any
		if err := yaml.Unmarshal(doc, &o); err != nil {
			t.Fatalf("%s: %v", values, err)
		}
		if o["kind"] != nil {
			objs = append(objs, o)
		}
	}
	return objs
}

// dig walks nested maps and lists: dig(o, "spec", "template", "spec", "containers", 0, "env").
func dig(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			l, _ := v.([]any)
			if k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

// angband-authz's replicas survive disruptions together: the PDB selects its pods and still allows an eviction, the
// Role names the Lease the code elects with, and the grace period covers the drain.
func TestAuthzReplicas(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			var dep, pdb map[string]any
			var leaseNames []any
			for _, o := range renderRaw(t, f) {
				switch {
				case o["kind"] == "Deployment" && dig(o, "metadata", "name") == "angband-authz":
					dep = o
				case o["kind"] == "PodDisruptionBudget" && dig(o, "metadata", "name") == "angband-authz":
					pdb = o
				case o["kind"] == "Role" && dig(o, "metadata", "name") == "angband-authz-leader":
					rules, _ := dig(o, "rules").([]any)
					for _, r := range rules {
						if names, ok := dig(r, "resourceNames").([]any); ok {
							leaseNames = append(leaseNames, names...)
						}
					}
				}
			}
			if dep == nil || pdb == nil {
				t.Fatalf("Deployment %v, PodDisruptionBudget %v: want both", dep != nil, pdb != nil)
			}
			replicas, _ := dig(dep, "spec", "replicas").(float64)
			minAvail, _ := dig(pdb, "spec", "minAvailable").(float64)
			if replicas < 2 || minAvail < 1 || minAvail >= replicas {
				t.Errorf("replicas %v, minAvailable %v: want replicas ≥ 2 and 1 ≤ minAvailable < replicas (else no eviction ever succeeds)", replicas, minAvail)
			}
			labels, _ := dig(dep, "spec", "template", "metadata", "labels").(map[string]any)
			sel, _ := dig(pdb, "spec", "selector", "matchLabels").(map[string]any)
			for k, v := range sel {
				if labels[k] != v {
					t.Errorf("the PDB selects %s=%v, the pods have %v", k, v, labels[k])
				}
			}
			if len(sel) == 0 {
				t.Error("the PDB selects nothing")
			}
			if !slices.Contains(leaseNames, any(authz.StatusLeaseName)) {
				t.Errorf("the leader Role names leases %v, the code elects with %q", leaseNames, authz.StatusLeaseName)
			}
			grace, _ := dig(dep, "spec", "template", "spec", "terminationGracePeriodSeconds").(float64)
			var drain time.Duration
			env, _ := dig(dep, "spec", "template", "spec", "containers", 0, "env").([]any)
			for _, e := range env {
				if dig(e, "name") == "ANGBAND_DRAIN" {
					drain, _ = time.ParseDuration(dig(e, "value").(string))
				}
				if dig(e, "name") == "POD_NAME" && dig(e, "valueFrom", "fieldRef", "fieldPath") != "metadata.name" {
					t.Error("POD_NAME isn't the pod's name: the election identities would collide")
				}
			}
			if drain <= 0 || time.Duration(grace)*time.Second < drain+10*time.Second {
				t.Errorf("drain %v, grace period %vs: want the grace period ≥ the drain + 10 s", drain, grace)
			}
			t.Logf("%v replicas, minAvailable %v, drain %v, grace %vs", replicas, minAvail, drain, grace)
		})
	}
}

// With the App key in Transit, angband-authz can reach the store and verify it: the store's address and role, the
// store CA mounted where ANGBAND_STORE_CA points (from the Bundle's ConfigMap), egress to the store's pods, and the
// store's own policy (deploy/secret-store/openbao.values.yaml) admits angband-authz's pods.
func TestAuthzTransit(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	objs := renderRaw(t, "../../deploy/values/orbstack.yaml", "--set", "secretStore.transit.enabled=true")
	var dep, np, bundle, ns map[string]any
	for _, o := range objs {
		name := dig(o, "metadata", "name")
		switch {
		case o["kind"] == "Deployment" && name == "angband-authz":
			dep = o
		case o["kind"] == "NetworkPolicy" && name == "angband-authz":
			np = o
		case o["kind"] == "Bundle":
			bundle = o
		case o["kind"] == "Namespace" && name == "angband-egress":
			ns = o
		}
	}
	if dep == nil || np == nil || bundle == nil || ns == nil {
		t.Fatal("missing the Deployment, NetworkPolicy, Bundle or egress Namespace")
	}
	env := map[string]string{}
	envs, _ := dig(dep, "spec", "template", "spec", "containers", 0, "env").([]any)
	for _, e := range envs {
		if v, ok := dig(e, "value").(string); ok {
			env[dig(e, "name").(string)] = v
		}
	}
	if env["ANGBAND_STORE_ADDR"] != "https://openbao.openbao.svc:8200" || env["ANGBAND_STORE_ROLE"] != "angband-orbstack-authz" ||
		env["ANGBAND_STORE_AUDIENCE"] != "openbao" || env["ANGBAND_TRANSIT_MOUNT"] != "transit" {
		t.Errorf("store env %v", env)
	}
	mountPath := ""
	mounts, _ := dig(dep, "spec", "template", "spec", "containers", 0, "volumeMounts").([]any)
	for _, m := range mounts {
		if dig(m, "name") == "store-ca" {
			mountPath, _ = dig(m, "mountPath").(string)
		}
	}
	if mountPath == "" || filepath.Dir(env["ANGBAND_STORE_CA"]) != mountPath {
		t.Errorf("ANGBAND_STORE_CA %q isn't under the store-ca mount %q", env["ANGBAND_STORE_CA"], mountPath)
	}
	vols, _ := dig(dep, "spec", "template", "spec", "volumes").([]any)
	for _, v := range vols {
		if dig(v, "name") == "store-ca" {
			if dig(v, "configMap", "name") != dig(bundle, "metadata", "name") || filepath.Base(env["ANGBAND_STORE_CA"]) != dig(bundle, "spec", "target", "configMap", "key") {
				t.Errorf("store-ca volume %v vs the Bundle's ConfigMap %v", v, dig(bundle, "spec", "target"))
			}
		}
	}
	found := false
	egress, _ := dig(np, "spec", "egress").([]any)
	for _, e := range egress {
		if dig(e, "to", 0, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name") == "openbao" &&
			dig(e, "ports", 0, "port") == float64(8200) {
			found = true
		}
	}
	if !found {
		t.Error("no egress from angband-authz to the store")
	}

	// The store's side: its ingress admits the authz pods' labels in the egress namespace's labels.
	raw, err := os.ReadFile("../../deploy/secret-store/openbao.values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var bao map[string]any
	if err := yaml.Unmarshal(raw, &bao); err != nil {
		t.Fatal(err)
	}
	podLabels, _ := dig(dep, "spec", "template", "metadata", "labels").(map[string]any)
	nsLabels, _ := dig(ns, "metadata", "labels").(map[string]any)
	admitted := false
	rules, _ := dig(bao, "server", "networkPolicy", "ingress").([]any)
	for _, r := range rules {
		from, _ := dig(r, "from").([]any)
		for _, f := range from {
			nsSel, _ := dig(f, "namespaceSelector", "matchLabels").(map[string]any)
			podSel, _ := dig(f, "podSelector", "matchLabels").(map[string]any)
			if len(podSel) == 0 {
				continue
			}
			ok := true
			for k, v := range nsSel {
				ok = ok && nsLabels[k] == v
			}
			for k, v := range podSel {
				ok = ok && podLabels[k] == v
			}
			admitted = admitted || ok
		}
	}
	if !admitted {
		t.Errorf("the store's NetworkPolicy doesn't admit angband-authz (pod labels %v, namespace labels %v)", podLabels, nsLabels)
	}

	// Off: no store env (organizations need Transit: off with it).
	for _, o := range renderRaw(t, "../../deploy/values/orbstack.yaml", "--set", "secretStore.transit.enabled=false", "--set", "api.organizations.enabled=false") {
		if o["kind"] == "Deployment" && dig(o, "metadata", "name") == "angband-authz" {
			if b, _ := yaml.Marshal(o); bytes.Contains(b, []byte("ANGBAND_STORE_ADDR")) {
				t.Error("Transit env without secretStore.transit.enabled")
			}
		}
	}
}

// The gateway's OTLP access logs: the provider the chart names exists in the mesh settings, its format reads no
// request header beyond the method, the path without its query and the host (never Authorization or a placeholder
// header), and the gateway may reach the receiver.
func TestAccessLogOTLP(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	raw, err := os.ReadFile("../../deploy/istio/overlay.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var overlay map[string]any
	if err := yaml.Unmarshal(raw, &overlay); err != nil {
		t.Fatal(err)
	}
	providers := map[string]any{}
	ps, _ := dig(overlay, "spec", "meshConfig", "extensionProviders").([]any)
	for _, p := range ps {
		providers[dig(p, "name").(string)] = p
	}
	allowed := map[string]bool{"%REQ(:METHOD)%": true, "%REQ_WITHOUT_QUERY(:PATH)%": true, "%REQ(:AUTHORITY)%": true}
	reqOp := regexp.MustCompile(`%REQ[A-Z_]*\([^)]*\)[^%]*%`)
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			var tel, gwPolicy map[string]any
			for _, o := range renderRaw(t, f) {
				switch {
				case o["kind"] == "Telemetry":
					tel = o
				// The egress gateway's (the ingress gateway's policy, angband-api's, has the same name in its namespace).
				case o["kind"] == "NetworkPolicy" && dig(o, "metadata", "name") == "gateway" && dig(o, "metadata", "namespace") == "angband-egress":
					gwPolicy = o
				}
			}
			if tel == nil {
				t.Skip("no access-log provider in these values")
			}
			if dig(tel, "spec", "accessLogging", 0, "providers", 0, "name") != "envoy" {
				t.Error(`the Telemetry must keep the stdout log (provider "envoy") first`)
			}
			name, _ := dig(tel, "spec", "accessLogging", 0, "providers", 1, "name").(string)
			p, ok := providers[name]
			if !ok {
				t.Fatalf("provider %q isn't in deploy/istio/overlay.yaml", name)
			}
			format, _ := yaml.Marshal(dig(p, "envoyOtelAls", "logFormat"))
			if len(format) < 20 {
				t.Fatalf("provider %q has no logFormat: Envoy's default would apply", name)
			}
			for _, op := range reqOp.FindAllString(string(format), -1) {
				if !allowed[op] {
					t.Errorf("the access-log format reads a request header: %s", op)
				}
			}
			if strings.Contains(strings.ToLower(string(format)), "authorization") || strings.Contains(string(format), "%REQ(:PATH)%") {
				t.Error("the access-log format names Authorization, or the path with its query")
			}
			found := false
			egress, _ := dig(gwPolicy, "spec", "egress").([]any)
			for _, e := range egress {
				if dig(e, "to", 0, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name") == "monitoring" &&
					dig(e, "ports", 0, "port") == float64(4317) {
					found = true
				}
			}
			if !found {
				t.Error("the gateway's NetworkPolicy doesn't let it reach the access-log receiver")
			}
		})
	}
}

// The dashboard: valid JSON, rendered only when asked for, labelled for Grafana's sidecar, and querying only
// metrics angband-authz defines (a renamed instrument would otherwise leave a panel silently empty).
func TestGrafanaDashboard(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	defined := map[string]bool{}
	srcs, _ := filepath.Glob("../../internal/authz/*.go")
	inst := regexp.MustCompile(`"(angband\.authz\.[a-z_.]+)"`)
	for _, f := range srcs {
		b, _ := os.ReadFile(f)
		for _, m := range inst.FindAllStringSubmatch(string(b), -1) {
			defined[strings.ReplaceAll(m[1], ".", "_")] = true
		}
	}
	if len(defined) < 5 {
		t.Fatalf("found only %d instruments in internal/authz", len(defined))
	}
	for _, c := range []struct {
		values []string
		want   bool
	}{{nil, true}, {[]string{"--set", "telemetry.grafanaDashboard=false"}, false}} {
		var cm map[string]any
		for _, o := range renderRaw(t, "../../deploy/values/orbstack.yaml", c.values...) {
			if o["kind"] == "ConfigMap" && dig(o, "metadata", "name") == "angband-authz-dashboard" {
				cm = o
			}
		}
		if (cm != nil) != c.want {
			t.Fatalf("values %v: dashboard rendered = %v, want %v", c.values, cm != nil, c.want)
		}
		if cm == nil {
			continue
		}
		if dig(cm, "metadata", "labels", "grafana_dashboard") != "1" {
			t.Error("the dashboard ConfigMap lacks grafana_dashboard=1: the sidecar won't load it")
		}
		raw, _ := dig(cm, "data", "angband-authz.json").(string)
		var d map[string]any
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			t.Fatalf("dashboard JSON: %v", err)
		}
		panels, _ := d["panels"].([]any)
		if len(panels) < 8 {
			t.Fatalf("%d panels", len(panels))
		}
		used := regexp.MustCompile(`angband_authz_[a-z_]+`)
		suffix := regexp.MustCompile(`(_seconds)?(_total|_bucket|_sum|_count)?$`)
		for _, p := range panels {
			ts, _ := dig(p, "targets").([]any)
			if len(ts) == 0 {
				t.Errorf("panel %v has no query", dig(p, "title"))
			}
			for _, tg := range ts {
				expr, _ := dig(tg, "expr").(string)
				for _, m := range used.FindAllString(expr, -1) {
					if !defined[suffix.ReplaceAllString(m, "")] {
						t.Errorf("panel %v queries %s, which angband-authz doesn't define", dig(p, "title"), m)
					}
				}
			}
		}
	}
}

// testUpstreams sends every provider's traffic to a fake: only the end-to-end values may turn it on, and when on,
// every provider's ServiceEntry points at the fake and every DestinationRule trusts only its CA secret.
func TestTestUpstreamsOnlyInE2E(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			var ses, drs, allDRs, fakes int
			for _, o := range renderRaw(t, f) {
				switch o["kind"] {
				case "ServiceEntry":
					ses++
					if dig(o, "spec", "endpoints") != nil {
						fakes++
					}
				case "DestinationRule":
					allDRs++ // cached hosts have none: the gateway doesn't open TLS for them, angband-cache does
					if dig(o, "spec", "trafficPolicy", "portLevelSettings", 0, "tls", "credentialName") != nil {
						drs++
					}
				}
			}
			e2e := filepath.Base(f) == "e2e.yaml"
			switch {
			case !e2e && (fakes > 0 || drs > 0):
				t.Errorf("testUpstreams is on outside e2e.yaml: %d ServiceEntries with endpoints, %d DestinationRules with a CA secret", fakes, drs)
			case e2e && (fakes != ses || drs != allDRs || ses == 0 || drs == 0):
				t.Errorf("e2e: %d of %d ServiceEntries point at the fake, %d of %d DestinationRules trust its CA", fakes, ses, drs, allDRs)
			}
		})
	}
}

// The agents' defaults parse with the CLI's own parser (internal/agent) in every values file, their hosts are the
// providers', and the CLI's two Roles exist and are bound to nobody by the chart (binding is the admin's).
func TestAgentsConfig(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			var cfg string
			var providers []string
			roles := map[string]bool{}
			for _, o := range renderRaw(t, f) {
				name, _ := dig(o, "metadata", "name").(string)
				switch o["kind"] {
				case "ConfigMap":
					if name == agent.ConfigMapName {
						cfg, _ = dig(o, "data", agent.ConfigKey).(string)
					}
				case "Gateway":
					// The agents' listener names exactly the hosts agents reach (a ServiceEntry no longer does: an
					// external cache backend has none, and its manager's isn't for agents).
					if name == "angband-egress" {
						for _, h := range dig(o, "spec", "servers", 0, "hosts").([]any) {
							providers = append(providers, h.(string))
						}
					}
				case "Role":
					roles[name] = true
				case "RoleBinding":
					// Who runs agents is the admin's decision: by hand in the shared namespace, through the users
					// list in a user's own (TestUsers). Never agentgrant-admin.
					ns, _ := dig(o, "metadata", "namespace").(string)
					r, _ := dig(o, "roleRef", "name").(string)
					perUser := strings.HasPrefix(ns, "angband-u-") || strings.HasPrefix(name, "angband-agent-logs-") // a listed user's
					if r == "agentgrant-admin" || (r == "angband-agent-operator" || r == "angband-agent-logs") && !perUser {
						t.Errorf("RoleBinding %s/%s binds %s: who runs agents is the admin's decision", ns, name, r)
					}
				}
			}
			for _, r := range []string{"angband-agent-operator", "angband-agent-logs"} {
				if !roles[r] {
					t.Errorf("Role %s missing", r)
				}
			}
			c, err := agent.ParseConfig(cfg)
			if filepath.Base(f) == "kind.yaml" { // no agent image there: the CLI must say so
				if err == nil || !strings.Contains(err.Error(), "missing image") {
					t.Fatalf("kind.yaml has no agent image: want \"missing image\", got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(providers)
			hosts := slices.Sorted(slices.Values(c.Hosts))
			if !slices.Equal(hosts, providers) {
				t.Errorf("agents' hostAliases %v, providers %v", hosts, providers)
			}
		})
	}
}
