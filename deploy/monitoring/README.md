# Monitoring: a prerequisite

angband-authz emits its metrics with **OpenTelemetry**: it pushes OTLP to a collector and doesn't know what's behind it. The backend that stores the metrics and evaluates the alerts is chosen per cluster:

```
angband-authz ──OTLP──▶ OpenTelemetry Collector ──▶ the backend
 (egress namespace)        (namespace monitoring)     included: Prometheus + Alertmanager (kube-prometheus-stack)
                                                      or: Datadog, a cloud provider, any OTLP backend
```

- **Included:** the collector forwards to Prometheus, which evaluates the Angband alerts (a `PrometheusRule` shipped by the Angband chart) and sends them to Alertmanager.
- **Replaceable:** only the collector's exporter changes (or angband-authz's OTLP endpoint, which is a chart value). angband-authz and its metrics stay the same. See [Another backend](#another-backend).

Both are cluster infrastructure, installed with `helm` once per cluster, like cert-manager and the secret store, and not part of ArgoCD's sync.

**Tested with:**
- kube-prometheus-stack 94.4.1: Prometheus Operator v0.95.2, Prometheus v3.16.0, Alertmanager v0.35.1;
- opentelemetry-collector chart 0.184.1: the collector 0.166.0, the upstream `k8s` distribution.

## What gets installed

In the namespace `monitoring`:

| Component | From | Why |
|---|---|---|
| The OpenTelemetry Collector (one replica) | [`opentelemetry-collector.values.yaml`](opentelemetry-collector.values.yaml) | receives OTLP from angband-authz (metrics, logs) and from the egress gateway (access logs); forwards the metrics to Prometheus and, until a log store exists, only counts the log records (the `debug/logs` exporter at `basic`). The one place that knows the backend |
| Prometheus (one replica, 2 days of data, no volume) | [`kube-prometheus-stack.values.yaml`](kube-prometheus-stack.values.yaml) | stores the metrics (through its OTLP receiver) and evaluates the alerts |
| Alertmanager (one replica) | same | receives the alerts. No receiver is configured: alerts are visible in its UI, nobody is paged |
| The Prometheus Operator, and its CRDs (`PrometheusRule`, `Prometheus`, …) | same | loads the Angband chart's `PrometheusRule` into Prometheus. The CRDs are cluster-wide and kept if the chart is uninstalled |
| Grafana (one replica, no volume) | same | shows the angband-authz dashboard, which the Angband chart ships as a ConfigMap (`telemetry.grafanaDashboard`); Prometheus is its datasource |

Left out: Kubernetes' own dashboards, node-exporter, kube-state-metrics, the monitoring of Kubernetes itself and the chart's default rules. Angband's alerts use none of them.

**Who can reach what:**
- the collector accepts OTLP (4317 gRPC, 4318 HTTP) only from namespaces labelled `angband.io/egress: "true"` (the Angband chart labels the egress namespace): angband-authz and the egress gateway;
- Prometheus accepts connections only from the collector and Grafana. You reach the UIs through `kubectl port-forward`, which a NetworkPolicy doesn't block;
- Grafana has no Ingress, no anonymous access and no sign-up: one admin account, whose password the Grafana chart generates (40 random characters, in the Secret `kube-prometheus-stack-grafana`, kept across upgrades).

**Scoped to Angband:**
- the operator watches only `monitoring` and the egress namespace (`--namespaces`);
- Prometheus loads only the rules labelled `angband.io/monitoring: "true"`, and only in namespaces labelled `angband.io/egress: "true"`.

**What they can read:**
- the collector: nothing in the Kubernetes API (no ClusterRole);
- Prometheus: pods, Services and endpoints in every namespace (read-only, for discovery; unused here since nothing is scraped), never Secrets. No long-lived token Secret is created for it;
- the operator: the chart's ClusterRole lets it manage Secrets and ConfigMaps cluster-wide (it writes Prometheus's configuration into Secrets), but it only watches the two namespaces above. Restricting the ClusterRole itself would mean maintaining our own RBAC; not done.

