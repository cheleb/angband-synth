//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// Step 17 (plans/catalog-free-organizations.md): the e2e catalog has no installation and no Anthropic organization of
// its own (17c). The first organization is a GitHubInstallation like org-b, each linked to its AnthropicOrganization,
// each agent's tokens its repository's organization's (T157a); a grant naming no repository gets none, saying why
// (T157b); a catalog with IDs again (the rollback) is spent by such a grant, as before (T157c).
func TestCatalogWithoutAnthropicIDs(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake's second organization and org-b")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	aliceNS := agent.UserNamespace(aliceID)
	orgs := E.dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	const second = "t157-second"
	forget := func() { _ = orgs.Delete(context.Background(), second, metav1.DeleteOptions{}) }
	forget()
	t.Cleanup(forget)
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")
	if _, err := orgs.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1",
		"kind": "AnthropicOrganization", "metadata": map[string]any{"name": second},
		"spec": map[string]any{"organizationId": "e2e-org-0002", "federationRuleId": "fdrl_e2etest0002"}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := E.dyn.Resource(installationGVR).Patch(bg(t), "org-b", types.MergePatchType,
		[]byte(`{"spec":{"anthropic":"`+second+`"}}`), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if !eventually(30*time.Second, 500*time.Millisecond, func() bool {
		return E.anthropicAccepted(t, second) == "True/Valid" && E.installationAccepted(t, "org-b") == "True/Valid"
	}) {
		t.Fatalf("%s: %q, org-b's installation: %q", second, E.anthropicAccepted(t, second), E.installationAccepted(t, "org-b"))
	}
	owner, _, _ := strings.Cut(E.repo, "/")
	t.Cleanup(func() { restoreFederated(t) })
	if _, err := E.dyn.Resource(userGVR).Patch(bg(t), aliceID, types.MergePatchType,
		fmt.Appendf(nil, `{"spec":{"federated":{%q:{"agents":true},"org-b":{"agents":true}}}}`, strings.ToLower(owner)), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	// organization is the Anthropic organization the fake says the agent's federated token is from.
	organization := func(t *testing.T, name string) string {
		t.Helper()
		h := E.curlIn(t, aliceNS, agent.PodName(name), fmt.Sprintf(`-m 30 -H "Authorization: Bearer $ANTHROPIC_AUTH_TOKEN" -H '%s' `+
			`-H 'content-type: application/json' -d '{"model":"m","messages":[]}' https://api.anthropic.com/v1/messages/count_tokens`, anthropicVersion))
		var out struct {
			Organization string `json:"organization"`
		}
		if h.code != 200 || json.Unmarshal([]byte(h.body), &out) != nil {
			return fmt.Sprintf("%d %s", h.code, h.body)
		}
		return out.Organization
	}
	for name, repo := range map[string]string{"t157a": E.repo, "t157b": "org-b/angband-spike"} {
		t.Cleanup(func() { agentDown(t, aliceNS, name) })
		if r := alice.run(t, "", "up", repo, "--name", name, "--ttl", "10m", "--anthropic", "federated"); r.code != 0 {
			t.Fatalf("up %s: %s", repo, r)
		}
	}
	wait := func(t *testing.T, ns, name, want string) {
		t.Helper()
		var got string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got = E.acceptedIn(t, ns, name); return got == want }) {
			t.Errorf("%s/%s: %s, want %s", ns, name, got, want)
		}
	}

	first := strings.ToLower(owner)
	t.Run("T157a the first organization is an object like org-b: each agent's tokens its own organization's", func(t *testing.T) {
		if got := E.installationAccepted(t, first); got != "True/Valid" {
			t.Errorf("%s's GitHubInstallation: %s", first, got)
		}
		wait(t, aliceNS, "t157a", "True/Valid")
		wait(t, aliceNS, "t157b", "True/Valid")
		for name, want := range map[string]string{"t157a": "e2e-org-0001", "t157b": "e2e-org-0002"} {
			var got string
			eventually(30*time.Second, time.Second, func() bool { got = organization(t, name); return got == want })
			if got != want {
				t.Errorf("%s: its token is from %q, want %s", name, got, want)
			}
		}
	})

	grants := E.dyn.Resource(agentGrantGVR).Namespace(E.ns)
	annotate := func(t *testing.T, repo any) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{"angband.io/repo": repo}}})
		if _, err := grants.Patch(bg(t), "spike-4", types.MergePatchType, b, metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { annotate(t, E.repo) })
	t.Run("T157b a grant naming no repository: no Anthropic organization, saying why", func(t *testing.T) {
		annotate(t, nil)
		wait(t, E.ns, "spike-4", "False/NoRepository")
		annotate(t, E.repo)
		wait(t, E.ns, "spike-4", "True/Valid")
	})

	t.Run("T157c the rollback: a catalog with IDs of its own is spent by a grant naming no repository", func(t *testing.T) {
		restore := E.editCatalog(t, func(secrets map[string]any) {
			src := source(secrets, "ANTHROPIC_FEDERATED")
			src["federationRuleId"], src["organizationId"], src["workspaceId"] = "fdrl_e2etest0001", "e2e-org-0001", "wrkspc_e2etest01"
		})
		defer restore()
		annotate(t, nil)
		wait(t, E.ns, "spike-4", "True/Valid")
		annotate(t, E.repo)
	})
}
