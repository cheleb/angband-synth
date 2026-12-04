# Istio: a prerequisite

Angband needs Istio, but doesn't install it. Istio is cluster infrastructure, which other workloads may share and a provider or another team may manage. Install and upgrade it with `istioctl`. ArgoCD deploys only Angband: its egress gateway, routes, angband-authz, policies and CRD.

**Tested with Istio 1.32.0.**

## What Angband needs from Istio

| Need | Why |
|------|-----|
| istiod running | Angband's egress gateway is a plain Deployment using **gateway injection** (`inject.istio.io/templates: gateway`). istiod injects the proxy at the installed version. |
| The mesh setting `accessLogFile` | The gateway's access log carries the ext_authz decision of every request. |
| The `extensionProviders` entry `angband-authz` (`envoyExtAuthzGrpc`, `angband-authz.<egress namespace>.svc.cluster.local:9000`) | The chart's `AuthorizationPolicy` (`action: CUSTOM`) refers to it. **Without it, every request through the gateway is denied.** That's safe, but confusing. |
| The `extensionProviders` entry `angband-access-log-otlp` (`envoyOtelAls`, the collector of [`deploy/monitoring/`](../monitoring/README.md)) | Optional: the gateway's access logs over OTLP, enabled by the chart's `Telemetry` when `telemetry.accessLogProvider` names it. Its format is fixed here and names no request header beyond the method, the path **without its query string** and the host (the chart's test checks it). Without the entry, set `telemetry.accessLogProvider: ""`. |

`overlay.yaml` sets all of this. Check any cluster with:

```sh
scripts/check-istio.sh --egress-namespace <egress namespace>    # e.g. angband-spike-egress on OrbStack
```

## Install or upgrade

```sh
istioctl install --dry-run -f deploy/istio/overlay.yaml   # review first
istioctl install -f deploy/istio/overlay.yaml
scripts/check-istio.sh --egress-namespace <egress namespace>
```

- **The egress namespace in `overlay.yaml` must match the chart's `egress.namespace`.** The check compares them.
- **The `minimal` profile** installs istiod only. The `default` profile also adds `istio-ingressgateway`, which Angband doesn't use.
- **Upgrades:** follow Istio's own guide (`istioctl x precheck`, then a revision-based canary or an in-place upgrade). The gateway follows istiod: restart it (`kubectl rollout restart deploy/angband-egress-gateway -n <egress namespace>`) to pick up the new proxy.

## Not ArgoCD, for now

As of 2026-12-01, there's no packaged way for ArgoCD to install Istio 1.32:
- the official Helm charts stop at 1.30.8;
- there's no 1.32 chart in the OCI registry;
- Sail Operator supports up to 1.31.4.

Managing Istio with ArgoCD can come later, as separate platform work, with no change to Angband.