The operator's admission webhook gets its certificate from cert-manager (installed in phase 2), not from a patch Job.

## Install

From the repo root, with your **admin** kubeconfig. cert-manager must already be installed ([`deploy/cert-manager/README.md`](../cert-manager/README.md)), and the Angband chart synced: it creates and labels the egress namespace. The same commands work on OrbStack and kind.

**0. Check the context**

```sh
kubectl config current-context        # orbstack, or kind-<name>: the cluster you mean
kubectl get ns angband-spike-egress --show-labels | grep -c 'angband.io/egress=true'    # 1
```

If your egress namespace has another name, add `--set 'prometheusOperator.namespaces.additional={<name>}'` to the install in step 2.

**1. The chart repositories**

```sh
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
helm repo add open-telemetry https://open-telemetry.github.io/opentelemetry-helm-charts
helm repo update prometheus-community open-telemetry
```

**2. Prometheus, Alertmanager, the operator**

```sh
helm install kube-prometheus-stack prometheus-community/kube-prometheus-stack --version 94.4.1 \
  --namespace monitoring --create-namespace \
  -f deploy/monitoring/kube-prometheus-stack.values.yaml
```

It takes about a minute: CRDs first, then the operator, which then creates Prometheus and Alertmanager. Check:

```sh
kubectl -n monitoring rollout status deploy/kube-prometheus-stack-operator
kubectl -n monitoring get prometheus,alertmanager           # both AVAILABLE True, RECONCILED True
kubectl -n monitoring get pods                              # operator 1/1, prometheus-…-0 2/2, alertmanager-…-0 2/2
kubectl -n monitoring get deploy kube-prometheus-stack-operator \
  -o jsonpath='{.spec.template.spec.containers[0].args}' | tr ',' '\n' | grep namespaces
                                                            # --namespaces=monitoring,angband-spike-egress
```

**3. The OpenTelemetry Collector**

```sh
helm install otel-collector open-telemetry/opentelemetry-collector --version 0.184.1 \
  --namespace monitoring -f deploy/monitoring/opentelemetry-collector.values.yaml
kubectl -n monitoring rollout status deploy/otel-collector-opentelemetry-collector
```

Check: the pod is `1/1`, and its log has no export errors:

```sh
kubectl -n monitoring logs deploy/otel-collector-opentelemetry-collector | grep -i -c error    # 0
```

**4. Look at it (optional)**

```sh
kubectl -n monitoring port-forward svc/kube-prometheus-stack-prometheus 9090    # http://localhost:9090
kubectl -n monitoring port-forward svc/kube-prometheus-stack-alertmanager 9093  # http://localhost:9093
```

