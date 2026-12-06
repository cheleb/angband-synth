package cache

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// upstream is a fake repository: it counts requests by path, and the test sets its answers.
type upstream struct {
	srv   *httptest.Server
	mu    sync.Mutex
	hits  map[string]int
	files map[string]string // path → body; absent: 404
	etag  map[string]string
	hold  chan struct{} // if set, answers wait for it
	fail  atomic.Bool   // answer 503
	seen  []http.Header
}

func newUpstream(t *testing.T) *upstream {
	u := &upstream{hits: map[string]int{}, files: map[string]string{}, etag: map[string]string{}}
	u.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.hits[r.URL.Path]++
		u.seen = append(u.seen, r.Header.Clone())
		body, ok := u.files[r.URL.Path]
		etag := u.etag[r.URL.Path]
		hold := u.hold
		u.mu.Unlock()
		if hold != nil {
			<-hold
		}
		switch {
		case u.fail.Load():
			http.Error(w, "down", http.StatusServiceUnavailable)
		case r.URL.Path == "/moved":
			http.Redirect(w, r, "https://elsewhere.example/x", http.StatusFound)
		case !ok:
			http.NotFound(w, r)
		case etag != "" && r.Header.Get("If-None-Match") == etag:
			w.WriteHeader(http.StatusNotModified)
		default:
			if etag != "" {
				w.Header().Set("ETag", etag)
			}
			w.Header().Set("Content-Type", "application/java-archive")
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			io.WriteString(w, body)
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *upstream) set(path, body, etag string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.files[path], u.etag[path] = body, etag
}

func (u *upstream) count(path string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.hits[path]
}

// fixture is a proxy and admin API over a fresh store, fetching from the fake upstream as host "example.com" (the
// name httptest's certificate is for), dialed through the upstream's address as the gateway's would be.
type fixture struct {
	t     *testing.T
	up    *upstream
	dir   string
	cfg   *Config
	proxy *Proxy
	admin *Admin
	clock *time.Time
}

const host = "example.com"

func newFixture(t *testing.T, cfgJSON string) *fixture {
	t.Helper()
	if cfgJSON == "" {
		cfgJSON = `{"hosts": {"example.com": {}}}`
	}
	cfg, err := ParseConfig([]byte(cfgJSON))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, up: newUpstream(t), dir: t.TempDir(), cfg: cfg}
	f.open()
	return f
}

func (f *fixture) open() {
	stats := NewStats(nil)
	store, err := OpenStore(f.dir, f.cfg.MaxBytes, stats.evicted)
	if err != nil {
		f.t.Fatal(err)
	}
	tr := f.up.srv.Client().Transport.(*http.Transport).Clone()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	f.proxy = NewProxy(f.cfg, store, UpstreamClient(f.up.srv.Listener.Addr().String(), tr), log, stats)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	if f.clock != nil {
		now = *f.clock
	}
	f.clock = &now
	f.proxy.now = func() time.Time { return *f.clock }
	f.admin = NewAdmin(store, f.cfg, stats, log)
}

func (f *fixture) advance(d time.Duration) { *f.clock = f.clock.Add(d) }

func (f *fixture) get(path string, hdr ...string) *httptest.ResponseRecorder {
	return f.do(http.MethodGet, host, path, hdr...)
}

func (f *fixture) do(method, h, path string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+h+path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.proxy.ServeHTTP(w, r)
	return w
}

