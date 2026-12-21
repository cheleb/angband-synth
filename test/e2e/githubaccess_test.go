//go:build e2e

package e2e

import (
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Phase 8, step 13a: GitHub is the source of trust for repositories (decision 33). angband-api asks GitHub for the
// caller's access at each start: a read-write profile needs write. On the fake, Carol only reads angband-spike-other
// (FAKE_GITHUB_ROLES), and writes angband-spike, as everyone does.
func TestGitHubAccess(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake GitHub's second repository and its roles")
	}
	c := apiConnect(t)
	carol, _ := apiUser(t, c, "e2e-carol", carolID)
	other := E.otherRepo()
	owner, _, _ := strings.Cut(E.repo, "/")
	_, short, _ := strings.Cut(E.repo, "/")
	refused := func(t *testing.T, name, want string, args ...string) {
		t.Helper()
		t.Cleanup(func() { agentDown(t, carol.ns, name) })
		r := carol.run(t, "", append(append([]string{"up"}, args...), "--name", name, "--ttl", "5m")...)
		if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, want) {
			t.Errorf("%v: %s; want %q", args, r, want)
		}
		if _, err := E.kc.AppsV1().StatefulSets(carol.ns).Get(bg(t), "agent-"+name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("%v: an agent all the same (%v)", args, err)
		}
	}

	t.Run("T142a reading isn't enough for a read-write agent", func(t *testing.T) {
		refused(t, "t142a", "you have read access to "+other+" on GitHub; this agent needs write", other)
	})
	t.Run("T142b another owner's repository of the same name isn't the installation's", func(t *testing.T) {
		if owner == "e2e-carol" {
			t.Fatal("the test's owner is Carol's account")
		}
		// A catalog that names its owner refuses another owner before GitHub is asked (step 14c, decision 8).
		want := "has no access to e2e-carol/" + short
		if E.scoped(t, E.repo) == E.repo {
			want = "Angband isn't installed on e2e-carol"
		}
		refused(t, "t142b", want, "e2e-carol/"+short)
	})
}
