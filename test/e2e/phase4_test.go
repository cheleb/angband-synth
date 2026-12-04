//go:build e2e

package e2e

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Phase 4: per-run identity and grants (T5, T8, T9, T10b).
func TestPhase4(t *testing.T) {
	api := `-H "Authorization: Bearer $GITHUB_TOKEN" https://api.github.com/repos/` + E.repo
	p1 := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	p2 := E.agent(t, "agent-spike-2", "spike-2", agentOpts{})
	pn := E.agent(t, "agent-nolabel", "", agentOpts{noLabel: true})

	t.Run("T5 spike-1 with the placeholder", func(t *testing.T) {
		if h := E.curl(t, p1, api); h.code != 200 {
			t.Fatalf("→ %d", h.code)
		}
	})
	t.Run("T8a spike-2 has no grant", func(t *testing.T) { E.expectDeny(t, E.curl(t, p2, api), "spike-2", "no grant for agent spike-2") })
	t.Run("T8b a pod without the agent label", func(t *testing.T) { E.expectDeny(t, E.curl(t, pn, api), "", "unknown caller") })
	t.Run("T8c spike-2 without a placeholder", func(t *testing.T) {
		E.expectDeny(t, E.curl(t, p2, "https://api.github.com/zen"), "spike-2", "no grant for agent spike-2")
	})

	// T8e: a new pod is known by the time it's Ready, or soon after.
	E.deletePod(t, "agent-spike-3")
	p3 := E.agent(t, "agent-spike-3", "spike-3", agentOpts{})
	t.Run("T8e a new pod's first 200", func(t *testing.T) {
		t0, tries, first := time.Now(), 0, 0
		ok := eventually(30*time.Second, 500*time.Millisecond, func() bool {
			c := E.curl(t, p3, "https://api.github.com/zen").code
			if tries++; first == 0 {
				first = c
			}
			return c == 200
		})
		if !ok {
			t.Fatalf("no 200 within 30 s (first %d)", first)
		}
		t.Logf("first response %d, first 200 after %.1fs (%d tries)", first, time.Since(t0).Seconds(), tries)
	})
	t.Run("T8d spike-3's host list", func(t *testing.T) {
		if c := E.curl(t, p3, "https://api.github.com/zen").code; c != 200 {
			t.Fatalf("api.github.com (on its list) → %d", c)
		}
		E.expectDeny(t, E.curl(t, p3, "https://httpbin.org/get"), "spike-3", "host httpbin.org not allowed")
	})

	t.Run("T9 revoking a grant", func(t *testing.T) {
		E.deleteGrant(t, "spike-1")
		t.Cleanup(func() { E.restoreGrants(t) })
		t0 := time.Now()
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return E.curl(t, p1, api).code == 403 }) {
			t.Fatal("still allowed 30 s after the delete")
		}
		t.Logf("403 after %.1fs", time.Since(t0).Seconds())
		E.restoreGrants(t)
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return E.curl(t, p1, api).code == 200 }) {
			t.Fatal("T9r: not allowed again 30 s after the restore")
		}
	})

	t.Run("T10b a deleted pod leaves the identity map", func(t *testing.T) {
		ip := E.podIP(t, E.ns, p3)
		t0 := time.Now()
		if err := E.kc.CoreV1().Pods(E.ns).Delete(bg(t), p3, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, ok := E.waitLogFor(t, t0, 30*time.Second, func(l LogLine) bool { return l.Str("msg") == "pod removed" && l.Str("ip") == ip }); !ok {
			t.Fatalf("no 'pod removed' for %s within 30 s", ip)
		}
		t.Logf("removed %.1fs after the delete", time.Since(t0).Seconds())
	})
}
