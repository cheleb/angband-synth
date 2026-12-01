package authz

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// T68 (unit): with egress set, the connection goes to the egress address, while TLS and Host use the URL's name.
func TestTokenClientEgress(t *testing.T) {
	var sni, host string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sni, host = r.TLS.ServerName, r.Host
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	base := srv.Client().Transport.(*http.Transport) // trusts the test server's certificate (valid for example.com)
	c := NewTokenClient(strings.TrimPrefix(srv.URL, "https://"), base, 5*time.Second)
	resp, err := c.Get("https://example.com/token")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "ok" || sni != "example.com" || host != "example.com" {
		t.Fatalf("body=%q sni=%q host=%q", b, sni, host)
	}
	// The certificate is still checked against the URL's name: a name the server's certificate doesn't cover fails.
	if _, err := c.Get("https://api.github.com/token"); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("want a certificate error for a name the egress endpoint can't prove, got %v", err)
	}
}
