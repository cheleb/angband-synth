//go:build e2e

package e2e

import (
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// Phase 8, step 12a: the profiles are Profile objects, the chart's own included (T139). Nothing else changes: the other
// tests run on them.
func TestProfileObjects(t *testing.T) {
	profiles := E.dyn.Resource(v1alpha1.ProfileResource)

	t.Run("T139a the chart's profiles are objects, and the agents' ConfigMap holds none", func(t *testing.T) {
		cm, err := E.kc.CoreV1().ConfigMaps(E.ns).Get(bg(t), agent.ConfigMapName, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var raw map[string]any
		if err := yaml.Unmarshal([]byte(cm.Data[agent.ConfigKey]), &raw); err != nil {
			t.Fatal(err)
		}
		if raw["version"] != float64(agent.ConfigVersion) || raw["profiles"] != nil {
			t.Errorf("the ConfigMap: version %v, profiles %v; want version %d and none", raw["version"], raw["profiles"], agent.ConfigVersion)
		}
		for _, name := range []string{"repo-rw", "mirror"} {
			u, err := profiles.Get(bg(t), name, metav1.GetOptions{})
			if err != nil {
				t.Errorf("Profile %s: %v", name, err)
				continue
			}
			if by, _, _ := unstructured.NestedString(u.Object, "spec", "declaredBy"); by != "" {
				t.Errorf("Profile %s: declaredBy %q, want none (the configuration's)", name, by)
			}
		}
	})

	t.Run("T139b one written with kubectl gets no more than the configuration allows", func(t *testing.T) {
		create := func(name string, spec map[string]any) error {
			o := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "Profile",
				"metadata": map[string]any{"name": name}, "spec": spec}}
			_, err := profiles.Create(bg(t), o, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
			return err
		}
		if err := create("t139", map[string]any{"secrets": []any{"GITHUB_APP_RW"}, "hosts": []any{"github.com"}}); err != nil {
			t.Fatalf("the control: %v", err)
		}
		for what, c := range map[string]struct {
			spec map[string]any
			want string
		}{
			"a host no provider has": {map[string]any{"hosts": []any{"github.com", "exfiltrate.example.com"}},
				"exfiltrate.example.com is none"},
			"a secret the catalog hasn't": {map[string]any{"secrets": []any{"NOT_IN_THE_CATALOG"}, "hosts": []any{"github.com"}},
				"NOT_IN_THE_CATALOG is none"},
			"a person's secret, for triggers": {map[string]any{"secrets": []any{"CLAUDE_OAUTH"}, "hosts": []any{"api.anthropic.com"},
				"triggers": true}, "holds no person's secret"},
			"a value in env": {map[string]any{"hosts": []any{"github.com"},
				"env": []any{map[string]any{"name": "GH_TOKEN", "placeholder": "ghp_not_a_placeholder"}}}, "ANGBAND_PH_"},
		} {
			err := create("t139", c.spec)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want refused (%q)", what, err, c.want)
			}
		}
	})

	t.Run("T139c a user reads them, and writes none", func(t *testing.T) {
		cfg := rest.CopyConfig(E.cfg)
		cfg.Impersonate = rest.ImpersonationConfig{UserName: "angband:user:" + bobID, Groups: []string{"system:authenticated"}}
		d, err := dynamic.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		bob := d.Resource(v1alpha1.ProfileResource)
		if l, err := bob.List(bg(t), metav1.ListOptions{}); err != nil || len(l.Items) == 0 {
			t.Fatalf("Bob lists the profiles: %v", err)
		}
		u, err := bob.Get(bg(t), "repo-rw", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		u.SetResourceVersion("")
		u.SetName("t139-bob")
		if _, err := bob.Create(bg(t), u, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}); !apierrors.IsForbidden(err) {
			t.Errorf("Bob creates one: %v, want forbidden", err)
		}
	})
}
