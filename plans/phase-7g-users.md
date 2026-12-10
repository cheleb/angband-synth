# Phase 7g: users

**Status: done (2026-12-10).** Proposed 2026-12-09. Asked for before 7c and 7e, as two challenges: how federation and a subscription
are chosen (runs especially), and agents and runs in a namespace per user, with their own secrets. Both are one
question: **whose identity does an agent or a run act with?**

## Goal

- **Each user has a namespace** for their agents and runs, which only they can drive. Their own secrets, such as their
  Claude subscription, are usable by their agents and runs only.
- **The Anthropic credential is a choice of its own**, not a profile name: federation (the organization's) or the
  user's own subscription.
- **A triggered run can act as the person who put the label on**, in their namespace, with their credential, when the
  trigger says so.

Users are a **fixed list** in the values for now. A later onboarding flow (sign up, a namespace, putting one's own
secrets) should only have to write the same things this plan writes by hand.

## What exists (checked 2026-12-09)

- **One agents' namespace,** `angband-agents`. angband-authz watches pods and AgentGrants there only
  (`ANGBAND_AGENT_NAMESPACE`). The identity map already records each pod's namespace.
- **RBAC is per namespace:** `angband-agent-operator` (grants, StatefulSets, Jobs, pods, `pods/exec`, `pods/log`) and,
  in the egress namespace, `angband-agent-logs`. **So anyone allowed to run agents can `exec` into anyone's agent**,
  read its workspace, and act with its grant, a subscription's included. NetworkPolicies keep agents from reaching
  each other; nothing keeps users from reaching each other's agents.
- **One global catalog** (a ConfigMap in the egress namespace). A grant may name any catalog secret, within its
  ceilings. `CLAUDE_OAUTH` is one per environment; "one person per environment" is a rule in the docs, not enforced.
- **angband-authz mounts exactly one Secret,** `angband-real-secrets`, written by one ExternalSecret from
  `angband/<env>/<KEY>` in OpenBao. A changed value is picked up from the files, with no restart.
- **The Anthropic credential lives in the profile:** `repo-rw` and `orca` (federation, `ANTHROPIC_AUTH_TOKEN`), and
  their copies `repo-rw-sub` and `orca-sub` (`CLAUDE_OAUTH`, `CLAUDE_CODE_OAUTH_TOKEN`). The CLI refuses a profile
  setting both variables. Every new harness or repository shape would double the list.
- **Triggered runs** name a profile; the chart and the controller refuse one holding `CLAUDE_OAUTH`. They run in
  `angband-agents`, as nobody.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **Who the users are** | **A fixed list in the values, identity only:** `users: [{id: <uuid>, github: <handle>, kube: {user: <name>} or {group: <name>}}]`. The `id` (a UUID, generated once) names everything durable; the GitHub handle maps a label's author to a user (decision 11); `kube` is who Kubernetes authenticates (the RoleBindings' subject). A handle or a Kubernetes name can change without renaming anything. The list is the admin's (git); **what a user chooses for themselves isn't in it** (decision 15). |
