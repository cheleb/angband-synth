package pki

import (
	"context"
	"crypto/x509"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

var configMapGVR = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}

// RotateConfig says where things are, and the rotation's periods.
type RotateConfig struct {
	Namespace       string   // the trust namespace: the CAs
	AgentNamespaces []string // each must have the new CA in its ConfigMap BundleConfigMap before the switch
	EgressNamespace string   // the gateway Certificate's namespace
	GatewayCert     string   // the gateway Certificate's name
	BundleConfigMap string   // the Bundle's target ConfigMap (angband-ca)

	MaxAge  time.Duration // steady → overlap: the current CA's key is older than this
	Overlap time.Duration // overlap → switched: agents have trusted both CAs at least this long
	Hold    time.Duration // switched → steady: the gateway has served the new CA's leaf at least this long

	DryRun      bool                          // say what would be done, change nothing
	WaitTimeout time.Duration                 // how long to wait for a new CA to be Ready
	Logf        func(format string, a ...any) // progress
	Now         func() time.Time              // the clock
	// Wait waits for a cert-manager object to be Ready; nil means WaitReady. Tests replace it.
	Wait func(ctx context.Context, dyn dynamic.Interface, gvr schema.GroupVersionResource, ns, name string, timeout time.Duration) error
}

// Rotate advances the CA rotation by at most one stage, and returns what it did or why it waited. It is safe to run
// at any time and as often as wanted: each stage checks its conditions, and a run interrupted halfway is completed
// by the next one. It never reads a Secret.
func Rotate(ctx context.Context, dyn dynamic.Interface, c RotateConfig) (string, error) {
	now := c.Now()
	st, err := GetState(ctx, dyn)
	if err != nil {
		return "", err
	}
	cas, err := ListCAs(ctx, dyn, c.Namespace)
	if err != nil {
		return "", err
	}
	switch st.Stage {
	case StageSteady, "":
		return c.steady(ctx, dyn, st, cas, now)
	case StageOverlap:
		return c.overlap(ctx, dyn, st, now)
	case StageSwitched:
		return c.switched(ctx, dyn, st, cas, now)
	default:
		return "", fmt.Errorf("unknown rotation stage %q on ClusterIssuer %s", st.Stage, Issuer)
	}
}

func (c RotateConfig) steady(ctx context.Context, dyn dynamic.Interface, st State, cas []CA, now time.Time) (string, error) {
	i := slices.IndexFunc(cas, func(ca CA) bool { return ca.Name == st.Current })
	if i < 0 {
		return "", fmt.Errorf("the issuer's CA %s has no Certificate in %s", st.Current, c.Namespace)
	}
	cur := cas[i]
	if age := now.Sub(cur.Created); age < c.MaxAge {
		return fmt.Sprintf("steady: CA %s, key %s old; next rotation due %s", cur.Name, roundAge(age), cur.Created.Add(c.MaxAge).UTC().Format(time.RFC3339)), nil
	}

	// A CA newer than the current one, not yet recorded: a previous run created it, then stopped. Adopt it.
	var next string
	for _, ca := range cas[i+1:] {
		next = ca.Name
	}
	if c.DryRun {
		if next != "" {
			return fmt.Sprintf("would adopt the new CA %s and start the overlap", next), nil
		}
		return fmt.Sprintf("would create a new CA (key of %s is %s old) and start the overlap", cur.Name, roundAge(now.Sub(cur.Created))), nil
	}
	if next == "" {
		next = CAName(now)
		if _, err := dyn.Resource(CertificateGVR).Namespace(c.Namespace).Create(ctx, CACertificate(c.Namespace, next), metav1.CreateOptions{}); err != nil {
			return "", fmt.Errorf("create CA %s: %w", next, err)
		}
		c.Logf("created CA %s", next)
	} else {
		c.Logf("adopting CA %s, created by an earlier run", next)
	}
	wait := c.Wait
	if wait == nil {
		wait = WaitReady
	}
	if err := wait(ctx, dyn, CertificateGVR, c.Namespace, next, c.WaitTimeout); err != nil {
		return "", err
	}
	if err := c.setStage(ctx, dyn, StageOverlap, now, map[string]string{AnnPrevious: st.Current, AnnNext: next}, ""); err != nil {
		return "", err
	}
	return fmt.Sprintf("overlap begins: agents now trust %s and %s; the switch comes after %s", st.Current, next, c.Overlap), nil
}

