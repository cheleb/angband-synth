//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	nethttp "net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// Phase 8, step 12c: the profiles, for the admins, in the web UI (T141). Saved in the web UI's database first, then
// applied in the cluster through angband-api, as the admin.
func TestWebProfiles(t *testing.T) {
	c := apiConnect(t)
	apiUser(t, c, "e2e-alice", aliceID)
	apiUser(t, c, "e2e-bob", bobID)
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	const name = "t141"
	profiles := E.dyn.Resource(v1alpha1.ProfileResource)
	t.Cleanup(func() {
		_ = profiles.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{})
		alice.call(t, nethttp.MethodDelete, "/api/agent-profiles/"+name, "")
	})

	type profile struct {
		Name  string `json:"name"`
		Saved *struct {
			SavedBy string `json:"savedBy"`
		} `json:"saved"`
		Applied *struct {
			DeclaredBy *string `json:"declaredBy"`
			Settings   struct {
				Image *string `json:"image"`
			} `json:"settings"`
			Image string `json:"image"`
		} `json:"applied"`
	}
	find := func(t *testing.T) (found *profile, configuration []string) {
		t.Helper()
		r := alice.call(t, nethttp.MethodGet, "/api/agent-profiles", "")
		var all []profile
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &all) != nil {
			t.Fatalf("the profiles, as Alice: %s", r)
		}
		for i := range all {
			p := &all[i]
			if p.Name == name {
				found = p
			}
			if p.Applied != nil && p.Applied.DeclaredBy == nil {
				configuration = append(configuration, p.Name)
			}
		}
		return found, configuration
	}
	inCluster := func(t *testing.T) bool {
		t.Helper()
		_, err := profiles.Get(bg(t), name, metav1.GetOptions{})
		return err == nil
	}
	offered := func(t *testing.T, b *browser) bool { // the start form's list
		t.Helper()
		r := b.call(t, nethttp.MethodGet, "/api/profiles", "")
		var names []string
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &names) != nil {
			t.Fatalf("the start form's profiles: %s", r)
		}
		for _, n := range names {
			if n == name {
				return true
			}
		}
		return false
	}
	const settings = `{"image":null,"secrets":["GITHUB_APP_RW"],"repositoryScoped":["GITHUB_APP_RW"],"hosts":["github.com","api.github.com"],` +
		`"env":[{"name":"GH_TOKEN","placeholder":"ANGBAND_PH_GITHUB_APP_RW"},{"name":"GITHUB_TOKEN","placeholder":"ANGBAND_PH_GITHUB_APP_RW"}],"workspaceSize":null,"triggers":false}`

	t.Run("T141a Alice saves a profile: nothing in the cluster; the configuration's are listed, read-only", func(t *testing.T) {
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-profiles", `{"name":"`+name+`","settings":`+settings+`}`); r.code != nethttp.StatusOK {
			t.Fatalf("save: %s", r)
		}
		p, configuration := find(t)
		if p == nil || p.Saved == nil || p.Saved.SavedBy != "e2e-alice" || p.Applied != nil || inCluster(t) {
			t.Errorf("saved, and nothing more: %+v, in the cluster %v", p, inCluster(t))
		}
		if !strings.Contains(strings.Join(configuration, ","), "repo-rw") {
			t.Errorf("the configuration's: %v", configuration)
		}
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-profiles/repo-rw/apply", ""); r.code != nethttp.StatusNotFound {
			t.Errorf("applying the configuration's: %s", r)
		}
	})

	t.Run("T141e saved under a configuration profile's name, it waits: angband-api refuses to apply it, and it's forgotten", func(t *testing.T) {
		t.Cleanup(func() { alice.call(t, nethttp.MethodDelete, "/api/agent-profiles/repo-rw", "") })
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-profiles", `{"name":"repo-rw","settings":`+settings+`}`); r.code != nethttp.StatusOK {
			t.Fatalf("save: %s", r)
		}
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-profiles/repo-rw/apply", ""); r.code != nethttp.StatusConflict ||
			!strings.Contains(r.body, "configuration") {
			t.Errorf("applying it while the configuration has it: %s", r)
		}
		if p, err := profiles.Get(bg(t), "repo-rw", metav1.GetOptions{}); err != nil {
			t.Errorf("the configuration's repo-rw: %v", err)
		} else if by, _, _ := unstructured.NestedString(p.Object, "spec", "declaredBy"); by != "" {
			t.Errorf("the configuration's repo-rw is now declared by %s", by)
		}
		if r := alice.call(t, nethttp.MethodDelete, "/api/agent-profiles/repo-rw", ""); r.code != nethttp.StatusOK {
			t.Errorf("forget: %s", r)
		}
	})

	t.Run("T141b applied, it's in the cluster as Alice's, and the start form offers it", func(t *testing.T) {
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-profiles/"+name+"/apply", ""); r.code != nethttp.StatusOK {
			t.Fatalf("apply: %s", r)
		}
		p, _ := find(t)
		if p == nil || p.Saved != nil || p.Applied == nil || p.Applied.DeclaredBy == nil || *p.Applied.DeclaredBy != "e2e-alice" || !inCluster(t) {
			t.Errorf("applied: %+v", p)
		} else if p.Applied.Settings.Image != nil || p.Applied.Image == "" {
			t.Errorf("the image it leaves to the cluster: %+v", p.Applied)
		}
		if !offered(t, bob) {
			t.Error("Bob's start form doesn't offer it")
		}
	})

	t.Run("T141c removed, it's gone from the cluster, its settings are saved; applied again, it's back", func(t *testing.T) {
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-profiles/"+name+"/remove", ""); r.code != nethttp.StatusOK {
			t.Fatalf("remove: %s", r)
		}
		if p, _ := find(t); p == nil || p.Saved == nil || p.Applied != nil || inCluster(t) || offered(t, bob) {
			t.Errorf("removed: %+v", p)
		}
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-profiles/"+name+"/apply", ""); r.code != nethttp.StatusOK || !inCluster(t) {
			t.Errorf("applied again: %s", r)
		}
	})

	t.Run("T141d Bob gets 403 on every one of these", func(t *testing.T) {
		for _, x := range []struct{ method, path, body string }{
			{nethttp.MethodGet, "/api/agent-profiles", ""},
			{nethttp.MethodGet, "/api/providers", ""},
			{nethttp.MethodPost, "/api/agent-profiles", `{"name":"t141-bob","settings":` + settings + `}`},
			{nethttp.MethodPut, "/api/agent-profiles/" + name, settings},
			{nethttp.MethodPost, "/api/agent-profiles/" + name + "/apply", ""},
			{nethttp.MethodPost, "/api/agent-profiles/" + name + "/remove", ""},
			{nethttp.MethodDelete, "/api/agent-profiles/" + name, ""},
		} {
			if r := bob.call(t, x.method, x.path, x.body); r.code != nethttp.StatusForbidden {
				t.Errorf("%s %s: %s", x.method, x.path, r)
			}
		}
		if !inCluster(t) {
			t.Error("Bob took it away")
		}
	})
}
