# 8. Testing method

Most of the bugs found during the spike were **in the tests**. A security test that passes for the wrong reason is worse than none: it tells you a control works when nothing was checked. These rules come from real false passes and false failures.

## The end-to-end tests

The suite is Go, in `test/e2e` (build tag `e2e`); every check keeps the spike's ID (`T5`, `T42`, …) in its name. It runs in two stages, the same tests in both:

| Stage | Where | Providers | Run |
|---|---|---|---|
| 1 | a kind cluster built by `test/e2e/setup.sh`, in CI on every pull request and on your laptop | faked (`cmd/angband-fake-upstream`): made-up credentials only, generated per cluster | `make e2e-cluster`, then `make e2e` |
| 2 | OrbStack, on demand | the real GitHub and Anthropic, with your credentials (`~/.config/angband-spike`) | pause ArgoCD's auto-sync, then `make e2e-real` (it refuses to start while the `angband` Application syncs automatically) |

Stage 1 installs everything the documented way (istioctl, cert-manager, trust-manager, OpenBao, External Secrets), then the chart with `deploy/values/e2e.yaml`, whose `testUpstreams` switch points every provider host at the fake (a chart test rejects it in any other values file). Stage 2 adds what a fake can't prove: the `claude` CLI (T24, T25, T33, T63's `--continue`), gh's GraphQL porcelain, GitHub's real certificate on the pass-through listener (T69). Those are skipped in stage 1 with the reason. `make e2e E2E_ARGS='-run TestPhase7'` runs one phase (the NetworkPolicy probe always runs first, and every test needs it to have passed). CI runs the suite in two halves side by side, each on a cluster of its own: `test/e2e/shard.sh` says which tests each half runs, and every test is in one. Both run the NetworkPolicy probe first; besides it, a test relies on nothing another test left on the cluster. Each half compiles the Go programs once (`test/e2e/programs.sh`, with each Dockerfile's own `go build` line), and its images take them in place of their Dockerfile's build stage: the images' final stage is the release's.

The helpers encode the rules below, so a new test gets them for free:

| Helper | Rule |
|---|---|
| `TestNetworkPolicyProbe`, first: an allow policy must open a path the agents' policies block, and its removal close it again | the lockdown tests mean nothing on a cluster that doesn't enforce NetworkPolicy |
| `expectDeny`: a 403 whose body starts with `angband-authz:`, with the expected reason, **and** the matching deny in its log | 3, 6 |
| `must` / `Evidence`: a capture must be non-empty | 4 |
| `ParseLogs`: logs are JSON records, read from every pod behind a label | 5, and *Order, state and timing* |
| `Detector`: refuses an empty value and a run with no value at all; `leakControls` first proves it finds every value deployed | 2, and *Keep secrets out of the tests* |
| `withoutNetpols` + `verdict`: each lockdown set is checked without the policies (reachable), then with them | 1 |
| `waitRollout`: a Deployment is rolled out **and its old pods are gone** | a draining replica keeps serving |
| cleanups (`t.Cleanup`) put back the catalog, the grants, the policies and angband-authz's settings, also when a test fails | state leaking into the next test |

`tests.sh` (`spike/secret-injection/`) is **retired** (2026-12-04, once stage 2 passed on OrbStack): it stays in the frozen spike as the record of how each check was first written, no longer run or maintained. The suite is `make e2e` and `make e2e-real`.

## Make every pass mean something

1. **Prove that each negative test can fail.** Run it without the control in place (a "before" run) and see it succeed. In phase 2, three tests passed *without* the NetworkPolicy:

   | Test | Why it passed anyway | Fix |
   |------|----------------------|-----|
   | T3a | curl exit 60 was an untrusted-certificate error, not a block | `-k`, and accept only exit 7 or 28 |
   | T4b | ssh exits 255 on an auth failure too | `nc -z` |
   | T4d | the gateway's port 80 had no listener | target a port that has one (Envoy's health port 15021) |

   Phase 8's first T50 fell into the same trap as T4d. Only the before/after comparison caught it.
