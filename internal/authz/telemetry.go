package authz

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

// angband-authz's metrics, emitted with OpenTelemetry and pushed over OTLP (deploy/monitoring/README.md). Until
// SetupTelemetry installs a provider, the instruments are no-ops.
//
// Attributes are fixed codes and catalog names only: never a value, a placeholder, a token, a host or an agent.
// In Prometheus (OTLP translation), angband.authz.decisions becomes angband_authz_decisions_total, and so on.
const meterName = "github.com/cheleb/angband-synth/internal/authz"

type instruments struct {
	decisions     metric.Int64Counter     // {decision, reason}
	leaks         metric.Int64Counter     // {secret, reason}
	mints         metric.Int64Counter     // {source, result}
	mintDuration  metric.Float64Histogram // {source, result}
	tokenCache    metric.Int64Counter     // {source, result}
	valuesReloads metric.Int64Counter
	catalogLoads  metric.Int64Counter // {result}
}

var current atomic.Pointer[instruments]

func init() { current.Store(newInstruments(noop.NewMeterProvider().Meter(meterName))) }

// inst returns the instruments in use (swapped by SetupTelemetry, and by tests).
func inst() *instruments { return current.Load() }

func newInstruments(m metric.Meter) *instruments {
	must := func(err error) {
		if err != nil {
			panic(fmt.Sprintf("metric instrument: %v", err)) // only with an invalid name or unit: a code bug
		}
	}
	var i instruments
	var err error
	i.decisions, err = m.Int64Counter("angband.authz.decisions", metric.WithDescription("Checks answered, by decision and deny reason"))
	must(err)
	i.leaks, err = m.Int64Counter("angband.authz.leaks", metric.WithDescription("Placeholders sent where they may not go (denied), by secret"))
	must(err)
	i.mints, err = m.Int64Counter("angband.authz.mints", metric.WithDescription("Short-lived tokens minted, by source type and result"))
	must(err)
	i.mintDuration, err = m.Float64Histogram("angband.authz.mint.duration", metric.WithUnit("s"),
		metric.WithDescription("Time to mint a token, by source type and result"),
		metric.WithExplicitBucketBoundaries(0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 15))
	must(err)
	i.tokenCache, err = m.Int64Counter("angband.authz.token_cache", metric.WithDescription("Token lookups: a cached token (hit) or a mint (miss)"))
	must(err)
	i.valuesReloads, err = m.Int64Counter("angband.authz.values.reloads", metric.WithDescription("Reloads after the real values changed"))
	must(err)
	i.catalogLoads, err = m.Int64Counter("angband.authz.catalog.loads", metric.WithDescription("Secret catalog loads, by result"))
	must(err)
	return &i
}

func recordDecision(ctx context.Context, d Decision) {
	decision, reason := "allow", ""
	if !d.Allow {
		decision, reason = "deny", d.Code
	}
	inst().decisions.Add(ctx, 1, metric.WithAttributes(attribute.String("decision", decision), attribute.String("reason", reason)))
	if d.Leak {
		secret := d.Secret
		if secret == "" {
			secret = "unknown" // a placeholder not in the catalog
		}
		inst().leaks.Add(ctx, 1, metric.WithAttributes(attribute.String("secret", secret), attribute.String("reason", d.Code)))
	}
}

func recordMint(ctx context.Context, source string, took time.Duration, err error) {
	attrs := metric.WithAttributes(attribute.String("source", source), attribute.String("result", result(err)))
	inst().mints.Add(ctx, 1, attrs)
	inst().mintDuration.Record(ctx, took.Seconds(), attrs)
}

func recordTokenCache(ctx context.Context, source string, hit bool) {
	r := "miss"
	if hit {
		r = "hit"
	}
	inst().tokenCache.Add(ctx, 1, metric.WithAttributes(attribute.String("source", source), attribute.String("result", r)))
}

// leakCodes are the deny codes that are leaks of a known secret.
var leakCodes = []string{DenySecretNotGranted, DenySecretWrongHost, DenySecretWrongHeader}

// initSeries creates, at zero, the series the alerts watch: every leak of every catalog secret, and the mints of
// every minting source type. With push, a counter's series otherwise appears only at its first increment, already
// at 1, and `increase()` (Prometheus) reads that first leak or failure as no increase at all.
func initSeries(p *Policy) {
	if p == nil {
		return
	}
	ctx, i := context.Background(), inst()
	i.leaks.Add(ctx, 0, metric.WithAttributes(attribute.String("secret", "unknown"), attribute.String("reason", DenyUnknownPlaceholder)))
	kinds := map[string]bool{}
	for _, s := range p.Secrets {
		for _, code := range leakCodes {
			i.leaks.Add(ctx, 0, metric.WithAttributes(attribute.String("secret", s.Name), attribute.String("reason", code)))
		}
		if s.Kind != "" && s.Kind != "file" {
			kinds[s.Kind] = true
		}
	}
	for k := range kinds {
		for _, r := range []string{"ok", "error"} {
			i.mints.Add(ctx, 0, metric.WithAttributes(attribute.String("source", k), attribute.String("result", r)))
		}
	}
	i.decisions.Add(ctx, 0, metric.WithAttributes(attribute.String("decision", "allow"), attribute.String("reason", "")))
}

