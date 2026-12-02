// Command angband-check-istio checks the Istio prerequisite (deploy/istio/README.md) without changing anything:
// istiod is running, and the mesh settings have the angband-authz ext_authz provider and the access log.
// Exit status 1 if anything is missing. Run it through scripts/check-istio.sh; scripts/check-prereqs.sh checks
// Istio and cert-manager together.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/cheleb/angband-synth/internal/kube"
	"github.com/cheleb/angband-synth/internal/prereq"
)

func main() {
	istioNS := flag.String("istio-namespace", "istio-system", "istiod's namespace")
	configMap := flag.String("configmap", "istio", "the mesh settings ConfigMap (istio-<revision> for a revision)")
	istiod := flag.String("istiod", "istiod", "istiod's Deployment (istiod-<revision> for a revision)")
	meshFile := flag.String("mesh-config", "", "check this mesh settings file instead of the cluster's (no cluster access)")
	egressNS := flag.String("egress-namespace", "angband-egress", "the namespace angband-authz runs in")
	provider := flag.String("provider", "angband-authz", "the ext_authz provider name")
	port := flag.Int("port", 9000, "angband-authz's gRPC port")
	flag.Parse()

	want := prereq.IstioExpect{Provider: *provider, Service: "angband-authz." + *egressNS + ".svc.cluster.local", Port: *port}
	var r prereq.Report
	if *meshFile != "" {
		b, err := os.ReadFile(*meshFile)
		if err != nil {
			fail(err)
		}
		r = prereq.MeshReport(b, want)
	} else {
		kc, _, err := kube.Clients()
		if err != nil {
			fail(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		r = prereq.CheckIstio(ctx, kc, prereq.IstioCluster{Namespace: *istioNS, Istiod: *istiod, ConfigMap: *configMap}, want)
	}
	r.Print()
	if len(r.Problems) > 0 {
		os.Exit(1)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "angband-check-istio:", err)
	os.Exit(2)
}