| 2 | **A namespace per user** | **`angband-u-<id>`** (46 characters), labelled `angband.io/agents: "true"` and `angband.io/user: <id>`, rendered by the chart from the list: the namespace (PSA `restricted`, outside the mesh), its default-deny and gateway-and-DNS NetworkPolicies, the `angband-agents` ConfigMap, the two Roles. ArgoCD owns them; removing a user from the list keeps the namespace (`Delete=false,Prune=false`, as today), so their workspaces aren't lost by an edit. **`angband-agents` stays**, for the controller and for runs that act as no one (decision 10). |
| 3 | **Who may drive which agents** | **A user's RoleBindings exist in their own namespace only**, to the chart's `angband-agent-operator`, for their `kube` subject. No one but a cluster admin can `exec` into another user's agent: the flaw above is closed by plain Kubernetes. The CLI already follows the context's namespace: a user's kubeconfig names theirs. |
| 4 | **angband-authz across namespaces** | It watches pods and AgentGrants in **every namespace labelled `angband.io/agents: "true"`** (a label selector, not a list: a new user needs no restart), and looks up a pod's grant **in the pod's own namespace**. The gateway's and authz's NetworkPolicies admit those namespaces by the same label; trust-manager's Bundle targets it. Its RBAC becomes a ClusterRole for pods and AgentGrants (read, and grants' status), bound once. |
| 5 | **A user's own secrets** | **Catalog secrets gain a scope:** `scope: user` declares a *personal* secret, such as `CLAUDE_OAUTH`. A grant names it as usual; angband-authz takes the value **of the grant's namespace's user**. Bob's agent can't use Alice's value, whatever its grant says, and one profile serves everyone. **The values:** OpenBao at `angband/<env>/users/<id>/<KEY>`, synced by one ExternalSecret per user into a Secret `angband-user-<id>` **in the egress namespace**, never the user's (someone who can create pods there could mount it). angband-authz mounts them through a projected volume (`users/<id>/<KEY>`): adding a user rolls angband-authz once (two replicas and a disruption budget: no outage). A personal secret with no value for that user is "unavailable" for that grant only. |
| 6 | **The Anthropic credential: its own choice ("split the axes")** | **Profiles say what an agent may touch on GitHub and which tools it runs; the Anthropic credential is chosen apart.** The chart's `agents.anthropic` maps each credential to what it adds: `federated: {secret: ANTHROPIC_FEDERATED, env: ANTHROPIC_AUTH_TOKEN}`, `personal: {secret: CLAUDE_OAUTH, env: CLAUDE_CODE_OAUTH_TOKEN}`, each with `hosts: [api.anthropic.com]`. **`angband up … --anthropic federated or personal`**; the default is the user's own (decision 15), else `agents.anthropic.default`. The CLI composes the grant from the profile plus exactly one credential, so "both variables in one profile" can't happen any more. |
| 7 | **Profiles, simplified** | **A profile may no longer name an Anthropic secret, variable or host**: the CLI refuses it, with a message naming `--anthropic`. **`repo-rw-sub` and `orca-sub` go**; `repo-rw` and `orca` drop `ANTHROPIC_FEDERATED`, `ANTHROPIC_AUTH_TOKEN` and `api.anthropic.com`. The ConfigMap's format becomes **4** (`anthropic`); the CLI reads 1 to 4, an older CLI refuses 4. Adding a harness later (7c) adds a credential kind, not a copy of every profile. |
| 8 | **Who may use a personal credential** | `personal` needs the namespace's user to have the value; there's no fallback, it fails clearly ("no CLAUDE_OAUTH for this user: `store.sh put --user …`"). The shared namespace `angband-agents` has no user, so `personal` is refused there. |
| 9 | **Storing one's own value** | For now, by an admin or by the user with a **per-user writer token**: `store.sh setup-user --env E --user <id>` creates an OpenBao policy writing only `angband/<env>/users/<id>/*` and a token for it (a file handed to the user); `store.sh put --env E --user <id> KEY -` uses it. **Later**, the onboarding flow replaces the hand-over with the user's own login to OpenBao (OIDC); the paths and the Secret names don't change. |
| 10 | **Runs: whose credential, a policy per trigger** | A trigger says `anthropic:` **`federated`** (today: the organization's, in `angband-agents`), **`labeller`** (the run acts as the label's author: in their namespace, with their default credential, so their subscription if that's theirs; refused if the author isn't a user), or **`labeller-or-federated`** (the same, else `federated` in `angband-agents`). **Whether a subscription may serve `labeller` runs is for you to check against its terms**: the controller refuses `labeller` with `personal` unless `controller.allowPersonal: true`. OrbStack keeps `federated` until you decide. |
| 11 | **Mapping a label to a user** | The label's author (from the issue's events, as today) is matched to `users[].github`, **case-insensitively**, and still needs `write` on the repository (decision 3 of 7d stands). A run's labels record the user's `id`. |
| 12 | **The controller's rights across namespaces** | Its Role is rendered in each user's namespace too, and its two admission policies bind by the namespace label instead of one name. Their parameters add the personal secrets (decision 5). It still can't touch a grant or Job it didn't create, in any namespace. |
| 13 | **Logs: each user sees their own** | **Today** the decisions are only in angband-authz's pods' stdout (the OTLP export reaches the collector, but no log store keeps it: phase 4b, part 2), and `angband logs` reads them with `pods/log` in the egress namespace. That Role can't be narrowed to one's own lines: the CLI's filter is a convenience, not a boundary, so a user sees every user's decisions (hosts, paths, never values). **In 7g: a small query service, `angband-logs`** (Go, in the egress namespace, reached through the API server's service proxy, like angband-cache's admin API). The caller's own Kubernetes token comes in a header (the proxy consumes `Authorization`); the service asks Kubernetes who it is (TokenReview) and whether they may read pods in the namespace asked about (SubjectAccessReview), and answers with that namespace's lines only. It reads angband-authz's pod logs itself; **users lose `pods/log` in the egress namespace**. The boundary is Kubernetes RBAC, per namespace. **Retention is unchanged** (until the kubelet rotates the log, or the pod goes): not made worse, and what 4b part 2 is for. **Later, a log store with tenants** (Loki, one per namespace) goes **behind the same service**: it queries Loki instead of the pods, and the CLI and its RBAC don't change. Rejected: a filter in the CLI only (no boundary); Loki alone (it has no authentication: something must map a user to a tenant anyway). |
| 14 | **Onboarding, later** | Not in 7g. Built so that it can come: everything a user needs is derived from the list entry (decision 1), their namespace's preferences (decision 15) and the per-user OpenBao path (decision 9). A sign-up flow would write the entry (or its equivalent, a CRD); the user would manage their preferences and secrets themselves. |
| 15 | **A user's own preferences** | **Not in the list, not in OpenBao:** a preference (the default credential) isn't a secret, and the CLI and the controller must read it; nor should it need a PR to the admin's list. **A ConfigMap `angband-user` in the user's namespace** (`anthropic: federated or personal`), which the user may edit there (the chart's Role allows it, on that name only). The CLI reads it for `up`, the controller for `labeller` runs (decision 10); without it, the environment's default (`agents.anthropic.default`). The credential's value itself stays in OpenBao (decision 5). |

## Steps

1. **The credential, split** (decisions 6–7), with no users yet: `agents.anthropic` in the chart, ConfigMap format 4,
   `--anthropic` in the CLI, profiles cleaned, the `-sub` profiles removed, e2e values updated. Unit tests: the
   composition, the refusals, format 4. e2e: T99 via `--anthropic personal` instead of `repo-rw-sub`. Small on its own,
   and useful even if the rest waits.
   **Built** (#86) with one change: the chart's map is `agents.credentials.<provider>` (`anthropic` its only provider,
   `default` and `choices`), and the CLI takes `--credential provider=choice` with `--anthropic` as its shorthand, so
   a later harness (7c) adds a provider in values, not code. Wherever this plan says `agents.anthropic`, read
   `agents.credentials.anthropic`. The controller's runs get `controller.credentials` (default: the cluster's), and
   both the chart and the controller refuse a subscription once the choice is resolved.
