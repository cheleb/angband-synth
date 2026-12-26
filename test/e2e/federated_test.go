//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	nethttp "net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Step 15a of plans/several-organizations.md: an admin grants a user the organization's Claude access, per GitHub
// organization, for agents, runs or both (T149). Alice and Bob already have it on the test repository's organization
// (federatedBaseline): the grants here are on another, e2e-org, which an operator links to an Anthropic organization
// (step 16c: a grant needs one).
func TestFederatedGrant(t *testing.T) {
	E.linkedOrganization(t, "e2e-org", "t149-anthropic")
	c := apiConnect(t)
	users := E.dyn.Resource(userGVR)
	t.Cleanup(func() { restoreFederated(t) })
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	stored := func(id string) map[string]any {
		t.Helper()
		u, err := users.Get(bg(t), id, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		m, _, _ := unstructured.NestedMap(u.Object, "spec", "federated")
		return m
	}

	t.Run("T149a an admin grants it per organization, the user sees it, the admin takes it back", func(t *testing.T) {
		// The organization to work in first (plans/granted-organizations.md).
		if r := alice.run(t, "", "users", "federated", "e2e-bob", "E2E-Org", "agents"); r.code == 0 || !strings.Contains(r.stderr, "e2e-bob isn't granted E2E-Org") {
			t.Errorf("before the organization: %s", r)
		}
		if r := alice.run(t, "", "users", "organizations", "e2e-bob", "E2E-Org", "grant"); r.code != 0 {
			t.Fatalf("Alice grants Bob the organization: %s", r)
		}
		if r := alice.run(t, "", "users", "federated", "e2e-bob", "E2E-Org", "agents"); r.code != 0 || !strings.Contains(r.stdout, "e2e-bob") {
			t.Fatalf("Alice grants Bob: %s", r)
		}
		if m := stored(bobID); m["e2e-org"] == nil {
			t.Fatalf("stored: %v", m)
		}
		if r := alice.run(t, "", "users"); r.code != 0 || !strings.Contains(r.stdout, "e2e-org(agents)") {
			t.Errorf("Alice's list: %s", r)
		}
		r := c.call(t, nethttp.MethodGet, "/me", c.token(t, "e2e-bob", bobID), nil)
		var me gen.Me
		if err := json.Unmarshal([]byte(r.body), &me); r.code != 200 || err != nil ||
			!slices.Contains(me.Federated, gen.FederatedGrant{Owner: "e2e-org", Agents: true}) {
			t.Errorf("Bob's /me: %s", r)
		}
		if r := alice.run(t, "", "users", "federated", "e2e-bob", "e2e-org", "none"); r.code != 0 || stored(bobID)["e2e-org"] != nil {
			t.Errorf("taken back: %s, stored %v", r, stored(bobID))
		}
		// The organization taken back takes the access with it.
		alice.run(t, "", "users", "federated", "e2e-bob", "e2e-org", "agents")
		if r := alice.run(t, "", "users", "organizations", "e2e-bob", "e2e-org", "revoke"); r.code != 0 || stored(bobID)["e2e-org"] != nil {
			t.Errorf("the organization taken back: %s, stored %v", r, stored(bobID))
		}
	})

	t.Run("T149b only an admin, themselves included, and never their own state (the admission policy)", func(t *testing.T) {
		if r := bob.run(t, "", "users", "federated", "e2e-bob", "e2e-org", "both"); r.code == 0 || stored(bobID)["e2e-org"] != nil {
			t.Errorf("Bob grants himself: %s, stored %v", r, stored(bobID))
		}
		if r := bob.run(t, "", "users", "organizations", "e2e-bob", "e2e-org", "grant"); r.code == 0 {
			t.Errorf("Bob grants himself the organization: %s", r)
		}
		if r := alice.run(t, "", "users", "organizations", "e2e-alice", "e2e-org", "grant"); r.code != 0 {
			t.Errorf("Alice grants herself the organization: %s", r)
		}
		if r := alice.run(t, "", "users", "federated", "e2e-alice", "e2e-org", "both"); r.code != 0 {
			t.Errorf("Alice grants herself: %s", r)
		}
		as := func(who string, groups ...string) dynamic.ResourceInterface {
			cfg := rest.CopyConfig(E.cfg)
			cfg.Impersonate = rest.ImpersonationConfig{UserName: who, Groups: append(groups, "system:authenticated")}
			d, err := dynamic.NewForConfig(cfg)
			if err != nil {
				t.Fatal(err)
			}
			return d.Resource(userGVR)
		}
		itself := as("system:serviceaccount:"+apiNS+":angband-api", "system:serviceaccounts", "system:serviceaccounts:"+apiNS)
		admin := as("angband:user:" + aliceID)
		dry := []string{metav1.DryRunAll}
		create := func(r dynamic.ResourceInterface, state string) error {
			_, err := r.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "User",
				"metadata": map[string]any{"name": "e7e00000-0000-4000-8000-000000000149"},
				"spec": map[string]any{"githubId": int64(90149), "github": "e2e-eve", "state": state,
					"federated": map[string]any{"e2e-org": map[string]any{"agents": true}}}}}, metav1.CreateOptions{DryRun: dry})
			return err
		}
		patch := func(r dynamic.ResourceInterface, id, p string) error {
			_, err := r.Patch(bg(t), id, types.MergePatchType, []byte(p), metav1.PatchOptions{DryRun: dry})
			return err
		}
		for what, x := range map[string]struct {
			err  error
			want string
		}{
			"the API: a pending user with it":         {create(itself, "pending"), "no federated access"},
			"an admin: a new user with it":            {create(admin, "active"), "only make a user active or suspended"},
			"an admin: their own state, with a grant": {patch(admin, aliceID, `{"spec":{"state":"suspended","federated":{"e2e-org":{"runs":true}}}}`), "their own state"},
			"an admin: a new user with an organization": {func() error {
				_, err := admin.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "User",
					"metadata": map[string]any{"name": "e7e00000-0000-4000-8000-000000000150"},
					"spec":     map[string]any{"githubId": int64(90150), "github": "e2e-eve", "state": "active", "organizations": []any{"e2e-org"}}}},
					metav1.CreateOptions{DryRun: dry})
				return err
			}(), "only make a user active or suspended"},
			"Bob: his own organizations":            {patch(as("angband:user:"+bobID), bobID, `{"spec":{"organizations":["e2e-org"]}}`), "cannot patch"},
			"Bob: his own":                          {patch(as("angband:user:"+bobID), bobID, `{"spec":{"federated":{"e2e-org":{"agents":true}}}}`), "cannot patch"},
			"the CRD: an entry that covers nothing": {patch(admin, bobID, `{"spec":{"federated":{"e2e-org":{}}}}`), "agents, runs or both"},
		} {
			if x.err == nil {
				t.Errorf("%s: allowed", what)
			} else if !strings.Contains(x.err.Error(), x.want) {
				t.Errorf("%s: %v, want %q", what, x.err, x.want)
			}
		}
	})
}

