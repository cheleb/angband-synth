# Phase 6: the CLI

**Status: decided (2026-12-05): every proposal accepted, with decision 3 completed (which cluster, as kubectl; the context printed before changes; `down` confirms).** Part of [`PLAN.md`](../PLAN.md).

## Goal

A command-line tool, `angband`, replaces the spike's `agent.sh`. It manages one long-lived agent per repository: start it, run commands in it, extend its session, show its state, stop it, and read the decisions angband-authz made for it. People run it with their own kubeconfig, holding only the rights the chart defines for it.

```
angband up <owner/repo> [--ttl 8h] [--profile repo-rw]
angband exec <repo> [-it] -- <cmd…>
angband extend <repo> [--ttl 8h]
angband status [<repo>]          # without a repo: every agent in the namespace
angband logs <repo> [--since 10m] [-f]
angband down <repo> [--keep-workspace] [--yes]
```

## What exists today (checked 2026-12-05)

- **`spike/secret-injection/scripts/agent.sh`** (110 lines of bash and inline Python): `up` (grant → wait for Accepted → StatefulSet with a workspace volume → the grant owned by the StatefulSet → clone), `exec`, `extend`, `status`, `down [--keep-workspace]`. Hard-coded: the namespace `angband-spike`, the owner `AngbandSpike`, the grant (`GITHUB_APP_RW` scoped to the repo, `ANTHROPIC_FEDERATED`, three hosts), and the pod, rendered from the spike's template with `sed`.
- **The e2e tests** (`test/e2e/phase9_test.go`) do the same in Go (`agentUp`, `agentDown`), with their own copy of the pod. So the agent's definition exists **twice** today, in bash and in Go.
- **The chart** defines `agentgrant-admin` (AgentGrants only, bound to nobody), the agents' CA bundle (`angband-ca`), and the gateway Service whose ClusterIP goes in the agents' `hostAliases`.
- **The agent image** is built locally on OrbStack (`angband-spike/agent:dev`, with `claude`, `gh`, `git`); stage 1 uses `angband-e2e-agent:e2e` (no `claude`). Nothing is published.

## Decisions

