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
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// world is a fake cluster with real certificates: CAs, the agents' bundle, the gateway's leaf.
type world struct {
	t      *testing.T
	dyn    *dynfake.FakeDynamicClient
	now    time.Time
	keys   map[string]*ecdsa.PrivateKey // CA name → its key
	certs  map[string]*x509.Certificate // CA name → its certificate
	reqRev map[string]int               // Certificate name → newest CertificateRequest revision
	cfg    RotateConfig
}

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func newWorld(t *testing.T) *world {
	w := &world{t: t, dyn: fakeDyn(), now: t0, keys: map[string]*ecdsa.PrivateKey{}, certs: map[string]*x509.Certificate{}, reqRev: map[string]int{}}
	w.cfg = RotateConfig{
		Namespace: "cert-manager", AgentNamespaces: []string{"agents"}, EgressNamespace: "egress",
		GatewayCert: "angband-mitm", BundleConfigMap: "angband-ca",
		MaxAge: 180 * 24 * time.Hour, Overlap: 48 * time.Hour, Hold: 24 * time.Hour,
		WaitTimeout: time.Second, Logf: t.Logf, Now: func() time.Time { return w.now },
		Wait: func(ctx context.Context, dyn dynamic.Interface, gvr schema.GroupVersionResource, ns, name string, _ time.Duration) error {
			w.issueCA(name) // cert-manager signs the new CA
			return nil
		},
	}
	// The cluster after `angband-rotate-ca init` and the chart: CA a, the issuer, the bundle, the gateway's leaf.
	w.create(CACertificate("cert-manager", "angband-ca-a"))
	w.issueCA("angband-ca-a")
	w.create(IssuerObject("angband-ca-a", t0))
	w.setBundle("angband-ca-a")
	w.create(ready(&unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"name": "angband-mitm", "namespace": "egress"},
	}}))
	w.issueLeaf("angband-ca-a")
	return w
}

func ready(o *unstructured.Unstructured) *unstructured.Unstructured {
	_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"type": "Ready", "status": "True"}}, "status", "conditions")
	return o
}

func (w *world) gvr(o *unstructured.Unstructured) schema.GroupVersionResource {
	switch o.GetKind() {
	case "Certificate":
		return CertificateGVR
	case "CertificateRequest":
		return CertificateRequestGVR
	case "ClusterIssuer":
		return ClusterIssuerGVR
	}
	return configMapGVR
}

func (w *world) create(o *unstructured.Unstructured) {
	w.t.Helper()
	if ts := o.GetCreationTimestamp(); ts.IsZero() {
		o.SetCreationTimestamp(metav1.NewTime(w.now))
	}
	if _, err := w.dyn.Resource(w.gvr(o)).Namespace(o.GetNamespace()).Create(context.Background(), o, metav1.CreateOptions{}); err != nil {
		w.t.Fatal(err)
	}
}

// issueCA does cert-manager's part for a CA Certificate: Ready, its creation time, and a CertificateRequest
// holding a fresh self-signed certificate.
func (w *world) issueCA(name string) {
	w.t.Helper()
	ctx := context.Background()
	o, err := w.dyn.Resource(CertificateGVR).Namespace("cert-manager").Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		w.t.Fatal(err)
	}
	o.SetCreationTimestamp(metav1.NewTime(w.now))
	if _, err := w.dyn.Resource(CertificateGVR).Namespace("cert-manager").Update(ctx, ready(o), metav1.UpdateOptions{}); err != nil {
		w.t.Fatal(err)
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(w.now.Unix()), Subject: pkix.Name{CommonName: CommonName, SerialNumber: name},
		NotBefore: w.now, NotAfter: w.now.Add(CADuration), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		w.t.Fatal(err)
	}
	w.keys[name] = k
	w.certs[name], _ = x509.ParseCertificate(der)
	w.request("cert-manager", name, der)
}

