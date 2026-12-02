# Phase 1: GitOps base

**Status: done (2026-12-02).** Part of [`PLAN.md`](../PLAN.md).

## Goal

ArgoCD deploys **Angband** from this repo, with no `kubectl apply` by hand apart from bootstrapping. That covers:
- the egress gateway;
- its routes and policies;
- angband-authz, its RBAC and the catalog;
- the NetworkPolicies;
- the CRD.

On OrbStack, ArgoCD **takes over the running stack**, and the spike suite still passes 109/109. A fresh cluster reaches the same state from git.

**Istio stays outside ArgoCD.** It is cluster infrastructure, installed and upgraded with `istioctl` as a documented prerequisite (decision 1).

Two things stay manual until their own phases:
- the gateway's TLS certificate and the CA bundle (phase 2);
- the real-values Secret (phase 3).

## What exists today (checked 2026-12-01)

- **ArgoCD v3.6.3** is already installed in `argocd`, with the image updater. It manages one app, `world-of-scala-app`, which is unrelated to Angband. The `default` AppProject is the only project.
- **Istio 1.32.0**, installed with `istioctl install -f spike/…/istio/mesh-overlay.yaml`:
  - `default` profile: istiod, plus `istio-ingressgateway`, a LoadBalancer with **no Gateway bound to it**;
  - the egress gateway `angband-egress` in `angband-spike-egress`, installed as an istioctl `egressGateways` component;
  - the mesh settings: access log, and the `angband-authz` ext_authz provider.
- **Angband**: the spike's manifests, applied by hand in `angband-spike` and `angband-spike-egress`. Since phase 0, angband-authz runs the phase 0 image, and the CRD is the generated one.
- **No packaged way exists for ArgoCD to install Istio 1.32:**
  - the Helm repository's newest stable charts are 1.30.8, and `oci://gcr.io/istio-release/charts/*:1.32.0` doesn't exist;
  - the charts in Istio's git repo at tag `1.32.0` leave the image hub and tag empty;
  - Sail Operator 1.31.3 supports Istio up to 1.31.4.
- The spike's scripts and `tests.sh` hard-code the namespaces `angband-spike` and `angband-spike-egress`.

## Decisions

| # | Question | Decision |
|---|----------|----------|
| 1 | **Who installs Istio** | **`istioctl`, outside ArgoCD** (decided 2026-12-01). Istio is shared cluster infrastructure (other workloads run on this cluster), and in production it may be managed by the provider or another team. `istioctl` brings its pre-upgrade checks and revision-based upgrades. ArgoCD managing Istio can come later as separate **platform** work (for example Sail Operator, once it supports the version in use), with no change to Angband. |
| 2 | **Namespace names during phase 1** | Proposed: **keep `angband-spike*` on OrbStack.** The chart takes the names as values, so the frozen suite runs unchanged and proves the takeover. Renaming is a values change, once the Go end-to-end tests (phase 5) take the namespace as a parameter. |
| 3 | **The fresh-cluster check** | Proposed: **a `kind` cluster in OrbStack's Docker**, deleted afterwards. It's also a first try at phase 5's CI cluster. Check first that it enforces NetworkPolicy. |

**Note for your next `istioctl install`:** nothing binds a Gateway to `istio-ingressgateway`, and `world-of-scala` doesn't use Istio. The overlay can use the `minimal` profile, which removes it, unless you use it for something else.

## What is where

| Piece | Owner | Where it's defined |
|---|---|---|
| istiod, Istio CRDs, mesh settings (access log, the `angband-authz` ext_authz provider) | **you, with `istioctl`** | `deploy/istio/overlay.yaml` (no gateways in it) |
| The egress gateway Deployment and Service | **ArgoCD** | Angband chart: a plain Deployment using Istio's **gateway injection** (`inject.istio.io/templates: gateway`, `image: auto`), so its proxy follows the installed istiod |
| Gateways, ServiceEntries, routes, DestinationRules, the internal Service | ArgoCD | Angband chart, generated from the provider host list |
| angband-authz, its RBAC, its AuthorizationPolicy, the catalog ConfigMap | ArgoCD | Angband chart |
| Namespaces (PSA labels), NetworkPolicies | ArgoCD | Angband chart |
| The AgentGrant CRD | ArgoCD | `deploy/crds/` (generated, phase 0) |
| The gateway TLS Secret, the CA ConfigMap, the real-values Secret | manual | phases 2 and 3 |
| Agents (StatefulSets, AgentGrants) | the control plane (`agent.sh`, later the CLI) | never ArgoCD |

## Target layout

