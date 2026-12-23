package prereq

import (
	"context"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/cheleb/angband-synth/internal/pki"
)

// StoreExpect is what Angband needs from the secret store and External Secrets (deploy/secret-store/README.md).
type StoreExpect struct {
	StoreNamespace  string // OpenBao's namespace; its StatefulSet and Service are both called "openbao"
	ESONamespace    string // External Secrets' namespace
	EgressNamespace string // ESO must be scoped to it, and trust-manager must write the store CA there
	// PersonalNamespace holds the users' personal secrets, with an ESO of its own (external-secrets-users). "": no
	// personal secrets.
	PersonalNamespace string
	// APINamespace is angband-api's, which stores the personal secrets: it needs the store CA, and the store to let it
	// in. "": no API, or no personal secrets.
	APINamespace string
	// WebNamespace is the web UI's, whose database's password comes from the store, with an ESO of its own
	// (external-secrets-web). "": no web UI.
	WebNamespace  string
	CertNamespace string // cert-manager's namespace: the store CA's Certificate, trust-manager
	RealSecrets   string // the Secret angband-authz reads, written by the ExternalSecret of the same name
	Keys          []string
	MaxStale      time.Duration // the ExternalSecret's last refresh must be younger (its controller is running)
	Now           time.Time
}

// ExternalSecretGVR is External Secrets' ExternalSecret.
var ExternalSecretGVR = schema.GroupVersionResource{Group: "external-secrets.io", Version: "v1", Resource: "externalsecrets"}

// The store CA and the listener certificate (deploy/secret-store/store-tls.yaml).
const (
	StoreCA        = "angband-store-ca"
	StoreTLS       = "openbao-tls"
	StoreName      = "openbao"
	esoController  = "external-secrets"
	esoUsers       = "external-secrets-users"
	esoWeb         = "external-secrets-web"
	esoWebhook     = "external-secrets-webhook"
	esoCertControl = "external-secrets-cert-controller"
)

// CheckStore checks OpenBao (ready means initialised and unsealed: its readiness probe fails while sealed),
// its certificates, and External Secrets with its scope, without changing anything or talking to the store.
func CheckStore(ctx context.Context, kc kubernetes.Interface, dyn dynamic.Interface, e StoreExpect) Report {
	var r Report
	ss, err := kc.AppsV1().StatefulSets(e.StoreNamespace).Get(ctx, StoreName, metav1.GetOptions{})
	switch {
	case err != nil:
		r.fail("OpenBao: %v", err)
	case ss.Status.ReadyReplicas < 1:
		r.fail("OpenBao not ready: sealed or not initialised (`scripts/store.sh status`, then `init` or `unseal`)")
	default:
		r.ok("OpenBao ready (initialised, unsealed), version %s", strings.TrimPrefix(tagOf(ss.Spec.Template.Spec.Containers[0].Image), "v"))
	}
	for _, c := range []struct{ ns, name string }{{e.CertNamespace, StoreCA}, {e.StoreNamespace, StoreTLS}} {
		o, err := dyn.Resource(pki.CertificateGVR).Namespace(c.ns).Get(ctx, c.name, metav1.GetOptions{})
		if err != nil {
			r.fail("Certificate %s/%s: %v (apply deploy/secret-store/store-tls.yaml)", c.ns, c.name, err)
			continue
		}
		if ok, note := pki.ReadyCondition(o); !ok {
			r.fail("Certificate %s/%s not Ready: %s", c.ns, c.name, note)
			continue
		}
		na, _, _ := unstructured.NestedString(o.Object, "status", "notAfter")
		r.ok("Certificate %s/%s Ready, until %s", c.ns, c.name, na)
	}

	scopes := map[string]string{esoController: e.EgressNamespace}
	names, writes := []string{esoController, esoWebhook}, []string{e.EgressNamespace}
	if e.PersonalNamespace != "" {
		scopes[esoUsers] = e.PersonalNamespace
		names, writes = append(names, esoUsers), append(writes, e.PersonalNamespace)
	}
	if e.WebNamespace != "" {
		scopes[esoWeb] = e.WebNamespace
		names, writes = append(names, esoWeb), append(writes, e.WebNamespace)
	}
	if e.APINamespace != "" {
		writes = append(writes, e.APINamespace)
		l, err := kc.NetworkingV1().NetworkPolicies(e.StoreNamespace).List(ctx, metav1.ListOptions{})
		switch {
		case err != nil:
			r.fail("OpenBao's NetworkPolicy: %v", err)
		case len(l.Items) > 0 && !admits(l.Items, e.APINamespace):
			r.fail("OpenBao's NetworkPolicy doesn't let angband-api in from %s: `helm upgrade openbao` with deploy/secret-store/openbao.values.yaml", e.APINamespace)
		default:
			r.ok("OpenBao lets angband-api in")
		}
	}
	for _, name := range names {
		d, err := kc.AppsV1().Deployments(e.ESONamespace).Get(ctx, name, metav1.GetOptions{})
		switch {
		case err != nil:
			r.fail("%s: %v", name, err)
		case d.Status.ReadyReplicas < 1:
			r.fail("%s: %d ready replicas", name, d.Status.ReadyReplicas)
		default:
			r.ok("%s ready, version %s", name, imageTag(d))
		}
		if want := scopes[name]; want != "" && err == nil {
			checkESOScope(&r, d, want)
		}
	}
	if _, err := kc.AppsV1().Deployments(e.ESONamespace).Get(ctx, esoCertControl, metav1.GetOptions{}); err == nil {
		r.fail("%s exists: it may read every Secret in the cluster (certController.create: false)", esoCertControl)
	}

	if d, err := kc.AppsV1().Deployments(e.CertNamespace).Get(ctx, "trust-manager", metav1.GetOptions{}); err == nil {
		targets, ok := argValue(d, "--target-namespaces=")
		for _, ns := range writes {
			if ok && !slices.Contains(strings.Split(targets, ","), ns) {
				r.fail("trust-manager can't write in %s: the store CA won't be there (deploy/secret-store/README.md)", ns)
			} else {
				r.ok("trust-manager may write the store CA in %s", ns)
			}
		}
	}
	if e.RealSecrets != "" {
		checkRealSecrets(ctx, &r, kc, dyn, e)
	}
	return r
}

