# Phase 4b: observability, part 1 (OTLP logs and Grafana)

**Status: decided (2026-12-03): every proposal accepted.** Part of [`PLAN.md`](../PLAN.md). Optional: no later phase depends on it.

## Goal

Everything Angband says about itself leaves over **OTLP/gRPC**, like the metrics since phase 4, and can be looked at:
- **angband-authz's logs** are exported over OTLP/gRPC to the collector, as typed records (agent, grant, reason, secret name), **and** still written to stdout;
- **the gateway's access logs** too, through Istio's OpenTelemetry access-log provider;
- **Grafana** shows phase 4's metrics on an angband-authz dashboard shipped with the chart.

**Part 2, postponed:** a log store (Loki), traces (Tempo, angband-authz's spans, Istio's tracing). Nothing in part 1 needs redoing for part 2: Loki or Datadog becomes an exporter in the collector, and traces are added next to the logs and metrics in the same telemetry setup.

## What exists today (checked 2026-12-03)

- **angband-authz logs** with Go's `slog`: JSON on stdout, read with `kubectl logs`. Log values never include a secret (the suite checks).
- **Metrics:** the OpenTelemetry SDK v1.47.0 pushes OTLP/gRPC to `metrics.otlpEndpoint`; the collector (chart 0.184.1, collector 0.166.0, in `monitoring`) has a **metrics pipeline only**; its `logs` and `traces` pipelines are off.
- **The OpenTelemetry Go log modules:** the API and SDK are **stable** (`otel/log`, `otel/sdk/log`, v1.47.0); the **gRPC exporter** (`otlploggrpc` v0.23.0) and the **`slog` bridge** (`contrib/bridges/otelslog` v0.21.0) are still **0.x** (their API may change between releases; their output is OTLP, which is stable).
- **The gateway's access logs:** Istio's default text format on stdout (`meshConfig.accessLogFile: /dev/stdout` in `deploy/istio/overlay.yaml`, yours). A line holds the method, path, status, flags (`UAEX`), bytes, upstream and SNI. No header values.
- **Grafana:** off in kube-prometheus-stack (`grafana.enabled: false` in `deploy/monitoring/kube-prometheus-stack.values.yaml`). The chart's Grafana loads dashboards from ConfigMaps labelled `grafana_dashboard` (its sidecar).

## Decisions

| # | Question | Decision |
|---|----------|----------|
| 1 | **stdout too, or OTLP only** | **Decided:** **Both.** Every log record goes to stdout (as today) and to OTLP. stdout covers what OTLP can't: records written before the exporter starts, a panic's stack trace, the collector being down (OTLP holds a small in-memory queue, then drops), and `kubectl logs`, which the tests and you use. |
| 2 | **The 0.x exporter and bridge** | **Decided:** **Use them, pinned** (in `go.mod`, like everything else), behind an interface of our own: if a release changes their API, only `telemetry.go` changes. The alternative is writing records to the stable SDK ourselves (an `slog.Handler` of ~60 lines): no 0.x dependency but our own code to maintain. |
| 3 | **One OTLP endpoint or one per signal** | **Decided:** **One:** the chart's `metrics.otlpEndpoint` becomes `telemetry.otlpEndpoint` (the old key still accepted, with a note), and `telemetry.logs: true` turns log export on. Same collector, same NetworkPolicy rule. A backend that wants signals apart (rare) does it in the collector. |
| 4 | **Where the collector sends logs until there's a store** | **Decided:** **Nowhere durable:** a `logs` pipeline into the `debug` exporter at `basic` verbosity (it counts records in the collector's own log). It proves the path end to end; Loki, Datadog or anything else replaces that exporter later without touching Angband. |
| 5 | **The gateway's access logs** | **Decided:** **Over OTLP too**: Istio's `envoyOtelAls` provider in the mesh settings (`deploy/istio/overlay.yaml`, **yours**: `istioctl install` again) and a `Telemetry` resource in the chart enabling it for the egress gateway. The stdout access log stays. The format is ours to set: the same fields as today, **never request headers**. |
| 6 | **Grafana** | **Decided:** **On in kube-prometheus-stack**, installed by you like the rest of `monitoring`. Its admin password in a Secret the chart generates (never printed: read with `kubectl` into a file, like the store's tokens). Reached with `kubectl port-forward` only (no Ingress). The **dashboard** is a ConfigMap in the Angband chart (`telemetry.grafanaDashboard: true`), in the egress namespace, which Grafana's sidecar is told to search. |
| 7 | **Leak safety** | **Decided:** **A log record sent over OTLP holds exactly what the stdout one holds** (the same `slog` record through both handlers), so the existing leak checks on `kubectl logs` cover its content. New tests: a unit test that the OTLP record's attributes equal the JSON line's; and on OrbStack, the collector's `debug` exporter switched to `detailed` for one run, its output searched by the suite's leak detector. Access logs: the format is fixed in the chart and tested to name no header. |

## What is where

| Piece | Owner | Where it's defined |
|---|---|---|
| Grafana (kube-prometheus-stack), the collector's `logs` pipeline | **you, with `helm upgrade`** | `deploy/monitoring/` values |
| The `envoyOtelAls` extension provider in the mesh settings | **you, `istioctl install`** | `deploy/istio/overlay.yaml` |
| angband-authz's log export, the access-log `Telemetry`, the dashboard ConfigMap | ArgoCD | Angband chart |

## Steps

### 1. angband-authz's logs over OTLP
- `telemetry.go`: a log provider next to the meter provider (same resource: `service.name`, `service.instance.id` = the pod), a batch processor and the gRPC exporter to the same endpoint; flushed on shutdown with the metrics.
- `slog`: a fan-out handler, the JSON handler on stdout and the OTLP bridge. No endpoint: stdout only, as today.
- Unit tests: a record reaches an in-memory exporter with the same attributes as its JSON line; the level and time are kept; with no endpoint nothing is set up; a collector that's down never blocks or fails a check (logging can't slow decisions).
- Chart: `telemetry.otlpEndpoint`, `telemetry.logs` (the old `metrics.otlpEndpoint` still read).
- **Check, on OrbStack:** the collector's `debug` exporter counts angband-authz's records; with the collector stopped, angband-authz keeps serving and `kubectl logs` shows everything.

