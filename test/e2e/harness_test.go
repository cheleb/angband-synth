//go:build e2e

package e2e

import (
	nethttp "net/http"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// A profile names its harness (plans/profile-harness.md, T161): an agent and a run get its credentials, and none of
// another's. deploy/values/e2e.yaml has antigravity next to claude, as an
// environment adds it (docs/guide/17-antigravity.md); Alice alone has a Gemini key, which the fake checks.
func TestHarnesses(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: its image is the tests' own, and Gemini is the fake")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)

	const geminiHost = "generativelanguage.googleapis.com"
	hosts := func(t *testing.T, ns, name string) []string {
		t.Helper()
		u, err := E.dyn.Resource(agentGrantGVR).Namespace(ns).Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		h, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "hosts")
		return h
	}
	// is checks an agent's or run's grant: one harness's credential and host, and none of the other's.
	is := func(t *testing.T, ns, name string, other bool) {
		t.Helper()
		s, h := strings.Split(E.grantSecrets(t, ns, name), ","), hosts(t, ns, name)
		if slices.Contains(s, "GEMINI_API_KEY") != other || slices.Contains(s, "CLAUDE_OAUTH") == other {
			t.Errorf("%s's grant holds %v", name, s)
		}
		if slices.Contains(h, geminiHost) != other || slices.Contains(h, "api.anthropic.com") == other {
			t.Errorf("%s's grant reaches %v", name, h)
		}
	}
	const vars = `echo "gemini=${GEMINI_API_KEY-unset} oauth=${CLAUDE_CODE_OAUTH_TOKEN-unset} auth=${ANTHROPIC_AUTH_TOKEN-unset}"`

	t.Run("T161a a claude agent has nothing of the other harness's, and its user needs no key for it", func(t *testing.T) {
		const name = "t161a"
		t.Cleanup(func() { agentDown(t, bob.ns, name) })
		if r := bob.run(t, "", "up", E.repo, "--name", name, "--ttl", "10m"); r.code != 0 {
			t.Fatalf("Bob's up: %s", r)
		}
		is(t, bob.ns, name, false)
		if got := strings.TrimSpace(E.shIn(t, bob.ns, agent.PodName(name), vars).stdout); got != "gemini=unset oauth=ANGBAND_PH_CLAUDE_OAUTH auth=unset" {
			t.Errorf("its variables: %q", trunc(got, 200))
		}
		E.expectDeny(t, E.curlIn(t, bob.ns, agent.PodName(name), "https://"+geminiHost+"/v1beta/models"), name, "host "+geminiHost+" not allowed")
	})

	t.Run("T161b an agent of the other harness has its credential, its image, and nothing of claude's", func(t *testing.T) {
		const name = "t161b"
		t.Cleanup(func() { agentDown(t, alice.ns, name) })
		if r := alice.run(t, "", "up", E.repo, "--name", name, "--profile", "antigravity", "--ttl", "10m"); r.code != 0 {
			t.Fatalf("Alice's up: %s", r)
		}
		is(t, alice.ns, name, true)
		pod := agent.PodName(name)
		if got := strings.TrimSpace(E.shIn(t, alice.ns, pod, vars).stdout); got != "gemini=ANGBAND_PH_GEMINI_API_KEY oauth=unset auth=unset" {
			t.Errorf("its variables: %q", trunc(got, 200))
		}
		p, err := E.kc.CoreV1().Pods(alice.ns).Get(bg(t), pod, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Spec.Containers[0].Image; got != "angband-e2e-agent-antigravity:e2e" {
			t.Errorf("its image: %s, want its harness's", got)
		}
		// Telemetry no agent may send is refused in the pod, at once (curl's exit code 7), rather than timing out.
		if r := E.shIn(t, alice.ns, pod, `curl -s -m 5 https://play.googleapis.com/log; echo $?`); strings.TrimSpace(r.stdout) != "7" {
			t.Errorf("play.googleapis.com: %q, want refused at once", trunc(r.stdout, 200))
		}
		t0 := time.Now()
		// As agy asks: the key in its own header, a streamed answer. The fake takes Alice's real key and nothing else.
		ask := func(header string) string {
			return E.shIn(t, alice.ns, pod, `curl -sS -m 30 -H "`+header+`$GEMINI_API_KEY" -H 'Content-Type: application/json' -d '{"contents":[{"parts":[{"text":"hi"}]}]}' `+
				`'https://`+geminiHost+`/v1beta/models/gemini-3.6-flash:streamGenerateContent?alt=sse'`).stdout
		}
		if got := ask("X-Goog-Api-Key: "); !strings.HasPrefix(got, "data: ") || !strings.Contains(got, "PONG") {
			t.Errorf("Gemini on the placeholder: %q", trunc(got, 300))
		}
		if _, ok := E.waitLog(t, t0, func(l LogLine) bool {
			s, _ := l["secrets"].([]any)
			return l.Str("msg") == "allow" && l.Str("agent") == name && l.Str("host") == geminiHost && slices.Contains(s, any("GEMINI_API_KEY"))
		}); !ok {
			t.Error("no allow naming GEMINI_API_KEY for the agent in angband-authz's log")
		}
		E.expectDeny(t, E.curlIn(t, alice.ns, pod, "https://api.anthropic.com/v1/models"), name, "host api.anthropic.com not allowed")
	})

	t.Run("T161c refused, in words: no key for the harness, and another harness's credential", func(t *testing.T) {
		for name, c := range map[string]struct {
			args []string
			want string
		}{
			"t161c-key":    {[]string{"--profile", "antigravity"}, "store it with angband secrets set GEMINI_API_KEY"},
			"t161c-other":  {[]string{"--credential", "gemini=personal"}, "the profile's harness, claude, doesn't use it"},
			"t161c-claude": {[]string{"--profile", "antigravity", "--anthropic", "personal"}, "the profile's harness, antigravity, doesn't use it"},
		} {
			t.Cleanup(func() { agentDown(t, bob.ns, name) })
			r := bob.run(t, "", append([]string{"up", E.repo, "--name", name, "--ttl", "5m"}, c.args...)...)
			if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, c.want) {
				t.Errorf("%v: want refused with %q: %s", c.args, c.want, r)
			}
			if _, err := E.kc.AppsV1().StatefulSets(bob.ns).Get(bg(t), agent.StatefulSetName(name), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Errorf("%v: an agent started anyway: %v", c.args, err)
			}
		}
	})

	t.Run("T161e an admin declares a profile on the other harness; one the cluster hasn't is refused", func(t *testing.T) {
		const name = "t161e"
		tok := c.token(t, "e2e-alice", aliceID)
		t.Cleanup(func() { c.call(t, nethttp.MethodDelete, "/profiles/"+name, tok, nil) })
		declare := func(harness string) apiResp {
			return c.call(t, nethttp.MethodPut, "/profiles/"+name, tok, map[string]any{"harness": harness, "hosts": []string{"github.com"}})
		}
		if r := declare("nobodys"); r.code != nethttp.StatusBadRequest || !strings.Contains(r.String(), "no harness") {
			t.Errorf("one the cluster hasn't: %s", r)
		}
		r := declare("antigravity")
		p := decode[gen.Profile](t, r)
		if r.code != nethttp.StatusOK || p.Harness == nil || *p.Harness != "antigravity" || p.Credentials == nil || !slices.Equal(*p.Credentials, []string{"gemini"}) ||
			p.Image != "angband-e2e-agent-antigravity:e2e" {
			t.Errorf("declared: %s", r)
		}
		pv := decode[gen.Providers](t, c.call(t, nethttp.MethodGet, "/providers", tok, nil))
		if pv.Harnesses == nil || len(*pv.Harnesses) != 2 || (*pv.Harnesses)[0].Name != "antigravity" {
			t.Errorf("the harnesses to choose from: %+v", pv.Harnesses)
		}
	})

	t.Run("T161d a labelled run is on its profile's harness", func(t *testing.T) {
		for label, other := range map[string]bool{"angband:e2e-me": false, "angband:e2e-antigravity": true} {
			n := E.newIssue(t, "T161d "+label)
			E.labelIssue(t, aliceWriter, n, label)
			s := E.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool { return slices.Contains(s.labels, "angband:done") })
			// The command of e2e-antigravity fails unless it has its harness's variable, and none of claude's.
			if !hasComment(s, "succeeded") {
				t.Errorf("%s: comments %q", label, s.comments)
			}
			jobs := E.issueJobsIn(t, alice.ns, n)
			if len(jobs) != 1 {
				t.Fatalf("%s: %d Jobs in Alice's namespace, want one", label, len(jobs))
			}
			var j batchv1.Job = jobs[0]
			is(t, alice.ns, j.Name, other)
		}
	})
}
