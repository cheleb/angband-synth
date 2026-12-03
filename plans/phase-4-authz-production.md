# Phase 4: angband-authz for production

**Status: done (2026-12-03), pending review.** Part of [`PLAN.md`](../PLAN.md).

## Goal

angband-authz runs like a production service:
- **several replicas**, so losing one fails no request;
- **one writer** of AgentGrant status, chosen by leader election, while every replica keeps making decisions;
- **metrics** for decisions, leaks, token mints and caches, emitted with **OpenTelemetry** (OTLP), so the backend is replaceable, and **alerts** on leaks, rising denials and mint failures;
- **the GitHub App's private key never leaves the store:** OpenBao's Transit engine signs the App's JWTs, so angband-authz holds no key (moved here by phase 3, decision 6).

## What exists today (checked 2026-12-03)

- **One replica** (`templates/authz.yaml`), with resource requests and limits already set (`authz.resources`), a gRPC readiness probe, and no PodDisruptionBudget.
- **Shutdown:** on SIGTERM, `GracefulStop` at once: new connections are refused while Envoy may still send checks to the pod until its endpoint list catches up. Envoy then fails closed (no `failOpen` in the mesh settings), so **those requests are denied**. This needs a drain delay before stopping.
- **Status writes:** every replica would write AgentGrant `status` (`StatusWriter.Sync`). With two, they'd race (conflicts, double writes).
- **Catalog reload:** already done. angband-authz watches the ConfigMap and swaps the catalog on change, keeping the previous one if the new one is invalid; since phase 3 it also reloads changed values. **This PLAN.md item needs no work.**
- **Token caches are per replica:** with two replicas, each mints its own App and federation tokens (twice the mints, still far below GitHub's and Anthropic's limits).
- **No metrics, no telemetry pipeline:** no collector, no Prometheus, none of their CRDs. Logs are the only signal.
- **The App key:** `GITHUB_APP_PRIVATE_KEY` is a value in the store, copied into `angband-real-secrets`, parsed by angband-authz (`appJWT`, RS256). GitHub only issues App keys itself (no uploaded public key), so the key must be **imported** into Transit, not generated there.
- Newest: kube-prometheus-stack chart **94.4.1** (Prometheus Operator v0.95.2, Prometheus v3.16.0 with a built-in OTLP receiver); opentelemetry-collector chart **0.184.1** (collector 0.166.0).

## Decisions

| # | Question | Proposal |
|---|----------|----------|
| 1 | **Where metrics go** | **Decided (revised 2026-12-03):** **OpenTelemetry first, Prometheus included but replaceable.** angband-authz uses the OpenTelemetry SDK and pushes OTLP to an endpoint set in the chart (`metrics.otlpEndpoint`); it exposes no `/metrics`. By default an **OpenTelemetry Collector** forwards to **Prometheus** (its OTLP receiver), which evaluates the Angband alerts (a `PrometheusRule` in the chart, `metrics.prometheusRule`) and sends them to **Alertmanager**. All three are installed by you with `helm` (namespace `monitoring`; [`deploy/monitoring/README.md`](../deploy/monitoring/README.md)). In a company that runs Datadog (or another backend), only the collector's exporter or the OTLP endpoint changes, the `PrometheusRule` is turned off, and the alerts are recreated from their backend-neutral description in the guide. On OrbStack, alerts are checked firing in Prometheus and Alertmanager (no receiver: nobody is paged). Why OTel: the backend stays a per-cluster choice, the same SDK carries traces later (phase 4b), and the collector is a place to drop attributes before anything is stored. |
| 2 | **What "killing a replica fails no request" covers** | **Decided:** **A normal pod deletion or eviction** (SIGTERM: drained, then stopped): **zero failed requests**, the "done when". **A crash** (SIGKILL, a node gone) is measured and documented, not promised: checks in flight on that replica fail closed (denied), and Envoy has no retry for ext_authz. |
| 3 | **The App key in Transit** | **Decided:** **Imported once, not exportable**, at `transit/keys/github-app-<env>`. angband-authz logs in to OpenBao with its own ServiceAccount (Kubernetes auth, audience `openbao`) and may only call `transit/sign/github-app-<env>`. **The `.pem` file is deleted from the laptop and `GITHUB_APP_PRIVATE_KEY` from the store** once a token is minted through Transit: the key then exists only inside OpenBao (and its backups). A key rotation imports a new key version; Transit signs with the newest. |
| 4 | **Replicas** | **Decided:** **2 by default, with a PodDisruptionBudget (`minAvailable: 1`)** and a preferred spread across nodes. One node on OrbStack and kind, so the spread is a preference, not a rule. |

