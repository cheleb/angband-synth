# Phase 8: the Angband API, a thin CLI and a web UI

**Status: proposed (2026-12-11).** Asked for as "a web UI for Angband". Discussed and agreed on 2026-12-11: the UI is
an in-cluster service for many users, with a Scala ZIO backend and a Scala.js frontend. Scala can't reuse the CLI's Go
code, so the factory's logic moves into the cluster first, behind an HTTP API, and every client (the CLI, the web UI,
perhaps a Zig CLI) becomes a thin client of it. Added the same day: **the API is Angband's front door, not a mirror
of the CLI.** It also covers signing up and declaring repositories, and whatever comes later goes into the API first.

## Goal

- **One API, `angband-api`, in the cluster**, described by one OpenAPI file. It does what the CLI does today: agents,
  runs, decisions, the cache, and `exec`.
- **It is the front door.** Signing up, declaring a repository, and what comes later (onboarding, admin, more) are API
  resources first; the CLI and the web UI follow.
- **No Kubernetes concepts in it.** Its vocabulary is Angband's: an agent, a run, a repository, a profile, a
  credential, a decision, a user. A client needs no kubeconfig, and knows nothing of StatefulSets, pods, Jobs,
  namespaces or `AgentGrant`s.
- **Kubernetes still enforces the rules.** The API impersonates the caller, so RBAC, the admission policies and the
  per-user namespaces of 7g stay the boundary. The API adds a way in, not a second authorization model.
- **The CLI becomes a thin HTTP client.** Whether a second one is written in Zig is decided once the API is stable.
- **A web UI, `angband-web`**, a module of this repository (`web/`): a ZIO backend and a Laminar frontend that share
  their Tapir endpoints, and a Tapir client of angband-api checked against the same OpenAPI file.

## What exists (checked 2026-12-11)

- **The CLI builds every object itself.** `internal/agent` (about 2,800 lines) builds the `AgentGrant`, the
  StatefulSet and the run Job from the profile and the `angband-agents` ConfigMap (`objects.go`, `runs.go`), then
  waits for the grant to be accepted and the pod to be ready (`ops.go`). It talks to the Kubernetes API with the
  user's kubeconfig, and runs `exec` through the `pods/exec` subresource over a WebSocket.
- **Its commands:** `up`, `exec`, `extend`, `status`, `check`, `logs`, `down`, `runs`, `output`, `cache stats|ls|rm`.
- **Users (7g):** a fixed list in the values (`id`, `github`, `kube: {user|group}`); a namespace `angband-u-<id>` each,
  with Roles bound to that user only; the `angband-user` ConfigMap for their preferences.
- **Decisions are read through `angband-logs`,** reached through the API server's service proxy, which checks the
  caller's own token (TokenReview, then SubjectAccessReview).
