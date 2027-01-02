package store

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeTransit is a minimal OpenBao Transit for import: the wrapping key, and import refusing a name it has.
type fakeTransit struct {
	wrapping  *rsa.PrivateKey
	mu        sync.Mutex
	keys      map[string]*rsa.PrivateKey
	deletable string // the key whose config says so
}

func (f *fakeTransit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/auth/kubernetes/login":
		fmt.Fprint(w, `{"auth":{"client_token":"tok","lease_duration":600}}`)
	case r.URL.Path == "/v1/transit/wrapping_key":
		der, _ := x509.MarshalPKIXPublicKey(&f.wrapping.PublicKey)
		b, _ := json.Marshal(map[string]any{"data": map[string]string{"public_key": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}})
		_, _ = w.Write(b)
	case strings.HasPrefix(r.URL.Path, "/v1/transit/keys/") && strings.HasSuffix(r.URL.Path, "/import"):
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/transit/keys/"), "/import")
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.keys[name] != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"errors":["the import path cannot be used with an existing key; use import-version to rotate an existing imported key"]}`)
			return
		}
		if in["exportable"] != false || in["type"] != "rsa-2048" || in["hash_function"] != "SHA256" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		raw, _ := base64.StdEncoding.DecodeString(in["ciphertext"].(string))
		split := f.wrapping.Size()
		aes, err := rsa.DecryptOAEP(sha256.New(), nil, f.wrapping, raw[:split], nil)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		der, err := unwrapKWPForTest(aes, raw[split:])
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		k, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.keys[name] = k.(*rsa.PrivateKey)
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(r.URL.Path, "/v1/transit/keys/"):
		name, config := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/v1/transit/keys/"), "/config")
		f.mu.Lock()
		defer f.mu.Unlock()
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch {
		case f.keys[name] == nil:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"errors":["no existing key named %s could be found"]}`, name)
		case config && r.Method == http.MethodPost && len(in) == 1 && in["deletion_allowed"] == true:
			f.deletable = name
			w.WriteHeader(http.StatusNoContent)
		case !config && r.Method == http.MethodDelete && f.deletable == name:
			delete(f.keys, name)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"errors":["deletion is not allowed for this key"]}`)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// angband-api imports an onboarded organization's App key (step 14e): wrapped, under a new name only.
func TestImportKey(t *testing.T) {
	wrapping, _ := rsa.GenerateKey(rand.Reader, 4096)
	f := &fakeTransit{wrapping: wrapping, keys: map[string]*rsa.PrivateKey{}}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	c := &Client{Addr: srv.URL, Mount: "transit", Role: "angband-test-api", Audience: "openbao", HTTP: srv.Client(),
		JWT: func(context.Context, string) (string, error) { return "sa", nil }}
	app, _ := rsa.GenerateKey(rand.Reader, 2048)
	appPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(app)})

	fp, err := c.ImportKey(context.Background(), "github-app-test_org-c", appPEM)
	if err != nil {
		t.Fatal(err)
	}
	if fp != KeyID(&app.PublicKey) {
		t.Errorf("fingerprint %s, want %s", fp, KeyID(&app.PublicKey))
	}
	if got := f.keys["github-app-test_org-c"]; got == nil || !got.Equal(app) {
		t.Fatal("the store doesn't hold the key")
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	otherPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(other)})
	if _, err := c.ImportKey(context.Background(), "github-app-test_org-c", otherPEM); !errors.Is(err, ErrKeyExists) {
		t.Errorf("a second key under the name: %v, want ErrKeyExists", err)
	}
	if !f.keys["github-app-test_org-c"].Equal(app) {
		t.Error("the key was replaced")
	}
	// An organization removed: its key goes, once; the name is free again.
	if err := c.DeleteKey(context.Background(), "github-app-test_org-c"); err != nil || len(f.keys) != 0 {
		t.Errorf("deleting it: %v, %d left", err, len(f.keys))
	}
	if err := c.DeleteKey(context.Background(), "github-app-test_org-c"); !errors.Is(err, ErrNoKey) {
		t.Errorf("deleting it again: %v, want ErrNoKey", err)
	}
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	if _, err := c.ImportKey(context.Background(), "x", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(small)})); err == nil {
		t.Error("a 1024-bit key: want refused")
	}
}