## What is where

| Piece | Owner | Where it's defined |
|---|---|---|
| The OpenTelemetry Collector, kube-prometheus-stack (namespace `monitoring`) | **you, with `helm`** | `deploy/monitoring/` (values for each, and the README) |
| angband-authz: replicas, PDB, drain, leader election (`Lease` and its Role), the OTLP endpoint and the egress rule to it, the `PrometheusRule` | ArgoCD | Angband chart |
| The Transit engine, the key `github-app-<env>`, angband-authz's store role and policy | **you**: `scripts/store.sh setup` (extended) and `scripts/store.sh import-app-key` | the store only |
| OpenBao's NetworkPolicy: angband-authz may reach it too | **you** (`helm upgrade` with the new values) | `deploy/secret-store/openbao.values.yaml` |
| The catalog: `signer: transit` on each `github-app` secret | manual, as today | the catalog |

The AppProject `angband` gains `policy/PodDisruptionBudget`, `coordination.k8s.io/Lease` and `monitoring.coreos.com/PrometheusRule`, all namespaced.

## Steps

Each step is a commit.

### 1. Several replicas, cleanly

- **Drain on SIGTERM:** set the gRPC health to `NOT_SERVING` (the readiness probe fails, the endpoint is removed), keep serving for a drain delay (default 10 s, `ANGBAND_DRAIN`), then `GracefulStop`. `terminationGracePeriodSeconds` covers it.
- **Leader election** for status writes (client-go `leaderelection`, a `Lease` `angband-authz-status`): only the leader runs `StatusWriter`; on becoming leader it re-syncs every AgentGrant. Decisions, informers and caches stay on every replica.
- Chart: `authz.replicas: 2`, a PodDisruptionBudget, a preferred anti-affinity, the Lease Role.
- Unit tests: the drain order (not serving first, then stop); only the leader writes status (fake clients, two electors).
- **Check:** on OrbStack, the loop running: delete one replica, then the other; drain an eviction through the PDB (`kubectl drain` is not possible on one node: an eviction call instead). **Zero failed requests.** Then a SIGKILL (`kubectl delete pod --grace-period=0 --force`): failures counted and recorded. AgentGrant status: written by one replica only (its log), and taken over when the leader is deleted.