- **`angband-controller`** builds triggered runs with the same `internal/agent` code.
- **No ingress.** Users reach only the Kubernetes API server. The mesh has an egress gateway only.
- **Users are a fixed list in the values,** and the chart renders each namespace, its NetworkPolicies, ConfigMaps,
  Roles and RoleBindings. Each user's namespace must also be added by hand to trust-manager's `targetNamespaces` (a
  Helm upgrade), and adding a user rolls angband-authz once (it mounts each user's Secret). Personal secrets are
  stored with `store.sh` and a per-user OpenBao writer token handed over by an admin (7g, decision 9).
- **Repositories aren't declared anywhere for agents:** `angband up owner/repo` takes any repository. The controller
  watches a fixed list, `controller.repositories`, and its `triggers` apply to all of them alike.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **Where the logic lives** | **`angband-api`, in Go, imports `internal/agent` as it is.** The code moves behind the API; it is not copied. The controller keeps calling the same package. Rejected: rewriting the logic in Scala (two copies that drift, and they hold security rules: profiles, credentials, the pod spec); new `Agent`/`Run` CRDs reconciled by the controller (a sound design, but the API would still expose or wrap Kubernetes objects). |
| 2 | **The contract** | **A hand-written `api/openapi.yaml` in this repo is the source of truth**, for the request–response endpoints. The Go server is generated from it with `oapi-codegen` (strict server: a handler that doesn't match the spec doesn't compile). CI regenerates and fails on a diff. `angband-web`'s Tapir client of the API is written by hand and checked against it (decision 25). Rejected: Tapir as the source (Scala would sit in this repo's critical path). |
| 3 | **The vocabulary** | Resources: `agents`, `runs`, `profiles`, `decisions`, `cache`, `me`. No Kubernetes name appears in the API: an agent's status is Angband's (`starting`, `ready`, `failed`, `expired`, `stopping`), mapped from pod and grant states; Kubernetes errors map to API errors (RFC 9457 problem details). The user's namespace is implied by who they are: it never appears in a path. |
| 4 | **Streams** | **Server-sent events** for whatever follows a stream: an agent's decisions (`logs -f`), a run's output (`output -f`), and live status for the web UI. They're plain HTTP, so OpenAPI can name the endpoint and the event type, and any client can read them. |
| 5 | **`exec`** | **A WebSocket with Angband's own small protocol**, `angband.exec.v1`, specified in `api/exec.md` next to the OpenAPI file: binary frames whose first byte is the channel (stdin, stdout, stderr, resize, exit, close-stdin). The API relays it to Kubernetes' `pods/exec`; Kubernetes' channel protocol never reaches a client. With and without a terminal, as `exec -T` today. |
| 6 | **Who the caller is: login** | **The API owns login, with GitHub as the identity provider.** The CLI uses GitHub's **device flow** through the API (`angband login` shows a code; the person approves it on github.com; the CLI never talks to GitHub itself). The web backend uses the **authorization code flow**, also through the API, with its callback registered. Either way, the API maps the GitHub account to an entry of `users[]`, **discards the GitHub token**, and issues its own. A GitHub account not in the list gets nothing. |
| 7 | **Angband's tokens** | **Short-lived signed tokens** (12 hours, Ed25519, the key in a Secret in the API's namespace), carrying the user's `id`. The list is checked on every request: removing a user from `users[]` cuts them off at their next call, without a revocation list. Rotating the key logs everyone out, which is acceptable. |
| 8 | **Matching GitHub accounts** | **`users[]` gains `githubId`**, the numeric id, and the API matches on it: a handle can be renamed and then taken by someone else. The handle stays for triggers' messages, and triggers move to the id too (a small change in the controller). |
| 9 | **Acting as the user: impersonation** | The API calls Kubernetes with `Impersonate-User: angband:user:<id>`, for every user. *Amended in 5b:* until then it used the user's `kube` subject; now that is for `kubectl` only, and each RoleBinding names both. One kind of name, which nobody authenticates with, is what the API can be held to. **Its ClusterRole allows `impersonate` only on those names** (`resourceNames`), kept by `angband-users` from the active `User`s and held to that form by an admission policy; and nothing else beyond reading what it needs to answer (decision 10). **`angband-api` is the only component that may impersonate.** It runs alone in its own namespace, `angband-api`, Pod Security `restricted`. Rejected: the API acting with its own rights and checking itself who may do what (a second authorization model that can drift from RBAC). |
| 10 | **Decisions (logs)** | **`angband-logs` folds into `angband-api`:** reading an agent's decisions becomes an endpoint. The API reads angband-authz's pods' logs itself and answers for the caller's namespace only, after a SubjectAccessReview for the impersonated user, as `angband-logs` does today. `angband-logs` is retired once the CLI goes through the API (step 4). Its later Loki backend (7g, decision 13) goes behind the API instead. |
| 11 | **Reaching the API** | **A new Istio ingress gateway**, TLS from cert-manager, routing to `angband-api` only. *Amended in 2b:* Istio's own `Gateway` and `VirtualService` (`networking.istio.io/v1`, stable), on an injected gateway Deployment like the egress gateway, instead of the Gateway API's `Gateway` and `HTTPRoute`: neither cluster has the Gateway API CRDs, and they would be a new prerequisite for the same result. It has its own namespace, `angband-ingress` (the API runs alone, decision 9). On OrbStack, a LoadBalancer on the host; on kind, a ClusterIP the e2e tests reach by port-forward (no NodePort mapping needed). The OAuth traffic from the API to `github.com` and `api.github.com` goes out through the egress gateway's pass-through listener (8444), as angband-authz's token traffic does. |
| 12 | **The web UI** | **`angband-web`, a module of this repository, in `web/`**, with its own sbt build: Scala 3, ZIO HTTP, Tapir, Laminar. *Amended 2026-12-13 (it was to be its own repository, like `angband-orca`):* the web backend needs one exact version of the API, where `angband-orca` only follows an image contract. Here, one PR changes the contract, the Go server and the Scala client together, and e2e, the chart and the digest PR are the ones we have. The cost: sbt and npm in this repository, and more CI (decision 26). **The only file `web/` reads outside its folder is `api/openapi.yaml`**, so it can still be split out. The chart deploys it, with its own namespace and NetworkPolicies. |
| 13 | **The browser never holds an API token** | **The web backend is a backend-for-frontend.** The browser calls only the web backend, with an HttpOnly, `SameSite=Strict` session cookie; the backend holds the user's Angband token server-side and forwards calls with the same Tapir definitions, SSE included, and relays `exec`'s WebSocket. Every call that changes something checks `Origin`. The web backend has **no** Kubernetes rights and no impersonation: it is only a client of the API. Rejected: the browser calling the API directly (a bearer token within reach of XSS, or cookies and CORS on the most powerful service). |
| 14 | **The Go CLI** | **It becomes a thin client of the API** (`--api <url>`, or the URL saved by `angband login`), with the same commands, flags and output. The kubeconfig transport stays for admins only (`cache rm`, break-glass), and for the controller's code path. Users keep their RBAC for now: Kubernetes, not the API, is the boundary, so going around the API gains them nothing. |
| 15 | **A Zig CLI** | **Open, decided after step 4.** With a thin HTTP API, the objection of PLAN.md's comparison (no `client-go`) is gone. What's left: no mature OpenAPI generator (the client is written by hand), no WebSocket in Zig's standard library (for `exec`), a raw terminal to handle, and a pre-1.0 language. Worth it only if the small binary or fast start-up matters to someone. |
| 16 | **Admin operations** | **Not in the API at first:** `angband cache stats`, `ls` and `rm` stay kubeconfig operations. The cache's admin Role is bound to nobody, so they are admin tools today, not user ones (checked while writing the contract, step 1). An `admins` list and admin endpoints can come later. |
| 17 | **Versioning** | Paths under `/v1`. Additive changes stay in v1; a breaking change makes v2, served alongside until the clients move. The CLI and the web backend send their version; the API refuses one too old with a clear message, as the CLI does with the ConfigMap's format today. |
| 18 | **The API is the front door** | **Every new feature starts as API resources** in `api/openapi.yaml`, in Angband's vocabulary, then reaches the CLI and the web UI. **Only after parity with the current CLI** (step 4); signing up and repositories are then the first ones beyond the CLI's commands (decisions 21 and 23). *One exception (2026-12-13):* registering belongs to the web UI (decision 29); everything from the approval on is the API's. *Another (2026-12-17):* onboarding a repository, until it's up (step 10b). |
| 19 | **Where the API's own state lives** | **In Kubernetes, as Angband's own resources** (CRDs in `angband.io`), not in a database: no new store to back up and secure, ArgoCD can write the same objects as the API, and controllers can watch them. **The API never builds what follows from them** (namespaces, RBAC, Secrets); a reconciler does, in Go, which keeps the API's own rights small. |
| 20 | **Users become objects** | **A cluster-scoped `User`** (name: the user's `id`): `githubId`, `github`, an optional `kube` subject (decision 9), and a state, `pending`, `active` or `suspended`. **The chart renders a `User` for each entry of `users[]`**, so the admins' GitOps list still works and seeds the first users. **A reconciler** (in `angband-controller`, or a new `angband-users`: decided in step 5) renders from each active `User` what the chart renders today: the namespace and its labels, NetworkPolicies, the ConfigMaps, the Roles and their bindings, the per-user ExternalSecret. Deleting a `User` keeps the namespace, as today. **A user who signs up has no Kubernetes identity:** the API impersonates a name made for them, `angband:user:<id>`, and their RoleBindings name it. A `kube` subject is only for users who also use `kubectl`. |
| 21 | **Signing up** | Log in with GitHub (decision 6). An account that isn't a `User` may `POST /v1/signup`, which creates its `User` as `pending`; a pending user can see only their own state. **Approval** by an admin through the API (`admins`: a list of user ids in the values), or **automatically** for members of GitHub organizations the values name (checked at sign-up, through the GitHub App). An admission policy (`ValidatingAdmissionPolicy`, stable) lets `angband-api`'s ServiceAccount create a `User` only as `pending`, and lets only an admin, impersonated by the API, make it `active` or `suspended`. Then onboarding: preferences (`PUT /v1/me/preferences`) and personal secrets (decision 22). *Replaced for the web UI (2026-12-13) by decision 29:* a `User` is created at the approval, not at the request. |
| 22 | **Personal secrets through the API** | **Write-only:** `PUT /v1/me/secrets/{name}` and `DELETE`, and a list of names and dates; never a value back. The API writes to OpenBao under `angband/<env>/users/<id>/<KEY>` with a policy that may create, update and delete there, **but not read**. It replaces 7g's per-user writer token handed over by an admin (decision 9 there). Only the catalog's `scope: user` secrets can be written. |
| 23 | **Declaring a repository** | **A cluster-scoped `Repository`** (one per GitHub repository, name derived from `owner/repo`): the declaring user, its default profile, and its triggers (label, profile, command, `runAs`). **`POST /v1/repositories`** checks, through the triggers' GitHub App, that the App is installed on it and that the caller has `admin` on it (their `githubId`'s permission). **The controller watches `Repository` objects** instead of `controller.repositories`, and their own triggers instead of the global `triggers`; the chart renders `Repository` objects from those values, as for users. **`angband up` doesn't require a declared repository** (decided 2026-12-12): declaring is for triggers. **Other users may start agents on a repository someone else declared** (the same day): each agent runs in its user's own namespace, with their own credentials; only who declared it, or an admin, may change its triggers. **`federated` triggers are for admins only** (decided 2026-12-13), and so is `labeller-or-federated`: otherwise any user could let everyone with `write` on their repository spend the organization's credit. Other users' triggers run as the labeller. **From the web UI, in two phases** (2026-12-17): saved in its database first, declared when its owner puts it up (step 10b). *Amended by [drafts-only.md](drafts-only.md) (2026-12-24): a saved row goes once it's applied, and comes back when what is live is taken down.* |
| 24 | **What the API decides by itself** | Creating cluster-scoped `User` and `Repository` objects is beyond any user's RBAC, so for those **the API acts with its own ServiceAccount**, after its own checks: who may sign up (decision 21), who may declare which repository (decision 23). **This is the only authorization the API does itself**; it is narrow, and admission policies hold the invariants (decision 21). Everything that acts in a user's namespace is still impersonated (decision 9). |
| 25 | **Keeping Tapir and OpenAPI in sync** (2026-12-13) | There are two contracts. **Browser to web backend:** Tapir endpoints in a module compiled into both sides, so they can't drift. **Web backend to angband-api:** Tapir endpoints **written by hand, and a test that checks them against `api/openapi.yaml`** as it is in the same checkout. The test renders them to OpenAPI and, for each operation the client has, requires: the same method, path and security; a request with every field the file requires and none it doesn't know; a case for each status the file declares; in the answers, no field required that the file leaves optional, and the same types and enum values. What the client doesn't use is not compared, and an addition to the API (decision 17) must not fail it. The check is itself tested, on altered copies of the file. Streams (SSE) and `exec` are outside what it can compare: the e2e tests cover them. Rejected: generating the client with Tapir's OpenAPI generator, judged not stable enough. |
| 26 | **CI for `web/`** (2026-12-13) | **A `web` job:** format check, compile, tests (decision 25's too), the frontend's production build. It runs when `web/` or `api/openapi.yaml` changes. **A change to `web/` alone** skips the Go jobs, and runs only the web UI's e2e tests. A change to the API or the chart runs them all. **The image** (`ghcr.io/cheleb/angband-web`, amd64 and arm64) is built when its inputs change, and its digest joins the digest PR. **Vulnerabilities:** `make vuln` reads Go only, so the web image is scanned for its Java and npm packages; the tool is chosen in 8a. Renovate follows the sbt and npm versions. |
| 27 | **The web UI's login** (2026-12-13) | GitHub's authorization code flow, with `state` and PKCE. **GitHub's callback is on the web UI's host**; the web backend passes the code to angband-api, which holds the OAuth app's client secret, exchanges the code, keeps only whose account it is, and answers with Angband's token. **One OAuth app per environment, for the CLI and the web UI:** the device flow never uses the callback URL, so it can be the web UI's. Two apps would separate their secrets and their names on GitHub, which matters little for an app that asks for no permission and drops the token. The session cookie is `SameSite=Strict`; the one of a login in progress is `Lax` and short-lived, since a `Strict` one isn't sent when GitHub redirects back. |
| 28 | **Web sessions** (2026-12-13) | **Batteries included: in memory, with one replica.** A restart logs everyone out; logging in again is a redirect through GitHub. Behind a small `SessionStore` interface (put, get, delete, expiry), with a set of tests any implementation must pass. **Later, for more than one replica: adapters for Redis and Apache Geode** (geode.apache.org). Two rules for them: sessions hold users' Angband tokens, so they are encrypted before they reach the store; and logins in progress go there too, since GitHub's redirect can land on another replica. |
| 29 | **Registering: the database first, the `User` at the approval** (2026-12-13) | **Register (database) → an admin approves → the `User` is created, `active`.** Someone who asks to join isn't a user, so Angband doesn't know them. Better than 6a's `pending` `User`: no stranger writes to the cluster, angband-api loses its own right to create a `User`, someone waiting holds no Angband token (only a session on the web UI), and a registration can hold what a `User` has no room for (a message, who refused and why). **Four rules:** (1) **approving goes through angband-api, as the admin**, impersonated: the web backend can't create a user by itself, so neither can who breaks into it or its database. (2) **Kubernetes wins:** each login asks the API first; the database only says whether someone who isn't a user is waiting or refused. An approval is two writes, so it can be done again safely: the id comes from the GitHub account's number, as in 6a. Suspending stays on the `User`. (3) **The API asks GitHub, at the approval, whether the account's number and handle go together**: what the database says isn't trusted. (4) An admin can also add someone without the web UI: `angband users add <handle>`. **`angband signup` is switched off** (`api.signup.enabled: false`, which takes the API's right away too) once the web UI registers people, and kept in the code: whether the CLI gets a signup back, on the web UI's registrations, is open. |
| 30 | **The web UI's database** (2026-12-13) | **PostgreSQL, through Magnum, the web backend's own.** It holds registrations first; later what belongs to the web UI (display preferences, an activity history). **It never decides who may do what, nor what runs:** losing it may cost registrations and display data, never an access or an agent. What every client needs (the catalog of agent images, say) goes through angband-api, as Angband's own objects (decision 19), for the CLI and the triggers to see it. Only the web backend reaches it; its password comes from OpenBao. It can also become the sessions' store, for several replicas (decision 28). **The chart runs one small instance** on OrbStack and kind, and takes an external database elsewhere. |
| 31 | **Who sees the organization's runs** (2026-12-17) | Those a trigger starts as no one (`runAs: federated`) belong to no user, so no page showed them. **Angband's admins read them, and nobody else**: `owner=organization` on the API's runs, `--organization` in the CLI, a second list on the web UI. **Kubernetes decides** (decision 9): the chart gives `api.admins` a Role in the shared agents' namespace, to read runs and their output. Reading only: stopping one stays a cluster admin's. Not the person who put the label on: the run isn't theirs, and its output may show what the organization's access reached. |
| 32 | **Profiles: declared in the web UI's database, applied as objects** (2026-12-18) | **The same pattern as repositories (10b):** an admin prepares a profile in the web UI, which keeps it in its database; **Apply** makes a cluster-scoped **`Profile`** object through angband-api, as that admin; **Remove** deletes the object and keeps the declaration. Everything that reads profiles reads the objects. **A profile chooses within the boundary, never widens it:** its hosts must be among the chart's `providers`, its secrets in the catalog; **providers stay in the chart**, a reviewed change (2026-12-18), shown read-only to whoever writes a profile. The chart may still make `Profile`s from `agents.profiles` (an empty `declaredBy`, like a repository from the configuration): the installation's defaults and the tests'; those are changed in the configuration, not from the page. **Runs follow the trigger profiles** (2026-12-18, step 12b): what the controller's runs may hold is no longer the chart's alone; angband-users adds each `triggers: true` Profile's secrets and image, as it already writes the controller's grant. *Amended by [drafts-only.md](drafts-only.md) (2026-12-24): a saved row goes once it's applied, and comes back when what is live is taken down.* |
| 33 | **GitHub is the source of trust for repositories** (2026-12-19) | **Whoever has access to a repository on GitHub may start an agent on it**, once Angband's GitHub App is installed there. Today, `angband up` never asks GitHub: the agent gets the App's token, and the catalog's `repositories` lists (the ceilings) are the only limit on Angband's side, kept by hand with `render-grants.sh`. **angband-api checks the caller's permission at `up` and `extend`**: `write` for a profile with `GITHUB_APP_RW`, `read` for one with `GITHUB_APP_RO` only (declaring a repository still needs `admin`, decision 23). **Only angband-api writes users' grants**, after that check, so a kubeconfig can't go around it; admins in the shared namespace keep theirs (break-glass). **Every App secret is scoped** (one repository per grant), except `GITHUB_APP_CHECK`, which lists the installation. **Then the catalog's lists go:** the App's installation is the outer limit, and adding a repository is installing the App on it. Losing access on GitHub counts at the next `up` or `extend`; a running agent keeps its grant until it expires. **Amended 2026-12-26** by [granted-organizations.md](granted-organizations.md): an admin's grant of the organization, too, asked before GitHub. |

## Steps

1. **The contract.** `api/openapi.yaml` and `api/exec.md`, in Angband's vocabulary only, covering every user command
   of the CLI plus `me` (who I am, my preferences) and `profiles` (what I may start): parity with the CLI, nothing
   more. Reviewed before any code: it is the part that's hard to change later. Signing up and repositories are added
   to it in steps 5 to 7.
2. **`angband-api`, read-only.** The Go service from the spec, on `internal/agent`; login (device flow), tokens,
   impersonation (decision 9), `users[]` with `githubId` (decision 8); the chart: its namespace, ServiceAccount,
   ClusterRole, the ingress gateway, its egress route to GitHub; a fake GitHub OAuth server in
   `angband-fake-upstream` for kind. Endpoints: `me`, `profiles`, `credentials`, agents and runs listed, decisions (SSE). **e2e:** Bob, through the API, can't see Alice's agents, runs or decisions; a user removed from the
   list is refused at the next call; a GitHub account not in the list gets no token. **Wiremap:** `angband-api`, the
   ingress gateway, its calls to the Kubernetes API, angband-authz's logs and GitHub (Update mode, then
   `wiremap check`).
3. **`angband-api`, actions.** `up` (waiting for the agent to be ready, with progress as SSE), `extend`, `down`,
   `check`, a run's output (streamed text, as the contract has it), stopping a run, preferences, and `exec` over
   `angband.exec.v1`. **e2e:** the CLI's existing
   scenarios, driven through the API; Bob can't `exec` into Alice's agent.
4. **The thin Go CLI.** `angband login`, and every user command through the API (decision 14). The e2e suite runs
   through the API; the kubeconfig transport only for admin operations. `angband-logs` is retired (decision 10).
   Guide pages updated (6, 13, 14) and a new page for the API; the cheatsheet. Split in two: **4a**, `angband login`
   and every user command through the API once logged in (the kubeconfig's way unchanged without a login, with a
   kubectl flag, and for `cache`), the users' e2e tests through it; **4b**, the kubeconfig for admins only, the rest
   of the e2e suite moved, angband-logs retired.
5. **Users as objects** (decisions 19, 20). The `User` CRD; the reconciler takes over from the chart what follows
   from a user; the chart renders `User`s from `users[]`; the synthetic `angband:user:<id>` identity. **Parity test:**
   the objects the reconciler renders match what the chart rendered in 7g. The trust-manager and angband-authz
   questions below are settled here. Split in two (decided 2026-12-12):
   - **5a, the reconciler.** The cluster-scoped `User` CRD; the chart renders one per entry of `users[]`, `active`.
     A new service, **`angband-users`**, renders from each active `User` its namespace and what goes in it, and its
     personal ExternalSecrets; what the chart rendered per user goes. **Its rights stay narrow:** it creates no Role.
     The rules a user's namespace needs are ClusterRoles the chart defines once (`angband-u-agents`,
     `angband-u-preferences`, `angband-u-controller`), and it binds them per namespace, with `bind` on those names
     only. A ValidatingAdmissionPolicy holds its writes to the users' namespaces, and to its own objects in the
     egress namespace. It runs in the egress namespace, never in an agents' one, whose users can name any
     ServiceAccount of theirs in a pod. **The CA bundle:** it copies trust-manager's `angband-ca` from the shared
     namespace into each user's, and follows it; trust-manager writes to the shared namespace only. **The rest is
     copied too:** the `angband-agents` ConfigMap and the two NetworkPolicies are the shared namespace's, so the
     chart stays their only source. Deleting a `User` keeps the namespace; everything else it rendered is
     garbage-collected (its owner is the `User`). A `User` that isn't `active` loses its bindings and its secrets.
     **Parity:** each subject holds the same rules in each namespace as with 7g's chart, and the same objects are in
     the namespace (a test against 7g's render, kept as a fixture).
   - **5b, the identity.** The synthetic `angband:user:<id>`; angband-api and angband-controller read `User`
     objects instead of their ConfigMaps' lists, and the reconciler keeps the API's impersonation list in step. The
     personal Secrets move to their own namespace, `angband-user-secrets`, and angband-authz watches Secrets there
     instead of mounting each user's: a new user no longer rolls it. **Settled while building it:**
     - The API impersonates `angband:user:<id>` for every user, not only those without a `kube` subject (decision 9).
     - The list is one ClusterRole, `angband-api-users`, which angband-users writes and the chart only binds.
       Writing it takes `escalate`, on that name only; a second ValidatingAdmissionPolicy allows nothing in it but
       impersonating users named `angband:user:<uuid>`.
     - External Secrets has rights in one namespace per release, on purpose, so `angband-user-secrets` gets a second,
       small release, with a store role that reads `angband/<env>/users/` only. The environment's role no longer
       reads the users' values.
6. **Signing up** (decisions 21, 22), split in two (decided 2026-12-12): **6a**, signing up and its approval; **6b**,
   personal secrets through the API. `signup`, approval, the admission policy, preferences, write-only personal
   secrets. **e2e:** an account signs up, is approved, stores its subscription, starts an agent; a pending user can do
   nothing else; the API can't make a user active by itself.
   **Settled in 6a:** `POST /v1/signup` takes a device login, as `/login/device/token` does, since the API keeps no
   GitHub token to sign up with later; a pending user gets a token that only answers `GET /v1/me`. Their id is
   derived from the GitHub account's number (UUID v5). An admin acts through `/v1/users`, impersonated: the chart's
   ClusterRole says who is one, the admission policy what they may change. The chart no longer renders `state`, so
   ArgoCD doesn't undo a suspension.
   **Settled in 6b:** `GET /v1/me/secrets`, `PUT` and `DELETE /v1/me/secrets/{name}`; `angband secrets`. The API logs
   in to the store as its own ServiceAccount (role `angband-<env>-api`): it writes and deletes users' values and reads
   when they were written, never what they are. One role for every user, so whose value it writes is the API's check.
   7g's `setup-user` stays for an environment without the API. It starts without the store's setup, and says so on
   these operations only.
7. **Repositories** (decision 23). The `Repository` CRD, its declaration and the GitHub checks, the controller on
   `Repository` objects and their triggers. **e2e** (fake GitHub): a user without `admin` can't declare; a declared
   repository's label starts its own trigger. Split in two: **7a**, the `Repository` CRD and the controller on these
   objects; **7b**, declaring one through the API, with the GitHub checks.
   **Settled in 7a:** the controller's GitHub access and the list its policy reads now follow the `Repository` objects,
   so something must write them while everything runs. angband-users does, not the controller: what it watches is
   never its own choice. A second policy holds angband-users to that one grant, with that one secret. The profiles
   that triggers may use stay an admin's choice (`controller.profiles`, plus the chart's own triggers'). The rights
   in users' namespaces no longer depend on the values' triggers: a `Repository` made later may run as its labeller.
   **For 7b:** one grant holds every watched repository, so GitHub refusing one (the App isn't installed on it) stops
   them all. The API has to check the installation before it creates a `Repository`.
   **Settled in 7b:** `GET` and `POST /v1/repositories`, `PUT` and `DELETE /v1/repositories/{owner}/{repo}`; `angband
   repositories`. angband-api asks GitHub as an agent does, with its own AgentGrant and a new catalog secret,
   `GITHUB_APP_CHECK` (`metadata: read`), so it holds no token; its namespace is now one angband-authz trusts. The
   App's reach is read from the installation's list, not from the repository, which answers when it's public. It writes
   the objects as itself, and an admin as themselves; a policy holds both. GitHub is asked again at each change by who
   declared it, not at a removal. Off by default (`api.repositories.enabled`).
8. **`angband-web`: signing in and registering.** *Changed 2026-12-13: registering comes first, before any view.* The
   first version shows an active user who they are, and lets them sign out. An unknown account can register, then sees
   that an admin has to approve it (decision 29). A refused or suspended one is told so. **Admins get a
   small page**: the list of who is waiting, with approve and refuse, since the CLI can't see that list. In four parts:
   - **8a, the module.** The project, started elsewhere, is imported in `web/`, and CI builds it (decision 26). **A
     spike first:** the project was generated with login (JWT, password hashes) and a database (Magnum, PostgreSQL).
     **Magnum stays** (decision 30). angband-api does the login, so find what of the project's own to remove and what
     to adapt: the secured endpoints and the client's session handling may be worth keeping, on a cookie (decision
     13). The check of decision 25 is written here, on `GET /v1/info`. `api/openapi.yaml`'s header says the Tapir
     endpoints are generated: correct it.
     **Settled in 8a:** removed, the generated login (passwords, JWT, users table) and the demos (forms, 3D). Kept,
     Magnum, Flyway, the shared endpoints, the pages. Shared endpoints carry no security input: the session is a
     cookie the page can't read, so only the server declares it. The check reports an OpenAPI construct it doesn't
     know instead of ignoring it (`allOf` of several, in `RepositoryTrigger.runAs`, when an endpoint needs it). The
     server answers the pages' own paths with the index, and nothing else. The packages' vulnerabilities are read by
     osv-scanner, from a lock file the build writes, since sbt has none. CI builds the image and doesn't publish it:
     that comes with the chart, in 8d, and with it the image's own scan.
     **For 8c:** log unexpected errors on the server, as the browser only gets "Internal error"; check `Origin` on
     calls that change something; the gate's sound may be blocked after GitHub's redirect.
   - **8b, the API's side:** logging in with an authorization code (decision 27), where the answer for an account that
     isn't a user says which account it is, for the registration; an admin creating a user, checked with GitHub
     (decision 29), and `angband users add`; the client secret, from OpenBao; the fake GitHub's authorization page.
     **Settled in 8b:** two operations, `POST /v1/login/web` (the state and the PKCE challenge in, GitHub's address out,
     so only the API knows the OAuth app) and `POST /v1/login/web/token`. The API keeps nothing between them: the state
     and the verifier are the web backend's. The account that isn't a user is in the problem itself (`account`).
     `POST /v1/users` adds one, as the admin: idempotent for an active user, a conflict for a pending or suspended one.
     The admission policy lets an admin create an `active` `User` only, without a `kube` subject. The client secret is
     at `angband/<env>/api/`, which the API's store role alone reads, at each login: no ExternalSecret, whose operator
     has rights in one namespace per release. **On GitHub** (8d): the app's redirect URI and a client secret.
   - **8c, the web side:** the backend-for-frontend, its sessions (decision 28), the registrations in the database, the
     pages.
     **Settled in 8c:** GitHub's callback is `<origin>/login/callback`, outside `/api`. A session is a user's, with
     their token, or a stranger's, with only their GitHub account. The page's message travels with the login in
     progress, so asking to join takes one trip to GitHub. Whether someone is an admin is asked of the API at each call,
     through `GET /v1/users`, which refuses anyone else: no new operation. Refusing asks it too, and is itself refused
     for someone who is a user already (an approval that stopped half way). An approval in the database of an account
     the API no longer knows is forgotten at their next login, so they may ask again; a refusal stays, and `angband users
     add` is the way round it. `Origin` is checked on everything that isn't a read. The gate opens on the login page for
     whoever is a user; its sound plays if the browser allows it. The phone's cut-off layout was the screenshot tool's
     (headless Chrome is never narrower than 500 pixels). A stand-in for the API and GitHub serves both the tests and
     the development of the pages. Tried by hand on kind, against the real API and the fake GitHub.
     **For 8d:** `SERVER_ORIGIN` and `ANGBAND_API_URL` in the chart; one replica, and `Recreate`; the new variables have
     no default, so the server doesn't start without them.
   - **8d, deployed:** the chart (its namespace, NetworkPolicies, the database, its host on the ingress gateway), the
     e2e tests on kind, then OrbStack, where `api.signup` is switched off. **Wiremap:** `angband-web`, its database and
     its calls.
     **Settled in 8d:** `web.enabled`, off by default. The server and its PostgreSQL share the namespace `angband-web`, with no
     Kubernetes token in either. The password is at `angband/<env>/web/`, read by a third External Secrets release (each
     has rights in one namespace only). The chart refuses a login callback that isn't the web UI's. **The image** is compiled
     once and assembled for both architectures; its scan fails on what a newer version fixes, and counts the rest, as
     Debian leaves some open. **CI:** a change to `web/` alone runs the cluster's setup and the web UI's tests only (`TestWeb…`). **Three pull requests:**
     OrbStack pins our images by digest, so the image has to be published first. #158 brought the publishing but changed
     nothing in the image, so a small change to it followed. The third turns it on for OrbStack, and adds it to the Wiremap
     model, which describes OrbStack. Guide:
     [page 16](../docs/guide/16-web.md).

   **e2e** (fake GitHub): an account registers, and no `User` exists; an admin approves it, it signs in and signs out;
   a refused and a suspended one are told so; the web backend without an admin's login can't create a user; a
   registration whose handle and number don't go together is refused at the approval; the browser never receives an
   Angband token; a login whose `state` isn't the browser's is refused.
9. **`angband-web`, the views.** Agents, one agent with its decisions live (SSE), runs, one run with its output. The
   API has no stream of the lists' changes: they are read again every few seconds, and a stream is added only if that
   isn't enough. No cache view: the API has no cache operations (decision 16).
   **Two pull requests:** 9a, the agents and their decisions; 9b, the runs and their output.

   **Settled in 9a:** the browser's own `EventSource` reads the decisions, with the session cookie: no token in a page. The
   web UI's server reads angband-api's stream and sends each decision on with its time as the event's id, so a connection
   that reopens misses nothing. One stream of angband-api's per open page, each with an HTTP client of its own
   (learnings, 59); it ends when the page closes, or within 5 seconds of signing out. The lists are read every 5 seconds,
   only while the tab is looked at. **e2e:** T131.

   **Settled in 9b:** a run's output is a stream like the decisions'. It can't resume, so it starts over when it's opened again.
   Its end is an event of its own, sent once the run's state says so. No time limit before the first byte: a run may be silent
   for as long as it likes. **e2e:** T132.
10. **`angband-web`, actions, the terminal, onboarding, repositories, and the admin module.** angband-api has every operation
    needed, but one (the catalog of images, below). **Five pull requests**, in this order, each usable by itself. After
    10c, the web UI does the everyday work; 10d and 10e are what is now done once, from the command line.

    - **10a, actions** (done 2026-12-17). *Start an agent:* a repository, a profile (`GET /v1/profiles`, with what each reaches), a credential
      for each provider, and for how long. *Extend* its grant. *Stop* it, and *stop or remove a run*.
      - **Starting goes on when the page closes.** In the API a start stops if its client goes away. Our server is that
        client, and carries on; the page follows the steps, and finds them again if it's reloaded. A restart of our
        server stops a start half-way: asking again resumes it, as the API says.
      - **Stopping an agent deletes its workspace,** with the work nobody pushed. The page says so, and asks: stop and keep
        the workspace, or stop and delete it. No default, and not the browser's `confirm`.
      - **e2e, T133:** Alice starts an agent from the page, extends it, and stops it keeping the workspace, then not; Bob can't
        touch it; a name taken by another repository is refused with a message a person can read.
      - **As built:** the steps stay ten minutes after the end. A run started by an issue, stopped from its page, leaves `angband:running` on the
        issue, as with the CLI: the page says so. Having the controller report it is a later idea.
    - **10b, repositories: onboarded, then up or down** (decided and done 2026-12-17). The same idea as registering (decision 29): the web
      UI's database holds what a person wants, and the `Repository` object exists only while it's up.

      | | In the database | In the cluster |
      |---|---|---|
      | **Onboarded** | the repository, its profile and triggers, who added it | nothing |
      | **Up** | the same | the `Repository`: its labels start runs |
      | **Down** | the same, for next time | nothing: its labels start none |

      - **Why:** what people change every day leaves the values, where it's mixed with the infrastructure. It can be prepared before
        it runs, and put up again after the cluster is rebuilt, from the database's backup.
      - **The checks are at *Up*,** which is the API's declaration (decision 23), as the person: their rights on GitHub, the GitHub App's
        access, the profile, `federated` for admins only. A row in the database gives no right, so whoever changes one gains nothing.
      - **While it's up, the object says what runs.** Saving a change doesn't apply it: the page says *not applied yet*, with
        *Apply*. Nothing copies one to the other behind people's backs.
      - **The page shows both.** It reads the object through the API: one changed or declared elsewhere (`angband repositories`,
        `kubectl`) is shown as different, or offered to be saved.
      - **Without the database,** what is up keeps working. The CLI knows only what is up.
      - **Each person sees what they onboarded;** an admin sees everyone's. An admin may put them down, not up nor change them: they run in the name of who saved them. A repository has one object, so a second person's *Up* is refused, and
        they are told whose it is.
      - **No *Down* while a run is going.** The controller's access to the repository goes with the object: the run couldn't report
        its end, and its issue would keep `angband:running`. So the button is disabled, with the issues it waits for, and angband-api refuses
        (`409`, `conflict`), whoever asks: `angband repositories remove` has the same problem today.
        - *Going* is a run that hasn't ended, or whose end isn't on its issue yet. The controller writes their issues in the
          `Repository`'s status, before it starts one. Not read from the label: angband-api can't (`metadata: read`), and one left behind
          would block *Down* for ever.
        - It can't last: a run has a deadline (2 h), and one that can't report is forgotten an hour after its end.
      - **Then `angband-scala` and its trigger leave `deploy/values/orbstack.yaml`,** and are onboarded from the page. `controller.repositories`
        stays in the chart, for those who want it all in git. The first admin stays in the values; others join on the web UI.
      - **The installation guide gets the database's backup and restore.** Until now, losing it cost little.
      - **e2e, T136:** Alice onboards a repository, and no object exists; up, its label starts a run; changed, the old trigger still runs until *Apply*;
        *Down* is refused during the run, for the CLI too; then
        down, the label starts nothing, and up again, it does. One she doesn't administer on GitHub is refused at *Up*, in words she
        can read. Bob sees none of it.
    - **10c, the terminal** (done 2026-12-18). `claude` or a shell, in the browser, with xterm.js (MIT). The browser opens a WebSocket to our
      server, which opens `angband.exec.v1` with the user's token and relays the frames. No protocol of our own: the browser
      speaks the same one (`api/exec.md`).
      - **It checks where it's opened from, by itself.** A WebSocket opens with a `GET`, and `Guard.sameOrigin` lets those
        through: another site's page could otherwise open a terminal with the user's cookie. **e2e:** another `Origin` is
        refused.
      - **A document of its own,** `/terminal/<agent>`, in its own tab. xterm.js writes `<style>` elements, which our policy
        refuses. Only that page gets `style-src 'unsafe-inline'`; its scripts still come from our host only. The other pages
        keep the strict policy, and don't load the library.
      - **Signing out closes it** within 5 seconds, like the streams. The token's expiry doesn't, as for the CLI.
      - **Closing the tab ends the command,** as closing a terminal does: the page warns before it closes. The same goes for a
        lost connection, and for a new version of our server. Keeping it alive would need a terminal multiplexer in the
        agent images: an open question, below.
      - **First, a spike:** zio-http's WebSockets with a subprotocol, both ways, a slow reader slowing the command down, and the
        session through the ingress gateway after an idle hour.
      - **e2e, T134:** Alice types a command and reads its answer and exit code; the size follows the window; Bob, a stranger, and
        another site's page are refused; signed out, it closes.
      - **Settled by the spike (2026-12-18), on zio-http 3.11.6:**
        - **zio-http reads a WebSocket into a queue without bound;** its sends do wait for the socket. A writer sent 250 MB in
          under a second to a reader that had taken 43 frames. So angband-web reads angband-api with **the JDK's WebSocket**,
          which reads a frame when asked: the brake goes through the relay. With it, a page reading a frame every 50 ms held
          the source to 63 frames of 64 KiB in 3 seconds.
        - **zio-http upgrades without the subprotocol** when the client offers another, or none, and its client accepts a
          server that answers none: we check both.
        - **Its close frames:** left to zio-http, the page's close is answered after ours, and Chrome counts the session as
          broken. They come to us (`forwardCloseFrames`), and one goes out.
        - **The ingress gateway, idle:** two WebSockets through it on kind, one silent and one pinging every 30 seconds, were both still open after 65 minutes.
          The pings stay, for the proxies in front of it.
        - **What angband-api refuses before the command starts reaches the page as an `exit` frame** with the problem: a
          browser can't read why a WebSocket was refused (`api/exec.md`).
    - **10d, the person's own** (done 2026-12-18). The default credential for each provider, and the personal secrets, by
      name with their date: store, replace, delete. A value goes one way only: the field is emptied once it's sent, and
      nothing logs or stores it here. **e2e, T135:** a stored value isn't in any answer, nor in our log.
      - **A page of its own, `/settings`** (decided 2026-12-18), linked from the header and the profile page: the profile
        page is a painted scene, with no room for forms.
      - **angband-api had it all already** (`PUT /me/preferences`, `/me/secrets`): angband-web only passes it on.
    - **10e, the admin module** (done 2026-12-18). Users: the list, suspending one, letting them back. It joins *Requests* under *Admin*, for admins
      only; the API decides, not the page. **e2e, T137:** suspended from the page, a user's next call fails.
      - **`/users`, beside `/requests`** (now *Who asks to join*), with *Admin* in the header leading to it. A pending user
        (`angband signup`) gets *Approve*: the same `PATCH /users/{id}`. angband-api had it all already.

    **Left out: the catalog of agent images** (decision 30). Images are in Angband's configuration today, in each profile. An
    admin changing them from a page needs a new object and API operations first (decision 18): step 12.

11. **Maybe: a Zig CLI** (decision 15).

12. **Profiles as objects, declared from the web UI** (decision 32; planned 2026-12-18). The last live data in an
    environment's values (`agents.profiles`, `controller.profiles`) moves out of the chart, as repositories did in 7 and
    10b: what's left there is the installation's settings. **Three pull requests**, each usable by itself.

    - **12a, the `Profile` object, read everywhere** (done 2026-12-18). As planned, but: `env` is a list of
      `{name, placeholder}` (a map checked by CEL over keys and values cost more than the API server allows, learning
      §71); the policy's parameters are a ConfigMap of their own, `angband-profiles`, and it checks the catalog only when
      the chart writes it (`catalog.create`), else angband-authz refuses a grant of an unknown secret as before; and
      everyone reads the profiles through `system:authenticated`, the services included.
      - **The CRD**, cluster-scoped, named after the profile: `image` (optional: the cluster's default otherwise),
        `secrets`, `repoScoped`, `hosts`, `env` (a variable → a placeholder, never a value), `workspace.size`,
        `triggers` (whether a trigger may use it: today's `controller.profiles`), `declaredBy` (a user's id; empty when
        it comes from the configuration). Its schema holds what `internal/agent`'s checks hold today: names, placeholders
        only in `env`, `repoScoped` within `secrets`, and a trigger's profile without a person's secret (`CLAUDE_OAUTH`,
        today a `fail` in the chart).
      - **What the schema can't know is held by an admission policy** that reads the chart's agents' config
        (`paramRef`): **hosts among the providers'**, secrets among the catalog's. It holds for `kubectl` too, so the API's
        own checks are for clear messages, not for safety.
      - **The chart renders `agents.profiles` as `Profile` objects** (empty `declaredBy`) instead of putting them in the
        `angband-agents` ConfigMap, whose format goes to version 5 (no `profiles`). `controller.profiles` becomes their
        `triggers: true`. kind's and e2e's profiles stay in their values, and the chart's default `repo-rw` too: a fresh
        install still has one.
      - **The readers:** `internal/agent`'s `LoadConfig` lists the `Profile`s besides the ConfigMap, so `angband up` through
        angband-api, the triggers (`internal/trigger`), angband-api's `GET /v1/profiles` and repositories' checks keep
        their code. Everyone may read them: users' ClusterRole gets `get`, `list` and `watch`; nobody else writes them.
      - **No change seen by anyone:** e2e passes as it is, with a check that the ConfigMap has no profile any more and
        that a profile written with `kubectl`, with a host no provider has, is refused (**T139**).
    - **12b, the API: declaring, changing and removing one** (done 2026-12-18). As planned, and: **what runs may hold
      follows the trigger profiles** (user's choice, 2026-12-18): angband-users writes the controller's admission
      policies' parameters, `angband-controller-limits` (the chart's `-policy` as a floor, plus each `triggers: true`
      Profile's secrets and image), else a declared trigger profile's runs would be refused. angband-api reads the
      catalog's secret names (one ConfigMap, by name) for `GET /v1/providers` and its own refusals. There is no
      `angband profiles` command; none was added. `PUT /v1/profiles/{name}` (create or replace) and `DELETE`,
      **admins only**: Kubernetes decides (the ClusterRole `angband-api-admins` gets them, decision 9), as for users.
      - **Refused, in words:** a profile from the configuration (`409`: "change it in Angband's configuration"), a host no
        provider has, a secret the catalog hasn't, and **removing one a repository's trigger names** (`409`, which ones),
        as 10b refuses a repository with a run going. Agents running on a removed profile keep their grant until it ends.
      - **`GET /v1/profiles` says where each comes from** (configuration or who declared it), and **`GET /v1/providers`**
        gives the hosts a profile may use, for the page.
      - **The CLI:** `angband profiles` lists them, as today; declaring stays the web UI's (decision 18 asks the API
        first, not every client).
      - **e2e, T140:** Alice declares a profile, Bob starts an agent with it, and it reaches its hosts and no other; Bob
        can't declare one; a host no provider has, a configuration profile, and removing one a trigger uses are refused.
    - **12c, the web UI: Admin → Profiles** (done 2026-12-19). As planned, and: a declaration's states are *saved*,
      *applied*, *changed since applied*, *applied, not saved here* and *configuration*; **Forget** drops a saved
      declaration once it isn't applied (`409` before). The page and its API are `agent-profiles`, since `/api/profiles`
      already gives the start form the names. **A configuration profile's name can be saved** (2026-12-19, after the
      first try on OrbStack refused `orca` and it was saved as `orca2`): it waits, and *Apply* is refused until the
      configuration lets it go; T141e. Guide 16, "The profiles, for the admins". The same two phases as
      repositories (10b), in its database:

      | | In the database | In the cluster |
      |---|---|---|
      | **Declared** | the profile, who wrote it, when | nothing |
      | **Applied** | the same | the `Profile`: the start form, `angband up` and triggers offer it |
      | **Removed** | the same, for next time | nothing |

      - **The form** picks hosts from the providers' list and secrets from the catalog's, and shows what changes when an
        applied profile is changed: *Apply* again replaces the object; agents already running keep their grant.
      - **Configuration profiles are listed, read-only**, with where they come from. **Admins only**, like *Users*: the
        page hides itself from others, angband-api decides.
      - **e2e, T141:** Alice declares a profile on the page (nothing in the cluster), applies it (the start form offers it),
        removes it (it's gone, the declaration stays), and applies it again; Bob gets `403` on every one of these.

    **On OrbStack, by hand** (done 2026-12-19, `docs/installation.md` part M; `orca` couldn't be started for 45
    seconds; step 12 is done): after 12c, `orca` is declared on the page
    and saved; the pull request that takes `orca` out of `deploy/values/orbstack.yaml` is merged, and ArgoCD deletes its
    configuration `Profile`; *Apply* makes it again, declared. Between the two, minutes, `orca` can't be started; running
    agents keep theirs. `controller.profiles: [orca]` becomes the profile's *usable by triggers*.

    **Left as they are:** `providers` (decision 32), the default agent image, and the first admin's `users` entry, which
    lets someone log in before anyone can approve.

13. **GitHub, the source of trust for repositories** (decision 33; planned 2026-12-19). **Four pull requests**, in this
    order: the catalog's lists go last, once nothing depends on them.

    - **13a, the check at `up` and `extend`** (`internal/api`). *Done 2026-12-19, as planned, but:* the permission
      needed comes from the catalog's `permissions` of the repository-scoped secrets (`write` or `admin` on anything →
      `write`), not from their names, and a catalog that can't be read counts as writing; `extend` reads the grant's
      `scopes`; without `api.repositories` (no GitHub client), nothing is asked, as before; the read-only profile and
      the extension after losing access are in the unit tests (envtest), not e2e. Planned: `onGitHub` takes the permission it requires; `up` and
      `extend` ask GitHub with `Installed` and `PermissionOf`, as declaring does. The permission follows the profile's
      `repoScoped` secrets (`write` for `GITHUB_APP_RW`, `read` otherwise). **Always the full `owner/repo` that
      `Installed` returns:** scopes hold short names, so `someone-else/angband-spike`, where the caller is an admin, must
      not pass for the installation's. GitHub unreachable: `503`, the agent isn't started. The fake GitHub gives each
      user a permission per repository (today `write` on all), and one user none.
      - **e2e, T142:** Bob, with no access to a repository, is refused at `up`, with its name; Alice, with `write`, gets an
        agent whose token reaches that repository only; a read-only profile needs `read`; another owner's repository of
        the same name is refused.
    - **13b, angband-api writes the grants.** *Done 2026-12-19, as planned, but:* the policy (`angband-api-grants`)
      doesn't check the profiles' secrets (profiles are objects, declared at any time: angband-authz checks the
      secrets against the catalog); it requires `angband.io/created-by: angband-api`, may change a user's grant from
      before (no such label), never the controller's, and the owner is the agent's StatefulSet only; users lose the
      verbs only with `api.enabled` (without the API, they still start agents with their kubeconfig); the API reads a
      grant with the user's rights and writes it with its own (no `get`, no `delete`); the wiremap has no Kubernetes
      objects, so nothing changes there. Planned: It creates and changes users' `AgentGrant`s with its own identity, after
      13a's check; users' ClusterRole keeps `get`, `list`, `watch` and `delete` on them, and loses `create`, `update` and
      `patch`. **An admission policy holds the API** to what it may write: users' namespaces only, the namespace's user
      label, an `expiresAt`, the profiles' secrets, every App secret scoped to one repository. The StatefulSet stays the
      user's (impersonated), so Kubernetes still says who started what.
      - **e2e, T143:** a grant created with a user's kubeconfig is refused; `angband up` and `extend` through the API
        still work; the API can't write a grant in the shared namespace or with two repositories.
    - **13c, no unscoped App secret** (`internal/authz`). *Done 2026-12-19, as planned, but:* `installation: true`
      goes in the secret's `source` (with the other github-app settings); every github-app secret is now scopable,
      its key available or not (an unavailable one could otherwise be neither scoped nor unscoped); a profile holding a
      `GITHUB_APP_*` secret outside `repoScoped` is refused earlier, at `up` (with its name) and when declared through
      the API, since 13a's GitHub check follows `repoScoped`; the catalog's parser is strict, so on OrbStack the
      catalog changes right after the new angband-authz, with minutes of `503` at starts (`docs/installation.md`
      part N); before the sync, OrbStack's only unscoped App secret was angband-api's own. Planned: A grant naming a `github-app` secret without a scope isn't
      accepted (`ScopeRequired`), unless the catalog marks the secret `installation: true`: `GITHUB_APP_CHECK` only,
      which lists the installation with `metadata: read`. Before the sync, list the grants this would refuse.
      - **e2e, T144:** an unscoped `GITHUB_APP_RW` grant isn't accepted; angband-api's check still works.
    - **13d, the catalog's lists go.** *Done 2026-12-19, as planned, but:* the code already took no list as the whole
      installation, so only catalogs, tests and docs change; the e2e catalog keeps one ceiling, on `GITHUB_APP_RO`, so
      the optional ceiling still has an e2e test (T65); the test comparing the two lists becomes one that the shipped
      catalogs give no list to `GITHUB_APP_CHECK`, `GITHUB_APP_TRIGGERS` and `GITHUB_APP_RW`, and `installation: true`
      to `GITHUB_APP_CHECK` only; the API's "no access" message no longer asks for a change to Angband's
      configuration; the wiremap needs nothing (angband-api's call to GitHub goes through the gateway edge it already
      has, and the model has no Kubernetes objects). Planned: `repositories` becomes optional in practice (a ceiling for whoever wants one)
      and leaves `deploy/catalog/grants.yaml`, the e2e values and the install guide's example. The test that compares
      `GITHUB_APP_CHECK`'s list with `GITHUB_APP_TRIGGERS`'s goes too. Docs: `onboard-new-repo.md` loses its step 3;
      guide pages 4, 5, 13, 14 and 15; `onboard-organization.md`; `learnings.md`. **Wiremap:** angband-api's call to
      GitHub at `up`, and its writes to `AgentGrant` (Update mode, then `wiremap check`).

    **On OrbStack, by hand** (recorded in `docs/installation.md`): after 13a to 13c are live and checked, the App's
    installation set to *Only select repositories*, if it isn't; then the catalog without its lists, with
    `scripts/render-grants.sh orbstack | kubectl apply -f -`. **Rolling back** is putting the lists back in the
    catalog: no code change.

    **Left as they are:** the triggers' check (`write` on the label's author, step 7), and one scope for all watched
    repositories in the controller's grant: a repository taken out of the installation still stops them all.

