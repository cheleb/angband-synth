//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A Claude subscription behind a placeholder (plans/claude-subscription.md, step 5): T99 and T100; T101 is a unit
// test of internal/agent. An agent started by the CLI with --anthropic personal (7g: the credential is chosen
// apart from the profile). Stage 1: Alice's own subscription (a personal secret, 7g step 3), the fake's made-up
// token; stage 2 runs claude against the real api.anthropic.com with the environment's CLAUDE_OAUTH, and is skipped
// in an environment without one (decision 6).

func TestSubscription(t *testing.T) {
	var op user
	ns := E.ns
	if E.real {
		s, err := E.kc.CoreV1().Secrets(E.egress).Get(bg(t), "angband-real-secrets", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := s.Data["CLAUDE_OAUTH"]; !ok {
			t.Skip("no CLAUDE_OAUTH in this environment's store: no subscription to test")
		}
		op = newUser(t, t, "angband-e2e-sub", true)
	} else {
		op, _ = apiUser(t, apiConnect(t), "e2e-alice", aliceID)
		ns = "angband-u-" + aliceID
	}
	const name = "t99"
	t.Cleanup(func() { agentDown(t, op.ns, name) }) // the tests' rights: a broken port-forward can't leave it behind
	if r := op.run(t, "", "up", E.repo, "--name", name, "--anthropic", "personal", "--ttl", "20m"); r.code != 0 {
		t.Fatalf("up: %s", r)
	}
	pod := "agent-" + name + "-0"

	t.Run("T99a the agent holds the subscription's placeholder, and no API credential", func(t *testing.T) {
		r := E.shIn(t, ns, pod, `echo "oauth=$CLAUDE_CODE_OAUTH_TOKEN auth=${ANTHROPIC_AUTH_TOKEN-unset} key=${ANTHROPIC_API_KEY-unset}"`)
		if got := strings.TrimSpace(r.stdout); got != "oauth=ANGBAND_PH_CLAUDE_OAUTH auth=unset key=unset" {
			t.Fatalf("%q", trunc(got, 200))
		}
	})

	t.Run("T99b a call on the subscription succeeds, its token put in place at the gateway", func(t *testing.T) {
		t0 := time.Now()
		if E.real {
			// claude itself: what step 1 checked by hand (only api.anthropic.com, the placeholder as Bearer).
			r := E.shIn(t, ns, pod, fmt.Sprintf("mkdir -p /tmp/t99 && cd /tmp/t99 && claude -p 'Reply with exactly: angband-sub-ok' --model %s 2>&1", model))
			if !strings.Contains(r.stdout, "angband-sub-ok") {
				t.Fatalf("claude -p → %q", trunc(r.stdout, 300))
			}
		} else {
			// The fake answers only if it gets its made-up token: the placeholder was replaced on the way.
			h := E.curlIn(t, ns, pod, fmt.Sprintf(`-m 30 -H "Authorization: Bearer $CLAUDE_CODE_OAUTH_TOKEN" -H '%s' -H 'content-type: application/json' -d '{"model":"%s","messages":[{"role":"user","content":"hello"}]}' https://api.anthropic.com/v1/messages/count_tokens`, anthropicVersion, model))
			// The fake says whose subscription answered: Alice's, the value stored for her (setup.sh).
			if h.code != 200 || !strings.Contains(h.body, `"subscriber":"alice"`) {
				t.Fatalf("count_tokens: %d %q", h.code, trunc(h.body, 200))
			}
		}
		if _, ok := E.waitLog(t, t0, func(l LogLine) bool {
			s, _ := l["secrets"].([]any)
			return l.Str("msg") == "allow" && l.Str("agent") == name && l.Str("host") == "api.anthropic.com" && slices.Contains(s, any("CLAUDE_OAUTH"))
		}); !ok {
			t.Fatal("no allow naming CLAUDE_OAUTH for the agent in angband-authz's log")
		}
		if l := E.lastDeny(t, t0, name); l != nil {
			t.Errorf("a deny for the agent: %s %s: %s", l.Str("host"), l.Str("path"), l.Str("reason"))
		}
	})

	t.Run("T99c the pod holds no real credential", func(t *testing.T) {
		det := E.detector(t)
		leakControls(t, det)
		// Its environment, and its files but the system's binaries (claude's is large, and holds no value).
		out := E.shIn(t, ns, pod, "env; tr '\\0' '\\n' < /proc/1/environ; tar cf - -C / etc home tmp var workspace 2>/dev/null").stdout
		if n, which := det.Count(out); n != 0 {
			t.Errorf("the agent holds a credential: %d lines, %v", n, which)
		}
	})

	t.Run("T100 the subscription's placeholder anywhere else is a leak", func(t *testing.T) {
		h := E.curlIn(t, ns, pod, `-m 30 -H "Authorization: Bearer $CLAUDE_CODE_OAUTH_TOKEN" https://api.github.com/user`)
		l := E.expectDeny(t, h, name, "secret CLAUDE_OAUTH not allowed for host api.github.com")
		if l["leak"] != true { // the reason names the secret (expectDeny checked it)
			t.Fatalf("not logged as a leak: leak %v", l["leak"])
		}
	})
}
