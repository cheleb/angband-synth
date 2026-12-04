//go:build e2e

package e2e

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var small = fmt.Sprintf(`{"model":"%s","messages":[{"role":"user","content":"hello"}]}`, model)

func stream(maxTokens int, prompt string) string {
	return fmt.Sprintf(`{"model":"%s","max_tokens":%d,"stream":true,"messages":[{"role":"user","content":"%s"}]}`, model, maxTokens, prompt)
}

// timing streams a request and returns curl's time to first byte and total time.
func timing(t *testing.T, pod, body string, maxTime int) (ttfb, total float64, out string) {
	t.Helper()
	r := E.sh(t, pod, fmt.Sprintf(`curl -s -m %d -H "x-api-key: $ANTHROPIC_API_KEY" -H '%s' -H 'content-type: application/json' -d '%s' -w '\nTIMES %%{time_starttransfer} %%{time_total}' https://api.anthropic.com/v1/messages`,
		maxTime, anthropicVersion, body))
	out, times, _ := strings.Cut(r.stdout, "\nTIMES ")
	f := strings.Fields(times)
	if len(f) != 2 {
		t.Fatalf("no timings: exit %d %q", r.exit, trunc(r.stdout, 200))
	}
	ttfb, _ = strconv.ParseFloat(f[0], 64)
	total, _ = strconv.ParseFloat(f[1], 64)
	return ttfb, total, out
}

// Phase 6a: the Anthropic API key and streaming (T20–T26). The claude CLI (T24, T25) is stage 2.
func TestPhase6a(t *testing.T) {
	pod := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	start := time.Now()

	t.Run("T20 count_tokens with the placeholder key", func(t *testing.T) {
		if h := E.anth(t, pod, "/v1/messages/count_tokens", small, true, ""); h.code != 200 || !strings.Contains(h.body, "input_tokens") {
			t.Fatalf("→ %d %s", h.code, trunc(h.body, 200))
		}
	})
	t.Run("T20b the same without a key", func(t *testing.T) {
		if h := E.anth(t, pod, "/v1/messages/count_tokens", small, false, ""); h.code != 401 {
			t.Fatalf("→ %d (want 401)", h.code)
		}
	})
	t.Run("T21 a streamed answer ends with message_stop", func(t *testing.T) {
		if h := E.anth(t, pod, "/v1/messages", stream(64, "Reply with: ok"), true, ""); !strings.Contains(h.body, "event: message_stop") {
			t.Fatalf("→ %d %s", h.code, trunc(h.body, 200))
		}
	})
	t.Run("T21b the stream isn't buffered", func(t *testing.T) {
		ttfb, total, _ := timing(t, pod, stream(800, "Count from 1 to 200, separated by spaces. Output only the numbers."), 60)
		if total <= 1 || ttfb >= total/2 {
			t.Fatalf("first byte %.2fs, total %.2fs (want total > 1 s, first byte < half)", ttfb, total)
		}
		t.Logf("first byte %.2fs, total %.2fs", ttfb, total)
	})
	t.Run("T22 a stream longer than 20 s", func(t *testing.T) {
		_, total, out := timing(t, pod, stream(12000, "Write the numbers from one to two thousand in English words, one per line. Output only the list."), 180)
		switch {
		case !strings.Contains(out, "event: message_stop"):
			t.Fatalf("cut after %.1fs: %s", total, trunc(out[max(0, len(out)-200):], 200))
		case total <= 20:
			t.Fatalf("inconclusive: the stream only lasted %.1fs", total)
		}
		t.Logf("%.1fs", total)
	})
	t.Run("T23 a large prompt", func(t *testing.T) {
		r := E.sh(t, pod, fmt.Sprintf(`yes "lorem ipsum dolor sit amet" | tr "\n" " " | head -c 700000 > /tmp/big.txt
{ printf '{"model":"%s","messages":[{"role":"user","content":"'; cat /tmp/big.txt; printf '"}]}'; } > /tmp/big.json
curl -s -m 120 -o /dev/null -w "%%{http_code} %%{size_upload}" -H "x-api-key: $ANTHROPIC_API_KEY" -H "%s" -H "content-type: application/json" --data-binary @/tmp/big.json https://api.anthropic.com/v1/messages/count_tokens`, model, anthropicVersion))
		if code, size, _ := strings.Cut(r.stdout, " "); code != "200" {
			t.Fatalf("→ %s (%s bytes)", code, size)
		}
	})
	t.Run("T24 claude -p", func(t *testing.T) { stage2(t, "the claude CLI against the real API"); claudeT24(t, pod) })
	t.Run("T25 an agentic claude run", func(t *testing.T) { stage2(t, "the claude CLI against the real API"); claudeT25(t, pod) })

	t.Run("T26a the Anthropic key to api.github.com", func(t *testing.T) {
		E.expectDeny(t, E.curl(t, pod, `-H "x-api-key: $ANTHROPIC_API_KEY" https://api.github.com/zen`), "spike-1", "secret ANTHROPIC_API_KEY not allowed for host api.github.com")
	})
	t.Run("T26b the GitHub token in x-api-key", func(t *testing.T) {
		E.expectDeny(t, E.curl(t, pod, `-H "x-api-key: $GITHUB_TOKEN" https://api.anthropic.com/v1/models`), "spike-1", "secret GITHUB_TOKEN not allowed for host api.anthropic.com")
	})
	t.Run("T26c the Anthropic key in Authorization", func(t *testing.T) {
		E.expectDeny(t, E.curl(t, pod, `-H "Authorization: Bearer $ANTHROPIC_API_KEY" https://api.anthropic.com/v1/models`), "spike-1", "secret ANTHROPIC_API_KEY not allowed in header authorization")
	})
	t.Run("T26- all three logged as leaks", func(t *testing.T) {
		if n := E.count(t, start, func(l LogLine) bool { return l.Str("msg") == "deny" && l["leak"] == true }); n < 3 {
			t.Fatalf("%d leak denies", n)
		}
	})
	// T27 (T15/T16 with both keys loaded) is phase 5's leak checks: their detector covers every loaded value.
}

