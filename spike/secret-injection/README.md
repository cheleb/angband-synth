# Secret-injection spike: setup

> **Frozen reference (closed 2026-12-01).** The spike answered its question: see [`REPORT.md`](REPORT.md). The how-to built from it is [`docs/guide/`](../../docs/guide/README.md). This directory is kept as it was at the end (109/109 tests) and isn't developed further. The definitive solution is built separately.

This prepares a local cluster for the spike described in [`specs/secret-injection.md`](../../specs/secret-injection.md). The steps are done **once**. When you're finished, `scripts/check-prereqs.sh` must report `All prerequisites OK.`

All commands are run from this directory (`spike/secret-injection/`). The phase-by-phase execution plan is in [`PLAN.md`](PLAN.md).

## What you get

| Namespace | Contents | Policies |
|-----------|----------|----------|
| `istio-system` | `istiod` (Istio 1.32.0) | — |
| `angband-spike-egress` | egress gateway `angband-egress`, later `angband-authz` and the real-token Secret | Only `angband-authz` may read the Secret |
| `angband-spike` | agent test pods only, **outside the mesh** | `restricted` pod security level, egress locked down by NetworkPolicy |

## 0. Tools

| Tool | Version | Check |
|------|---------|-------|
| OrbStack, with Kubernetes enabled | Kubernetes 1.36 | `kubectl config current-context` → `orbstack` |
| `kubectl` | matching the cluster | `kubectl version` |
| `istioctl` | **1.32.0** (must match `istiod`) | `istioctl version --remote=false` |
| `openssl`, `go`, `gh` | any recent version | `command -v openssl go gh` |

```sh
kubectl config use-context orbstack
```

## 1. Install Istio, with the mesh settings and the egress gateway

[`istio/mesh-overlay.yaml`](istio/mesh-overlay.yaml) keeps the `default` profile and adds:
- `meshConfig.accessLogFile: /dev/stdout`, so substitutions can be checked in the gateway log (T16);
- `meshConfig.extensionProviders[angband-authz]`, the gRPC ext_authz provider at `angband-authz.angband-spike-egress.svc.cluster.local:9000`. It can be declared before the service exists;
- the egress gateway `angband-egress` in `angband-spike-egress`, labelled `istio: angband-egress`, with a ClusterIP service.

```sh
kubectl create namespace angband-spike-egress
istioctl install -f istio/mesh-overlay.yaml
```

> **Why not the `istio/gateway` Helm chart?** The Helm repo's newest chart is 1.30.8 (as of 2026-11-29), and the gateway must run the same version as `istiod`. `istioctl` 1.32.0 installs a 1.32.0 gateway.
>
> **`istioctl install` replaces the whole configuration.** If Istio already runs with custom options, merge them into the overlay first, or they'll be dropped.

## 2. Create the agent namespace

```sh
kubectl apply -f manifests/00-agent-namespace.yaml
```

This labels the namespace with `pod-security.kubernetes.io/enforce: restricted` and `istio-injection: disabled`.

Install the **AgentGrant** CRD (phase 9). It is cluster-scoped, so it's yours to apply, like Istio:

```sh
kubectl apply -f manifests/05-agentgrant-crd.yaml
```

Each agent's grant is an `AgentGrant` in `angband-spike` (the test agents' grants: `kubectl apply -f manifests/44-agentgrants.yaml`). The secret catalog stays in the `angband-grants` ConfigMap (`scripts/render-grants.sh | kubectl apply -f -`). A long-lived agent per repo is started with `scripts/agent.sh up <repo>`, and stopped with `scripts/agent.sh down <repo>`.

## 3. Check that NetworkPolicy is enforced (once per cluster)

```sh
./scripts/netpol-probe.sh
```

The script must end with `RESULT: NetworkPolicy is enforced.` and cleans up after itself. Result on OrbStack (2026-11-29):

```
No policy (both must succeed):
    example.com  http=200 curl_exit=0
    1.1.1.1      http=301 curl_exit=0
Deny-all egress (both must fail):
    example.com  http=000 curl_exit=6     ← DNS blocked
    1.1.1.1      http=000 curl_exit=7     ← connection blocked
```

