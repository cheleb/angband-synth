// Package egress is how Angband's own services reach the internet: through the egress gateway's pass-through
// listener (by SNI, TLS end to end), never directly (their NetworkPolicies allow no internet). angband-authz uses it
// for its token traffic, angband-api for GitHub's login.
package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

// Transport is the clients' transport: the default one, or (extraRoots set) one trusting those CAs on
// top of the system's. Only the end-to-end tests set it, to reach their fake providers.
func Transport(extraRoots string) (*http.Transport, error) {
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

// Client is an HTTP client through the egress gateway (angband-authz's minting sources, angband-api's GitHub login).
// With egress set (host:port, phase 8b: the gateway's pass-through listener), every connection is dialed there
// instead of the URL's host; TLS still uses and verifies the URL's host name, so the gateway can only route it,
// by SNI, to that named host. angband-authz has no direct internet access (NetworkPolicy), so without egress
// the exchanges fail closed. base may be nil (http.DefaultTransport); tests pass one trusting their server.
func Client(egress string, base *http.Transport, timeout time.Duration) *http.Client {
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
