// Package pki manages the CA that agents trust (deploy/cert-manager/README.md): the cert-manager objects that
// make it, and its rotation. It works with cert-manager's API through unstructured objects, so the module needs
// no cert-manager dependency.
//
// It never reads a Secret. A CA's certificate (public) is read from its CertificateRequest, and its key's age
// from its Certificate, so a token used for rotation can't leak the CA's key.
package pki

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// The fixed names. The Angband chart refers to the ClusterIssuer and the trust label only.
const (
	BootstrapIssuer = "angband-ca-bootstrap"  // ClusterIssuer, selfSigned: signs each CA certificate
	Issuer          = "angband-ca"            // ClusterIssuer, ca: signs the gateway certificate with the current CA
	CommonName      = "Angband CA"            // every generation has the same name; they differ by key
	CALabel         = "angband.io/ca"         // on each CA Certificate
	TrustedLabel    = "angband.io/trusted-ca" // on each CA Secret (and any extra trust ConfigMap): the Bundle's source selector

	// The rotation state, as annotations on the ClusterIssuer angband-ca.
	AnnStage    = "angband.io/rotation-stage" // steady, overlap or switched
	AnnSince    = "angband.io/rotation-since" // when the stage started (RFC 3339)
	AnnCurrent  = "angband.io/ca-current"     // the CA the issuer signs with
	AnnPrevious = "angband.io/ca-previous"    // overlap and switched: the CA being replaced
	AnnNext     = "angband.io/ca-next"        // overlap: the CA that will replace it

	StageSteady   = "steady"
	StageOverlap  = "overlap"
	StageSwitched = "switched"

	CADuration    = 365 * 24 * time.Hour // each CA certificate; longer than the rotation period
	CARenewBefore = 90 * 24 * time.Hour  // a renewal with the same key, if the rotation job stops
)

var (
	CertificateGVR        = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}
	CertificateRequestGVR = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificaterequests"}
	ClusterIssuerGVR      = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "clusterissuers"}
)

// CAName is the name of a CA generation created at t: its Certificate and Secret.
func CAName(t time.Time) string {
	return "angband-ca-" + strings.ToLower(t.UTC().Format("20060102t150405"))
}

// BootstrapIssuerObject is the selfSigned ClusterIssuer that signs each CA certificate.
func BootstrapIssuerObject() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "ClusterIssuer",
		"metadata": map[string]any{"name": BootstrapIssuer},
		"spec":     map[string]any{"selfSigned": map[string]any{}},
	}}
}

// CACertificate is the Certificate of one CA generation, in the trust namespace ns. Its key is made once
// (rotationPolicy Never): renewals keep it, so they change nothing for agents. Its Secret carries the trust label.
func CACertificate(ns, name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"name": name, "namespace": ns, "labels": map[string]any{CALabel: "true"}},
		"spec": map[string]any{
			"isCA":        true,
			"commonName":  CommonName,
			"secretName":  name,
			"duration":    CADuration.String(),
			"renewBefore": CARenewBefore.String(),
			"privateKey":  map[string]any{"algorithm": "ECDSA", "size": int64(256), "rotationPolicy": "Never"},
			"issuerRef":   map[string]any{"group": "cert-manager.io", "kind": "ClusterIssuer", "name": BootstrapIssuer},
			"secretTemplate": map[string]any{
				"labels": map[string]any{TrustedLabel: "true"},
			},
			"revisionHistoryLimit": int64(1),
		},
	}}
}

// IssuerObject is the ClusterIssuer angband-ca, signing with the CA whose Secret is caName.
func IssuerObject(caName string, now time.Time) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "ClusterIssuer",
		"metadata": map[string]any{
			"name": Issuer,
			"annotations": map[string]any{
				AnnStage: StageSteady, AnnSince: now.UTC().Format(time.RFC3339), AnnCurrent: caName,
			},
		},
		"spec": map[string]any{"ca": map[string]any{"secretName": caName}},
	}}
}

