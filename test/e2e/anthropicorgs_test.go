//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// Step 16a (plans/anthropic-organizations.md): Anthropic organizations, checked by angband-authz with one token
// exchange each, against the fake's second organization (FAKE_FEDERATIONS) and a rule it doesn't know (T154).
func TestAnthropicOrganizations(t *testing.T) {
	orgs := E.dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	const second, unknown = "t154-second", "t154-unknown"
	forget := func() {
		for _, n := range []string{second, unknown} {
			_ = orgs.Delete(bg(t), n, metav1.DeleteOptions{})
		}
	}
	forget()
	t.Cleanup(forget)
	create := func(t *testing.T, name, rule, org string) {
		t.Helper()
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AnthropicOrganization",
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"organizationId": org, "federationRuleId": rule, "workspaceId": "wrkspc_e2etest02"}}}
		if _, err := orgs.Create(bg(t), u, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	accepted := func(t *testing.T, name string) (state, message string) {
		t.Helper()
		u, err := orgs.Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			return "", err.Error()
		}
		conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
		for _, c := range conds {
			if m, ok := c.(map[string]any); ok && m["type"] == "Accepted" && m["observedGeneration"] == u.GetGeneration() {
				return fmt.Sprintf("%v/%v", m["status"], m["reason"]), fmt.Sprint(m["message"])
			}
		}
		return "", ""
	}

	t.Run("T154a an organization whose rule trusts the cluster: Valid; one the fake doesn't know: Refused, saying why", func(t *testing.T) {
		create(t, second, "fdrl_e2etest0002", "e2e-org-0002")
		create(t, unknown, "fdrl_e2etest0099", "e2e-org-0002")
		var got, why string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, _ = accepted(t, second); return got != "" }) || got != "True/Valid" {
			t.Errorf("%s: %q, want True/Valid", second, got)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, why = accepted(t, unknown); return got != "" }) ||
			got != "False/Refused" || !strings.Contains(why, "unknown federation rule") {
			t.Errorf("%s: %q (%s), want False/Refused with the fake's answer", unknown, got, why)
		}
	})

	t.Run("T154b changed to the fake's rule, it's checked again: Valid", func(t *testing.T) {
		u, err := orgs.Get(bg(t), unknown, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_ = unstructured.SetNestedField(u.Object, "fdrl_e2etest0002", "spec", "federationRuleId")
		if _, err := orgs.Update(bg(t), u, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		var got string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, _ = accepted(t, unknown); return got == "True/Valid" }) {
			t.Errorf("%s after the change: %q, want True/Valid", unknown, got)
		}
	})

	t.Run("T154c the API's admins can't create an organization linked; an operator links any", func(t *testing.T) {
		const owner = "t154-link"
		E.deleteInstallation(t, owner)
		t.Cleanup(func() { E.deleteInstallation(t, owner) })
		cfg := rest.CopyConfig(E.cfg)
		cfg.Impersonate = rest.ImpersonationConfig{UserName: "angband:user:" + aliceID, Groups: []string{"system:authenticated"}}
		d, err := dynamic.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		inst := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation",
			"metadata": map[string]any{"name": owner, "labels": map[string]any{"angband.io/created-by": "angband-api"}},
			"spec": map[string]any{"owner": owner, "clientId": "Iv23.t154", "anthropic": second,
				"signer": map[string]any{"transit": map[string]any{"key": "github-app-e2e_" + owner}}}}}
		_, err = d.Resource(installationGVR).Create(bg(t), inst, metav1.CreateOptions{})
		if !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "nor Anthropic organization") {
			t.Fatalf("Alice creates one linked: %v, want refused by the policy", err)
		}
		unstructured.RemoveNestedField(inst.Object, "spec", "anthropic")
		if _, err := d.Resource(installationGVR).Create(bg(t), inst, metav1.CreateOptions{}); err != nil {
			t.Fatalf("Alice creates one unlinked: %v", err)
		}
		// A patch, as angband-api writes (the admins may patch, not update): the link alone (16c, T156), never with
		// anything else.
		both := []byte(`{"spec":{"anthropic":"` + second + `","installationId":"99"}}`)
		if _, err := d.Resource(installationGVR).Patch(bg(t), owner, types.MergePatchType, both, metav1.PatchOptions{}); !apierrors.IsInvalid(err) {
			t.Errorf("Alice links it and sets its installation at once: %v, want refused by the policy", err)
		}
		link := []byte(`{"spec":{"anthropic":"` + second + `"}}`)
		if _, err := E.dyn.Resource(installationGVR).Patch(bg(t), owner, types.MergePatchType, link, metav1.PatchOptions{}); err != nil {
			t.Errorf("an operator links it: %v", err)
		}
	})
}

