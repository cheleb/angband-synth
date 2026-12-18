# 1. The platform

Shared pieces that Angband uses and doesn't install. If your cluster already runs one of them, keep yours, and check that it has the
settings of the linked page. [Back to the steps](README.md)

## 1. The network enforces its rules

Some clusters accept a NetworkPolicy and ignore it. This makes a pod, cuts it off, checks that it is, and cleans up:

```sh
install-guides/helm/check-network.sh
```

**Check:** `OK: NetworkPolicy is enforced`. On `FAIL`, stop here and change the network plugin.

## 2. The namespaces

The next steps need them before Angband's chart exists. The chart takes them over later, with their labels.

```sh
for n in angband-agents angband-egress angband-user-secrets angband-api angband-web; do kubectl create namespace $n; done
```

## 3. Istio

Only `istiod`: Angband brings its own gateways. [Why, and the settings](../../deploy/istio/README.md).

```sh
istioctl install -f deploy/istio/overlay.yaml
scripts/check-istio.sh --egress-namespace angband-egress
```

**Check:** two lines starting with `OK`.

- **`resources not ready after 5m0s`** with the pod in `ContainerCreating`: usually a slow download, not a failure. Wait for
  `kubectl -n istio-system get pods` to say `Running`, then run the same command again.
- **You have Istio already:** don't run this, it would replace your mesh's settings. Add the two `extensionProviders` of `overlay.yaml`
  to yours.

## 4. cert-manager, trust-manager, and Angband's CA

Agents trust one CA, made here, whose key never leaves the cluster. [Details and rotation](../../deploy/cert-manager/README.md).

```sh
helm install cert-manager oci://quay.io/jetstack/charts/cert-manager --version v1.21.3 \
  --namespace cert-manager --create-namespace -f deploy/cert-manager/cert-manager.values.yaml --wait

helm install trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 \
  --namespace cert-manager -f deploy/cert-manager/trust-manager.values.yaml -f $CONFIG/trust-manager.yaml --wait

scripts/rotate-ca.sh init
scripts/rotate-ca.sh status
```

**Check:** the issuer is `Ready`, with one CA.

- **`$CONFIG/trust-manager.yaml` lists the namespaces** that receive the CA. Always pass both files, on upgrades too.
- **cert-manager already there:** `enableCertificateOwnerRef: true` is needed, and applies to every Certificate of the cluster:
  deleting one then deletes its Secret.
- **The CA's key must be rotated**, every 180 days, by a daily job outside the cluster:
  [set it up](../../deploy/cert-manager/README.md#the-ca-key-rotation-cron) before real use.

## 5. The monitoring

Prometheus, Alertmanager, Grafana and an OpenTelemetry collector. [Details, or your own backend instead](../../deploy/monitoring/README.md).
To go without, skip this and remove `telemetry` from your values.

```sh
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
helm repo add open-telemetry https://open-telemetry.github.io/opentelemetry-helm-charts
helm repo update prometheus-community open-telemetry

helm install kube-prometheus-stack prometheus-community/kube-prometheus-stack --version 94.4.1 \
  --namespace monitoring --create-namespace -f deploy/monitoring/kube-prometheus-stack.values.yaml
helm install otel-collector open-telemetry/opentelemetry-collector --version 0.184.1 \
  --namespace monitoring -f deploy/monitoring/opentelemetry-collector.values.yaml
```

**Check:** `kubectl -n monitoring get pods,prometheus,alertmanager`: pods ready, both `AVAILABLE` `True`.

- **Prometheus Operator already there:** don't install a second one. Keep yours and the collector, and have yours load the rules
  labelled `angband.io/monitoring: "true"`.
- **Nobody is paged** until you give Alertmanager a receiver.

Next: [the secrets](2-secrets.md)