// CA is one CA generation, as seen through its Certificate.
type CA struct {
	Name      string
	Created   time.Time // when its key was made: the Certificate's creation (rotationPolicy Never)
	Ready     bool
	NotAfter  time.Time
	ReadyNote string // the Ready condition's message, when not ready
}

// ListCAs returns the CA generations in ns, oldest first.
func ListCAs(ctx context.Context, dyn dynamic.Interface, ns string) ([]CA, error) {
	l, err := dyn.Resource(CertificateGVR).Namespace(ns).List(ctx, metav1.ListOptions{LabelSelector: CALabel + "=true"})
	if err != nil {
		return nil, err
	}
	cas := make([]CA, 0, len(l.Items))
	for _, o := range l.Items {
		ca := CA{Name: o.GetName(), Created: o.GetCreationTimestamp().Time}
		ca.Ready, ca.ReadyNote = ReadyCondition(&o)
		if s, _, _ := unstructured.NestedString(o.Object, "status", "notAfter"); s != "" {
			ca.NotAfter, _ = time.Parse(time.RFC3339, s)
		}
		cas = append(cas, ca)
	}
	sort.Slice(cas, func(i, j int) bool { return cas[i].Created.Before(cas[j].Created) })
	return cas, nil
}

// ReadyCondition returns a cert-manager object's Ready condition: true, or false and its message.
func ReadyCondition(o *unstructured.Unstructured) (bool, string) {
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if m["type"] == "Ready" {
			if m["status"] == "True" {
				return true, ""
			}
			msg, _ := m["message"].(string)
			return false, msg
		}
	}
	return false, "no Ready condition yet"
}

// State is the rotation state, from the ClusterIssuer's annotations.
type State struct {
	Stage    string
	Since    time.Time
	Current  string // the CA the issuer signs with (spec.ca.secretName)
	Previous string
	Next     string
	Ready    bool
	Note     string
}

// GetState reads the ClusterIssuer angband-ca.
func GetState(ctx context.Context, dyn dynamic.Interface) (State, error) {
	o, err := dyn.Resource(ClusterIssuerGVR).Get(ctx, Issuer, metav1.GetOptions{})
	if err != nil {
		return State{}, err
	}
	a := o.GetAnnotations()
	s := State{Stage: a[AnnStage], Previous: a[AnnPrevious], Next: a[AnnNext]}
	s.Current, _, _ = unstructured.NestedString(o.Object, "spec", "ca", "secretName")
	if s.Current == "" {
		return s, fmt.Errorf("ClusterIssuer %s has no spec.ca.secretName", Issuer)
	}
	if a[AnnCurrent] != "" && a[AnnCurrent] != s.Current {
		return s, fmt.Errorf("ClusterIssuer %s signs with %s, but its annotation %s says %s: changed by hand?", Issuer, s.Current, AnnCurrent, a[AnnCurrent])
	}
	if a[AnnSince] != "" {
		if s.Since, err = time.Parse(time.RFC3339, a[AnnSince]); err != nil {
			return s, fmt.Errorf("annotation %s: %v", AnnSince, err)
		}
	}
	s.Ready, s.Note = ReadyCondition(o)
	return s, nil
}

// CertPEM returns the PEM certificate issued for the Certificate name in ns, from its newest CertificateRequest
// (public data: the Secret holding the key isn't read).
func CertPEM(ctx context.Context, dyn dynamic.Interface, ns, name string) ([]byte, error) {
	l, err := dyn.Resource(CertificateRequestGVR).Namespace(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var best *unstructured.Unstructured
	bestRev := -1
	for i := range l.Items {
		o := &l.Items[i]
		if o.GetAnnotations()["cert-manager.io/certificate-name"] != name {
			continue
		}
		var rev int
		fmt.Sscan(o.GetAnnotations()["cert-manager.io/certificate-revision"], &rev)
		if rev > bestRev {
			best, bestRev = o, rev
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no CertificateRequest for %s", name)
	}
	b64, _, _ := unstructured.NestedString(best.Object, "status", "certificate")
	if b64 == "" {
		return nil, fmt.Errorf("CertificateRequest %s has no certificate yet", best.GetName())
	}
	return decodeBase64(b64)
}
