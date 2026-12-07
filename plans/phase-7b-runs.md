# Phase 7b: short-lived runs

**Status: postponed (2026-12-05). Every proposal is accepted, but nothing is built yet.** Part of
[`plans/phase-7-next.md`](phase-7-next.md) (decisions 2, 6 and 7).

**Why postponed.** Runs pay off when no person is driving: forge triggers (7d), where tasks start unattended,
possibly several on one repository, from content an attacker may control. There, a fresh clone, a grant limited to the
task and automatic cleanup are what's needed. For a person at a terminal, a long-lived agent with `angband exec` does
the job, keeps a warm workspace, and is easier to drive. Orca can isolate concurrent tasks in one agent with **git
worktrees**: each task gets its own working tree. They still share `.git` (hooks, config), `HOME` and the tools, so
worktrees separate the work, not the trust.

**What happens next:** `angband-orca` comes first, in a long-lived agent. If forge triggers are wanted after that,
Jobs come back **inside 7d**: `angband-controller` creates them through `internal/agent`, using this plan's decisions
1–5 and 8–10. The CLI then needs only a way to see and stop them (`runs`, `down`), not `run`, following, detaching or
`output`.

## Goal

A command runs once, in its own pod, with its own grant, and leaves nothing behind:

```
angband run <owner/repo> [--profile P] [--deadline 2h] [--retries 0] [--detach] -- <command…>
angband runs [<run>]
angband output <run> [-f]
angband logs <run>            # angband-authz's decisions, as for an agent
angband down <run>            # stop it early
```

Angband stays generic: a run is a command, such as `orca run implement.sc "…"`, `claude -p "…"` or `make test`. What
it does, and whether a retry resumes its work, belongs to the image (phase 7, decision 2). 7d's `angband-controller`
starts runs through the same package.

## What exists today (checked 2026-12-05)

- **The long-lived agent** (`internal/agent`): a StatefulSet built from a profile, the grant created and Accepted first,
  then owned by the StatefulSet, then the clone through `exec`. The image's contract version is read before cloning.
- **angband-authz maps only Running pods** (`internal/authz/identity.go`: a pod IP is mapped while the pod is Running
  and not terminating; removals are keyed by UID, so a stale event never evicts a newer pod reusing the IP). So:
  - **a finished run's pod loses all access at once.** Succeeded and Failed pods aren't Running, so a reused IP can't
    inherit its grant;
  - **init containers can't use the grant.** The pod is Pending while they run, so a clone in an init container would
    be refused. The clone has to happen in the main container.
- **The Role `angband-agent-operator`** covers grants, StatefulSets, pods (read), `pods/exec`, the workspace volumes and
  the defaults. It has no Jobs and no `pods/log` in the agents' namespace.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **What a run is** | A **Job** with one pod (`restartPolicy: Never`), built by `internal/agent` from the same pod spec as the long-lived agent (one definition: PSA `restricted`, the CA, `hostAliases`, placeholders, the profile's image). The differences: an `emptyDir` workspace (`sizeLimit` from `workspace.size`) instead of a volume, and the command. The shared part becomes one function, so a change to the pod reaches both. |
