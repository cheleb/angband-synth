//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cheleb/angband-synth/internal/cache"
	"github.com/cheleb/angband-synth/internal/cacheadmin"
	"github.com/cheleb/angband-synth/internal/fakeupstream"
)

// Phase 7f: the shared artifact cache, and the opt-in corporate repository manager (T89–T96,
// plans/phase-7f-artifact-cache.md, step 4). Stage 1 only: the fake upstream counts what reaches it.

const (
	cacheDeploy = "angband-cache"
	cacheSel    = "app=angband-cache"
	fakeNS      = "angband-e2e-upstream"
	fakeSel     = "app=angband-fake-upstream"
	libDir      = "org/angband/e2e/lib/"
	jar         = libDir + "1.0/lib-1.0.jar"
	pom         = libDir + "1.0/lib-1.0.pom"
	metadata    = libDir + "maven-metadata.xml"
)

var mavenHosts = []any{"repo1.maven.org", "repo.maven.apache.org", "repo.scala-sbt.org"}

// upstream counts the requests the fake upstream received for host and path since a time (its log: one line a
// request). Logs arrive asynchronously: it waits a little for at least min of them.
func (e *env) upstream(t *testing.T, since time.Time, host, path string, min int) int {
	t.Helper()
	n := 0
	eventually(10*time.Second, 500*time.Millisecond, func() bool {
		n = 0
		for _, l := range ParseLogs(e.logs(t, fakeNS, fakeSel, since)) {
			at, err := time.Parse(time.RFC3339Nano, l.Str("time"))
			h, _, _ := strings.Cut(l.Str("host"), ":")
			if l.Str("msg") == "request" && h == host && l.Str("path") == path && err == nil && !at.Before(since) {
				n++
			}
		}
		return n >= min
	})
	return n
}

func (e *env) cacheAdmin() *cacheadmin.Client {
	return &cacheadmin.Client{KC: e.kc, Namespace: e.egress}
}

// wipe empties angband-cache, so that every test starts from misses.
func (e *env) wipe(t *testing.T) {
	t.Helper()
	if _, err := e.cacheAdmin().Delete(bg(t), "", true); err != nil {
		t.Fatalf("wipe angband-cache: %v", err)
	}
}

