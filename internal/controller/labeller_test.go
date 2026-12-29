package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/fakeupstream"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// Runs as the labeller (plans/phase-7g-users.md, step 4, decisions 10–12).

const (
	aliceID = "a11ce000-0000-4000-8000-000000000001"
	aliceNS = agent.UserNamespacePrefix + aliceID
)

// labellerWorld: three triggers, one per policy; Alice is a user (her GitHub handle in another case), Dan has write
// permission but isn't one.
func labellerWorld(t *testing.T, allowPersonal bool) *world {
	w := newWorldWith(t, fmt.Sprintf(`
pollInterval: 60s
maxRuns: 5
allowPersonal: %v
`, allowPersonal), `
- {label: "angband:fed", profile: orca, command: [orca, "{{.Task}}"], runAs: federated}
- {label: "angband:me", profile: orca, command: [orca, "{{.Task}}"], runAs: labeller}
- {label: "angband:me-or-fed", profile: orca, command: [orca, "{{.Task}}"], runAs: labeller-or-federated}
`, map[string]fakeupstream.User{
		"ghp_alice": {Login: "E2E-Alice", Permission: "write"},
		"ghp_dan":   {Login: "dan", Permission: "write"},
	})
	// Alice has the organization's access on the repository's organization, for runs (its owner as GitHub spells it
	// differs).
	w.c.Users = userdir.Static(userdir.User{ID: aliceID, GitHub: "e2e-alice", GitHubID: 1001, Organizations: []string{strings.ToLower(owner)},
		Federated: map[string]v1alpha1.FederatedAccess{strings.ToLower(owner): {Runs: true}}})
	return w
}

// withoutRuns takes Alice's grant for runs back, leaving her one for agents.
func (w *world) withoutRuns() {
	w.c.Users = userdir.Static(userdir.User{ID: aliceID, GitHub: "e2e-alice", GitHubID: 1001, Organizations: []string{strings.ToLower(owner)},
		Federated: map[string]v1alpha1.FederatedAccess{strings.ToLower(owner): {Agents: true}}})
}

// The organization's access only with an admin's grant for runs (step 15b): without it, the labeller's subscription.
func TestLabellerFederatedGrant(t *testing.T) {
	t.Run("no grant for runs, personal not allowed: refused, with what to do", func(t *testing.T) {
		w := labellerWorld(t, false)
		w.withoutRuns()
		n := w.start("ghp_alice", "angband:me")
		cm := w.comments(n)
		if len(w.runs.starts) != 0 || len(cm) != 1 || !strings.Contains(cm[0], "anthropic=personal, a personal subscription") ||
			!strings.Contains(cm[0], "angband users federated e2e-alice "+owner+" runs") || strings.Contains(cm[0], "prefers") {
			t.Errorf("starts %+v, comments %q", w.runs.starts, cm)
		}
	})
	t.Run("no grant for runs, personal allowed: her subscription", func(t *testing.T) {
		w := labellerWorld(t, true)
		w.withoutRuns()
		w.start("ghp_alice", "angband:me")
		if len(w.runs.starts) != 1 || w.runs.starts[0].Credentials["anthropic"] != "personal" {
			t.Errorf("starts %+v", w.runs.starts)
		}
	})
	t.Run("another provider, no grant for runs: her own key, the provider's default", func(t *testing.T) {
		w := labellerWorld(t, false)
		w.withoutRuns()
		w.runs.credentials = agent.Credentials{"gemini": {Default: "personal", Choices: map[string]agent.Credential{
			"personal": {Secret: "GEMINI_API_KEY"}, "federated": {Secret: "GOOGLE_FEDERATED", ByGrant: true}}}}
		w.runs.prefs = map[string]map[string]string{aliceNS: {"gemini": "federated"}}
		w.start("ghp_alice", "angband:me")
		if len(w.runs.starts) != 1 || w.runs.starts[0].Credentials["gemini"] != "personal" {
			t.Errorf("starts %+v", w.runs.starts)
		}
	})
	t.Run("no subscription to fall back to: refused", func(t *testing.T) {
		w := labellerWorld(t, true)
		w.withoutRuns()
		delete(w.runs.credentials["anthropic"].Choices, "personal")
		n := w.start("ghp_alice", "angband:me")
		if cm := w.comments(n); len(w.runs.starts) != 0 || len(cm) != 1 || !strings.Contains(cm[0], "no subscription to use instead") {
			t.Errorf("starts %+v, comments %q", w.runs.starts, cm)
		}
	})
}

