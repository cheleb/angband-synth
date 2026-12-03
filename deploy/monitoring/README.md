# Monitoring: a prerequisite

angband-authz exposes Prometheus metrics, and the Angband chart ships a `ServiceMonitor` (what to scrape) and a `PrometheusRule` (the alerts). Both need the **Prometheus Operator** and a Prometheus to read them. That's **kube-prometheus-stack**, installed with `helm` once per cluster, like cert-manager and the secret store. It's cluster infrastructure, not part of ArgoCD's sync.

**Tested with kube-prometheus-stack 94.4.1:** Prometheus Operator v0.95.2, Prometheus v3.16.0, Alertmanager v0.35.1.

## What gets installed

With [`kube-prometheus-stack.values.yaml`](kube-prometheus-stack.values.yaml), in the namespace `monitoring`:

| Component | Why |
|---|---|
| The Prometheus Operator | turns `ServiceMonitor` and `PrometheusRule` objects into Prometheus configuration |
| Prometheus (one replica, 2 days of data) | scrapes angband-authz and evaluates the alerts |
| Alertmanager (one replica) | receives the alerts. No receiver is configured: alerts are visible in its UI, nobody is paged |
| The CRDs (`ServiceMonitor`, `PrometheusRule`, `Prometheus`, …) | cluster-wide, kept if the chart is uninstalled |

Left out: Grafana, node-exporter, kube-state-metrics, the monitoring of Kubernetes itself and the chart's default rules. Angband's alerts use none of them.

**Scoped to Angband:**
- the operator watches only `monitoring` and the egress namespace (`--namespaces`);
- Prometheus loads only the ServiceMonitors and PrometheusRules labelled `angband.io/monitoring: "true"`, and only in namespaces labelled `angband.io/egress: "true"` (the Angband chart sets both labels).

**What it can read:**
- Prometheus: pods, Services and endpoints in every namespace (read-only, needed for discovery), never Secrets;
- the operator: the chart's ClusterRole lets it manage Secrets and ConfigMaps cluster-wide (it writes Prometheus's configuration into Secrets), but it only watches the two namespaces above. Restricting the ClusterRole itself would mean maintaining our own RBAC; not done.

The webhook that validates `PrometheusRule` objects gets its certificate from cert-manager (installed in phase 2), not from a patch Job.

## Install

From the repo root, with your **admin** kubeconfig. cert-manager must already be installed ([`deploy/cert-manager/README.md`](../cert-manager/README.md)), and the Angband chart synced (it creates and labels the egress namespace). The same commands work on OrbStack and kind.

**0. Check the context**

```sh
kubectl config current-context        # orbstack, or kind-<name>: the cluster you mean
kubectl get ns angband-spike-egress --show-labels | grep -c 'angband.io/egress=true'    # 1
```

If your egress namespace has another name, add `--set 'prometheusOperator.namespaces.additional={<name>}'` to the install in step 2.

**1. The chart repository**

```sh
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
helm repo update prometheus-community
```

**2. Install**

```sh
helm install kube-prometheus-stack prometheus-community/kube-prometheus-stack --version 94.4.1 \
  --namespace monitoring --create-namespace \
  -f deploy/monitoring/kube-prometheus-stack.values.yaml
```

It takes about a minute: CRDs first, then the operator, which then creates Prometheus and Alertmanager.

**3. Check**

```sh
kubectl -n monitoring rollout status deploy/kube-prometheus-stack-operator
kubectl -n monitoring get prometheus,alertmanager           # both AVAILABLE True, RECONCILED True
kubectl -n monitoring get pods                              # operator 1/1, prometheus-…-0 2/2, alertmanager-…-0 2/2
kubectl -n monitoring get deploy kube-prometheus-stack-operator \
  -o jsonpath='{.spec.template.spec.containers[0].args}' | tr ',' '\n' | grep namespaces
                                                            # --namespaces=monitoring,angband-spike-egress
```

**4. Look at it (optional)**

```sh
kubectl -n monitoring port-forward svc/kube-prometheus-stack-prometheus 9090    # http://localhost:9090
kubectl -n monitoring port-forward svc/kube-prometheus-stack-alertmanager 9093  # http://localhost:9093
```

Until the Angband chart ships its `ServiceMonitor` (phase 4, step 3), Prometheus's **Status → Targets** page is empty and **Alerts** lists no rules: that's expected. Afterwards, the target `angband-authz` must be `UP` (one line per replica) and the `angband-authz` rule group must be listed.

Then tell me it's installed: the ArgoCD project needs the new kinds, and `check-prereqs` will check the operator and Prometheus.

## Day to day

| Task | How |
|---|---|
| See firing alerts | Alertmanager's UI (port-forward above), or Prometheus's **Alerts** page |
| Page someone | Add a receiver to `alertmanager.config` in the values (Slack, e-mail, PagerDuty…) and route `severity: critical` to it; then `helm upgrade` as below. Keep its credentials out of git: Alertmanager can read them from a Secret (`alertmanager.alertmanagerSpec.secrets`) |
| Silence an alert during maintenance | Alertmanager's UI, **New Silence** |
| More history | `prometheus.prometheusSpec.retention` (2 days here; data is lost when the pod restarts, as there's no volume) |

## Upgrades

Read the chart's release notes (major versions often need steps). Helm doesn't upgrade CRDs: apply them first, then upgrade the release:

```sh
helm show crds prometheus-community/kube-prometheus-stack --version <new> | kubectl apply --server-side --force-conflicts -f -
helm upgrade kube-prometheus-stack prometheus-community/kube-prometheus-stack --version <new> \
  --namespace monitoring -f deploy/monitoring/kube-prometheus-stack.values.yaml
```

## Uninstall

```sh
helm uninstall kube-prometheus-stack --namespace monitoring
```

The CRDs stay (and with them any `ServiceMonitor` or `PrometheusRule`). Remove them only if nothing else uses them: `kubectl get crd -o name | grep monitoring.coreos.com`.
