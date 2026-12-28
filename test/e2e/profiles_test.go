//go:build e2e

package e2e

import (
	"context"
	nethttp "net/http"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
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
		// Not agent.ConfigVersion: the code reads a new format before the chart writes it.
		if v, _ := raw["version"].(float64); v < 5 || v > agent.ConfigVersion || raw["profiles"] != nil {
			t.Errorf("the ConfigMap: version %v, profiles %v; want version 5 to %d and none", raw["version"], raw["profiles"], agent.ConfigVersion)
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
			"a harness the cluster hasn't": {map[string]any{"harness": "nobodys", "hosts": []any{"github.com"}}, "nobodys is none"},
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

// Phase 8, step 12b: an admin declares a profile through angband-api (T140).
func TestAPIProfiles(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it declares a repository the fake GitHub has")
	}
	c := apiConnect(t)
	_, _ = chartUser(t, "e2e-alice", aliceID)
	_, _ = chartUser(t, "e2e-bob", bobID)
	aliceTok := c.token(t, "e2e-alice", aliceID)
	bobTok := c.token(t, "e2e-bob", bobID)
	const name, other = "t140", "t140-triggers"
	bobNS := "angband-u-" + bobID
	bobAgents := &agent.Client{KC: E.kc, Dyn: E.dyn, REST: E.cfg, Namespace: bobNS}
	profiles := E.dyn.Resource(v1alpha1.ProfileResource)
	t.Cleanup(func() {
		ctx := context.WithoutCancel(t.Context())
		_ = bobAgents.Down(ctx, name, false)
		_ = E.dyn.Resource(v1alpha1.RepositoryResource).Delete(ctx, "angband-e2e.t140", metav1.DeleteOptions{})
		_ = profiles.Delete(ctx, name, metav1.DeleteOptions{})
		_ = profiles.Delete(ctx, other, metav1.DeleteOptions{})
	})
	declaration := map[string]any{"secrets": []string{"GITHUB_APP_RW"}, "repositoryScoped": []string{"GITHUB_APP_RW"},
		"hosts": []string{"github.com", "api.github.com"}, "env": []map[string]string{{"name": "GH_TOKEN", "placeholder": "ANGBAND_PH_GITHUB_APP_RW"}, {"name": "GITHUB_TOKEN", "placeholder": "ANGBAND_PH_GITHUB_APP_RW"}}}

	t.Run("T140a Alice declares a profile; Bob starts an agent with it, which reaches its hosts and no other", func(t *testing.T) {
		r := c.call(t, nethttp.MethodPut, "/profiles/"+name, aliceTok, declaration)
		if p := decode[gen.Profile](t, r); r.code != nethttp.StatusOK || p.DeclaredBy == nil || *p.DeclaredBy != "e2e-alice" {
			t.Fatalf("declare: %s", r)
		}
		pv := decode[gen.Providers](t, c.call(t, nethttp.MethodGet, "/providers", bobTok, nil))
		if !slices.Contains(pv.Hosts, "httpbin.org") || pv.Secrets == nil || !slices.Contains(*pv.Secrets, "GITHUB_APP_RW") {
			t.Errorf("the providers: %+v", pv)
		}
		code, evs := c.upStream(t, bobTok, name, gen.AgentStart{Repository: E.repo, Profile: new(name), TtlSeconds: new(1200)})
		if code != nethttp.StatusOK || len(evs) == 0 || evs[len(evs)-1].name != "done" {
			t.Fatalf("Bob's agent: %d %v", code, evs)
		}
		pod := agent.StatefulSetName(name) + "-0"
		_, repo, _ := strings.Cut(E.repo, "/")
		if r := E.shIn(t, bobNS, pod, `git -C `+agent.WorkspaceDir+`/`+repo+` rev-parse HEAD`); r.exit != 0 {
			t.Errorf("its clone (github.com): %+v", r)
		}
		E.expectDeny(t, E.curlIn(t, bobNS, pod, "https://httpbin.org/get"), name, "host httpbin.org not allowed")
	})

	t.Run("T140b Bob declares and removes none", func(t *testing.T) {
		if r := c.call(t, nethttp.MethodPut, "/profiles/t140-bob", bobTok, declaration); r.code != nethttp.StatusForbidden {
			t.Errorf("declare: %s", r)
		}
		if r := c.call(t, nethttp.MethodDelete, "/profiles/"+name, bobTok, nil); r.code != nethttp.StatusForbidden {
			t.Errorf("remove: %s", r)
		}
	})

	t.Run("T140c refused, in words: a host no provider has, the configuration's, one a trigger uses", func(t *testing.T) {
		bad := map[string]any{"hosts": []string{"github.com", "exfiltrate.example.com"}}
		if r := c.call(t, nethttp.MethodPut, "/profiles/"+name, aliceTok, bad); r.code != nethttp.StatusBadRequest || !strings.Contains(r.String(), "exfiltrate.example.com") {
			t.Errorf("a host: %s", r)
		}
		if r := c.call(t, nethttp.MethodPut, "/profiles/repo-rw", aliceTok, declaration); r.code != nethttp.StatusConflict {
			t.Errorf("the configuration's: %s", r)
		}
		// A repository whose trigger names it: not watched (it isn't usable by triggers), but it counts.
		repo := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "Repository",
			"metadata": map[string]any{"name": "angband-e2e.t140"},
			"spec":     map[string]any{"repository": "angband-e2e/t140", "triggers": []any{map[string]any{"label": "angband:t140", "command": []any{"true"}, "profile": name}}}}}
		if _, err := E.dyn.Resource(v1alpha1.RepositoryResource).Create(bg(t), repo, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if r := c.call(t, nethttp.MethodDelete, "/profiles/"+name, aliceTok, nil); r.code != nethttp.StatusConflict || !strings.Contains(r.String(), "angband-e2e/t140") {
			t.Errorf("one a trigger uses: %s", r)
		}
		if err := E.dyn.Resource(v1alpha1.RepositoryResource).Delete(bg(t), "angband-e2e.t140", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if r := c.call(t, nethttp.MethodDelete, "/profiles/"+name, aliceTok, nil); r.code != nethttp.StatusNoContent {
			t.Errorf("removed: %s", r)
		}
	})

	t.Run("T140d one triggers may use widens the runs' limits, as angband-users writes them", func(t *testing.T) {
		d := map[string]any{"secrets": []string{"GITHUB_APP_RO"}, "repositoryScoped": []string{"GITHUB_APP_RO"}, "hosts": []string{"api.github.com"}, "triggers": true}
		if r := c.call(t, nethttp.MethodPut, "/profiles/"+other, aliceTok, d); r.code != nethttp.StatusOK {
			t.Fatalf("declare: %s", r)
		}
		limits := func() string {
			cm, err := E.kc.CoreV1().ConfigMaps(E.ns).Get(bg(t), "angband-controller-limits", metav1.GetOptions{})
			if err != nil {
				return ""
			}
			return cm.Data["secrets"]
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return slices.Contains(strings.Split(limits(), ","), "GITHUB_APP_RO") }) {
			t.Errorf("the runs' limits: %q", limits())
		}
		if r := c.call(t, nethttp.MethodDelete, "/profiles/"+other, aliceTok, nil); r.code != nethttp.StatusNoContent {
			t.Fatalf("remove: %s", r)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return !slices.Contains(strings.Split(limits(), ","), "GITHUB_APP_RO") }) {
			t.Errorf("the runs' limits, once it's gone: %q", limits())
		}
	})
}
