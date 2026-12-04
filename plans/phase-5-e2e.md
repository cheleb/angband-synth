# Phase 5: end-to-end tests in Go

**Status: decided (2026-12-04): every proposal accepted.** Part of [`PLAN.md`](../PLAN.md).

## Goal

The spike's suite (`spike/secret-injection/tests.sh`, 108 checks on OrbStack) becomes Go tests in `test/e2e/`, in two stages:
- **Stage 1, in every PR:** a disposable kind cluster in GitHub Actions, everything Angband needs installed the documented way, and **fake upstreams** (GitHub, Anthropic, an echo host) behind a test CA. No real account, no real secret.
- **Stage 2, on demand:** the same tests against the real GitHub and Anthropic, on a cluster that already has the credentials (OrbStack today).

The rules of [`docs/guide/08-testing.md`](../docs/guide/08-testing.md) become helpers that every test must go through: a before/after control, the deny reason read from angband-authz's log, non-empty evidence, structured logs parsed as JSON, secrets compared locally.

## What exists today (checked 2026-12-04)

- **The suite:** 11 phases in bash (1–9, 6a/6b, 8b), 108 checks on OrbStack, 91/98 on kind (the rest need federation, which needs a public issuer). It reaches real hosts: `api.github.com` (23 requests), `github.com`, `api.anthropic.com`, `httpbin.org` (header echo for leak tests), `expired.badssl.com` (a bad certificate), `example.com` (not on any list).
- **kind 0.33** enforces NetworkPolicy with its default network plugin: phase 8's policy checks passed on kind in phase 4.
- **How the gateway reaches an upstream:** a `ServiceEntry` per `providers[]` host (DNS resolution, so the real address), and a `DestinationRule` that starts TLS with the host as SNI and checks the certificate against the system's roots. angband-authz mints tokens through the gateway's pass-through listener (8444) and checks the provider's certificate itself, also against the system's roots.
- **CI** (`.github/workflows/ci.yml`): lint, unit and envtest, verify, vuln, secrets, chart (render and kubeconform), image. No cluster.

## Decisions

