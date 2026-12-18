//go:build e2e

package e2e

import (
	"encoding/json"
	nethttp "net/http"
	"testing"
	"time"
)

// Phase 8, step 10e: the users, for the admins, in the web UI (T137). Bob is suspended and let back in: active again
// after it, whatever happens.
func TestWebUsers(t *testing.T) {
	c := apiConnect(t)
	apiUser(t, c, "e2e-alice", aliceID)
	apiUser(t, c, "e2e-bob", bobID)
	bobTok := c.token(t, "e2e-bob", bobID)
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	t.Cleanup(func() {
		setUserState(t, bobID, "active")
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool {
			return c.call(t, nethttp.MethodGet, "/me", bobTok, nil).code == nethttp.StatusOK
		}) {
			t.Error("Bob isn't active again: the tests after this one need him")
		}
	})

	type member struct {
		ID     string `json:"id"`
		GitHub string `json:"github"`
		State  string `json:"state"`
		You    bool   `json:"you"`
	}
	list := func(t *testing.T) map[string]member {
		t.Helper()
		r := alice.call(t, nethttp.MethodGet, "/api/users", "")
		var all []member
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &all) != nil {
			t.Fatalf("the users, as Alice: %s", r)
		}
		m := map[string]member{}
		for _, u := range all {
			m[u.GitHub] = u
		}
		return m
	}
	change := func(t *testing.T, b *browser, id, state string, hdr ...string) webResp {
		t.Helper()
		return b.call(t, nethttp.MethodPut, "/api/users/"+id, `{"state":"`+state+`"}`, hdr...)
	}

	t.Run("T137a an admin sees every user, and which one is them; a user is refused", func(t *testing.T) {
		all := list(t)
		if a, b := all["e2e-alice"], all["e2e-bob"]; !a.You || a.State != "active" || b.You || b.State != "active" || b.ID != bobID {
			t.Errorf("Alice and Bob: %+v %+v", a, b)
		}
		if r := bob.call(t, nethttp.MethodGet, "/api/users", ""); r.code != nethttp.StatusForbidden {
			t.Errorf("the users, as Bob: %s", r)
		}
	})

	t.Run("T137b suspended from the page, the user's next call fails; let back in, it works again", func(t *testing.T) {
		if r := change(t, alice, bobID, "suspended"); r.code != nethttp.StatusOK {
			t.Fatalf("suspending Bob: %s", r)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool {
			return c.call(t, nethttp.MethodGet, "/me", bobTok, nil).code == nethttp.StatusUnauthorized
		}) {
			t.Error("Bob, suspended, still gets angband-api's answers")
		}
		if r := bob.call(t, nethttp.MethodGet, "/api/agents", ""); r.code != nethttp.StatusUnauthorized {
			t.Errorf("Bob's page, suspended: %s", r)
		}
		if s := list(t)["e2e-bob"].State; s != "suspended" {
			t.Errorf("the page shows Bob %s", s)
		}
		if r := change(t, alice, bobID, "active"); r.code != nethttp.StatusOK {
			t.Fatalf("letting Bob back in: %s", r)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool {
			return c.call(t, nethttp.MethodGet, "/me", bobTok, nil).code == nethttp.StatusOK
		}) {
			t.Error("Bob, let back in, is still refused")
		}
	})

	t.Run("T137c not their own state, not from another site's page, not by a user", func(t *testing.T) {
		if r := change(t, alice, aliceID, "suspended"); r.code != nethttp.StatusConflict && r.code != nethttp.StatusForbidden {
			t.Errorf("Alice suspending herself: %s", r)
		}
		if r := change(t, alice, bobID, "suspended", "Origin", "https://evil.example"); r.code != nethttp.StatusForbidden {
			t.Errorf("another site's page: %s", r)
		}
		bob2 := newBrowser(t, c)
		bob2.login(t, "e2e-bob", "")
		if r := change(t, bob2, aliceID, "suspended"); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob suspending Alice: %s", r)
		}
		if all := list(t); all["e2e-alice"].State != "active" || all["e2e-bob"].State != "active" {
			t.Errorf("after: %+v", all)
		}
	})
}
