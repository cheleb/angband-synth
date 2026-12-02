// Command angband-check-istio checks the Istio prerequisite (deploy/istio/README.md) without changing anything:
// istiod is running, and the mesh settings have the angband-authz ext_authz provider and the access log.
// Exit status 1 if anything is missing. Run it through scripts/check-istio.sh.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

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
	var problems []string
	ok := func(format string, a ...any) { fmt.Printf("OK    "+format+"\n", a...) }

	var mesh []byte
	if *meshFile != "" {
		b, err := os.ReadFile(*meshFile)
		if err != nil {
			fail(err)
		}
		mesh = b
	} else {
		cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), nil).ClientConfig()
		if err != nil {
			fail(err)
		}
		client, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			fail(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		d, err := client.AppsV1().Deployments(*istioNS).Get(ctx, *istiod, metav1.GetOptions{})
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("istiod: %v", err))
		case d.Status.ReadyReplicas < 1:
			problems = append(problems, fmt.Sprintf("istiod: %d ready replicas", d.Status.ReadyReplicas))
		default:
			img := d.Spec.Template.Spec.Containers[0].Image
			ok("istiod ready (%d replicas), version %s", d.Status.ReadyReplicas, img[strings.LastIndex(img, ":")+1:])
		}

		cm, err := client.CoreV1().ConfigMaps(*istioNS).Get(ctx, *configMap, metav1.GetOptions{})
		if err != nil {
			problems = append(problems, fmt.Sprintf("mesh settings: %v", err))
		} else {
			mesh = []byte(cm.Data["mesh"])
		}
	}

	if mesh != nil {
		p := prereq.CheckMesh(mesh, want)
		if len(p) == 0 {
			ok("mesh settings: provider %s → %s:%d, access log on", want.Provider, want.Service, want.Port)
		}
		problems = append(problems, p...)
	}
	for _, p := range problems {
		fmt.Println("FAIL  " + p)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "angband-check-istio:", err)
	os.Exit(2)
}
