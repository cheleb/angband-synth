package store

import (
	"context"
	"crypto"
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
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeStore is a minimal OpenBao: Kubernetes login, Transit sign and key read, for one RSA key.
type fakeStore struct {
	key      *rsa.PrivateKey
	logins   atomic.Int32
	revoked  atomic.Bool // the next sign gets a 403 (a revoked token)
	lastSign atomic.Value
}

func (f *fakeStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/auth/kubernetes/login":
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["role"] != "angband-test-authz" || in["jwt"] != "sa-token-openbao" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		n := f.logins.Add(1)
		fmt.Fprintf(w, `{"auth":{"client_token":"tok-%d","lease_duration":600}}`, n)
	case r.URL.Path == "/v1/transit/sign/github-app-test/sha2-256":
		if f.revoked.CompareAndSwap(true, false) || !strings.HasPrefix(r.Header.Get("X-Vault-Token"), "tok-") {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"errors":["permission denied"]}`)
			return
		}
		f.lastSign.Store(r.Header.Get("X-Vault-Token"))
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["signature_algorithm"] != "pkcs1v15" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		data, _ := base64.StdEncoding.DecodeString(in["input"])
		sum := sha256.Sum256(data)
		sig, _ := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
		fmt.Fprintf(w, `{"data":{"signature":"vault:v2:%s"}}`, base64.StdEncoding.EncodeToString(sig))
	case r.URL.Path == "/v1/transit/keys/github-app-test":
		der, _ := x509.MarshalPKIXPublicKey(&f.key.PublicKey)
		p := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
		b, _ := json.Marshal(map[string]any{"data": map[string]any{"keys": map[string]any{"2": map[string]string{"public_key": string(p)}}}})
		_, _ = w.Write(b)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newTestClient(t *testing.T, f *fakeStore) *Client {
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	return &Client{Addr: srv.URL, Mount: "transit", Role: "angband-test-authz", Audience: "openbao", HTTP: srv.Client(),
		JWT: func(_ context.Context, aud string) (string, error) { return "sa-token-" + aud, nil }}
}

func TestSignAndPublicKey(t *testing.T) {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	f := &fakeStore{key: k}
	c := newTestClient(t, f)
	ctx := context.Background()
	input := []byte("header.claims")
	sig, v, err := c.SignPKCS1v15SHA256(ctx, "github-app-test", input)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(input)
	if v != 2 || rsa.VerifyPKCS1v15(&k.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		t.Fatalf("version %d, or the signature doesn't verify", v)
	}
	pub, err := c.PublicKey(ctx, "github-app-test", v)
	if err != nil || !pub.Equal(&k.PublicKey) {
		t.Fatalf("public key: %v", err)
	}
	// Cached: one login so far, the token reused.
	if _, _, err := c.SignPKCS1v15SHA256(ctx, "github-app-test", input); err != nil || f.logins.Load() != 1 {
		t.Fatalf("logins %d, err %v: want the store token reused", f.logins.Load(), err)
	}
	// By the wall clock: the monotonic one ("m=") stops while the machine sleeps.
	if at := c.expires.String(); strings.Contains(at, "m=") {
		t.Fatalf("expires has a monotonic reading: %s", at)
	}
	// A revoked token: one 403, a new login, success.
	f.revoked.Store(true)
	if _, _, err := c.SignPKCS1v15SHA256(ctx, "github-app-test", input); err != nil {
		t.Fatalf("after a revoked token: %v", err)
	}
	if f.logins.Load() != 2 || f.lastSign.Load() != "tok-2" {
		t.Fatalf("logins %d, last token %v: want a second login", f.logins.Load(), f.lastSign.Load())
	}
	// An expired token: a new login without a 403 first.
	c.Now = func() time.Time { return time.Now().Add(time.Hour) }
	if _, _, err := c.SignPKCS1v15SHA256(ctx, "github-app-test", input); err != nil || f.logins.Load() != 3 {
		t.Fatalf("logins %d, err %v: want a login after expiry", f.logins.Load(), err)
	}
}

func TestSignForbidden(t *testing.T) {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	c := newTestClient(t, &fakeStore{key: k})
	c.Role = "someone-else"
	if _, _, err := c.SignPKCS1v15SHA256(context.Background(), "github-app-test", []byte("x")); !errors.Is(err, ErrForbidden) {
		t.Fatalf("got %v, want ErrForbidden", err)
	}
	c.Role = "angband-test-authz"
	if _, _, err := c.SignPKCS1v15SHA256(context.Background(), "other-key", []byte("x")); err == nil {
		t.Fatal("an unknown key signed")
	}
}

// Against a real OpenBao (STORE_TEST_ADDR, a dev server with root token "root"): the key imported through
// ImportCiphertext signs, the signature verifies with the original key, and the key isn't exportable.
//
//	docker run -d --rm --name bao-dev -p 18200:8200 -e BAO_DEV_ROOT_TOKEN_ID=root quay.io/openbao/openbao:2.7.3 \
//	  server -dev -dev-listen-address=0.0.0.0:8200
//	STORE_TEST_ADDR=http://127.0.0.1:18200 go test ./internal/store/ -run Real
func TestRealImportAndSign(t *testing.T) {
	addr := os.Getenv("STORE_TEST_ADDR")
	if addr == "" {
		t.Skip("STORE_TEST_ADDR not set")
	}
	ctx := context.Background()
	c := &Client{Addr: addr, Mount: "transit", HTTP: http.DefaultClient}
	c.token, c.expires = "root", time.Now().Add(time.Hour)
	root := func(method, path string, body, out any) error { return c.call(ctx, method, path, "root", body, out) }
	_ = root(http.MethodPost, "sys/mounts/transit", map[string]string{"type": "transit"}, nil) // may exist already
	name := fmt.Sprintf("github-app-test-%d", time.Now().UnixNano())

	var wk struct {
		Data struct {
			PublicKey string `json:"public_key"`
		} `json:"data"`
	}
	if err := root(http.MethodGet, "transit/wrapping_key", nil, &wk); err != nil {
		t.Fatal(err)
	}
	app, _ := rsa.GenerateKey(rand.Reader, 2048)
	appPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(app)})
	ct, err := ImportCiphertext([]byte(wk.Data.PublicKey), appPEM)
	if err != nil {
		t.Fatal(err)
	}
	if err := root(http.MethodPost, "transit/keys/"+name+"/import",
		map[string]any{"ciphertext": ct, "type": "rsa-2048", "hash_function": "SHA256", "exportable": false}, nil); err != nil {
		t.Fatalf("import: %v", err)
	}
	input := []byte(`eyJhbGciOiJSUzI1NiJ9.eyJpc3MiOiJ0ZXN0In0`)
	sig, v, err := c.SignPKCS1v15SHA256(ctx, name, input)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(input)
	if err := rsa.VerifyPKCS1v15(&app.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("Transit's signature doesn't verify with the imported key: %v", err)
	}
	pub, err := c.PublicKey(ctx, name, v)
	if err != nil || KeyID(pub) != KeyID(&app.PublicKey) {
		t.Fatalf("public key %v: fingerprint differs from the file's", err)
	}
	if err := root(http.MethodGet, "transit/export/signing-key/"+name, nil, nil); err == nil {
		t.Fatal("the imported key can be exported")
	}

	// A rotation: a second key imported as version 2; Transit signs with it from then on.
	app2, _ := rsa.GenerateKey(rand.Reader, 2048)
	app2PEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(app2)})
	if err := root(http.MethodGet, "transit/wrapping_key", nil, &wk); err != nil {
		t.Fatal(err)
	}
	ct2, err := ImportCiphertext([]byte(wk.Data.PublicKey), app2PEM)
	if err != nil {
		t.Fatal(err)
	}
	if err := root(http.MethodPost, "transit/keys/"+name+"/import_version", map[string]any{"ciphertext": ct2}, nil); err != nil {
		t.Fatalf("import_version: %v", err)
	}
	sig, v2, err := c.SignPKCS1v15SHA256(ctx, name, input)
	if err != nil {
		t.Fatal(err)
	}
	if v2 != v+1 || rsa.VerifyPKCS1v15(&app2.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		t.Fatalf("after import_version: signed with v%d (want v%d) or not with the new key", v2, v+1)
	}
	t.Logf("imported %s v%d and v%d; Transit signs with the newest; not exportable", name, v, v2)
}