// restoreFederated puts Alice's and Bob's grants back as the run began (a test that changes them, at its end).
func restoreFederated(t *testing.T) {
	if E.real {
		return
	}
	if err := E.federatedBaseline(bg(t)); err != nil {
		t.Errorf("the grants back: %v", err)
	}
}

// Step 15b: the organization's access (the federated choice, any anthropic-wif secret) is the grant's: refused at up
// and extend, at a labeller's run, and by angband-authz in a user's namespace without it (T150).
func TestFederatedRequired(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it changes the users' grants")
	}
	c := apiConnect(t)
	users := E.dyn.Resource(userGVR)
	t.Cleanup(func() { restoreFederated(t) })
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	carol, _ := apiUser(t, c, "e2e-carol", carolID)
	owner, _, _ := strings.Cut(E.repo, "/")
	const noGrant = "the organization's access, and an admin hasn't granted it to you on "
	grant := func(t *testing.T, id, p string) {
		t.Helper()
		if _, err := users.Patch(bg(t), id, types.MergePatchType, []byte(p), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("T150a Carol, with no grant: federated refused before anything is made", func(t *testing.T) {
		const name = "t150a"
		t.Cleanup(func() { agentDown(t, carol.ns, name) })
		r := carol.run(t, "", "up", E.repo, "--name", name, "--ttl", "5m", "--anthropic", "federated")
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, noGrant+owner+" for your agents") ||
			!strings.Contains(r.stdout+r.stderr, "angband users federated e2e-carol "+owner+" agents") {
			t.Errorf("Carol's up: %s", r)
		}
		if _, err := E.dyn.Resource(agentGrantGVR).Namespace(carol.ns).Get(bg(t), name, metav1.GetOptions{}); err == nil {
			t.Error("a grant all the same")
		}
	})

	t.Run("T150b a grant written by hand with the federated secret, for a user without it: not accepted", func(t *testing.T) {
		const name = "t150b"
		g := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
			"metadata": map[string]any{"name": name, "annotations": map[string]any{"angband.io/repo": E.repo}},
			"spec": map[string]any{"secrets": []any{"ANTHROPIC_FEDERATED"}, "hosts": []any{"api.anthropic.com"},
				"expiresAt": time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339)}}}
		res := E.dyn.Resource(agentGrantGVR).Namespace(carol.ns)
		if _, err := res.Create(bg(t), g, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = res.Delete(bg(t), name, metav1.DeleteOptions{}) })
		var got string
		eventually(15*time.Second, 250*time.Millisecond, func() bool { got = E.acceptedIn(t, carol.ns, name); return got != "none" })
		if got != "False/FederatedNotGranted" {
			t.Errorf("Carol's grant by hand: %s, want False/FederatedNotGranted", got)
		}
		// Granted, by an admin: accepted, without touching the grant (angband-authz watches the Users).
		grant(t, carolID, fmt.Sprintf(`{"spec":{"federated":{%q:{"agents":true}}}}`, strings.ToLower(owner)))
		eventually(15*time.Second, 250*time.Millisecond, func() bool { got = E.acceptedIn(t, carol.ns, name); return got == "True/Valid" })
		if got != "True/Valid" {
			t.Errorf("Carol's grant by hand, once she has it: %s", got)
		}
		grant(t, carolID, `{"spec":{"federated":null}}`)
	})

	t.Run("T150c Bob, granted for agents only: his agent works, his labelled run uses his subscription", func(t *testing.T) {
		const name = "t150c"
		grant(t, bobID, `{"spec":{"federated":null}}`)
		grant(t, bobID, fmt.Sprintf(`{"spec":{"federated":{%q:{"agents":true}}}}`, strings.ToLower(owner)))
		t.Cleanup(func() { agentDown(t, bob.ns, name) })
		if r := bob.run(t, "", "up", E.repo, "--name", name, "--ttl", "10m", "--anthropic", "federated"); r.code != 0 {
			t.Fatalf("Bob's up: %s", r)
		}
		if got := E.acceptedIn(t, bob.ns, name); got != "True/Valid" {
			t.Errorf("Bob's agent's grant: %s", got)
		}
		// His preference is the organization's access, not granted to him for runs: his subscription, which e2e allows
		// (step 15d; refused with what to do where it doesn't: TestLabellerFederatedGrant).
		pref := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: agent.UserConfigMapName}, Data: map[string]string{"anthropic": "federated"}}
		if _, err := E.kc.CoreV1().ConfigMaps(bob.ns).Create(bg(t), pref, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = E.kc.CoreV1().ConfigMaps(bob.ns).Delete(bg(t), agent.UserConfigMapName, metav1.DeleteOptions{})
		})
		n := E.newIssue(t, "T150c labelled by a user without the grant for runs")
		E.labelIssue(t, "writer-token-e2e-bob", n, "angband:e2e-me")
		s := E.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
		j := E.issueJobsIn(t, bob.ns, n)
		if !hasComment(s, "as @e2e-bob, in their namespace") || len(j) != 1 {
			t.Fatalf("comments %q, %d Jobs in his namespace", s.comments, len(j))
		}
		if s := E.grantSecrets(t, bob.ns, j[0].Name); !strings.Contains(s, "CLAUDE_OAUTH") || strings.Contains(s, "ANTHROPIC_FEDERATED") {
			t.Errorf("his run's grant holds %s, want his subscription", s)
		}

		// Taken back: angband-authz no longer accepts the running agent's grant, and the API won't extend it.
		grant(t, bobID, `{"spec":{"federated":null}}`)
		var got string
		eventually(15*time.Second, 250*time.Millisecond, func() bool { got = E.acceptedIn(t, bob.ns, name); return got == "False/FederatedNotGranted" })
		if got != "False/FederatedNotGranted" {
			t.Errorf("Bob's agent's grant, taken back: %s", got)
		}
		if r := bob.run(t, "", "extend", name, "--ttl", "20m"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, noGrant+owner) {
			t.Errorf("Bob's extend, taken back: %s", r)
		}
	})
}
