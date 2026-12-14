// Command angband-check-prereqs checks everything Angband needs from the cluster but doesn't install, without
// changing anything: Istio (deploy/istio/README.md), then cert-manager, trust-manager and the CA
// (deploy/cert-manager/README.md), then the secret store and External Secrets (deploy/secret-store/README.md), then
// the included monitoring (deploy/monitoring/README.md; -monitoring=false with another backend). Exit status 1 if
// anything is missing. Run it through scripts/check-prereqs.sh.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cheleb/angband-synth/internal/kube"
	"github.com/cheleb/angband-synth/internal/prereq"
)

func main() {
	istioNS := flag.String("istio-namespace", "istio-system", "istiod's namespace")
	configMap := flag.String("configmap", "istio", "the mesh settings ConfigMap (istio-<revision> for a revision)")
	istiod := flag.String("istiod", "istiod", "istiod's Deployment (istiod-<revision> for a revision)")
	egressNS := flag.String("egress-namespace", "angband-egress", "the namespace angband-authz runs in")
	agentsNS := flag.String("agents-namespaces", "angband-agents", "the agents' namespaces, comma-separated")
	provider := flag.String("provider", "angband-authz", "the ext_authz provider name")
	port := flag.Int("port", 9000, "angband-authz's gRPC port")
	certNS := flag.String("cert-manager-namespace", "cert-manager", "cert-manager's namespace, also trust-manager's trust namespace")
	maxAge := flag.Duration("max-ca-age", 200*24*time.Hour, "the current CA's key must be younger than this (the rotation runs at 180 days)")
	storeNS := flag.String("store-namespace", "openbao", "OpenBao's namespace")
	esoNS := flag.String("eso-namespace", "external-secrets", "External Secrets' namespace")
	personalNS := flag.String("user-secrets-namespace", "angband-user-secrets", "the users' personal secrets' namespace (checked when it exists)")
	apiNS := flag.String("api-namespace", "angband-api", "angband-api's namespace (its access to the store is checked when it and the personal secrets' exist)")
	webNS := flag.String("web-namespace", "angband-web", "the web UI's namespace (checked when it exists)")
	realSecrets := flag.String("real-secrets", "angband-real-secrets", "the Secret angband-authz reads, and its ExternalSecret")
	maxStale := flag.Duration("max-refresh-age", 5*time.Minute, "the ExternalSecret's last refresh must be younger (it refreshes every minute)")
	keys := flag.String("keys", "GITHUB_TOKEN,ANTHROPIC_API_KEY", "the keys it must have (add GITHUB_APP_PRIVATE_KEY while the App key is a file, not in Transit)")
	monitoring := flag.Bool("monitoring", true, "check the included monitoring (false: another backend receives the metrics)")
	monNS := flag.String("monitoring-namespace", "monitoring", "the collector's and kube-prometheus-stack's namespace")
	grafana := flag.Bool("grafana", true, "with -monitoring, also check Grafana (false: kube-prometheus-stack without it)")
	flag.Parse()

	kc, dyn, err := kube.Clients()
	if err != nil {
		fmt.Fprintln(os.Stderr, "angband-check-prereqs:", err)
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	fmt.Println("== Istio")
	ri := prereq.CheckIstio(ctx, kc, prereq.IstioCluster{Namespace: *istioNS, Istiod: *istiod, ConfigMap: *configMap},
		prereq.IstioExpect{Provider: *provider, Service: "angband-authz." + *egressNS + ".svc.cluster.local", Port: *port})
	ri.Print()
	fmt.Println("== cert-manager, trust-manager, the CA")
	rp := prereq.CheckPKI(ctx, kc, dyn, prereq.PKIExpect{
		Namespace: *certNS, AgentNamespaces: strings.Split(*agentsNS, ","), MaxCAAge: *maxAge,
	}, time.Now())
	rp.Print()
	fmt.Println("== the secret store, External Secrets")
	if _, err := kc.CoreV1().Namespaces().Get(ctx, *personalNS, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		*personalNS = "" // no personal secrets here
	}
	if _, err := kc.CoreV1().Namespaces().Get(ctx, *apiNS, metav1.GetOptions{}); apierrors.IsNotFound(err) || *personalNS == "" {
		*apiNS = ""
	}
	if _, err := kc.CoreV1().Namespaces().Get(ctx, *webNS, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		*webNS = "" // no web UI here
	}
	rs := prereq.CheckStore(ctx, kc, dyn, prereq.StoreExpect{
		StoreNamespace: *storeNS, ESONamespace: *esoNS, EgressNamespace: *egressNS, PersonalNamespace: *personalNS, APINamespace: *apiNS, WebNamespace: *webNS, CertNamespace: *certNS,
		RealSecrets: *realSecrets, Keys: strings.Split(*keys, ","), MaxStale: *maxStale, Now: time.Now(),
	})
	rs.Print()
	problems := len(ri.Problems) + len(rp.Problems) + len(rs.Problems)
	if *monitoring {
		fmt.Println("== monitoring: the OpenTelemetry Collector, kube-prometheus-stack")
		e := prereq.MonitoringExpect{Namespace: *monNS,
			CollectorLabel: "opentelemetry-collector", OperatorLabel: "kube-prometheus-stack-prometheus-operator"}
		if *grafana {
			e.GrafanaLabel = "grafana"
		}
		rm := prereq.CheckMonitoring(ctx, kc, dyn, e)
		rm.Print()
		problems += len(rm.Problems)
	}
	if problems > 0 {
		os.Exit(1)
	}
}
