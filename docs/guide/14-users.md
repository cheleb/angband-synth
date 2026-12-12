# 14. Users: a namespace, credentials and runs of one's own

Before phase 7g, everyone who could run agents shared one namespace, `angband-agents`. Anyone there could `exec` into
anyone's agent and act with its grant, a Claude subscription included. **Users** fix that: each one has a namespace
that only they can drive, their own secrets, and triggered runs that act as them. Plan:
[`plans/phase-7g-users.md`](../../plans/phase-7g-users.md).

The question behind all of it: **whose identity does an agent or a run act with?**

## Who the users are

A fixed list in the values, kept by the cluster admin (git), identity only:

```yaml
users:
- {id: a11ce000-0000-4000-8000-000000000001, github: alice, kube: {user: alice@example.com}}
- {id: b0b00000-0000-4000-8000-000000000002, github: bob, kube: {group: team-bob}}
```

| Field | What it is for |
|-------|----------------|
| **`id`** | A lowercase UUID (`uuidgen \| tr A-F a-f`), generated once. It names everything durable: the namespace, the store paths, the Secrets. A handle or a Kubernetes name can change without renaming anything |
| **`github`** | Maps a label's author to the user (triggered runs, [page 13](13-triggers.md)), ignoring case |
| **`kube`** | Who Kubernetes authenticates: exactly one of `user` and `group`, the RoleBindings' subject |
| **`githubId`** | The GitHub account's number (`gh api users/<handle> --jq .id`): what angband-api matches a login on ([page 15](15-api.md)). Required when the API is on |

The chart refuses an id that isn't a UUID, an id or a handle twice (handles compared ignoring case), and a `kube` with
neither or both. **What a user chooses for themselves isn't in this list** (below): their preferences, and their
secrets' values.

## A namespace of their own

Each user gets **`angband-u-<id>`**, rendered by the chart from the list:

- the namespace, labelled `angband.io/agents: "true"` (angband-authz trusts pods there) and `angband.io/user: <id>`
  (whose it is), with Pod Security `restricted`, outside the mesh;
