package authz

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// Extra roots: a server signed by an unknown CA is refused by default, accepted once that CA is an extra root;
// a file without a certificate is an error, not a silent "trust nothing more".
func TestTokenTransportExtraRoots(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer srv.Close()
	if _, err := NewTokenClient("", nil, 5*time.Second).Get(srv.URL); err == nil {
		t.Fatal("an unknown CA must be refused without extra roots")
	}
	f := filepath.Join(t.TempDir(), "roots.pem")
	_ = os.WriteFile(f, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644)
	base, err := tokenTransport(f)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewTokenClient("", base, 5*time.Second).Get(srv.URL)
	if err != nil {
		t.Fatalf("with the extra root: %v", err)
	}
	resp.Body.Close()
	_ = os.WriteFile(f, []byte("not a certificate"), 0o644)
	if _, err := tokenTransport(f); err == nil {
		t.Fatal("a file with no certificate must be an error")
	}
	if b, err := tokenTransport(""); b != nil || err != nil {
		t.Fatalf("no file: %v %v", b, err)
	}
}
