// Package store talks to the secret store (OpenBao): wrapping a key for import into its Transit engine, and
// signing with a Transit key.
package store

import (
	"crypto/aes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
)

// kwpIV is RFC 5649's alternative initial value (the high half; the low half is the plaintext's length).
const kwpIV = 0xA65959A6

// WrapKWP wraps plaintext with kek using AES Key Wrap with Padding (RFC 5649), what Transit's import expects.
func WrapKWP(kek, plaintext []byte) ([]byte, error) {
	if len(plaintext) == 0 {
		return nil, errors.New("kwp: empty plaintext")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	var aiv [8]byte
	binary.BigEndian.PutUint32(aiv[:4], kwpIV)
	binary.BigEndian.PutUint32(aiv[4:], uint32(len(plaintext)))
	padded := make([]byte, (len(plaintext)+7)/8*8)
	copy(padded, plaintext)

	if len(padded) == 8 { // one block: a single AES encryption of AIV || P
		out := make([]byte, 16)
		block.Encrypt(out, append(aiv[:], padded...))
		return out, nil
	}
	// RFC 3394's wrapping process W, with the AIV.
	n := len(padded) / 8
	r := make([][8]byte, n)
	for i := range r {
		copy(r[i][:], padded[i*8:])
	}
	a := aiv
	var b [16]byte
	for j := 0; j < 6; j++ {
		for i := 0; i < n; i++ {
			copy(b[:8], a[:])
			copy(b[8:], r[i][:])
			block.Encrypt(b[:], b[:])
			t := uint64(n*j + i + 1)
			binary.BigEndian.PutUint64(a[:], binary.BigEndian.Uint64(b[:8])^t)
			copy(r[i][:], b[8:])
		}
	}
	out := append([]byte{}, a[:]...)
	for i := range r {
		out = append(out, r[i][:]...)
	}
	return out, nil
}

// ImportCiphertext is the `ciphertext` of Transit's key import (BYOK): a fresh AES-256 key, wrapped with the store's
// RSA wrapping key (OAEP, SHA-256), followed by the target key (PKCS#8 DER) wrapped with that AES key (RFC 5649).
// Only the store can unwrap it; the AES key exists only in memory here.
func ImportCiphertext(wrappingKeyPEM, privateKeyPEM []byte) (string, error) {
	blk, _ := pem.Decode(wrappingKeyPEM)
	if blk == nil {
		return "", errors.New("wrapping key: no PEM block")
	}
	pub, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return "", fmt.Errorf("wrapping key: %w", err)
	}
	wrapping, ok := pub.(*rsa.PublicKey)
	if !ok {
		return "", errors.New("wrapping key: not RSA")
	}
	key, err := ParseRSAPrivateKey(privateKeyPEM)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	aesKey := make([]byte, 32)
	if _, err := rand.Read(aesKey); err != nil {
		return "", err
	}
	defer clear(aesKey)
	wrappedAES, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, wrapping, aesKey, nil)
	if err != nil {
		return "", err
	}
	wrappedKey, err := WrapKWP(aesKey, der)
	clear(der)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(wrappedAES, wrappedKey...)), nil
}

// ParseRSAPrivateKey reads an RSA private key: PKCS#1 ("RSA PRIVATE KEY", what GitHub downloads) or PKCS#8.
func ParseRSAPrivateKey(pemData []byte) (*rsa.PrivateKey, error) {
	blk, _ := pem.Decode(pemData)
	if blk == nil {
		return nil, errors.New("private key: no PEM block")
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, errors.New("private key: not an RSA key")
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("private key: not an RSA key")
	}
	return rk, nil
}

// KeyID is a short fingerprint of an RSA public key (the first 8 bytes of the SHA-256 of its PKCS#1 form): the
// "key" angband-authz logs with each GitHub App token, the same whether the key is a file or in Transit.
func KeyID(pub *rsa.PublicKey) string {
	sum := sha256.Sum256(x509.MarshalPKCS1PublicKey(pub))
	return fmt.Sprintf("%x", sum[:8])
}
