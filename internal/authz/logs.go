package authz

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
)

// LogHandler writes every record to stdout (JSON, as always) and, once log export is on, also over OTLP. stdout
// stays the record of last resort: what is logged before export starts, a crash, a collector that's down.
//
// Both sides get the same slog record, so an exported record holds exactly what the stdout line holds (the leak
// checks on `kubectl logs` cover both).
type LogHandler struct {
	stdout slog.Handler
	otlp   *atomic.Pointer[slog.Handler] // nil until SetupLogExport
	ops    []func(slog.Handler) slog.Handler
}

// NewLogHandler wraps the stdout handler; export is switched on later by SetupLogExport.
func NewLogHandler(stdout slog.Handler) *LogHandler {
	return &LogHandler{stdout: stdout, otlp: &atomic.Pointer[slog.Handler]{}}
}

// Stdout is a logger that never exports: for the exporter's own errors (exporting them would loop).
func (h *LogHandler) Stdout() *slog.Logger { return slog.New(h.stdout) }

func (h *LogHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.stdout.Enabled(ctx, l) }

func (h *LogHandler) Handle(ctx context.Context, r slog.Record) error {
	err := h.stdout.Handle(ctx, r.Clone())
	if p := h.otlp.Load(); p != nil {
		o := *p
		for _, op := range h.ops { // the logger's attributes and groups, applied to the exporting side too
			o = op(o)
		}
		_ = o.Handle(ctx, r) // never fails a log call: the batch processor queues or drops
	}
	return err
}

func (h *LogHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return h.with(h.stdout.WithAttrs(as), func(o slog.Handler) slog.Handler { return o.WithAttrs(as) })
}

func (h *LogHandler) WithGroup(name string) slog.Handler {
	return h.with(h.stdout.WithGroup(name), func(o slog.Handler) slog.Handler { return o.WithGroup(name) })
}

func (h *LogHandler) with(stdout slog.Handler, op func(slog.Handler) slog.Handler) *LogHandler {
	return &LogHandler{stdout: stdout, otlp: h.otlp, ops: append(append([]func(slog.Handler) slog.Handler{}, h.ops...), op)}
}

// export points the handler (and every logger derived from it) at an exporting handler; nil stops exporting.
func (h *LogHandler) export(o slog.Handler) {
	if o == nil {
		h.otlp.Store(nil)
		return
	}
	h.otlp.Store(&o)
}

// LogExportConfig: where and as whom angband-authz's logs are exported.
type LogExportConfig struct {
	Endpoint string // OTLP/gRPC host:port, the same collector as the metrics
	Replica  string // service.instance.id
	Handler  *LogHandler
}

// SetupLogExport exports logs over OTLP/gRPC, batched: a slow or absent collector never blocks a log call (the
// queue is bounded, and full means dropped). It returns a shutdown that flushes. No endpoint or no handler:
// nothing is exported and shutdown does nothing.
func SetupLogExport(ctx context.Context, c LogExportConfig) (shutdown func(context.Context) error, err error) {
	if c.Endpoint == "" || c.Handler == nil {
		return func(context.Context) error { return nil }, nil
	}
	exp, err := otlploggrpc.New(ctx, otlploggrpc.WithEndpoint(c.Endpoint), otlploggrpc.WithInsecure())
	if err != nil {
		return nil, fmt.Errorf("OTLP log exporter: %w", err)
	}
	return startLogExport(c, exp)
}

// startLogExport wires an exporter in (tests pass an in-memory one).
func startLogExport(c LogExportConfig, exp sdklog.Exporter) (func(context.Context) error, error) {
	res, err := telemetryResource(c.Replica)
	if err != nil {
		return nil, err
	}
	lp := sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)))
	c.Handler.export(otelslog.NewHandler(meterName, otelslog.WithLoggerProvider(lp)))
	c.Handler.Stdout().Info("logs: exporting OTLP", "endpoint", c.Endpoint)
	return func(ctx context.Context) error {
		c.Handler.export(nil)
		return lp.Shutdown(ctx)
	}, nil
}

// telemetryResource identifies this replica in every signal.
func telemetryResource(replica string) (*resource.Resource, error) {
	return resource.Merge(resource.Default(), resource.NewSchemaless(
		serviceName, serviceInstance(replica),
	))
}