| # | Question | Decision |
|---|----------|----------|
| 1 | **The CI cluster** | **Decided:** **kind** (pinned version and node image), one node, its default network plugin. The **first test is the NetworkPolicy probe** (a pod that can reach another until a policy denies it): if the cluster doesn't enforce policies, the run stops there instead of passing the lockdown tests for the wrong reason. |
| 2 | **How Angband is installed in CI** | **Decided:** **The documented way**, scripted once in `test/e2e/setup.sh`: `istioctl install` with `deploy/istio/overlay.yaml`, cert-manager and trust-manager with their values, `rotate-ca.sh init`, OpenBao (`store.sh init`/`setup`) and External Secrets, then the Angband chart with **`helm install`** and `deploy/values/e2e.yaml`. **Not ArgoCD:** it isn't under test here (the chart tests render its manifests), and it would add minutes. **No monitoring** in stage 1 (`telemetry.otlpEndpoint` empty): its own checks stay in `check-prereqs` and the chart tests. The same script builds a local kind cluster, so a failure in CI can be replayed on a laptop. |
| 3 | **The fake upstreams** | **Decided:** **One small Go program**, `cmd/angband-fake-upstream` (a test image, never in a real values file), serving four names with certificates from a **test CA** (a cert-manager Issuer of its own, not Angband's CA): <br>• `api.github.com` / `github.com`: the REST calls the suite makes (`/zen`, `/user`, `/repos/…`, issues), checking the token it was configured with; `/app/installations/{id}/access_tokens`, which **verifies the App JWT** (RS256, the App's public key) and returns a scoped installation token; <br>• `api.anthropic.com`: `/v1/models` checking `x-api-key`, and the federation token exchange, which **verifies the pod's projected token** against the cluster's own JWKS (so stage 1 tests federation too, which kind couldn't do against the real Anthropic); <br>• an **echo host** (replacing `httpbin.org`): returns the request's headers, for the leak tests; <br>• an **expired certificate** on a fifth name (replacing `expired.badssl.com`). <br>The credentials are values generated per run (a fake PAT, API key, App key): not secrets, but the leak detector, its control and the store path work on them exactly as on real ones. |
| 4 | **Pointing Angband at the fakes** | **Decided:** **One chart block, off by default:** `testUpstreams: {enabled, address, caSecret}`. When on: each provider's `ServiceEntry` gets the fake's Service as its endpoint (the host name and SNI stay the real ones), its `DestinationRule` trusts the test CA (`credentialName`), angband-authz trusts it for token endpoints (`ANGBAND_EXTRA_ROOTS`, a file of extra roots, read at start-up), and the gateway's NetworkPolicy allows the fake's namespace. A chart test fails if any `deploy/values/*.yaml` other than `e2e.yaml` turns it on. |
| 5 | **Shape of the Go tests** | **Decided:** `test/e2e/`, build tag `e2e` (`go test -tags e2e ./test/e2e/`, also `make e2e`). One file per spike phase, test names keep the spike's IDs (`TestPhase5/T16a_logs_no_token`) so the guide's references still lead somewhere. Shared helpers, which **every** test uses: <br>• `Exec` in a pod (client-go, no shelling out to kubectl); <br>• `ExpectDeny(t, resp, reason)`: the body starts with `angband-authz:` **and** angband-authz's log has that `reason` for this request (rule 3 and 6); <br>• `Control(t, before, after)`: a negative check passes only if its "before" run passed (rule 1); <br>• `Evidence(t, s)`: fails on an empty or truncated capture (rule 4); <br>• logs read from every pod by label, decoded as JSON (rule 5); <br>• `Leaks(r)`: the detector, which refuses an empty pattern and runs its control first (rule 2). |
| 6 | **What moves to Go** | **Decided:** **Every check of the suite**, with three exceptions run in **stage 2 only**: the `claude` harness run (6a: it needs the real model), the real upstream's certificate issuer (T69's "GitHub's own certificate") and anything that depends on GitHub's quota. The opt-in checks that delete a key in the store (T37b, T48) become normal tests, since stage 1's store is disposable. |
| 7 | **Stage 2: where it runs** | **Decided:** **On demand, from your laptop, against OrbStack** (`make e2e-real`): the same Go tests with `-real`, which skips `testUpstreams` and uses the cluster's existing grants, store and keys. **Not in GitHub's CI**, unlike `PLAN.md`'s first idea: that would mean copying the PAT, the Anthropic key and, worse, the **GitHub App key** into GitHub's secrets, when phase 4 just made Transit its only home; and federation needs a cluster whose JWKS Anthropic knows, which a fresh CI cluster isn't. Revisit if a self-hosted runner with its own store appears. |
| 8 | **When `tests.sh` retires** | **Decided:** When stage 2 on OrbStack passes **as many checks as the suite** (108), the docs (`08-testing.md`, the READMEs) point at `make e2e` / `make e2e-real`, and `tests.sh` stays in the frozen `spike/` as history, no longer maintained. Until then, both run. |
| 9 | **The mutation check** | **Decided:** Once by hand, recorded in this plan: stage 1 with the **NetworkPolicies removed** (`networkPolicies.enabled=false`) must fail, on the probe and on phase 8's lockdown checks; a second one with angband-authz's leak check disabled by a test-only flag must fail the leak tests. Not on every PR (it would double the time). |
| 10 | **Is the e2e job required for merging** | **Decided:** **Not at first:** it runs on every PR, and becomes a required check after a week of green runs, so a flaky start doesn't block other work. Time budget **15 minutes**; if it's over, the first cut is building images in parallel and caching kind's node image, not dropping tests. |

## What is where

| Piece | Owner | Where |
|---|---|---|
| The e2e tests, the helpers, `setup.sh`, the fake upstream | the repo | `test/e2e/`, `cmd/angband-fake-upstream/` |
| `testUpstreams`, `deploy/values/e2e.yaml` | the chart | `deploy/charts/angband/` (off in every other values file) |
| The CI job | the repo | `.github/workflows/ci.yml` (`e2e`) |
| Stage 2 on OrbStack | **you run `make e2e-real`** (it pauses nothing itself: auto-sync paused first, as for the suite) | your laptop |