// Step 16b (plans/anthropic-organizations.md, decision 4): a grant's federated tokens are its repository's
// organization's Anthropic organization: the first organization's link for its own, org-b's for org-b's, none when
// unlinked (T155). Alice, who writes both angband-spike repositories, is granted the organization's access on both.
func TestAnthropicOrganizationOfRepository(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake's second organization and org-b")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	aliceNS := agent.UserNamespace(aliceID)
	orgs := E.dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	const second = "t155-second"
	forget := func() { _ = orgs.Delete(context.Background(), second, metav1.DeleteOptions{}) }
	forget()
	t.Cleanup(forget)
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AnthropicOrganization",
		"metadata": map[string]any{"name": second},
		"spec":     map[string]any{"organizationId": "e2e-org-0002", "federationRuleId": "fdrl_e2etest0002"}}}
	if _, err := orgs.Create(bg(t), u, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	link := func(t *testing.T, to string) {
		t.Helper()
		p := `{"spec":{"anthropic":null}}`
		if to != "" {
			p = `{"spec":{"anthropic":"` + to + `"}}`
		}
		if _, err := E.dyn.Resource(installationGVR).Patch(bg(t), "org-b", types.MergePatchType, []byte(p), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		var got string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got = E.installationAccepted(t, "org-b"); return got == "True/Valid" }) {
			t.Fatalf("org-b's installation, linked to %q: %q", to, got)
		}
	}
	link(t, second)
	top := t
	owner, _, _ := strings.Cut(E.repo, "/")
	t.Cleanup(func() { restoreFederated(t) })
	if _, err := E.dyn.Resource(userGVR).Patch(bg(t), aliceID, types.MergePatchType,
		fmt.Appendf(nil, `{"spec":{"federated":{%q:{"agents":true,"runs":true},"org-b":{"agents":true}}}}`, strings.ToLower(owner)), metav1.PatchOptions{}); err != nil {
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

	t.Run("T155a each agent's federated token is its repository's organization's Anthropic organization", func(t *testing.T) {
		if got := E.installationAccepted(t, "org-b"); got != "True/Valid" {
			t.Fatalf("org-b's installation: %q", got)
		}
		for name, c := range map[string]struct{ repo, want string }{
			"t155a": {E.repo, "e2e-org-0001"},                // the first organization's link
			"t155b": {"org-b/angband-spike", "e2e-org-0002"}, // org-b's link
		} {
			top.Cleanup(func() { agentDown(top, aliceNS, name) }) // T155b uses them
			if r := alice.run(t, "", "up", c.repo, "--name", name, "--ttl", "10m", "--anthropic", "federated"); r.code != 0 {
				t.Fatalf("up %s: %s", c.repo, r)
			}
			var got string
			eventually(30*time.Second, time.Second, func() bool { got = organization(t, name); return got == c.want })
			if got != c.want {
				t.Errorf("%s on %s: its token is from %q, want %s", name, c.repo, got, c.want)
			}
		}
	})

	t.Run("T155b org-b unlinked: its agent's grant isn't accepted, saying why; linked again, it is", func(t *testing.T) {
		link(t, "")
		var got string
		eventually(30*time.Second, 500*time.Millisecond, func() bool { got = E.acceptedIn(t, aliceNS, "t155b"); return got == "False/NoAnthropicOrganization" })
		if got != "False/NoAnthropicOrganization" {
			t.Errorf("t155b, org-b unlinked: %s", got)
		}
		if got := E.acceptedIn(t, aliceNS, "t155a"); got != "True/Valid" {
			t.Errorf("t155a, on the first organization: %s", got)
		}
		link(t, second)
		eventually(30*time.Second, 500*time.Millisecond, func() bool { got = E.acceptedIn(t, aliceNS, "t155b"); return got == "True/Valid" })
		if got != "True/Valid" {
			t.Errorf("t155b, linked again: %s", got)
		}
		if got := organization(t, "t155b"); got != "e2e-org-0002" {
			t.Errorf("t155b, linked again: its token is from %q", got)
		}
	})
}