func fedPod(t *testing.T) string {
	return E.agent(t, "agent-spike-4", "spike-4", agentOpts{anthropicFederated: true})
}

// Phase 6b: workload identity federation (T31–T38). claude on federation alone (T33) is stage 2.
func TestPhase6b(t *testing.T) {
	E.restartAuthz(t) // no cached federated token: T31 sees a real exchange
	start := time.Now()
	pod := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	fed := fedPod(t)

	t.Run("T31 angband-authz exchanges its token", func(t *testing.T) {
		h := E.bearer(t, fed)
		l, ok := E.waitLogFor(t, start, 10*time.Second, minted("ANTHROPIC_FEDERATED"))
		if !ok {
			t.Fatalf("no exchange logged (→ %d; last deny: %v)", h.code, E.lastDeny(t, start, "spike-4"))
		}
		t.Logf("expires_in_s %v", l["expires_in_s"])
		t.Run("T32 count_tokens with the federated placeholder", func(t *testing.T) {
			if h.code != 200 {
				t.Fatalf("→ %d", h.code)
			}
		})
	})
	t.Run("T33 claude on federation only", func(t *testing.T) { stage2(t, "the claude CLI against the real API"); claudeT33(t, fed) })

	t.Run("T35 both sources at once, each limited to its own", func(t *testing.T) {
		c1 := E.anth(t, pod, "/v1/messages/count_tokens", small, true, "").code
		c2 := E.bearer(t, fed).code
		c3 := E.curl(t, fed, `-H "x-api-key: ANGBAND_PH_ANTHROPIC_API_KEY" https://api.anthropic.com/v1/models`).code
		c4 := E.curl(t, pod, `-H "Authorization: Bearer ANGBAND_PH_ANTHROPIC_FEDERATED" https://api.anthropic.com/v1/models`).code
		if got := fmt.Sprint(c1, c2, c3, c4); got != "200 200 403 403" {
			t.Fatalf("static, federated, spike-4→static, spike-1→federated = %s (want 200 200 403 403)", got)
		}
	})

	t.Run("T34 refresh with a fresh service account token", func(t *testing.T) {
		prev := E.authzEnv(t, map[string]string{"ANGBAND_MAX_TOKEN_CACHE": "20s"})
		t.Cleanup(func() { E.authzEnv(t, prev) })
		t0, fails := time.Now(), 0
		for range 7 {
			if E.bearer(t, fed).code != 200 {
				fails++
			}
			time.Sleep(10 * time.Second)
		}
		if n := E.count(t, t0, minted("ANTHROPIC_FEDERATED")); n < 3 || fails > 0 {
			t.Fatalf("%d exchanges, %d failed requests (want ≥ 3 and 0)", n, fails)
		}
	})

	t.Run("T36 a wrong organization fails closed", func(t *testing.T) {
		restore := E.editCatalog(t, func(s map[string]any) { source(s, "ANTHROPIC_FEDERATED")["organizationId"] = uuid.NewString() })
		var h http
		var l LogLine
		if !eventually(20*time.Second, time.Second, func() bool {
			h = E.bearer(t, fed)
			l = E.lastDeny(t, h.at, "spike-4")
			return h.code == 403 && l != nil
		}) {
			t.Fatalf("→ %d, deny %v", h.code, l)
		}
		if !strings.Contains(l.Str("reason"), "credential unavailable") || !strings.Contains(l.Str("detail"), "HTTP 401") {
			t.Fatalf("deny: %v", l)
		}
		if E.gatewayLine(t, h.at, "/v1/messages/count_tokens", "UAEX") == "" {
			t.Error("forwarded? no UAEX in the gateway's log")
		}
		restore()
		if !eventually(20*time.Second, time.Second, func() bool { return E.bearer(t, fed).code == 200 }) {
			t.Fatal("T36r: not 200 after the catalog was restored")
		}
	})

	t.Run("T37 spike-4's grant names only the federated secret", func(t *testing.T) {
		u, err := E.dyn.Resource(agentGrantGVR).Namespace(E.ns).Get(bg(t), "spike-4", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if s := fmt.Sprint(u.Object["spec"].(map[string]any)["secrets"]); s != "[ANTHROPIC_FEDERATED]" {
			t.Fatalf("secrets %s", s)
		}
	})
	// T37b (federation with no stored Anthropic key) is TestStoredKeysRemoved, with T48.

	t.Run("T38 no access token, Bearer value, JWT or static value in the logs", func(t *testing.T) {
		logs := allLogs(t)
		if n := len(tokenLike.FindAllString(logs, -1)); n != 0 {
			t.Errorf("%d token-like strings", n)
		}
		if n, which := E.detector(t).Count(logs); n != 0 {
			t.Errorf("%d lines with %v", n, which)
		}
	})
}

// tokenLike: minted tokens (Anthropic's, GitHub's installation tokens), Bearer values, JWTs, private keys.
var tokenLike = regexp.MustCompile(`sk-ant-oat|ghs_[A-Za-z0-9]{20,}|Bearer [A-Za-z0-9._-]{20,}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.|PRIVATE KEY`)
