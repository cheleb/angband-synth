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
| **`kube`** | Optional, for a user who also uses `kubectl`: who Kubernetes authenticates, exactly one of `user` and `group`. Through the API they need none: there, every user is `angband:user:<id>` ([page 15](15-api.md#acting-as-the-user-impersonation)) |
| **`githubId`** | The GitHub account's number (`gh api users/<handle> --jq .id`): what angband-api matches a login on ([page 15](15-api.md)). Required |

The chart refuses an id that isn't a UUID, an id or a handle twice (handles compared ignoring case), and a `kube` with
both or an unknown field. **Each entry becomes a `User` object** (cluster-scoped, named by the id, active by default): what
follows from a user is rendered from that object, not from the list (phase 8, decision 20). `kubectl get users` lists
them, with whether everything is in place (`Ready`). **What a user chooses for themselves isn't in this list** (below): their preferences, and their
secrets' values.

## A namespace of their own

Each user gets **`angband-u-<id>`**, rendered from their `User` by **angband-users**, a small service in the egress
namespace:

- the namespace, labelled `angband.io/agents: "true"` (angband-authz trusts pods there) and `angband.io/user: <id>`
  (whose it is), with Pod Security `restricted`, outside the mesh;
- copies of the shared namespace's default-deny NetworkPolicy and the one letting agents reach the gateway and DNS
  ([page 7](07-network-lockdown.md)), its `angband-agents` ConfigMap (the CLI's defaults, [page 6](06-agents.md)) and
  its CA bundle `angband-ca`; a change there is copied at once;
- RoleBindings, **to that user only** (as `angband:user:<id>`, and their `kube` subject if any), of the ClusterRoles `angband-u-agents` (agents and runs; with angband-api, grants read and deleted only: the API writes them, [page 15](15-api.md#acting-as-the-user-impersonation)) and
  `angband-u-preferences` (their preferences), and in the egress namespace of the Role `angband-agent-logs` (the
  gateway's address); when angband-controller is on, `angband-u-controller` bound to it, for runs as the labeller;
- their personal ExternalSecrets, in `angband-user-secrets`;
- their name in the ClusterRole `angband-api-users`: whom angband-api may act as.

**angband-users writes no Role but that list.** The chart defines the rules once, as those ClusterRoles, and
angband-users may only bind them (`bind`, on those names). An admission policy holds its writes to users' namespaces,
labelled as theirs and `restricted`, to its bindings in the egress namespace, and to its ExternalSecrets in
`angband-user-secrets`; it can't delete a namespace. Another holds the list to impersonating users named
`angband:user:<uuid>`: never an admin, a group, or everyone. It runs
in the egress namespace, never in an agents' one, whose users can name any ServiceAccount there in a pod.

**A `User` that isn't `active`** (`pending`, `suspended`) loses its bindings and personal secrets, and the API refuses them at
their next call; its namespace and agents stay. **A deleted `User`** takes with it everything it owned (garbage collection), but not the namespace.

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
| read Alice's decisions with `angband logs` | angband-api answers only with his own namespace's; his kubeconfig can't read angband-authz's logs |
| change Alice's preferences | the `angband-user` Role is bound in her namespace, to her |
| put his label on a run in Alice's namespace | nothing he can do: the controller's policies hold a run's user label to its namespace's |
| start an agent on a repository he can't reach on GitHub | angband-api asks GitHub at `up` and `extend` (decision 33): `write` for a read-write profile, `read` otherwise; the catalog lists no repositories |
| write himself a grant for any repository | with angband-api, only it writes grants, each App secret scoped to one repository its policy holds |

## Credentials: chosen apart, and per user

**A profile says what an agent may touch and which tools it runs; the Anthropic credential is chosen apart**
([page 6](06-agents.md)): `angband up … --anthropic federated` (the organization's, through federation) or
`--anthropic personal` (the user's own subscription, [page 12](12-claude-subscription.md)). One profile serves both.

**A user's default** is in a ConfigMap of their own, in their namespace, which they may edit:

```sh
kubectl create configmap angband-user --from-literal=anthropic=personal
```

The order is: the flag, then the user's `angband-user`, then the cluster's default (`agents.credentials.anthropic.default`:
`personal` since step 15d, the user's own subscription; `federated` needs an admin's grant, below).
A preference isn't a secret, and isn't the admin's either: it isn't in the list, nor in the store.

## Personal secrets

A catalog secret marked **`scope: user`**, such as `CLAUDE_OAUTH` or `GEMINI_API_KEY` ([page 17](17-antigravity.md)), has **a value per user**: `angband/<env>/users/<id>/<KEY>`
in the store, synced into a Secret in **`angband-user-secrets`** (never the user's namespace). angband-authz watches that
namespace, so a new or changed value takes effect within seconds of its sync, with no restart. An agent
in `angband-u-<id>` gets that user's value; with no user (the shared namespace) or no value, its grant isn't accepted
and `up` says what to store. Details: [page 12](12-claude-subscription.md#each-users-own-phase-7g).

**Users store their own** (phase 8, step 6b), with nothing handed to them by an admin:

```sh
claude setup-token                    # prints the token: copy it
angband secrets set CLAUDE_OAUTH      # paste it: it isn't shown, nor in the shell's history
angband secrets                       # which personal secrets there are, and when you stored yours
angband secrets delete CLAUDE_OAUTH   # all its versions
```

Agents can use a new value within about a minute, the time External Secrets takes to look again. The web UI's **Settings** page does the same
([page 16](16-web.md#your-settings)).

**A value goes in and never comes out.** angband-api keeps none, logs none and has no operation that shows one. The
store holds it to that: its role `angband-<env>-api` may

| May | May not |
|-----|---------|
| write and delete `users/<id>/<KEY>` | read any value, a user's or the environment's |
| read **when** one was written | write the environment's values, list the users, sign with the GitHub App's key |

**Whose value it is** is angband-api's to get right: the store lets it write any user's, and the API takes the id from
the caller's token, never from the request. So an attacker who took over angband-api could replace users' values, not
learn them.

**Without the API,** an admin does it: `scripts/store.sh put --env <env> --user <id> <KEY> -`, or hands the user a
store token that writes their own values only (`scripts/store.sh setup-user`).

## Decisions: each user sees their own

`angband logs` goes through **angband-api**, which answers with the caller's namespace's decisions only (phase 8;
angband-logs did it in 7g, and is retired). Users don't read angband-authz's pod logs themselves. Details:
[page 6](06-agents.md).

## Triggered runs, as the label's author

**Every run is its labeller's** (step 15d): the person who put the label on must be a user, and the run goes **in
their namespace**. With `runAs: labeller` (the default), **on their own credentials** (their preference, else the
cluster's default, their subscription); with `runAs: federated`, on the organization's access, if an admin granted it
to them for runs. Their subscription only serves a run with `controller.allowPersonal: true`: **whether its terms
allow it is for you to check.** Details: [page 13](13-triggers.md#whose-run-it-is).

## Signing up

**With the web UI, people ask to join there** ([page 16](16-web.md#joining)), and the rest of this section isn't needed: only
`angband users`, to suspend someone or add them directly.

Without it, with `api.signup.enabled`, anyone with a GitHub account who can reach the API may **ask** to join, and an **admin**
decides (phase 8, decision 21). The admins are users, listed by id in `api.admins`.

1. They run `angband signup --api https://<api.host>` and approve the code on GitHub. Their `User` is made, `pending`:
   no namespace, no rights.
2. An admin runs `angband users` (those waiting come first), checks the GitHub account, then `angband users approve
   <handle>`, or `reject`.
3. Once approved, angband-users makes their namespace and the same login works, within seconds.
4. The admin grants them the organizations they work in ([below](#the-organizations-a-user-works-in-by-grant)): `angband users
   organizations <handle> <organization> grant`. Until then they start nothing.

**Someone who hasn't asked:** `angband users add <handle>` makes them a user at once. The API asks GitHub whose the
handle is, and the `User` gets that account's number. An organization is refused, and so is a handle that GitHub doesn't
know. Adding a user twice changes nothing.

`angband users suspend <handle>` refuses someone from their next call; `approve` lets them back in. Their agents keep
running meanwhile: stop them separately if they must stop too. Someone suspended can't sign up again. The web UI's
*Admin*, *People* does the same ([page 16](16-web.md#the-users-for-the-admins)).

**Who may do what is Kubernetes' to enforce**, not the API's: the API acts as the admin, whose right comes from the
ClusterRole `angband-api-admins`, and an admission policy (`angband-api-signup`) holds each side:

| Who | May |
|-----|-----|
| angband-api itself | create a `pending` `User` with no `kube` subject; never make one active |
| An admin, through the API | create an `active` `User` with no `kube` subject, no `federated` and no organization; make one `active` or `suspended`, or delete a `pending` one; grant the organizations they work in and the organization's Claude access there (below), themselves included; change nothing else, nor their own state |
| A cluster admin, ArgoCD | anything: the policy doesn't concern them |

**Good to know:**
- **The id comes from the GitHub account's number**, so the same account always gets the same one: asking twice makes one
  `User`, and one who was deleted and comes back finds their namespace.
- **A user in the values' list** can be suspended this way too: the chart leaves the state out, so ArgoCD doesn't put it
  back. Adding someone who signed up to the list must keep their id; two active `User`s for one account are refused.
- **At most `api.signup.maxPending`** (50) wait at once.

## The organizations a user works in, by grant

**An admin grants a user each GitHub organization they work in**
([plans/granted-organizations.md](../../plans/granted-organizations.md)):

```sh
angband users organizations <handle> <organization> grant|revoke
angband users                                                    # ORGANIZATIONS: org-a,org-b
```

- **It is required (step C), and so is their access on GitHub.** Without it, on that organization's repositories, whatever
  GitHub says, which isn't asked:
  - **angband-api** starts and extends no agent, and declares or changes no repository: `403`, "an admin hasn't granted you
    `<organization>`". Removing what they declared still works. `GET /v1/owners` lists theirs only,
    and an organization's repositories (`GET /v1/owners/{owner}/repositories`) are read with the grant only.
  - **The controller** starts no run on their label: the issue's comment says why.
- **Admins need it too.** A new user has none: grant it once they're approved.
- **Taken back, a running agent keeps its grant until it expires,** as when access is lost on GitHub: it can't be extended.
  To stop it now, `angband down`, or suspend them and stop it.
- **On the `User`**, as `spec.organizations`: logins, lower-cased. The chart never renders it, so ArgoCD leaves it as it is.
  The web UI's *Admin*, *People* does the same ([page 16](16-web.md#the-users-for-the-admins)); a user sees theirs in `GET /v1/me`.
- **An organization Angband knows** (`409` otherwise), ready or not. Not for a pending user: approve them first. An admin
  may grant themselves.
- **Taking it back takes the organization's Claude access there too,** which stops a running agent's use of it within seconds.
- **Two admins at once:** both changes are kept. The API reads the user again and decides again; only if the user never
  stops changing does it answer `409` ("changed meanwhile").

## The organization's Claude access, by grant

**An admin may grant a user the organization's Claude access (`federated`) per GitHub organization**, for their agents,
the runs their labels start, or both (step 15 of [plans/several-organizations.md](../../plans/several-organizations.md)):

```sh
angband users federated <handle> <organization> agents|runs|both|none   # none takes it back
angband users                                                            # FEDERATED: org(agents,runs)
```

- **On the `User`**, as `spec.federated`: the organization's login, lower-cased, to what it covers. The chart never
  renders it, so ArgoCD leaves it as it is. The web UI's *Admin*, *People* does the same
  ([page 16](16-web.md#the-users-for-the-admins)); a user sees their own in `GET /v1/me`.
- **One grant covers Claude and Gemini (18d3):** whichever the organization is linked to, an Anthropic organization, a Google Cloud project
  ([page 4](04-credential-sources.md#google-cloud-projects)) or both. So linking a project opens it to everyone already granted there.
- **Only where it can come from (16c):** on an organization linked to an Anthropic organization (`angband
  organizations anthropic <org> <name>`, [page 4](04-credential-sources.md#more-anthropic-organizations)) or a Google Cloud project, or an
  old catalog's own installation while the catalog has an Anthropic organization of its own (step 17); elsewhere
  `409`, saying so. Taking it back always works.
- **Only in an organization they are granted** (above; `409` otherwise). A grant from before that rule stays.
- **Not for a pending user:** approve them first. **An admin may grant themselves:** they may already give any trigger
  the organization's access; their own state stays out of their reach.
- **It is required (15b).** The credential choice the values mark `byGrant: true` (`federated`, the organization's) is
  refused without it, three times over:
  - **angband-api**, at `up` (asked or as the default, before anything is made) and at `extend`, for the repository's
    organization, for agents: `403`, with what to do (`--anthropic personal`, or ask an admin).
  - **The controller**, for a labeller's run: without the grant for runs, the labeller's subscription instead (then
    `controller.allowPersonal` decides), or refused with what to do in the issue's comment.
  - **angband-authz**, for any grant in a user's namespace holding an `anthropic-wif` or `google-wif` secret: `FederatedNotGranted`
    unless that user has the grant on the organization the grant names (its annotation `angband.io/repo`, which its
    scopes must agree with), for agents, or for runs if the controller wrote it. It watches the `User`s: a grant
    taken back stops a running agent's access within seconds. A grant from before 15b names no repository: an
    `angband extend` or `angband up` adds it.
- **The default is a person's own subscription (15d)**, for agents and runs: `federated` is asked for (`--anthropic
  federated`, a preference, or a trigger's `runAs: federated`), and needs the grant. Runs as no one, in the shared
  namespace, are gone: a run is always its labeller's.

## Adding a user

By hand, for a user of the list. One who signs up needs none of it: they store their own values once approved.

In this order: each step needs the one before it. It is how the first user was added on OrbStack (#108).

1. **Their values, if any** (a personal key, such as their subscription): with the API on, nothing here: they run
   `angband secrets set CLAUDE_OAUTH` after their first login. Without it, `scripts/store.sh setup-user --env <env>
   --user <id>` makes a store token that writes their values only, a file to hand to them, for `scripts/store.sh put
   --env <env> --user <id> CLAUDE_OAUTH -`. An admin can `put --user` too.
2. **The list:** an entry in the values' `users`, with a new id (`uuidgen | tr A-F a-f`); merge it.
3. **Sync** (ArgoCD, or `helm upgrade`): their `User`, from which angband-users makes the namespace, its copies and
   bindings, and their Secret per personal key (`kubectl get user <id>` says `Ready`). Nothing restarts: angband-api,
   angband-controller and angband-authz all follow the cluster's objects.
4. **Nothing for trust-manager** any more: the CA bundle reaches the namespace as a copy (phase 8, step 5a).
5. **Their kubeconfig, only if they use `kubectl`:** a context naming `angband-u-<id>`, for their `kube` identity. For a ServiceAccount identity
   (`kube: {user: "system:serviceaccount:angband-users:<name>"}`), `scripts/user-context.sh <name> <id>` makes it:
   the ServiceAccount in `angband-users` and a kubeconfig holding only its token, `~/.kube/angband-<name>` (run it
   again to renew the token). It lives in `angband-users`, not an agents' namespace: there, anyone who can create pods
   or Jobs (the controller included) could run a pod as it, and act as the user. Check it with `kubectl auth can-i
   create pods --subresource exec` (`can-i create pods/exec` always says no: a subresource is asked with `--subresource`).
6. **Their organizations:** an admin grants each ([above](#the-organizations-a-user-works-in-by-grant)), or nothing starts.
7. **Their first agent.** With the API on: `angband login --api https://<api.host>` (with `--ca` when its CA isn't a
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

- **Approval by GitHub organization:** admins approve everyone.
- **Quotas per user** (CPU, memory, number of agents): with phase 7e.
- **Kubernetes groups** are a RoleBinding subject only: no group sync.
- **A log store with tenants** (Loki), behind angband-api: the CLI and the RBAC wouldn't change.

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
| T122a | A `User` made while Angband runs: its namespace, the shared defaults and CA copied in, its rights there and nowhere else |
| T122b | Suspended: no rights left, the namespace stays; active again, they're back |
| T122c | angband-users can't write outside users' namespaces, make a namespace that isn't a user's or isn't `restricted`, or delete one |
| T122d | The `User` deleted: its bindings go (garbage collection), its namespace stays |
| T123a | A `User` with no `kube`, made while Angband runs: they log in and start an agent with their own credential, and neither angband-authz nor angband-api restarted |
| T123b | angband-api may act as the active users, and as no one else |
| T149a | An admin grants a user the organization's Claude access in one organization, the user sees it, the admin takes it back |
| T149b | Only an admin grants it, themselves included, never with their own state; the API can't create a user with it; an entry that covers nothing is refused |
| T150a | A user with no grant: `federated` refused at `up` before anything is made, with what to do |
| T150b | A grant written by hand with the federated secret for a user without the grant isn't accepted (`FederatedNotGranted`), and is once an admin grants it |
| T150c | A user granted for agents only: their agent works, their labelled run is refused with what to do; the grant taken back: their running agent's grant no longer accepted, `extend` refused |
| T160a | An organization taken back from a user with access on GitHub: no start, declaration or extension; their running agent keeps its grant |
| T160b | Their label starts nothing, and the issue says why |
| T160c | Granted again: their agent is extended, their label starts a run |
| T123c | angband-users can't put anyone else in that list, nor write another ClusterRole |
| T123d | Suspended: refused, and off the list |
| T124a | `angband signup`: pending, with no namespace, and refused everything but who they are |
| T124b | Another user neither sees nor approves them; an admin does |
| T124c | The API can't make a user active by itself; an admin can add an active one, and can't give a `kube` subject, change the account or themselves, or delete an active user |
| T124d | Rejected, they may ask again; approved, their login works and they start an agent |
| T124e | Suspended: refused, and signing up isn't a way back in |
| T125a | `angband secrets set`: a user stores their own value, and their agent works with it |
| T125b | The API never gives it back, nor logs it |
| T125c | The store refuses the API any value, the environment's secrets, the list of users and the App's key |
| T125d | Deleted: the next agent is refused, with what to do |

Stage 1, on kind, with three users (Alice and Bob with values, Carol without) and the fake upstream. The chart's
own tests (`test/chart`) check the `User`s and the refusals, and **TestUsersParity** that angband-users renders, in
effect, what 7g's chart rendered per user (a fixture of it): each subject's rules in each namespace, the namespace's
labels, the NetworkPolicies, the defaults and the personal ExternalSecrets. `internal/users` runs the reconciler
against a real API server (envtest): copies follow their source and come back when deleted, suspension, a pending
user, a namespace and CA bundle made before step 5a taken over, and the CRD's refusals.
