// Command angband-authz is the Envoy ext_authz service: it identifies the calling agent, checks its AgentGrant,
// and swaps placeholders for real credentials in allowed headers.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/cheleb/angband-synth/internal/authz"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	logs := authz.NewLogHandler(slog.NewJSONHandler(os.Stdout, nil)) // stdout, and OTLP once Run turns it on
	log := slog.New(logs)
	fatal := func(msg string, err error) { log.Error(msg, "err", err); os.Exit(1) }

	c := authz.Config{
		SecretsDir:             env("ANGBAND_SECRETS_DIR", "/var/run/angband/secrets"),
		PersonalNamespace:      os.Getenv("ANGBAND_PERSONAL_NAMESPACE"), // "": no personal secrets
		AgentNamespaceSelector: env("ANGBAND_AGENT_NAMESPACE_SELECTOR", authz.DefaultAgentNamespaceSelector),
		GrantsNamespace:        env("ANGBAND_GRANTS_NAMESPACE", "angband-egress"),
		GrantsConfigMap:        env("ANGBAND_GRANTS_CONFIGMAP", "angband-grants"),
		SelfServiceAccount:     env("ANGBAND_SELF_SERVICE_ACCOUNT", "angband-authz"),
		TokenEgress:            os.Getenv("ANGBAND_TOKEN_EGRESS"),
		ExtraTokenHosts:        strings.Fields(strings.ReplaceAll(os.Getenv("ANGBAND_EXTRA_TOKEN_HOSTS"), ",", " ")),
		ListenAddr:             env("ANGBAND_LISTEN", ":9000"),
		PodName:                os.Getenv("POD_NAME"),
		OTLPEndpoint:           os.Getenv("ANGBAND_OTLP_ENDPOINT"),
		ExtraRootsFile:         os.Getenv("ANGBAND_EXTRA_ROOTS"),
		OTLPLogs:               os.Getenv("ANGBAND_OTLP_LOGS") == "true",
		LogHandler:             logs,
		StoreAddr:              os.Getenv("ANGBAND_STORE_ADDR"),
		StoreCAFile:            env("ANGBAND_STORE_CA", "/var/run/angband/store-ca/ca.crt"),
		StoreRole:              os.Getenv("ANGBAND_STORE_ROLE"),
		StoreAudience:          os.Getenv("ANGBAND_STORE_AUDIENCE"),
		TransitMount:           os.Getenv("ANGBAND_TRANSIT_MOUNT"),
		Log:                    log,
	}
	if v := os.Getenv("ANGBAND_DRAIN"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			fatal("ANGBAND_DRAIN", err)
		}
		c.Drain = d
	}
	// Cap on how long minted tokens are cached (tests force refreshes with it). ANGBAND_WIF_MAX_CACHE is the older name.
	for _, name := range []string{"ANGBAND_MAX_TOKEN_CACHE", "ANGBAND_WIF_MAX_CACHE"} {
		if v := os.Getenv(name); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				fatal(name, err)
			}
			c.MaxTokenCache = d
			break
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := authz.Run(ctx, c); err != nil {
		fatal("angband-authz", err)
	}
}