// The repository's organization, granted by an admin (plans/granted-organizations.md, step C): without it, no run,
// whatever the labeller's permission on GitHub and their Claude access there.
func TestLabellerOrganization(t *testing.T) {
	for name, orgs := range map[string][]string{"none": nil, "another": {"another-org"}} {
		t.Run(name, func(t *testing.T) {
			w := labellerWorld(t, true)
			u, _ := w.c.Users.ByID(aliceID)
			u.Organizations = orgs
			w.c.Users.Set(u)
			n := w.start("ghp_alice", "angband:me")
			cm := w.comments(n)
			if len(w.runs.starts) != 0 || len(cm) != 1 || len(w.labels(n)) != 0 || strings.Contains(cm[0], aliceID) ||
				!strings.Contains(cm[0], "no Angband admin granted @E2E-Alice the organization "+owner) ||
				!strings.Contains(cm[0], "angband users organizations e2e-alice "+owner+" grant") {
				t.Errorf("starts %+v, labels %v, comments %q", w.runs.starts, w.labels(n), cm)
			}
			// Granted since: the label put on again starts it.
			u.Organizations = []string{strings.ToLower(owner)}
			w.c.Users.Set(u)
			w.label("ghp_alice", n, "angband:me")
			w.poll()
			if len(w.runs.starts) != 1 {
				t.Errorf("once granted: starts %+v, comments %q", w.runs.starts, w.comments(n))
			}
		})
	}
}

// start labels a new issue as someone and polls once; it returns the issue.
func (w *world) start(token, label string) int {
	w.t.Helper()
	n := w.issue("Add a test", "please")
	w.label(token, n, label)
	w.poll()
	return n
}

func TestLabellerRuns(t *testing.T) {
	for _, c := range []struct {
		name, token, label string
		ns, user           string
		creds              map[string]string
	}{
		// Since step 15d, federated is the labeller's run too, on the organization's access.
		{"federated, by a user: hers, the organization's access", "ghp_alice", "angband:fed", aliceNS, aliceID, map[string]string{"anthropic": "federated"}},
		{"labeller, by a user (another case): her namespace, her default", "ghp_alice", "angband:me", aliceNS, aliceID, map[string]string{"anthropic": "federated"}},
		{"labeller-or-federated, by a user", "ghp_alice", "angband:me-or-fed", aliceNS, aliceID, map[string]string{"anthropic": "federated"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := labellerWorld(t, false)
			n := w.start(c.token, c.label)
			if len(w.runs.starts) != 1 {
				t.Fatalf("%d runs started, comments %q", len(w.runs.starts), w.comments(n))
			}
			s := w.runs.starts[0]
			if s.Namespace != c.ns || s.Labels[LabelUser] != c.user || !maps.Equal(s.Credentials, c.creds) {
				t.Errorf("namespace %q, user %q, credentials %v: want %q, %q, %v", s.Namespace, s.Labels[LabelUser], s.Credentials, c.ns, c.user, c.creds)
			}
			cm := w.comments(n)
			if len(cm) != 1 || strings.Contains(cm[0], aliceID) || !strings.Contains(cm[0], "as @E2E-Alice, in their namespace") {
				t.Errorf("comments %q", cm)
			}
			// Its end is reported, from her namespace too.
			w.runs.end(w.runs.runs[0].Name, true, 0)
			w.poll()
			if l := w.labels(n); !slices.Equal(l, []string{LabelDone}) || !w.runs.runs[0].Reported {
				t.Errorf("labels %v, reported %v", l, w.runs.runs[0].Reported)
			}
		})
	}
}

