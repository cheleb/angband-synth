// Package chart checks the rendered Angband chart: properties that span several templates.
// Runs only with CHART_TEST=1 (make chart), since it needs helm.
package chart

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type object struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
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
				switch o.Kind {
				case "Gateway":
					for _, s := range o.Spec.Servers {
						if s.Port.Protocol == "HTTPS" {
							https = append(https, s.Hosts...)
						}
					}
				case "Certificate":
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
// A different name would leave angband-authz on a Secret nobody updates.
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
					}
				case o.Kind == "ExternalSecret":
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
