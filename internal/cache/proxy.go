package cache

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Refusal reasons: fixed codes, in logs, metrics and the response body.
const (
	RefusedMethod      = "method"      // not GET or HEAD
	RefusedCredentials = "credentials" // Authorization or Cookie: public content only (decision 6)
	RefusedHost        = "host"        // not a configured host
	RefusedQuery       = "query"       // a query string: not a repository path
	RefusedPath        = "path"        // a dot segment, or not absolute
	RefusedTooLarge    = "too_large"   // above maxObjectBytes
)

// Proxy serves cached hosts' requests (the gateway's routes) from the store, fetching misses upstream.
type Proxy struct {
	cfg    *Config
	store  *Store
	client *http.Client
	log    *slog.Logger
	now    func() time.Time
	stats  *Stats

	mu      sync.Mutex
	flights map[string]*flight
}

// flight is one upstream fetch, shared by every request for the same key that arrives while it runs.
type flight struct {
	done chan struct{}
	res  fetchResult
}

type fetchResult struct {
	entry    *Entry // the entry now in the store (status 200 or 404)
	status   int    // otherwise: an upstream status passed on, uncached (3xx with location, or 502 on errors)
	location string
	reason   string // a refusal code, or "upstream"
	err      error
}

// NewProxy builds the proxy. client fetches https://<host><path> (see UpstreamClient).
func NewProxy(cfg *Config, store *Store, client *http.Client, log *slog.Logger, stats *Stats) *Proxy {
	return &Proxy{cfg: cfg, store: store, client: client, log: log, now: time.Now, stats: stats, flights: map[string]*flight{}}
}

// UpstreamClient is the client for misses. With egress set (host:port: the gateway's pass-through listener), every
// connection is dialed there instead of the URL's host; TLS still verifies the URL's host name, so the gateway can
// only route it, by SNI, to that host. Redirects are not followed: they are passed on to the client, whose own
// grant then decides. roots may be nil (the system's).
func UpstreamClient(egress string, tlsRoots *http.Transport) *http.Client {
	t := tlsRoots
	if t == nil {
		t = http.DefaultTransport.(*http.Transport).Clone()
	}
	t.Proxy = nil
	t.ResponseHeaderTimeout = 30 * time.Second
	if egress != "" {
		d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		t.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, egress)
		}
	}
	return &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (p *Proxy) refuse(w http.ResponseWriter, r *http.Request, status int, reason string) {
	p.stats.request(r.Context(), "refused", reason)
	p.log.Warn("refused", "reason", reason, "method", r.Method, "host", r.Host, "path", r.URL.EscapedPath())
	http.Error(w, "angband-cache: refused ("+reason+")", status)
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		p.refuse(w, r, http.StatusMethodNotAllowed, RefusedMethod)
		return
	}
	if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
		p.refuse(w, r, http.StatusForbidden, RefusedCredentials)
		return
	}
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	hc, ok := p.cfg.Hosts[host]
	if !ok {
		p.refuse(w, r, http.StatusForbidden, RefusedHost)
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		p.refuse(w, r, http.StatusBadRequest, RefusedQuery)
		return
	}
	path := r.URL.EscapedPath()
	if !strings.HasPrefix(path, "/") || hasDotSegment(path) {
		p.refuse(w, r, http.StatusBadRequest, RefusedPath)
		return
	}
	key := host + path

	now := p.now()
	old := p.store.Get(key, now)
	if old != nil && old.fresh(now) {
		if p.serve(w, r, old) {
			p.stats.request(r.Context(), "hit", "")
			return
		}
		old = nil // evicted or wiped between Get and Open
	}

	res := p.fetch(key, host, path, hc, old)
	switch {
	case res.entry != nil:
		if p.serve(w, r, res.entry) {
			result := "miss"
			if res.reason == "revalidated" {
				result = "revalidated"
			}
			p.stats.request(r.Context(), result, "")
			return
		}
		p.stats.request(r.Context(), "error", "store")
		http.Error(w, "angband-cache: the entry went away, retry", http.StatusServiceUnavailable)
	case res.reason == RefusedTooLarge:
		p.refuse(w, r, http.StatusBadGateway, RefusedTooLarge)
	case old != nil && old.Status == 200 && res.err != nil:
		// Upstream is failing: an expired copy is better than no build.
		if p.serve(w, r, old) {
			p.stats.request(r.Context(), "stale", "")
			p.log.Warn("served stale", "key", key, "err", res.err)
			return
		}
		fallthrough
	case res.err != nil:
		p.stats.request(r.Context(), "error", "upstream")
		p.log.Error("upstream failed", "key", key, "err", res.err)
		http.Error(w, "angband-cache: upstream failed", http.StatusBadGateway)
	default: // passed on, uncached
		p.stats.request(r.Context(), "passed", "")
		if res.location != "" {
			w.Header().Set("Location", res.location)
		}
		w.WriteHeader(res.status)
	}
}

func hasDotSegment(path string) bool {
	for _, seg := range strings.Split(path, "/") {
		if s := strings.ToLower(seg); s == "." || s == ".." || s == "%2e" || s == "%2e%2e" || s == ".%2e" || s == "%2e." {
			return true
		}
	}
	return false
}