## Steps

### 1. The fake upstream and the chart switch
- `cmd/angband-fake-upstream` with unit tests (App JWT verification, federation token verification against a JWKS, the echo).
- `testUpstreams` in the chart, `deploy/values/e2e.yaml`, the chart test that it's off everywhere else; `ANGBAND_EXTRA_ROOTS` in angband-authz.
- **Check:** on a local kind cluster built by `setup.sh`, a request from an agent pod to `api.github.com` gets the fake's answer with the real token substituted; `example.com` is still refused.

### 2. The harness and phases 1–3
- The helpers of decision 5, each with a unit test where it can have one (the leak detector's empty-pattern refusal, the deny parser).
- Phases 1–3 ported (TLS through the gateway, lockdown with the probe first, header substitution).
- **Check:** each ported negative test fails when its control is taken away (the before run), as the guide requires.

### 3. Phases 4–9 and 8b
- The rest, with the order rules of the guide (log assertions before anything that deletes logs, cold caches where needed, all pods read by label).
- Stage-2-only tests tagged and skipped in stage 1 with a reason.
- **Check:** stage 1 passes on local kind; the count of ported checks per phase matches the suite's.

### 4. CI
- The `e2e` job: kind, `setup.sh`, images built and loaded, `make e2e`; logs of every Angband pod uploaded as an artifact on failure.
- The two mutation runs (decision 9), recorded here.
- **Check:** green on the PR, under 15 minutes.

### 5. Stage 2 and the switch
- `make e2e-real` on OrbStack: the same tests plus the stage-2-only ones; 108 or more checks.
- Docs: `08-testing.md` (how to run both stages, the helpers that enforce the rules), `README.md`; lessons in `docs/learnings.md`.

## Done when

- [ ] Stage 1 runs in CI on every PR in under ~15 minutes, with no real credential anywhere. *(Runs on every PR with made-up credentials only; the time is 14m39s–16m8s, being cut.)*
- [x] The NetworkPolicy probe runs first, and the mutation runs fail as expected (decision 9).
- [x] Every check of `tests.sh` exists in Go (stage 1, or stage 2 with a reason), with its spike ID.
- [x] Stage 2 on OrbStack passes (2026-12-04, no failure).
- [x] `testUpstreams` is off in every values file but `e2e.yaml` (chart test).

## Not in phase 5

- Running stage 2 in GitHub's CI (decision 7).
- Load and soak tests (phase 4 did one by hand; it stays a manual check).
- Testing ArgoCD's sync itself, or the monitoring stack in CI.
- Other clusters than kind in CI.

## Risks

| Risk | Mitigation |
|---|---|
| The fakes drift from the real APIs, and stage 1 passes on behaviour GitHub or Anthropic no longer has | Stage 2 runs the same tests against the real ones; the fakes implement only what the tests call, with the real response shapes |
| A test-only chart switch reaches a real cluster | Off by default; the chart test rejects it in any values file but `e2e.yaml`; the fake's image isn't published under the production name |
| kind in CI is slower or flakier than OrbStack (shared runners) | Waits on conditions, not sleeps; the 15-minute budget measured early (step 1); not a required check until a week of green |
| The port loses a check's meaning (a negative test that can no longer fail) | Each negative test goes through `Control`; step 2's before runs; the mutation runs |
| Federation verified by our own fake proves only our understanding of it | Stage 2 against the real Anthropic, as today |

## Results (stage 1, 2026-12-04)

Steps 1–4 are done (PR #16); step 5 below.

**Stage 1 on a local kind cluster:** every check of the suite exists in Go with its spike ID (97 IDs; the unit-test runs T0, T10a, T30, T39, T55u, T58 and T68u are `TestUnits`). On a cluster built from nothing, `setup.sh` takes about 3 minutes and the suite about 9.5 (97 checks pass): about 12.5 minutes on a laptop, within the 15-minute budget On GitHub's runners the first run took 15m51s for the job (setup 5 min, suite 10.4 min): just over budget, so the images now build in parallel (decision 10's first cut). The second run, green, took 16m8s: no gain on GitHub's runners. Then (PR #20) the images are built in CI with GitHub's build cache, the e2e job no longer waits for the test job, and skips `TestUnits` (the test job runs the same unit tests): **13m13s** with a warm cache (images 17 s, setup 181 s, tests 558 s), 15m46s on a cold one (images 179 s). Within the budget; a change to angband-authz's code rebuilds only its compile layer. Next if needed: kind's node image (about 47 s). The run passes with 0 failures; the three `claude` checks (T24, T25, T33) skip with their reason, and T63's `--continue` part and gh's GraphQL porcelain (T7a–c) switch on with `-real`. The CI job runs it on every pull request (not required yet: decision 10).

**Deviations from the decisions, each for a reason found while building:**

| Decision | Change | Why |
|---|---|---|
| 3 | The fake issues its own leaf certificates from a per-cluster test CA (one per host, by SNI), including the expired one for T2 | cert-manager can't issue an expired certificate |
| 4 | `testUpstreams` gives angband-authz the CA through a **ConfigMap** (`caConfigMap`); the gateway still uses the Secret (`credentialName`, `ca.crt` only) | a chart test holds angband-authz to exactly one mounted Secret, the real values |
| 5 | The NetworkPolicy probe adds an **allow** and checks it opens, then closes; it runs first and every test refuses to run without it (`-ignore-probe` for mutation runs only) | policies are additive: a deny-all next to the agents' allow blocks nothing |
| 6 | T37b and T48 are one stage-1 test (`TestStoredKeysRemoved`): the ExternalSecret's refresh paused, the keys removed from the Secret, put back after | the ExternalSecret keeps a deleted key's last value (`deletionPolicy: Retain`) and restores hand edits within a minute; on OrbStack it would touch the real values, so it skips there |
| 6 | T34 and T45 share one window with a short token cache (`TestRenewal`) | half the restarts and polling: the time budget |
| 6 | Stage 1 creates issues and pull requests through REST (`gh api`); gh's porcelain runs in stage 2 | gh's porcelain speaks GraphQL, which the fake doesn't |
| 9 | The leak-check mutation is a **mutant image** (built from a copy of the source with the check removed), not a test-only flag | no switch that disables a security check in the shipped binary |

**The mutation runs (decision 9), 2026-12-04, on local kind:**

1. **NetworkPolicies removed** (`--set networkPolicies.enabled=false`, tests with `-ignore-probe`): the probe fails ("the probe reaches the API server under the agents' policies"); phase 2's five network blocks fail (curl exit 0); T71 fails (agents reach the token listener); phase 8 and T67, T70 fail at their precondition (no policies to compare against). Policies restored.
2. **angband-authz without the wrong-host leak check** (mutant image): T11, T26a, T26b and T26- fail; the header-surface checks (T12, T26c) still pass, as they should with that one check removed. The leaked value showed in the failure as `[REDACTED:GITHUB_TOKEN]`: every message goes through the detector first, so a real leak in stage 2 can't print a real value (0 values in the run's output). Real image restored.

## Results (stage 2, 2026-12-04)

`make e2e-real` on OrbStack (ArgoCD's auto-sync paused) found one bug, in the tests: T6 deleted its branch in a cleanup scoped to its own subtest, so T7c's pull request had no head ("Head ref must be a branch"). Stage 1 hadn't seen it because the fake accepted any head; the fake now refuses a pull request from a branch that doesn't exist, as GitHub does (PR #18). The next run passed with no failure, including the stage-2-only checks (the `claude` runs T24, T25, T33, T63's `--continue`, gh's porcelain, T69's real certificate).

Per decision 8, `tests.sh` is retired: the docs point at `make e2e` and `make e2e-real`, and the script stays in the frozen `spike/` as history.
