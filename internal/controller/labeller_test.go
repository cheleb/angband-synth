package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/fakeupstream"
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
repositories: [%s/%s]
allowPersonal: %v
users: [{id: %s, github: e2e-alice}]
triggers:
- {label: "angband:fed", profile: orca, command: [orca, "{{.Task}}"]}
- {label: "angband:me", profile: orca, command: [orca, "{{.Task}}"], runAs: labeller}
- {label: "angband:me-or-fed", profile: orca, command: [orca, "{{.Task}}"], runAs: labeller-or-federated}
`, owner, repo, allowPersonal, aliceID), map[string]fakeupstream.User{
		"ghp_alice": {Login: "E2E-Alice", Permission: "write"},
		"ghp_dan":   {Login: "dan", Permission: "write"},
	})
	w.c.Credentials = agent.Credentials{"anthropic": {Default: "federated", Choices: map[string]agent.Credential{
		"federated": {Secret: "ANTHROPIC_FEDERATED"}, "personal": {Secret: SubscriptionSecret}}}}
	return w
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
		ns, user           string // "" and "": federated
		creds              map[string]string
	}{
		{"federated, by a user: as before", "ghp_alice", "angband:fed", "", "", nil},
		{"labeller, by a user (another case): her namespace, her default", "ghp_alice", "angband:me", aliceNS, aliceID, map[string]string{"anthropic": "federated"}},
		{"labeller-or-federated, by a user", "ghp_alice", "angband:me-or-fed", aliceNS, aliceID, map[string]string{"anthropic": "federated"}},
		{"labeller-or-federated, by someone else: federated", "ghp_dan", "angband:me-or-fed", "", "", nil},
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
			if len(cm) != 1 || strings.Contains(cm[0], aliceID) || (c.user != "") != strings.Contains(cm[0], "in their namespace") {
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
	w.runs.fail = fmt.Errorf("grant not accepted: no CLAUDE_OAUTH for user %s: store it with scripts/store.sh put --env e2e --user %s CLAUDE_OAUTH -", aliceID, aliceID)
	n := w.issue("Add a test", "")
	w.label("ghp_alice", n, "angband:me")
	_ = w.c.Poll(context.Background())
	cm := w.comments(n)
	if len(cm) != 1 || strings.Contains(cm[0], aliceID) || !strings.Contains(cm[0], "--user <id>") {
		t.Errorf("comments %q", cm)
	}
}

func TestLabellerConfig(t *testing.T) {
	base := `
pollInterval: 60s
maxRuns: 2
repositories: [o/r]
users: [{id: ` + aliceID + `, github: Alice}]
triggers: [{label: "angband:me", profile: orca, command: [orca], runAs: labeller}]
`
	cfg, err := ParseConfig([]byte(base))
	if err != nil {
		t.Fatalf("the control: %v", err)
	}
	if u, ok := cfg.UserOf("aLiCe"); !ok || u.ID != aliceID {
		t.Errorf("UserOf ignoring case: %v %v", u, ok)
	}
	if ns := cfg.Namespaces("angband-agents"); !slices.Equal(ns, []string{"angband-agents", aliceNS}) {
		t.Errorf("namespaces %v", ns)
	}
	fed, _ := ParseConfig([]byte(strings.Replace(base, "runAs: labeller", "runAs: federated", 1)))
	if fed == nil || fed.Labeller() || len(fed.Namespaces("angband-agents")) != 1 {
		t.Error("federated only: the users' namespaces aren't the controller's")
	}
	for name, c := range map[string][2]string{
		"an unknown policy":       {"runAs: labeller", "runAs: anyone"},
		"labeller with no users":  {"users: [{id: " + aliceID + ", github: Alice}]", "users: []"},
		"an id that isn't a UUID": {"id: " + aliceID, "id: alice"},
		"a handle twice":          {"github: Alice}]", "github: Alice}, {id: b0b00000-0000-4000-8000-000000000002, github: ALICE}]"},
		"no handle":               {"github: Alice", "github: \"\""},
	} {
		if _, err := ParseConfig([]byte(strings.Replace(base, c[0], c[1], 1))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