```
deploy/
  crds/                      AgentGrant CRD (generated, phase 0)
  istio/
    overlay.yaml             the istioctl input: profile, mesh settings (no gateways)
    README.md                install and upgrade, the provider's required settings
  charts/angband/            Helm chart: namespaces, egress gateway, Istio routing, angband-authz, RBAC, policies, catalog
    values.yaml              defaults (production-shaped)
  values/
    orbstack.yaml            spike namespace names, API server endpoint, image, catalog
    kind.yaml                the same for the fresh-cluster check
  argocd/
    project.yaml             AppProject "angband": this repo, the Angband namespaces, the CRD
    applications.yaml        two Applications (CRD, angband chart); no app-of-apps, see step 3
scripts/
  check-istio.sh             the Istio prerequisite check
  render-argocd.sh           fills in applications.yaml for an environment and a git revision
```

## Steps

Each step is a commit.

### 1. The Istio prerequisite

- `deploy/istio/overlay.yaml`: the spike's overlay **without `egressGateways`**. It keeps:
  - the access log;
  - the `angband-authz` ext_authz provider, whose address matches the chart's values.
- `deploy/istio/README.md`: the install and upgrade commands, the version tested (1.32.0), and what Angband needs from Istio.
- **`scripts/check-istio.sh`** checks, without changing anything:
  - istiod is running, and its version;
  - the mesh settings contain the `angband-authz` provider with the expected service and port;
  - the access log is on.

  It's run before bootstrapping, and by the tests. **Today, a missing provider makes the gateway deny everything, which is safe but confusing;** the check names the cause.
- **Check:** the script passes on OrbStack. It fails against a copy of the mesh settings with the provider removed (`--mesh-config <file>`).

### 2. The Angband chart

- **The egress gateway:** a Deployment and Service using gateway injection, with the same name, labels (`istio: angband-egress`), ports and service type as today's. The spike's Gateways, policies and NetworkPolicies then match it unchanged.
- **Templates from the spike's manifests** `10`–`13`, `30`, `31` and `40`–`43`, parameterized by:
  - namespaces;
  - **the provider host list**, which generates the ServiceEntries, routes, DestinationRules and gateway servers;
  - the API server endpoint (for NetworkPolicy);
  - the angband-authz image (pinned by digest);
  - the catalog (`values.catalog` → the `angband-grants` ConfigMap).
- **Not in the chart:** the Secrets, agents and Istio itself (see "What is where"). ArgoCD doesn't track the manual Secrets, so it never prunes them.
- The spike's test-only hosts (`httpbin.org`, `expired.badssl.com`) are listed in `orbstack.yaml` only, not in the defaults.
- **Check:** render the chart with `orbstack.yaml` and compare it with the spike's manifests, object by object (`dyff`). Also compare the gateway Deployment and Service with the live ones `istioctl` made. Only labels and the injection-based pod template may differ; everything else is explained in the PR. CI renders every values file and validates the output with `kubeconform` against the Kubernetes and Istio schemas.

### 3. ArgoCD applications

- An AppProject `angband`:
  - only this repo as a source;
  - only the Angband namespaces as destinations;
  - cluster-scoped kinds limited to Namespaces and the AgentGrant CRD.
- **It can't touch `istio-system`.**
- Two Applications per environment, applied directly (`scripts/render-argocd.sh <env> | kubectl apply -f -`):
  - `angband-crds`: the AgentGrant CRD;
  - `angband`: the chart, with `deploy/values/<env>.yaml`.
- **No app-of-apps** (changed during implementation): a root Application rendering Applications could create them in any project its own project allows, including `default`. Two Applications in the restricted project can't escalate.
- Sync settings:
  - automated sync with self-heal;
  - `ServerSideApply=true`;
  - `Prune=false` on the CRD;
  - `ignoreDifferences` only where a runtime field forces it, each one explained.
- The repo is public, so ArgoCD needs no repository credentials.

### 4. Takeover on OrbStack

1. **You** reinstall Istio from `deploy/istio/overlay.yaml` (`istioctl install`). Before that, ArgoCD must already own the gateway, otherwise the reinstall removes `istioctl`'s gateway and there's none. The order is:
   1. **You** apply the AppProject and the Applications (`scripts/render-argocd.sh orbstack`) once (cluster-wide in effect). ArgoCD creates the chart's gateway, which replaces `istioctl`'s Deployment of the same name: **a short egress outage for the spike**.
   2. **You** run `istioctl install -f deploy/istio/overlay.yaml`. The gateway is no longer in the overlay, so `istioctl` would prune its old one, which ArgoCD now owns. Check with `istioctl install --dry-run` first, and with a diff of the gateway objects afterwards. If `istioctl` still removes the gateway, ArgoCD self-heal recreates it, and the PR records it.
   3. The ingress gateway goes too, if you switch to `minimal`.
2. **Checks:**
   - `scripts/check-istio.sh` passes;
   - every Application `Synced` and `Healthy`, with no drift after an hour;
   - the spike suite **109/109**;
   - self-heal: delete a managed object (a VirtualService) by hand, and ArgoCD puts it back;
   - a change through git: add a test host in `orbstack.yaml`, and the route appears.

