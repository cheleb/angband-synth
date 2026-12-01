# Phase 1: GitOps base

**Status: proposed (2026-12-01).** Part of [`PLAN.md`](../PLAN.md).

## Goal

ArgoCD deploys Istio and Angband from this repo: no more `istioctl install` or `kubectl apply` by hand, apart from bootstrapping. On OrbStack, ArgoCD **takes over the running stack in place**, and the spike suite still passes 109/109. A fresh cluster reaches the same state from git.

Two things stay manual until their own phases:
- the gateway's TLS certificate and the CA bundle (phase 2);
- the real-values Secret (phase 3).

## What exists today (checked 2026-12-01)

- **ArgoCD v3.6.3** is already installed in `argocd`, with the image updater. It manages one app, `world-of-scala-app`, which is unrelated to Angband. The `default` AppProject is the only project.
- **Istio 1.32.0**, installed with `istioctl install -f spike/…/istio/mesh-overlay.yaml`:
  - `default` profile: istiod, plus `istio-ingressgateway`, a LoadBalancer with **no Gateway bound to it**;
  - the egress gateway `angband-egress` in `angband-spike-egress`;
  - the mesh settings: access log, and the `angband-authz` ext_authz provider.
- **Angband**: the spike's manifests, applied by hand in `angband-spike` and `angband-spike-egress`. Since phase 0, angband-authz runs the phase 0 image, and the CRD is the generated one.
- **No Istio 1.32 Helm chart is published:**
  - the Helm repository's newest stable charts are 1.30.8;
  - `oci://gcr.io/istio-release/charts/*:1.32.0` doesn't exist;
  - the charts in Istio's git repo at tag `1.32.0` leave the image hub and tag empty (the release process fills them in).
- The spike's scripts and `tests.sh` hard-code the namespaces `angband-spike` and `angband-spike-egress`.

## Decisions for you

| # | Question | Options | Proposed |
|---|----------|---------|----------|
| 1 | **How ArgoCD installs Istio** | **a.** Manifests rendered by `istioctl manifest generate` (same version, same overlay), committed and applied as plain YAML. **b.** The charts from Istio's git tag, with the image hub and tag set by us (not a supported install path). **c.** Istio stays outside ArgoCD, installed by `istioctl`. | **a.** It's the same tool and output as today's install, so ArgoCD takes over the existing objects without restarting them. Switch to Helm charts once a version we use is published. |
| 2 | **Namespace names during phase 1** | Keep `angband-spike*` on OrbStack, or rename now (for example `angband-agents`, `angband-egress`) | **Keep them in phase 1.** The chart takes the names as values, so the frozen suite runs unchanged and proves the takeover. Renaming is a values change once the Go end-to-end tests (phase 5) take the namespace as a parameter. |
| 3 | **`istio-ingressgateway`** | Keep it, or drop it (use the `minimal` profile) | **Drop it**, unless something else on the cluster uses it. Nothing binds a Gateway to it, and `world-of-scala` doesn't use Istio. |
| 4 | **The fresh-cluster check** | A `kind` cluster in OrbStack's Docker, or skip it | **kind.** It's also a first try at phase 5's CI cluster. Check first that it enforces NetworkPolicy. |

## Target layout

```
deploy/
  crds/                      AgentGrant CRD (generated, phase 0)
  istio/
    overlay.yaml             the IstioOperator input (profile, mesh settings, egress gateway)
    1.32.0/                  rendered by `make istio-manifests`; split into base (CRDs), istiod, egress gateway
  charts/angband/            Helm chart: namespaces, Istio routing, angband-authz, RBAC, policies, catalog
    values.yaml              defaults (production-shaped)
  values/
    orbstack.yaml            spike namespace names, API server endpoint, image tag, catalog
    kind.yaml                the same for the fresh-cluster check
  argocd/
    project.yaml             AppProject "angband": allowed repo, destinations, cluster-scoped kinds
    root-<env>.yaml          app-of-apps for one environment (orbstack, kind)
    apps/                    the child Applications (Istio base, istiod + gateway, CRDs, angband)
```

## Steps

Each step is a commit.

### 1. Istio as rendered manifests

- `deploy/istio/overlay.yaml`: the spike's overlay, plus decision 3 (`profile: minimal` if the ingress gateway goes). The ext_authz service address and the gateway's namespace come from the same names as the chart's values.
- `make istio-manifests` downloads `istioctl` 1.32.0 (checksum checked), runs `istioctl manifest generate`, and splits the output into three files: CRDs and base, istiod, egress gateway.
- CI's `verify` job regenerates them and fails on a difference.
- **Check:** `istioctl manifest generate` output against the live cluster (`kubectl diff`). The differences should be only what `istioctl install` adds at runtime. Each one is listed and explained in the PR.

### 2. The Angband chart

