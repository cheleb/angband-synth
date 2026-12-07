package cache

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

// angband-cache's metrics (decision 11), pushed over OTLP like angband-authz's. Attributes are fixed codes only:
// never a host, a path or a key (those are in the logs). In Prometheus, angband.cache.requests becomes
// angband_cache_requests_total, and so on.
const meterName = "github.com/cheleb/angband-synth/internal/cache"

// Stats counts what the cache does, for the admin API's /stats and for the OTLP instruments.
type Stats struct {
	since time.Time

	mu       sync.Mutex
	requests map[string]int64

	upstreamBytes atomic.Int64
	evictions     atomic.Int64

	reqs         metric.Int64Counter     // {result, reason}
	upBytes      metric.Int64Counter     //
	upDuration   metric.Float64Histogram // {result}
	evictCounter metric.Int64Counter
}

// NewStats creates the counters, recording to m (a no-op meter when nil).
func NewStats(m metric.Meter) *Stats {
	if m == nil {
		m = noop.NewMeterProvider().Meter(meterName)
	}
	must := func(err error) {
		if err != nil {
			panic(fmt.Sprintf("metric instrument: %v", err)) // only with an invalid name or unit: a code bug
		}
	}
	s := &Stats{since: time.Now(), requests: map[string]int64{}}
	var err error
	s.reqs, err = m.Int64Counter("angband.cache.requests", metric.WithDescription("Requests answered, by result and refusal reason"))
	must(err)
	s.upBytes, err = m.Int64Counter("angband.cache.upstream.bytes", metric.WithUnit("By"), metric.WithDescription("Bytes downloaded from upstream"))
	must(err)
	s.upDuration, err = m.Float64Histogram("angband.cache.upstream.duration", metric.WithUnit("s"),
		metric.WithDescription("Upstream fetches, by result"),
		metric.WithExplicitBucketBoundaries(0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300))
	must(err)
	s.evictCounter, err = m.Int64Counter("angband.cache.evictions", metric.WithDescription("Entries evicted to stay under maxBytes"))
	must(err)
	// The series alerts watch, created at zero (with push, a counter otherwise appears only at its first increment).
	ctx := context.Background()
	for _, r := range []string{"hit", "miss", "error"} {
		s.reqs.Add(ctx, 0, metric.WithAttributes(attribute.String("result", r), attribute.String("reason", "")))
	}
	s.evictCounter.Add(ctx, 0)
	return s
}

func (s *Stats) request(ctx context.Context, result, reason string) {
	s.mu.Lock()
	s.requests[result]++
	s.mu.Unlock()
	s.reqs.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result), attribute.String("reason", reason)))
}

func (s *Stats) upstream(ctx context.Context, start, end time.Time, n int64, err error) {
	r := "ok"
	if err != nil {
		r = "error"
	}
	s.upstreamBytes.Add(n)
	s.upBytes.Add(ctx, n)
	s.upDuration.Record(ctx, end.Sub(start).Seconds(), metric.WithAttributes(attribute.String("result", r)))
}

func (s *Stats) evicted(n int) {
	s.evictions.Add(int64(n))
	s.evictCounter.Add(context.Background(), int64(n))
}

// Requests returns a copy of the request counts by result.
func (s *Stats) Requests() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int64, len(s.requests))
	for k, v := range s.requests {
		out[k] = v
	}
	return out
}

// registerGauges adds the fill level and the heartbeat (1 while serving: with push, "down" means no series).
func registerGauges(m metric.Meter, store *Store, maxBytes int64) error {
	bytes, err := m.Int64ObservableGauge("angband.cache.bytes", metric.WithUnit("By"), metric.WithDescription("Size of the cache on disk"))
	if err != nil {
		return err
	}
	maxG, err := m.Int64ObservableGauge("angband.cache.max_bytes", metric.WithUnit("By"), metric.WithDescription("maxBytes"))
	if err != nil {
		return err
	}
	entries, err := m.Int64ObservableGauge("angband.cache.entries", metric.WithDescription("Entries in the cache"))
	if err != nil {
		return err
	}
	up, err := m.Int64ObservableGauge("angband.cache.up", metric.WithDescription("1 while this replica serves"))
	if err != nil {
		return err
	}
	_, err = m.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		b, n := store.Usage()
		o.ObserveInt64(bytes, b)
		o.ObserveInt64(maxG, maxBytes)
		o.ObserveInt64(entries, int64(n))
		o.ObserveInt64(up, 1)
		return nil
	}, bytes, maxG, entries, up)
	return err
}

// setupTelemetry installs a periodic OTLP exporter, or returns a no-op meter without an endpoint.
func setupTelemetry(ctx context.Context, endpoint, replica string, log *slog.Logger) (metric.Meter, func(context.Context) error, error) {
	if endpoint == "" {
		log.Info("metrics: no OTLP endpoint, not exported")
		return noop.NewMeterProvider().Meter(meterName), func(context.Context) error { return nil }, nil
	}
	exp, err := otlpmetricgrpc.New(ctx, otlpmetricgrpc.WithEndpoint(endpoint), otlpmetricgrpc.WithInsecure())
	if err != nil {
		return nil, nil, fmt.Errorf("OTLP exporter: %w", err)
	}
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(
		attribute.String("service.name", "angband-cache"), attribute.String("service.instance.id", replica)))
	if err != nil {
		return nil, nil, err
	}
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp, sdkmetric.WithInterval(15*time.Second))))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Warn("metrics export failed", "err", err) }))
	log.Info("metrics: pushing OTLP", "endpoint", endpoint)
	return mp.Meter(meterName), mp.Shutdown, nil
}