**Result (2026-12-03, OrbStack):**
- light run (~10 checks/s, three agents): the leader deleted, the other deleted, the leader evicted through the PDB, a SIGKILL: every allowed request succeeded (507), every denied one stayed denied (no grant, host not allowed);
- heavy run (~60 checks/s, 10 parallel streams): 2 deletions, an eviction, 3 SIGKILLs. **22,125 requests, none refused by angband-authz** (no `UAEX` in the gateway's log). The only errors came from upstream: 8,907 × 429 from github.com (rate limit: my mistake to hammer it), 1 × 503 from httpbin, 14 s before the first disruption;
- the Lease changed hands at each loss of the leader; a probe AgentGrant was loaded by both replicas and its status written by the leader only.

### 2. Metrics, with OpenTelemetry

- angband-authz uses the OpenTelemetry Go SDK (metrics) and pushes OTLP/gRPC every 15 s to `metrics.otlpEndpoint` (by default the collector in `monitoring`). No endpoint set: no metrics, nothing else changes. The chart's NetworkPolicy allows that egress.
- Each replica reports its resource attributes (`service.name=angband-authz`, the pod name), so per-replica series exist without a scrape.
- Instruments (no secret, no placeholder value, no token in any attribute; agent names are bounded by the grants):
  - `angband_authz_decisions` (counter) `{decision, reason}`: allow; deny by reason (no grant, host not allowed, unknown placeholder, leak, secret unavailable, expired grant…);
  - `angband_authz_leaks` (counter) `{secret}`: a real value or placeholder sent to a host it's not for;
  - `angband_authz_mints` (counter) `{source, result}` and `angband_authz_mint_duration` (histogram, seconds) `{source}`;
  - `angband_authz_token_cache` (counter) `{source, result}` (hit, miss);
  - `angband_authz_grants` (gauge) `{state}` (accepted, rejected, expired);
  - `angband_authz_values_reloads`, `angband_authz_catalog_loads` `{result}` (counters);
  - `angband_authz_up` (gauge, 1 while serving): the heartbeat. With push there's no failed scrape to alert on, so "down" means this series stopped arriving.
- Unit tests drive decisions through the existing test server and read an in-memory exporter (the OTel SDK's `ManualReader`); one test scans every exported attribute for the test secrets.
- **Check:** with the collector and Prometheus installed, the series appear in Prometheus and move as the suite runs; with the collector stopped, angband-authz keeps serving (export errors are logged, never fatal).

**Result (2026-12-03, OrbStack):**
- with no collector yet, each replica logged `metrics export failed` every 15 s and kept serving (requests 200);
- after the collector was installed, angband-authz's gRPC client took about a minute to resolve the new name (its retry backoff), then every series arrived, one per replica (`instance` = the pod);
- the series follow the traffic: allows, `no_grant` denials from the control agent, a GitHub App mint (0.52 s, a cache miss then a hit), a leak (`GITHUB_TOKEN`, `secret_wrong_host`); the label values Prometheus holds are only codes and catalog names.

### 3. Alerts

- `deploy/monitoring/` (written with this plan): the collector's and kube-prometheus-stack's values, and your install instructions. The collector accepts OTLP only from the egress namespace; Prometheus accepts connections only from the collector; the operator watches only `monitoring` and the egress namespace; Prometheus loads only rules labelled `angband.io/monitoring: "true"` in namespaces labelled `angband.io/egress: "true"`.
- The chart's `PrometheusRule` (`metrics.prometheusRule`, on by default):
  - **AngbandLeak:** any increase of the leak counter (critical, immediately);
  - **AngbandDenyRateHigh:** the deny ratio over 10 minutes above a threshold, and rising (warning);
  - **AngbandMintFailures:** mint failures for 5 minutes (warning);
  - **AngbandAuthzDown:** no `angband_authz_up` from any replica for 2 minutes (critical).
- The same four alerts described **independently of Prometheus** in `docs/guide/09-operations.md` (metric, condition, duration, severity, what to do), so they can be recreated as monitors in another backend.
- CI: `promtool check rules` and `promtool test rules` with sample series.
- **Check:** on OrbStack, a leak test (T11) makes AngbandLeak fire in Prometheus and reach Alertmanager; a wrong App installation makes AngbandMintFailures fire; both replicas scaled to 0 makes AngbandAuthzDown fire.

**Result (2026-12-03, OrbStack):**
- `promtool test rules`: 9 cases (a leak, a restarted replica, steady and rising deny rates, mint failures, a draining replica, a crash); a mutation (the "rising" clause removed) is caught. Part of `make chart`, so CI;
- **AngbandLeak**: one leak (a placeholder to the wrong host) → firing in Prometheus and active in Alertmanager **34 s** later;
- **AngbandMintFailures**: the App's installation ID set wrong in the catalog → pending at the first failure, firing at **5.5 min**; App requests denied meanwhile, 200 again after the restore;
- **AngbandAuthzDown**: both replicas scaled to 0 → requests denied (fail closed) from 15 s, firing at **91 s** (stopping replicas report `up` = 0), resolved 30 s after the replicas were back;
- AngbandDenyRateHigh needs an hour of history: covered by the promtool tests only.

### 4. The App key in Transit

- `scripts/store.sh`:
  - `setup` also enables Transit and creates angband-authz's role (bound to its ServiceAccount, audience `openbao`) with a policy allowing only `transit/sign/github-app-<env>` and reading that key's public part;
  - `import-app-key --env E FILE`: wraps the key with Transit's wrapping key (RSA-OAEP + AES key wrap, done locally with `openssl`) and imports it, not exportable; a second import adds a key version.
- OpenBao's NetworkPolicy also admits the egress namespace (angband-authz only, by label).
- angband-authz: a `Signer` interface. The local RSA signer stays (tests, clusters without a store); the Transit signer logs in with a projected ServiceAccount token (audience `openbao`), signs with `pkcs1v15` and SHA-256, and caches its store token. The catalog's `github-app` source gains `signer: {transit: {key: github-app-<env>}}` instead of `privateKey`. The key fingerprint in the mint log is the Transit key's public part, so the same `key` value identifies it.
- Unit tests: the Transit signer against a fake OpenBao (the JWT verifies with the public key; a 403 means "credential unavailable", never a crash).
- **Check, on OrbStack, the loop running:** import the key; switch the catalog; App tokens are minted through Transit (log); then `GITHUB_APP_PRIVATE_KEY` is removed from the store and the Secret, and you delete the `.pem`. A key rotation: a new key on GitHub, `import-app-key` again, the old key deleted on GitHub. Zero failed requests throughout.

**Result (2026-12-03, OrbStack, the loops running: 9,109 requests, all 200, 543 of them GitHub App calls):**
- tests: the key wrap against RFC 5649's vectors; the import ciphertext unwraps to the key; the Transit client against a fake store (token cached, renewed on expiry and after a 403) and against a real OpenBao 2.7.3 (an imported key signs, verifies with the original, isn't exportable; `import_version` and Transit signs with the newest); `store.sh` against a dev OpenBao (setup idempotent; the sign policy can sign and read its key only: no export, import, other key, other hash or KV);
- **the switch:** OpenBao's NetworkPolicy (helm upgrade, no restart), `setup`, `import-app-key` printed the fingerprint angband-authz was logging (`d434501e…`); the chart's `secretStore.transit.enabled`; the catalog's `signer.transit`: both replicas minted a new token within 22 s of the reload;
- **the proof:** `GITHUB_APP_PRIVATE_KEY` out of the synced keys (gone from the Secret), angband-authz restarted with a cold cache: App tokens still minted, same fingerprint. Then the store's KV copy and the `.pem` deleted;
- **a rotation:** a new key on GitHub, `import-app-key` (version 2), a cold restart: tokens minted with the new fingerprint (`b77bfed8…`); the old key deleted on GitHub.

**OrbStack suite (2026-12-03): 108/108.** One fewer than phase 3: the leak check of the App key's file has nothing to check now. Three suite fixes first: phase 8 and 8b restore the objects that were live (not the spike's manifests, which lacked the store egress); T40 reads where the App key is (`GH_APP_SIGNER`); T1b accepts the platform CA's name.