func (f *fixture) adminDo(method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.admin.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

const jar = "/maven2/org/example/lib/1.0/lib-1.0.jar"

func TestHitAndMiss(t *testing.T) {
	f := newFixture(t, "")
	f.up.set(jar, "JAR BYTES", "")
	for i := range 3 {
		w := f.get(jar)
		if w.Code != 200 || w.Body.String() != "JAR BYTES" || w.Header().Get("Content-Type") != "application/java-archive" {
			t.Fatalf("request %d: %d %q %v", i, w.Code, w.Body, w.Header())
		}
	}
	if n := f.up.count(jar); n != 1 {
		t.Errorf("upstream saw %d requests, want 1", n)
	}
	// A release never expires.
	f.advance(365 * 24 * time.Hour)
	f.get(jar)
	if n := f.up.count(jar); n != 1 {
		t.Errorf("after a year, upstream saw %d requests, want 1", n)
	}
	if r := f.proxy.stats.Requests(); r["miss"] != 1 || r["hit"] != 3 {
		t.Errorf("stats %v", r)
	}
	// HEAD and ranges come from the cache too.
	if w := f.do(http.MethodHead, host, jar); w.Code != 200 || w.Body.Len() != 0 {
		t.Errorf("HEAD: %d %q", w.Code, w.Body)
	}
	if w := f.get(jar, "Range", "bytes=4-"); w.Code != http.StatusPartialContent || w.Body.String() != "BYTES" {
		t.Errorf("range: %d %q", w.Code, w.Body)
	}
	if n := f.up.count(jar); n != 1 {
		t.Errorf("upstream saw %d requests, want 1", n)
	}
}

// No client header reaches upstream: only the cache's own.
func TestNoClientHeaderForwarded(t *testing.T) {
	f := newFixture(t, "")
	f.up.set(jar, "x", "")
	f.get(jar, "X-Agent-Secret", "ANGBAND_PH_X", "Accept-Encoding", "br")
	h := f.up.seen[0]
	if h.Get("X-Agent-Secret") != "" || h.Get("User-Agent") != "angband-cache" || h.Get("Accept-Encoding") == "br" {
		t.Errorf("upstream saw %v", h)
	}
}

func TestConcurrentMissesShareOneFetch(t *testing.T) {
	f := newFixture(t, "")
	f.up.set(jar, "JAR", "")
	hold := make(chan struct{})
	f.up.mu.Lock()
	f.up.hold = hold
	f.up.mu.Unlock()
	var wg sync.WaitGroup
	codes := make([]int, 20)
	for i := range codes {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i] = f.get(jar).Code }()
	}
	// Every request is either waiting on the flight or about to find the entry: release once the flight exists.
	deadline := time.Now().Add(5 * time.Second)
	for f.up.count(jar) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(hold)
	wg.Wait()
	for i, c := range codes {
		if c != 200 {
			t.Errorf("request %d: %d", i, c)
		}
	}
	if n := f.up.count(jar); n != 1 {
		t.Errorf("upstream saw %d requests, want 1", n)
	}
}

func TestNotFoundKeptTenMinutes(t *testing.T) {
	f := newFixture(t, "")
	const p = "/maven2/org/example/lib/1.0/lib-1.0.pom"
	for range 3 {
		if w := f.get(p); w.Code != 404 {
			t.Fatalf("%d", w.Code)
		}
	}
	if n := f.up.count(p); n != 1 {
		t.Errorf("upstream saw %d, want 1", n)
	}
	f.advance(9 * time.Minute)
	f.get(p)
	if n := f.up.count(p); n != 1 {
		t.Errorf("after 9 minutes: upstream saw %d, want 1", n)
	}
	f.up.set(p, "<project/>", "")
	f.advance(2 * time.Minute)
	if w := f.get(p); w.Code != 200 || w.Body.String() != "<project/>" {
		t.Errorf("after 11 minutes, published since: %d %q", w.Code, w.Body)
	}
}

func TestMetadataAndSnapshotsExpire(t *testing.T) {
	f := newFixture(t, "")
	meta := "/maven2/org/example/lib/maven-metadata.xml"
	sha := meta + ".sha1"
	snap := "/maven2/org/example/lib/1.1-SNAPSHOT/lib-1.1-20261205.jar"
	listing := "/maven2/org/example/lib/"
	f.up.set(meta, "<metadata v1/>", `"m1"`)
	for _, p := range []string{sha, snap, listing} {
		f.up.set(p, "x", "")
	}
	f.up.set(jar, "JAR", "")
	for _, p := range []string{meta, sha, snap, listing, jar} {
		f.get(p)
	}
	f.advance(11 * time.Minute)
	// The metadata hasn't changed: a conditional request, a 304, the same bytes.
	if w := f.get(meta); w.Code != 200 || w.Body.String() != "<metadata v1/>" {
		t.Fatalf("%d %q", w.Code, w.Body)
	}
	if f.up.count(meta) != 2 || f.up.seen[len(f.up.seen)-1].Get("If-None-Match") != `"m1"` {
		t.Errorf("metadata: %d upstream requests, last %v", f.up.count(meta), f.up.seen[len(f.up.seen)-1])
	}
	if r := f.proxy.stats.Requests(); r["revalidated"] != 1 {
		t.Errorf("stats %v", r)
	}
	// Then it changes.
	f.up.set(meta, "<metadata v2/>", `"m2"`)
	f.advance(11 * time.Minute)
	if w := f.get(meta); w.Body.String() != "<metadata v2/>" {
		t.Errorf("changed metadata: %q", w.Body)
	}
	for _, p := range []string{sha, snap, listing} {
		f.get(p)
		if n := f.up.count(p); n != 2 {
			t.Errorf("%s: upstream saw %d, want 2", p, n)
		}
	}
	f.get(jar)
	if n := f.up.count(jar); n != 1 {
		t.Errorf("the release: upstream saw %d, want 1", n)
	}
}