Once Angband is deployed with `telemetry.otlpEndpoint` set, `angband_authz_up` has one series per replica, and **Alerts** lists the `angband-authz` rule group. The metrics: [docs/guide/03-angband-authz.md](../../docs/guide/03-angband-authz.md#metrics).

**Grafana.** Read the admin password into a file (mode 600), never onto the screen, and copy it from there:

```sh
umask 077; mkdir -p ~/.config/angband-monitoring/$(kubectl config current-context)
kubectl -n monitoring get secret kube-prometheus-stack-grafana -o jsonpath='{.data.admin-password}' | base64 -d \
  > ~/.config/angband-monitoring/$(kubectl config current-context)/grafana-admin-password
pbcopy < ~/.config/angband-monitoring/$(kubectl config current-context)/grafana-admin-password   # macOS; Linux: xclip -selection clipboard
kubectl -n monitoring port-forward svc/kube-prometheus-stack-grafana 3000:80    # http://localhost:3000, user admin
```

The dashboard is **Dashboards › Angband / angband-authz** (it appears once Angband is deployed with `telemetry.grafanaDashboard: true`). It's read-only in Grafana: change `deploy/charts/angband/dashboards/angband-authz.json` (export from Grafana, then trim), and the chart's test checks it only queries metrics angband-authz defines.

**5. Check:** `scripts/check-prereqs.sh …` ends with a monitoring section: the collector, the operator and Grafana ready, a Prometheus and an Alertmanager `Available`. With another backend, `--monitoring=false`; without Grafana, `--grafana=false`.

## Day to day

| Task | How |
|---|---|
| See firing alerts | Alertmanager's UI (port-forward above), or Prometheus's **Alerts** page |
| Page someone | Add a receiver to `alertmanager.config` in the kube-prometheus-stack values (Slack, e-mail, PagerDuty…) and route `severity: critical` to it; then `helm upgrade` as below. Keep its credentials out of git: Alertmanager can read them from a Secret (`alertmanager.alertmanagerSpec.secrets`) |
| Silence an alert during maintenance | Alertmanager's UI, **New Silence** |
| More history | `prometheus.prometheusSpec.retention` (2 days here; data is lost when the pod restarts, as there's no volume) |
| No metrics arrive | the collector's log (export errors: Prometheus down?), then angband-authz's log (`metrics export failed`: the collector down, or the NetworkPolicy). Installed after angband-authz started? Its gRPC client retries the collector's name with a backoff: allow up to 2 minutes |

## Another backend

angband-authz only speaks OTLP. To use another backend, for example **Datadog in a company that already runs it**, there are two ways:

| | How | What you install |
|---|---|---|
| **A. Keep the collector, change its exporter** | Use the collector's `contrib` image (`otel/opentelemetry-collector-contrib`, which has the `datadog` exporter) and replace `otlphttp/prometheus` with a `datadog` exporter; the API key from a Secret, through an environment variable | the collector only: no kube-prometheus-stack |
| **B. Send straight to the Datadog Agent** | Enable OTLP ingestion on the Agent (port 4317) and set the Angband chart's `telemetry.otlpEndpoint` to it | nothing from this directory |

**Logs** follow the same path: in A, replace the `debug/logs` exporter of the `logs` pipeline (Datadog's, Loki's `otlphttp`, …); in B, the Agent receives them with the metrics. The gateway's access logs go to the collector through the mesh's `angband-access-log-otlp` provider ([`deploy/istio/overlay.yaml`](../istio/overlay.yaml)): in B, point that provider at the Agent too.

Either way, in the Angband chart's values, set `telemetry.prometheusRule: false`: the chart's alert rules are for Prometheus. Recreate them as Datadog monitors from the table of alerts in [`docs/guide/09-operations.md`](../../docs/guide/09-operations.md), which describes each one by metric, condition and severity, independently of Prometheus. The metric names are the same; Datadog shows them with dots or underscores depending on its OTLP settings.

The NetworkPolicies of the Angband chart allow angband-authz's egress to `telemetry.otlpEndpoint`; a Datadog Agent on each node (a DaemonSet with a host port) may need its address added there.

## Upgrades

Read the charts' release notes first (major versions often need steps). Helm doesn't upgrade CRDs: for kube-prometheus-stack, apply them first, then upgrade the release:

```sh
helm show crds prometheus-community/kube-prometheus-stack --version <new> | kubectl apply --server-side --force-conflicts -f -
helm upgrade kube-prometheus-stack prometheus-community/kube-prometheus-stack --version <new> \
  --namespace monitoring -f deploy/monitoring/kube-prometheus-stack.values.yaml
helm upgrade otel-collector open-telemetry/opentelemetry-collector --version <new> \
  --namespace monitoring -f deploy/monitoring/opentelemetry-collector.values.yaml
```

## Uninstall

```sh
helm uninstall otel-collector kube-prometheus-stack --namespace monitoring
```

The CRDs stay (and with them any `PrometheusRule`). Remove them only if nothing else uses them: `kubectl get crd -o name | grep monitoring.coreos.com`.