### 5. A fresh cluster

kind: the prerequisites (now with the collector and kube-prometheus-stack), the store with the App key imported into Transit, ArgoCD. The suite without 6b: expected 92/99 as before; the metrics and the alerts' rules loaded.


**Result (2026-12-03, kind `angband-p4`, from scratch): 91/98**, the same 7 federation failures as phase 3 (kind isn't registered with Anthropic); one test fewer: the App key file's leak check. The prerequisites, kube-prometheus-stack and the collector included, from a script that can run again; a new App key for kind imported straight into Transit (never in the store's KV or a Secret); the series from both replicas in Prometheus, the 5 rules loaded, nothing firing. As on OrbStack, the suite needs auto-sync paused (it removes policies and scales angband-authz to 0: self-heal puts them back) and `agent-spike-1` created first.
## Done when

- [x] Deleting or evicting either replica under load fails no request; a SIGKILL's effect is measured and recorded.
- [x] Only the leader writes AgentGrant status; a new leader takes over when it goes.
- [x] The metrics above arrive in Prometheus through the collector, carry no secret, and move as the suite runs; angband-authz is unaffected when the collector is down.
- [x] AngbandLeak, AngbandMintFailures and AngbandAuthzDown fire on OrbStack; `promtool test rules` passes in CI; the alerts are described backend-neutrally in the guide.
- [x] GitHub App tokens are signed by Transit; no App private key in the cluster's Secrets, in the store's KV, or on the laptop.
- [x] OrbStack: suite 108/108. kind: from scratch, 91/98 (federation only). One test fewer than planned: the App key file's leak check has nothing to check.
- [x] Docs: `docs/guide/03-angband-authz.md` (replicas, leader, metrics), `04-credential-sources.md` (Transit), `09-operations.md` (the alerts, backend-neutral; the key rotation; the monitoring prerequisite and how to use another backend); lessons in `docs/learnings.md`.

## Not in phase 4

- Envoy retrying a check after a crashed replica (decision 2): not available for ext_authz in Istio.
- Shared token caches between replicas.
- Paging (an Alertmanager receiver): yours to wire to your tools.
- Grafana dashboards, traces and logs through the collector: phase 4b (optional).
- A Datadog (or other) setup tested end to end: documented, not tested here.

## Risks

| Risk | Mitigation |
|---|---|
| The drain delay is shorter than the gateway's endpoint update | Measure the gap on OrbStack; the delay is a setting |
| A metric attribute leaks a secret or grows without bound | No value, placeholder or token in attributes, only fixed reasons and catalog names; a unit test scans every exported attribute for the test secrets |
| The telemetry pipeline down (collector or Prometheus) | angband-authz's export is fire-and-forget: errors logged, requests unaffected. AngbandAuthzDown fires, which is a false alarm for angband-authz but a real one for monitoring |
| Transit unavailable (store sealed) stops App tokens | Cached tokens keep working (about an hour); then App requests are denied with "credential unavailable", and AngbandMintFailures fires. The static and federated secrets are unaffected |
| Importing the key wrong leaves no copy to retry with | Delete the `.pem` only after a Transit-signed token works; until then the store still has it |
| kube-prometheus-stack's weight on a laptop cluster | Its optional parts off; resource requests small |
