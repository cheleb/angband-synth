# Phase 3: secret store

**Status: done (2026-12-03).** Part of [`PLAN.md`](../PLAN.md).

## Goal

The real values (the GitHub token, the Anthropic API key, the GitHub App's private key) live in a **secret store**, not in files on a laptop:
- the **External Secrets Operator** (ESO) copies them from the store into the Secret `angband-real-secrets` in the egress namespace, and nowhere else;
- **a value changed in the store reaches angband-authz with no restart and no failed request**;
- `load-secrets.sh` is no longer needed;
- if the store is down, running agents keep working on the last copied values.

## What exists today (checked 2026-12-02)

- `spike/secret-injection/scripts/load-secrets.sh` builds `angband-real-secrets` from files in `~/.config/angband-spike` (`--from-file`), with keys `GITHUB_TOKEN`, `ANTHROPIC_API_KEY` and `GITHUB_APP_PRIVATE_KEY`. Then it **restarts angband-authz**.
- angband-authz mounts the Secret at `/var/run/angband/secrets` (chart value `authz.realSecrets`). It reads the files **only when the catalog ConfigMap loads** (`ParseGrants` → `readValue`). So a changed file is used only after a catalog change or a restart. **This is a code change in this phase:** the plan in `PLAN.md` said angband-authz wouldn't change, but its "no manual restart" goal needs it.
- The GitHub App sources are already cached per key, so a new key gets its own token cache.
- The suite touches the Secret in four places:
  - T-leak checks (line 215) read values to compare them locally;
  - T40 checks the App key is present;
  - two tests remove a key with `load-secrets.sh --without …` and restore it (lines 410 and 526).
  With ESO in charge, a key removed by hand in the Secret would be copied back from the store. The test copy must remove and restore the key **in the store** instead.
- Newest releases:
  - External Secrets **v2.15.0** (helm chart 2.15.0);
  - OpenBao **v2.7.3** (chart `openbao` 0.30.8);
  - Vault **v2.2.2** (chart `vault` 0.35.0).

## Decisions

| # | Question | Decision |
|---|----------|----------|
| 1 | **Which store** | **Decided:** **OpenBao.** It's the open-source fork of Vault (MPL-2.0, Linux Foundation), with the same API, so ESO's `vault` provider and every Vault guide apply. Vault itself is under the BSL licence since 2023; it would work the same, the choice is about the licence. A cloud secret manager (AWS, GCP, Azure) is the production alternative, through the same ESO objects; there is none on OrbStack. |
| 2 | **Who installs the store and ESO** | **Decided:** **You, with `helm`, outside ArgoCD**, from `deploy/secret-store/README.md`, as for cert-manager. Both are cluster infrastructure (CRDs, webhooks, cluster-wide RBAC); the store also holds data that must survive a re-sync. |
| 3 | **How the store keeps its data on OrbStack** | **Decided:** **Standalone, on a persistent volume (Raft), sealed.** You initialise it once: one unseal key and the root token go to files under `~/.config/angband-store/` (mode 600), never printed. After a pod restart, you unseal with `scripts/store-unseal.sh` (it reads the key from the file). Rejected: **dev mode**, which loses every value on restart and runs with a known root token. Possible: OpenBao's **static auto-unseal** (the key in a Kubernetes Secret), more convenient but anyone who reads that Secret can unseal. |
| 4 | **How ESO proves who it is to the store** | **Decided:** **The store's Kubernetes auth method.** A ServiceAccount `angband-secrets` in the egress namespace, used by a **namespaced** `SecretStore` there. The store's role for it allows only reading `angband/<env>/*`. Rejected: a `ClusterSecretStore`, which any namespace could use; a store token in a Secret. |
| 5 | **How a new value reaches angband-authz** | **Decided:** **angband-authz notices that the mounted files changed and reloads the values, keeping the catalog and the token caches.** The kubelet swaps the whole directory at once (the `..data` link), so a check every 10 s for a new `..data` target is enough, with no extra library. Rejected: restarting the pod on change (Reloader), which breaks the in-memory caches and, with one replica, requests in flight. |
| 6 | **The GitHub App key in the store's signer** (Transit) | **Decided:** **Later, phase 4.** OpenBao's Transit engine can sign the App's JWT (RS256), so angband-authz would never hold the key. It's a code change in the App source, and best done with angband-authz's other production changes. In phase 3 the key is a value like the others. |

## What is where

| Piece | Owner | Where it's defined |
|---|---|---|
| OpenBao (namespace `openbao`), ESO (namespace `external-secrets`) | **you, with `helm`** | `deploy/secret-store/{openbao,external-secrets}.values.yaml`; versions and commands in `deploy/secret-store/README.md` |
| The store's setup: KV v2 engine `angband`, the Kubernetes auth method, the policy and role for ESO | **you**, once per cluster: `scripts/store-setup.sh` (with the root token from its file) | the script, idempotent |
| The real values, at `angband/<env>/real-values` (keys `GITHUB_TOKEN`, `ANTHROPIC_API_KEY`, `GITHUB_APP_PRIVATE_KEY`) | **you** (the credential owner): `scripts/store-put.sh <key> <file>` | the store only, never git |
| The `SecretStore`, the `ExternalSecret` `angband-real-secrets`, the ServiceAccount `angband-secrets` | ArgoCD | Angband chart, `templates/secret-store.yaml` (values `secretStore.*`) |
| The Secret `angband-real-secrets` | ESO | made from the `ExternalSecret`; never edited by hand |

The values travel from a file on your laptop into the store, through `bao kv put … key=@file`. They are never on a command line, never printed, never in git. The store's port is reached through `kubectl port-forward`; its TLS is the store's own (decided in step 1).

The AppProject `angband` gains two namespaced kinds:
- `external-secrets.io/SecretStore`;
- `external-secrets.io/ExternalSecret`.

## Steps

Each step is a commit.

### 1. The store and ESO prerequisites, and your install instructions

- `deploy/secret-store/`:
  - `openbao.values.yaml`: standalone, Raft storage on a PVC, the UI off, the injector off (Angband doesn't use it);
  - `external-secrets.values.yaml`: CRDs installed and kept, the webhook and cert controller on;
  - **`README.md`: your instructions.** The exact commands, in order, each followed by what to check:
    1. `helm install openbao …`;
    2. `scripts/store-init.sh`: initialise and unseal, the key and root token written to files, never printed;
    3. `scripts/store-setup.sh`: the KV engine, the Kubernetes auth method, ESO's policy and role;
    4. `helm install external-secrets …`;
    5. `scripts/store-put.sh` once per value;
    6. `scripts/check-prereqs.sh`.

    It also covers unsealing after a restart, backing up the store (a Raft snapshot), and upgrades.
- **The prerequisite check** gains:
  - the store is ready, initialised and **unsealed**;
  - ESO's three deployments are ready;
  - each expected key exists at `angband/<env>/real-values`. It checks names only: the check never reads a value (a policy that can list but not read).
- **Check:** passes on OrbStack after the install; fails for each missing piece (sealed store, missing key), naming it.

### 2. angband-authz reloads changed values

- `internal/authz`: a watcher on the secrets directory. When `..data` points somewhere new, it parses the current catalog again with the new values and swaps the policy, as a catalog change does. A value that's now missing marks its secret unavailable, as today.
- It logs `secret values reloaded` with the changed key names, never values.
- Unit tests with a fake directory written the kubelet's way (a new timestamped directory, then the `..data` link swapped): a changed value is used; the token caches of unchanged App keys survive; a half-written directory is never read.
- **Check:** on OrbStack, still with `load-secrets.sh`: change a value with `kubectl create secret … --dry-run | kubectl apply` (no restart); within about 2 minutes, angband-authz logs the reload and serves the new value. No failed request in the loop.

### 3. The chart: the SecretStore and the ExternalSecret

- `templates/secret-store.yaml`, gated by `secretStore.enabled`:
  - the ServiceAccount `angband-secrets`;
  - the `SecretStore` (provider `vault`, the store's address, the KV path, Kubernetes auth with that ServiceAccount and the role);
  - the `ExternalSecret` `angband-real-secrets`: target the Secret of that name, `creationPolicy: Owner`, `deletionPolicy: Retain`, refresh every 1 minute, one entry per key.
- Values: `secretStore.{enabled, address, path, role, refreshInterval, keys}`; `deploy/values/orbstack.yaml` and `kind.yaml` set them.
- The NetworkPolicy story: ESO runs in its own namespace and writes the Secret through the API server, so the egress namespace's policies don't change. The store's namespace is yours.
- CI: kubeconform validates the new kinds (the CRDs catalog has ESO's schemas; to be checked); the chart test checks the `ExternalSecret`'s keys match the catalog's `GITHUB_APP_PRIVATE_KEY` and the file-sourced secrets.

### 4. Takeover on OrbStack

- `angband-real-secrets` exists, made by hand. ESO with `creationPolicy: Owner` takes over an existing Secret only if allowed (`creationPolicy: Merge` first, or deleting it at the right time): the exact path is checked against ESO 2.15 before the commit. The goal: **at no moment is the Secret missing a key**, so angband-authz never marks a secret unavailable.
- The loop runs throughout; angband-authz's log must show no `secret unavailable`.
- Afterwards: the Secret's owner is the `ExternalSecret`; `load-secrets.sh` is retired (the guide says so; the frozen spike keeps its copy).
- The suite runs through the test copy, where the two `--without` tests remove and restore the key **in the store**, then force a refresh (`force-sync` annotation). Expected **109/109**.

### 5. Rotation and outage, under load

With the loop running:
1. **Rotate a static value:** `store-put.sh GITHUB_TOKEN <file with a second token>`. Within the refresh interval plus the kubelet's delay, angband-authz logs the reload, and requests carry the new token (checked locally by its hash in the log, not the value). Zero failed requests. Then rotate back.
2. **Rotate the GitHub App key:** a second key made on GitHub (two can be active), put in the store; App tokens are minted with it (a new cache); the old key deleted on GitHub afterwards. Zero failed requests.
3. **The store down:** scale OpenBao to 0 (or seal it). Agents keep working on the copied values; the `ExternalSecret` turns not-Ready, and the prerequisite check says so. Back up: it recovers alone (sealed: after `store-unseal.sh`).
4. **ESO down:** the same; nothing changes for agents.

### 6. A fresh cluster

kind, from scratch: the prerequisites from the README (Istio, cert-manager, the store, ESO), the values put with `store-put.sh`, ArgoCD, nothing else by hand. The suite without 6b: expected **92/99**, the same 7 federation tests as before.

## Done when

- [x] `deploy/secret-store/README.md`: you installed from it, on OrbStack and kind, without other help.
- [x] The prerequisite check passes, and names each missing piece, including a sealed store and a missing key.
- [x] angband-authz reloads changed values with no restart; unit tests cover the kubelet's directory swap.
- [x] CI renders and validates both values files with the new kinds.
- [x] OrbStack: taken over with no `secret unavailable` and no failed request; the suite 109/109; no `load-secrets.sh`.
- [x] A static value and the App key rotated in the store under load: zero failed requests, no restart.
- [x] The store down, then ESO down: agents unaffected; both reported; both recover.
- [x] kind: from git plus the prerequisites and `store-put.sh` only; the suite passes except federation.
- [x] Docs:
  - `docs/guide/04-credential-sources.md` (where values come from) and `09-operations.md` (setup order, rotating a value, unsealing, backups);
  - lessons in `docs/learnings.md`.

## Changed during implementation

- **One store entry per value** (`angband/<env>/<KEY>`, field `value`) instead of one `real-values` entry with three keys: each value has its own versions, and key names can be listed without reading values.
- **One script, `scripts/store.sh`** (`init`, `unseal`, `setup`, `put`, `status`), instead of four. It uses the store's HTTP API through a port-forward, so no `bao` CLI is needed on the laptop.
- **The store's TLS:** its own CA (`angband-store-ca`, cert-manager), copied into the egress namespace by a second trust-manager `Bundle`. trust-manager's namespaces grew to include the egress namespace (ConfigMaps only).
- **External Secrets without its cert controller** (it reads every Secret in the cluster) and scoped to the egress namespace; cert-manager makes its webhook certificate.
- **`creationPolicy: Orphan`, not `Owner`:** with `Owner`, deleting the ExternalSecret deleted the Secret despite `deletionPolicy: Retain` (tested on a probe). `Orphan` still adopts the existing Secret, so the takeover was one commit.
- **The prerequisite check doesn't talk to the store:** OpenBao's readiness means unsealed; the ExternalSecret's refresh time (stale after 5 minutes) and the Secret's key names cover the rest.
- **The suite needed no change:** the two tests that remove a key (T37b, T48) are opt-in.
- **angband-authz logs the App key's fingerprint** on each mint, to see a key rotation.

## Results (2026-12-03)

| Check | Result |
|---|---|
| Install from the README | OrbStack and kind; `check-prereqs` all OK on both (kind: 18 OK lines) |
| External Secrets' rights | Secrets in the egress namespace only; none cluster-wide; no ClusterSecretStore |
| Unit tests | the watcher with kubelet-style swaps (identical swap ignored, half-written directory ignored, removed and added keys); the prerequisite checks (sealed, stale, missing key, unscoped, cert controller present); the chart (the ExternalSecret writes the Secret angband-authz mounts) |
| Reload without restart (step 2, before the store) | change noticed in 67 s; 1,248 requests, 0 failures |
| OrbStack takeover | one commit; identical bytes, so angband-authz saw no change; 1,646 requests, 0 failures; suite **109/109** |
| `GITHUB_TOKEN` rotated in the store, and back | used by requests ~70 s and ~40 s after `put`; 1,250 requests, 0 failures, no restart |
| GitHub App key rotated | new key (by fingerprint) in use ~110 s after `put`; old key deleted on GitHub; a cold restart minted with the new key; 2,254 requests, 0 failures |
| Store restarted (sealed) | agents unaffected; ExternalSecret and `check-prereqs` reported it; recovered alone after `store.sh unseal` |
| External Secrets' controller stopped | agents unaffected; `check-prereqs` reported it (and now a stale refresh too) |
| kind, fresh | from git plus the prerequisites and `store.sh` only; suite **92/99**, the same 7 federation tests as phases 1 and 2 |

## Not in phase 3

- The GitHub App key signed by the store's Transit engine: phase 4 (decision 6).
- The CA key in the store's PKI engine: possible later, behind the same `ClusterIssuer` name (phase 2, decision 2).
- High availability for the store (several Raft nodes), auto-unseal by a cloud KMS: production platform work.
- The catalog stays manual while it holds private IDs.

## Risks

| Risk | Mitigation |
|---|---|
| The takeover briefly leaves a key missing, and angband-authz marks a secret unavailable | Check ESO's takeover behaviour first; watch the log for `secret unavailable` during it |
| A sealed store after a laptop restart, unnoticed | Agents keep working on the copied values; the prerequisite check and the `ExternalSecret` status report it; `store-unseal.sh` is one command |
| The unseal key and root token on the laptop | Mode 600 files outside the repo, never printed; the root token is used only by `store-setup.sh`, and you may revoke it afterwards (a new one can be made from the unseal key) |
| The watcher reads a half-written directory | It reads only through `..data`, which the kubelet swaps last; tested |
| ESO's refresh adds load on the store | One read per minute per environment; negligible |
