package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/logsvc"
)

// TestTokenCopy: the CLI's requests to angband-logs carry the token client-go actually sends, again in
// logsvc.TokenHeader (the service proxy consumes Authorization); with a client certificate there's none to copy.
func TestTokenCopy(t *testing.T) {
	var got, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, auth = r.Header.Get(logsvc.TokenHeader), r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"Service","apiVersion":"v1","metadata":{"name":"x"}}`))
	}))
	defer srv.Close()
	call := func(cfg *rest.Config) {
		t.Helper()
		got, auth = "", ""
		kc, err := kubernetes.NewForConfig(withTokenCopy(cfg))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := kc.CoreV1().RESTClient().Get().AbsPath("/api/v1/namespaces/n/services/x").DoRaw(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	call(&rest.Config{Host: srv.URL, BearerToken: "alice-token"})
	if got != "alice-token" || auth != "Bearer alice-token" {
		t.Errorf("a bearer token: copied %q (Authorization %q)", got, auth)
	}
	call(&rest.Config{Host: srv.URL, BearerToken: "admin-token", Impersonate: rest.ImpersonationConfig{UserName: "bob"}})
	if got != "admin-token" {
		t.Errorf("with impersonation: copied %q", got)
	}
	call(&rest.Config{Host: srv.URL})
	if got != "" {
		t.Errorf("no token (a certificate): copied %q", got)
	}
}