func TestStaleWhenUpstreamFails(t *testing.T) {
	f := newFixture(t, "")
	meta := "/maven2/org/example/lib/maven-metadata.xml"
	f.up.set(meta, "<metadata/>", "")
	f.get(meta)
	f.advance(11 * time.Minute)
	f.up.fail.Store(true)
	if w := f.get(meta); w.Code != 200 || w.Body.String() != "<metadata/>" {
		t.Errorf("stale: %d %q", w.Code, w.Body)
	}
	// Nothing cached: a 502.
	if w := f.get("/maven2/other.jar"); w.Code != http.StatusBadGateway {
		t.Errorf("no copy: %d", w.Code)
	}
	if r := f.proxy.stats.Requests(); r["stale"] != 1 || r["error"] != 1 {
		t.Errorf("stats %v", r)
	}
	// Errors are not cached.
	f.up.fail.Store(false)
	f.up.set("/maven2/other.jar", "ok", "")
	if w := f.get("/maven2/other.jar"); w.Code != 200 {
		t.Errorf("after recovery: %d", w.Code)
	}
}

func TestRefusals(t *testing.T) {
	f := newFixture(t, "")
	f.up.set(jar, "JAR", "")
	for name, c := range map[string]struct {
		method, host, path string
		hdr                []string
		code               int
	}{
		"Authorization":    {"GET", host, jar, []string{"Authorization", "Basic eDp5"}, 403},
		"a cookie":         {"GET", host, jar, []string{"Cookie", "s=1"}, 403},
		"POST":             {"POST", host, jar, nil, 405},
		"PUT":              {"PUT", host, jar, nil, 405},
		"another host":     {"GET", "evil.example", jar, nil, 403},
		"a query string":   {"GET", host, jar + "?x=1", nil, 400},
		"a dot segment":    {"GET", host, "/maven2/../etc/passwd", nil, 400},
		"an encoded dot":   {"GET", host, "/maven2/%2e%2e/x", nil, 400},
		"a host with port": {"GET", host + ":8443", jar, []string{"Cookie", "s=1"}, 403},
	} {
		t.Run(name, func(t *testing.T) {
			if w := f.do(c.method, c.host, c.path, c.hdr...); w.Code != c.code {
				t.Errorf("%d, want %d: %s", w.Code, c.code, w.Body)
			}
		})
	}
	if n := f.up.count(jar); n != 0 {
		t.Errorf("upstream saw %d requests, want none", n)
	}
	if es, _ := f.proxy.store.List("", 0); len(es) != 0 {
		t.Errorf("cached %v", es)
	}
	// The control: the same request, plain, works.
	if w := f.get(jar); w.Code != 200 {
		t.Errorf("control: %d", w.Code)
	}
}

func TestRedirectPassedOn(t *testing.T) {
	f := newFixture(t, "")
	w := f.get("/moved")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://elsewhere.example/x" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	f.get("/moved")
	if n := f.up.count("/moved"); n != 2 {
		t.Errorf("a redirect was cached: upstream saw %d", n)
	}
}

func TestTooLarge(t *testing.T) {
	f := newFixture(t, `{"hosts": {"example.com": {}}, "maxObjectBytes": 10, "maxBytes": 100}`)
	f.up.set(jar, strings.Repeat("x", 11), "")
	if w := f.get(jar); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), RefusedTooLarge) {
		t.Errorf("%d %q", w.Code, w.Body)
	}
	if b, n := f.proxy.store.Usage(); b != 0 || n != 0 {
		t.Errorf("stored %d bytes, %d entries", b, n)
	}
}

func TestEvictsLeastRecentlyUsed(t *testing.T) {
	f := newFixture(t, `{"hosts": {"example.com": {}}, "maxObjectBytes": 10, "maxBytes": 30}`)
	for _, p := range []string{"/a", "/b", "/c", "/d"} {
		f.up.set(p, "0123456789", "")
	}
	f.get("/a")
	f.get("/b")
	f.get("/c")
	f.advance(time.Second)
	f.get("/a") // /b is now the least recently used
	f.get("/d")
	es, _ := f.proxy.store.List("", 0)
	var keys []string
	for _, e := range es {
		keys = append(keys, strings.TrimPrefix(e.Key, host))
	}
	if strings.Join(keys, " ") != "/a /c /d" {
		t.Errorf("kept %v, want /a /c /d", keys)
	}
	if f.proxy.stats.evictions.Load() != 1 {
		t.Errorf("evictions %d", f.proxy.stats.evictions.Load())
	}
}