### 5. A fresh cluster

- A `kind` cluster (Kubernetes 1.36), then:
  1. check that it enforces NetworkPolicy, with the spike's probe;
  2. `istioctl install -f deploy/istio/overlay.yaml`, then `scripts/check-istio.sh`;
  3. install ArgoCD v3.6.3 (pinned manifest), and apply `scripts/render-argocd.sh kind`;
  4. load the CA and real values with the spike's scripts.
- **Checks:**
  - everything `Synced` and `Healthy`;
  - the spike suite passes **except phase 6b**: Anthropic federation trusts OrbStack's signing key only, and kind has its own.
- The kind cluster is deleted afterwards.

## Done when

- [x] `scripts/check-istio.sh` passes on OrbStack and fails without the provider.
- [x] The chart rendered with `orbstack.yaml` matches the spike's manifests and the live gateway; every difference is explained.
- [x] CI: every values file renders and validates.
- [x] OrbStack: all Applications `Synced`/`Healthy`, no drift after an hour; spike suite 109/109; self-heal works; a change through git reaches the cluster.
- [x] kind: from git plus `istioctl` and the two manual Secrets, `Synced`/`Healthy`; spike suite passes except 6b.
- [x] Docs:
  - `docs/guide/09-operations.md` updated (what is in git, what is manual, the Istio prerequisite);
  - `docs/guide/02-istio-egress-gateway.md` updated (the gateway via injection);
  - lessons in `docs/learnings.md`.

## Result (2026-12-02)

| Check | Result |
|---|---|
| `check-istio` | passes on OrbStack and kind; fails with the provider removed from a copy of the mesh settings |
| CI `chart` job | `helm lint`, render and `kubeconform` for `orbstack.yaml` and `kind.yaml`: 42 resources each, all valid |
| Takeover on OrbStack | ArgoCD owns the gateway (gateway injection) and the rest; `istioctl` reinstall with `minimal` pruned exactly the 11 old gateway and ingress objects; the gateway's ClusterIP unchanged |
| **Spike suite on OrbStack, ArgoCD-managed stack** | **109/109 in one run** (auto-sync paused for the run; T48 opt-in, skipped as always). An earlier run: 108/109, T21b timing noise, passed in four reruns |
| Auto-sync back on | ArgoCD restored the 6 objects the suite had changed (angband-authz back to the GHCR image, the NetworkPolicies) within seconds |
| Self-heal | a deleted VirtualService was back in 1.2 s |
| A change through git | a host added in `orbstack.yaml` reached the gateway in 183 s (ArgoCD's 3-minute poll); its revert was pruned in 51 s |
| Drift | Synced/Healthy at 13 checks over an hour, no sync needed; no `ignoreDifferences` |
| **kind** (v0.33, **Kubernetes 1.37.0**, the kind default, not the 1.36 planned) | NetworkPolicy enforced by kindnet; Istio from the overlay; ArgoCD v3.6.3; Synced from git plus the two manual Secrets and the catalog |
| **Spike suite on kind, without 6b** | **92 passed, 7 failed** of 99. The 7 all need Anthropic federation, which trusts OrbStack's signing key only: T56, T63, T68 call it directly; T55 and T70 use the federated agent, which only phase 6b creates; T55r and T70r check federation after a restore. A first run also failed phases 1–3, because they expect `agent-spike-1` to exist already (see learnings) |

Differences from the plan:
- no app-of-apps (step 3);
- the gateway Deployment is named `angband-egress-gateway` (the Service keeps the name `angband-egress`). T56 restarts the gateway by name, so the frozen suite ran through a copy with that one name changed;
- I installed Istio and ArgoCD on the throwaway kind cluster myself; you applied the Angband Applications and the secrets.

## Not in phase 1

- Istio managed by ArgoCD: later, as platform work;
- cert-manager and trust-manager (phase 2);
- the secret store (phase 3);
- several replicas, leader election, metrics (phase 4);
- Go end-to-end tests, and renaming the namespaces (phase 5);
- the CLI (phase 6).

ArgoCD's own installation stays as it is: it's shared with `world-of-scala`.

## Risks

- **The gateway handover.** `istioctl` and ArgoCD both believe they own the gateway until the overlay is reinstalled without it. Step 4's order and the `--dry-run` check are there for this. The worst case is a short egress outage of the spike, fixed by self-heal.
- **The injection-based gateway behaves differently** from the `istioctl` one: pod labels, the service account, resource defaults. The chart copies today's names and labels, and the 109-test suite is the check.
- **ArgoCD fights a runtime field** and shows permanent drift. Fix with a targeted `ignoreDifferences`, found during the hour of watching.
- **The mesh settings and the chart drift apart** (the provider's service address). The prerequisite check compares them.
- **kind's network plugin doesn't enforce NetworkPolicy.** The probe runs first. If it fails, use Calico on kind, and record it for phase 5.