// admits says whether one of the policies lets angband-api's pods in from ns.
func admits(nps []networkingv1.NetworkPolicy, ns string) bool {
	for _, np := range nps {
		for _, in := range np.Spec.Ingress {
			for _, p := range in.From {
				if p.NamespaceSelector != nil && p.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] == ns &&
					(p.PodSelector == nil || p.PodSelector.MatchLabels["app"] == "angband-api") {
					return true
				}
			}
		}
	}
	return false
}

// checkRealSecrets checks the ExternalSecret is syncing, and the Secret has every key (names only: values are
// never decoded).
func checkRealSecrets(ctx context.Context, r *Report, kc kubernetes.Interface, dyn dynamic.Interface, e StoreExpect) {
	es, err := dyn.Resource(ExternalSecretGVR).Namespace(e.EgressNamespace).Get(ctx, e.RealSecrets, metav1.GetOptions{})
	switch {
	case err != nil:
		r.fail("ExternalSecret %s/%s: %v (the Angband chart's secretStore)", e.EgressNamespace, e.RealSecrets, err)
	default:
		if ok, note := pki.ReadyCondition(es); !ok {
			r.fail("ExternalSecret %s not syncing: %s (agents keep the last values meanwhile)", e.RealSecrets, note)
		} else {
			// Ready stays True when nobody updates it (the controller stopped): the refresh time tells.
			s, _, _ := unstructured.NestedString(es.Object, "status", "refreshTime")
			t, err := time.Parse(time.RFC3339, s)
			switch age := e.Now.Sub(t); {
			case err != nil:
				r.fail("ExternalSecret %s: no refresh time (%q)", e.RealSecrets, s)
			case e.MaxStale > 0 && age > e.MaxStale:
				r.fail("ExternalSecret %s last refreshed %s ago (%s): is External Secrets' controller running?",
					e.RealSecrets, age.Round(time.Second), s)
			default:
				r.ok("ExternalSecret %s syncing, last refresh %s ago", e.RealSecrets, age.Round(time.Second))
			}
		}
	}
	sec, err := kc.CoreV1().Secrets(e.EgressNamespace).Get(ctx, e.RealSecrets, metav1.GetOptions{})
	if err != nil {
		r.fail("Secret %s/%s: %v", e.EgressNamespace, e.RealSecrets, err)
		return
	}
	var missing []string
	for _, k := range e.Keys {
		if len(sec.Data[k]) == 0 {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		r.fail("Secret %s lacks %v: `scripts/store.sh put` them", e.RealSecrets, missing)
		return
	}
	r.ok("Secret %s has %v", e.RealSecrets, e.Keys)
}

func checkESOScope(r *Report, d *appsv1.Deployment, want string) {
	ns, _ := argValue(d, "--namespace=")
	switch {
	case ns == "":
		r.fail("%s isn't scoped: it may write Secrets in every namespace (scopedNamespace, scopedRBAC)", d.Name)
	case ns != want:
		r.fail("%s is scoped to %s, want %s", d.Name, ns, want)
	default:
		r.ok("%s scoped to %s, no cluster-wide stores", d.Name, ns)
	}
	for _, a := range d.Spec.Template.Spec.Containers[0].Args {
		if a == "--enable-cluster-store-reconciler=true" {
			r.fail("External Secrets reconciles ClusterSecretStores (processClusterStore: false)")
		}
	}
}

func argValue(d *appsv1.Deployment, prefix string) (string, bool) {
	for _, a := range d.Spec.Template.Spec.Containers[0].Args {
		if v, ok := strings.CutPrefix(a, prefix); ok {
			return v, true
		}
	}
	return "", false
}