func recordCatalogLoad(err error) {
	inst().catalogLoads.Add(context.Background(), 1, metric.WithAttributes(attribute.String("result", result(err))))
}

func recordValuesReload() { inst().valuesReloads.Add(context.Background(), 1) }

func result(err error) string {
	if err != nil {
		return "error"
	}
	return "ok"
}

// GrantCounts is what the grants gauge reports: how many AgentGrants are in each state.
type GrantCounts struct{ Accepted, Rejected, Expired int }

// registerGauges adds the observed instruments: grants by state, and the heartbeat (1 while this replica serves:
// with push, "down" means this series stopped arriving).
func registerGauges(m metric.Meter, grants func() GrantCounts, serving func() bool) error {
	g, err := m.Int64ObservableGauge("angband.authz.grants", metric.WithDescription("AgentGrants by state"))
	if err != nil {
		return err
	}
	up, err := m.Int64ObservableGauge("angband.authz.up", metric.WithDescription("1 while this replica serves checks"))
	if err != nil {
		return err
	}
	_, err = m.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		c := grants()
		o.ObserveInt64(g, int64(c.Accepted), metric.WithAttributes(attribute.String("state", "accepted")))
		o.ObserveInt64(g, int64(c.Rejected), metric.WithAttributes(attribute.String("state", "rejected")))
		o.ObserveInt64(g, int64(c.Expired), metric.WithAttributes(attribute.String("state", "expired")))
		v := int64(0)
		if serving() {
			v = 1
		}
		o.ObserveInt64(up, v)
		return nil
	}, g, up)
	return err
}

// countGrants classifies the grants: rejected (not acceptable for the catalog), else expired, else accepted.
func countGrants(p *Policy, grants []*AgentGrant, now time.Time) GrantCounts {
	var c GrantCounts
	for _, gr := range grants {
		switch ok, _, _ := CheckGrant(p, gr); {
		case !ok:
			c.Rejected++
		case gr.Spec.ExpiresAt != nil && !now.Before(*gr.Spec.ExpiresAt):
			c.Expired++
		default:
			c.Accepted++
		}
	}
	return c
}

// TelemetryConfig says where metrics go. No endpoint: no exporter, the instruments record nothing.
type TelemetryConfig struct {
	Endpoint string        // OTLP/gRPC host:port, e.g. otel-collector-opentelemetry-collector.monitoring.svc:4317
	Interval time.Duration // push period (0 = 15 s)
	Replica  string        // this replica's pod name (service.instance.id)
	Log      *slog.Logger
}

// SetupTelemetry installs a MeterProvider with a periodic OTLP exporter and returns its meter (for the observed
// gauges). Export failures are logged and never affect checks. shutdown flushes and stops it.
func SetupTelemetry(ctx context.Context, c TelemetryConfig) (m metric.Meter, shutdown func(context.Context) error, err error) {
	if c.Endpoint == "" {
		c.Log.Info("metrics: no OTLP endpoint, not exported")
		return noop.NewMeterProvider().Meter(meterName), func(context.Context) error { return nil }, nil
	}
	interval := c.Interval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	// Plain gRPC inside the cluster, to the collector (the NetworkPolicies limit who talks to whom).
	exp, err := otlpmetricgrpc.New(ctx, otlpmetricgrpc.WithEndpoint(c.Endpoint), otlpmetricgrpc.WithInsecure())
	if err != nil {
		return nil, nil, fmt.Errorf("OTLP exporter: %w", err)
	}
	res, err := telemetryResource(c.Replica)
	if err != nil {
		return nil, nil, err
	}
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp, sdkmetric.WithInterval(interval))))
	m = mp.Meter(meterName)
	current.Store(newInstruments(m))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { c.Log.Warn("metrics export failed", "err", err) }))
	c.Log.Info("metrics: pushing OTLP", "endpoint", c.Endpoint, "interval", interval.String())
	return m, mp.Shutdown, nil
}

var serviceName = attribute.String("service.name", "angband-authz")

func serviceInstance(replica string) attribute.KeyValue {
	return attribute.String("service.instance.id", replica)
}
