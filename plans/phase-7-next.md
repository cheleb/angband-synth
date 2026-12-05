# Phase 7: Orca, short-lived runs, other harnesses, triggers, production

**Status: proposed (2026-12-05).** Part of [`PLAN.md`](../PLAN.md).

## Goal

`PLAN.md` lists phase 7 as four topics, "not planned in detail yet". Each one is as big as an earlier phase, and they
depend on each other. This plan **splits phase 7 into five sub-phases, orders them, and settles the questions that
cross them**. Each sub-phase then gets its own plan PR and work PR, as before.

| Sub-phase | What | Depends on |
|---|---|---|
| **7a** | Orca inside the long-lived agent: `angband exec <agent> -- orca run implement.sc "…"` | — |
| **7b** | Short-lived runs: a Kubernetes `Job` per Orca run, with its own `AgentGrant` (`angband run`) | 7a |
| **7c** | The other harnesses: `codex`, `gemini`, then `opencode` and `pi` | 7a (Orca drives them) |
| **7d** | Forge triggers: a control-plane service starts runs from GitHub events | 7b |
| **7e** | The production cluster, with a perimeter firewall as the outer layer | `PLAN.md` decision 7 |

7c and 7e don't block the others and can move earlier if you need them sooner.

## What exists today (checked 2026-12-05)

- **The long-lived agent** (phase 6): a StatefulSet per repo, with a workspace volume, a grant from a profile
  (`repo-rw`: a GitHub App token scoped to the repo, federated Anthropic), and `claude`, `gh`, `git` in the image.
  The image is built locally on OrbStack (`angband-spike/agent:dev`). None is published (phase 6, decision 9).
- **The grant model already fits Jobs:** an agent is identified by pod IP and its grant is found by the label
  `angband.io/agent`. Nothing in angband-authz assumes a StatefulSet. The spike noted this, but never tried it.
- **Not tested anywhere yet:** the JVM truststore, `codex`, `opencode`, `pi`, `gemini`, short-lived Job agents
  (spike `REPORT.md`).
- **What Orca's docs say** (read 2026-12-05, not yet checked in a pod):
  - It is a Scala 3 framework. A flow is a `.sc` script, run with `scala-cli` on JVM 21. The library is
    `org.virtuslab::orca` (0.2.1 in the docs), under Apache-2.0.
  - The `orca` launcher runs the latest release and downloads it from Maven Central on first use. A pinned run is
    `scala-cli run … --dep "org.virtuslab::orca-shell:0.2.1"`.
  - It **spawns the harness CLIs** as subprocesses (`claude`, `codex`, `pi --mode rpc`, `gemini`). For `opencode`, it
    starts `opencode serve` and talks to it over HTTP. Each harness must already be logged in, and Orca stores no
    secrets.
  - **Orca owns git:** it commits each stage, owns the run's branch, pushes, and opens the PR with `gh`. Agents are told
    not to commit.
  - Coding turns **auto-approve every tool**. Its docs recommend running it in a sandbox, which is what an Angband
    agent is.
  - Headless use is supported: `orca run <flow> "<prompt>"` with exit codes 0, 1 and 2. A re-run with the same prompt
    skips the stages already done.
  - Its docs mention no telemetry, and nothing about containers or Kubernetes.

## Decisions that cross the sub-phases

