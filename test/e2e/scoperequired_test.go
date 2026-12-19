//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// Phase 8, step 13c: a GitHub App secret reaches the repositories its grant names, never the whole installation by
// default (decision 33). Only a secret the catalog marks installation: true, GITHUB_APP_CHECK, may go unscoped.
func TestScopeRequired(t *testing.T) {
	t.Run("T144a an unscoped App secret isn't accepted", func(t *testing.T) {
		E.grant(t, "t144", map[string]any{"secrets": []string{"GITHUB_APP_RW"}, "hosts": []string{"api.github.com"}})
		if got := E.waitAccepted(t, "t144", "False/ScopeRequired"); got != "False/ScopeRequired" {
			t.Errorf("an unscoped GITHUB_APP_RW: %s, want False/ScopeRequired", got)
		}
	})

	t.Run("T144b angband-api's own grant, unscoped, still is, and its check still works", func(t *testing.T) {
		if got := E.acceptedIn(t, apiNS, "angband-api"); got != "True/Valid" {
			t.Errorf("angband-api's grant: %s, want True/Valid", got)
		}
		if E.real {
			return // the fake GitHub's roles below
		}
		c := apiConnect(t)
		carol, _ := apiUser(t, c, "e2e-carol", carolID)
		t.Cleanup(func() { agentDown(t, carol.ns, "t144b") })
		r := carol.run(t, "", "up", E.otherRepo(), "--name", "t144b", "--ttl", "5m")
		if want := "you have read access to " + E.otherRepo(); r.code == 0 || !strings.Contains(r.stdout+r.stderr, want) {
			t.Errorf("Carol's up, asked of GitHub with GITHUB_APP_CHECK: %s; want %q", r, want)
		}
	})
}
