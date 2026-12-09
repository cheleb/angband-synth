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
  it watches, every `controller.pollInterval` (60 s by default, at least 15 s). Nothing accepts inbound traffic, so
  it works the same on a laptop, a private cluster and a cloud one. That's one API call per repository and trigger
  per interval; the controller logs the hourly count at start-up, and warns past half the installation's limit.
  Webhooks come with a public address (phase 7e).
- **A run** is a Kubernetes Job built from the agent's own pod spec ([page 6](06-agents.md#runs)). Its grant is the
  trigger profile's, narrowed to the repository, and it expires five minutes after the run's deadline. The Job owns
  it, so it goes with the Job.
- **The controller is an agent too:** angband-authz knows it by its pod label, and its GitHub access is its own
  AgentGrant (`GITHUB_APP_TRIGGERS`: `issues: write`, `pull_requests: read`, the watched repositories). It never
  holds a token or the App's key.

## Who may start a run, on what

| Check | Why |
|-------|-----|
| **The label's author has `write` on the repository** (from the issue's events, then GitHub's permission API: `admin` or `write`) | GitHub lets `triage` add labels too: the label alone isn't enough. A refused label is removed, with a comment saying who put it on and with which permission |
| **The issue wasn't edited since the label** (GraphQL `lastEditedAt` for the body, `renamed` events for the title; an edit in the label's second counts) | The label approves the text as it was. An edit asks for the label again |
| **The text is at most 32 KiB** | It becomes one argument of the command |
| **One run per issue: the label is the lock** | The controller removes the trigger label before anything else (a 404: someone else took it), then adds `angband:running`. At the end, `angband:done` or `angband:failed`. Labelling again starts a new run |
| **At most `controller.maxRuns` at once** (2 by default), cluster-wide | Past it, an issue waits, and is told so once (even across a controller restart) |
| **No subscription** | The runs' Anthropic credential (`controller.credentials`, else the cluster's default) can't be `CLAUDE_OAUTH`: refused by the chart and by the controller, and profiles can't hold it at all (7g): unattended runs use the organization's access ([page 12](12-claude-subscription.md)) |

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
| **ValidatingAdmissionPolicy** `angband-controller-grants`, bound to its ServiceAccount | A grant it creates holds only the trigger profiles' secrets, a scope of one watched repository, an expiry within the runs' deadline (plus 6 minutes), its `created-by` label and a run's name. It may only add the Job of the same name as owner, and only delete grants it created. Ownership is read from the object as it was, so an update can't adopt someone else's grant |
| **ValidatingAdmissionPolicy** `angband-controller-jobs` | A Job it creates runs a trigger profile's image, with no host namespaces, no `hostPath`, no privileged container, and the issue's label. Pod Security `restricted` on the namespace covers the rest |
| **NetworkPolicy** | Like every agent, the gateway and DNS; and the API server |

RBAC can't look inside an object; the policies can. Each refusal is tested with the controller's own token, with a
control (the same request as an admin) in T113. CEL has no clock: the policy bounds the expiry from the grant's
`creationTimestamp`. What it can't check, that the owner Job really exists, the controller sets and the tests check.

## Setting it up

1. **The GitHub App:** add `issues: write` to its permissions and **accept it on the installation**. Then the catalog
   may ask for it: the other way round, GitHub refuses every token of the secret.
2. **The catalog** (`deploy/catalog/grants.yaml`, applied with `scripts/render-grants.sh <env>`): `GITHUB_APP_TRIGGERS`,
   a github-app secret with `issues: write` and `pull_requests: read`, its ceiling covering the repositories.
3. **ArgoCD's AppProject** allows the two policy kinds and AgentGrant (`scripts/render-argocd.sh <env> | kubectl apply -f -`).
4. **The values:**

   ```yaml
   controller:
     enabled: true
     image: {pullPolicy: Always}
     repositories: [AngbandSpike/angband-scala]
     triggers:
     - label: "angband:implement"
       profile: orca
       command: [orca, run, implement_tested, "{{.Task}}"]
   ```

   The chart refuses to render an interval under 15 s, `maxRuns` under 1, an unknown profile, or runs whose
   Anthropic credential (`controller.credentials`, else the default) is `CLAUDE_OAUTH`.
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
| T108 | A writer's label: a run, its PR, `angband:done`, the PR in the comment |
| T109 | A triager's label: refused, the label removed, and why |
| T110 | An edit after the label (body, or in the same second): refused |
| T111, T112, T114 | `maxRuns: 1`: the second issue waits (told once), the controller restarted mid-run (no second run, the end still reported), then the second issue's failure (exit 7) on it |
| T113 | The controller's token: every refusal of the policies, each with its admin control; no Secrets |
| T115 | No ArgoCD marker on a triggered run |

Stage 1, on kind against the fake GitHub, which the tests drive as its owner or a triager through the API server's
service proxy. Stage 2 is by hand on OrbStack: the first triggered run there (issue #4 of `angband-scala`) ran Orca's
`implement_tested`, opened a PR with passing tests, with 0 denies. A label from an account without `write` hasn't
been tried on real GitHub (no second account): the fake covers it.