// Refused: a labeller trigger by someone who isn't a user; a personal subscription unless allowed; a preference that
// isn't a choice. The label goes, with a comment, and no run starts. The controls: the same with allowPersonal, and
// an API failure (tried again, not refused).
func TestLabellerRefused(t *testing.T) {
	for _, c := range []struct {
		name, token string
		allow       bool
		prefs       map[string]string
		prefErr     error
		want        string
	}{
		{"not a user", "ghp_dan", false, nil, nil, "@dan is not one of this cluster's users"},
		{"personal, not allowed", "ghp_alice", false, map[string]string{"anthropic": "personal"}, nil, "anthropic=personal, a personal subscription"},
		{"a bad preference", "ghp_alice", false, nil, &PreferenceError{Err: fmt.Errorf("your preferences (ConfigMap %s/angband-user): anthropic: \"gold\" is not one of the cluster's choices", aliceNS)}, "can't be used"},
		{"the profile's harness is gone", "ghp_alice", true, nil, &agent.Refusal{Kind: agent.Invalid, Msg: "no harness \"other\" (the cluster has claude)"},
			"the label `angband:me` can't start a run: no harness \"other\""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := labellerWorld(t, c.allow)
			w.runs.prefs = map[string]map[string]string{aliceNS: c.prefs}
			w.runs.prefErr = c.prefErr
			n := w.start(c.token, "angband:me")
			if len(w.runs.starts) != 0 {
				t.Errorf("a run started: %+v", w.runs.starts)
			}
			cm := w.comments(n)
			if len(cm) != 1 || !strings.Contains(cm[0], c.want) || strings.Contains(cm[0], aliceID) {
				t.Errorf("comments %q: want one with %q, and no id", cm, c.want)
			}
			if l := w.labels(n); len(l) != 0 {
				t.Errorf("labels %v: want none", l)
			}
		})
	}
	t.Run("personal, allowed: the control", func(t *testing.T) {
		w := labellerWorld(t, true)
		w.runs.prefs = map[string]map[string]string{aliceNS: {"anthropic": "personal"}}
		w.start("ghp_alice", "angband:me")
		if len(w.runs.starts) != 1 || w.runs.starts[0].Credentials["anthropic"] != "personal" || w.runs.starts[0].Namespace != aliceNS {
			t.Errorf("starts %+v", w.runs.starts)
		}
	})
	t.Run("the API fails: tried again", func(t *testing.T) {
		w := labellerWorld(t, false)
		w.runs.prefErr = errors.New("connection refused")
		n := w.issue("Add a test", "")
		w.label("ghp_alice", n, "angband:me")
		if err := w.c.Poll(context.Background()); err == nil || !strings.Contains(err.Error(), "connection refused") {
			t.Errorf("poll: %v", err)
		}
		if l := w.labels(n); !slices.Equal(l, []string{"angband:me"}) || len(w.comments(n)) != 0 {
			t.Errorf("labels %v, comments %q: want the label kept, no comment", l, w.comments(n))
		}
	})
}

// A run that can't start in a user's namespace (angband-authz's refusal names the user's id): the comment hides it.
func TestLabellerStartFailsHidesID(t *testing.T) {
	w := labellerWorld(t, false)
	w.runs.fail = fmt.Errorf("grant not accepted: no CLAUDE_OAUTH for user %s: store it with angband secrets set CLAUDE_OAUTH (an admin: scripts/store.sh put --env <env> --user %s CLAUDE_OAUTH -)", aliceID, aliceID)
	n := w.issue("Add a test", "")
	w.label("ghp_alice", n, "angband:me")
	_ = w.c.Poll(context.Background())
	cm := w.comments(n)
	if len(cm) != 1 || strings.Contains(cm[0], aliceID) || !strings.Contains(cm[0], "--user <id>") {
		t.Errorf("comments %q", cm)
	}
}

