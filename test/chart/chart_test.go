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
