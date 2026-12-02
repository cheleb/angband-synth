package prereq

import (
	"context"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/cheleb/angband-synth/internal/pki"
)

// PKIExpect is what Angband needs from cert-manager and trust-manager (deploy/cert-manager/README.md).
type PKIExpect struct {
	Namespace       string        // cert-manager's namespace, also the trust namespace
	AgentNamespaces []string      // trust-manager must be allowed to write there
	MaxCAAge        time.Duration // the current CA's key must be younger: the rotation job is running
}

// The Deployments the cert-manager and trust-manager charts install, by their default names.
var pkiDeployments = []string{"cert-manager", "cert-manager-webhook", "cert-manager-cainjector", "trust-manager"}

// CheckPKI checks cert-manager, trust-manager, the ClusterIssuer angband-ca and its CA, without changing anything.
func CheckPKI(ctx context.Context, kc kubernetes.Interface, dyn dynamic.Interface, e PKIExpect, now time.Time) Report {
	var r Report
	for _, name := range pkiDeployments {
		d, err := kc.AppsV1().Deployments(e.Namespace).Get(ctx, name, metav1.GetOptions{})
		switch {
		case err != nil:
			r.fail("%s: %v", name, err)
		case d.Status.ReadyReplicas < 1:
			r.fail("%s: %d ready replicas", name, d.Status.ReadyReplicas)
		default:
			r.ok("%s ready, version %s", name, imageTag(d))
		}
		if name == "trust-manager" && err == nil {
			checkTrustManagerArgs(&r, d, e)
		}
	}

	st, err := pki.GetState(ctx, dyn)
	if err != nil {
		r.fail("ClusterIssuer %s: %v (run `angband-rotate-ca init`)", pki.Issuer, err)
		return r
	}
	if !st.Ready {
		r.fail("ClusterIssuer %s not Ready: %s", pki.Issuer, st.Note)
	} else {
		r.ok("ClusterIssuer %s Ready, signs with %s (rotation stage %s)", pki.Issuer, st.Current, st.Stage)
	}

	cas, err := pki.ListCAs(ctx, dyn, e.Namespace)
	if err != nil {
		r.fail("CA Certificates: %v", err)
		return r
	}
	i := slices.IndexFunc(cas, func(c pki.CA) bool { return c.Name == st.Current })
	if i < 0 {
		r.fail("the issuer's CA %s has no Certificate labelled %s in %s", st.Current, pki.CALabel, e.Namespace)
		return r
	}
	ca := cas[i]
	age := now.Sub(ca.Created)
	switch {
	case !ca.Ready:
		r.fail("CA %s not Ready: %s", ca.Name, ca.ReadyNote)
	case age > e.MaxCAAge:
		r.fail("CA %s: key %d days old, more than %d: is the rotation job running? (`angband-rotate-ca status`)",
			ca.Name, int(age.Hours()/24), int(e.MaxCAAge.Hours()/24))
	default:
		r.ok("CA %s Ready, key %d days old", ca.Name, int(age.Hours()/24))
	}
	return r
}

func checkTrustManagerArgs(r *Report, d *appsv1.Deployment, e PKIExpect) {
	var trustNS, targets string
	hasTargets := false
	for _, a := range d.Spec.Template.Spec.Containers[0].Args {
		if v, ok := strings.CutPrefix(a, "--trust-namespace="); ok {
			trustNS = v
		}
		if v, ok := strings.CutPrefix(a, "--target-namespaces="); ok {
			targets, hasTargets = v, true
		}
	}
	if trustNS != e.Namespace {
		r.fail("trust-manager's trust namespace is %q, want %q", trustNS, e.Namespace)
	}
	if !hasTargets {
		r.fail("trust-manager may write in every namespace: set app.targetNamespaces to the agents' namespaces")
		return
	}
	list := strings.Split(targets, ",")
	var missing []string
	for _, ns := range e.AgentNamespaces {
		if !slices.Contains(list, ns) {
			missing = append(missing, ns)
		}
	}
	if len(missing) > 0 {
		r.fail("trust-manager's target namespaces %v lack %v: agents there won't get the CA", list, missing)
		return
	}
	r.ok("trust-manager: trust namespace %s, writes only in %v", trustNS, list)
}
