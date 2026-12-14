package prereq

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

var storeExpect = StoreExpect{StoreNamespace: "openbao", ESONamespace: "external-secrets", EgressNamespace: "egress",
	CertNamespace: "cert-manager", RealSecrets: "real", Keys: []string{"A", "B"},
	MaxStale: 5 * time.Minute, Now: now}

func externalSecret(ok bool) *unstructured.Unstructured {
	return externalSecretAt(ok, now.Add(-time.Minute))
}

func externalSecretAt(ok bool, refreshed time.Time) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "external-secrets.io/v1", "kind": "ExternalSecret",
		"metadata": map[string]any{"name": "real", "namespace": "egress"},
		"status":   map[string]any{"refreshTime": refreshed.UTC().Format(time.RFC3339)},
	}}
	return ready(o, ok)
}

func realSecret(keys ...string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "real", Namespace: "egress"}, Data: map[string][]byte{}}
	for _, k := range keys {
		s.Data[k] = []byte("x")
	}
	return s
}

func inNS(d *appsv1.Deployment, ns string) *appsv1.Deployment { d.Namespace = ns; return d }

func bao(ready int32) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "openbao", Namespace: "openbao"},
		Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Image: "quay.io/openbao/openbao:2.7.3"}},
		}}},
		Status: appsv1.StatefulSetStatus{ReadyReplicas: ready},
	}
}

func cert(ns, name string, ok bool) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"name": name, "namespace": ns},
		"status":   map[string]any{"notAfter": "2027-12-02T00:00:00Z"},
	}}
	return ready(o, ok)
}

type storeWorld struct {
	kube []runtime.Object
	dyn  []runtime.Object
}

func healthyStore() storeWorld {
	return storeWorld{
		kube: []runtime.Object{
			bao(1),
			inNS(deploy("external-secrets", "ghcr.io/external-secrets/external-secrets:v2.15.0", 1,
				"--namespace=egress", "--enable-cluster-store-reconciler=false"), "external-secrets"),
			inNS(deploy("external-secrets-webhook", "ghcr.io/external-secrets/external-secrets:v2.15.0", 1, "webhook"), "external-secrets"),
			deploy("trust-manager", "quay.io/jetstack/trust-manager:v0.26.0", 1, "--target-namespaces=agents,egress"),
			realSecret("A", "B"),
		},
		dyn: []runtime.Object{cert("cert-manager", StoreCA, true), cert("openbao", StoreTLS, true), externalSecret(true)},
	}
}

func TestCheckStore(t *testing.T) {
	cases := []struct {
		name   string
		change func(*storeWorld)
		want   string // "" = no problem
	}{
		{"healthy", func(*storeWorld) {}, ""},
		{"sealed", func(w *storeWorld) { w.kube[0] = bao(0) }, "sealed or not initialised"},
		{"no OpenBao", func(w *storeWorld) { w.kube = w.kube[1:] }, "OpenBao: "},
		{"no store CA", func(w *storeWorld) { w.dyn = w.dyn[1:] }, "store-tls.yaml"},
		{"listener cert not ready", func(w *storeWorld) { w.dyn[1] = cert("openbao", StoreTLS, false) }, "not Ready"},
		{"ESO not scoped", func(w *storeWorld) {
			w.kube[1] = inNS(deploy("external-secrets", "x:v2.15.0", 1), "external-secrets")
		}, "isn't scoped"},
		{"ESO scoped elsewhere", func(w *storeWorld) {
			w.kube[1] = inNS(deploy("external-secrets", "x:v2.15.0", 1, "--namespace=other"), "external-secrets")
		}, "scoped to other"},
		{"cluster stores on", func(w *storeWorld) {
			w.kube[1] = inNS(deploy("external-secrets", "x:v2.15.0", 1, "--namespace=egress", "--enable-cluster-store-reconciler=true"), "external-secrets")
		}, "ClusterSecretStores"},
		{"webhook down", func(w *storeWorld) {
			w.kube[2] = inNS(deploy("external-secrets-webhook", "x:v2.15.0", 0), "external-secrets")
		}, "0 ready replicas"},
		{"cert controller present", func(w *storeWorld) {
			w.kube = append(w.kube, inNS(deploy("external-secrets-cert-controller", "x:v2.15.0", 1), "external-secrets"))
		}, "every Secret"},
		{"ExternalSecret failing", func(w *storeWorld) { w.dyn[2] = externalSecret(false) }, "not syncing"},
		{"ExternalSecret stale (controller stopped)", func(w *storeWorld) { w.dyn[2] = externalSecretAt(true, now.Add(-8*time.Minute)) }, "controller running"},
		{"no ExternalSecret", func(w *storeWorld) { w.dyn = w.dyn[:2] }, "ExternalSecret egress/real"},
		{"a key missing", func(w *storeWorld) { w.kube[4] = realSecret("A") }, "lacks [B]"},
		{"no Secret", func(w *storeWorld) { w.kube = w.kube[:4] }, "Secret egress/real"},
		{"trust-manager can't reach egress", func(w *storeWorld) {
			w.kube[3] = deploy("trust-manager", "x:v0.26.0", 1, "--target-namespaces=agents")
		}, "can't write in egress"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := healthyStore()
			c.change(&w)
			r := CheckStore(context.Background(), fake.NewSimpleClientset(w.kube...), dynClient(w.dyn...), storeExpect)
			got := strings.Join(r.Problems, "\n")
			if c.want == "" {
				if got != "" {
					t.Fatalf("problems: %s", got)
				}
				if len(r.OK) < 9 {
					t.Fatalf("only %d OK lines: %v", len(r.OK), r.OK)
				}
				return
			}
			if !strings.Contains(got, c.want) {
				t.Fatalf("want a problem containing %q, got %q", c.want, got)
			}
		})
	}
}