// issueLeaf signs a new gateway leaf with CA ca, as cert-manager does on renewal.
func (w *world) issueLeaf(ca string) {
	w.t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(w.now.UnixNano()), DNSNames: []string{"api.github.com"}, NotBefore: w.now, NotAfter: w.now.Add(30 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, w.certs[ca], &k.PublicKey, w.keys[ca])
	if err != nil {
		w.t.Fatal(err)
	}
	w.request("egress", "angband-mitm", der)
}

func (w *world) request(ns, cert string, der []byte) {
	w.reqRev[cert]++
	o := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "CertificateRequest",
		"metadata": map[string]any{"name": fmt.Sprintf("%s-%d", cert, w.reqRev[cert]), "namespace": ns, "annotations": map[string]any{
			"cert-manager.io/certificate-name": cert, "cert-manager.io/certificate-revision": fmt.Sprint(w.reqRev[cert]),
		}},
		"status": map[string]any{"certificate": base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))},
	}}
	w.create(o)
}

// setBundle is trust-manager's part: the agents' ConfigMap holds these CAs.
func (w *world) setBundle(cas ...string) {
	var b strings.Builder
	for _, ca := range cas {
		b.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: w.certs[ca].Raw}))
	}
	res := w.dyn.Resource(configMapGVR).Namespace("agents")
	cm := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "angband-ca", "namespace": "agents"},
		"data":     map[string]any{"ca.crt": b.String()},
	}}
	if _, err := res.Update(context.Background(), cm, metav1.UpdateOptions{}); err != nil {
		w.create(cm)
	}
}

// run runs Rotate once, and returns its message and the writes it made.
func (w *world) run(dryRun bool) (string, []string) {
	w.t.Helper()
	w.dyn.ClearActions()
	c := w.cfg
	c.DryRun = dryRun
	msg, err := Rotate(context.Background(), w.dyn, c)
	if err != nil {
		w.t.Fatalf("Rotate: %v", err)
	}
	var writes []string
	for _, a := range w.dyn.Actions() {
		if a.GetResource().Resource == "secrets" {
			w.t.Errorf("touched a Secret: %v", a)
		}
		switch a.GetVerb() {
		case "get", "list", "watch":
		default:
			name := ""
			switch x := a.(type) {
			case clienttesting.CreateAction:
				name = x.GetObject().(*unstructured.Unstructured).GetName()
			case clienttesting.UpdateAction:
				name = x.GetObject().(*unstructured.Unstructured).GetName()
			case clienttesting.DeleteAction:
				name = x.GetName()
			}
			sub := ""
			if a.GetSubresource() != "" {
				sub = "/" + a.GetSubresource()
			}
			writes = append(writes, a.GetVerb()+" "+a.GetResource().Resource+sub+" "+name)
		}
	}
	return msg, writes
}

func (w *world) state() State {
	w.t.Helper()
	s, err := GetState(context.Background(), w.dyn)
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *world) expect(dryRun bool, wantMsg string, wantWrites ...string) {
	w.t.Helper()
	msg, writes := w.run(dryRun)
	if !strings.Contains(msg, wantMsg) {
		w.t.Errorf("message %q, want it to contain %q", msg, wantMsg)
	}
	if strings.Join(writes, "; ") != strings.Join(wantWrites, "; ") {
		w.t.Errorf("writes %v, want %v (message: %s)", writes, wantWrites, msg)
	}
}

