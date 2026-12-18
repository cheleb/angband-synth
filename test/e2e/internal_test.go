//go:build e2e

package e2e

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	nethttp "net/http"
	"strings"
	"testing"
	"time"
)

// With api.internal, the public port serves the web UI and never angband-api, whatever name the client sends: the API's
// in the handshake, or the web UI's there and the API's in the request. The API's own port serves the API only.
func TestInternalAPI(t *testing.T) {
	c := apiConnect(t)
	const webName = "web.angband-e2e.test"
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(c.ca)) {
		t.Fatal("no CA")
	}
	// get asks for a path with one name in the handshake and another in the request.
	get := func(addr, sni, host, path string) (int, string, error) {
		conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: pool, ServerName: sni, MinVersion: tls.VersionTLS12})
		if err != nil {
			return 0, "", err
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
		if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", path, host); err != nil {
			return 0, "", err
		}
		resp, err := nethttp.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), err
	}

	t.Run("T130a controls: each name on its own port", func(t *testing.T) {
		if code, body, err := get(c.fwd.addr, apiName, apiName, "/v1/info"); err != nil || code != nethttp.StatusOK {
			t.Errorf("the API on its port: %d %s %v", code, trunc(body, 200), err)
		}
		if code, body, err := get(c.web.addr, webName, webName, "/api/health"); err != nil || code != nethttp.StatusOK {
			t.Errorf("the web UI on the public port: %d %s %v", code, trunc(body, 200), err)
		}
	})
	t.Run("T130b the public port has no certificate for the API's name", func(t *testing.T) {
		code, body, err := get(c.web.addr, apiName, apiName, "/v1/info")
		if err == nil {
			t.Fatalf("answered: %d %s", code, trunc(body, 200))
		}
		// Refused in the handshake, by the gateway: not a name the certificate doesn't have, nor a broken port-forward.
		if s := err.Error(); !strings.Contains(s, "EOF") && !strings.Contains(s, "reset") {
			t.Errorf("want the connection closed in the handshake, got %v", err)
		}
	})
	t.Run("T130c nor does it route a request for it", func(t *testing.T) {
		for _, host := range []string{apiName, apiName + ":8444"} {
			if code, body, err := get(c.web.addr, webName, host, "/v1/info"); err != nil || code != nethttp.StatusNotFound || body != "" {
				t.Errorf("Host: %s: want the gateway's empty 404, got %d %s %v", host, code, trunc(body, 200), err)
			}
		}
	})
	t.Run("T130d the API's port serves nothing else", func(t *testing.T) {
		if code, body, err := get(c.fwd.addr, webName, webName, "/api/health"); err == nil {
			t.Errorf("the web UI answered there: %d %s", code, trunc(body, 200))
		}
	})
}
