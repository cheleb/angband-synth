package api

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestTokens(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	tk := NewTokens(newKey(t))
	tk.now = func() time.Time { return now }
	tok, exp := tk.Issue("a11ce000-0000-4000-8000-000000000001", time.Hour)
	if !exp.Equal(now.Add(time.Hour)) {
		t.Errorf("expires %v, want %v", exp, now.Add(time.Hour))
	}
	c, err := tk.Verify(tok)
	if err != nil || c.Subject != "a11ce000-0000-4000-8000-000000000001" {
		t.Fatalf("Verify = %+v, %v", c, err)
	}

	other := NewTokens(newKey(t))
	other.now = tk.now
	p64 := strings.Split(strings.TrimPrefix(tok, tokenPrefix), ".")[0]
	payload, _ := base64.RawURLEncoding.DecodeString(p64)
	forged := tokenPrefix + base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(payload), "a11ce", "b0b00", 1))) +
		"." + strings.Split(tok, ".")[2]

	bad := map[string]string{
		"another key's":     func() string { s, _ := other.Issue("a11ce000-0000-4000-8000-000000000001", time.Hour); return s }(),
		"another subject":   forged,
		"no prefix":         strings.TrimPrefix(tok, tokenPrefix),
		"a JWT's shape":     "eyJhbGciOiJub25lIn0.eyJzdWIiOiJ4In0.",
		"no signature":      strings.Join(strings.Split(tok, ".")[:2], "."),
		"signature mangled": mangle(tok, len(tok)-40),
		"last char respelled": func() string {
			// The signature's last character carries 4 unused bits: another spelling of the same bytes.
			const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
			i := strings.IndexByte(alphabet, tok[len(tok)-1])
			return tok[:len(tok)-1] + string(alphabet[i^1])
		}(),
		"empty":              "",
		"garbage after sig":  tok + ".x",
		"payload not base64": tokenPrefix + "!!!." + strings.Split(tok, ".")[2],
	}
	for name, s := range bad {
		if _, err := tk.Verify(s); !errors.Is(err, ErrToken) {
			t.Errorf("%s: Verify = %v, want ErrToken", name, err)
		}
	}

	tk.now = func() time.Time { return now.Add(time.Hour) }
	if _, err := tk.Verify(tok); !errors.Is(err, ErrToken) {
		t.Errorf("at its expiry: Verify = %v, want ErrToken", err)
	}
}

// mangle changes the character at i into another one.
func mangle(s string, i int) string {
	c := byte('A')
	if s[i] == 'A' {
		c = 'B'
	}
	return s[:i] + string(c) + s[i+1:]
}

func TestLoadKey(t *testing.T) {
	dir := t.TempDir()
	k := newKey(t)
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "tls.key")
	if err := os.WriteFile(good, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadKey(good)
	if err != nil || !got.Equal(k) {
		t.Fatalf("LoadKey = %v", err)
	}
	notPEM := filepath.Join(dir, "x")
	_ = os.WriteFile(notPEM, []byte("hello"), 0o600)
	if _, err := LoadKey(notPEM); err == nil {
		t.Error("LoadKey(not PEM): no error")
	}
}
