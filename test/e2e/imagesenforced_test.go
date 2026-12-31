//go:build e2e

package e2e

import (
	"context"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// enforceImages turns agents.images.enforce on, as the chart writes it, until the test ends: in the shared ConfigMap,
// which angband-users copies into each user's namespace. Off in this cluster's values: other tests run images that break
// the contract on purpose.
func (e *env) enforceImages(t *testing.T, namespaces ...string) {
	t.Helper()
	cms := e.kc.CoreV1().ConfigMaps(e.ns)
	cm, err := cms.Get(bg(t), agent.ConfigMapName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	orig := cm.Data[agent.ConfigKey]
	set := func(ctx context.Context, data string) error {
		cur, err := cms.Get(ctx, agent.ConfigMapName, metav1.GetOptions{})
		if err != nil {
			return err
		}
		cur.Data[agent.ConfigKey] = data
		_, err = cms.Update(ctx, cur, metav1.UpdateOptions{})
		return err
	}
	copied := func(data string) bool {
		return eventually(30*time.Second, 500*time.Millisecond, func() bool {
			for _, ns := range namespaces {
				c, err := e.kc.CoreV1().ConfigMaps(ns).Get(context.Background(), agent.ConfigMapName, metav1.GetOptions{})
				if err != nil || c.Data[agent.ConfigKey] != data {
					return false
				}
			}
			return true
		})
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(orig), &doc); err != nil {
		t.Fatal(err)
	}
	doc["version"], doc["images"] = 7, map[string]any{"enforce": true}
	b, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := set(context.Background(), orig); err != nil || !copied(orig) {
			t.Errorf("the agents' defaults not restored: %v", err)
		}
	})
	if err := set(bg(t), string(b)); err != nil || !copied(string(b)) {
		t.Fatalf("the rule on images didn't reach the users' namespaces: %v", err)
	}
}

