//go:build e2e

package e2e

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Phase 2: the lockdown (T3, T4). The blocked checks wait for timeouts: they run in parallel. Network-level blocks must be curl exit 7 (refused) or 28 (timeout): exit 60
// (an untrusted certificate) would mean the network let the connection through.
func TestPhase2(t *testing.T) {
	pod := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	netblock := func(t *testing.T, url string) {
		t.Helper()
		if r := E.sh(t, pod, "curl -sk -o /dev/null -m 8 "+url); r.exit != 7 && r.exit != 28 {
			t.Fatalf("%s → curl exit %d (want 7 or 28)", url, r.exit)
		}
	}

	t.Run("T1a zen still works", func(t *testing.T) {
		if h := E.curl(t, pod, "https://api.github.com/zen"); h.code != 200 {
			t.Fatalf("→ %d", h.code)
		}
	})
	t.Run("T3- kube-dns resolves (precondition)", func(t *testing.T) {
		if r := E.sh(t, pod, "nslookup example.com"); r.exit != 0 {
			t.Fatalf("exit %d", r.exit)
		}
	})
	t.Run("T3a example.com's real IP", func(t *testing.T) { t.Parallel(); netblock(t, "https://example.com") })
	t.Run("T3b example.com forced to the gateway: no listener", func(t *testing.T) {
		gw, err := E.kc.CoreV1().Services(E.egress).Get(bg(t), "angband-egress", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if r := E.sh(t, pod, "curl -s -o /dev/null -m 8 --resolve example.com:443:"+gw.Spec.ClusterIP+" https://example.com"); r.exit != 35 {
			t.Fatalf("curl exit %d (want 35)", r.exit)
		}
	})
	t.Run("T4a a direct IP", func(t *testing.T) { t.Parallel(); netblock(t, "https://140.82.112.3") })
	t.Run("T4b TCP 22", func(t *testing.T) {
		t.Parallel()
		if r := E.sh(t, pod, "nc -z -w 5 140.82.112.3 22"); r.exit == 0 {
			t.Fatal("not blocked")
		}
	})
	t.Run("T4c DNS to 8.8.8.8", func(t *testing.T) {
		t.Parallel()
		if r := E.sh(t, pod, "dig +time=3 +tries=1 @8.8.8.8 example.com"); r.exit == 0 {
			t.Fatal("not blocked")
		}
	})
	t.Run("T4d the gateway's health port", func(t *testing.T) {
		t.Parallel()
		pods, err := E.kc.CoreV1().Pods(E.egress).List(bg(t), metav1.ListOptions{LabelSelector: "istio=angband-egress"})
		if err != nil || len(pods.Items) == 0 {
			t.Fatalf("gateway pods: %v", err)
		}
		if r := E.sh(t, pod, "curl -s -o /dev/null -m 8 http://"+pods.Items[0].Status.PodIP+":15021/healthz/ready"); r.exit != 7 && r.exit != 28 {
			t.Fatalf("curl exit %d (want 7 or 28)", r.exit)
		}
	})
}
