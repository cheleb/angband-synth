package chart

import (
	"os"
	"slices"
	"testing"

	"sigs.k8s.io/yaml"
)

// The installation guide's example values (install-guides/helm) render with today's chart, and its trust-manager list
// covers every namespace that the chart labels for a CA: one left out would never get its certificates.
func TestInstallGuideExamples(t *testing.T) {
	if os.Getenv("CHART_TEST") == "" {
		t.Skip("CHART_TEST not set (run through make chart)")
	}
	b, err := os.ReadFile("../../install-guides/helm/trust-manager.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var tm struct {
		App struct {
			TargetNamespaces []string `json:"targetNamespaces"`
		} `json:"app"`
	}
	if err := yaml.Unmarshal(b, &tm); err != nil {
		t.Fatal(err)
	}
	labelled := 0
	for _, o := range renderRaw(t, "../../install-guides/helm/values.example.yaml") {
		if o["kind"] != "Namespace" {
			continue
		}
		name, _ := dig(o, "metadata", "name").(string)
		for _, l := range []string{"angband.io/trust-bundle", "angband.io/store-ca"} {
			if dig(o, "metadata", "labels", l) != "true" {
				continue
			}
			labelled++
			if !slices.Contains(tm.App.TargetNamespaces, name) {
				t.Errorf("trust-manager.example.yaml lacks %s, labelled %s", name, l)
			}
		}
	}
	if labelled < 5 {
		t.Errorf("%d labelled namespaces: want the agents', egress, user secrets, API and web ones", labelled)
	}
}