// Agents run listed images only, where the cluster says so (plans/agent-image-list.md, step B): at a start, for a run,
// and when a profile is saved; an agent there already goes on (T169).
func TestImagesEnforced(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the images are the tests' own")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	aliceTok := c.token(t, "e2e-alice", aliceID)
	const name, unlisted, added = "t169", "t169-unlisted", "angband-e2e-agent-added:e2e"
	images, profiles := E.dyn.Resource(v1alpha1.AgentImageResource), E.dyn.Resource(v1alpha1.ProfileResource)
	forget := func() {
		_ = profiles.Delete(context.Background(), unlisted, metav1.DeleteOptions{})
		full, _ := agent.FullImage(added)
		_ = images.Delete(context.Background(), agent.ImageObjectName(full), metav1.DeleteOptions{})
	}
	forget()
	t.Cleanup(forget)
	declaration := func(image, harness string) map[string]any {
		return map[string]any{"image": image, "harness": harness, "secrets": []string{"GITHUB_APP_RW"}, "repositoryScoped": []string{"GITHUB_APP_RW"},
			"hosts": []string{"github.com", "api.github.com"}, "env": []map[string]string{{"name": "GH_TOKEN", "placeholder": "ANGBAND_PH_GITHUB_APP_RW"},
				{"name": "GITHUB_TOKEN", "placeholder": "ANGBAND_PH_GITHUB_APP_RW"}}}
	}
	declare := func(t *testing.T, image, harness string) apiResp {
		t.Helper()
		return c.call(t, nethttp.MethodPut, "/profiles/"+unlisted, aliceTok, declaration(image, harness))
	}
	// Before the rule: any image may be a profile's.
	if r := declare(t, added, "claude"); r.code != nethttp.StatusOK {
		t.Fatalf("a profile on an image that isn't listed, nothing enforced: %s", r)
	}
	t.Cleanup(func() { agentDown(t, alice.ns, name) })
	if r := alice.run(t, "", "up", E.repo, "--name", name, "--profile", unlisted, "--ttl", "10m"); r.code != 0 {
		t.Fatalf("its agent: %s", r)
	}
	E.enforceImages(t, alice.ns)
	run := func() error {
		cl := &agent.Client{KC: E.kc, Dyn: E.dyn, REST: E.cfg, Namespace: alice.ns}
		owner, repo, _ := strings.Cut(E.repo, "/")
		_, err := cl.StartRun(bg(t), agent.RunOptions{Owner: owner, Repo: repo, Profile: unlisted, Command: []string{"true"}, Deadline: time.Minute})
		return err
	}

	t.Run("T169a an image that isn't listed: no new agent, no run, no profile; the list says which profiles", func(t *testing.T) {
		if r := alice.run(t, "", "up", E.repo, "--name", "t169-new", "--profile", unlisted); r.code == 0 || !strings.Contains(r.stderr, "isn't one agents may run") {
			t.Errorf("up: %s", r)
		}
		if _, err := E.dyn.Resource(agentGrantGVR).Namespace(alice.ns).Get(bg(t), "t169-new", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("its grant: %v, want none", err)
		}
		if err := run(); err == nil || !strings.Contains(err.Error(), "isn't one agents may run") {
			t.Errorf("a run: %v", err)
		}
		if r := declare(t, added, "claude"); r.code != nethttp.StatusBadRequest || !strings.Contains(r.String(), "isn't one agents may run") {
			t.Errorf("the profile, saved again: %s", r)
		}
		l := decode[gen.AgentImageList](t, c.call(t, nethttp.MethodGet, "/agent-images", aliceTok, nil))
		if !l.Enforced || len(l.Unlisted) != 1 || l.Unlisted[0].Profiles[0] != unlisted {
			t.Errorf("the list: enforced %v, unlisted %+v", l.Enforced, l.Unlisted)
		}
	})

	t.Run("T169b the agent that was there goes on: up again is harmless", func(t *testing.T) {
		if r := alice.run(t, "", "up", E.repo, "--name", name, "--profile", unlisted, "--ttl", "10m"); r.code != 0 {
			t.Errorf("up again: %s", r)
		}
	})

	t.Run("T169c a listed image that can't, or without the harness: refused, saying why", func(t *testing.T) {
		for profile, want := range map[string]string{"broken-contract": "declares no agent image contract", "version-1": "names no harness",
			"harness-missing": "hasn't the harness claude: it has antigravity"} {
			if r := alice.run(t, "", "up", E.repo, "--name", "t169-new", "--profile", profile); r.code == 0 || !strings.Contains(r.stderr, want) {
				t.Errorf("%s: %s, want %q", profile, r, want)
			}
		}
		if r := declare(t, "angband-e2e-agent-harness-antigravity:e2e", "claude"); r.code != nethttp.StatusBadRequest || !strings.Contains(r.String(), "hasn't the harness claude") {
			t.Errorf("a profile on it: %s", r)
		}
	})

	t.Run("T169d added, it runs agents, with either of its harnesses", func(t *testing.T) {
		if r := alice.run(t, "", "images", "add", added); r.code != 0 {
			t.Fatalf("added: %s", r)
		}
		for _, h := range []string{"antigravity", "claude"} {
			if r := declare(t, added, h); r.code != nethttp.StatusOK {
				t.Errorf("a profile on %s: %s", h, r)
			}
		}
		t.Cleanup(func() { agentDown(t, alice.ns, "t169-new") })
		if r := alice.run(t, "", "up", E.repo, "--name", "t169-new", "--profile", unlisted, "--ttl", "10m"); r.code != 0 {
			t.Errorf("up: %s", r)
		}
		if r := alice.run(t, "", "images", "remove", added, "--yes"); r.code == 0 || !strings.Contains(r.stderr, "is the image of "+unlisted) {
			t.Errorf("removed while a profile names it: %s", r)
		}
	})
}

// What kubectl can't put in a Profile either: angband-api's own checks, in the admission policy (T170).
func TestProfilesPolicyCredentials(t *testing.T) {
	create := func(spec map[string]any) error {
		_, err := E.dyn.Resource(v1alpha1.ProfileResource).Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "Profile",
			"metadata": map[string]any{"name": "t170"}, "spec": spec}}, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
		return err
	}
	for what, x := range map[string]struct {
		spec map[string]any
		want string // "" for taken
	}{
		"the control":                    {map[string]any{"hosts": []any{"github.com", "api.anthropic.com"}}, ""},
		"its own harness's host":         {map[string]any{"harness": "antigravity", "hosts": []any{"generativelanguage.googleapis.com"}}, ""},
		"a credential's secret":          {map[string]any{"hosts": []any{"github.com"}, "secrets": []any{"ANTHROPIC_FEDERATED"}}, "is chosen for each agent"},
		"a credential's variable":        {map[string]any{"hosts": []any{"github.com"}, "env": []any{map[string]any{"name": "GEMINI_API_KEY", "placeholder": "ANGBAND_PH_GITHUB_APP_RW"}}}, "are set with it"},
		"another harness's host":         {map[string]any{"hosts": []any{"github.com", "generativelanguage.googleapis.com"}}, "the harness claude does not use"},
		"claude's, on the other harness": {map[string]any{"harness": "antigravity", "hosts": []any{"api.anthropic.com"}}, "the harness antigravity does not use"},
	} {
		err := create(x.spec)
		if (err == nil) != (x.want == "") || err != nil && !strings.Contains(err.Error(), x.want) {
			t.Errorf("T170 %s: %v, want %q", what, err, x.want)
		}
	}
}