// Step 15d: a run is always its labeller's; runAs says which access. federated is the organization's, the labeller
// granted it for runs, whatever their preference; the cluster's default is a person's subscription.
func TestEveryRunIsTheLabellers(t *testing.T) {
	t.Run("someone who isn't a user: refused, whatever the trigger", func(t *testing.T) {
		for _, label := range []string{"angband:fed", "angband:me-or-fed"} {
			w := labellerWorld(t, true)
			n := w.start("ghp_dan", label)
			if cm := w.comments(n); len(w.runs.starts) != 0 || len(cm) != 1 || !strings.Contains(cm[0], "@dan is not one of this cluster's users") {
				t.Errorf("%s: starts %+v, comments %q", label, w.runs.starts, cm)
			}
		}
	})
	t.Run("federated, not granted for runs: refused, with what to do", func(t *testing.T) {
		w := labellerWorld(t, true)
		w.withoutRuns()
		n := w.start("ghp_alice", "angband:fed")
		cm := w.comments(n)
		if len(w.runs.starts) != 0 || len(cm) != 1 || !strings.Contains(cm[0], "runs on the organization's access (anthropic=federated)") ||
			!strings.Contains(cm[0], "angband users federated e2e-alice "+owner+" runs") {
			t.Errorf("starts %+v, comments %q", w.runs.starts, cm)
		}
	})
	t.Run("federated, she prefers her subscription: the organization's still", func(t *testing.T) {
		w := labellerWorld(t, false)
		w.runs.prefs = map[string]map[string]string{aliceNS: {"anthropic": "personal"}}
		w.start("ghp_alice", "angband:fed")
		if len(w.runs.starts) != 1 || w.runs.starts[0].Credentials["anthropic"] != "federated" {
			t.Errorf("starts %+v", w.runs.starts)
		}
	})
	personalDefault := func(allow bool) *world {
		w := labellerWorld(t, allow)
		pr := w.runs.credentials["anthropic"]
		pr.Default = "personal"
		w.runs.credentials["anthropic"] = pr
		return w
	}
	t.Run("the default, a subscription, allowed: hers", func(t *testing.T) {
		w := personalDefault(true)
		w.start("ghp_alice", "angband:me")
		if len(w.runs.starts) != 1 || w.runs.starts[0].Credentials["anthropic"] != "personal" || w.runs.starts[0].Namespace != aliceNS {
			t.Errorf("starts %+v", w.runs.starts)
		}
	})
	// A refusal on a subscription says what to do: an admin allows subscriptions, or she prefers the organization's
	// access, which an admin grants her first when she hasn't it.
	t.Run("the default, a subscription, not allowed, granted: refused, prefer the organization's", func(t *testing.T) {
		w := personalDefault(false)
		n := w.start("ghp_alice", "angband:me")
		cm := w.comments(n)
		if len(w.runs.starts) != 0 || len(cm) != 1 || !strings.Contains(cm[0], "an admin allows it (controller.allowPersonal)") ||
			!strings.Contains(cm[0], "@E2E-Alice prefers the organization's access (anthropic=federated: Settings, on Angband's web UI), "+
				"which an admin granted them on "+owner+" for runs") || strings.Contains(cm[0], "angband users federated") {
			t.Errorf("starts %+v, comments %q", w.runs.starts, cm)
		}
	})
	t.Run("the default, a subscription, not allowed, not granted: refused, the grant and the preference", func(t *testing.T) {
		w := personalDefault(false)
		w.withoutRuns()
		n := w.start("ghp_alice", "angband:me")
		cm := w.comments(n)
		if len(w.runs.starts) != 0 || len(cm) != 1 ||
			!strings.Contains(cm[0], "(angband users federated e2e-alice "+owner+" runs) and @E2E-Alice prefers the organization's access") {
			t.Errorf("starts %+v, comments %q", w.runs.starts, cm)
		}
	})
}
