// angband-controller (plans/phase-7d-triggers.md): GitHub issues labelled by someone with write permission start
// runs. It runs in the agents' namespace as an agent: its GitHub calls go through the egress gateway with a
// placeholder (its own AgentGrant), and its Kubernetes rights are its Role and a ValidatingAdmissionPolicy.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/controller"
	"github.com/cheleb/angband-synth/internal/userdir"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	fatal := func(msg string, err error) { log.Error(msg, "err", err); os.Exit(1) }

	data, err := os.ReadFile(env("ANGBAND_CONTROLLER_CONFIG", "/etc/angband-controller/config.yaml"))
	if err != nil {
		fatal("config", err)
	}
	cfg, err := controller.ParseConfig(data)
	if err != nil {
		fatal("config", err)
	}
	ns := env("ANGBAND_AGENTS_NAMESPACE", "angband-agents")
	rc, err := rest.InClusterConfig()
	if err != nil {
		fatal("kubernetes", err)
	}
	kc, err := kubernetes.NewForConfig(rc)
	if err != nil {
		fatal("kubernetes", err)
	}
	dyn, err := dynamic.NewForConfig(rc)
	if err != nil {
		fatal("kubernetes", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	// The triggers against the cluster's profiles: each exists, none holds a person's subscription.
	agents, err := agent.LoadConfig(ctx, kc, ns)
	if err != nil {
		fatal("the agents' defaults", err)
	}
	if err := cfg.Check(agents); err != nil {
		fatal("triggers", err)
	}
	var deadline time.Duration
	if cfg.Deadline != "" {
		deadline, _ = time.ParseDuration(cfg.Deadline) // checked by ParseConfig
	}
	gateway := env("ANGBAND_GATEWAY", "angband-egress.angband-egress.svc.cluster.local:443")
	if waited, err := controller.WaitForGateway(ctx, gateway, 30*time.Second); err != nil {
		log.Warn("network", "err", err)
	} else if waited > time.Second {
		log.Info("network ready", "after", waited.Round(time.Millisecond).String())
	}
	httpc, err := controller.GatewayClient(gateway, env("ANGBAND_CA", "/etc/angband/ca.crt"))
	if err != nil {
		fatal("gateway", err)
	}
	// The users, when a label's author may be one: their handles, and their namespaces.
	var users *userdir.Dir
	count := 0
	if cfg.Labeller() {
		if users, err = userdir.Watch(ctx, dyn, log); err != nil {
			fatal("users", err)
		}
		count = len(users.All())
	}
	c := &controller.Controller{
		Cfg:    cfg,
		Users:  users,
		GitHub: &controller.GitHub{BaseURL: env("ANGBAND_GITHUB_API", "https://api.github.com"), Token: os.Getenv("GITHUB_TOKEN"), HTTP: httpc},
		Runs: &controller.KubeRuns{Agents: &agent.Client{KC: kc, Dyn: dyn, REST: rc, Namespace: ns}, Users: users, Log: log,
			Credentials: cfg.Credentials},
		Log:         log,
		Deadline:    deadline,
		Credentials: agents.Credentials,
	}

	// One replica polls at a time (a Lease): two would double the API calls, though the label claim keeps runs single.
	id := env("POD_NAME", "angband-controller")
	lock := &resourcelock.LeaseLock{LeaseMeta: metav1.ObjectMeta{Name: "angband-controller", Namespace: ns},
		Client: kc.CoordinationV1(), LockConfig: resourcelock.ResourceLockConfig{Identity: id}}
	log.Info("angband-controller", "repositories", cfg.Repositories, "triggers", len(cfg.Triggers), "pollInterval", cfg.Interval().String(),
		"maxRuns", cfg.MaxRuns, "apiCallsPerHour", apiCalls(cfg), "users", count, "labeller", cfg.Labeller(),
		"allowPersonal", cfg.AllowPersonal)
	leaderelection.RunOrDie(ctx, leaderelection.LeaderElectionConfig{
		Lock: lock, ReleaseOnCancel: true,
		LeaseDuration: 30 * time.Second, RenewDeadline: 20 * time.Second, RetryPeriod: 5 * time.Second,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(ctx context.Context) {
				log.Info("leading: polling", "identity", id)
				t := time.NewTicker(cfg.Interval())
				defer t.Stop()
				for {
					if err := c.Poll(ctx); err != nil && ctx.Err() == nil {
						log.Warn("poll", "err", err)
					}
					select {
					case <-ctx.Done():
						return
					case <-t.C:
					}
				}
			},
			OnStoppedLeading: func() { log.Info("not leading", "identity", id) },
		},
	})
}

// apiCalls is the polling's GitHub calls an hour (one list per repository and trigger), against the installation's
// 5,000: the controller warns past half.
func apiCalls(cfg *controller.Config) int {
	n := int(time.Hour/cfg.Interval()) * len(cfg.Repositories) * len(cfg.Triggers)
	if n > 2500 {
		slog.Warn("polling uses more than half of the installation's API limit (5,000 an hour)", "callsPerHour", n)
	}
	return n
}
