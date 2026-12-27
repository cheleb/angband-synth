//go:build e2e

package e2e

import (
	nethttp "net/http"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Step C of plans/granted-organizations.md: a user works in the organizations an admin granted them, whatever their
// access on GitHub (T160). Bob writes both of the test organization's repositories on the fake GitHub, and has the
// organization (federatedBaseline): Alice takes it back while his agent runs.
func TestOrganizationGrant(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it changes the users' grants")
	}
	c := apiConnect(t)
	t.Cleanup(func() { restoreFederated(t) })
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	owner, _, _ := strings.Cut(E.repo, "/")
	const running, refused = "t160", "t160-refused"
	noOrg := "an admin hasn't granted you " + owner
	t.Cleanup(func() { agentDown(t, bob.ns, running); agentDown(t, bob.ns, refused) })
	if r := bob.run(t, "", "up", E.repo, "--name", running, "--ttl", "10m", "--anthropic", "personal"); r.code != 0 {
		t.Fatalf("the control, Bob granted: %s", r)
	}
	if r := alice.run(t, "", "users", "organizations", "e2e-bob", owner, "revoke"); r.code != 0 {
		t.Fatalf("taken back: %s", r)
	}

	// The organization's repositories, and the check of one (step D; T160d): asked for real, through the gateway.
	bobTok := c.token(t, "e2e-bob", bobID)
	_, repo, _ := strings.Cut(E.repo, "/")
	of := "/owners/" + owner + "/repositories"
	access := func(r, use string) apiResp { return c.call(t, "GET", of+"/"+r+"/access?use="+use, bobTok, nil) }

	t.Run("T160a taken back: no start, no declaration, no extension; the running agent keeps its grant", func(t *testing.T) {
		if r := bob.run(t, "", "up", E.repo, "--name", refused, "--ttl", "5m", "--anthropic", "personal"); r.code == 0 || !strings.Contains(r.stderr, noOrg) {
			t.Errorf("up: %s", r)
		}
		if _, err := E.dyn.Resource(agentGrantGVR).Namespace(bob.ns).Get(bg(t), refused, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("a grant all the same (%v)", err)
		}
		if r := bob.run(t, "", "repositories", "declare", E.otherRepo()); r.code == 0 || !strings.Contains(r.stderr, noOrg) {
			t.Errorf("declare: %s", r)
		}
		if r := bob.run(t, "", "extend", running, "--ttl", "20m"); r.code == 0 || !strings.Contains(r.stderr, noOrg) {
			t.Errorf("extend: %s", r)
		}
		for what, r := range map[string]apiResp{"the repositories": c.call(t, "GET", of, bobTok, nil), "the check, an agent": access(repo, "agent"), "a declaration": access(repo, "declaration")} {
			if r.code != nethttp.StatusForbidden || !strings.Contains(string(r.body), noOrg) {
				t.Errorf("%s: %s", what, r)
			}
		}
		if got := E.acceptedIn(t, bob.ns, running); got != "True/Valid" {
			t.Errorf("the running agent's grant: %s", got)
		}
	})

	t.Run("T160b his label starts nothing, and the issue says why", func(t *testing.T) {
		n := E.newIssue(t, "T160b labelled by a user without the organization")
		E.labelIssue(t, "writer-token-e2e-bob", n, "angband:e2e-me")
		s := E.waitIssue(t, n, time.Minute, "refused", func(s issueState) bool { return hasComment(s, "Not started") })
		if len(s.labels) != 0 || !hasComment(s, "no Angband admin granted @e2e-bob the organization "+owner) || len(E.issueJobsIn(t, bob.ns, n)) != 0 {
			t.Errorf("labels %v, comments %q, %d Jobs", s.labels, s.comments, len(E.issueJobsIn(t, bob.ns, n)))
		}
	})

	t.Run("T160d granted again: the organization's repositories, and the check of one", func(t *testing.T) {
		if r := alice.run(t, "", "users", "organizations", "e2e-bob", owner, "grant"); r.code != 0 {
			t.Fatalf("granted again: %s", r)
		}
		if r := c.call(t, "GET", of, bobTok, nil); r.code != nethttp.StatusOK || !strings.Contains(string(r.body), `"`+repo+`"`) {
			t.Errorf("the repositories: %s", r)
		}
		if r := access(strings.ToUpper(repo), "agent"); r.code != nethttp.StatusOK || !strings.Contains(string(r.body), `"`+E.repo+`"`) {
			t.Errorf("the check: %s", r)
		}
		if r := access("nowhere", "agent"); r.code != nethttp.StatusConflict || !strings.Contains(string(r.body), "has no access to") {
			t.Errorf("one the App doesn't reach: %s", r)
		}
	})

	t.Run("T160c granted again: his agent is extended, his label starts a run", func(t *testing.T) {
		if r := alice.run(t, "", "users", "organizations", "e2e-bob", owner, "grant"); r.code != 0 {
			t.Fatalf("granted again: %s", r)
		}
		if r := bob.run(t, "", "extend", running, "--ttl", "20m"); r.code != 0 {
			t.Errorf("extend: %s", r)
		}
		n := E.newIssue(t, "T160c labelled once granted again")
		E.labelIssue(t, "writer-token-e2e-bob", n, "angband:e2e-me")
		s := E.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
		if !hasComment(s, "as @e2e-bob, in their namespace") {
			t.Errorf("comments %q", s.comments)
		}
	})
}
