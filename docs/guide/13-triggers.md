# 13. Triggers: issues that start runs

A maintainer puts a label on a GitHub issue. **angband-controller** starts a **run** on that repository: one pod, its
own grant, a fresh clone, and a command working on the issue. When the run ends, the issue says how it went, with
the PRs it opened. No person is at a terminal. Plan: [`plans/phase-7d-triggers.md`](../../plans/phase-7d-triggers.md).

This is the first time Angband acts on text it didn't get from a person at a terminal: an issue that anyone may have
written. Most of this page is about **who may start a run, on what, and with which rights**.

## How it works

```
maintainer ── label angband:implement ──▶ GitHub issue
angband-controller ── poll (every pollInterval) ──▶ gateway ──▶ api.github.com     (a placeholder; angband-authz has the token)
   checks: who put the label on (write?) · edited since? · claims it (label swap)
   └─ creates the run's grant (Accepted first), then its Job ──▶ run pod: contract · clone · the command
   └─ when the Job ends: a comment (the outcome, the PRs), angband:done or angband:failed
```

- **Polling, not webhooks.** The controller asks GitHub for open issues carrying a trigger label, on the repositories
  it watches (the cluster's [`Repository` objects](#what-it-watches-repository-objects)), every
  `controller.pollInterval` (60 s by default, at least 15 s). Nothing accepts inbound traffic, so it works the same
  on a laptop, a private cluster and a cloud one. That's one API call per repository and trigger per interval; the
  controller logs what it watches and the hourly count when they change, and warns past half the installation's limit.
  Webhooks come with a public address (phase 7e).
- **A run** is a Kubernetes Job built from the agent's own pod spec ([page 6](06-agents.md#runs)). Its grant is the
  trigger profile's, narrowed to the repository, and it expires five minutes after the run's deadline. The Job owns
  it, so it goes with the Job.
- **The controller is an agent too:** angband-authz knows it by its pod label, and its GitHub access is its own
  AgentGrant (`GITHUB_APP_TRIGGERS`: `issues: write`, `pull_requests: read`, the watched repositories), which
  angband-users writes, not itself. It never holds a token or the App's key.

## What it watches: Repository objects

Since phase 8 (step 7a), what the controller watches is the cluster's **`Repository`** objects, one per GitHub
repository, each with its own triggers:

```yaml
apiVersion: angband.io/v1alpha1
kind: Repository
metadata:
  name: angbandspikeorg.angband-scala     # from owner/repo: lower case, / as a dot, _ as two dashes
spec:
  repository: AngbandSpikeOrg/angband-scala
  profile: orca                           # for the triggers that name none
  triggers:
  - label: "angband:implement"
    command: [orca, run, implement_tested, "{{.Task}}"]
    runAs: labeller                       # the default; federated: the organization's access
```

- **The chart makes one for each entry of `controller.repositories`**, with all of `controller.triggers`. Those are
  changed in the values: ArgoCD puts back any other change. A cluster admin can make others with `kubectl`, with
  their own triggers. They're in use at the next poll: nothing restarts.
- **`kubectl get repositories.angband.io`** says whether each is watched. `Ready` is `Watched`, or `False` with why:

  | Reason | What to do |
  |--------|------------|
  | `Invalid` | The message names the trigger: an unknown profile, one that triggers may not use here (its `Profile` hasn't `triggers: true`), a broken template |
  | `WaitingForGrant` | Nothing: angband-authz answers within a second or two |
  | `GrantNotAccepted` | The controller has **one** grant for all its repositories, so one it can't have stops them all. The message names it: outside `GITHUB_APP_TRIGGERS`'s ceiling, if the catalog gives it one. Remove that list (decision 33), or that `Repository` |
  | `TooMany` | At most 32 are watched: the oldest ones |
  | `NotInstalled` | Angband isn't installed on the repository's organization: its `GitHubInstallation` isn't accepted (the message gives angband-authz's reason, step 14c), or nothing names this one (the catalog has no installation of its own since step 17; before, when it named its own `owner`, step 14b). Only that organization's repositories are left out: the controller's grant keeps the others. Fix the `GitHubInstallation` ([page 4](04-credential-sources.md#github-app-installation-tokens)), or remove that `Repository` |
  | `NoTriggers` (`True`) | Nothing: it has no trigger, so it isn't watched |

- **The controller's grant names its repositories as its list does**: `owner/repo`, every organization a
  `GitHubInstallation` since step 17 (a short name only on a catalog whose own installation names no owner, step 14b); its runs' grants
  copy the list's spelling. A change to the catalog reaches them within 10 minutes (angband-users doesn't watch it).
  **Each organization's calls go through its own installation** (step 14c): for a repository the list names in full,
  the controller uses its owner's placeholder (`GITHUB_TOKEN` plus `__<OWNER>`), so a suspended or uninstalled
  installation fails only its own organization's polls, and the others go on (decision 10). Another organization's
  repositories are declared as the first's, once it's onboarded
  ([another organization](../onboard-organization.md#another-organization)); its labellers need `write` there too.

- **A repository the App can't reach stops the others too.** GitHub refuses the whole token when one of its
  repositories was deleted, renamed, or taken off the App's installation. `Ready` can't say so: the controller's log
  does (`poll`, for every repository). Remove that `Repository`. For one moved to another account, see
  [Moving repositories to another account](../onboard-new-repo.md#moving-repositories-to-another-account).
- **An agent doesn't need one:** `angband up` works on any repository the App covers. A `Repository` is for triggers
  only.
- **Which profiles a trigger may use is an admin's choice:** those of `controller.triggers`, plus
  `controller.profiles`. A profile made for people at a terminal isn't open to anyone who can put a label on.
- **angband-users gives the access, the controller uses it.** From the valid `Repository` objects, angband-users
  writes the controller's AgentGrant and the list its admission policy reads (the ConfigMap
  `angband-controller-repositories`). The controller can write neither, so it can't choose what it watches.

## Declaring a repository

With `api.repositories.enabled`, a user declares a repository themselves, through angband-api ([page 15](15-api.md)),
and writes its triggers. On the web UI, it's the *Repositories* page: saved first, then up or down ([page 16](16-web.md#your-repositories)). With the
CLI:

```sh
angband repositories                                   # the declared ones, whose they are, and whether they're watched
angband repositories declare owner/repo
angband repositories trigger owner/repo angband:implement --profile orca -- orca run implement_tested '{{.Task}}'
angband repositories untrigger owner/repo angband:implement
angband repositories remove owner/repo
```

| Who | May |
|-----|-----|
| **An admin of the repository on GitHub** | Declare it, if Angband's GitHub App reaches it. Being an Angband admin doesn't replace that |
| **Who declared it** | Change its triggers, while still its admin on GitHub; remove it, always |
| **An Angband admin** (`api.admins`) | Change or remove any declared one, and use `--run-as federated` (or `labeller-or-federated`, the same as `labeller` since 15d) |
| **Any other user** | See the list; put a label on (with `write`), which starts a run as them |

- **On a personal account's repository, only its owner is an admin on GitHub:** collaborators get `write` at most, so
  they can't declare it. In an organization, its owners are admins of every repository, and others can be made admins.
- **A user's triggers use the labeller's own access** (`labeller`). This is the API's default, and the only choice
  for a user: with `federated`, they would make every labeller granted the organization's access spend it on their
  repository.
- **The command is the declarer's, the credentials are the labeller's.** Putting a label on runs, with your access,
  a command that the repository's admin wrote. Read it first: `GET /v1/repositories` shows it.
- **How the API asks GitHub.** It calls through the gateway with a placeholder, as an agent does, and one AgentGrant of
  its own: `GITHUB_APP_CHECK`, an App token with `metadata: read`. It lists the repositories this token reaches, then
  reads the permission of the user's account, found by its number, not its handle.
- **What can be declared is the App's installation**, for its admins on GitHub: neither `GITHUB_APP_CHECK` nor
  `GITHUB_APP_TRIGGERS` lists repositories (decision 33). Don't give them one: one grant holds all the watched
  repositories, so one outside the controller's list would stop them all. A test checks the shipped catalogs.
- **Those from the values** (`controller.repositories`) have no declarer. The API refuses to change them, even for
  an Angband admin: ArgoCD would put them back.
- **Not removed while a run is going.** The controller's access goes with the `Repository`, so the run couldn't report its end and its
  issue would stay on `angband:running`. `remove`, and taking the last trigger away, are refused until then, and name the issues: they're in the object's
  `status.running`, which the controller writes before it starts a run. Runs have a deadline, so it doesn't last. `kubectl delete` isn't stopped.
- **Suspending a user leaves their repositories.** Their triggers still run as whoever puts the label on. Remove them
  with `angband repositories remove`.

## Who may start a run, on what

| Check | Why |
|-------|-----|
| **The label's author has `write` on the repository** (from the issue's events, then GitHub's permission API: `admin` or `write`) | GitHub lets `triage` add labels too: the label alone isn't enough. A refused label is removed, with a comment saying who put it on and with which permission |
| **The issue wasn't edited since the label** (GraphQL `lastEditedAt` for the body, `renamed` events for the title; an edit in the label's second counts), whoever edited it | The label approves the text as it was. An edit asks for the label again. The run's command takes the title and body only, never the comments. The labeller needn't be the issue's author: a maintainer labelling someone's report vouches for its text |
| **What ran, said** (step 15c): the "Started" comment gives the text's last edit (or "never edited") and the first 12 hex digits of its SHA-256 (the title, a blank line, the body); the run's Job holds the whole hash (annotation `angband.io/task-sha256`) | Afterwards, anyone can tell which text the labeller vouched for, even once the issue has changed |
| **The text is at most 32 KiB** | It becomes one argument of the command |
| **One run per issue: the label is the lock** | The controller removes the trigger label before anything else (a 404: someone else took it), then adds `angband:running`. At the end, `angband:done` or `angband:failed`. Labelling again starts a new run |
| **At most `controller.maxRuns` at once** (2 by default), cluster-wide | Past it, an issue waits, and is told so once (even across a controller restart) |
| **A subscription only if allowed** | A run (always its labeller's, below) may use its labeller's own subscription, the cluster's default since step 15d, only with `controller.allowPersonal: true`; profiles can't hold `CLAUDE_OAUTH` at all (7g). Whether a subscription's terms allow unattended runs is the operator's call ([page 12](12-claude-subscription.md)) |

## Whose run it is

**A run is always its labeller's** (step 15d of [the plan](../../plans/several-organizations.md)): the label's
author must be an active `User` ([page 14](14-users.md)) (their GitHub handle, ignoring case), and the run goes **in
their namespace** ([page 6](06-agents.md)). Anyone else's label, even with `write`, is refused, with a comment; so is
that of a user no admin granted the repository's organization
([page 14](14-users.md#the-organizations-a-user-works-in-by-grant)). A
trigger's **`runAs`** says only which access the run uses ([plan 7g](../../plans/phase-7g-users.md), decision 10):

| `runAs` | The run's credentials |
|---------|-----------------------|
| **`labeller`** (the default in the values, in a `Repository` and through the API) | **The labeller's own**: their `angband-user` preference, else the cluster's default, their subscription (`personal`) |
| **`federated`** (an Angband admin's only, through the API) | **The organization's access** (the choice marked `byGrant`), whatever the labeller prefers, if an admin granted it to them on the repository's organization for runs; else refused, the comment saying what to do (`angband users federated <handle> <org> runs`) |
| **`labeller-or-federated`** | The same as `labeller` since 15d (before, anyone else's label ran as no one) |

- **Before 15d**, `federated` (the default then) ran as no one, in the shared agents' namespace, with
  `controller.credentials`. Those runs are gone, and so is `controller.credentials` (the chart refuses it). Admins
  still see the old ones until their TTL ends ([the web UI](16-web.md#your-runs), `angband runs --organization`).
- **A personal subscription is refused unless allowed.** If the run's choice is the labeller's subscription (their
  preference, or the cluster's default), the run is refused, saying so, unless `controller.allowPersonal: true`. The
  comment says what to do: an admin allows subscriptions, or the labeller prefers the organization's access (*Settings*,
  on the web UI), once an admin has granted it them for runs (`angband users federated <handle> <owner> runs`).
  **Whether a subscription may serve a triggered run is for you to check against its terms** (the chart leaves it
  off). With it allowed, angband-authz gives the run the labeller's own value, as for their agents
  ([page 4](04-credential-sources.md)); with no value stored, the run fails to start with what to do.
- **The organization's access is the grant's (step 15b).** If the labeller's own choice is `federated` (marked
  `byGrant`) and no admin granted it to them on the repository's organization for runs, the run uses their
  subscription instead, so it goes as the point above says; refused, the comment also says to ask an admin
  (`angband users federated <handle> <org> runs`). [Page 14](14-users.md#the-organizations-claude-access-by-grant).
- **A labeller's run carries the user's label** (`angband.io/user`, their id) on its Job and grant. The policies
  check it is the namespace's own, and none in the shared namespace.
- **The issue never shows a user's id:** "as @alice, in their namespace". A refusal that would name it (angband-authz's
  message) shows `<id>` instead.
- **A preference that isn't one of the cluster's choices** is refused with the reason; the API failing is tried again
  at the next poll.

**The command is a list of arguments, never shell text.** Each argument is a template that fills in one whole
argument: `{{.Task}}` (the title, a blank line, the body), `{{.Number}}`, `{{.Title}}`, `{{.URL}}`, `{{.Owner}}`,
`{{.Repo}}`. Whatever the issue holds stays one argument.

## What comes back to the issue

- **"Started run `<name>`"**, with who put the label on, and `angband output <name> -f` for people with access to
  the cluster.
- At the end, **the outcome** (succeeded, failed with its exit code, stopped at its deadline, or the wrapper's reason)
  and **the PRs a bot opened on the repository since the run started**: best effort, as another run's PRs at the same
  time would show too.
- **Never the run's output.** It may quote the issue, an error page or anything else. It stays in the cluster
  (`angband output`) until the Job's `ttlAfterFinished` (an hour).

## The controller's rights

| Layer | What it allows |
|-------|----------------|
| **RBAC** (Role in the agents' namespace) | AgentGrants, Jobs, pods (read), the agents' ConfigMap, its Lease; and the gateway Service in the egress namespace. No Secrets |
| **RBAC, cluster-wide** | Read the `User` and `Repository` objects |
| **RBAC in each user's namespace** (for triggers that run as their labeller) | The same AgentGrants, Jobs and pods, and two ConfigMaps by name: the agents' and `angband-user` (the user's preferences, read only) |
| **ValidatingAdmissionPolicy** `angband-controller-grants`, bound to its ServiceAccount in every agents' namespace (`angband.io/agents`) | A grant it creates holds only the trigger profiles' secrets (and the credentials a user may choose: not `CLAUDE_OAUTH` unless `allowPersonal`), the user label of its namespace (none in the shared one), a scope of one repository, an expiry within the runs' deadline (plus 6 minutes), its `created-by` label and a run's name. It may only add the Job of the same name as owner, and only delete grants it created. Ownership is read from the object as it was, so an update can't adopt someone else's grant |
| **ValidatingAdmissionPolicy** `angband-controller-repositories` | That repository is a watched one: in the list angband-users writes |
| **ValidatingAdmissionPolicy** `angband-users-repositories`, bound to angband-users | The controller's own grant holds `GITHUB_APP_TRIGGERS` only, scoped to named repositories, on `api.github.com`: angband-users can give it nothing more, nor write another agent's grant |
| **ValidatingAdmissionPolicy** `angband-api-repositories`, bound to angband-api and the users it acts as | angband-api declares a repository only in a user's name, changes or removes only those, never whose or which one it is, and gives the organization's access only to one an Angband admin declared. An Angband admin changes or removes a user's, as themselves |
| **ValidatingAdmissionPolicy** `angband-controller-jobs` | A Job it creates runs a trigger profile's image, with no host namespaces, no `hostPath`, no privileged container, the issue's label, and its namespace's user label. It has no identity in the cluster: the namespace's `default` ServiceAccount (no other, by either field), its token neither mounted nor projected. The Job controller creates the pods, so the Job is the one place to check this. Pod Security `restricted` on the namespace covers the rest |
| **NetworkPolicy** | Like every agent, the gateway and DNS; and the API server |

RBAC can't look inside an object; the policies can. Each refusal is tested with the controller's own token, with a
control (the same request as an admin) in T113. CEL has no clock: the policy bounds the expiry from the grant's
`creationTimestamp`. What it can't check, that the owner Job really exists, the controller sets and the tests check.

## Setting it up

1. **The GitHub App:** add `issues: write` to its permissions and **accept it on the installation**. Then the catalog
   may ask for it: the other way round, GitHub refuses every token of the secret.
2. **The catalog** (`deploy/catalog/grants.yaml`, applied with `scripts/render-grants.sh <env>`): `GITHUB_APP_TRIGGERS`,
   a github-app secret with `issues: write` and `pull_requests: read`, with no list of repositories: every
   repository of the App's installation. For `api.repositories`, `GITHUB_APP_CHECK` too: `metadata: read`,
   `installation: true`, no list either.
3. **ArgoCD's AppProject** allows the policy kinds and `Repository` (`scripts/render-argocd.sh <env> | kubectl apply -f -`).
4. **The values:**

   ```yaml
   controller:
     enabled: true
     image: {pullPolicy: Always}
     repositories: [AngbandSpikeOrg/angband-scala]
     triggers:
     - label: "angband:implement"
       profile: orca
       command: [orca, run, implement_tested, "{{.Task}}"]
   ```

   `controller.profiles` adds profiles that other `Repository` objects' triggers may use: their `Profile` objects get
   `triggers: true`, and angband-users and angband-api read that. An admin may also declare one through angband-api
   ([page 15](15-api.md#profiles-declared-by-an-admin-step-12b)); its secrets and image then join what runs may hold
   (`angband-controller-limits`, written by angband-users). The chart refuses to
   render an interval under 15 s, `maxRuns` under 1, an unknown profile, `controller.credentials` (gone in step 15d:
   every run is its labeller's), or an unknown `runAs`. `controller.allowPersonal: true` lets runs use their labeller's
   subscription, the default: read its terms first.
   The controller reads this configuration once, when it starts; a new one restarts its pod (a checksum of it on
   the pod, since #244). A controller deployed before that keeps the old values until restarted by hand:
   `kubectl -n angband-agents rollout restart deployment/angband-controller`.
   `api.repositories.enabled: true` lets users [declare theirs](#declaring-a-repository).
5. **The label** exists on the repository. Then put it on an issue, as someone with `write`.

**A new controller image under the same tag** (`master`) isn't picked up by a sync: the Deployment's spec doesn't
change. Restart it, **after** CI has published the image (`kubectl -n angband-agents rollout restart deploy/angband-controller`).

## A new pod's network

On OrbStack, a new pod's first connection was refused "after 0 ms": its network rules weren't in place yet. Kubernetes
has no portable signal for that, and `ping` can't stand in (a Service ClusterIP doesn't answer ICMP, pods have no
`CAP_NET_RAW`, the policy allows TCP only). So:

- **the run's wrapper** retries the clone only when git reports a connection failure (`Failed to connect`, `Could not
  resolve host`, …), each second for up to 30 s (`ANGBAND_NETWORK_WAIT`). Any other failure is reported at once,
  with git's own line;
- **the controller** waits, up to 30 s, for a TCP connection to the gateway before its first poll.

## Tests

| Test | What it shows |
|------|---------------|
| T102–T107 | Runs: a clone with working credentials, a failing command's exit code, no access after the end, the grant gone with the Job, the deadline, an image without a supported contract (exit 125), `down` |
| T108 | A writer's label (Alice's: a user, since every run is its labeller's): a run, its PR, `angband:done`, the PR in the comment |
| T109 | A triager's label: refused, the label removed, and why |
| T110 | An edit after the label (body, or in the same second): refused |
| T151 | An edit after the label (the title, by the issue's author): refused, then run once labelled again; its "Started" comment gives the text's last edit and hash, and its Job the whole hash |
| T111, T112, T114 | `maxRuns: 1`: the second issue waits (told once), the controller restarted mid-run (no second run, the end still reported), then the second issue's failure (exit 7) on it |
| T113 | The controller's token: every refusal of the policies (a ServiceAccount or its token in a Job included), each with its admin control; no Secrets |
| T126a–d | The chart's `Repository` is watched, and only it; another made while everything runs: not watched with a profile triggers may not use, then its label starts its own trigger and no other repository's; removed, the controller's access goes |
| T126e | angband-users' identity: the controller's grant with another secret or host, or another agent's grant, is refused |
| T127a | Declaring: refused for someone with only `write` on GitHub, an Angband admin included, and where the App isn't; its GitHub admin declares it |
| T127b | Its label starts its own trigger, as the labeller, in their namespace; while it runs, the repository can't be removed, nor lose its last trigger |
| T127c | Nobody else changes or removes it; only an Angband admin gives it `federated`; the values' own can't be changed |
| T127d | angband-api's identity and an admin's: every refusal of the policy, each with its control; its one grant holds `GITHUB_APP_CHECK` only |
| T127e | Removed by who declared it |
| T115 | No ArgoCD marker on a triggered run |
| T118a | `runAs: labeller`: a user's label runs in their namespace, with their user label; the comment names their handle, never their id. T152b: with no preference, on their subscription (the default) |
| T118b | A writer who isn't a user: refused, with a comment |
| T118c | The labeller's preference is the organization's access, granted to her for runs: her run has it. A subscription with `allowPersonal` off (refused, saying so) is unit-tested: e2e allows it |
| T118d | The controller's token: a grant with another user's label in Alice's namespace, none there, or one in the shared namespace: denied by the policy (the control: Alice's label in her namespace) |

Stage 1, on kind against the fake GitHub, which the tests drive as its owner or a triager through the API server's
service proxy (T118: two writers, a user and someone who isn't one). Stage 2 is by hand on OrbStack: the first triggered run there (issue #4 of `angband-scala`) ran Orca's
`implement_tested`, opened a PR with passing tests, with 0 denies. A label from an account without `write` hasn't
been tried on real GitHub (no second account): the fake covers it.
