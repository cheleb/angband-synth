// Command angband-cache is the shared artifact cache behind the egress gateway: a generic HTTP caching reverse proxy
// for public repositories (Maven Central first), with an admin API to browse and wipe it
// (plans/phase-7f-artifact-cache.md).
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/cheleb/angband-synth/internal/cache"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	err := cache.Run(ctx, cache.Options{
		ConfigFile:     env("ANGBAND_CACHE_CONFIG", "/etc/angband-cache/config.json"),
		Dir:            env("ANGBAND_CACHE_DIR", "/var/cache/angband"),
		Listen:         env("ANGBAND_LISTEN", ":8080"),
		AdminListen:    env("ANGBAND_ADMIN_LISTEN", ":8081"),
		Egress:         os.Getenv("ANGBAND_EGRESS"),
		ExtraRootsFile: os.Getenv("ANGBAND_EXTRA_ROOTS"),
		OTLPEndpoint:   os.Getenv("ANGBAND_OTLP_ENDPOINT"),
		PodName:        os.Getenv("POD_NAME"),
		Log:            log,
	})
	if err != nil {
		log.Error("angband-cache", "err", err)
		os.Exit(1)
	}
}
