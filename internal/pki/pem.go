package pki

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
)

func decodeBase64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

// ParseCerts returns the certificates in a PEM bundle.
func ParseCerts(b []byte) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no certificate found")
	}
	return out, nil
}

// BundleHas reports whether the PEM bundle contains the certificate ca (the same DER bytes).
func BundleHas(bundle []byte, ca *x509.Certificate) bool {
	certs, err := ParseCerts(bundle)
	if err != nil {
		return false
	}
	for _, c := range certs {
		if bytes.Equal(c.Raw, ca.Raw) {
			return true
		}
	}
	return false
}