2. **Check the detector before trusting its silence.** The leak detector must first find each **actually deployed** secret (T15-); only then does "no leak found" mean anything.
3. **Check *why* something was denied, not just the status code.** Read angband-authz's `reason` for every 403: unknown caller, no grant, host not allowed, leak, credential unavailable, grant not accepted, expired.
4. **Make the evidence part of the assertion.** An empty capture can make a negative check pass:
   - T69's "not our CA" was compared against an empty issuer;
   - T70's "network error" check compared a truncated detail.

   Require the evidence to be non-empty and specific (`connection reset`, the issuer's name).
5. **Parse structured data with a parser.** `grep -o '"detail":"[^"]*"'` stops at the first escaped quote inside an error. Parse JSON logs as JSON.
6. **Tell upstream answers from gateway answers.** GitHub's own 403 (a rate limit) looked like a gateway deny. A 403 counts as a deny only if its body starts with `angband-authz:`.
7. **Mutation checks for unit tests:** break the code on purpose, and the test must fail. **Assert that the mutation applied.** One "surviving" mutation had replaced nothing, because `(` is a group in `sed -E`; another separator broke on code containing `||`. Use literal replacements that check the old text is there.

## Keep secrets out of the tests

- **Never put a real secret on a command line or into an agent pod, even to test for it.** Compare **locally**: stream pod content out to the laptop and grep it against the token files there.
- Read tokens from files. Pass admin tokens to curl in a header file (`-H @file`, mode 600).
- PEM keys span lines: match their base64 lines, not the whole file.
- **An empty pattern matches every line.** The detector refuses to run with one.
- **One owner for the real-secrets Secret:** External Secrets, since phase 3. A restore step that rebuilt the Secret from a hard-coded key list would have silently deleted a key added later. Deleting a key **in the store** doesn't remove it either: the ExternalSecret keeps a key's last value (`deletionPolicy: Retain`). The two tests that need a key gone (T37b, T48, `TestStoredKeysRemoved`) pause the ExternalSecret's refresh, remove the keys from the Secret, and put back exactly what they removed. Stage 1 only: on OrbStack that would be the real values.

## Order, state and timing

- **Log assertions run before anything that deletes logs.** Scaling a Deployment to 0 deletes its pods' logs (T16 before T14).
- **Start cache-sensitive tests from a cold cache** (restart angband-authz before T31 and T68).
- **After a restart, `kubectl logs deploy/<name>` may read the old, terminating pod.** Read every pod by label (`-l app=… --max-log-requests=5`).
- **Wait for asynchronous cleanup** instead of checking immediately. A volume is deleted only after its pod (T63b).
- **Measure, don't assume.** Timings caught a bug the assertions missed: a 31.7 s teardown exposed PID 1 ignoring SIGTERM.
- **Each replica sees a Secret's new files at its own time** (the kubelet syncs pods separately, up to a minute apart). With two angband-authz replicas, requests alternate between the old and the new value: wait until **every** pod has logged the reload (`waitAllAuthz`), not for one 403.
- **A TCP proxy's access-log line is written when the connection closes,** and angband-authz keeps its token connections open for minutes. T68 checks the pass-through lines after T70 has restarted angband-authz (which closes them).
- **A cleanup belongs to the test whose subtests need the object.** `t.Cleanup` in a subtest runs when that subtest ends: T6 deleted its branch before T7c opened a pull request from it. Stage 1 passed because the fake accepted a pull request from any head; the real GitHub refused it ("Head ref must be a branch"). Register on the parent (`top.Cleanup`), and make the fake refuse what the real provider refuses.
- **A log window must not reach back into the previous check.** The logs API's `sinceTime` is padded for clock skew; on a fresh cluster T36, T47 and T62 read the deny of the check just before theirs, and in CI `TestStoredKeysRemoved`'s cleanup took the removal's `secret values changed` for the restore's. Records are filtered again by their own `time`, the newest is taken by time (two replicas' logs are read one after the other), and a fail-closed check waits for its expected reason, not for any deny.
- **A controller's pod comes back under the same name.** Waiting for "not found" after deleting a StatefulSet's pod never ends; wait for a new UID (`replacePod`).
- **A cleanup outlives only its own (sub)test.** A grant created in a subtest and registered there is deleted before the next subtest that needs it; register on the parent. And a check that finds nothing to check must fail: T63b once passed because an earlier cleanup had already removed the agents.

## External dependencies

- **Upstream rate limits:** GitHub allows **60 unauthenticated requests per hour per IP**. Tests that poll must authenticate; the suite warns up front when the quota is low.
- **Third-party test hosts degrade:** `expired.badssl.com` started resetting some handshakes. A reset proves nothing about certificate checks. T2 retries up to 3 times and passes only on the certificate reason, never on a bare 503.
- **Use a private test repo** so that 200 vs 404 proves the substitution.
- **Clean up external state:** tests that create issues, PRs and branches delete them, then check (0 open, only `main`).
- **Keep costs down:** use the smallest model (`claude-haiku-5-5`) and the free `count_tokens` endpoint for large bodies. A full suite run costs well under $0.10.

## Shell and tooling traps

| Trap | Fix |
|------|-----|
| Test phases share bash's global variables (phase 7's `REPO` overwrote phases 3–5's) | `local` variables or unique names; run the **whole suite** after adding a phase |
| Go: `t.Context()` is cancelled **before** the cleanups run, so a cleanup's API calls fail with `context canceled` | the e2e helpers use `bg(t)` (`context.WithoutCancel`) |
| Server-side apply on a CRD list marked `listType: set` merges items owned by other managers: re-applying a fixture didn't remove a repository a patch had added | restore by replacing the spec (`restoreGrants`) |
| NetworkPolicies are additive: a deny-all next to an allow blocks nothing | the probe adds an **allow** and checks that it opens, then closes |
| A new pod's policies may be enforced a moment after it is Ready (CI, #234) | the probe waits up to 30 s for its pod to be closed, as it waits for the allow to open it |
| git on a laptop: the macOS keychain helper stored a fake test credential for `github.com:<port>` | `-c credential.helper=` for any git test against a fake; remove a stored one with `git credential reject` |
| Editing a shell script while it runs (bash reads as it goes) | don't; wait for the run to end |
| `kubectl exec -- sh -c '…'` quoting | expand variables inside the pod (`\$VAR`) so placeholders stay placeholders |
| zsh: `path` is tied to `PATH`; `$CMD` isn't word-split | other names; use functions |
| macOS `sed`: no `\n` in replacements, ERE differences | `perl -pe` for multi-line edits |
| `go build ./...` writes the binary when the directory holds a single `main` package | gitignore it; prefer `go vet`; add files to git by name |
| An editing tool can turn `"﻿"` into a literal BOM in Go source | `go vet` reports `illegal byte order mark`; keep the escape |
| YAML anchors don't cross `---` documents; merge keys and strict parsers mix badly | write the values out |
| Editor swap files (`.wif.env.swp`) copy ignored files into git | a root `.gitignore` for `*.swp`, `*~`; check the PR's file list |

## Shape of a good test

1. **The control:** the same check without the protection succeeds.
2. **The check:** with the protection, it fails in the expected way (exit code, status, and reason).
3. **The evidence:** a log line or header that proves *why*, captured and non-empty.
4. **The counterpart:** the legitimate path still works in the same run.
5. **The timing,** recorded when it matters (revocation, renewal, teardown).