| # | Question | Proposed |
|---|----------|----------|
| 1 | **The order** | 7a → 7b → 7d, with 7c alongside once 7a is done, and 7e when `PLAN.md` decision 7 is made. Each step adds one new thing to the system: first Orca in a pod we already trust, then the Job's lifecycle, then something that starts runs without a person. |
| 2 | **Orca's version and downloads** | **Pinned, and fetched when the image is built, not at run time.** The image holds `scala-cli`, a JDK 21, and `orca-shell` at a pinned version, already resolved into the coursier cache. Runs are offline (`--offline`). Maven Central is **not** added to the gateway's hosts. The `orca` launcher's "latest release" behaviour is not used: a run must not change because a release came out. A flow that needs another library is a later decision, made when one does. |
| 3 | **The JVM's trust store** | **Only if the JVM connects anywhere.** With decision 2, the JVM itself makes no connection: `gh`, `git` and the harnesses do, and they already trust our CA. 7a **checks this** from angband-authz's log and the gateway's access log, with a control showing that an online run would be seen. If something does connect, a truststore is built from `angband-ca` with `keytool` when the pod starts, into an `emptyDir`. Java 21 can't read a PEM file as a truststore. |
| 4 | **One image or one per harness** | **One agent image, with every harness that's in use.** A profile selects the credentials and hosts, not the image. One image per harness would multiply builds for a few hundred MB saved. Revisit if the image passes ~2 GB. |
| 5 | **Publishing the agent image** | **Still not published** (phase 6, decision 9). Each cluster builds it, as OrbStack does now, until the harnesses' redistribution terms are checked. That check is a 7e prerequisite, since a production cluster needs to pull the image from a registry. |
| 6 | **A Job's grant** | **The same `AgentGrant`, owned by the Job**, so it goes when the Job goes (`ttlSecondsAfterFinished`). Its `expiresAt` is the Job's `activeDeadlineSeconds` plus a margin. The CLI and, later, the control plane create it through `internal/agent`, which gains a Job next to the StatefulSet. Workspace: an `emptyDir` and a fresh clone. Orca's checkpoints are git commits, so a retried pod resumes from the pushed branch. **7a checks that Orca pushes after each stage.** If it doesn't, 7b needs a volume per run. |
| 7 | **ArgoCD and runs** | Runs are made by the CLI or the control plane, never by ArgoCD, and they don't carry ArgoCD's tracking label, so ArgoCD ignores them (`specs/blocks.md`). A test checks that `internal/agent` never sets that label. |
| 8 | **Each harness's credentials** | For each, before any work: which header carries the key, whether it accepts our placeholder as is, which hosts it calls (from its debug log, as was done for `claude`), and how it trusts a CA. A harness whose key can't travel in a header is **out**: placeholders go in headers only, a decision carried over from the spike. API keys only: subscription logins keep tokens in `HOME` and don't fit (as with `claude`). |
| 9 | **What starts a run (7d)** | **A control-plane service, `angband-controller`**: the "later" service from phase 6. It receives a **GitHub App webhook** (signed with HMAC, which it checks), maps the event to a flow (for example, the label `angband:implement` on an issue starts `implement.sc` on that issue), and creates the run through `internal/agent`. It holds the rights to create runs, so the people who trigger runs need no Kubernetes rights. **Inbound traffic is new:** this is the first thing in Angband that accepts a connection from outside. Its own plan settles how webhooks reach it (an ingress gateway, or a relay where the cluster has no public address, such as OrbStack). |
| 10 | **The production cluster (7e)** | **Your decision** (`PLAN.md`, decision 7: which cloud and which network plugin). Nothing in 7a–7d depends on it: they run on OrbStack, with stage 1 of the e2e tests on kind. |

## The sub-phases in brief

Each gets its own plan, which can change these outlines.

### 7a: Orca in the long-lived agent
- The agent image gains a JDK 21, `scala-cli`, and `orca-shell` pinned and pre-resolved (decision 2). The e2e agent image
  gets a fake harness, so stage 1 still needs no real account.
- Run `orca run implement.sc "<a small task>"` through `angband exec` on a test repository. Expected: stages committed,
  the branch pushed, a PR opened through the gateway, 0 denies, and nothing from the JVM in the logs (decision 3).
- Check what the docs leave open: whether a push happens after each stage (decision 6), which flags Orca passes to
  `claude`, and whether it reads anything from `HOME` that must persist.
- **Done when:** an Orca run through `angband exec` opens a PR on OrbStack (stage 2), and stage 1 runs a flow end to end
  with the fake harness and fake GitHub.

### 7b: short-lived runs
- `internal/agent` builds a Job and its grant (decision 6). New CLI commands: `angband run <owner/repo> <flow> "<prompt>"
  [--profile] [--deadline]`, `angband runs`, and `angband logs` for a run.
- **Done when:** a run's Job opens a PR. Deleting its pod mid-run resumes from the branch. Its grant goes with the Job.
  A finished run's pod is refused by angband-authz, because its IP may be reused. Tested in both stages.

### 7c: the other harnesses
- One harness per step, each checked as decision 8 says: `codex` (OpenAI), then `gemini` (Google), then `opencode` and
  `pi`. A catalog secret, the hosts and a profile for each.
- **Done when:** for each harness, Orca's flow runs through the gateway with a placeholder, 0 denies, and no request to a
  host outside the profile.

### 7d: forge triggers
- `angband-controller`: webhook in (decision 9), the run out (7b's package), status back to GitHub (a comment on the
  issue, the run's PR).
- **Done when:** a labelled issue on a test repository leads to a PR with no person involved, the controller's rights
  are tested as narrowly as the CLI's were, and an unsigned or replayed webhook starts nothing.

### 7e: the production cluster
- After `PLAN.md` decision 7: the values file, the perimeter firewall or the network plugin's domain rules, the image
  published (decision 5), and stage 2 of the tests run there.

## What you decide in this plan

- The split and the order (decision 1).
- Decisions 2–9 as proposed, or changed.
- Whether to make `PLAN.md` decision 7 (production target) now or at 7e.
- **The harnesses you actually want** (7c): their API accounts are yours to provide, and a harness nobody uses is work
  for nothing.

## Done when

- [ ] 7a: Orca runs in the long-lived agent, through the gateway.
- [ ] 7b: Orca runs as Jobs, each with its own grant.
- [ ] 7c: the harnesses chosen run under Orca with placeholders.
- [ ] 7d: a GitHub event starts a run, with no person involved.
- [ ] 7e: the platform runs on the production cluster.
