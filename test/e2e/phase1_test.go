//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

// Phase 1: the gateway decrypts and re-encrypts (the spike's T1a–T2).
func TestPhase1(t *testing.T) {
	pod := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})

	t.Run("T1a zen through the gateway", func(t *testing.T) {
		if h := E.curl(t, pod, "https://api.github.com/zen"); h.code != 200 {
			t.Fatalf("api.github.com/zen → %d (exit %d)", h.code, h.exit)
		}
	})

	t.Run("T1b the pod sees Angband's CA", func(t *testing.T) {
		r := E.sh(t, pod, "curl -sv -o /dev/null -m 15 https://api.github.com/zen 2>&1 | grep -i 'issuer:' | head -1")
		if iss := must(t, "issuer", r.stdout); !strings.Contains(iss, "CN=Angband CA") {
			t.Fatalf("issuer %q", trunc(iss, 200))
		}
	})

	t.Run("T1c the gateway sees the pod's IP", func(t *testing.T) {
		ip := E.podIP(t, E.ns, pod)
		at := time.Now()
		E.curl(t, pod, "https://api.github.com/zen")
		var line string
		for i := 0; i < 20 && line == ""; i++ {
			for _, l := range strings.Split(E.gatewayLogs(t, at), "\n") {
				if strings.Contains(l, "api.github.com") && strings.Contains(l, "/zen") {
					line = l
				}
			}
			time.Sleep(500 * time.Millisecond)
		}
		if !strings.Contains(must(t, "gateway access log", line), " "+ip+":") {
			t.Fatalf("pod IP %s not the downstream in %q", ip, trunc(line, 400))
		}
	})

	t.Run("T1d git ls-remote", func(t *testing.T) {
		r := E.sh(t, pod, "git ls-remote https://github.com/"+E.repo+" HEAD")
		if r.exit != 0 {
			t.Fatalf("exit %d: %s", r.exit, trunc(r.stderr, 300))
		}
		must(t, "ls-remote", r.stdout)
	})

	t.Run("T2 an expired upstream certificate is refused", func(t *testing.T) {
		const reason = "CERTIFICATE_VERIFY_FAILED"
		for try := 1; try <= 3; try++ {
			h := E.curl(t, pod, "https://expired.badssl.com/")
			time.Sleep(2 * time.Second)
			log := E.gatewayLogs(t, h.at)
			if h.code == 503 && strings.Contains(log, reason) && strings.Contains(log, "certificate_has_expired") {
				return
			}
			t.Logf("attempt %d: %d", try, h.code)
		}
		t.Fatal("no 503 with certificate_has_expired in the gateway log")
	})
}
