package prereq

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/cheleb/angband-synth/internal/pki"
)

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func deploy(name, image string, ready int32, args ...string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "cert-manager"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Image: image, Args: args}},
		}}},
		Status: appsv1.DeploymentStatus{ReadyReplicas: ready},
	}
}

func ready(o *unstructured.Unstructured, ok bool) *unstructured.Unstructured {
	s := "True"
	if !ok {
		s = "False"
	}
	_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"type": "Ready", "status": s, "message": "test says no"}}, "status", "conditions")
	return o
}

func ca(name string, age time.Duration, ok bool) *unstructured.Unstructured {
	o := ready(pki.CACertificate("cert-manager", name), ok)
	o.SetCreationTimestamp(metav1.NewTime(now.Add(-age)))
	return o
}

func dynClient(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		pki.CertificateGVR:        "CertificateList",
		pki.ClusterIssuerGVR:      "ClusterIssuerList",
		pki.CertificateRequestGVR: "CertificateRequestList",
		ExternalSecretGVR:         "ExternalSecretList",
	}, objs...)
}

type healthy struct {
	deploys []runtime.Object
	dyn     []runtime.Object
}

func goodCluster() healthy {
	return healthy{
		deploys: []runtime.Object{
			deploy("cert-manager", "quay.io/jetstack/cert-manager-controller:v1.21.3", 1),
			deploy("cert-manager-webhook", "quay.io/jetstack/cert-manager-webhook:v1.21.3", 1),
			deploy("cert-manager-cainjector", "quay.io/jetstack/cert-manager-cainjector:v1.21.3", 1),
			deploy("trust-manager", "quay.io/jetstack/trust-manager:v0.26.0@sha256:abc", 1,
				"--trust-namespace=cert-manager", "--target-namespaces=angband-agents"),
		},
		dyn: []runtime.Object{
			ready(pki.IssuerObject("angband-ca-1", now), true),
			ca("angband-ca-1", 10*24*time.Hour, true),
		},
	}
}

var expect = PKIExpect{Namespace: "cert-manager", AgentNamespaces: []string{"angband-agents"}, MaxCAAge: 200 * 24 * time.Hour}

func run(h healthy, e PKIExpect) Report {
	return CheckPKI(context.Background(), fake.NewClientset(h.deploys...), dynClient(h.dyn...), e, now)
}

func TestCheckPKIHealthy(t *testing.T) {
	r := run(goodCluster(), expect)
	if len(r.Problems) > 0 {
		t.Fatalf("problems on a healthy cluster: %v", r.Problems)
	}
	joined := strings.Join(r.OK, "\n")
	for _, want := range []string{"cert-manager ready, version v1.21.3", "trust-manager ready, version v0.26.0", "writes only in [angband-agents]", "signs with angband-ca-1", "key 10 days old"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
}

// Each broken piece is reported, and named: the control is TestCheckPKIHealthy.
func TestCheckPKIProblems(t *testing.T) {
	cases := []struct {
		name    string
		breakIt func(*healthy, *PKIExpect)
		want    string
	}{
		{"webhook missing", func(h *healthy, _ *PKIExpect) { h.deploys = h.deploys[0:1] }, "cert-manager-webhook: "},
		{"trust-manager not ready", func(h *healthy, _ *PKIExpect) {
			h.deploys[3] = deploy("trust-manager", "x:v0.26.0", 0, "--trust-namespace=cert-manager", "--target-namespaces=angband-agents")
		}, "trust-manager: 0 ready replicas"},
		{"trust-manager writes everywhere", func(h *healthy, _ *PKIExpect) {
			h.deploys[3] = deploy("trust-manager", "x:v0.26.0", 1, "--trust-namespace=cert-manager")
		}, "may write in every namespace"},
		{"agents' namespace not a target", func(_ *healthy, e *PKIExpect) { e.AgentNamespaces = []string{"other-agents"} }, "lack [other-agents]"},
		{"wrong trust namespace", func(h *healthy, _ *PKIExpect) {
			h.deploys[3] = deploy("trust-manager", "x:v0.26.0", 1, "--trust-namespace=trust", "--target-namespaces=angband-agents")
		}, `trust namespace is "trust"`},
		{"no issuer", func(h *healthy, _ *PKIExpect) { h.dyn = h.dyn[1:] }, "angband-rotate-ca init"},
		{"issuer not ready", func(h *healthy, _ *PKIExpect) { h.dyn[0] = ready(pki.IssuerObject("angband-ca-1", now), false) }, "not Ready: test says no"},
		{"issuer's CA missing", func(h *healthy, _ *PKIExpect) { h.dyn = h.dyn[:1] }, "has no Certificate"},
		{"CA not ready", func(h *healthy, _ *PKIExpect) { h.dyn[1] = ca("angband-ca-1", time.Hour, false) }, "CA angband-ca-1 not Ready"},
		{"rotation overdue", func(h *healthy, _ *PKIExpect) { h.dyn[1] = ca("angband-ca-1", 201*24*time.Hour, true) }, "201 days old, more than 200"},
		{"issuer changed by hand", func(h *healthy, _ *PKIExpect) {
			o := pki.IssuerObject("angband-ca-1", now)
			_ = unstructured.SetNestedField(o.Object, "other", "spec", "ca", "secretName")
			h.dyn[0] = ready(o, true)
		}, "changed by hand"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, e := goodCluster(), expect
			c.breakIt(&h, &e)
			r := run(h, e)
			if !strings.Contains(strings.Join(r.Problems, "\n"), c.want) {
				t.Errorf("want a problem containing %q, got %v", c.want, r.Problems)
			}
		})
	}
}