func (c RotateConfig) overlap(ctx context.Context, dyn dynamic.Interface, st State, now time.Time) (string, error) {
	if st.Next == "" {
		return "", fmt.Errorf("stage overlap without %s on ClusterIssuer %s", AnnNext, Issuer)
	}
	newCA, err := c.caCert(ctx, dyn, st.Next)
	if err != nil {
		return "", err
	}
	for _, ns := range c.AgentNamespaces {
		cm, err := dyn.Resource(configMapGVR).Namespace(ns).Get(ctx, c.BundleConfigMap, metav1.GetOptions{})
		if err != nil {
			return "", fmt.Errorf("namespace %s: %w", ns, err)
		}
		data, _, _ := unstructured.NestedString(cm.Object, "data", "ca.crt")
		if !BundleHas([]byte(data), newCA) {
			return fmt.Sprintf("waiting: the new CA %s hasn't reached %s/%s yet (trust-manager)", st.Next, ns, c.BundleConfigMap), nil
		}
	}
	if left := st.Since.Add(c.Overlap).Sub(now); left > 0 {
		return fmt.Sprintf("waiting: every agents' namespace trusts %s; the overlap ends in %s (%s)", st.Next, roundAge(left), st.Since.Add(c.Overlap).UTC().Format(time.RFC3339)), nil
	}
	if c.DryRun {
		return fmt.Sprintf("would switch the issuer to %s and renew the gateway certificate", st.Next), nil
	}
	// The issuer's CA and the stage change in one update.
	if err := c.setStage(ctx, dyn, StageSwitched, now, map[string]string{AnnCurrent: st.Next, AnnNext: ""}, st.Next); err != nil {
		return "", err
	}
	c.Logf("issuer %s now signs with %s", Issuer, st.Next)
	if err := c.renewGateway(ctx, dyn); err != nil {
		return "", err
	}
	return fmt.Sprintf("switched: the issuer signs with %s, the gateway certificate is being reissued; %s leaves the bundle after %s", st.Next, st.Previous, c.Hold), nil
}

func (c RotateConfig) switched(ctx context.Context, dyn dynamic.Interface, st State, cas []CA, now time.Time) (string, error) {
	newCA, err := c.caCert(ctx, dyn, st.Current)
	if err != nil {
		return "", err
	}
	leaf, ready, err := c.gatewayLeaf(ctx, dyn)
	if err != nil {
		return "", err
	}
	if leaf == nil || leaf.CheckSignatureFrom(newCA) != nil {
		if ready && !c.DryRun {
			// The certificate is Ready with an old leaf: the renewal didn't happen (an interrupted run). Ask again.
			if err := c.renewGateway(ctx, dyn); err != nil {
				return "", err
			}
			return fmt.Sprintf("waiting: the gateway certificate isn't from %s yet; renewal requested again", st.Current), nil
		}
		return fmt.Sprintf("waiting: the gateway certificate isn't from %s yet", st.Current), nil
	}
	if left := st.Since.Add(c.Hold).Sub(now); left > 0 {
		return fmt.Sprintf("waiting: the gateway serves %s's certificate; %s leaves the bundle in %s", st.Current, st.Previous, roundAge(left)), nil
	}
	if c.DryRun {
		return fmt.Sprintf("would delete the old CA %s (it leaves the bundle) and return to steady", st.Previous), nil
	}
	if st.Previous != "" && slices.ContainsFunc(cas, func(ca CA) bool { return ca.Name == st.Previous }) {
		// With cert-manager's enableCertificateOwnerRef, its Secret goes too, and so it leaves the bundle.
		err := dyn.Resource(CertificateGVR).Namespace(c.Namespace).Delete(ctx, st.Previous, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return "", fmt.Errorf("delete the old CA %s: %w", st.Previous, err)
		}
		c.Logf("deleted the old CA %s", st.Previous)
	}
	if err := c.setStage(ctx, dyn, StageSteady, now, map[string]string{AnnPrevious: ""}, ""); err != nil {
		return "", err
	}
	return fmt.Sprintf("steady: the rotation to %s is complete", st.Current), nil
}

