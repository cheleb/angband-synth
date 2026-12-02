# cert-manager and trust-manager: a prerequisite

Angband's certificates come from **cert-manager**, and the CA that agents trust reaches their namespaces through **trust-manager**. Angband needs both but doesn't install them: they're cluster infrastructure (CRDs, webhooks, cluster-wide rights), like Istio ([`deploy/istio/README.md`](../istio/README.md)). You install them with `helm`, once per cluster.

**Tested with cert-manager v1.21.3 and trust-manager v0.26.0.**

## What is where

| Object | Made by | Notes |
|---|---|---|
| cert-manager, trust-manager | you, with `helm` (below) | values in this directory |
| ClusterIssuer `angband-ca-bootstrap` (selfSigned) | `angband-rotate-ca init` | signs each CA certificate |
| Certificate + Secret `angband-ca-<date>` in `cert-manager` | `angband-rotate-ca init`, then the rotation | the CA. Its key is made in the cluster and never leaves it |
| ClusterIssuer `angband-ca` | `angband-rotate-ca init` | signs the gateway certificate with the current CA. The Angband chart refers to it by name |
| The gateway Certificate, the Bundle `angband-ca` | ArgoCD (the Angband chart) | the Bundle copies every CA Secret labelled `angband.io/trusted-ca` into the ConfigMap `angband-ca` of each agents' namespace |

**None of the CA objects are in git:** the rotation changes them, and ArgoCD must not put them back.

**`angband-rotate-ca` never reads a Secret.** It reads a CA's certificate from its CertificateRequest, and its key's age from its Certificate. The kubeconfig it runs with needs no access to the CA's key.

## Install

From the repo root, with your admin kubeconfig. Each step ends with what to check.

Already installed? `helm install` then fails with `cannot reuse a name that is still in use`. `helm list -n cert-manager` and `helm get values <release> -n cert-manager` show what's there; to apply these values, use `helm upgrade` with the same arguments.

**1. cert-manager**

```sh
helm install cert-manager oci://quay.io/jetstack/charts/cert-manager --version v1.21.3 \
  --namespace cert-manager --create-namespace \
  -f deploy/cert-manager/cert-manager.values.yaml
kubectl -n cert-manager rollout status deploy/cert-manager-webhook
```
Check: `kubectl -n cert-manager get deploy` shows `cert-manager`, `cert-manager-cainjector` and `cert-manager-webhook`, all `1/1`.

The values set `enableCertificateOwnerRef: true`, so deleting any Certificate in the cluster also deletes its Secret.

**2. trust-manager**

Set `app.targetNamespaces` to your agents' namespaces. trust-manager can write only there.

```sh
helm install trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 \
  --namespace cert-manager \
  -f deploy/cert-manager/trust-manager.values.yaml \
  --set 'app.targetNamespaces={angband-spike}'          # OrbStack; production: the default, angband-agents
kubectl -n cert-manager rollout status deploy/trust-manager
```
Check: `kubectl get crd bundles.trust.cert-manager.io` exists.

The agents' namespaces must exist first: trust-manager makes a Role in each. On a fresh cluster, ArgoCD creates them. If it hasn't yet, create them before this step (`kubectl create namespace angband-spike`), and ArgoCD takes them over.

**3. The CA**

```sh
scripts/rotate-ca.sh init
```
It prints each object it creates, and waits until the CA and the issuer are `Ready`. It refuses to run twice.

Check: `scripts/rotate-ca.sh status` shows the issuer `Ready`, one CA (`*`, key age a few seconds), and the next rotation due in 180 days.

**4. Check everything**

```sh
scripts/check-prereqs.sh --egress-namespace angband-spike-egress --agents-namespaces angband-spike   # OrbStack
```
Every line must start with `OK`. A `FAIL` line names the missing piece.

## Upgrades

- Read the release notes first: cert-manager's ([cert-manager.io/docs/releases](https://cert-manager.io/docs/releases/)) and trust-manager's (its GitHub releases).
- Upgrade cert-manager before trust-manager. Use the same values files, and change only `--version`:
  ```sh
  helm upgrade cert-manager oci://quay.io/jetstack/charts/cert-manager --version <new> -n cert-manager -f deploy/cert-manager/cert-manager.values.yaml
  helm upgrade trust-manager oci://quay.io/jetstack/charts/trust-manager --version <new> -n cert-manager \
    -f deploy/cert-manager/trust-manager.values.yaml --set 'app.targetNamespaces={angband-spike}'
  ```
- Then run `scripts/check-prereqs.sh`, and update the tested versions at the top of this file.

## Adding an agents' namespace

`helm upgrade trust-manager …` with the namespace added to `app.targetNamespaces`, after the namespace exists. Then `scripts/check-prereqs.sh --agents-namespaces <all of them>`.

## Not ArgoCD, for now

As with Istio: shared cluster infrastructure is installed and upgraded by the cluster admin. ArgoCD managing it can come later, as platform work, with no change to Angband.
