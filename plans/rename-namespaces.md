# Leaving the spike's namespace names

**Status: proposed (2026-12-07).** Asked for before 7f stage 2.

## Goal

OrbStack, kind and the e2e tests run Angband in the namespaces **`angband-agents`** and **`angband-egress`**, the
chart's defaults, instead of the spike's `angband-spike` and `angband-spike-egress`. Every environment then looks like
production, and `angband` needs no `-n` on OrbStack: the CLI's default namespace is `angband-agents`.

Not renamed: the test repository and its organization (`AngbandSpike/angband-spike`), and history (below).

## What exists (checked 2026-12-07)

- **The chart already defaults to the new names.** `deploy/values/orbstack.yaml`, `kind.yaml` and `e2e.yaml` override
  them with the spike's, "so the frozen spike suite runs unchanged" and the Istio overlay applies as written.
- **Outside the chart, the names appear in** 47 files outside `spike/` (52 occurrences; some are the test repository's
  name, `angband-spike`, which stays):
  - **cluster set-up, applied by hand:**
    - the Istio overlay (`deploy/istio/overlay.yaml`: the address of angband-authz, for the `ext_authz` provider);
    - trust-manager's `app.targetNamespaces` (a `helm upgrade`);
    - the monitoring values (`searchNamespace`, `additional`);
    - the ArgoCD Applications (`render-argocd.sh` fills in the egress namespace).
  - **The secret store:** OpenBao's Kubernetes roles are bound to the egress namespace (`store.sh setup
    --egress-namespace`).
  - **The catalog:** applied by hand from `spike/secret-injection/manifests/43-grants.yaml`, whose `namespace` is
    written in the file. The frozen `spike/` folder is still the live catalog's source.
  - **Outside the cluster:** Anthropic's federation rule matches angband-authz's ServiceAccount exactly:
    `system:serviceaccount:angband-spike-egress:angband-authz`.
  - **The tests:**
    - `test/e2e` (`setup.sh`, `env_test.go`, the manifests), which also runs on OrbStack as stage 2 (`make e2e-real`);
    - unit-test fixtures;
    - angband-authz's defaults (`cmd/angband-authz/main.go`, which the chart always overrides).
  - **Live docs:** the guide, the cheatsheet, `babystep.md`, the READMEs under `deploy/`, the scripts' usage lines.
- **OrbStack runs no agent now.** Five old AgentGrants (`spike-1`, `spike-3` to `spike-6`) remain from the spike's
  suite, with no pods.
- **The AppProject allows `angband-*`**, so the new names need no change there.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **Which environments** | **All three at once:** OrbStack, kind and e2e. The Istio overlay is shared, and the e2e suite runs on both kind and OrbStack, so the names can't differ between them. |
| 2 | **What is renamed in the repo** | Everything live: values, overlay, monitoring values, scripts, tests and fixtures, angband-authz's defaults, live docs. **Not** history: `plans/`, `specs/`, `docs/learnings.md`, `spike/`. They describe what was true then. The test repository `AngbandSpike/angband-spike` and the local `~/.config/angband-spike/` (stage 2's credentials) keep their names. |
| 3 | **The catalog leaves `spike/`** | `43-grants.yaml` moves to `deploy/catalog/grants.yaml`, with the egress namespace filled in like the ArgoCD Applications'. `render-grants.sh` moves to `scripts/`. Its two private files (`wif.env`, `github-app.env`, git-ignored) move to `~/.config/angband-catalog/<kube context>/` (mode 600), like the store's keys. The catalog stays applied by hand while it holds private IDs. |
| 4 | **The spike's own suite** | **Retired on OrbStack.** It can't run against the new names, and the e2e suite covers it since phase 5. It stays in `spike/`, frozen, as history. The two spike scripts still in use without naming a namespace (`netpol-probe.sh`, `wif-rotate-jwks.sh`) stay where they are. |
| 5 | **Federation at Anthropic** | **Edit the rule's subject** to `system:serviceaccount:angband-egress:angband-authz` in Anthropic's Console, at the switch (step 3). Federated tokens fail between the switch and the edit, which is acceptable with no agent running. The other way, with no gap, needs a second rule and a new rule ID in the catalog: more steps for nothing here. |
| 6 | **The migration on OrbStack** | **A planned outage,** with no agent running: deploy to the new namespaces, check, then delete the old ones. The cache starts empty: its volume is in the old namespace. The CA and its rotation don't move: they live in `cert-manager`. |
| 7 | **The old namespaces** | **Deleted at the end,** with their contents (the old grants, the cache's volume, the ExternalSecrets' copies). The chart never deletes a namespace (`Delete=false`), so this is by hand, after the checks. |

## Steps

1. **The repository (one PR):** the renames (decision 2) and the catalog's move (decision 3). CI's e2e run on kind
   proves the new names. Not merged until step 2 is ready: merging deploys to OrbStack.
2. **OrbStack, before the merge (with you):**
   1. ArgoCD's auto-sync paused (the cheatsheet's row).
   2. The store: `store.sh setup --env orbstack --egress-namespace angband-egress`. It rebinds the roles; the keys and
      the Transit key don't change.
   3. trust-manager: `helm upgrade … --set 'app.targetNamespaces={angband-spike,angband-agents}'`, both names during
      the move.
   4. Istio: `istioctl install` with the new overlay.
   5. Monitoring: `helm upgrade` with the new values.
3. **The switch:**
   1. merge;
   2. `render-argocd.sh orbstack | kubectl apply -f -` (the Applications' egress namespace);
   3. resume the sync: ArgoCD creates the new namespaces and deploys there;
   4. apply the catalog with the moved script;
   5. edit the federation rule (decision 5, yours).
4. **The checks:**
   - `check-prereqs.sh` with the new names;
   - `angband up` (no `-n`), `check`, a `claude` call through federation, a GitHub push, a fetch through the cache;
   - then `make e2e-real`, stage 2.
5. **The end:**
   - delete `angband-spike` and `angband-spike-egress`;
   - trust-manager back to `{angband-agents}` only;
   - a lesson in `docs/learnings.md`.

## Done when

- [ ] CI's e2e passes on kind with the new names.
- [ ] On OrbStack, an agent started without `-n` reaches GitHub (App token) and Anthropic (federation), and a fetch
      goes through the cache.
- [ ] `make e2e-real` passes on OrbStack.
- [ ] No namespace named `angband-spike*` remains, and nothing live in the repo names one.