- its default-deny NetworkPolicy, and the one letting agents reach the gateway and DNS ([page 7](07-network-lockdown.md));
- the `angband-agents` ConfigMap (the CLI's defaults, [page 6](06-agents.md));
- the Roles `angband-agent-operator` (agents and runs) and `angband-user` (their preferences), **bound to that user
  only**, and in the egress namespace `angband-agent-logs` (angband-logs and the gateway's address).

Only a cluster admin can label a namespace, so a user can't make one of theirs into someone else's. **angband-authz
follows the label, not a list:** it watches pods and grants in every namespace labelled `angband.io/agents`, so a
new user needs no restart. Through the API (`angband login`, [page 15](15-api.md)), the namespace is the one their
GitHub account maps to, with nothing to configure; through a kubeconfig, its context names their namespace, and the
CLI follows it.

**Removing a user from the list keeps their namespace** (ArgoCD's `Delete=false,Prune=false`, as for the shared
one): their workspaces aren't lost by an edit. Deleting it is a cluster admin's act. `angband-agents` stays too, for
the controller and for runs that act as no one.

## What one user can't do to another

| Bob tries to… | What stops him |
|---------------|----------------|
| list, `exec` into or read the logs of Alice's agents | Kubernetes RBAC: his RoleBindings are in his namespace only |
| use Alice's subscription | angband-authz gives a grant **its namespace's user's** value, whatever the grant says |
| read Alice's decisions with `angband logs` | angband-logs answers only for namespaces where the caller may read pods (SubjectAccessReview) |
| change Alice's preferences | the `angband-user` Role is bound in her namespace, to her |
| put his label on a run in Alice's namespace | nothing he can do: the controller's policies hold a run's user label to its namespace's |

## Credentials: chosen apart, and per user

**A profile says what an agent may touch and which tools it runs; the Anthropic credential is chosen apart**
([page 6](06-agents.md)): `angband up … --anthropic federated` (the organization's, through federation) or
`--anthropic personal` (the user's own subscription, [page 12](12-claude-subscription.md)). One profile serves both.

**A user's default** is in a ConfigMap of their own, in their namespace, which they may edit:

```sh
kubectl create configmap angband-user --from-literal=anthropic=personal
```

The order is: the flag, then the user's `angband-user`, then the cluster's default (`agents.credentials.anthropic.default`).
A preference isn't a secret, and isn't the admin's either: it isn't in the list, nor in the store.

## Personal secrets

A catalog secret marked **`scope: user`**, such as `CLAUDE_OAUTH`, has **a value per user**: `angband/<env>/users/<id>/<KEY>`
in the store, synced into a Secret in the egress namespace (never the user's), which angband-authz mounts. An agent
in `angband-u-<id>` gets that user's value; with no user (the shared namespace) or no value, its grant isn't accepted
and `up` says what to store. The admin hands each user a store token that writes their own values only
(`scripts/store.sh setup-user`). Details: [page 12](12-claude-subscription.md#each-users-own-phase-7g).

## Decisions: each user sees their own

`angband logs` goes through **angband-logs**, which asks Kubernetes who the caller is and whether they may read pods
in the namespace asked about, and answers with that namespace's decisions only. Users don't read angband-authz's
pod logs themselves any more. Details: [page 6](06-agents.md).

## Triggered runs, as the label's author

A trigger with **`runAs: labeller`** runs as the person who put the label on, if they're a user: **in their
namespace, with their own default credentials**. `labeller-or-federated` falls back to the organization's for anyone
else; `federated` (the default) is the shared namespace, as before. Their subscription only serves such a run with
`controller.allowPersonal: true`: **whether its terms allow it is for you to check.** Details:
[page 13](13-triggers.md#whose-run-it-is).

## Adding a user

In this order: each step needs the one before it. It is how the first user was added on OrbStack (#108).

1. **Their values first, if any** (a personal key, such as their subscription): `scripts/store.sh setup-user --env
   <env> --user <id>` makes a store token that writes their values only, a file to hand to them. They run `claude
   setup-token`, then `scripts/store.sh put --env <env> --user <id> CLAUDE_OAUTH -` (paste it, then Ctrl-D). An admin
   can `put --user` too. Stored before the sync, their ExternalSecret syncs at once.
2. **The list:** an entry in the values' `users`, with a new id (`uuidgen | tr A-F a-f`); merge it.
3. **Sync** (ArgoCD, or `helm upgrade`): their namespace, its Roles and NetworkPolicies, and their Secret per personal
   key. angband-authz rolls once if the environment has personal keys (a new projected Secret to mount); two
   replicas and a disruption budget keep it serving.
4. **trust-manager**, now that the namespace exists: add `angband-u-<id>` to its `app.targetNamespaces` (a `helm
   upgrade`, [the cert-manager README](../../deploy/cert-manager/README.md#adding-an-agents-namespace)). Then
   `scripts/check-prereqs.sh --agents-namespaces <all of them>`: the CA bundle (`angband-ca`) must be in the new
   namespace before an agent starts there.
5. **Their kubeconfig:** a context naming `angband-u-<id>`, for their `kube` identity. For a ServiceAccount identity
   (`kube: {user: "system:serviceaccount:angband-users:<name>"}`), `scripts/user-context.sh <name> <id>` makes it:
   the ServiceAccount in `angband-users` and a kubeconfig holding only its token, `~/.kube/angband-<name>` (run it
   again to renew the token). It lives in `angband-users`, not an agents' namespace: there, anyone who can create pods
   or Jobs (the controller included) could run a pod as it, and act as the user. Check it with `kubectl auth can-i
   create pods --subresource exec` (`can-i create pods/exec` always says no: a subresource is asked with `--subresource`).
6. **Their first agent.** With the API on: `angband login --api https://<api.host>` (with `--ca` when its CA isn't a
   public one), then `angband up <owner/repo>` (with `--anthropic personal` for their subscription); their
   `githubId` in the list is what lets them in. Without it, from their context: `export
   KUBECONFIG=~/.kube/angband-<name>`, then the same commands. Their preference, if any, is theirs to set:
   `angband-user` in their namespace (`PUT /v1/me/preferences` through the API).

**Once per environment, the first time a key becomes personal** (OrbStack's `CLAUDE_OAUTH`, #108): move it from
`secretStore.keys` to `secretStore.personalKeys` in the values, mark it `scope: user` in the catalog, and after the
sync apply the catalog (`scripts/render-grants.sh <env> | kubectl apply -f -`, when the chart doesn't render it).
Between the sync and the catalog, the key works nowhere: the environment's value is gone, and angband-authz doesn't
yet read the users'. Agents in the shared namespace lose it for good (no user there); start new ones from the user's
context. Then the environment's old value can go: `scripts/store.sh delete --env <env> CLAUDE_OAUTH`.

## Not yet

- **Onboarding:** the list is written by hand. A sign-up flow would write the same entry (or a CRD), and the user
  would log in to the store themselves (OIDC) instead of receiving a token file. Nothing else changes.
- **Quotas per user** (CPU, memory, number of agents): with phase 7e.
- **Kubernetes groups** are a RoleBinding subject only: no group sync.
- **A log store with tenants** (Loki), behind angband-logs: the CLI and the RBAC wouldn't change.

## Tests

| Test | What it shows |
|------|---------------|
| T116a | A user's agent runs in their namespace, through the gateway |
| T116b | Another user can't drive or read it |
| T116c | A user's own preference picks the default credential; the flag overrides it; another user can't read it, and the user can't change the chart's ConfigMap |
| T116d | `angband logs`: a user sees their own agents' decisions, and nothing of another's; a bad token is refused |
| T117a | Bob's agent, with the same credential choice as Alice's, gets Bob's value (the fake upstream tells them apart) |
| T117b | A user with no value: refused, saying what to do |
| T117c | `personal` in the shared namespace: refused (no one's value) |
| T117d | A user's store token writes their own values only |
| T118a–d | Triggered runs as the labeller ([page 13](13-triggers.md#tests)) |

Stage 1, on kind, with three users (Alice and Bob with values, Carol without) and the fake upstream. The chart's
own tests (`test/chart`) render each user's objects and check the refusals.