// linkedOrganization makes an organization Angband knows, by hand (a GitHubInstallation, never accepted: GitHub
// doesn't know it), linked to an Anthropic organization with the fake's second rule, accepted: where an admin may
// grant the organization's access (step 16c). Both go at the test's end.
func (e *env) linkedOrganization(t *testing.T, owner, anthropic string) {
	t.Helper()
	orgs := e.dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	_ = orgs.Delete(bg(t), anthropic, metav1.DeleteOptions{})
	if _, err := orgs.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1",
		"kind": "AnthropicOrganization", "metadata": map[string]any{"name": anthropic},
		"spec": map[string]any{"organizationId": "e2e-org-0002", "federationRuleId": "fdrl_e2etest0002"}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = orgs.Delete(context.Background(), anthropic, metav1.DeleteOptions{}) })
	e.installation(t, owner, "Iv1.e2e"+owner, "1"+fmt.Sprint(len(owner)), "github-app-e2e_"+owner)
	link := []byte(`{"spec":{"anthropic":"` + anthropic + `"}}`)
	if _, err := e.dyn.Resource(installationGVR).Patch(bg(t), owner, types.MergePatchType, link, metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return e.anthropicAccepted(t, anthropic) == "True/Valid" }) {
		t.Fatalf("%s: %q, want True/Valid", anthropic, e.anthropicAccepted(t, anthropic))
	}
}

// firstAnthropic is the AnthropicOrganization the test repository's organization is linked to (step 17: e2e on kind).
func (e *env) firstAnthropic(t *testing.T) string {
	t.Helper()
	owner, _, _ := strings.Cut(e.repo, "/")
	u, err := e.dyn.Resource(installationGVR).Get(bg(t), strings.ToLower(owner), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("%s's GitHubInstallation: %v", owner, err)
	}
	l, _, _ := unstructured.NestedString(u.Object, "spec", "anthropic")
	if l == "" {
		t.Fatalf("%s is linked to no Anthropic organization", owner)
	}
	return l
}

// editAnthropic merge-patches an AnthropicOrganization's spec, waits for its check, and returns a function putting it
// back (checked again: Valid).
func (e *env) editAnthropic(t *testing.T, name string, spec map[string]any) (restore func()) {
	t.Helper()
	res := e.dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	before, err := res.Get(bg(t), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("AnthropicOrganization %s: %v", name, err)
	}
	old, _, _ := unstructured.NestedMap(before.Object, "spec")
	patch := func(spec map[string]any) {
		b, _ := json.Marshal(map[string]any{"spec": spec})
		if _, err := res.Patch(bg(t), name, types.MergePatchType, b, metav1.PatchOptions{}); err != nil {
			t.Fatalf("AnthropicOrganization %s: %v", name, err)
		}
		eventually(30*time.Second, 500*time.Millisecond, func() bool { return e.anthropicAccepted(t, name) != "" })
	}
	patch(spec)
	return func() {
		patch(old)
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return e.anthropicAccepted(t, name) == "True/Valid" }) {
			t.Errorf("AnthropicOrganization %s restored: %s", name, e.anthropicAccepted(t, name))
		}
	}
}