func TestSurvivesRestart(t *testing.T) {
	f := newFixture(t, "")
	f.up.set(jar, "JAR", "")
	f.get(jar)
	f.get("/missing")
	f.open() // a new process on the same volume
	if w := f.get(jar); w.Code != 200 || w.Body.String() != "JAR" {
		t.Errorf("%d %q", w.Code, w.Body)
	}
	f.get("/missing")
	if f.up.count(jar) != 1 || f.up.count("/missing") != 1 {
		t.Errorf("upstream saw %d and %d, want 1 and 1", f.up.count(jar), f.up.count("/missing"))
	}
}

func TestAdmin(t *testing.T) {
	f := newFixture(t, "")
	for _, p := range []string{jar, "/maven2/org/example/lib/2.0/lib-2.0.jar", "/maven2/org/other/x.jar"} {
		f.up.set(p, "JAR", "")
		f.get(p)
	}
	list := func(target string) ListResponse {
		w := f.adminDo("GET", target)
		var l ListResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &l) != nil {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body)
		}
		return l
	}
	if l := list("/entries?prefix=example.com/maven2/org/example/"); len(l.Entries) != 2 || l.Truncated || l.Entries[0].Key != host+jar {
		t.Errorf("%+v", l)
	}
	if l := list("/entries?limit=1"); len(l.Entries) != 1 || !l.Truncated {
		t.Errorf("%+v", l)
	}
	// An empty prefix wipes everything: refused without all=true.
	if w := f.adminDo("DELETE", "/entries"); w.Code != 400 {
		t.Errorf("empty prefix: %d", w.Code)
	}
	w := f.adminDo("DELETE", "/entries?prefix=example.com/maven2/org/example/")
	var d DeleteResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Removed != 2 || d.Bytes != 6 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	f.get(jar)
	if n := f.up.count(jar); n != 2 {
		t.Errorf("after the wipe: upstream saw %d, want 2", n)
	}
	var s StatsResponse
	if w := f.adminDo("GET", "/stats"); json.Unmarshal(w.Body.Bytes(), &s) != nil || s.Entries != 2 || s.Bytes != 6 || len(s.Hosts) != 1 || s.Hosts[0] != host || s.Requests["miss"] != 4 || s.UpstreamBytes != 12 {
		t.Errorf("%+v", s)
	}
	if w := f.adminDo("DELETE", "/entries?all=true"); !strings.Contains(w.Body.String(), `"removed":2`) {
		t.Errorf("all: %s", w.Body)
	}
	if w := f.adminDo("POST", "/entries"); w.Code != 405 {
		t.Errorf("POST: %d", w.Code)
	}
}

func TestConfig(t *testing.T) {
	c, err := ParseConfig([]byte(`{"hosts": {"Repo1.Maven.org": {}, "x.example": {"rules": []}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(c.NotFoundTTL) != 10*time.Minute || c.MaxBytes != 16<<30 || c.MaxObjectBytes != 1<<30 {
		t.Errorf("defaults: %+v", c)
	}
	h := c.Hosts["repo1.maven.org"]
	for path, want := range map[string]time.Duration{
		"/maven2/org/x/maven-metadata.xml":        10 * time.Minute,
		"/maven2/org/x/maven-metadata.xml.sha256": 10 * time.Minute,
		"/maven2/org/x/1.0-SNAPSHOT/x.jar":        10 * time.Minute,
		"/maven2/org/x/":                          10 * time.Minute,
		"/maven2/org/x/1.0/x-1.0.jar":             0,
		"/maven2/org/x/1.0/x-1.0.pom.sha1":        0,
	} {
		if got := h.ttl(path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
	if got := c.Hosts["x.example"].ttl("/maven-metadata.xml"); got != 0 {
		t.Errorf("no rules: %v", got)
	}
	for _, bad := range []string{
		`{}`,
		`{"hosts": {"a": {}}, "notFound": "1m"}`,
		`{"hosts": {"a:443": {}}}`,
		`{"hosts": {"a": {"rules": [{"path": "(", "ttl": "1m"}]}}}`,
		`{"hosts": {"a": {}}, "notFoundTTL": "soon"}`,
		`{"hosts": {"a": {}}, "maxBytes": 10, "maxObjectBytes": 20}`,
	} {
		if _, err := ParseConfig([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}