// The users' personal secrets, and the web UI's password, have an External Secrets of their own: each release reads and
// writes one namespace.
func TestCheckStorePersonal(t *testing.T) {
	personal, web := storeExpect, storeExpect
	personal.PersonalNamespace, web.WebNamespace = "personal", "personal"
	t.Run("the users'", func(t *testing.T) { checkOwnESO(t, personal, "external-secrets-users") })
	t.Run("the web UI's", func(t *testing.T) { checkOwnESO(t, web, "external-secrets-web") })
}

func checkOwnESO(t *testing.T, e StoreExpect, release string) {
	users := func(scope string) *appsv1.Deployment {
		return inNS(deploy(release, "x:v2.15.0", 1, "--namespace="+scope), "external-secrets")
	}
	for name, c := range map[string]struct {
		eso     *appsv1.Deployment
		targets string
		want    string
	}{
		"healthy":                      {users("personal"), "agents,egress,personal", ""},
		"not installed":                {nil, "agents,egress,personal", release + ": "},
		"scoped elsewhere":             {users("egress"), "agents,egress,personal", release + " is scoped to egress, want personal"},
		"trust-manager can't reach it": {users("personal"), "agents,egress", "can't write in personal"},
	} {
		w := healthyStore()
		w.kube[3] = deploy("trust-manager", "x:v0.26.0", 1, "--target-namespaces="+c.targets)
		if c.eso != nil {
			w.kube = append(w.kube, c.eso)
		}
		r := CheckStore(context.Background(), fake.NewSimpleClientset(w.kube...), dynClient(w.dyn...), e)
		if got := strings.Join(r.Problems, "\n"); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: problems %q, want %q", name, got, c.want)
		}
	}
}

// angband-api stores the personal secrets: the store must let it in, and the store CA reach it.
func TestCheckStoreAPI(t *testing.T) {
	e := storeExpect
	e.APINamespace = "api"
	np := func(ns, app string) *networkingv1.NetworkPolicy {
		return &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: "openbao", Namespace: e.StoreNamespace}, Spec: networkingv1.NetworkPolicySpec{
			Ingress: []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": ns}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}}}}}}}
	}
	for name, c := range map[string]struct {
		np      *networkingv1.NetworkPolicy
		targets string
		want    string
	}{
		"healthy":                      {np("api", "angband-api"), "agents,egress,api", ""},
		"no policy: everyone's in":     {nil, "agents,egress,api", ""},
		"the store refuses it":         {np("egress", "angband-authz"), "agents,egress,api", "doesn't let angband-api in from api"},
		"trust-manager can't reach it": {np("api", "angband-api"), "agents,egress", "can't write in api"},
	} {
		w := healthyStore()
		w.kube[3] = deploy("trust-manager", "x:v0.26.0", 1, "--target-namespaces="+c.targets)
		if c.np != nil {
			w.kube = append(w.kube, c.np)
		}
		r := CheckStore(context.Background(), fake.NewSimpleClientset(w.kube...), dynClient(w.dyn...), e)
		if got := strings.Join(r.Problems, "\n"); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: problems %q, want %q", name, got, c.want)
		}
	}
}
