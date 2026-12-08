# Phase 7d: forge triggers

**Status: done (2026-12-08).** Decided 2026-12-07, every proposal accepted; the polling interval and `maxRuns` are configurable. Guide: [`docs/guide/13-triggers.md`](../docs/guide/13-triggers.md). Part of [`plans/phase-7-next.md`](phase-7-next.md) (decision 9). It brings back
7b's runs ([`plans/phase-7b-runs.md`](phase-7b-runs.md)), postponed until triggers were wanted.

## Goal

**A GitHub event starts a run, with no person involved.** A maintainer puts a label on an issue, for example
`angband:implement`. A run starts in its own pod, with its own grant, on that repository, and its command works on
the issue (Orca's `implement_tested`, for one). It opens a PR, and the issue gets a comment saying what happened.

This is the first time Angband acts **on content it didn't get from a person at a terminal**: an issue's text, which
anyone may have written. So most of this plan is about **who may start a run, on what, and with which rights**.

## What exists (checked 2026-12-07)

- **Long-lived agents** (`internal/agent`, the CLI): a StatefulSet, its grant created and Accepted first, then owned
  by it; the clone through `exec`; the image's contract read before cloning.
- **7b's design for runs** is accepted but not built: a Job from the same pod spec, an `emptyDir` workspace, a fixed
  wrapper (contract, clone, `exec` the command; exit 125 for an unsupported contract), the grant owned by the Job,
  `activeDeadlineSeconds`, `ttlSecondsAfterFinished`, names `<agent>-<5 random characters>`, ConfigMap defaults
  `runs: {deadline, ttlAfterFinished}`. 7b said that within 7d the CLI needs only `runs` and `down` for runs.
- **angband-authz maps only Running pods**, so a finished run's pod loses all access at once, and an init container
  can't use the grant (the clone happens in the main container).
- **Grants:** `expiresAt` is optional. A grant names secrets from the catalog and narrows them (`scopes`).
  angband-authz checks the catalog's ceilings; **nothing checks who created a grant**: anyone allowed to create
  AgentGrants can name any secret.
- **Kubernetes 1.36 on OrbStack:** ValidatingAdmissionPolicy is there (stable since 1.30), with CEL.
- **The GitHub App** has `contents: write` and `pull_requests: write` on its installation, and no `issues`
  permission. Its tokens are minted by angband-authz, signed by OpenBao Transit.
- **The cluster has no public address** (OrbStack), and nothing in Angband accepts traffic from outside.
- **Orca 0.2.1** in `angband-orca`'s image runs `orca run <flow> "<task>"`; its `*_tested` flows open a PR only if
  the project's tests pass.
- **A Claude subscription** can't be used unattended until 7d decides it (subscription plan, decision 7).

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **How events reach Angband** | **Polling, not webhooks, for now.** `angband-controller` asks GitHub for open issues carrying a trigger label, on the repositories it watches, every **`controller.pollInterval`** (default `60s`, at least `15s`: below that, a few watched repositories would use a large share of the installation's API limit). **Nothing accepts inbound traffic**, so it works the same on OrbStack, a private cluster and Kapsule. There is no webhook secret to keep, and no signature or replay to check. The cost: up to one interval of delay, and one API call per repository per interval (the installation's limit is 5,000 an hour). The controller logs its API calls per hour at start-up, from the interval and the repositories, and warns past half the limit. **Webhooks come with 7e**, where there's a public address: an Istio ingress gateway, HMAC checked, delivery IDs deduplicated. They feed the same code from step 4 on. *This changes phase 7's "Done when" for 7d:* "an unsigned or replayed webhook starts nothing" moves to 7e. |
| 2 | **What starts a run** | **A trigger table in the chart's values**, with no default triggers: `controller.triggers: [{label: "angband:implement", profile: orca, command: [orca, run, implement_tested, "{{.Task}}"]}]`. Only one kind of event: **a label on an open issue**. Comments, PR events and schedules are out of scope. The command is a **list of arguments**, never shell text. `{{.Task}}`, `{{.Number}}`, `{{.Title}}` and `{{.URL}}` fill in **whole arguments only**. The task is the issue's title, a blank line and its body, at most 32 KiB; a longer one is refused with a comment. Angband stays generic: Orca appears only in OrbStack's values. |
| 3 | **Who may start a run** | **Someone with `write` permission on the repository put the label on.** For each candidate issue, the controller reads its events for the latest `labeled` event of that label, and **checks its actor's permission now** (`GET /repos/{o}/{r}/collaborators/{user}/permission`). GitHub lets `triage` add labels, so the label alone isn't enough. A label from someone else is removed, with a comment saying why. **The text that was approved is the text that runs:** if the issue was edited after the label was put on, nothing runs, and a comment asks for the label again. **Only repositories the controller watches** (`controller.repositories`, each also within the catalog's ceiling for the run's profile) are considered. |
| 4 | **One run per labelled issue** | **The label is the lock, on GitHub, where people see it.** Before creating anything, the controller swaps the label (`angband:implement` → `angband:running`). The removal must succeed (`DELETE` returns 200, not 404), or another controller replica took it. At the end, `angband:running` becomes `angband:done` or `angband:failed`. Labelling again starts a new run. A controller restarted during a run finds it from the Job's labels (`angband.io/issue: <owner>.<repo>.<n>`), not from memory. |
| 5 | **Runs** (7b, inside 7d) | **7b's decisions 1–5, 8 and 10, as accepted**, built in `internal/agent`, plus: **the controller creates runs**, and people **see and stop** them (`angband runs [<run>]`, `angband output <run> [-f]`, `angband down <run>`). **No `angband run` command** yet, as 7b said. The e2e tests create runs through `internal/agent` directly. `--retries` stays 0 for triggered runs: a retry would repeat the PR. |
| 6 | **The controller's own access to GitHub** | **Through the gateway, with a placeholder, like an agent.** It runs in the agents' namespace with the label `angband.io/agent: angband-controller`. Its AgentGrant comes from the chart: no expiry, the catalog secret **`GITHUB_APP_TRIGGERS`** (`issues: write`, `metadata: read`, scoped to the watched repositories), host `api.github.com`. It never holds an App key or token. **You add `issues: write` to the App and accept it on the installation first**, then the catalog asks for it (lesson 20: the other way round, GitHub refuses every token of that secret). |
| 7 | **The controller's rights in Kubernetes** | **Two layers.** **RBAC:** create, get, list, watch and delete Jobs and AgentGrants, and read pods, in the agents' namespace only. **A ValidatingAdmissionPolicy**, bound to its ServiceAccount, because RBAC can't look inside an object. **Grants it creates:** their secrets are within the trigger profiles' secrets; their `GITHUB_APP_*` scope is exactly one watched repository; they have an `expiresAt`; their name matches a run's (`<…>-<5 characters>`). **Jobs it creates:** the agent image of a trigger profile; no `hostNetwork`, no `hostPath`, no privileged container; the `angband.io/issue` label. It **may not touch** its own grant or any grant it didn't create (`angband.io/created-by: angband-controller`). Checking the grant-owns-Job link in CEL, and how far CEL reaches, is step 1. Whatever it can't check gets a test, not a hope. |
| 8 | **How many at once** | **`controller.maxRuns`**, configurable (default 2, at least 1), across the cluster; past it, labelled issues wait (and get a comment once). One run per issue (decision 4). The deadline is the profile's, at most `runs.deadline` (default 2h). |
| 9 | **What comes back to the issue** | **Comments by the App:** "started run `<name>`" (with `angband output <name>` for people with cluster access); at the end, the outcome and exit code, and **the PRs the App opened on that repository since the run started**, found with GitHub's search, best effort. **No logs in comments:** a run's output may quote the issue, an error page or anything else. The run's output stays in the cluster (`angband output`), until `ttlAfterFinished`. |
| 10 | **A subscription for triggered runs** | **Refused.** The controller rejects a trigger whose profile holds `CLAUDE_OAUTH`, at start-up and in the policy (decision 7). It runs on the organization's federation (`orca`, `repo-rw`). This changes only if you confirm the subscription's terms allow unattended use. |
| 11 | **The controller itself** | **Go, `cmd/angband-controller`**, image `ghcr.io/cheleb/angband-controller` (amd64 and arm64, like the others). It's one replica, plus a `Lease` so a second one waits (no double claims, even with decision 4). It has metrics and logs over OTLP, like angband-authz: runs started, refused (by reason), finished (by outcome), and GitHub errors. It's in the Angband chart, `controller.enabled: false` by default; **OrbStack opts in.** |
| 12 | **ArgoCD** (phase 7, decision 7) | The controller's Deployment, Role, policy and grant come from the chart, so ArgoCD owns them. **Runs are not ArgoCD's:** the test from 7b decision 9 also covers the controller's Jobs and grants (no tracking marker). |

## Steps

1. **Checks before building** (no code):
   - **CEL in ValidatingAdmissionPolicy**, on OrbStack: can a policy see the request's user (ServiceAccount), compare
     a grant's `secrets` against a list in a ConfigMap (`paramRef`), and require an `expiresAt`? Can it check the
     name pattern? If the grant-owns-Job link can't be checked in CEL, say so here; the controller sets it, and a
     test checks it.
   - **GitHub:** the events API returns a `labeled` event's actor and time; the permission API's answer for
     `triage`, `write` and an outsider; the issue's `updated_at` vs the label's time when the body is edited after
     labelling; a label `DELETE` that someone else already removed returns 404.
   - Write down what was seen, here and in `docs/learnings.md`.
2. **Runs in `internal/agent`** (7b's step 1): one pod spec for the StatefulSet and the Job, the wrapper, the Job and
   its grant; unit tests (PSA `restricted`, arguments not shell, grant owner, limits, no ArgoCD markers).
   **CLI:** `runs`, `output`, `down` for runs; the Role gains Jobs and `pods/log`; ConfigMap format 3 with `runs`.
   *As built:* `podSpec` shared by the StatefulSet and the Job; `runs.go` (the Job, its grant, the wrapper) and
   `runops.go` (`StartRun`, `Runs`, `Output`, `DownRun`). The wrapper's failures exit 125 **and** write
   `angband: <reason>` as the pod's termination message, so `runs` tells them from a command that exits 125 itself.
   A caller's labels can't override Angband's or carry ArgoCD's marker. `down` asks before it looks the name up, as
   it always did. Tests: unit (PSA `restricted`, the wrapper run by `sh` against a local repository, two mutations
   that fail it) and e2e T102–T107 in stage 1.
3. **The fake GitHub** grows issues, labels (add, remove, 404), issue events, comments, collaborator permissions and
   PR search, as narrowly as the controller uses them. Unit tests for each.
4. **`angband-controller`:** the poller, the checks of decision 3, the claim, run creation through `internal/agent`,
   watching the Jobs, comments and labels at the end, the Lease, telemetry. Unit tests against the fake.
   *As built (steps 3–4):* the fake's issue API (`internal/fakeupstream/issues.go`; the fake App has `issues: write`,
   as the real one will; a triager by token). `internal/controller`: its configuration, a GitHub client of only the
   calls step 1 checked, the poll, `KubeRuns` on `internal/agent`, `cmd/angband-controller` (a Lease, the gateway
   client), `images/angband-controller` and its CI publish. Two changes from the decisions: **the PRs are listed with
   `GET /pulls`** (a Bot's, created since the run started), not search, so **`GITHUB_APP_TRIGGERS` also asks
   `pull_requests: read`** (the App has write: nothing to change on GitHub); and **the issue's label is its number**
   (`angband.io/issue: "7"`, the repository in `angband.io/repo`), as `<owner>.<repo>.<n>` can pass 63 characters.
   **Metrics are not built yet** (decision 11): they come with the chart (step 5); logs are JSON on stdout. Unit tests
   against the fake, and three mutations (a `read` labeller accepted, edits ignored, a lost claim ignored) that each
   fail them.

5. **The chart:** Deployment, ServiceAccount, Role, the ValidatingAdmissionPolicy and its binding, the controller's
   grant, `controller.*` values (off by default), the catalog's `GITHUB_APP_TRIGGERS` (after you've added
   `issues: write` to the App). Chart tests: the policy's rules, no default triggers, the controller's
   NetworkPolicy (out: the gateway and the API server only; in: nothing but its metrics).
6. **The tests**, stage 1 (kind, the fake GitHub), each with its control:
   - a label by a `write` collaborator → a run → the fake gets a PR, then the issue gets `angband:done` and two
     comments;
   - a label by a `triage` user → no run, the label removed, a comment;
   - an issue edited after the label → no run, a comment;
   - two labelled issues with `maxRuns: 1` → one waits, then runs;
   - `pollInterval` and `maxRuns` out of range (`5s`, `0`) → the chart refuses to render, and the controller refuses to start;
   - a run that fails → `angband:failed`, its exit code in the comment;
   - **the controller's rights:** its token creating a grant with a secret outside the profiles, with no
     `expiresAt`, or on a repository it doesn't watch, or a privileged Job, or deleting a grant it didn't create:
     each refused by the API server (the control: the same request as an admin is accepted);
   - a controller restart during a run: no second run, and the end is still reported;
   - the runs' Jobs and grants carry no ArgoCD marker;
   - the run's pod has no access after the end (7b's test).
   *As built (steps 5–6):* `templates/controller.yaml` (off by default): its ServiceAccount, configuration, two Roles
   (agents' namespace; the gateway Service in the egress one), its AgentGrant (`GITHUB_APP_TRIGGERS`, no expiry), the
   Deployment (an agent to angband-authz), a NetworkPolicy adding the API server, and step 1's two policies with
   their parameters computed from the trigger profiles. The chart refuses to render an interval under 15s, `maxRuns`
   under 1, an unknown profile, or one holding `CLAUDE_OAUTH`. **The AppProject now allows the two policy kinds and
   AgentGrant**: a cluster admin re-applies it (`scripts/render-argocd.sh`) before OrbStack turns the controller on.
   e2e: the controller on against the fake (`maxRuns: 1`, a 15s poll, three triggers), `GITHUB_APP_RW` with
   `pull_requests: write` as on OrbStack, T108–T115. The tests act on the fake through the API server's service proxy
   (`X-Fake-Host`, `X-Fake-Authorization`: the proxy keeps neither Host nor Authorization). **Found by the e2e tests:**
   an edit in the label's second passed (GitHub's times are to the second: now refused); the "Waiting" comment came
   back after a restart (now read from the issue); `setup.sh` restarted none of the images it rebuilt.