// A complete rotation, with runs that come too early at each stage: those change nothing.
func TestRotateComplete(t *testing.T) {
	w := newWorld(t)

	w.now = t0.Add(10 * 24 * time.Hour)
	w.expect(false, "steady: CA angband-ca-a, key 10d old; next rotation due 2026-06-30")

	w.now = t0.Add(181 * 24 * time.Hour)
	w.expect(true, "would create a new CA")
	next := CAName(w.now)
	w.expect(false, "overlap begins", "create certificates "+next, "update certificates "+next, "create certificaterequests "+next+"-1", "update clusterissuers angband-ca")
	if s := w.state(); s.Stage != StageOverlap || s.Current != "angband-ca-a" || s.Next != next || s.Previous != "angband-ca-a" {
		t.Fatalf("after overlap begins: %+v", s)
	}

	w.expect(false, "hasn't reached agents/angband-ca yet")
	w.setBundle("angband-ca-a", next) // trust-manager
	w.expect(false, "the overlap ends in 2d (2026-07-03T00:00:00Z)")
	w.now = w.now.Add(47 * time.Hour)
	w.expect(false, "the overlap ends in 1h0m0s")

	w.now = w.now.Add(time.Hour)
	w.expect(true, "would switch the issuer to "+next)
	w.expect(false, "switched", "update clusterissuers angband-ca", "update certificates/status angband-mitm")
	if s := w.state(); s.Stage != StageSwitched || s.Current != next || s.Previous != "angband-ca-a" || s.Next != "" {
		t.Fatalf("after the switch: %+v", s)
	}

	// cert-manager hasn't reissued yet: the certificate is still Ready with the old leaf, so ask again.
	w.expect(false, "renewal requested again", "update certificates/status angband-mitm")
	w.issueLeaf(next) // cert-manager reissues
	w.expect(false, "leaves the bundle in 24h0m0s")

	w.now = w.now.Add(24 * time.Hour)
	w.expect(true, "would delete the old CA angband-ca-a")
	w.expect(false, "steady: the rotation to "+next+" is complete", "delete certificates angband-ca-a", "update clusterissuers angband-ca")
	if s := w.state(); s.Stage != StageSteady || s.Current != next || s.Previous != "" || s.Next != "" {
		t.Fatalf("after the rotation: %+v", s)
	}
	w.expect(false, "steady: CA "+next+", key 3d old; next rotation due 2026-12-28T00:00:00Z")
}

// A run killed after creating the new CA, before recording it: the next run adopts that CA, and creates no other.
func TestRotateAdoptsAnInterruptedCA(t *testing.T) {
	w := newWorld(t)
	w.now = t0.Add(181 * 24 * time.Hour)
	w.create(CACertificate("cert-manager", "angband-ca-orphan"))
	w.expect(true, "would adopt the new CA angband-ca-orphan")
	w.expect(false, "overlap begins", "update certificates angband-ca-orphan", "create certificaterequests angband-ca-orphan-1", "update clusterissuers angband-ca")
	if s := w.state(); s.Next != "angband-ca-orphan" {
		t.Errorf("next = %s", s.Next)
	}
}

// A run killed after deleting the old CA, before recording steady: the next run finishes.
func TestRotateFinishesAfterTheOldCAIsGone(t *testing.T) {
	w := newWorld(t)
	w.now = t0.Add(181 * 24 * time.Hour)
	w.run(false)
	next := w.state().Next
	w.setBundle("angband-ca-a", next)
	w.now = w.now.Add(48 * time.Hour)
	w.run(false)
	w.issueLeaf(next)
	w.now = w.now.Add(24 * time.Hour)
	if err := w.dyn.Resource(CertificateGVR).Namespace("cert-manager").Delete(context.Background(), "angband-ca-a", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	w.expect(false, "is complete", "update clusterissuers angband-ca")
}

// The issuer repointed by hand, outside the rotation: refuse, rather than rotate from the wrong CA.
func TestRotateRefusesAHandEditedIssuer(t *testing.T) {
	w := newWorld(t)
	o, _ := w.dyn.Resource(ClusterIssuerGVR).Get(context.Background(), Issuer, metav1.GetOptions{})
	_ = unstructured.SetNestedField(o.Object, "something-else", "spec", "ca", "secretName")
	_, _ = w.dyn.Resource(ClusterIssuerGVR).Update(context.Background(), o, metav1.UpdateOptions{})
	if _, err := Rotate(context.Background(), w.dyn, w.cfg); err == nil || !strings.Contains(err.Error(), "changed by hand") {
		t.Errorf("err = %v", err)
	}
}
