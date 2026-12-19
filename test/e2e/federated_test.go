//go:build e2e

package e2e

import (
	"encoding/json"
	nethttp "net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Step 15a of plans/several-organizations.md: an admin grants a user the organization's Claude access, per GitHub
// organization, for agents, runs or both (T149). Nothing reads it yet (15b).
func TestFederatedGrant(t *testing.T) {
	c := apiConnect(t)
	users := E.dyn.Resource(userGVR)
	t.Cleanup(func() {
		for _, id := range []string{aliceID, bobID} {
			_, _ = users.Patch(bg(t), id, types.MergePatchType, []byte(`{"spec":{"federated":null}}`), metav1.PatchOptions{})
		}
	})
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
		if r := alice.run(t, "", "users", "federated", "e2e-bob", "E2E-Org", "agents"); r.code != 0 || !strings.Contains(r.stdout, "e2e-bob") {
			t.Fatalf("Alice grants Bob: %s", r)
		}
		if m := stored(bobID); len(m) != 1 || m["e2e-org"] == nil {
			t.Fatalf("stored: %v", m)
		}
		if r := alice.run(t, "", "users"); r.code != 0 || !strings.Contains(r.stdout, "e2e-org(agents)") {
			t.Errorf("Alice's list: %s", r)
		}
		r := c.call(t, nethttp.MethodGet, "/me", c.token(t, "e2e-bob", bobID), nil)
		var me gen.Me
		if err := json.Unmarshal([]byte(r.body), &me); r.code != 200 || err != nil || len(me.Federated) != 1 ||
			me.Federated[0] != (gen.FederatedGrant{Owner: "e2e-org", Agents: true}) {
			t.Errorf("Bob's /me: %s", r)
		}
		if r := alice.run(t, "", "users", "federated", "e2e-bob", "e2e-org", "none"); r.code != 0 || len(stored(bobID)) != 0 {
			t.Errorf("taken back: %s, stored %v", r, stored(bobID))
		}
	})

	t.Run("T149b only an admin, themselves included, and never their own state (the admission policy)", func(t *testing.T) {
		if r := bob.run(t, "", "users", "federated", "e2e-bob", "e2e-org", "both"); r.code == 0 || len(stored(bobID)) != 0 {
			t.Errorf("Bob grants himself: %s, stored %v", r, stored(bobID))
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
			"Bob: his own":                            {patch(as("angband:user:"+bobID), bobID, `{"spec":{"federated":{"e2e-org":{"agents":true}}}}`), "cannot patch"},
			"the CRD: an entry that covers nothing":   {patch(admin, bobID, `{"spec":{"federated":{"e2e-org":{}}}}`), "agents, runs or both"},
		} {
			if x.err == nil {
				t.Errorf("%s: allowed", what)
			} else if !strings.Contains(x.err.Error(), x.want) {
				t.Errorf("%s: %v, want %q", what, x.err, x.want)
			}
		}
	})
}