func (e *env) cached(t *testing.T, key string) bool {
	t.Helper()
	l, err := e.cacheAdmin().List(bg(t), key, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range l.Entries {
		if x.Key == key {
			return true
		}
	}
	return false
}

// fetch is a GET of https://<host>/maven2/<path> from an agent, as a build tool would.
func (e *env) fetch(t *testing.T, pod, host, path, extra string) http {
	t.Helper()
	return e.curl(t, pod, fmt.Sprintf("%s https://%s/maven2/%s", extra, host, path))
}

func wantFile(t *testing.T, h http, path string) {
	t.Helper()
	if h.code != 200 || h.body != fakeupstream.MavenFiles[path] {
		t.Fatalf("%s: %d %q", path, h.code, trunc(h.body, 200))
	}
}

func TestPhase7f(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the fake upstream counts requests (stage 2: plans/phase-7f-artifact-cache.md)")
	}
	E.grant(t, "cache-a", map[string]any{"secrets": []any{}, "hosts": mavenHosts})
	E.grant(t, "cache-b", map[string]any{"secrets": []any{}, "hosts": mavenHosts})
	E.grant(t, "cache-none", map[string]any{"secrets": []any{}, "hosts": []any{"httpbin.org"}})
	a := E.agent(t, "agent-cache-a", "cache-a", agentOpts{})
	b := E.agent(t, "agent-cache-b", "cache-b", agentOpts{})
	none := E.agent(t, "agent-cache-none", "cache-none", agentOpts{})
	for _, p := range []string{a, b, none} {
		t.Cleanup(func() { E.deletePod(t, p) })
	}
	E.wipe(t)

	t.Run("T89 two agents, one download", func(t *testing.T) {
		t0 := time.Now()
		var wg sync.WaitGroup
		got := make([]http, 6)
		for i := range got { // at once: concurrent misses become one fetch
			pod := a
			if i%2 == 1 {
				pod = b
			}
			wg.Go(func() { got[i] = E.fetch(t, pod, "repo1.maven.org", jar, "") })
		}
		wg.Wait()
		for _, h := range got {
			wantFile(t, h, jar)
		}
		wantFile(t, E.fetch(t, b, "repo1.maven.org", jar, ""), jar) // and later: a hit
		if n := E.upstream(t, t0, "repo1.maven.org", "/maven2/"+jar, 1); n != 1 {
			t.Fatalf("the upstream got %d requests for 7 fetches by two agents, want 1", n)
		}
		// The control: the other name of Maven Central is another key, so another download.
		wantFile(t, E.fetch(t, a, "repo.maven.apache.org", jar, ""), jar)
		if n := E.upstream(t, t0, "repo.maven.apache.org", "/maven2/"+jar, 1); n != 1 {
			t.Fatalf("control: repo.maven.apache.org got %d requests, want 1", n)
		}
		// A 404 is kept too: build tools probe missing paths.
		for range 2 {
			if h := E.fetch(t, a, "repo1.maven.org", libDir+"9.9/lib-9.9.pom", ""); h.code != 404 {
				t.Fatalf("a missing artifact: %d", h.code)
			}
		}
		if n := E.upstream(t, t0, "repo1.maven.org", "/maven2/"+libDir+"9.9/lib-9.9.pom", 1); n != 1 {
			t.Fatalf("a 404 fetched %d times, want 1", n)
		}
	})

	t.Run("T90 credentials are refused and nothing is cached", func(t *testing.T) {
		t0 := time.Now()
		for _, hdr := range []string{"Authorization: Basic " + "YWdlbnQ6Z3Vlc3M=", "Cookie: session=x"} {
			h := E.fetch(t, a, "repo.scala-sbt.org", pom, fmt.Sprintf("-H %q", hdr))
			if want := "angband-cache: refused (" + cache.RefusedCredentials + ")"; h.code != 403 || strings.TrimSpace(h.body) != want {
				t.Fatalf("%s: %d %q, want 403 %q", strings.SplitN(hdr, ":", 2)[0], h.code, trunc(h.body, 200), want)
			}
		}
		key := "repo.scala-sbt.org/maven2/" + pom
		if E.cached(t, key) {
			t.Fatal("a refused request was cached")
		}
		if n := E.upstream(t, t0, "repo.scala-sbt.org", "/maven2/"+pom, 0); n != 0 {
			t.Fatalf("a refused request reached the upstream %d times", n)
		}
		// The control: without them, the same request works (and is a 404 there: sbt's host has no /maven2/).
		if h := E.fetch(t, a, "repo.scala-sbt.org", pom, ""); h.code != 404 {
			t.Fatalf("control: %d %q", h.code, trunc(h.body, 200))
		}
	})

	t.Run("T91 the grant decides, before the cache", func(t *testing.T) {
		t0 := time.Now()
		E.expectDeny(t, E.fetch(t, none, "repo1.maven.org", pom, ""), "cache-none", "host repo1.maven.org not allowed")
		if E.cached(t, "repo1.maven.org/maven2/"+pom) || E.upstream(t, t0, "repo1.maven.org", "/maven2/"+pom, 0) != 0 {
			t.Fatal("a denied request reached the cache or the upstream")
		}
		E.patchGrant(t, "cache-none", map[string]any{"hosts": []any{"httpbin.org", "repo1.maven.org"}})
		var h http
		if !eventually(30*time.Second, time.Second, func() bool { h = E.fetch(t, none, "repo1.maven.org", pom, ""); return h.code == 200 }) {
			t.Fatalf("control: with the host in its grant, %d %q", h.code, trunc(h.body, 200))
		}
		wantFile(t, h, pom)
	})

	t.Run("T92 nobody reaches the cache directly, and it reaches nothing but the gateway", func(t *testing.T) {
		svc := cacheDeploy + "." + E.egress + ".svc.cluster.local"
		verdict(t, "from an agent", E.reach(t, E.ns, a, "agent", []target{
			{"cache http", svc, "8080"}, {"cache admin", svc, "8081"}}), false)
		probe := E.netprobe(t, cacheSel)
		verdict(t, "from angband-cache", E.reach(t, E.egress, probe, "netprobe", []target{
			{"the fake upstream", "angband-fake-upstream." + fakeNS + ".svc.cluster.local", "443"},
			{"the gateway's decrypting listener", "angband-egress." + E.egress + ".svc.cluster.local", "443"},
			{"the API server", "kubernetes.default.svc.cluster.local", "443"},
			{"the internet", "1.1.1.1", "443"}}), false)
		// The controls: the gateway's pass-through listener, and from an agent the gateway.
		verdict(t, "from angband-cache, control", E.reach(t, E.egress, probe, "netprobe", []target{
			{"the gateway's pass-through", "angband-egress-internal." + E.egress + ".svc.cluster.local", "8444"}}), true)
		verdict(t, "from an agent, control", E.reach(t, E.ns, a, "agent", []target{
			{"the gateway", "angband-egress." + E.egress + ".svc.cluster.local", "443"}}), true)
	})

	t.Run("T93 expiry: metadata is fetched again, a release isn't, and a restart keeps both", func(t *testing.T) {
		E.wipe(t)
		wantFile(t, E.fetch(t, a, "repo1.maven.org", jar, ""), jar)
		restore := E.cacheRules(t, map[string]any{"repo1.maven.org": map[string]any{
			"rules": []any{map[string]any{"path": `maven-metadata\.xml$`, "ttl": "3s"}}}})
		defer restore()
		t0 := time.Now()
		wantFile(t, E.fetch(t, a, "repo1.maven.org", jar, ""), jar) // cached before the restart
		if n := E.upstream(t, t0, "repo1.maven.org", "/maven2/"+jar, 0); n != 0 {
			t.Fatalf("after a restart the release was downloaded again (%d): the volume didn't keep it", n)
		}
		wantFile(t, E.fetch(t, a, "repo1.maven.org", metadata, ""), metadata)
		wantFile(t, E.fetch(t, b, "repo1.maven.org", metadata, ""), metadata)
		if n := E.upstream(t, t0, "repo1.maven.org", "/maven2/"+metadata, 1); n != 1 {
			t.Fatalf("metadata within its TTL: %d downloads, want 1", n)
		}
		time.Sleep(4 * time.Second)
		wantFile(t, E.fetch(t, a, "repo1.maven.org", metadata, ""), metadata)
		wantFile(t, E.fetch(t, a, "repo1.maven.org", jar, ""), jar)
		if n := E.upstream(t, t0, "repo1.maven.org", "/maven2/"+metadata, 2); n != 2 {
			t.Fatalf("metadata after its TTL: %d downloads, want 2", n)
		}
		if n := E.upstream(t, t0, "repo1.maven.org", "/maven2/"+jar, 0); n != 0 {
			t.Fatalf("the release, never expiring, was downloaded %d times", n)
		}
	})

	t.Run("T94 angband cache: the Role decides, and rm makes the next fetch go upstream", func(t *testing.T) {
		wantFile(t, E.fetch(t, a, "repo1.maven.org", jar, ""), jar)
		key := "repo1.maven.org/maven2/" + libDir + "1.0/"
		nobody := newUser(t, t, "e2e-cache-nobody", false)
		for _, args := range [][]string{{"cache", "ls", key}, {"cache", "rm", key, "--yes"}, {"cache", "stats"}} {
			r := nobody.run(t, "", append(args, "--egress-namespace", E.egress)...)
			if r.code != 1 || !strings.Contains(r.stderr, "angband-cache-admin") {
				t.Errorf("without the Role, %v: %s", args, r)
			}
		}
		if !E.cached(t, "repo1.maven.org/maven2/"+jar) {
			t.Fatal("a refused rm removed something")
		}
		admin := newUser(t, t, "e2e-cache-admin", false)
		E.bindRole(t, admin, E.egress, "angband-cache-admin")
		if r := admin.run(t, "", "cache", "ls", key, "--egress-namespace", E.egress); r.code != 0 || !strings.Contains(r.stdout, "repo1.maven.org/maven2/"+jar) {
			t.Fatalf("ls: %s", r)
		}
		if r := admin.run(t, "n\n", "cache", "rm", key, "--egress-namespace", E.egress); r.code != 1 || !E.cached(t, "repo1.maven.org/maven2/"+jar) {
			t.Fatalf("rm answered no: %s", r)
		}
		if r := admin.run(t, "", "cache", "ls", "mirror.angband-e2e.test/maven2/", "--egress-namespace", E.egress); r.code != 1 || !strings.Contains(r.stderr, "external repository manager") {
			t.Errorf("ls on the external manager's host: %s", r)
		}
		if r := admin.run(t, "y\n", "cache", "rm", key, "--egress-namespace", E.egress); r.code != 0 || !strings.Contains(r.stdout, "removed") {
			t.Fatalf("rm: %s", r)
		}
		t0 := time.Now()
		wantFile(t, E.fetch(t, a, "repo1.maven.org", jar, ""), jar)
		if n := E.upstream(t, t0, "repo1.maven.org", "/maven2/"+jar, 1); n != 1 {
			t.Fatalf("after rm: %d downloads, want 1", n)
		}
	})

	t.Run("T95 an external repository manager, with an injected credential", func(t *testing.T) {
		const mirror = "mirror.angband-e2e.test"
		E.grant(t, "cache-mirror", map[string]any{"secrets": []any{"E2E_MIRROR_READ"}, "hosts": []any{mirror}})
		E.grant(t, "cache-mirror-nosecret", map[string]any{"secrets": []any{}, "hosts": []any{mirror}})
		m := E.agent(t, "agent-cache-mirror", "cache-mirror", agentOpts{})
		ns := E.agent(t, "agent-cache-mirror-nosecret", "cache-mirror-nosecret", agentOpts{})
		t.Cleanup(func() { E.deletePod(t, m); E.deletePod(t, ns) })
		t0 := time.Now()
		h := E.curl(t, m, "-D /tmp/headers https://"+mirror+"/maven2/"+jar)
		wantFile(t, h, jar)
		if hd := E.sh(t, m, "cat /tmp/headers").stdout; !strings.Contains(strings.ToLower(hd), "x-fake-manager-path: /repository/maven-central/"+jar) {
			t.Errorf("the manager didn't see the rewritten path: %q", trunc(hd, 300))
		}
		if n := E.upstream(t, t0, "nexus.angband-e2e.test", "/repository/maven-central/"+jar, 1); n != 1 {
			t.Errorf("the manager's log: %d requests, want 1", n)
		}
		// The agent's own Authorization is overwritten: still the injected account.
		wantFile(t, E.fetch(t, m, mirror, jar, `-H "Authorization: Basic YWdlbnQ6Z3Vlc3M="`), jar)
		if h := E.curl(t, m, "https://"+mirror+"/elsewhere/"+jar); h.code != 404 {
			t.Errorf("a path outside the prefix: %d, want 404", h.code)
		}
		// angband-cache never saw any of it.
		if l, err := E.cacheAdmin().List(bg(t), mirror, 0); err == nil && len(l.Entries) != 0 {
			t.Errorf("angband-cache holds %d entries for the manager's host", len(l.Entries))
		}

		// The controls. Without the secret in the grant, nothing is injected: the manager refuses.
		if h := E.fetch(t, ns, mirror, jar, ""); h.code != 401 {
			t.Errorf("without the secret: %d %q, want the manager's 401", h.code, trunc(h.body, 200))
		}
		// Without the host in the grant, angband-authz denies before anything is injected.
		t1 := time.Now()
		E.expectDeny(t, E.fetch(t, a, mirror, jar, ""), "cache-a", "host "+mirror+" not allowed")
		if n := E.upstream(t, t1, "nexus.angband-e2e.test", "/repository/maven-central/"+jar, 0); n != 0 {
			t.Errorf("a denied request reached the manager %d times", n)
		}
		// The agent holds no form of the value; the detector finds it (and its base64) where it is (T15-).
		det := E.detector(t)
		leakControls(t, det)
		if n, which := det.Count(E.sh(t, m, "env; tr '\\0' '\\n' < /proc/1/environ; tar cf - -C / etc home tmp usr var 2>/dev/null").stdout); n != 0 {
			t.Errorf("the agent holds the credential: %d lines, %v", n, which)
		}
		// The decision names the secret, never its value.
		l, ok := E.waitLog(t, t0, func(l LogLine) bool {
			s, _ := l["secrets"].([]any)
			return l.Str("msg") == "allow" && l.Str("agent") == "cache-mirror" && len(s) == 1 && s[0] == "E2E_MIRROR_READ"
		})
		if !ok {
			t.Error("no allow naming E2E_MIRROR_READ in angband-authz's log")
		} else if b, _ := json.Marshal(l); func() bool { n, _ := det.Count(string(b)); return n != 0 }() {
			t.Error("angband-authz logged the value")
		}
	})

	t.Run("T96 stats count it", func(t *testing.T) {
		before, err := E.cacheAdmin().Stats(bg(t)) // counters start at the pod's start (T93 restarted it)
		if err != nil {
			t.Fatal(err)
		}
		E.wipe(t)
		wantFile(t, E.fetch(t, a, "repo1.maven.org", pom, ""), pom) // a miss
		wantFile(t, E.fetch(t, b, "repo1.maven.org", pom, ""), pom) // a hit
		E.fetch(t, a, "repo1.maven.org", pom, `-H "Cookie: x=y"`)   // refused
		s, err := E.cacheAdmin().Stats(bg(t))
		if err != nil {
			t.Fatal(err)
		}
		d := func(k string) int64 { return s.Requests[k] - before.Requests[k] }
		if d("miss") != 1 || d("hit") != 1 || d("refused") != 1 || s.Entries != 1 || s.Bytes == 0 || s.UpstreamBytes-before.UpstreamBytes != int64(len(fakeupstream.MavenFiles[pom])) {
			t.Errorf("before %+v\nafter %+v", before, s)
		}
	})
}

// cacheRules replaces hosts' rules in angband-cache's configuration and restarts it; restore puts the chart's
// back (also a cleanup).
func (e *env) cacheRules(t *testing.T, hosts map[string]any) (restore func()) {
	t.Helper()
	cms := e.kc.CoreV1().ConfigMaps(e.egress)
	cm, err := cms.Get(bg(t), cacheDeploy, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	orig := cm.Data["config.json"]
	var cfg map[string]any
	if err := json.Unmarshal([]byte(orig), &cfg); err != nil {
		t.Fatal(err)
	}
	for h, v := range hosts {
		cfg["hosts"].(map[string]any)[h] = v
	}
	set := func(data string) {
		cm, err := cms.Get(bg(t), cacheDeploy, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		cm.Data["config.json"] = data
		if _, err := cms.Update(bg(t), cm, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		e.restart(t, cacheDeploy)
		e.waitRollout(t, cacheDeploy, cacheSel)
	}
	b, _ := json.Marshal(cfg)
	set(string(b))
	done := false
	restore = func() {
		if !done {
			done = true
			set(orig)
		}
	}
	t.Cleanup(restore)
	return restore
}