| # | Question | Decided |
|---|----------|----------|
| 1 | **The language** (`PLAN.md`, open decision 1) | **Go**, as `PLAN.md` argues. `client-go` brings kubeconfig, every auth plugin, and the `exec` stream; the `AgentGrant` types are shared with angband-authz and the tests. **Zig stays possible later** for a thin client of the control-plane service (out of this phase): keep that service's API small and documented when it comes. |
| 2 | **One definition of an agent** | A Go package, **`internal/agent`**, builds an agent's objects (its AgentGrant and StatefulSet) from the repo, a profile and the cluster's defaults. **The CLI and the e2e tests both use it**: `agentUp` in phase 9 goes, so what the tests prove is what the CLI deploys. Unit tests check its output: PSA `restricted`, placeholders only (no value can reach it: it never reads a Secret), the grant owned by the StatefulSet, labels. |
| 3 | **Where the defaults come from** | **From the cluster, not a local file.** The chart publishes a ConfigMap **`angband-agents`** in each agents' namespace: the agent image, the profiles (decision 4), the CA bundle's name, the hosts to put in `hostAliases` (from `providers`), git's identity. The CLI reads it at `up`, and reads the gateway's ClusterIP from its Service. A local config file would drift from the cluster each time `providers` changes; this way an ArgoCD sync updates every user. **Which cluster: as kubectl.** The kubeconfig is `--kubeconfig`, else `$KUBECONFIG`, else `~/.kube/config`; the cluster and user are its current context, or `--context`; the namespace is `-n`, else the context's, else the chart's default (`angband-agents`). Auth plugins (exec, OIDC) work as in kubectl. **Against the wrong cluster:** `up`, `extend` and `down` first print the context and namespace they act on, and `down` asks for confirmation unless `--yes` is given. |
| 4 | **What a grant contains** | **Named profiles** in that ConfigMap. The default, `repo-rw`, is today's: `GITHUB_APP_RW` scoped to the repo, `ANTHROPIC_FEDERATED`, the GitHub and Anthropic hosts. `--profile` picks another; there is no flag for arbitrary secrets or hosts. **What actually limits an agent stays the same:** the catalog's ceilings, checked by angband-authz. A profile is convenience, not a security boundary (whoever can write AgentGrants can write any grant: that's what the control-plane service will narrow, later). |
| 5 | **Naming an agent** | The agent's name is the repo's, lower-cased (as today), `--name` to override. The StatefulSet records `owner/repo` in an annotation, and `up` refuses to reuse a name that belongs to another repo (two owners with the same repo name). `owner/repo` is required at `up`; the other commands take the name. |
| 6 | **The rights the CLI needs** | Two Roles in the chart, **bound to nobody** (binding is the cluster admin's: who may run agents is an organisation's decision): <br>• **`angband-agent-operator`**, in each agents' namespace: AgentGrants (what `agentgrant-admin` has), StatefulSets, pods (get, list), `pods/exec`, PersistentVolumeClaims (get, list, delete), the `angband-agents` ConfigMap (get); <br>• **`angband-agent-logs`**, in the egress namespace: pods (list), `pods/log` (get). It can't be narrowed to angband-authz's pods (their names change), so it also reads the gateway's access log: both hold decisions and paths, never values (T16). <br>`agentgrant-admin` stays for tools that only manage grants. |
| 7 | **`logs`** | angband-authz's log, read from **every replica**, filtered on `agent=<name>`, merged by time, printed one decision a line (`time decision host method path reason`; `--json` for the records). `--since`, `-f`. Not from a log store: there isn't one yet (phase 4b part 2); when there is, `logs` can switch to it without changing its output. |
| 8 | **`exec`** | The `exec` subresource through `client-go` (no `kubectl` needed), in the clone's directory. `-it` when stdin is a terminal (`claude` interactive), the command's exit code returned as the CLI's. |
| 9 | **The agent image** | A chart value (`agents.image`), published in the ConfigMap; OrbStack keeps its local image. **No agent image is published in this phase:** the `claude` CLI's terms on redistribution need checking first, and the other harnesses come with phase 7. |
| 10 | **How people get the CLI** | **`go install github.com/cheleb/angband-synth/cmd/angband@<version>`** for now. Release binaries (macOS and Linux, amd64 and arm64, with checksums) when someone without Go needs it. |
| 11 | **`agent.sh` retires** | As `tests.sh` did: when phase 9 passes through the CLI in **both stages**, the docs point at `angband`, and `agent.sh` stays in the frozen `spike/` as history. |

## What is where

| Piece | Owner | Where |
|---|---|---|
| The CLI | the repo | `cmd/angband/` |
| An agent's objects | the repo | `internal/agent/` (used by the CLI and the e2e tests) |
| `angband-agents` ConfigMap, the two Roles | the chart (ArgoCD) | `deploy/charts/angband/templates/agents.yaml`, `rbac.yaml` |
| Who may run agents (RoleBindings) | **you** (cluster admin) | not in git; documented in the guide |
| The agent image | you, for now | `agents.image` in `deploy/values/<env>.yaml` |

## Steps

### 1. `internal/agent` and the chart's defaults
- The package: `Objects(repo, profile, defaults) (grant, statefulset)`, plus reading the defaults (the ConfigMap, the gateway's Service).
- The chart: the `angband-agents` ConfigMap (profiles, image, CA bundle, hosts) and the two Roles; chart tests for both.
- Phase 9's e2e tests switch to the package (`agentUp` removed).
- **Check:** phase 9 passes in stage 1 unchanged; a unit test fails if the pod loses a `restricted` setting or gains anything that isn't a placeholder.

### 2. The CLI
- `cmd/angband`: `up`, `exec`, `extend`, `status`, `down`, `logs`, on `client-go` with the user's kubeconfig (`--context`, `-n`).
- `up` is safe to rerun (it resumes where it stopped: grant exists, agent exists, clone exists).
- `up`, `extend` and `down` print the context and namespace first; `down` asks for confirmation unless `--yes` (decision 3).
- **Check:** each command against the local kind cluster by hand, then step 3.

### 3. The e2e tests through the CLI
- Phase 9's agent tests (T63, T63b, T65) run the **built `angband` binary**, with a kubeconfig holding **only** the two Roles (a ServiceAccount token, made by the test): what a user has, not admin.
- New checks: without the Roles, `up` is refused by the API server (the negative control); `logs` shows that agent's decisions and no other agent's; `exec` returns the command's exit code; `up` twice is harmless.
- **Check:** stage 1 in CI; stage 2 on OrbStack (`make e2e-real`, `claude --continue` through `angband exec`).

### 4. Docs and the switch
- `docs/guide/06-agents.md` and `09-operations.md`, the cheatsheet, `README.md`: `angband` instead of `agent.sh`, and how to bind the Roles. Lessons in `docs/learnings.md`.
- `agent.sh` retires (decision 11).

## Done when

- [x] Phase 9's tests pass **through the CLI** in stage 1 (CI) and stage 2 (OrbStack), run with only the two Roles.
- [x] A user without the Roles is refused, `logs` shows only the named agent's decisions, and `down` without `--yes` and with no answer deletes nothing (all tested).
- [x] The agent is defined once (`internal/agent`), used by the CLI and the tests.
- [x] The docs use `angband`; `agent.sh` is retired.

## Not in phase 6

- The control-plane service (users without Kubernetes rights, policy on what grants may contain): later, as `PLAN.md` says; this phase keeps its API in mind (decision 1).
- Publishing an agent image, other harnesses, Orca: phase 7.
- Short-lived Jobs for autonomous runs: phase 7 (they use the same `internal/agent` grants).
- Shell completion, a TUI, Windows binaries.

## Risks

| Risk | Mitigation |
|---|---|
| The CLI needs broad rights (`pods/exec` can run anything in an agent pod) | Only in the agents' namespace, where pods hold placeholders only; the Roles are bound by the admin, per person; the control-plane service removes the need later |
| The defaults ConfigMap and the CLI disagree after an upgrade | The ConfigMap carries a format version; the CLI refuses a version it doesn't know, with a message to upgrade |
| `pods/log` in the egress namespace shows more than one agent's decisions | Decisions and paths only, no values (T16 checks every log); the control-plane service can serve per-agent logs later |
| The e2e tests prove the package, not what users run | Step 3 runs the built binary with a user's rights, not the package with admin's |

## Results (stage 1, 2026-12-05)

Steps 1–4 are done; `agent.sh` retires once stage 2 has passed (decision 11).

- **`internal/agent`** builds the agent (grant and StatefulSet) from the chart's `angband-agents` ConfigMap, and runs the operations (`up`, `extend`, `status`, `down`, `exec`, `logs`). Unit tests: the pod passes Kubernetes' Pod Security evaluator at `restricted` (with a control), holds nothing that could carry a secret, and a profile with anything but a placeholder is refused.
- **The chart:** the ConfigMap and the Roles `angband-agent-operator` (agents' namespace) and `angband-agent-logs` (egress namespace), bound to nobody; a chart test parses the ConfigMap with the CLI's parser in every values file (kind's has no agent image, and the CLI says so).
- **`cmd/angband`:** kubeconfig, context and namespace as kubectl; the context and namespace printed before `up`, `extend`, `down`; `down` asks unless `--yes`; `exec` over WebSocket with SPDY as fallback, a terminal when stdin is one, the exit code returned. Unit tests run without a cluster (a kubeconfig whose server doesn't exist: `down` with no answer never reaches for it).
- **Phase 9 through the CLI:** the built binary, run by a ServiceAccount bound to the two Roles only. New checks: T80 (without the Roles, `up` is refused and creates nothing), T81 (`logs` shows only that agent's records), T82 (exec's exit code, output, stdin), T83 (`up` again keeps the pod; `status`), T84 (`down` without a yes deletes nothing), T85 (a name belongs to one repository), T86 (`extend`).
- **Mutations:** `logs` without its agent filter fails T81; `down` without its question fails T84 (and T85, whose agent it deleted).
- **Stage 1 on kind:** 104 checks pass, 0 fail, 9.4 minutes.

**Deviation:** `logs` also prints angband-authz's non-decision records about the agent (`pod mapped` when its pod gets an address), which help to read a deny at start-up.

**Stage 2** (`make e2e-real` on OrbStack) is yours to run, once this branch is what OrbStack runs: `scripts/render-argocd.sh orbstack phase-6/cli | kubectl apply -f -` (the chart's ConfigMap and Roles must be there), auto-sync paused for the run, then back to master after the merge.

## Results (stage 2, 2026-12-05)

`make e2e-real` on OrbStack, with master synced (the chart's `angband-agents` ConfigMap and the two Roles), passed with no failure: phase 9 through the CLI, run with only the two Roles, including `claude --continue` through `angband exec` (T63). Per decision 11, `agent.sh` is retired: it stays in the frozen `spike/` with a banner, and the docs use `angband`.
