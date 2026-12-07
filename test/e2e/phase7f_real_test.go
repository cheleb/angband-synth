//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

// Phase 7f, stage 2 (plans/phase-7f-stage-2.md, decision 8): "an artifact is downloaded from the internet once for
// the cluster", seen on the real Maven Central. Agents need no JVM for it: curl fetches a release jar as a build
// tool would.

const (
	// A real release, fixed: a release never changes, so its checksum is written here (Maven Central's .sha1).
	realJar     = "junit/junit/4.13.2/junit-4.13.2.jar"
	realJarSHA1 = "8ac9e16d933b6fb43bc7f576336b8f4d7eb5ba12"
)

// fetchJar downloads https://repo1.maven.org/maven2/<path> in an agent and returns the HTTP status and the file's
// SHA-1 (the body is binary: it stays in the pod).
func (e *env) fetchJar(t *testing.T, pod, path string) (code, sha1 string) {
	t.Helper()
	r := e.sh(t, pod, `curl -s -m 60 -o /tmp/t98.jar -w '%{http_code}' https://repo1.maven.org/maven2/`+path+
		` && echo && sha1sum /tmp/t98.jar | cut -d' ' -f1; rm -f /tmp/t98.jar`)
	code, sha1, _ = strings.Cut(strings.TrimSpace(r.stdout), "\n")
	return code, sha1
}

func TestPhase7fReal(t *testing.T) {
	stage2(t, "the real Maven Central")
	E.grant(t, "cache-real-a", map[string]any{"secrets": []any{}, "hosts": mavenHosts})
	E.grant(t, "cache-real-b", map[string]any{"secrets": []any{}, "hosts": mavenHosts})
	a := E.agent(t, "agent-cache-real-a", "cache-real-a", agentOpts{})
	b := E.agent(t, "agent-cache-real-b", "cache-real-b", agentOpts{})
	for _, p := range []string{a, b} {
		t.Cleanup(func() { E.deletePod(t, p) })
	}

	t.Run("T98 two agents, one download from Maven Central", func(t *testing.T) {
		key := "repo1.maven.org/maven2/" + realJar
		// This key only, not the whole cache: on OrbStack it serves real agents too.
		if _, err := E.cacheAdmin().Delete(bg(t), key, false); err != nil {
			t.Fatal(err)
		}
		before, err := E.cacheAdmin().Stats(bg(t))
		if err != nil {
			t.Fatal(err)
		}
		t0 := time.Now()
		for _, pod := range []string{a, b} {
			if code, sum := E.fetchJar(t, pod, realJar); code != "200" || sum != realJarSHA1 {
				t.Fatalf("%s: HTTP %s, SHA-1 %q, want 200 and %s", pod, code, sum, realJarSHA1)
			}
		}
		after, err := E.cacheAdmin().Stats(bg(t))
		if err != nil {
			t.Fatal(err)
		}
		// Other agents may use the cache meanwhile (OrbStack): at least one of each, and the log says which key.
		d := func(k string) int64 { return after.Requests[k] - before.Requests[k] }
		if d("miss") < 1 || d("hit") < 1 {
			t.Errorf("misses %d, hits %d: want one of each at least\nbefore %+v\nafter %+v", d("miss"), d("hit"), before, after)
		}
		if !E.cached(t, key) {
			t.Errorf("%s isn't in the cache", key)
		}
		n := 0
		eventually(10*time.Second, 500*time.Millisecond, func() bool {
			n = 0
			for _, l := range ParseLogs(E.logs(t, E.egress, cacheSel, t0)) {
				if l.Str("msg") == "cached" && l.Str("key") == key {
					n++
				}
			}
			return n >= 1
		})
		if n != 1 {
			t.Errorf("angband-cache logged %d downloads of %s, want 1", n, key)
		}
	})
}
