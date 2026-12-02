package pki

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// Init creates, once per cluster: the bootstrap ClusterIssuer, the first CA in ns, and the ClusterIssuer angband-ca
// signing with it. It refuses to run if a CA or angband-ca already exists. logf reports each step.
func Init(ctx context.Context, dyn dynamic.Interface, ns string, now time.Time, logf func(string, ...any)) error {
	if _, err := dyn.Resource(ClusterIssuerGVR).Get(ctx, Issuer, metav1.GetOptions{}); err == nil {
		return fmt.Errorf("ClusterIssuer %s already exists: already initialised (see `angband-rotate-ca status`)", Issuer)
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	cas, err := ListCAs(ctx, dyn, ns)
	if err != nil {
		return err
	}
	if len(cas) > 0 {
		return fmt.Errorf("CA %s already exists in %s, but not ClusterIssuer %s: finish or clean up by hand", cas[0].Name, ns, Issuer)
	}

	if _, err := dyn.Resource(ClusterIssuerGVR).Create(ctx, BootstrapIssuerObject(), metav1.CreateOptions{}); err == nil {
		logf("created ClusterIssuer %s (selfSigned)", BootstrapIssuer)
	} else if apierrors.IsAlreadyExists(err) {
		logf("ClusterIssuer %s already exists", BootstrapIssuer)
	} else {
		return err
	}
	if err := WaitReady(ctx, dyn, ClusterIssuerGVR, "", BootstrapIssuer, time.Minute); err != nil {
		return err
	}

	name := CAName(now)
	if _, err := dyn.Resource(CertificateGVR).Namespace(ns).Create(ctx, CACertificate(ns, name), metav1.CreateOptions{}); err != nil {
		return err
	}
	logf("created CA Certificate %s/%s (CN=%s, ECDSA P-256, a new key)", ns, name, CommonName)
	if err := WaitReady(ctx, dyn, CertificateGVR, ns, name, 2*time.Minute); err != nil {
		return err
	}

	if _, err := dyn.Resource(ClusterIssuerGVR).Create(ctx, IssuerObject(name, now), metav1.CreateOptions{}); err != nil {
		return err
	}
	logf("created ClusterIssuer %s, signing with %s", Issuer, name)
	return WaitReady(ctx, dyn, ClusterIssuerGVR, "", Issuer, time.Minute)
}

// WaitReady waits until a cert-manager object's Ready condition is True.
func WaitReady(ctx context.Context, dyn dynamic.Interface, gvr schema.GroupVersionResource, ns, name string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var note string
	for {
		o, err := dyn.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			var ok bool
			if ok, note = ReadyCondition(o); ok {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s %s not Ready after %s: %s", gvr.Resource, name, timeout, note)
		case <-time.After(time.Second):
		}
	}
}
