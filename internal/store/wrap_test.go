package store

import (
	"bytes"
	"crypto/aes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"testing"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 5649, section 6: the two test vectors.
func TestWrapKWPVectors(t *testing.T) {
	kek := unhex(t, "5840df6e29b02af1ab493b705bf16ea1ae8338f4dcc176a8")
	for _, c := range []struct{ key, wrapped string }{
		{"c37b7e6492584340bed12207808941155068f738", "138bdeaa9b8fa7fc61f97742e72248ee5ae6ae5360d1ae6a5f54f373fa543b6a"},
		{"466f7250617369", "afbeb0f07dfbf5419200f2ccb50bb24f"},
	} {
		got, err := WrapKWP(kek, unhex(t, c.key))
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(got) != c.wrapped {
			t.Errorf("wrap(%s) = %x, want %s", c.key, got, c.wrapped)
		}
	}
}

// unwrapKWP is RFC 5649's unwrapping, for the round trip below (the store does this on import).
func unwrapKWP(t *testing.T, kek, c []byte) []byte {
	t.Helper()
	p, err := unwrapKWPForTest(kek, c)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// unwrapKWPForTest is RFC 5649's unwrap, for the tests' fake stores.
func unwrapKWPForTest(kek, c []byte) ([]byte, error) {
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	if len(c) < 16 || len(c)%8 != 0 {
		return nil, errors.New("kwp: bad length")
	}
	n := len(c)/8 - 1
	var a [8]byte
	copy(a[:], c[:8])
	r := make([][8]byte, n)
	for i := range r {
		copy(r[i][:], c[8+i*8:])
	}
	var b [16]byte
	for j := 5; j >= 0; j-- {
		for i := n - 1; i >= 0; i-- {
			binary.BigEndian.PutUint64(b[:8], binary.BigEndian.Uint64(a[:])^uint64(n*j+i+1))
			copy(b[8:], r[i][:])
			block.Decrypt(b[:], b[:])
			copy(a[:], b[:8])
			copy(r[i][:], b[8:])
		}
	}
	if binary.BigEndian.Uint32(a[:4]) != kwpIV {
		return nil, errors.New("kwp: integrity check failed")
	}
	var p []byte
	for i := range r {
		p = append(p, r[i][:]...)
	}
	return p[:binary.BigEndian.Uint32(a[4:])], nil
}

// The import ciphertext unwraps, with the wrapping key's private half, to the original key.
func TestImportCiphertextRoundTrip(t *testing.T) {
	wrapping, _ := rsa.GenerateKey(rand.Reader, 4096)
	pubDER, _ := x509.MarshalPKIXPublicKey(&wrapping.PublicKey)
	wrappingPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})
	app, _ := rsa.GenerateKey(rand.Reader, 2048)
	appPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(app)})

	ct, err := ImportCiphertext(wrappingPEM, appPEM)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(ct)
	if err != nil {
		t.Fatal(err)
	}
	split := wrapping.Size() // the RSA-OAEP part is one modulus long
	aesKey, err := rsa.DecryptOAEP(sha256.New(), nil, wrapping, raw[:split], nil)
	if err != nil {
		t.Fatalf("the AES key doesn't unwrap: %v", err)
	}
	der := unwrapKWP(t, aesKey, raw[split:])
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		t.Fatalf("not PKCS#8: %v", err)
	}
	if !k.(*rsa.PrivateKey).Equal(app) {
		t.Fatal("unwrapped a different key")
	}
	if bytes.Contains(raw, x509.MarshalPKCS1PrivateKey(app)) {
		t.Fatal("the key appears in clear in the ciphertext")
	}
}
