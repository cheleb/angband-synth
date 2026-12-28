# Plan: the definitive solution

**Status: proposed (2026-12-01).** This plan turns the secret-injection spike into the real platform. The spike's design is kept; its tooling is rebuilt. Starting point: the "carries over vs rebuilt" table in [`spike/secret-injection/REPORT.md`](spike/secret-injection/REPORT.md).

`spike/` stays frozen. Code is **copied** out of it, not moved, so the spike keeps working as a reference.

## Goals

- The secret-injection design from the spike, deployed by **ArgoCD** from this repo, with no manual `kubectl apply` except bootstrapping.
- Certificates from **cert-manager**, with the CA bundle distributed by **trust-manager**.
- Real credentials from a **secret store**, never from laptop files.
- **angband-authz** ready for production: several replicas, metrics (OpenTelemetry), alerts.
- **End-to-end tests in Go**, run in CI on a disposable cluster.
- A **CLI** to manage long-lived agents (one per repo), replacing `agent.sh`.
- The same manifests on OrbStack and on a production cluster. Only values differ.

**Out of scope here:** Orca workflows, forge triggers (webhooks, issue labels), multi-tenancy. They follow once this base works (phase 7).

## Decisions carried over from the spike

These are settled; the plan doesn't revisit them:
- Stable Istio features only (no `EnvoyFilter`, Wasm or Lua).
- Decryption at the egress gateway, ext_authz, placeholders in **headers only**.
- The catalog (egress namespace) vs one `AgentGrant` per agent (agents' namespace).
- Static and minted credential sources, both kept (Anthropic federation, GitHub App tokens).
- One exit to the internet: the gateway, limited to named hosts.
- A long-lived agent per repo (StatefulSet + workspace volume), driven through `kubectl exec`.
- Agents outside the mesh, PSA `restricted`, identified by pod IP.

## Repo layout

```
api/v1alpha1/            AgentGrant Go types; the CRD is generated from them
cmd/angband-authz/       the ext_authz service (main)
cmd/angband/             the CLI (if Go: see "The CLI's language")
internal/authz/          identity, substitution, sources, grants, egress (from the spike)
deploy/
  charts/angband/        Helm chart: angband-authz, CRD, catalog, policies, Istio resources
  argocd/                AppProject and Applications (Angband now; cert-manager, trust-manager, secret store later)
  values/                orbstack.yaml, production.yaml
test/e2e/                Go end-to-end tests (the spike's test cases as the specification)
images/                  the services' images; agents' are built in angband-harnesses (docs/guide/10-agent-images.md)
docs/                    guide and learnings (existing)
specs/                   design (existing)
spike/                   frozen
```

One Go module at the root (`github.com/cheleb/angband-synth`), so the CLI, the service and the tests share the `AgentGrant` types.

## Phases

Each phase is one PR, with its plan written first and its lessons added to `docs/learnings.md`. Same working rules as the spike.

### Phase 0: repo and CI

Detailed plan: [`plans/phase-0-repo-and-ci.md`](plans/phase-0-repo-and-ci.md).

- The root Go module; angband-authz's code and unit tests copied in under `internal/authz/` and `cmd/angband-authz/`.
- `AgentGrant` types in `api/v1alpha1/`, and the CRD generated with `controller-gen`. It must match the spike's CRD, including the CEL rules.
- CI (GitHub Actions): `go vet`, `go test`, `staticcheck`, build and push the image to GHCR on `master`, plus a check that the generated CRD is committed.
- **Done when:** the spike's unit tests pass in the new layout, and CI publishes an image.

### Phase 1: GitOps base

Detailed plan: [`plans/phase-1-gitops-base.md`](plans/phase-1-gitops-base.md).

**Done (2026-12-02).**

- ArgoCD (installed by the cluster admin, once) deploys Angband from `deploy/argocd/`: an AppProject limited to this repo and the Angband namespaces, and two Applications (the CRD and the Angband chart). No app-of-apps.
- **Istio stays outside ArgoCD:** a prerequisite installed with `istioctl` from `deploy/istio/overlay.yaml` (istiod and the mesh settings), checked by `scripts/check-istio.sh`. The egress gateway is in the Angband chart, using Istio's gateway injection.
- The namespaces with their PSA labels, and NetworkPolicies for both namespaces. The API server endpoint is a value, since it's per cluster.
- **Result:** on OrbStack, the spike suite passes 109/109 against the ArgoCD-managed stack, with no drift after an hour. A fresh kind cluster reaches the same state from git plus `istioctl` and the manual Secrets.

### Phase 2: certificates

Detailed plan: [`plans/phase-2-certificates.md`](plans/phase-2-certificates.md).

**Done (2026-12-02).**

- **cert-manager:** a CA `ClusterIssuer` for the agent-facing CA (its key outside the egress namespace), and the gateway `Certificate` whose names are the provider hosts, generated from the chart's host list.
- **trust-manager:** a `Bundle` that writes the CA into each agents' namespace, replacing `load-ca.sh`.
- Rotation: renewing the gateway certificate must not break running agents. Test a CA rotation too (old and new CA both in the bundle during the switch).
- **Result:** cert-manager and trust-manager are helm prerequisites; the CA key is replaced every 180 days by `angband-rotate-ca`, run by cron, with no right on Secrets. Renewals and two full CA rotations ran under load with zero failed requests and no gateway restart. OrbStack 109/109; a fresh kind cluster needs no `load-ca.sh`.
- **Done when:** the spike's phase 1 tests pass with cert-manager's certificates, and a forced renewal causes no failed requests.

### Phase 3: secret store

Detailed plan: [`plans/phase-3-secret-store.md`](plans/phase-3-secret-store.md).

**Done (2026-12-03).**

- **Proposed:** the External Secrets Operator syncs the real values into a Secret in the egress namespace. angband-authz still reads files, but must reload them when they change (it reads them only when the catalog loads today).
- The store: Vault or a cloud secret manager in production. On OrbStack, Vault in dev mode or a local store.
- Later, the GitHub App key in a KMS signer, so angband-authz never holds it. That needs a code change (signing the JWT through the KMS).
- **Done when:** `load-secrets.sh` isn't needed, and rotating a value in the store reaches angband-authz without a manual restart.
- **Result:** OpenBao (sealed, TLS) and External Secrets (scoped to the egress namespace) are helm prerequisites; `scripts/store.sh` fills the store from files. angband-authz reloads changed values by itself. A token and the App key were rotated under load with zero failed requests; a sealed store or a stopped controller didn't affect agents. OrbStack 109/109; kind from scratch with no `load-secrets.sh`.

### Phase 4: angband-authz for production

Detailed plan: [`plans/phase-4-authz-production.md`](plans/phase-4-authz-production.md).

- At least 2 replicas, a PodDisruptionBudget, and resource requests and limits.
- **Status writes behind leader election** (a `Lease`): with several replicas, only one writes `AgentGrant` status. Decisions stay on every replica.
- Metrics emitted with OpenTelemetry (OTLP to a collector). Prometheus and Alertmanager are included, but the backend is replaceable (Datadog, …):
  - decisions by reason;
  - leaks;
  - mint latency and failures by source;
  - cache hits;
  - grants by state.
- Alerts on leaks, on a rising deny rate, and on mint failures.
- ~~Reload the catalog when its ConfigMap changes~~: already done since the spike (and changed values since phase 3).
- The GitHub App key imported into OpenBao's Transit engine, which signs the App's JWTs (moved from phase 3).
- **Done when:** killing one replica during a load test fails no request, and the metrics show it.

### Phase 4b: observability (optional, needs more design)

**Optional:** none of the later phases depend on it. It's numbered 4b so the later phases keep their numbers. **Part 1** (done 2026-12-03): [`plans/phase-4b-observability.md`](plans/phase-4b-observability.md): angband-authz's logs and the gateway's access logs over OTLP/gRPC (stdout kept), and Grafana with an angband-authz dashboard. **Part 2** (postponed, not designed): Loki and Tempo, below.

- **Grafana:** turned back on in kube-prometheus-stack (`grafana.enabled`), with an angband-authz dashboard in the chart (a ConfigMap its sidecar loads), built on phase 4's metrics. The small part.
- **Logs (Loki, with Grafana Alloy collecting):** angband-authz's JSON logs queryable by agent, grant and reason; the gateway's access logs.
- **Traces (Tempo):** Istio's spans through a tracing provider in the mesh settings and the `Telemetry` API, and angband-authz's own spans (OpenTelemetry: the check, the token mint). Envoy passes the trace context to ext_authz, so one request would show gateway → check → mint → upstream. The agents emit no traces: they start at the gateway.
- **Open questions:**
  - whether traces are worth it, or metrics and logs are enough;
  - where Loki and Tempo store data (a volume on a laptop; object storage in production) and for how long;
  - **no secret in logs or traces:** what the agents' output and the access logs may contain once stored; spans must never carry header values. The suite's leak checks would have to cover Loki and Tempo, like the "no secret in metrics" test;
  - installed by you with `helm` like kube-prometheus-stack, or managed by ArgoCD;
  - the weight on a laptop cluster.
- **Done when:** to be defined with the plan.

### Phase 5: end-to-end tests in Go

**Plan:** [`plans/phase-5-e2e.md`](plans/phase-5-e2e.md) (decided 2026-12-04). Done: stage 1 in CI on every PR (kind, the providers faked), stage 2 on OrbStack (`make e2e-real`, the real providers) passed 2026-12-04; `tests.sh` retired. Left: the CI job's time (~15–16 min) before it becomes a required check.

- Port the spike's test cases (`tests.sh`, about 110 checks) to Go in `test/e2e/`, keeping the rules from [`docs/guide/08-testing.md`](docs/guide/08-testing.md): a before/after control, the denial reason checked, non-empty evidence.
- **Stage 1, in every PR:** a disposable cluster in CI, with **fake upstreams** (an in-cluster fake GitHub and Anthropic behind their own test CA), so no real accounts are needed.
  The cluster must enforce NetworkPolicy. Check it with the netpol probe before anything else; kind needs a network plugin that enforces policies.
- **Stage 2, nightly or on demand:** the same tests against real GitHub and Anthropic, with the credentials in CI secrets. Costs and rate limits as in the spike.
- **Done when:** stage 1 runs in CI in under ~15 minutes, and a deliberate mutation (for example the NetworkPolicy removed) fails it.

### Phase 6: the CLI

**Plan:** [`plans/phase-6-cli.md`](plans/phase-6-cli.md) (decided 2026-12-05). **Done (2026-12-05):** the `angband` CLI, phase 9 through it in both stages; `agent.sh` retired.

- Commands as in `agent.sh`: `up`, `exec`, `extend`, `status`, `down`, plus `logs` (this agent's decisions from angband-authz).
- **First version:** the CLI talks to the Kubernetes API with the user's kubeconfig. It creates the StatefulSet and the `AgentGrant`, and runs commands through the `exec` subresource. The user needs the `agentgrant-admin` role.
- **Later:** a control-plane service that owns agent creation, so users don't need these rights directly. The CLI then talks to it.
- **Done when:** the spike's phase 9 tests pass using the CLI instead of `agent.sh`.

### Phase 7: next

**Plan:** [`plans/phase-7-next.md`](plans/phase-7-next.md) (decided 2026-12-05): 7a the agent image contract, 7b short-lived Job runs, 7c Gemini (the MVP is `claude` only), 7d forge triggers, 7e the production cluster. Orca is an agent image built in its own repository, `angband-orca` (`angband-harnesses` since 2026-12-28, [`plans/agent-images.md`](plans/agent-images.md)); **its plan 1 is done (2026-12-07):** the image, the profile `orca` on OrbStack, flows opening PRs (also in worktrees, several at once). **7a done (2026-12-05):** the agent image contract, version 1 ([`plans/phase-7a-image-contract.md`](plans/phase-7a-image-contract.md)). **7f done (2026-12-07):** the artifact cache, with real builds through it ([`plans/phase-7f-stage-2.md`](plans/phase-7f-stage-2.md)). **7d done (2026-12-08):** forge triggers: a labelled issue starts a run (7b's Jobs, built inside 7d) through `angband-controller`, polling GitHub, its rights narrowed by admission policies; the first triggered run on OrbStack opened a PR with Orca ([`plans/phase-7d-triggers.md`](plans/phase-7d-triggers.md), [guide page 13](docs/guide/13-triggers.md)). **Claude on a subscription, done (2026-12-07):** a person's subscription instead of federation, still behind a placeholder; `/login` in a pod was rejected ([`plans/claude-subscription.md`](plans/claude-subscription.md), [guide page 12](docs/guide/12-claude-subscription.md)). **7g done (2026-12-10):** users: a namespace per user that only they can drive, the Anthropic credential chosen apart from the profile, personal secrets (each user's own subscription), each user's own decisions through `angband-logs`, and triggered runs that act as the label's author; on OrbStack, you as the first user, with `claude` on your own subscription in your namespace ([`plans/phase-7g-users.md`](plans/phase-7g-users.md), [guide page 14](docs/guide/14-users.md)).

**The MVP is done (2026-12-07): "it works on my machine."** A person drives per-repo agents (`claude`, or Orca) through the CLI on OrbStack, with the real GitHub, Anthropic and Maven Central, and the same stack passes on kind against fakes in CI. Not in it: unattended runs (7d), a second harness (7c), a cloud cluster (7e).

The topics:
- Orca (JVM truststore, Orca image, short-lived Jobs using the same `AgentGrant`);
- forge triggers;
- the other harnesses (`codex`, `opencode`, `pi`, `gemini`);
- the production cluster, with a perimeter firewall as the outer layer.

### Phase 8: the Angband API, a thin CLI and a web UI

**Plan:** [`plans/phase-8-api-and-web.md`](plans/phase-8-api-and-web.md) (proposed 2026-12-11). This is the control-plane service phase 6 put off until later.

- **`angband-api`**, in Go, in the cluster, does what the CLI does today. It's described by one OpenAPI file and uses Angband's vocabulary only, with no Kubernetes concepts. It impersonates the caller, so Kubernetes RBAC stays the boundary. Login goes through GitHub.
- **The Go CLI becomes a thin client** of the API. A Zig CLI may follow (open).
- **Then, once the API matches the current CLI:** users become objects, people sign up (approval, write-only personal secrets), and repositories are declared through the API, with their own triggers. The API is the front door: what comes later is added to it first.
- **GitHub is the source of trust for repositories** (decision 33): access on GitHub decides which repositories someone's agent may reach, checked by the API at each start; the catalog's hand-kept lists go.
- **`angband-web`**, a module of this repository (`web/`): a ZIO backend and a Laminar frontend, whose Tapir client of the API is checked against the same OpenAPI file. Signing in and registering come first: a registration is in its own database, and the user is created when an admin approves it. The browser talks only to the web backend, never to the API.

## The CLI's language

**Proposed: Go.** Zig was suggested as an alternative. Here is the comparison:

| | Go | Zig |
|---|---|---|
| Kubernetes API | `client-go`: kubeconfig, auth plugins (`exec`, OIDC), watch, `exec` over WebSocket | no mature client; we'd write kubeconfig parsing, auth plugins and the exec stream protocol ourselves |
| `AgentGrant` types | shared with angband-authz and the tests (one module) | duplicated, and kept in sync by hand or by code generation |
| Language stability | stable, with a compatibility promise | pre-1.0: releases still break code and the standard library |
| Single static binary, cross-compiled | yes | yes (Zig's strength) |
| Start-up time and binary size | ~10 ms, ~30–50 MB | faster and much smaller |
| Team cost | one language for the platform | a second language and toolchain |

Zig's advantages, a small binary and fast start-up, matter little for a command people run a few times an hour. The cost is rebuilding what `client-go` already provides, the part most likely to have security bugs (credentials, TLS, auth plugins).

**When Zig would fit better:** once the control-plane service exists (phase 6, "later"), the CLI becomes a thin client of one HTTP API and no longer needs the Kubernetes API. A Zig CLI could then be written against that API without the costs above. Keeping that API small and documented keeps the option open.

## Open decisions

| # | Decision | Proposed | Decided in |
|---|----------|----------|------------|
| 1 | The CLI's language | **Decided:** Go now; Zig possible for a thin client later, open again once phase 8's API is stable | phase 6, phase 8 |
| 2 | Packaging | One Helm chart for Angband, upstream charts for the rest | phase 1 |
| 3 | Istio gateway install | **Decided:** in the Angband chart, through gateway injection; istiod via `istioctl`, outside ArgoCD | phase 1 |
| 4 | Secret store | External Secrets Operator + Vault or a cloud secret manager | phase 3 |
| 5 | CI cluster | kind (its default kindnet enforces NetworkPolicy, checked in phase 1), or k3d | phase 5 |
| 6 | Image registry | GHCR | phase 0 |
| 7 | Production target | **Decided (2026-12-05):** Scaleway Kapsule to test on; every vendor supported (only Kubernetes and stable Istio APIs in the core, vendor specifics in values). **2026-12-16:** then Clever Cloud, AWS and Google, each supported once the guide has run there | phase 7 |
| 8 | Observability beyond metrics | Optional: Grafana first; Loki and Tempo only if their storage and secret-safety questions are answered | phase 4b, if taken up |
