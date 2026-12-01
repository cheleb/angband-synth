package authz

import (
	"context"
	"net"
	"net/http"
	"time"
)

// NewTokenClient is the HTTP client of the minting sources (anthropic-wif, github-app).
// With egress set (host:port, phase 8b: the gateway's pass-through listener), every connection is dialed there
// instead of the URL's host; TLS still uses and verifies the URL's host name, so the gateway can only route it,
// by SNI, to that named host. angband-authz has no direct internet access (NetworkPolicy), so without egress
// the exchanges fail closed. base may be nil (http.DefaultTransport); tests pass one trusting their server.
func NewTokenClient(egress string, base *http.Transport, timeout time.Duration) *http.Client {
	if base == nil {
		base = http.DefaultTransport.(*http.Transport)
	}
	t := base.Clone()
	if egress != "" {
		d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		t.Proxy = nil
		t.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, egress)
		}
	}
	return &http.Client{Transport: t, Timeout: timeout}
}
