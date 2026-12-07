package chart

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// Every kind the chart renders must be allowed by the AppProject (deploy/argocd/project.yaml), or ArgoCD refuses the
// whole sync. The cache's PersistentVolumeClaim wasn't, and every sync to OrbStack failed from #45 on, unseen: the
// end-to-end tests install with Helm, not ArgoCD.
func TestArgoCDProjectAllowsEveryKind(t *testing.T) {
	b, err := os.ReadFile("../../deploy/argocd/project.yaml")
	if err != nil {
		t.Fatal(err)
	}
	type gk struct {
		Group string `json:"group"`
		Kind  string `json:"kind"`
	}
	var p struct {
		Spec struct {
			Cluster    []gk `json:"clusterResourceWhitelist"`
			Namespaced []gk `json:"namespaceResourceWhitelist"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	if len(files) == 0 {
		t.Fatal("no values files")
	}
	seen := map[gk]bool{}
	for _, f := range files {
		for _, o := range renderRaw(t, f) {
			api, _ := o["apiVersion"].(string)
			group, _, found := cutLast(api)
			if !found {
				group = ""
			}
			k := gk{Group: group, Kind: o["kind"].(string)}
			ns, _ := dig(o, "metadata", "namespace").(string)
			allowed := p.Spec.Cluster
			if ns != "" {
				allowed = p.Spec.Namespaced
			}
			if !slices.Contains(allowed, k) && !seen[k] {
				t.Errorf("%s: %s/%s (namespaced: %v) isn't allowed by the AppProject angband", filepath.Base(f), k.Group, k.Kind, ns != "")
			}
			seen[k] = true
		}
	}
	// The control: the test does see the kinds it checks.
	for _, k := range []gk{{"apps", "Deployment"}, {"", "PersistentVolumeClaim"}, {"trust.cert-manager.io", "Bundle"}} {
		if !seen[k] {
			t.Errorf("control: no %s/%s rendered", k.Group, k.Kind)
		}
	}
}

// cutLast splits "group/version" at its last slash; "v1" has no group.
func cutLast(apiVersion string) (group, version string, found bool) {
	for i := len(apiVersion) - 1; i >= 0; i-- {
		if apiVersion[i] == '/' {
			return apiVersion[:i], apiVersion[i+1:], true
		}
	}
	return "", apiVersion, false
}

// ArgoCD must never delete a namespace (and the hand-made Secrets in it) or the cache's volume: not when the
// Application is deleted (Delete=false), and not when a sync prunes them after they left git (Prune=false). The rename
// of the namespaces showed Delete=false alone doesn't stop a prune: ArgoCD deleted the old namespaces with everything
// in them.
func TestArgoCDKeepsNamespacesAndVolumes(t *testing.T) {
	files, _ := filepath.Glob("../../deploy/values/*.yaml")
	n := 0
	for _, f := range files {
		for _, o := range renderRaw(t, f) {
			kind := o["kind"].(string)
			if kind != "Namespace" && kind != "PersistentVolumeClaim" {
				continue
			}
			n++
			opts, _ := dig(o, "metadata", "annotations", "argocd.argoproj.io/sync-options").(string)
			for _, want := range []string{"Delete=false", "Prune=false"} {
				if !slices.Contains(strings.Split(opts, ","), want) {
					t.Errorf("%s: %s %v: sync-options %q lack %s", filepath.Base(f), kind, dig(o, "metadata", "name"), opts, want)
				}
			}
		}
	}
	if n == 0 {
		t.Fatal("control: no Namespace or PersistentVolumeClaim rendered")
	}
}
