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

Set `app.targetNamespaces` to the shared agents' namespace (and the egress one, with a secret store; and `angband-user-secrets`, with personal secrets). trust-manager
can write only there. Users' namespaces aren't listed: angband-users copies the bundle into them.

```sh
helm install trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 \
  --namespace cert-manager \
  -f deploy/cert-manager/trust-manager.values.yaml \
  --set 'app.targetNamespaces={angband-agents}'
kubectl -n cert-manager rollout status deploy/trust-manager
```
Check: `kubectl get crd bundles.trust.cert-manager.io` exists.

The agents' namespaces must exist first: trust-manager makes a Role in each. On a fresh cluster, ArgoCD creates them. If it hasn't yet, create them before this step (`kubectl create namespace angband-agents`), and ArgoCD takes them over.

**3. The CA**

```sh
scripts/rotate-ca.sh init
```
It prints each object it creates, and waits until the CA and the issuer are `Ready`. It refuses to run twice.

Check: `scripts/rotate-ca.sh status` shows the issuer `Ready`, one CA (`*`, key age a few seconds), and the next rotation due in 180 days.

**4. Check everything**

```sh
scripts/check-prereqs.sh --egress-namespace angband-egress --agents-namespaces angband-agents   # OrbStack
```
Every line must start with `OK`. A `FAIL` line names the missing piece.

## The CA key rotation (cron)

The CA's key is replaced every 180 days, with no outage, by `angband-rotate-ca run`. Each run advances the rotation by **at most one stage**, and does nothing when it's too early, so run it **every day** from cron:

| Stage | The run moves on when | What it does |
|---|---|---|
| steady → overlap | the current CA's key is older than `--max-age` (180 days) | creates a new CA. Its Secret is labelled, so the bundle now holds both CAs, and agents trust both |
| overlap → switched | the new CA is in every agents' namespace's `angband-ca`, and `--overlap` (2 days) has passed | points the issuer `angband-ca` at the new CA, and renews the gateway certificate |
| switched → steady | the gateway's certificate is from the new CA, and `--hold` (1 day) has passed | deletes the old CA (and so its Secret): it leaves the bundle |

A run that was interrupted is completed by the next one. The stage is kept as annotations on the issuer `angband-ca`.

**`--overlap` must be at least 5 minutes.** The run checks that trust-manager has updated each agents' namespace's ConfigMap, but it can't see the files inside the pods: the kubelet refreshes those later, at its own pace (from under a minute to over 2 minutes, measured on OrbStack). A pod whose file isn't refreshed yet when the gateway switches would refuse the new certificate. The default, 2 days, is far above it.

**Long-running processes:** tested with a Node client (as `claude` uses, `NODE_OPTIONS=--use-openssl-ca`) started before a rotation and kept running through it: it kept working, because each new connection reads the CA file again. A process that caches its trust list at start-up would instead fail at the switch; restart it after the rotation.

### Set it up, once

1. The job's identity: a ServiceAccount with only the rights it needs, and **no right on Secrets**. Its rights on Angband's own objects come with the Angband chart (`pki.rotation`).
   ```sh
   kubectl apply -f deploy/cert-manager/rotate-ca-rbac.yaml
   ```
2. Its kubeconfig. The script writes the token straight into the file, mode 600, without printing it:
   ```sh
   scripts/rotate-ca-kubeconfig.sh                   # writes ~/.kube/angband-rotate-ca
   KUBECONFIG=~/.kube/angband-rotate-ca kubectl auth can-i get secrets -n cert-manager   # must say: no
   ```
3. The binary, and a dry run with the job's kubeconfig (it says what the next run would do):
   ```sh
   go build -o ~/bin/angband-rotate-ca ./cmd/angband-rotate-ca     # again after each update of this repo
   mkdir -p ~/.angband
   KUBECONFIG=~/.kube/angband-rotate-ca ~/bin/angband-rotate-ca run --dry-run \
     --agents-namespaces angband-agents --egress-namespace angband-egress   # OrbStack's namespaces
   ```
4. The crontab line (`crontab -e`). cron runs with almost no environment, so use absolute paths:
   ```
   # Angband: advance the CA key rotation by at most one stage, every day at 03:17
   17 3 * * * KUBECONFIG=/Users/<you>/.kube/angband-rotate-ca /Users/<you>/bin/angband-rotate-ca run --agents-namespaces angband-agents --egress-namespace angband-egress >> /Users/<you>/.angband/rotate-ca.log 2>&1
   ```
   On macOS, cron may need **Full Disk Access** (System Settings → Privacy & Security) to read files under your home directory. If the log stays empty after the run time, that's the likely cause.

### Check it runs

- `tail ~/.angband/rotate-ca.log`: one line per day, such as `steady: CA angband-ca-…, key 12d old; next rotation due …`. An error line starts with `angband-rotate-ca:`.
- `scripts/rotate-ca.sh status` (with your admin kubeconfig): the stage, the CAs and their key ages.
- `scripts/check-prereqs.sh` fails when the current key is older than 200 days: the job has stopped. Nothing breaks meanwhile, because cert-manager renews the CA certificate with the same key.

### Rotate now

Run it by hand with `--max-age 0`. It creates the new CA and starts the overlap; the daily cron runs finish the rotation over the next 3 days. To finish faster (in a test), shorten the periods: `--max-age 0 --overlap 5m --hold 2m` (an `--overlap` under 5 minutes is refused, unless you add `--allow-short-overlap`), running it again after each period.

### Revoke the job's access

`kubectl -n cert-manager delete secret angband-rotate-ca-token` invalidates the token at once. Re-apply `rotate-ca-rbac.yaml` and rerun `scripts/rotate-ca-kubeconfig.sh` for a new one.

## Upgrades

- Read the release notes first: cert-manager's ([cert-manager.io/docs/releases](https://cert-manager.io/docs/releases/)) and trust-manager's (its GitHub releases).
- Upgrade cert-manager before trust-manager. Use the same values files, and change only `--version`:
  ```sh
  helm upgrade cert-manager oci://quay.io/jetstack/charts/cert-manager --version <new> -n cert-manager -f deploy/cert-manager/cert-manager.values.yaml
  helm upgrade trust-manager oci://quay.io/jetstack/charts/trust-manager --version <new> -n cert-manager \
    -f deploy/cert-manager/trust-manager.values.yaml --set 'app.targetNamespaces={angband-agents}'
  ```
- Then run `scripts/check-prereqs.sh`, and update the tested versions at the top of this file.

## Adding an agents' namespace

For a shared agents' namespace of your own: `helm upgrade trust-manager …` with the namespace added to
`app.targetNamespaces`, after the namespace exists, and the label `angband.io/trust-bundle: "true"` on it (the chart
sets it on `namespaces.agents`). Then `scripts/check-prereqs.sh --agents-namespaces <all of them>`. A user's namespace
(`angband-u-<id>`) needs neither: angband-users copies the bundle from the shared namespace, and follows its changes.

## Not ArgoCD, for now

As with Istio: shared cluster infrastructure is installed and upgraded by the cluster admin. ArgoCD managing it can come later, as platform work, with no change to Angband.