| 2 | **Its grant** | Created and **Accepted before the Job**, as for `up`, then **owned by the Job**, so it goes with it. `expiresAt` is the deadline plus 5 minutes. The pod's label `angband.io/agent` is the run's name, which is the grant's name. |
| 3 | **The pod's command** | A fixed wrapper, with the user's command as its arguments (never pasted into shell text): <br>1. **the contract**: the image's version must be one the CLI supports, which the CLI passes to the wrapper. Otherwise the run exits with code 125 and says why, without cloning; <br>2. **the clone**, into `/workspace/<repo>`, in the main container (decision on init containers above); <br>3. `exec` the command there. <br>The wrapper's own failures use reserved exit codes, documented, so a command's exit code is never mistaken for one. |
| 4 | **Names** | `<agent name>-<5 random characters>`, such as `angband-spike-k3x9q`, within 63 characters. `--name` overrides it. A run's name is free: unlike agents, two runs of the same repository run side by side. |
| 5 | **Limits** | **`--deadline`** (default 2h, from the ConfigMap) is the Job's `activeDeadlineSeconds`: past it, Kubernetes kills the pod, and the grant expires 5 minutes later regardless. **`--retries`** (default 0) is `backoffLimit`: a retry is a new pod, with a new clone and the same grant. Retrying is opt-in because a generic command may not be safe to repeat, while Orca resumes from its pushed branch. **`ttlSecondsAfterFinished`** (default 1h, from the ConfigMap) keeps a finished run readable (`output`, `runs`) for a while, then Kubernetes deletes the Job, its pod and its grant. |
| 6 | **Following a run** | By default, `run` **follows**: it prints the run's name, streams its output, and exits with the **command's exit code**. Ctrl-C **detaches** without stopping the run, and says so, with the commands to follow or stop it. `--detach` returns at once after the run starts: that's what 7d uses. |
| 7 | **Commands** | `runs [<run>]` lists the runs: repository, state, start, duration, exit code. `output <run> [-f]` is the command's output (`pods/log`). `logs <run>` is angband-authz's decisions, unchanged: a run is an agent to angband-authz. `down <run>` deletes the Job, and with it the pod and the grant, after a confirmation as for agents. `status` stays for long-lived agents. |
| 8 | **Rights** | `angband-agent-operator` gains Jobs (`get`, `list`, `watch`, `create`, `delete`) and `pods/log` (`get`) in the agents' namespace. Nothing else: the same people may start agents and runs. |
| 9 | **ArgoCD** (phase 7, decision 7) | A test checks that no object built by `internal/agent`, whether StatefulSet, Job, grant or pod template, carries ArgoCD's tracking annotation or label. |
| 10 | **The defaults** | The ConfigMap `angband-agents` gains `runs: {deadline: 2h, ttlAfterFinished: 1h}`, which the chart's values set. Its format version goes to 2: an older CLI reading it refuses with a message to upgrade, as phase 6 designed. |

## Steps

### 1. The Job in `internal/agent`
- One pod spec function for the StatefulSet and the Job. `Job(cfg, spec, command)` and the wrapper script.
- Unit tests: the pod is still PSA `restricted` (the Kubernetes evaluator, as for the agent), the command stays
  arguments, the grant owner, the limits, and no ArgoCD markers.

### 2. The CLI
- `run`, `runs`, `output`, and `down` for runs. Following, detaching, the exit code.
- The chart: the Role's two new rules, `runs` defaults in the ConfigMap (format version 2), and the chart tests.

### 3. The tests (stage 1, then stage 2)
- **A run that uses its credentials:** it clones, pushes a branch to the fake GitHub, and exits 0. `run` returns 0.
- **A run that fails:** `exit 7` gives `run` exit 7, and `runs` shows Failed and 7.
- **The grant goes with the Job:** after `down`, and after `ttlSecondsAfterFinished`, which the test sets short.
- **No access after the end:** angband-authz logs "pod removed … not running" for the run's pod as it finishes.
  A second pod with the run's label created afterwards, by hand, with the grant expired, is refused (the control:
  the same pod during the run is allowed).
- **The deadline:** a `sleep` past `--deadline 30s` is killed, `runs` says so, and the grant expires.
- **A broken image** (7a's `broken-version`): the run exits 125 and clones nothing.
- **Detach and follow:** `--detach` returns at once, `output -f` follows, and the exit code is the command's.
- **Rights:** without the new rules, `run` is refused by the API server and creates nothing.

### 4. Docs
- Page 6 (runs next to agents), page 10 (the wrapper's exit codes), the cheatsheet, `docs/learnings.md`.

## Done when

- [ ] `angband run` runs a command in its own pod with its own grant, follows it, and returns its exit code.
- [ ] The grant goes with the Job; a finished run's pod has no access; the deadline holds.
- [ ] The tests above pass in both stages, each with its control.
- [ ] Nothing in Angband refers to Orca: `angband-orca` uses `angband run` like any other command.
