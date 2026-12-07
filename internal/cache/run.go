package cache

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"
)

// Options are angband-cache's settings (environment variables in cmd/angband-cache).
type Options struct {
	ConfigFile     string // the JSON configuration (Config)
	Dir            string // the cache's volume
	Listen         string // the proxy, for the gateway (default :8080)
	AdminListen    string // the admin API, for the API server's service proxy (default :8081)
	Egress         string // host:port to dial for misses: the gateway's pass-through listener ("" = direct)
	ExtraRootsFile string // PEM CAs trusted upstream besides the system's (the e2e tests' fake upstream)
	OTLPEndpoint   string
	PodName        string
	Log            *slog.Logger
}

// Run serves until ctx is done, then shuts both listeners down.
func Run(ctx context.Context, o Options) error {
	log := o.Log
	cfg, err := LoadConfig(o.ConfigFile)
	if err != nil {
		return err
	}
	m, shutdownMetrics, err := setupTelemetry(ctx, o.OTLPEndpoint, o.PodName, log)
	if err != nil {
		return err
	}
	defer shutdownMetrics(context.Background())
	stats := NewStats(m)
	store, err := OpenStore(o.Dir, cfg.MaxBytes, stats.evicted)
	if err != nil {
		return fmt.Errorf("store %s: %w", o.Dir, err)
	}
	if err := registerGauges(m, store, cfg.MaxBytes); err != nil {
		return err
	}
	t, err := upstreamTransport(o.ExtraRootsFile)
	if err != nil {
		return err
	}
	if o.ExtraRootsFile != "" {
		log.Warn("upstream: extra trusted roots (a test setting)", "file", o.ExtraRootsFile)
	}
	b, n := store.Usage()
	hosts := make([]string, 0, len(cfg.Hosts))
	for h := range cfg.Hosts {
		hosts = append(hosts, h)
	}
	log.Info("angband-cache starting", "hosts", hosts, "entries", n, "bytes", b, "maxBytes", cfg.MaxBytes,
		"egress", map[bool]string{true: o.Egress, false: "direct"}[o.Egress != ""])

	proxy := NewProxy(cfg, store, UpstreamClient(o.Egress, t), log, stats)
	servers := []*http.Server{
		{Addr: def(o.Listen, ":8080"), Handler: proxy, ReadHeaderTimeout: 10 * time.Second},
		{Addr: def(o.AdminListen, ":8081"), Handler: NewAdmin(store, cfg, stats, log), ReadHeaderTimeout: 10 * time.Second},
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		ln, err := net.Listen("tcp", s.Addr)
		if err != nil {
			return err
		}
		go func() { errc <- s.Serve(ln) }()
	}
	select {
	case <-ctx.Done():
	case err := <-errc:
		return err
	}
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, s := range servers {
		if err := s.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Warn("shutdown", "addr", s.Addr, "err", err)
		}
	}
	return nil
}

func def(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

// upstreamTransport trusts the system's roots, plus extraRoots if set. nil means http.DefaultTransport's settings.
func upstreamTransport(extraRoots string) (*http.Transport, error) {
	if extraRoots == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(extraRoots)
	if err != nil {
		return nil, fmt.Errorf("extra roots: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("extra roots: no certificate in %s", extraRoots)
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return t, nil
}
