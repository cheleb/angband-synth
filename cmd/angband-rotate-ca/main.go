// Command angband-rotate-ca manages the CA that agents trust (deploy/cert-manager/README.md).
//
//	angband-rotate-ca init     once per cluster: the bootstrap issuer, the first CA, the ClusterIssuer angband-ca
//	angband-rotate-ca status   the current CA, its key's age, the rotation stage
//	angband-rotate-ca run      advance the key rotation by at most one stage (run it daily, from cron)
//
// It never reads a Secret, so the kubeconfig it runs with needs no access to the CA's key.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"k8s.io/client-go/dynamic"

	"github.com/cheleb/angband-synth/internal/kube"
	"github.com/cheleb/angband-synth/internal/pki"
)

func main() {
	fs := flag.NewFlagSet("angband-rotate-ca", flag.ExitOnError)
	ns := fs.String("namespace", "cert-manager", "the trust namespace: where the CAs live (trust-manager's app.trust.namespace)")
	maxAge := fs.Duration("max-age", 180*24*time.Hour, "replace the CA's key when it is older than this")
	overlap := fs.Duration("overlap", 48*time.Hour, "run: how long agents trust both CAs before the gateway switches")
	hold := fs.Duration("hold", 24*time.Hour, "run: how long the old CA stays trusted after the switch")
	agentsNS := fs.String("agents-namespaces", "angband-agents", "run: the agents' namespaces, comma-separated")
	egressNS := fs.String("egress-namespace", "angband-egress", "run: the gateway certificate's namespace")
	gatewayCert := fs.String("gateway-certificate", "angband-mitm", "run: the gateway Certificate (the chart's gateway.tlsSecret)")
	dryRun := fs.Bool("dry-run", false, "run: say what the run would do, change nothing")
	shortOverlap := fs.Bool("allow-short-overlap", false, "run: accept an --overlap under 5m (tests only: pods' CA files may not be refreshed yet)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: angband-rotate-ca init|status|run [flags]")
		fs.PrintDefaults()
	}
	if len(os.Args) < 2 {
		fs.Usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	_ = fs.Parse(os.Args[2:])

	_, dyn, err := kube.Clients()
	if err != nil {
		fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	now := time.Now()

	switch cmd {
	case "init":
		if err := pki.Init(ctx, dyn, *ns, now, func(f string, a ...any) { fmt.Printf(f+"\n", a...) }); err != nil {
			fail(err)
		}
		fmt.Println("done: run scripts/check-prereqs.sh")
	case "run":
		if *overlap < 5*time.Minute && !*shortOverlap {
			fail(fmt.Errorf("--overlap %s is too short: the kubelet can take over 2 minutes to refresh the CA file in pods (use --allow-short-overlap in tests)", *overlap))
		}
		msg, err := pki.Rotate(ctx, dyn, pki.RotateConfig{
			Namespace: *ns, AgentNamespaces: strings.Split(*agentsNS, ","), EgressNamespace: *egressNS,
			GatewayCert: *gatewayCert, BundleConfigMap: "angband-ca",
			MaxAge: *maxAge, Overlap: *overlap, Hold: *hold, DryRun: *dryRun, WaitTimeout: 2 * time.Minute,
			Logf: func(f string, a ...any) {
				fmt.Printf("%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(f, a...))
			},
			Now: time.Now,
		})
		if err != nil {
			fail(err)
		}
		fmt.Printf("%s %s\n", time.Now().UTC().Format(time.RFC3339), msg)
	case "status":
		if err := status(ctx, dyn, *ns, now, *maxAge); err != nil {
			fail(err)
		}
	default:
		fs.Usage()
		os.Exit(2)
	}
}

func status(ctx context.Context, dyn dynamic.Interface, ns string, now time.Time, maxAge time.Duration) error {
	st, err := pki.GetState(ctx, dyn)
	if err != nil {
		return err
	}
	cas, err := pki.ListCAs(ctx, dyn, ns)
	if err != nil {
		return err
	}
	ready := "Ready"
	if !st.Ready {
		ready = "NOT Ready: " + st.Note
	}
	fmt.Printf("issuer   %s (%s), signs with %s\n", pki.Issuer, ready, st.Current)
	fmt.Printf("stage    %s since %s", st.Stage, st.Since.Format(time.RFC3339))
	if st.Previous != "" || st.Next != "" {
		fmt.Printf(" (previous %s, next %s)", or(st.Previous), or(st.Next))
	}
	fmt.Println()
	for _, ca := range cas {
		mark := " "
		if ca.Name == st.Current {
			mark = "*"
		}
		r := "Ready"
		if !ca.Ready {
			r = "NOT Ready: " + ca.ReadyNote
		}
		age := now.Sub(ca.Created)
		fmt.Printf("CA     %s %s  key age %s  certificate until %s  %s\n", mark, ca.Name, days(age), ca.NotAfter.Format("2006-01-02"), r)
		if ca.Name == st.Current && st.Stage == pki.StageSteady {
			fmt.Printf("next rotation due %s (--max-age %s)\n", ca.Created.Add(maxAge).Format("2006-01-02"), days(maxAge))
		}
	}
	return nil
}

func days(d time.Duration) string {
	if d < 48*time.Hour {
		return d.Round(time.Second).String()
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func or(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "%s angband-rotate-ca: %v\n", time.Now().UTC().Format(time.RFC3339), err)
	os.Exit(1)
}