// setStage records a stage on the ClusterIssuer, with other annotations ("" removes one), and, if caSecret isn't
// empty, the CA it signs with: one update, so a stage and its CA never disagree.
func (c RotateConfig) setStage(ctx context.Context, dyn dynamic.Interface, stage string, now time.Time, ann map[string]string, caSecret string) error {
	o, err := dyn.Resource(ClusterIssuerGVR).Get(ctx, Issuer, metav1.GetOptions{})
	if err != nil {
		return err
	}
	a := o.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	a[AnnStage] = stage
	a[AnnSince] = now.UTC().Format(time.RFC3339)
	for k, v := range ann {
		if v == "" {
			delete(a, k)
		} else {
			a[k] = v
		}
	}
	o.SetAnnotations(a)
	if caSecret != "" {
		if err := unstructured.SetNestedField(o.Object, caSecret, "spec", "ca", "secretName"); err != nil {
			return err
		}
	}
	_, err = dyn.Resource(ClusterIssuerGVR).Update(ctx, o, metav1.UpdateOptions{})
	return err
}

// renewGateway asks cert-manager to reissue the gateway certificate now, as `cmctl renew` does: the Issuing
// condition on the Certificate's status.
func (c RotateConfig) renewGateway(ctx context.Context, dyn dynamic.Interface) error {
	res := dyn.Resource(CertificateGVR).Namespace(c.EgressNamespace)
	o, err := res.Get(ctx, c.GatewayCert, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("gateway certificate: %w", err)
	}
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	conds = slices.DeleteFunc(conds, func(x any) bool { m, _ := x.(map[string]any); return m["type"] == "Issuing" })
	conds = append(conds, map[string]any{
		"type": "Issuing", "status": "True", "reason": "ManuallyTriggered",
		"message":            "Certificate re-issuance requested by angband-rotate-ca (CA rotation)",
		"lastTransitionTime": c.Now().UTC().Format(time.RFC3339),
	})
	if err := unstructured.SetNestedSlice(o.Object, conds, "status", "conditions"); err != nil {
		return err
	}
	if _, err := res.UpdateStatus(ctx, o, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("renew the gateway certificate: %w", err)
	}
	c.Logf("requested a new gateway certificate (%s/%s)", c.EgressNamespace, c.GatewayCert)
	return nil
}

// gatewayLeaf returns the gateway's current leaf certificate, from the newest CertificateRequest of its
// Certificate (not from its Secret), and whether the Certificate is Ready.
func (c RotateConfig) gatewayLeaf(ctx context.Context, dyn dynamic.Interface) (*x509.Certificate, bool, error) {
	o, err := dyn.Resource(CertificateGVR).Namespace(c.EgressNamespace).Get(ctx, c.GatewayCert, metav1.GetOptions{})
	if err != nil {
		return nil, false, fmt.Errorf("gateway certificate: %w", err)
	}
	ready, _ := ReadyCondition(o)
	pemBytes, err := CertPEM(ctx, dyn, c.EgressNamespace, c.GatewayCert)
	if err != nil {
		if strings.Contains(err.Error(), "no CertificateRequest") || strings.Contains(err.Error(), "no certificate yet") {
			return nil, ready, nil
		}
		return nil, ready, err
	}
	certs, err := ParseCerts(pemBytes)
	if err != nil {
		return nil, ready, err
	}
	return certs[0], ready, nil
}

func (c RotateConfig) caCert(ctx context.Context, dyn dynamic.Interface, name string) (*x509.Certificate, error) {
	p, err := CertPEM(ctx, dyn, c.Namespace, name)
	if err != nil {
		return nil, fmt.Errorf("CA %s: %w", name, err)
	}
	certs, err := ParseCerts(p)
	if err != nil {
		return nil, fmt.Errorf("CA %s: %w", name, err)
	}
	return certs[0], nil
}

func roundAge(d time.Duration) string {
	if d >= 48*time.Hour {
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return d.Round(time.Second).String()
}