### 2. The gateway's access logs over OTLP
- `deploy/istio/overlay.yaml`: an `envoyOtelAls` provider pointing at the collector (you reinstall).
- Chart: a `Telemetry` resource for the egress gateway enabling it, with our format (the fields of today's line, no headers).
- **Check:** records arrive in the collector with the same fields as the stdout line; a request carrying a placeholder and a real token leaves no trace of either in them.

### 3. Grafana and the dashboard
- `kube-prometheus-stack.values.yaml`: `grafana.enabled: true`, its sidecar searching `monitoring` and the egress namespace, the Prometheus datasource, no Ingress, no anonymous access; README: how to log in.
- The dashboard (JSON in the chart): decisions by reason, deny ratio, leaks, mints and their latency by source, cache hit ratio, grants by state, replicas up and draining. Built and exported from Grafana itself, then trimmed.
- **Check:** with the suite running, every panel moves; `check-prereqs` checks Grafana when it's on.

### 4. Leak run and docs
- One OrbStack suite run with the collector's `debug` exporter at `detailed`, its output through the leak detector: zero hits.
- Docs: `03-angband-authz.md` (logs over OTLP), `09-operations.md` (Grafana, where logs go), `deploy/monitoring/README.md` (the logs pipeline, Grafana, another backend for logs); lessons in `docs/learnings.md`.

## Done when

- [ ] angband-authz's logs and the gateway's access logs arrive in the collector over OTLP/gRPC, and are still on stdout.
- [ ] Without a collector, nothing changes for angband-authz's decisions or for `kubectl logs`.
- [ ] No secret in any exported log record (the leak run), no header in the access-log format.
- [ ] Grafana shows the angband-authz dashboard, every panel moving during the suite.
- [ ] OrbStack suite unchanged (108/108); kind not rerun (nothing installs differently, apart from your `helm upgrade` and `istioctl install`).

## Not in phase 4b (part 2, if ever)

- **A log store** (Loki) and **traces** (Tempo; angband-authz's spans for the check and the mint; Istio's tracing). They wait on the open questions in `PLAN.md`: storage and retention, the weight on a laptop, whether traces are worth it, and leak checks on stored data.
- Alerts on logs (the metrics' alerts already cover leaks and failures).
- An Ingress or SSO for Grafana.

## Risks

| Risk | Mitigation |
|---|---|
| The 0.x exporter or bridge changes its API | Pinned versions; wrapped in `telemetry.go` (decision 2); the fallback is our own handler on the stable SDK |
| Log export slows checks | Batching, a bounded queue that drops rather than blocks; a unit test with a stalled collector |
| A secret reaches the exported logs | The same record as stdout (already leak-checked); the detailed leak run; a fixed access-log format with no headers |
| Grafana's admin password leaks | Generated by the chart, read only into a mode-600 file, never printed; no Ingress |