7. **Stage 2 on OrbStack:** `angband:implement` on an issue of `AngbandSpike/angband-scala` (with `profile: orca`,
   `implement_tested`) → a PR with passing tests, the issue labelled `angband:done`, 0 denies outside the profile.
   You label the issue; nothing else is done by hand. Then: a label from an account without `write` starts nothing.
   *As done (2026-12-08):* issue #4 of `angband-scala`, labelled by its owner. The first two runs failed their clone
   "after 0 ms": a new pod's network wasn't ready at its first instant (the controller's first poll too). #75 retried
   the clone, #77 replaced that with a wait on connection errors only, and the controller waits for the gateway
   before its first poll. The third run (`angband-scala-lkcxp`): its first clone attempt refused, the second cloned;
   Orca's `implement_tested` built and tested with sbt, opened a PR, exit 0 in 2m17s, `angband:done` with the PR in
   the comment. angband-authz: 812 requests allowed (Anthropic 36, GitHub 14, Maven Central 762 through the cache),
   0 denied. **Not done:** a label from an account without `write` on real GitHub (no second account); the fake
   covers it (T109).
8. **Docs:** a guide page `13-triggers.md` (what starts a run, who may, what comes back, the rights, polling now and
   webhooks with 7e); page 6 (runs next to agents); the cheatsheet; `docs/learnings.md`.

One PR for step 2, one for 3–4, one for 5–6, one for 8; step 7 is yours to run.

## Step 1, results

**1a, the admission policy (2026-12-07, kind, Kubernetes 1.37).** A throwaway policy for a test ServiceAccount
([`phase-7d/policy-sketch.yaml`](phase-7d/policy-sketch.yaml)), sent requests as that account with
`--dry-run=server`. **31 cases, all as expected**, each refusal with its control (the same request as admin, or a
nearby one that's allowed).
- **Grants it creates:** refused with a secret outside the profiles, no `expiresAt`, an `expiresAt` past
  `maxLifetime` (3h), a scope on a repository it doesn't watch or on two, a GitHub App secret without a scope, a name
  that isn't a run's, or no `created-by` label. A run's grant is allowed.
- **Updates:** only adding as owner the Job of the same name (another Job is refused). A changed spec (a secret added, the expiry pushed), another kind of owner,
  dropping its label, or **adopting a grant it didn't create** are refused. **Deletes:** only its own.
- **Jobs:** refused with another image (in an init container too), host namespaces, a `hostPath` volume, a privileged
  container, or no `angband.io/issue` or `created-by` label. The namespace's Pod Security `restricted` covers the rest
  of the pod.
- **What CEL can do here:** read the request's user, lists from a ConfigMap (`paramRef`), the old object on
  update and delete, and `creationTimestamp`, which stands in for "now", so an expiry can be bounded.
- **What it can't:** look at other objects. It checks that a grant's owner is a Job **of the same name**, but not that
  this Job exists and was created by the controller. The controller sets it, and a test checks it (decision 7).
- **Found on the way:** the first version checked the `created-by` label on the *new* object, so an update could
  adopt someone else's grant by adding the label. On update and delete, the rule now reads the old object. Also,
  `creationTimestamp` is a string on a custom resource (`timestamp()` needed).

**1b, GitHub's APIs (2026-12-07, a throwaway repository, `gh` as its admin).**
- **Who put the label on:** `GET /repos/{o}/{r}/issues/{n}/events` lists `labeled` events with the label's name, the
  actor and the time. Listing open issues by label (`?labels=…&state=open`) works for the poll.
- **Permission:** `GET …/collaborators/{user}/permission` answered `admin` for the owner and `read` for an
  outsider. Its `permission` field has only the old levels (`admin`, `write`, `read`, `none`); `role_name` has the
  finer ones (`maintain`, `triage`). So the rule is **`permission` is `admin` or `write`**: GitHub documents that
  `triage` reports `read` there, so a triager is refused. Not seen yet, with no second account: the fake covers
  it in stage 1, and stage 2 checks it with a second account (Done when, line 2).
- **"Edited after the label" needs GraphQL:** the issue's `updated_at` (REST) also moves when a **label** changes,
  so it can't tell an edit from the controller's own label swap. Body edits aren't in the events either.
  **`lastEditedAt`** (GraphQL) moved only with the body edit, and not with a later label change. A **title** change
  is a `renamed` event in the events list. Decision 3's rule is therefore: **the label's time is after both
  `lastEditedAt` and the last `renamed` event.**
- **The claim:** removing a label returned `200`; removing it again returned `404`. Decision 4 holds as written.

**Step 1 is done.** Decisions 3 and 4 hold, with one change to 3: GraphQL `lastEditedAt` and `renamed` events, not
`updated_at`.

## Done when

- [x] A labelled issue on a test repository leads to a PR with no person involved (stage 2, Orca: step 7).
- [x] A label from someone without `write`, or on an issue edited after it, starts nothing, and says why (T109,
  T110 against the fake; not yet on real GitHub, which needs a second account).
- [x] The controller's rights are tested as narrowly as the CLI's: every refusal in step 6 has its control (T113).
- [x] Runs follow 7b: their own pod and grant, no access after the end, the deadline holds, nothing left behind
  (T102–T107).
- [x] No real credential in the controller or the runs: placeholders only, as everywhere (chart test; the
  controller's env holds `ANGBAND_PH_GITHUB_APP_TRIGGERS`).
- [x] Nothing in Angband refers to Orca outside OrbStack's values.

## Not in this plan

- **Webhooks** and any inbound traffic (7e, with a public address).
- Comments, PR events or schedules as triggers.
- A Claude subscription for triggered runs (decision 10).
- `angband run` from the CLI (7b's postponed command).
- Other forges (GitLab, Forgejo): the controller's GitHub calls stay behind one interface, but only GitHub is built.