// serve answers from an entry; false if its body can no longer be opened.
func (p *Proxy) serve(w http.ResponseWriter, r *http.Request, e *Entry) bool {
	if e.Status == http.StatusNotFound {
		http.Error(w, "Not Found", http.StatusNotFound)
		return true
	}
	f, err := p.store.Open(e.Key)
	if err != nil {
		return false
	}
	defer f.Close()
	h := w.Header()
	if e.ContentType != "" {
		h.Set("Content-Type", e.ContentType)
	} else {
		h["Content-Type"] = nil // no sniffing: the bytes are passed on as they came
	}
	if e.ETag != "" {
		h.Set("ETag", e.ETag)
	}
	lm, _ := http.ParseTime(e.LastModified)
	http.ServeContent(w, r, "", lm, f) // ranges and conditional requests
	return true
}

// fetch runs one upstream request per key at a time; concurrent callers share its result.
func (p *Proxy) fetch(key, host, path string, hc HostConfig, old *Entry) fetchResult {
	p.mu.Lock()
	if f, ok := p.flights[key]; ok {
		p.mu.Unlock()
		<-f.done
		return f.res
	}
	f := &flight{done: make(chan struct{})}
	p.flights[key] = f
	p.mu.Unlock()

	f.res = p.fetchUpstream(key, host, path, hc, old)
	p.mu.Lock()
	delete(p.flights, key)
	p.mu.Unlock()
	close(f.done)
	return f.res
}

func (p *Proxy) fetchUpstream(key, host, path string, hc HostConfig, old *Entry) fetchResult {
	// Not the client's context: a client that goes away must not cancel a fetch others wait for.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	start := p.now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+path, nil)
	if err != nil {
		return fetchResult{err: err}
	}
	// No client header is forwarded. Go asks for gzip and decodes it, so the store holds the plain bytes.
	req.Header.Set("User-Agent", "angband-cache")
	if old != nil && old.Status == 200 {
		if old.ETag != "" {
			req.Header.Set("If-None-Match", old.ETag)
		}
		if old.LastModified != "" {
			req.Header.Set("If-Modified-Since", old.LastModified)
		}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		p.stats.upstream(ctx, start, p.now(), 0, err)
		return fetchResult{err: err}
	}
	defer resp.Body.Close()
	now := p.now()

	expires := func(ttl time.Duration) time.Time {
		if ttl == 0 {
			return time.Time{}
		}
		return now.Add(ttl)
	}
	switch {
	case resp.StatusCode == http.StatusNotModified && old != nil && old.Status == 200:
		p.stats.upstream(ctx, start, now, 0, nil)
		p.store.Refresh(key, expires(hc.ttl(path)))
		e := *old
		e.Expires = expires(hc.ttl(path))
		return fetchResult{entry: &e, reason: "revalidated"}

	case resp.StatusCode == http.StatusOK:
		if resp.ContentLength > p.cfg.MaxObjectBytes {
			p.stats.upstream(ctx, start, now, 0, nil)
			return fetchResult{reason: RefusedTooLarge}
		}
		tmp, err := p.store.TempFile()
		if err != nil {
			return fetchResult{err: err}
		}
		n, err := io.Copy(tmp, io.LimitReader(resp.Body, p.cfg.MaxObjectBytes+1))
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		p.stats.upstream(ctx, start, p.now(), n, err)
		if err == nil && n > p.cfg.MaxObjectBytes {
			os.Remove(tmp.Name())
			return fetchResult{reason: RefusedTooLarge}
		}
		if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
			err = fmt.Errorf("short body: %d of %d bytes", n, resp.ContentLength)
		}
		if err != nil {
			os.Remove(tmp.Name())
			return fetchResult{err: err}
		}
		e := &Entry{Key: key, Status: 200, Size: n, ContentType: resp.Header.Get("Content-Type"),
			ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"),
			CachedAt: now, Expires: expires(hc.ttl(path)), LastUsed: now}
		if resp.Header.Get("Content-Encoding") != "" && !resp.Uncompressed {
			e.ETag = "" // an encoding we didn't decode: its validators don't describe what's stored
		}
		if err := p.store.Put(e, tmp.Name()); err != nil {
			os.Remove(tmp.Name())
			return fetchResult{err: err}
		}
		p.log.Info("cached", "key", key, "size", n)
		return fetchResult{entry: e}

	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		p.stats.upstream(ctx, start, now, 0, nil)
		e := &Entry{Key: key, Status: 404, CachedAt: now, Expires: now.Add(time.Duration(p.cfg.NotFoundTTL)), LastUsed: now}
		if err := p.store.Put(e, ""); err != nil {
			return fetchResult{err: err}
		}
		return fetchResult{entry: e}

	case resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != http.StatusNotModified:
		p.stats.upstream(ctx, start, now, 0, nil)
		return fetchResult{status: resp.StatusCode, location: resp.Header.Get("Location")}

	default:
		err := fmt.Errorf("upstream answered %s", resp.Status)
		p.stats.upstream(ctx, start, now, 0, err)
		return fetchResult{err: err}
	}
}