// anthropicMessage is an AnthropicOrganization's Accepted condition's message, for its current generation ("" if none).
func (e *env) anthropicMessage(t *testing.T, name string) string {
	t.Helper()
	u, err := e.dyn.Resource(v1alpha1.AnthropicOrganizationResource).Get(bg(t), name, metav1.GetOptions{})
	if err != nil {
		return ""
	}
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == "Accepted" && m["observedGeneration"] == u.GetGeneration() {
			return fmt.Sprint(m["message"])
		}
	}
	return ""
}

// anthropicAccepted is an AnthropicOrganization's Accepted condition as "Status/Reason" ("" if none yet).
func (e *env) anthropicAccepted(t *testing.T, name string) string {
	t.Helper()
	u, err := e.dyn.Resource(v1alpha1.AnthropicOrganizationResource).Get(bg(t), name, metav1.GetOptions{})
	if err != nil {
		return ""
	}
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == "Accepted" && m["observedGeneration"] == u.GetGeneration() {
			return fmt.Sprintf("%v/%v", m["status"], m["reason"])
		}
	}
	return ""
}

// Step 16c (plans/anthropic-organizations.md): an admin links an organization to an Anthropic organization from the
// API (the CLI), or to none; nobody else can. Unlinked, the organization's access is refused there in words: a grant
// to a user, and an agent's start (T156).
func TestAnthropicLinksThroughTheAPI(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake's second organization and org-b")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	const ready, refused = "t156-ready", "t156-refused"
	orgs := E.dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	forget := func() {
		for _, n := range []string{ready, refused} {
			_ = orgs.Delete(context.Background(), n, metav1.DeleteOptions{})
		}
	}
	forget()
	t.Cleanup(forget)
	for name, rule := range map[string]string{ready: "fdrl_e2etest0002", refused: "fdrl_e2etest0099"} {
		if _, err := orgs.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1",
			"kind": "AnthropicOrganization", "metadata": map[string]any{"name": name},
			"spec": map[string]any{"organizationId": "e2e-org-0002", "federationRuleId": rule}}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")
	var got string
	if !eventually(30*time.Second, 500*time.Millisecond, func() bool {
		got = E.anthropicAccepted(t, ready) + " " + E.anthropicAccepted(t, refused) + " " + E.installationAccepted(t, "org-b")
		return got == "True/Valid False/Refused True/Valid"
	}) {
		t.Fatalf("the objects: %q", got)
	}
	t.Cleanup(func() { restoreFederated(t) })
	link := func(t *testing.T) string {
		t.Helper()
		u, err := E.dyn.Resource(installationGVR).Get(bg(t), "org-b", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		l, _, _ := unstructured.NestedString(u.Object, "spec", "anthropic")
		return l
	}

	t.Run("T156a Alice sees the Anthropic organizations; links org-b to a ready one, not to a refused one; unlinks it", func(t *testing.T) {
		if r := alice.run(t, "", "organizations", "anthropic"); r.code != 0 || !strings.Contains(r.stdout, ready) || !strings.Contains(r.stdout, refused) {
			t.Errorf("the list: %s", r)
		}
		if r := alice.run(t, "", "organizations", "anthropic", "org-b", refused); r.code == 0 || !strings.Contains(r.stderr, "isn't ready") || link(t) != "" {
			t.Errorf("to a refused one: %s, linked %q", r, link(t))
		}
		if r := alice.run(t, "", "organizations", "anthropic", "org-b", ready); r.code != 0 || link(t) != ready {
			t.Fatalf("to a ready one: %s, linked %q", r, link(t))
		}
		if r := alice.run(t, "", "organizations"); r.code != 0 || !strings.Contains(r.stdout, ready+" (ready)") || !strings.Contains(r.stdout, E.firstAnthropic(t)+" (ready)") ||
			strings.Contains(r.stdout, "the catalog's own installation") {
			t.Errorf("the organizations: %s", r)
		}
		if r := alice.run(t, "", "organizations", "anthropic", "org-b", "none"); r.code != 0 || link(t) != "" {
			t.Errorf("unlinked: %s, linked %q", r, link(t))
		}
	})

	t.Run("T156b Bob can't", func(t *testing.T) {
		if r := bob.run(t, "", "organizations", "anthropic", "org-b", ready); r.code == 0 || !strings.Contains(r.stderr, "only an Angband admin") || link(t) != "" {
			t.Errorf("Bob links: %s, linked %q", r, link(t))
		}
	})

	t.Run("T156c unlinked: a grant of the organization's access there, and an agent with it, refused in words", func(t *testing.T) {
		if r := alice.run(t, "", "users", "federated", "e2e-alice", "org-b", "agents"); r.code == 0 || !strings.Contains(r.stderr, "org-b is linked to no Anthropic organization") {
			t.Errorf("a grant on org-b unlinked: %s", r)
		}
		// Granted by hand, as before 16c: the start is refused all the same, before anything is made.
		owner, _, _ := strings.Cut(E.repo, "/")
		if _, err := E.dyn.Resource(userGVR).Patch(bg(t), aliceID, types.MergePatchType,
			fmt.Appendf(nil, `{"spec":{"federated":{%q:{"agents":true,"runs":true},"org-b":{"agents":true}}}}`, strings.ToLower(owner)), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		r := alice.run(t, "", "up", "org-b/angband-spike", "--name", "t156c", "--ttl", "5m", "--anthropic", "federated")
		if r.code == 0 || !strings.Contains(r.stderr, "org-b is linked to no Anthropic organization") || !strings.Contains(r.stderr, "angband organizations anthropic org-b") {
			t.Errorf("up with federated on org-b unlinked: %s", r)
		}
		t.Cleanup(func() { agentDown(t, agent.UserNamespace(aliceID), "t156c") })
		if r := alice.run(t, "", "organizations", "anthropic", "org-b", ready); r.code != 0 {
			t.Fatalf("linked: %s", r)
		}
		if r := alice.run(t, "", "users", "organizations", "e2e-alice", "org-b", "grant"); r.code != 0 {
			t.Errorf("the organization org-b: %s", r)
		}
		if r := alice.run(t, "", "users", "federated", "e2e-alice", "org-b", "agents"); r.code != 0 {
			t.Errorf("a grant on org-b linked: %s", r)
		}
	})
}

// Step 17e (plans/catalog-free-organizations.md, decision 7): an admin adds an Anthropic organization through the
// API (the CLI), with its IDs, written as the API's; it's checked as any; it can't be removed while an organization
// links it; Bob can't add one. The admission policy holds the admins to that, whatever their client (T158).
func TestAnthropicOrganizationsThroughTheAPI(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake's second organization and org-b")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	const added, byHand = "t158-added", "t158-by-hand"
	orgs := E.dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	unlink := func() {
		_, _ = E.dyn.Resource(installationGVR).Patch(context.Background(), "org-b", types.MergePatchType, []byte(`{"spec":{"anthropic":null}}`), metav1.PatchOptions{})
	}
	forget := func() {
		unlink()
		for _, n := range []string{added, byHand} {
			_ = orgs.Delete(context.Background(), n, metav1.DeleteOptions{})
		}
	}
	forget()
	t.Cleanup(forget)
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")
	if _, err := orgs.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1",
		"kind": "AnthropicOrganization", "metadata": map[string]any{"name": byHand},
		"spec": map[string]any{"organizationId": "e2e-org-0002", "federationRuleId": "fdrl_e2etest0002"}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	cfg := rest.CopyConfig(E.cfg)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: "angband:user:" + aliceID, Groups: []string{"system:authenticated"}}
	asAlice, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("T158a Alice adds the fake's second organization: Valid, labelled as the API's, its IDs never listed", func(t *testing.T) {
		r := alice.run(t, "", "organizations", "anthropic", "add", added, "--organization-id", "e2e-org-0002", "--federation-rule", "fdrl_e2etest0002")
		if r.code != 0 || !strings.Contains(r.stdout, added+": ready") {
			t.Fatalf("added: %s", r)
		}
		u, err := orgs.Get(bg(t), added, metav1.GetOptions{})
		if err != nil || u.GetLabels()["angband.io/created-by"] != "angband-api" || u.GetAnnotations()["angband.io/onboarded-by"] != aliceID {
			t.Errorf("the object: %v %v", err, u)
		}
		if got := E.anthropicAccepted(t, added); got != "True/Valid" {
			t.Errorf("its check: %q", got)
		}
		if r := alice.run(t, "", "organizations", "anthropic"); r.code != 0 || !strings.Contains(r.stdout, added) || strings.Contains(r.stdout, "e2e-org-0002") || strings.Contains(r.stdout, "fdrl_") {
			t.Errorf("the list, names only: %s", r)
		}
	})

	t.Run("T158b linked by org-b, it can't be removed; unlinked, it can; one by hand never through the API", func(t *testing.T) {
		if r := alice.run(t, "", "organizations", "anthropic", "org-b", added); r.code != 0 {
			t.Fatalf("linked: %s", r)
		}
		if r := alice.run(t, "", "organizations", "anthropic"); !strings.Contains(r.stdout, "org-b") {
			t.Errorf("the list names who links it: %s", r)
		}
		if r := alice.run(t, "", "organizations", "anthropic", "remove", added, "--yes"); r.code == 0 || !strings.Contains(r.stderr, "linked by org-b: unlink it first") {
			t.Errorf("removed while linked: %s", r)
		}
		if r := alice.run(t, "", "organizations", "anthropic", "remove", byHand, "--yes"); r.code == 0 || !strings.Contains(r.stderr, "wasn't added here") {
			t.Errorf("one by hand removed: %s", r)
		}
		if r := alice.run(t, "", "organizations", "anthropic", "org-b", "none"); r.code != 0 {
			t.Fatalf("unlinked: %s", r)
		}
		if r := alice.run(t, "", "organizations", "anthropic", "remove", added, "--yes"); r.code != 0 {
			t.Errorf("removed: %s", r)
		}
		if _, err := orgs.Get(bg(t), added, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("still there: %v", err)
		}
	})

	t.Run("T158c Bob can't add one", func(t *testing.T) {
		r := bob.run(t, "", "organizations", "anthropic", "add", "t158-bob", "--organization-id", "e2e-org-0002", "--federation-rule", "fdrl_e2etest0002")
		if r.code == 0 || !strings.Contains(r.stderr, "only an Angband admin") {
			t.Errorf("Bob adds: %s", r)
		}
		if _, err := orgs.Get(bg(t), "t158-bob", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("Bob's there: %v", err)
		}
	})

	t.Run("T158d the policy: an admin adds no endpoint, changes none, removes none by hand", func(t *testing.T) {
		withURL := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AnthropicOrganization",
			"metadata": map[string]any{"name": "t158-url", "labels": map[string]any{"angband.io/created-by": "angband-api"}},
			"spec":     map[string]any{"organizationId": "e2e-org-0002", "federationRuleId": "fdrl_e2etest0002", "tokenUrl": "https://elsewhere.example/v1/oauth/token"}}}
		if _, err := asAlice.Resource(v1alpha1.AnthropicOrganizationResource).Create(bg(t), withURL, metav1.CreateOptions{}); !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "an endpoint of its own is an operator's") {
			_ = orgs.Delete(bg(t), "t158-url", metav1.DeleteOptions{})
			t.Errorf("Alice adds one with its own endpoint: %v, want refused by the policy", err)
		}
		if err := asAlice.Resource(v1alpha1.AnthropicOrganizationResource).Delete(bg(t), byHand, metav1.DeleteOptions{}); err == nil {
			t.Errorf("Alice deletes one by hand: allowed")
		}
	})
}