2. **Users and their namespaces** (decisions 1–4, 15): the list, the rendered namespaces and Roles, the `angband-user`
   ConfigMap read by the CLI, angband-authz across namespaces, the NetworkPolicies and Bundle by label. Chart tests per
   user. **`angband-logs`** (decision 13): the service, its proxy route, the CLI's `logs` through it, `pods/log` taken
   away from users.
   **Split in two.** 2a (#93): the users, their namespaces and RBAC, angband-authz across namespaces by label, the
   `angband-user` preference. Each user's namespace must also be in trust-manager's `targetNamespaces` (a fixed list
   where it may write): listed in the values' comment and the cheatsheet, checked by `angband-check-prereqs`. Until
   2b, users are bound to `angband-agent-logs` in the egress namespace (needed for the gateway's address and `logs`).
   2b (#95): `angband-logs`, its own image; decisions now carry the pod's namespace; `angband-agent-logs` loses
   `pods/log` and gains the service's proxy; a caller with a client certificate (no token to pass on) reads directly,
   which only an admin may.
3. **Personal secrets** (decisions 5, 8–9): `scope: user` in the catalog, the per-user ExternalSecrets and Secrets,
   the projected volume, `store.sh setup-user` and `put --user`.
   Done as planned, with three choices the decisions left open:
   - **The refusal is the grant's.** A grant naming a personal secret is not accepted when its namespace has no user,
     or its user no value (reason `NoPersonalValue`, with the `store.sh` command), and `up` stops with that message.
     So "unavailable for that grant only" (decision 5) means the whole grant, not only its Anthropic calls. A value
     stored later accepts it within a refresh, with no restart. The user is the namespace's label, read when the grant
     is, never the grant's own.
   - **One ExternalSecret and Secret per user and key** (`angband-user-<id>-<key>`), not one per user: a key missing
     from the store fails a whole ExternalSecret, and one user's missing value must not hide their others. These
     are owned and deleted with the value (`creationPolicy: Owner`, `deletionPolicy: Delete`), unlike the
     environment's: a user removed from the list, or a value deleted, is gone from angband-authz too.
   - **`secretStore.personalKeys` lists the personal keys.** A projected Secret needs `items` to land under
     `users/<id>/`, so the chart must know the keys, and OrbStack's catalog isn't the chart's. When the chart renders
     the catalog, it checks the list against the scope-user secrets, both ways.
4. **Runs as the labeller** (decisions 10–12): the trigger policy, the mapping, runs in the user's namespace, the
   controller's Roles and policies across namespaces.
   Done as planned, with these choices the decisions left open:
   - **The trigger's field is `runAs`** (`federated`, `labeller`, `labeller-or-federated`), not `anthropic:`: since
     step 1 the credentials are per provider, and the policy is about whose identity the run acts with, not one
     provider. A labeller's run gets every provider's choice resolved: the user's preference, else the cluster's
     default. `controller.credentials` stays the federated runs' only.
   - **`labeller-or-federated` falls back only when the author isn't a user.** A user whose subscription isn't allowed
     is refused, not run federated: what they asked for isn't silently swapped.
   - **The controller's Role is in the users' namespaces only when a trigger runs as its labeller**, with the two
     ConfigMaps by name (the agents' and `angband-user`) and no Lease. The policies bind by the agents' label
     (`angband.io/agents`), and both hold a run's `angband.io/user` label to its namespace's (none in the shared one).
   - **A user's id never reaches an issue.** angband-authz's refusal names it (with the `store.sh` command), and a
     public repository's comment would show it: the controller writes `<id>` instead. The handle names them there.
   - **A preference that isn't one of the cluster's choices refuses the run** (the user's to fix); the API failing is
     tried again at the next poll.
5. **The tests**, stage 1 with two users, each with its control:
   - Bob can't `exec` into Alice's agent, nor list her pods (Alice can);
   - Bob's grant naming `CLAUDE_OAUTH` gets Bob's value, never Alice's (the fake upstream tells them apart);
   - a user with no personal value: `--anthropic personal` refused with its message;
   - a `labeller` trigger: Alice's label runs in her namespace; an unknown author is refused;
   - a profile naming an Anthropic secret is refused by the CLI;
   - `angband logs` for Bob's agent works for Bob; Alice asking about Bob's namespace is refused (the service's SAR);
     a token that isn't one is refused; Alice can no longer read angband-authz's pod logs directly;
   - a user's `angband-user` preference picks the default credential; the flag overrides it.
6. **Docs:** a guide page on users; pages 6, 12 and 13 updated; the cheatsheet; `docs/learnings.md`. The Wiremap
   model: user namespaces as groups.
   **Docs done** (page 14, "Users"; pages 6, 9, 12 and 13 link to it; the cheatsheet). **The Wiremap model waits for
   OrbStack's first user:** its topology is OrbStack's values, which have no `users` yet, so there is no user
   namespace to make a group of. Its `go 1.27.4` anchors, stale since #99, now say `go 1.27.5`.
   **You on OrbStack** (#108), as you chose: the entry committed in `orbstack.yaml` (a random id, your public handle),
   and a ServiceAccount token for your identity, made by `scripts/user-context.sh`, in `angband-users`, a namespace
   where only an admin creates pods. `CLAUDE_OAUTH` is personal there. The Wiremap model has your namespace as a group
   (agents and runs), now a convention. The steps on the cluster are in #108's description.

Step 1 alone first; then 2–3; then 4–5; then 6.

## Done when

- [x] Two users on kind: neither can drive or read the other's agents and runs; each one's personal secret reaches
      only their own agents. T116a–b, T117a–d (e2e, 2026-12-09).
- [x] `--anthropic federated` and `--anthropic personal` choose the credential, with one profile for both; no
      profile names an Anthropic credential. Step 1 (#86), T99, T116c.
- [x] A `labeller` trigger runs in the label author's namespace with their credential; `federated` behaves as in 7d.
      T118a–d, and T108–T115 unchanged (#104).
- [x] `angband logs` shows a user their own agents' decisions, and nothing of another user's (refused, with a control).
      T116d (#95).
- [x] On OrbStack: you as a user, your agents in your namespace, your subscription as your personal value.
      2026-12-10: your agent in `angband-u-<your id>`, from your own context (`user-context.sh`), its grant accepted
      with `CLAUDE_OAUTH`; `claude` works there, and angband-authz allowed its `api.anthropic.com` calls with your
      value (#108, #110).

## Not in this plan

- The onboarding flow (decision 14), OIDC to OpenBao for users, and a log store (decision 13: later, behind `angband-logs`).
- Quotas per user (CPU, memory, number of agents): with 7e, where resources matter.
- Users of Kubernetes groups beyond a RoleBinding subject (no group sync).