If it reports `NOT enforced`, the bypass tests (T3, T4) can't be trusted on that cluster.

Then lock down the egress namespace (phase 8). It fills in the API server's endpoint, and `--delete` removes it:

```sh
./scripts/render-egress-netpol.sh
```

## 4. GitHub: account, repo and token

1. Use the dedicated account **`AngbandSpike`**. Never use a personal account.
2. Create a **private** repository `AngbandSpike/angband-spike` with an initial commit (check *Add a README*). It must be private, because then a successful clone proves the token was injected.
3. Create a **fine-grained personal access token**:
   - *Resource owner:* `AngbandSpike`
   - *Repository access:* **Only select repositories** → `angband-spike`
   - *Permissions:* **Contents** read/write, **Issues** read/write, **Pull requests** read/write (*Metadata* read-only is added automatically)
   - *Expiration:* short, for example 30 days
4. Save it to a file **outside this repository**, with no trailing newline:
   ```sh
   mkdir -p ~/.config/angband-spike && chmod 700 ~/.config/angband-spike
   pbpaste | tr -d '\n' > ~/.config/angband-spike/github-token   # after copying the token
   chmod 600 ~/.config/angband-spike/github-token
   ```

## 5. Load the tokens into the cluster

All real values go into **one** Secret, `angband-real-secrets`, with one key per secret. Recreate it whenever a key is added or rotated (the command is idempotent):

```sh
scripts/load-secrets.sh
```

It loads every file of this table that exists in `~/.config/angband-spike/`, then restarts `angband-authz` (values are read when the grants load). It prints key names only.

| File | Secret key | Needed from |
|------|------------|-------------|
| `github-token` | `GITHUB_TOKEN` | phase 3 |
| `anthropic-api-key` | `ANTHROPIC_API_KEY` | phase 6a |
| `github-app.pem` | `GITHUB_APP_PRIVATE_KEY` | phase 7 |

Equivalent by hand: `kubectl create secret generic angband-real-secrets -n angband-spike-egress --from-file=GITHUB_TOKEN=… [--from-file=…] --dry-run=client -o yaml | kubectl apply -f -`, then `kubectl rollout restart deploy/angband-authz -n angband-spike-egress`.

`ANTHROPIC_API_KEY` is needed from phase 6a: a **dedicated** key, ideally in a workspace with a low spending limit, saved like the GitHub token (`chmod 600`, no trailing newline). In phase 6b, runs using workload identity federation need no stored Anthropic key at all.

`github-app.pem` (phase 7) is the private key of the spike's GitHub App, as downloaded from the App's settings (`chmod 600`). The App's IDs go in `github-app.env` (see `PLAN.md`, phase 7).

Rules for the tokens:
- **Never** pass them with `--from-literal` or `echo` them (they would end up in shell history).
- **Never** paste them into a chat or commit them.
- **Never** print them: `kubectl get secret -o yaml` would show them base64-encoded, so use `scripts/check-prereqs.sh`, which only reports which keys are present.
- The Secret lives **only** in `angband-spike-egress`, never in `angband-spike`.

## 6. Check everything

```sh
./scripts/check-prereqs.sh
```

This is read-only. Expected output: every line `PASS` and `All prerequisites OK.` The GitHub token line shows `TODO` until step 5 is done; the token is first needed in phase 3.

## Teardown

```sh
kubectl delete namespace angband-spike angband-spike-egress
istioctl uninstall --purge -y && kubectl delete namespace istio-system   # only if Istio is no longer needed
```

Afterwards, revoke the token on GitHub (*Settings → Developer settings → Fine-grained tokens*).

## Layout

```
spike/secret-injection/
  README.md                   # this file
  istio/mesh-overlay.yaml     # meshConfig + egress gateway (step 1)
  manifests/
    00-agent-namespace.yaml   # angband-spike namespace (step 2)
    netpol-probe.yaml         # used by scripts/netpol-probe.sh
  scripts/
    check-prereqs.sh          # read-only checks (step 6)
    netpol-probe.sh           # NetworkPolicy check (step 3)
```

Phases 1–5 (CA, gateway routing, `angband-authz`, tests T1–T16) add `ca/`, more `manifests/`, `angband-authz/` and `tests.sh`.
