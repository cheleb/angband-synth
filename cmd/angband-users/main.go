// angband-users (plans/phase-8-api-and-web.md, step 5a) renders each active User into its namespace and what follows
// from it (internal/users). It runs in the egress namespace, never in an agents' one; its rights are a ClusterRole
// with bind on the users' ClusterRoles by name, held to the users' namespaces by an admission policy.
package main

import (
	"log/slog"
	"os"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/go-logr/logr"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/users"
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
	ctrl.SetLogger(logr.FromSlogHandler(log.Handler()))

	data, err := os.ReadFile(env("ANGBAND_USERS_CONFIG", "/etc/angband-users/config.yaml"))
	if err != nil {
		fatal("config", err)
	}
	cfg, err := users.ParseConfig(data)
	if err != nil {
		fatal("config", err)
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			fatal("scheme", err)
		}
	}
	rc, err := ctrl.GetConfig()
	if err != nil {
		fatal("kubernetes", err)
	}
	// The cache holds what it renders (its label) everywhere, and the shared namespace's objects it copies: not every
	// ConfigMap of the cluster.
	mine := cache.ByObject{Namespaces: map[string]cache.Config{
		cfg.SharedNamespace: {},
		cache.AllNamespaces: {LabelSelector: users.Selector()},
	}}
	byObject := map[client.Object]cache.ByObject{
		&corev1.ConfigMap{}:           mine,
		&networkingv1.NetworkPolicy{}: mine,
		&rbacv1.RoleBinding{}:         {Label: users.Selector()},
	}
	if cfg.API != nil {
		// One ClusterRole, by name: all its ClusterRole lets it read.
		byObject[&rbacv1.ClusterRole{}] = cache.ByObject{Field: fields.OneTermEqualSelector("metadata.name", cfg.API.ClusterRole)}
	}
	if cfg.Personal != nil {
		// The personal ExternalSecrets are in their own namespace only, where its Role lets it read them.
		es := &unstructured.Unstructured{}
		es.SetGroupVersionKind(users.GVKExternalSecret)
		byObject[es] = cache.ByObject{Namespaces: map[string]cache.Config{cfg.Personal.Namespace: {}}}
	}
	mgr, err := ctrl.NewManager(rc, ctrl.Options{
		Scheme:                  scheme,
		Metrics:                 metricsserver.Options{BindAddress: "0"},
		LeaderElection:          true,
		LeaderElectionID:        users.Manager,
		LeaderElectionNamespace: env("ANGBAND_USERS_NAMESPACE", "angband-egress"),
		Cache:                   cache.Options{ByObject: byObject},
	})
	if err != nil {
		fatal("manager", err)
	}
	if err := (&users.Reconciler{Client: mgr.GetClient(), Config: cfg}).SetupWithManager(mgr); err != nil {
		fatal("reconciler", err)
	}
	log.Info("angband-users", "shared", cfg.SharedNamespace, "egress", cfg.EgressNamespace, "personal", cfg.Personal != nil, "api", cfg.API != nil, "controller", cfg.Controller != nil)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		fatal("manager", err)
	}
}
