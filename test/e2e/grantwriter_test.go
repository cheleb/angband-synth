//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/agent"
)

// Phase 8, step 13b: angband-api writes the users' grants (decision 33), after asking GitHub; a user reads and deletes
// them, no more. Its admission policy holds it to a user's namespace and one repository per App secret.
func TestGrantWriter(t *testing.T) {
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	aliceNS := "angband-u-" + aliceID
	_, short, _ := strings.Cut(E.repo, "/")
	as := func(who string, groups ...string) dynamic.NamespaceableResourceInterface {
		cfg := rest.CopyConfig(E.cfg)
		cfg.Impersonate = rest.ImpersonationConfig{UserName: who, Groups: append(groups, "system:authenticated")}
		d, err := dynamic.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return d.Resource(agent.GrantGVR)
	}
	exp := time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339)
	grant := func(ns, user string, repos ...any) *unstructured.Unstructured {
		labels := map[string]any{"angband.io/created-by": "angband-api"}
		if user != "" {
			labels["angband.io/user"] = user
		}
		spec := map[string]any{"secrets": []any{"GITHUB_APP_RW"}, "hosts": []any{"api.github.com"}, "expiresAt": exp}
		if repos != nil {
			spec["scopes"] = map[string]any{"GITHUB_APP_RW": map[string]any{"repositories": repos}}
		}
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
			"metadata": map[string]any{"name": "t143", "namespace": ns, "labels": labels}, "spec": spec}}
	}
	dry := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}

	t.Run("T143a a user can't write a grant", func(t *testing.T) {
		_, err := as("angband:user:"+aliceID).Namespace(aliceNS).Create(bg(t), grant(aliceNS, aliceID, short), dry)
		if !apierrors.IsForbidden(err) {
			t.Errorf("Alice creates a grant in her namespace: %v, want forbidden", err)
		}
	})

	t.Run("T143b up and extend through the API still work: the API writes the grant", func(t *testing.T) {
		const name = "t143b"
		t.Cleanup(func() { agentDown(t, alice.ns, name) })
		if r := alice.run(t, "", "up", E.repo, "--name", name, "--ttl", "5m"); r.code != 0 {
			t.Fatalf("up: %s", r)
		}
		if r := alice.run(t, "", "extend", name, "--ttl", "10m"); r.code != 0 {
			t.Errorf("extend: %s", r)
		}
		g, err := E.dyn.Resource(agent.GrantGVR).Namespace(aliceNS).Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if l := g.GetLabels(); l["angband.io/created-by"] != "angband-api" || l["angband.io/user"] != aliceID {
			t.Errorf("the grant's labels: %v", l)
		}
		if o := g.GetOwnerReferences(); len(o) != 1 || o[0].Name != "agent-"+name {
			t.Errorf("the grant's owner: %v", o)
		}
	})

	t.Run("T143c the API's admission policy: a user's namespace, one repository", func(t *testing.T) {
		itself := as("system:serviceaccount:"+apiNS+":angband-api", "system:serviceaccounts", "system:serviceaccounts:"+apiNS)
		if _, err := itself.Namespace(aliceNS).Create(bg(t), grant(aliceNS, aliceID, short), dry); err != nil {
			t.Errorf("the control, one repository in Alice's namespace: %v", err)
		}
		for what, c := range map[string]struct {
			g    *unstructured.Unstructured
			want string
		}{
			"the shared namespace":   {grant(E.ns, aliceID, short), "only in a user's namespace"},
			"two repositories":       {grant(aliceNS, aliceID, short, "other"), "a scope other than one repository"},
			"no scope":               {grant(aliceNS, aliceID), "a GitHub App secret without a scope"},
			"Bob's label in Alice's": {grant(aliceNS, bobID, short), "the user label is the namespace's"},
		} {
			_, err := itself.Namespace(c.g.GetNamespace()).Create(bg(t), c.g, dry)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want %q", what, err, c.want)
			}
		}
	})
}
