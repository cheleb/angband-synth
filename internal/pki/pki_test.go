package pki

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
)

func fakeDyn(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		CertificateGVR: "CertificateList", ClusterIssuerGVR: "ClusterIssuerList", CertificateRequestGVR: "CertificateRequestList",
	}, objs...)
}

func selfSigned(t *testing.T, cn string) []byte {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func request(name, cert string, rev string, pemCert []byte) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "CertificateRequest",
		"metadata": map[string]any{"name": name, "namespace": "cert-manager", "annotations": map[string]any{
			"cert-manager.io/certificate-name": cert, "cert-manager.io/certificate-revision": rev,
		}},
	}}
	if pemCert != nil {
		_ = unstructured.SetNestedField(o.Object, base64.StdEncoding.EncodeToString(pemCert), "status", "certificate")
	}
	return o
}

func TestCAName(t *testing.T) {
	got := CAName(time.Date(2026, 12, 2, 18, 30, 5, 0, time.FixedZone("x", 3600)))
	if got != "angband-ca-20261202t173005" {
		t.Errorf("CAName = %s", got)
	}
	if len(got) > 63 || strings.ToLower(got) != got {
		t.Errorf("%s is not a valid object name", got)
	}
}

func TestCACertificateSpec(t *testing.T) {
	o := CACertificate("cert-manager", "angband-ca-x")
	for path, want := range map[string]any{
		"spec.isCA": true, "spec.commonName": "Angband CA", "spec.secretName": "angband-ca-x",
		"spec.privateKey.rotationPolicy": "Never", "spec.privateKey.algorithm": "ECDSA",
		"spec.issuerRef.name": BootstrapIssuer, "spec.secretTemplate.labels.angband.io/trusted-ca": "true",
		"spec.duration": "8760h0m0s", "spec.renewBefore": "2160h0m0s",
	} {
		var got any
		if strings.HasPrefix(path, "spec.secretTemplate.labels.") {
			l, _, _ := unstructured.NestedStringMap(o.Object, "spec", "secretTemplate", "labels")
			got = l[strings.TrimPrefix(path, "spec.secretTemplate.labels.")]
		} else {
			got, _, _ = unstructured.NestedFieldNoCopy(o.Object, strings.Split(path, ".")...)
		}
		if got != want {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}
	if o.GetLabels()[CALabel] != "true" {
		t.Error("the CA Certificate lacks its label")
	}
}

// The CA's certificate comes from its newest CertificateRequest, never from the Secret.
func TestCACertPEM(t *testing.T) {
	old, cur := selfSigned(t, "old"), selfSigned(t, "Angband CA")
	dyn := fakeDyn(
		request("a-1", "angband-ca-a", "1", old),
		request("a-2", "angband-ca-a", "2", cur),
		request("b-1", "angband-ca-b", "1", nil),
	)
	got, err := CACertPEM(context.Background(), dyn, "cert-manager", "angband-ca-a")
	if err != nil || string(got) != string(cur) {
		t.Fatalf("CACertPEM = %q, %v; want the revision 2 certificate", got, err)
	}
	if _, err := CACertPEM(context.Background(), dyn, "cert-manager", "angband-ca-b"); err == nil || !strings.Contains(err.Error(), "no certificate yet") {
		t.Errorf("unsigned request: err = %v", err)
	}
	if _, err := CACertPEM(context.Background(), dyn, "cert-manager", "angband-ca-c"); err == nil {
		t.Error("no request: want an error")
	}
	for _, a := range dyn.Actions() {
		if a.GetResource().Resource == "secrets" {
			t.Errorf("read a Secret: %v", a)
		}
	}
}

func TestBundleHas(t *testing.T) {
	a, b := selfSigned(t, "a"), selfSigned(t, "b")
	ca, _ := ParseCerts(a)
	if !BundleHas(append(append([]byte{}, b...), a...), ca[0]) {
		t.Error("bundle with a and b: a not found")
	}
	if BundleHas(b, ca[0]) {
		t.Error("bundle with b only: a found")
	}
	if BundleHas([]byte("not pem"), ca[0]) {
		t.Error("garbage bundle: a found")
	}
}

func TestInitRefusesTwice(t *testing.T) {
	ctx := context.Background()
	if err := Init(ctx, fakeDyn(IssuerObject("angband-ca-x", time.Now())), "cert-manager", time.Now(), t.Logf); err == nil || !strings.Contains(err.Error(), "already initialised") {
		t.Errorf("with the issuer present: err = %v", err)
	}
	if err := Init(ctx, fakeDyn(CACertificate("cert-manager", "angband-ca-x")), "cert-manager", time.Now(), t.Logf); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("with a CA present: err = %v", err)
	}
}