- Templates built from the spike's manifests `10`–`13`, `30`, `31` and `40`–`43`, parameterized by:
  - namespaces;
  - **the provider host list**, which generates the ServiceEntries, routes, DestinationRules and gateway servers;
  - the API server endpoint (for NetworkPolicy);
  - the angband-authz image (pinned by digest);
  - the catalog (`values.catalog` → the `angband-grants` ConfigMap).
- **Not in the chart:**
  - agents, their StatefulSets and AgentGrants: the control plane creates those;
  - the TLS Secret, the CA ConfigMap and the real-values Secret: manual until phases 2 and 3. ArgoCD doesn't track them, so it never prunes them.
  - the CRD: its own Application, from `deploy/crds/`.
- The spike's test-only hosts (`httpbin.org`, `expired.badssl.com`) are listed in `orbstack.yaml` only, not in the defaults.
- **Check:** render the chart with `orbstack.yaml` and compare it with the spike's manifests object by object (`dyff`). Only ArgoCD and Helm labels may differ; anything else is explained in the PR. CI renders every values file, and validates the output with `kubeconform` against the Kubernetes and Istio schemas.

### 3. ArgoCD applications

- An AppProject `angband`:
  - only this repo as a source;
  - only `istio-system`, the Angband namespaces and the CRD as destinations;
  - cluster-scoped kinds limited to what Istio and Angband need.
- The root Application per environment, and its child Applications:
  - **wave 0:** Istio base (CRDs);
  - **wave 1:** istiod and the egress gateway, plus the AgentGrant CRD;
  - **wave 2:** the angband chart.
- Sync settings:
  - automated sync with self-heal;
  - `ServerSideApply=true`, because Istio's CRDs are too large for client-side apply;
  - `Prune=false` on CRDs, so a mistake can't delete every resource of a kind;
  - `ignoreDifferences` for the fields Istio fills in at runtime (the webhook `caBundle`, `failurePolicy`).
- The repo is public, so ArgoCD needs no repository credentials.

### 4. Takeover on OrbStack

- **You apply** the AppProject and `root-orbstack.yaml` once. They're cluster-wide in effect.
- ArgoCD syncs onto the existing objects. Watch for restarts: the gateway and istiod should **not** restart, since their specs are unchanged. If the ingress gateway goes (decision 3), ArgoCD doesn't delete it, because it never tracked it: you remove it once.
- **Checks:**
  - every Application `Synced` and `Healthy`, with no drift after an hour;
  - the spike suite **109/109**;
  - self-heal: delete a managed object (a VirtualService) by hand, and ArgoCD puts it back;
  - a change through git: add a test host in `orbstack.yaml` and see the route appear.

### 5. A fresh cluster

- A `kind` cluster (Kubernetes 1.36), then:
  1. check that it enforces NetworkPolicy, with the spike's probe;
  2. install ArgoCD v3.6.3 (pinned manifest);
  3. apply `root-kind.yaml`;
  4. load the CA and real values with the spike's scripts.
- **Checks:**
  - everything `Synced` and `Healthy`;
  - the spike suite passes **except phase 6b**: Anthropic federation trusts OrbStack's signing key only, and kind has its own.
- The kind cluster is deleted afterwards.

## Done when

- [ ] The rendered Istio manifests match the live install; every difference is explained.
- [ ] The chart rendered with `orbstack.yaml` matches the spike's manifests; every difference is explained.
- [ ] CI: Istio manifests regenerated and unchanged; every values file renders and validates.
- [ ] OrbStack: all Applications `Synced`/`Healthy`, no drift after an hour; spike suite 109/109; self-heal works.
- [ ] kind: from git plus the two manual Secrets, `Synced`/`Healthy`; spike suite passes except 6b.
- [ ] Setup docs (`docs/guide/09-operations.md`) updated: what is in git, what is still manual; lessons in `docs/learnings.md`.

## Not in phase 1

- cert-manager and trust-manager (phase 2);
- the secret store (phase 3);
- several replicas, leader election, metrics (phase 4);
- Go end-to-end tests, and renaming the namespaces (phase 5);
- the CLI (phase 6).

ArgoCD's own installation stays as it is: it's shared with `world-of-scala`.

## Risks

- **The takeover restarts istiod or the gateway** if the rendered spec differs from the live one (labels, defaults filled in by `istioctl install`). The step 1 diff is there to catch it before ArgoCD syncs. A restart is a short outage of the spike's egress only.
- **ArgoCD and Istio fight over runtime fields** (webhook `caBundle`, CRD status) and show permanent drift, or self-heal reverts them. Fix: `ignoreDifferences`, found during the hour of watching.
- **kind's network plugin doesn't enforce NetworkPolicy.** The probe runs first. If it fails, use Calico on kind, and record it for phase 5.
- **A rendered Istio upgrade is a large diff.** It's still reviewable: the version is in the directory name, and regenerating is one command.
