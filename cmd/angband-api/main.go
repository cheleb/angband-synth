// angband-api is the HTTP API in front of the factory (api/openapi.yaml, plans/phase-8-api-and-web.md): GitHub login,
// its own tokens, and every call made in Kubernetes as the caller (impersonation).
//
// Configuration, by environment: ANGBAND_API_CONFIG (the configuration file, default /etc/angband-api/config.yaml),
// ANGBAND_API_KEY (the Ed25519 signing key, PEM PKCS #8, default /etc/angband-api/key/tls.key), ANGBAND_LISTEN
// (default :8080), ANGBAND_EGRESS (host:port of the egress gateway's pass-through listener: GitHub is reached through
// it; "" = directly, for development) and ANGBAND_EXTRA_ROOTS (TEST ONLY: CAs to trust besides the system's, the
// fake GitHub's). ANGBAND_STORE_ADDR (the secret store, where the users' personal secrets go; "" = none), with
// ANGBAND_STORE_ROLE, ANGBAND_STORE_PATH (where the users' values are, <env>/users), ANGBAND_STORE_MOUNT (its KV engine, default angband), ANGBAND_STORE_AUDIENCE (default openbao),
// ANGBAND_STORE_CA and ANGBAND_STORE_TOKEN (files: its CA, our ServiceAccount token for it). ANGBAND_STORE_ENV (the
// environment's name: organizations may be onboarded, their App keys imported into the Transit engine
// ANGBAND_STORE_TRANSIT, default transit, as github-app-<env>_<owner>), with ANGBAND_HOMEPAGE (their App's homepage). ANGBAND_WEB_CALLBACK (where GitHub sends browsers back
// after a login; "" = none logs in with one), with ANGBAND_WEB_SECRET_PATH (the OAuth app's client secret, in the store's KV
// engine). ANGBAND_GITHUB_TOKEN (the
// placeholder of the App's read-only token; "" = no repository is declared through the API), with ANGBAND_GATEWAY
// (host:port of the gateway's listener for agents), ANGBAND_CA (Angband's CA, a file) and ANGBAND_TRIGGER_PROFILES (the
// profiles triggers may use, comma-separated). In a cluster it uses its ServiceAccount; outside one (development), the kubeconfig.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/cheleb/angband-synth/internal/api"
	"github.com/cheleb/angband-synth/internal/egress"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// version is set at build time (-ldflags "-X main.version=…").
var version = "dev"

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("angband-api", "err", err)
		os.Exit(1)
	}
}

func kubeConfig() (*rest.Config, error) {
	if cfg, err := rest.InClusterConfig(); err == nil {
		return cfg, nil
	}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), nil).ClientConfig()
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	conf, err := api.LoadConfigFile(env("ANGBAND_API_CONFIG", "/etc/angband-api/config.yaml"), log)
	if err != nil {
		return err
	}
	go conf.Watch(ctx, 10*time.Second)
	key, err := api.LoadKey(env("ANGBAND_API_KEY", "/etc/angband-api/key/tls.key"))
	if err != nil {
		return err
	}
	kcfg, err := kubeConfig()
	if err != nil {
		return err
	}
	own, err := kubernetes.NewForConfig(kcfg)
	if err != nil {
		return err
	}
	dyn, err := dynamic.NewForConfig(kcfg)
	if err != nil {
		return err
	}
	users, err := userdir.Watch(ctx, dyn, log)
	if err != nil {
		return err
	}
	base, err := egress.Transport(os.Getenv("ANGBAND_EXTRA_ROOTS"))
	if err != nil {
		return err
	}
	via := os.Getenv("ANGBAND_EGRESS")
	gh := &api.GitHubLogin{HTTP: egress.Client(via, base, 15*time.Second)}
	s := &api.Server{Config: conf, Users: users, Tokens: api.NewTokens(key), GitHub: gh, Version: version, Log: log,
		Kube: kcfg, Own: own, OwnDyn: dyn}
	if addr := os.Getenv("ANGBAND_STORE_ADDR"); addr != "" {
		if s.SecretsPath = os.Getenv("ANGBAND_STORE_PATH"); s.SecretsPath == "" {
			return errors.New("ANGBAND_STORE_PATH is required with ANGBAND_STORE_ADDR")
		}
		sc := api.StoreConfig{Addr: addr, Mount: env("ANGBAND_STORE_MOUNT", "angband"),
			Role: os.Getenv("ANGBAND_STORE_ROLE"), Audience: env("ANGBAND_STORE_AUDIENCE", "openbao"),
			CAFile: env("ANGBAND_STORE_CA", "/var/run/angband/store/ca.crt"), TokenFile: env("ANGBAND_STORE_TOKEN", "/var/run/angband/store/token")}
		s.Secrets = api.NewSecretStore(sc)
		// Onboarding organizations (step 14e): their App keys go into Transit, github-app-<env>_<owner>.
		if e := os.Getenv("ANGBAND_STORE_ENV"); e != "" {
			home := os.Getenv("ANGBAND_HOMEPAGE")
			if !strings.HasPrefix(home, "https://") {
				return errors.New("ANGBAND_HOMEPAGE (https://…, the App's homepage) is required with ANGBAND_STORE_ENV")
			}
			s.Onboarding = &api.Onboarding{KeyPrefix: "github-app-" + e + "_", Homepage: home,
				Keys: api.NewKeyImporter(sc, env("ANGBAND_STORE_TRANSIT", "transit"))}
		}
	}
	// Logging in with a browser (decision 27). The app's client secret is read when it's needed: a new one needs no restart.
	s.AgentsNamespace = os.Getenv("ANGBAND_AGENTS_NAMESPACE")
	if ns, name, ok := strings.Cut(os.Getenv("ANGBAND_CATALOG"), "/"); ok {
		s.Catalog = &api.Catalog{Namespace: ns, Name: name}
	}
	if cb := os.Getenv("ANGBAND_WEB_CALLBACK"); cb != "" {
		path := os.Getenv("ANGBAND_WEB_SECRET_PATH")
		if s.Secrets == nil || path == "" {
			return errors.New("ANGBAND_WEB_CALLBACK needs the store (ANGBAND_STORE_ADDR) and ANGBAND_WEB_SECRET_PATH")
		}
		if s.Web, err = api.NewWebLogin(cb, func(ctx context.Context) (string, error) { return s.Secrets.GetKV(ctx, path) }); err != nil {
			return err
		}
	}
	// Declaring repositories (decision 23): GitHub is asked as an agent would, through the gateway's other listener.
	if tok := os.Getenv("ANGBAND_GITHUB_TOKEN"); tok != "" {
		s.Repositories = &api.Repositories{Profiles: strings.Split(os.Getenv("ANGBAND_TRIGGER_PROFILES"), ","),
			GitHub: api.GatewayGitHub{URL: conf.Get().GitHub.APIURL, Token: tok, Gateway: os.Getenv("ANGBAND_GATEWAY"), CAFile: env("ANGBAND_CA", "/etc/angband/ca.crt")}}
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/", s.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	srv := &http.Server{Addr: env("ANGBAND_LISTEN", ":8080"), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Info("listening", "addr", srv.Addr, "version", version, "users", len(users.All()), "egress", via,
		"extraRoots", os.Getenv("ANGBAND_EXTRA_ROOTS") != "")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