**Later: several replicas of the web backend**, with the sessions in PostgreSQL, Redis or Apache Geode (decision 28).

**Parity with the current CLI first.** Steps 1 to 4 make the API do exactly what the CLI does today, and the CLI go
through it; **steps 5 to 7 (users as objects, signing up, repositories) start only once step 4 is done.** They add to
the API without breaking it (decision 17). The web UI (steps 8 to 10) follows them, so its first version already has
signing up.

**Done when:** a new person signs up, is approved, declares a repository and stores their subscription; then, on
OrbStack, you log in to the web UI with GitHub, start an agent, open a terminal in it and run
`claude`, and see its decisions live; the same works from `angband login` and the Go CLI with no kubeconfig; and in
CI, on kind, Bob can't reach Alice's anything through the API or the web UI.

## By hand, before angband-api runs on OrbStack (2b)

Things only a person can do. 2a built the service, 2b the chart, which reads what these give: `api` stays
`enabled: false` in `deploy/values/orbstack.yaml` until the first two are done.

- [ ] **Register a GitHub OAuth app.** On github.com: *Settings → Developer settings → OAuth Apps → New OAuth App*
  (or the organization's *Settings → Developer settings → OAuth Apps* for an app the organization owns).
  - *Application name*: Angband (anything); *Homepage URL*: the repository's URL (anything).
  - *Redirect URI*: `https://<angband-api's host>/v1/login/`. The device flow never uses it, but GitHub
    requires one. Step 8 changes it to the web UI's (below). The host is `api.host` in `deploy/values/orbstack.yaml`
    (`angband-api.k8s.orb.local`: OrbStack sends every name under `k8s.orb.local` to its LoadBalancers); it can
    change later without touching tokens.
  - After creating it, tick **Enable Device Flow**. Without it, GitHub answers `device_flow_disabled` and the API
    `400 invalid`.
  - **No client secret yet:** the device flow doesn't use one. Step 8's code flow will (below).
- [ ] **Give the chart the client ID**, in `deploy/values/orbstack.yaml`: `api.github.clientId`, and turn the API on
  (`api.enabled: true`). It isn't a secret: the device flow sends it in clear, and GitHub calls it public.
- [x] **Add each user's `githubId`** to `users[]`, the account's number, which logins are matched on (decision 8):
  `gh api users/<handle> --jq .id`. Done for OrbStack's first user in 2b (`github: cheleb, githubId: 378539`); the
  chart refuses the API without one for every user.
- [ ] **Once it runs**, check the name reaches the ingress gateway (`curl --cacert <angband-ca> https://<host>/v1/info`),
  and that the redirect URI names it.

## By hand, before the web login runs on OrbStack (8d)

All done on 2026-12-14: the web UI runs on OrbStack, and the first login went through.

The steps, their checks and where they stand: [`docs/installation.md`](../docs/installation.md#g-the-web-ui-on-orbstack).
The first two, and storing the secret, are explained in
[the guide](../docs/guide/16-web.md#the-github-oauth-app-step-by-step). The app is the one whose client ID is in
`deploy/values/orbstack.yaml`.

- [x] **Change the OAuth app's redirect URI** to `https://angband-web.k8s.orb.local/login/callback` (decision 27). The CLI's
  login isn't affected.
- [x] **Generate the app's client secret**, on the same page of GitHub, and keep it for the next step.
- [x] **The store**, from the repository's root, on OrbStack's context: the commands of
  [the store's README](../deploy/secret-store/README.md#the-web-uis-database-password) (the namespace, trust-manager, `setup`,
  the third External Secrets, the database's password), then
  `scripts/store.sh put --env orbstack --api GITHUB_OAUTH_CLIENT_SECRET -`, which asks for the secret.
- [x] **Merge the pull request** that turns it on (`web.enabled`, the callback, `api.signup` off). Then log in at
  `https://angband-web.k8s.orb.local`, with a browser that trusts `angband-ca`.

## Open questions

- **A Zig CLI** (decision 15).
- ~~Tapir's OpenAPI code generator~~: **decided (step 8):** not used; written by hand, and checked (decision 25).
- ~~The web UI's GitHub login, one OAuth app or two~~: **decided (step 8):** one per environment (decision 27).
- **What of the imported project's login stays:** the spike of 8a. Its database does (decision 30).
- **Whether a terminal survives a closed tab** (step 10c): a multiplexer such as tmux, in our agent images and perhaps in the image
  contract, which people's own images follow too. Decide once 10c has been used for a while.
- **The catalog of agent images, changed by an admin** (decision 30): its object, its API, and who uses it. After step 10.
- **Whether the CLI gets a signup back**, once the web UI registers people (decision 29).
- **The tool that scans the web image** for vulnerable packages: 8a.
- ~~trust-manager and dynamic namespaces~~: **decided (step 5):** the reconciler copies the bundle into the
  namespaces it renders; trust-manager stays limited to a fixed list.
- ~~angband-authz and new users~~: **decided (step 5):** the personal Secrets get their own namespace, which
  angband-authz watches (5b).
- ~~The reconciler's rights~~: **decided (step 5):** its own service, `angband-users`, with `bind` on three
  ClusterRoles by name, and admission policies on its writes; `escalate` on one ClusterRole, the API's impersonation
  list (5b).
- ~~Whether `angband up` requires a declared repository~~: **decided (step 7):** no. ~~Whether other users may start
  agents on a repository someone else declared~~: **decided (step 7):** yes; only who declared it, or an admin,
  changes its triggers.
- ~~Who approves~~: **decided (step 6):** admins only, at first. Organizations would need a new permission on the
  GitHub App, and the API making users active by itself.
- **Whether users lose their direct Kubernetes rights** once every client goes through the API. Not needed for safety
  (decision 14), but it would make the API the only way in, and simplify onboarding (7g, decision 14).
