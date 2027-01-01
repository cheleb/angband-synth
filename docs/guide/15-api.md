# 15. The API: GitHub login, and every call as the user

Until phase 8, every client of Angband was the CLI with a kubeconfig. **angband-api** puts the CLI's logic in the
cluster behind an HTTP API, described by [`api/openapi.yaml`](../../api/openapi.yaml), so a client needs no Kubernetes
at all: a person logs in with GitHub and gets a token. Plan:
[`plans/phase-8-api-and-web.md`](../../plans/phase-8-api-and-web.md). It serves what the CLI's user commands do: who I am and
my preferences, profiles, credentials; agents listed, started (each step as an event), extended, checked and
deleted; commands run in them (a WebSocket); runs listed, their output (followed), stopped; an agent's decisions (live,
as server-sent events). The CLI goes through it once logged in (step 4a, [below](#the-cli-through-the-api)).

The question behind it: **how does a service act for many people without becoming a second authorization model?** It
doesn't decide; it asks Kubernetes, as them.

## The path of a call

```
client ──HTTPS──▶ ingress gateway ──HTTP──▶ angband-api ──as the user──▶ Kubernetes API server
 (CLI, web)       (angband-ingress)          (angband-api)
                                                  │
                                                  ├──8200──▶ OpenBao (users' personal secrets: written, never read; its OAuth app's: read)
                                                  ├──8444, by SNI──▶ egress gateway ──▶ github.com, api.github.com (login)
                                                  └──443, as an agent──▶ egress gateway, angband-authz ──▶ api.github.com (repositories, access)
```

| Piece | Where | What it does |
|-------|-------|--------------|
| **Ingress gateway** | `angband-ingress` | The one way in from outside. TLS for `api.host` (cert-manager, `angband-ca` by default), routes that name to angband-api and nothing else. It also serves the web UI, under a name and a certificate of its own ([page 16](16-web.md)). Istio's own `Gateway` and `VirtualService` on an injected gateway Deployment, like the egress gateway: no Gateway API CRDs to install |
| **angband-api** | `angband-api` | Alone in its namespace, Pod Security `restricted`, outside the mesh. Its own rights: impersonating the users, reading angband-authz's logs, creating a `pending` `User`, and writing the users' personal secrets in the store, without reading them ([page 14](14-users.md#personal-secrets)); writing the `Repository` objects users declare ([page 13](13-triggers.md#declaring-a-repository)); and writing the users' `AgentGrant`s (step 13b) |
| **Egress gateway** | `angband-egress` | Passes the API's GitHub traffic through on 8444, by SNI, as it does angband-authz's token traffic. The API has no internet of its own. To ask someone's access to a repository (declaring it, starting or extending an agent), the API is also a caller like an agent: a placeholder, an AgentGrant, angband-authz putting the token in |

## Logging in: GitHub's device flow, run by the API

1. The client asks the API for a login (`POST /v1/login/device`). The API asks GitHub for a device code with the
   OAuth app's client ID and hands back a **user code** and the login's handle.
2. The person opens `https://github.com/login/device`, signs in, types the code, and approves the app.
3. The client asks for the token (`POST /v1/login/device/token`): 202 while the person hasn't approved, then 200.
   The API gets GitHub's token, asks `api.github.com/user` **whose** it is, and throws it away.
4. The account's **number** (`id`, not the handle: a handle can be renamed, then taken) is looked up in the active
   `User`s' `githubId` ([page 14](14-users.md)). Not there: 403 `not_a_user`, no token. There: an Angband token, 12 hours by default.

**Asking to join** (`api.signup.enabled`): `angband signup` is the same flow, finished at `POST /v1/signup`. An account
that isn't a user becomes a `pending` one, and its login is kept: until an admin approves it, it only answers "an admin
has to approve you"; then the same login works. One suspended can't sign up again. [Page 14](14-users.md#signing-up)
says who approves and what holds the API to it.

The API keeps no state between the calls: the login's handle is GitHub's device code. Its tokens are signed with an
Ed25519 key (`ang1.<payload>.<signature>`); the key is a cert-manager certificate's, kept across renewals, so only a
new key logs everyone out.

### With a browser (the web UI)

The same login, with GitHub's **authorization code flow** (`api.webLogin.callbackUrl`; off by default). The web UI's
server ([page 16](16-web.md)) is the client here, never the browser:

1. It makes a random `state` and a PKCE verifier, keeps both with the browser's login in progress, and asks
   `POST /v1/login/web` where to send the browser. The address has the verifier's SHA-256, not the verifier.
2. The person says yes on github.com, which sends the browser back to the callback with a **code** and the `state`. The
   server checks that the `state` is the one it made: otherwise someone else's login could be slipped into this browser.
3. `POST /v1/login/web/token` with the code and the verifier gives the Angband token. GitHub takes a code once, with the
   app's **client secret**, which only the API has, and with its verifier: a code stolen on the way is worth nothing.

The API still keeps no state. It reads the client secret from OpenBao at each login, so a new one needs no restart.
An account that isn't a user gets `not_a_user`, and the problem's `account` says which one GitHub says it is: the web
UI registers that one, not one a browser claims to be.

**Every call checks the user again.** One suspended or deleted is refused at their next call (401), whatever their
token says: the API watches the `User` objects. No revocation list is needed.

## Acting as the user: impersonation

The API calls Kubernetes as **`angband:user:<id>`** (`Impersonate-User`), the name the user's RoleBindings have, so
**RBAC, the admission policies and the per-user namespaces stay the boundary**: Bob asking the API for Alice's agent
gets what Kubernetes gives Bob, nothing (404). Nobody authenticates with such a name: it exists only for this. So a
user needs no Kubernetes account; their `kube` subject, if any, is for `kubectl`, with the same rights.

**Whom it may act as** is one ClusterRole, `angband-api-users`: `impersonate` on `users`, by name, the active ones
only. angband-users writes it as users come, go or are suspended ([page 14](14-users.md)), and an admission policy
refuses anything else in it: another name, a group, a ServiceAccount, or a rule without names (which would mean
anyone). With no active user it has no rule at all.

It does five things as itself: it reads the `User` objects (who is logging in), it creates a `pending` one for who
signs up, it writes the repositories users declare, after asking GitHub ([page 13](13-triggers.md#declaring-a-repository)), it reads angband-authz's logs, an agent's decisions, for which it first looks the agent up **as
the user**, and answers only for the user's namespace, and **it writes the users' grants** (below).

**The grants are the API's to write** (decision 33, step 13b): with it, a user's `angband-u-agents` keeps `get`,
`list`, `watch` and `delete` on `AgentGrant`s, and loses `create`, `update` and `patch`. So every grant in a user's
namespace is one the API wrote after asking GitHub (or the controller's, for a run). The rest of a start stays the
user's: the StatefulSet is created as `angband:user:<id>`, so Kubernetes still says who started what. The policy
**`angband-api-grants`** holds what the API writes: a user's namespace only (its `angband.io/user` label), the grant
labelled with that user and `angband.io/created-by: angband-api`, an `expiresAt`, every `GITHUB_APP_*` secret scoped to
exactly one repository, owned by the agent's StatefulSet only; it may change its own grants and a user's from before
13b (no `created-by`), never the controller's, and delete none. Which secrets a grant holds stays angband-authz's to
check, against the catalog. Without `api.enabled`, users write their grants as before.

## Setting it up

1. **A GitHub OAuth app** (GitHub: Settings, Developer settings, OAuth Apps, New OAuth App). Homepage: anything.
   Redirect URI: the web UI's, the same as `api.webLogin.callbackUrl` (GitHub requires one; the CLI's login doesn't use
   it: without the web UI, anything). Tick **Enable Device Flow**. Its **client ID** is not a secret. The CLI's login
   needs no client secret; a browser's does ([step by step](16-web.md#the-github-oauth-app-step-by-step)): generate one there, then
   `scripts/store.sh put --env <env> --api GITHUB_OAUTH_CLIENT_SECRET -` (it asks for it, without showing it).
   Run `scripts/store.sh setup` again first, if it ran before phase 8's step 8b: it lets the API read it.
2. **Each user's `githubId`:** `gh api users/<handle> --jq .id`. The chart refuses the API without one for every user.
3. The values:

   ```yaml
   users:
   - {id: …, github: alice, githubId: 1234567, kube: {user: alice@example.com}}
   api:
     enabled: true
     host: angband.example.com        # what clients reach; the ingress certificate's name
     github: {clientId: Ov23li…}
     webLogin: {callbackUrl: "https://web.example.com/login/callback"}   # optional: logging in with a browser
     admins: [a11ce000-0000-4000-8000-000000000001]   # who approve and suspend users (ids)
     signup: {enabled: true}                          # optional: anyone with a GitHub account may ask to join
     repositories: {enabled: true}                    # optional: users declare repositories; needs the controller, and GITHUB_APP_CHECK in the catalog
   ```

   `github.com` and `api.github.com` must be in `providers` (they are by default): the egress gateway passes them
   through.
4. **Reaching it.** The ingress gateway's Service is a LoadBalancer (`api.ingress.serviceType`): point `api.host` at
   its address. Its certificate comes from `api.ingress.issuer` (default `pki.issuer`, Angband's private CA): clients
   must trust that CA, or use a public issuer. On OrbStack, its own proxy answers instead, with a certificate the Mac
   trusts: no `--ca` there ([page 16](16-web.md#on-orbstack-two-addresses)).

### Keeping it inside the cluster

`api.internal: true`, when the web UI is all the internet should see. The web UI doesn't notice: it calls angband-api directly, inside the cluster.

- The ingress gateway serves `api.host` on port **8444** only, behind a Service of its own, `angband-ingress-internal` (ClusterIP). The public Service
  has 443 alone, where the API's name has neither a certificate nor a route. **Leaving the name out of the DNS wouldn't do that:** anyone could still
  send it to the public address.
- Its certificate comes from `pki.issuer` (Angband's CA), so the name is in no public log. `api.ingress.issuer` is then the web UI's only.
- A `host` that works in the cluster with no DNS record: `angband-ingress-internal.angband-ingress.svc`.

The CLI from a laptop, for someone whose kubeconfig allows port-forwards in `angband-ingress` (an admin):

```sh
kubectl -n angband-ingress port-forward service/angband-ingress-internal 8444 &
angband login --api https://<api.host>:8444 --address 127.0.0.1:8444 --ca angband-ca.crt    # remembered: the next commands need only the port-forward
```

From a machine or a pod inside the cluster, the same without `--address` nor the port-forward. A pod needs a NetworkPolicy that lets it out to 8444.
**Everyone else has the web UI only,** until they have such a place to work from.

## Starting an agent, and running commands in it

`PUT /v1/agents/{name}` with `{"repository": "owner/repo"}` is `angband up`: the grant, accepted by angband-authz; the
agent; its image's contract; the clone. With `Accept: text/event-stream`, each step comes as a `progress` event while
it happens, then `done` with the agent, or `error` with a problem. Otherwise the answer comes once the agent is up.
Asking again is harmless: it resumes a start that stopped half-way.

**An admin's grant, then GitHub** ([granted-organizations.md](../../plans/granted-organizations.md)). A repository of an
organization no admin granted the caller is `403 forbidden` ("an admin hasn't granted you `<owner>`"), and GitHub isn't
asked: at a start, at an extension, and to declare or change a repository, for admins too
([page 14](14-users.md#the-organizations-a-user-works-in-by-grant)).

**GitHub decides next** (decision 33, step 13a). Before anything is made, the API asks GitHub, with the App's
`GITHUB_APP_CHECK`, whether the App's installation reaches the repository (`409 conflict` otherwise) and what the
caller's own access to it is. A profile whose repository-scoped secrets may write (the catalog's `permissions`: `write`
or `admin` on anything) needs `write`; one that only reads needs `read`; a catalog that can't be read counts as writing.
Too little is `403 forbidden`, saying which access the caller has and which the agent needs. **`extend` asks again**,
for the agent's grant's scoped secrets: someone who lost access on GitHub can't keep an agent going. GitHub not
answering is `503 unavailable`, and nothing starts. The repository is always the name GitHub gives back, so an
account's access to *its own* `angband-spike` never counts for the installation's. **GitHub is asked through the
repository's organization's installation** (step 14c): an accepted `GitHubInstallation`'s, with its own placeholder
(`ANGBAND_PH_GITHUB_APP_CHECK__<OWNER>`), or the catalog's. An organization with no accepted installation is `409
conflict` before GitHub is asked: "Angband isn't installed on `<owner>`", or "Angband's installation on `<owner>` isn't
accepted (`<reason>`)" ([onboarding one](../onboard-organization.md#another-organization)). The same goes for declaring a repository. Without
`api.repositories`, GitHub isn't asked: the admin's grant and the App's installation are then the only limits, and a
catalog ceiling if a secret has one.

**What the user can act on is a problem with a code**, not `internal`: a name, profile or credential that doesn't
exist is `400 invalid`; a name another repository's agent has is `409 name_taken`; a grant angband-authz refused or an
image off the contract is `409 conflict`; angband-authz not answering is `503 unavailable`; an agent not ready in time
is `504 timeout`. Each keeps the CLI's own sentence as its `detail`.

`GET /v1/agents/{name}/exec?command=…` is `angband exec`, as a WebSocket of the subprotocol `angband.exec.v1`
([`api/exec.md`](../../api/exec.md)): binary frames whose first byte is the channel (input, output, error, the
terminal's size, the exit code). The API relays them to Kubernetes' exec, as the user. Anything wrong before the
command starts (no such agent, an agent not ready, a bad parameter) is still a plain HTTP problem. `?harness=true` in place of
`command` is `angband open`: the agent's harness, by the program its image names ([page 10](10-agent-images.md#declaring-it)); `409 conflict` when the
agent has none recorded. With a terminal
(`tty=true`), the end of input is a hang-up, as when a terminal closes. A size applies beside the command, so it isn't
there when the command starts.

`GET /v1/runs/{name}/output?follow=true` is the run's output as plain text, streamed until the run ends. It waits up
to a minute for the run's pod to start; until the first byte, an error is still a problem.

**The organization's runs** (those a trigger started with `runAs: federated` before step 15d, which belong to no user; since,
every run is its labeller's) are asked for with
`?owner=organization`, on the three operations that read runs. They are for Angband's admins (`api.admins`); anyone else gets `403`
(`forbidden`). Kubernetes decides, not the API: it still acts as the caller, and the chart gives the admins a Role in the shared
agents' namespace (`angband-api-admins`: list the runs and their pods, read the output). No operation stops one; a cluster admin can, with
`angband down <run> -n angband-agents`.

## The CLI through the API

```sh
angband login --api https://<api.host> [--ca angband-ca.crt]   # prints a code to type on github.com/login/device
angband up owner/repo                                          # and every other user command, as before
angband signup --api https://<api.host> [--ca angband-ca.crt]  # not a user yet: ask to join
angband logout                                                 # forget the login
```

`angband login` runs the device flow through the API and saves the token, the URL and the CA in
`angband/login.json` in your configuration directory (mode 600; `$ANGBAND_LOGIN` names another file). `--address
host:port` connects somewhere else than the URL's host (a port-forward, a name not in DNS yet) while TLS still checks
the name. A login again reuses the saved URL and CA.

Once logged in, **every user command goes through the API**: `up` (its steps as they happen), `exec` (the WebSocket,
with your terminal), `extend`, `status`, `check`, `logs`, `down`, `runs`, `output`. So do `users`, `secrets` and `repositories`, which exist only there, and an admin's `runs --organization` and `output --organization`. The others print what they printed
through the kubeconfig: the client (`internal/apiclient`) turns the API's answers back into `internal/agent`'s types,
and a test checks the round trip. Two differences: `up`, `extend` and `down` say `angband-api <url>, as <github>`
instead of a context and namespace; and `logs --json` prints the API's decisions (`verdict`, `method`, `host`,
`path`…), not angband-authz's records (no namespace, pod or address in them).

**The kubeconfig's way is an admin's** (decision 14): asked for with `--kubeconfig`, `--context` or `-n`
(break-glass), and always taken by `cache` (an admin tool, decision 16). Without a login and without one of those
flags, a user command is refused, pointing at `angband login`: `$KUBECONFIG` alone doesn't choose the kubeconfig.
`--api <url>` asks for the API with the login saved for that URL. angband-logs is retired: the API serves decisions
(decision 10). Users keep their RBAC for now; Kubernetes, not the API, is the boundary. **But not on grants** (step
13b): a user's kubeconfig can't `up` or `extend` in their own namespace any more; the error says to log in.

## Trying it

```sh
API=https://angband.example.com/v1
curl -s $API/info
curl -s -X POST $API/login/device                                     # {"loginId":…,"userCode":"WDJB-MJHT",…}
# approve WDJB-MJHT on https://github.com/login/device, then:
curl -s -X POST $API/login/device/token -d '{"loginId":"…"}' -H 'Content-Type: application/json'
curl -s $API/agents -H "Authorization: Bearer $TOKEN"
curl -s $API/me/secrets -H "Authorization: Bearer $TOKEN"                             # names and dates, never a value
curl -s $API/repositories -H "Authorization: Bearer $TOKEN"                           # the declared ones, their triggers
curl -s $API/profiles -H "Authorization: Bearer $TOKEN"                               # each one, and who declared it
curl -s $API/providers -H "Authorization: Bearer $TOKEN"                              # what a profile may choose from
curl -s -X PUT $API/profiles/docs -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"secrets":["GITHUB_APP_RO"],"hosts":["github.com","api.github.com"],"env":[{"name":"GH_TOKEN","placeholder":"ANGBAND_PH_GITHUB_APP_RO"}]}'   # an admin only
curl -sN "$API/agents/orca/decisions?follow=true" -H "Authorization: Bearer $TOKEN"   # live
curl -sN -X PUT $API/agents/orca -H "Authorization: Bearer $TOKEN" -H 'Accept: text/event-stream' \
  -H 'Content-Type: application/json' -d '{"repository":"cheleb/angband-orca"}'          # each step, then done
curl -s -X POST $API/agents/orca/extend -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{"ttlSeconds":7200}'
curl -s $API/agents/orca/check -H "Authorization: Bearer $TOKEN"
curl -sN "$API/runs/orca-x1y2z/output?follow=true" -H "Authorization: Bearer $TOKEN"
curl -s -X DELETE $API/agents/orca -H "Authorization: Bearer $TOKEN"                   # 204 once its grant is gone
```

curl doesn't speak `angband.exec.v1`; the CLI does (`angband exec`, once logged in).

## Profiles, declared by an admin (step 12b)

`PUT /v1/profiles/{name}` declares one, or replaces one that was declared, and `DELETE` removes it: **admins only**, as
for users, and Kubernetes decides (the ClusterRole `angband-api-admins` gets `profiles`, and the admission policy
`angband-api-profiles` holds that what the API writes names the admin asking, and never touches a profile from
Angband's configuration). A profile chooses within the boundary: its hosts among the providers' (`GET /v1/providers`),
its harness among the cluster's (there too), its secrets among the catalog's (angband-api reads their names, only, from angband-authz's catalog ConfigMap), and one
triggers may use holds no person's secret. Its image must be a listed one where the cluster holds agents to the list
([page 10](10-agent-images.md#the-images-agents-may-run)). Refused with `409`: replacing or removing a configuration profile, removing
one a repository's trigger names, or making it no longer usable by triggers while one does (the answer names the
repositories). Agents already running keep the grant they were given.

**A profile triggers may use widens what runs may hold.** angband-users writes the controller's admission policies'
parameters, the ConfigMap `angband-controller-limits`: the chart's floor (`angband-controller-policy`: its
credentials' secrets, its own triggers' profiles, the deadline) and each such Profile's secrets and image.

## Organizations, onboarded by an admin (step 14e)

With `api.organizations.enabled`, an admin adds a GitHub organization through GitHub's App manifest flow (the how-to:
[onboard-organization.md](../onboard-organization.md#through-angband-api); the decisions: [plans/several-organizations.md](../../plans/several-organizations.md),
11 and 12), and links them to Anthropic organizations (16c). These calls are **admins only** (a `SelfSubjectAccessReview` for creating `githubinstallations`),
but for what [an accepted onboarder](#an-organizations-owner-onboards-it-themselves) does:

| Call | What it does |
|---|---|
| `POST /v1/organizations` `{owner, redirectUrl, setupUrl?, appName?}` | the manifest and where the browser posts it (`formUrl`, GitHub's `…/organizations/<owner>/settings/apps/new?state=…`), and a `state`: the owner, the admin and an expiry an hour away, signed with the API's own token key. Refused with `409` for an organization Angband knows already |
| `POST /v1/organizations/{owner}/app` `{code, state}` | GitHub's code, exchanged once (`POST /app-manifests/{code}/conversions`, no credential: the code is it) for the App and its key. The App must be on `owner`. The API creates the `GitHubInstallation` (claiming the name), **imports the key into Transit** as `github-app-<env>_<owner>`, and keeps neither the key nor the client secret; if the import fails the object is deleted. `201`, with `installUrl` |
| `PUT /v1/organizations/{owner}/installation` `{installationId}` | where it was installed, from GitHub's setup redirect. GitHub's `installation_id` there [can be spoofed](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/about-the-setup-url): it's only a claim, angband-authz checks it as for any object (decision 3) |
| `GET /v1/organizations` | the catalog's organization, then each object: `ready`, `installing`, `checking` or `refused` with angband-authz's reason |
| `DELETE /v1/organizations/{owner}` | the object, `204`. Never the key |
| `PUT /v1/organizations/{owner}/anthropic` `{name?}` | its link to an Anthropic organization (step 16c), on any object, onboarded here or by hand: only to one that is `ready`, `{}` for none. An old catalog's own installation (`409`) is made an object first (step 17). `GET /v1/organizations` says each one's `anthropic`: `none`, or the linked one's state (`missing` when it's gone); an old catalog's own has none, and a `detail` |
| `GET /v1/anthropic-organizations` | the `AnthropicOrganization`s, by name and state: never their IDs |
| `PUT /v1/organizations/{owner}/google` `{name?}` | its link to a Google Cloud project (step 18e): the same rules |
| `GET`, `POST /v1/agent-images`, `DELETE /v1/agent-images/{name}`, `POST /v1/agent-images/{name}/inspect` | the images agents may run ([page 10](10-agent-images.md#the-images-agents-may-run)): anyone lists them, with their harnesses and profiles; an admin adds one, removes one added here that no profile names, has one inspected again |
| `GET`, `POST /v1/google-cloud-projects`, `DELETE /v1/google-cloud-projects/{name}` | the `GoogleCloudProject`s: listed as above; added with their IDs; removed, if added here and linked by none |

### An organization's owner onboards it themselves

Someone who owns the organization on GitHub, but isn't an Angband admin, can do it once an admin accepts
([plans/organization-requests.md](../../plans/organization-requests.md)):

| Call | Whose | What it does |
|---|---|---|
| `POST /v1/organizations/{owner}/ownership` `{state, codeChallenge}`, then `…/ownership/answer` `{code, codeVerifier}` | any user's | GitHub's code flow, as the web login, with `read:org`: the caller's role there, `owner`, `not_owner`, or `unknown` when the organization lets no OAuth app ask. The token must be the caller's own GitHub account's, and is dropped. It gives no right: it is for the admin to read |
| `PUT /v1/organizations/{owner}/approval` `{user}` | an admin's | the approval: a `GitHubInstallation` with an `onboarder` and no App, written as the admin, and the organization granted to that user. `approved` for an hour, then `expired`: accepted again, it is a new one. `DELETE /v1/organizations/{owner}` withdraws it, with the grant |
| `GET /v1/me/onboardings` | any user's | the organizations they were accepted for, each with its state |
| `POST /v1/organizations`, `…/app`, `PUT …/installation` | its onboarder's too | the same three steps as an admin's, on that organization only: the App once and within the hour, the installation once |

The onboarder has no right on `GitHubInstallation`s: angband-api writes the App, then the installation, **with its own identity**. An
admission policy holds it to that: only on an object that names an onboarder, only the parts still empty, with that organization's own key name.
Who is calling, and whether it's in time, only the API checks: a policy can't.

With the CLI: `angband organizations accept <org> <handle>`, then the onboarder runs `angband organizations add <org>`.

**What anyone may read** is `GET /v1/owners`: the names of the organizations that are ready and granted to them, to choose a repository's
owner from (`others`: an owner it doesn't list may do too, with an old catalog whose own installation names none).

**Then a repository of one of them** (plans/granted-organizations.md, step D), for whoever is granted the organization:

| Call | What it answers |
|---|---|
| `GET /v1/owners/{owner}/repositories` | the names of those Angband's App reaches there, **private ones too**, without the archived ones. A name says nothing about the caller's own access: the admin who granted the organization vouches for them |
| `GET /v1/owners/{owner}/repositories/{repo}/access?use=agent&profile=…` or `?use=declaration` | `200` with the repository as GitHub spells it, or the refusal that a start (`PUT /v1/agents/{agent}`) or a declaration (`POST /v1/repositories`) would give, in the same words: it's the same code. Both check again |

Without the grant, both are `403` and GitHub isn't asked.

**The link is the admins'; the Anthropic organizations are an operator's** (plans/anthropic-organizations.md, decision
6): an admin can only point an organization at one that already trusts this cluster. The admission policy lets the
admins change `spec.anthropic`, and nothing else with it, on any `GitHubInstallation`; never at creation. Where an
organization has no link, angband-api refuses its organization's access in words, as angband-authz would
(`NoAnthropicOrganization`): a user's grant (`PUT /v1/users/{id}/federated/{owner}`, `409`, as in an organization
they aren't granted with `PUT /v1/users/{id}/organizations/{owner}`; taking one back always
works), and `up` or `extend` with `federated` (`409`).

**The state is the API's word, not a session.** Nothing is kept between the calls: a replay of `/app` finds the object
there (`409`) or GitHub refuses the used code; a state from another admin, for another organization, expired, or an
access token in its place is `login_expired`.

**Kubernetes holds what the API writes**, as for profiles: it writes as the admin (impersonated), the ClusterRole
`angband-api-admins` gets `githubinstallations` (get, create, patch, delete), and the admission policy
`angband-api-installations` holds that an object it creates carries `angband.io/created-by: angband-api`, no
installation yet, and the key `github-app-<env>_<name>`; that it changes and deletes only objects with that label;
and that `clientId`, `signer`, labels and annotations never change. **The store holds the rest:** its policy for
the API has `transit/wrapping_key`, and `transit/keys/github-app-<env>_*` to import a key and to delete one: not the environment's first key
(`github-app-<env>`), nor another environment's. It can't read a key, sign, or make one exportable. It could add a version to a key
(OpenBao can't leave that out of a rule on a prefix: learnings 90 and 125), which does no more harm than deleting it: GitHub only takes the
App's own key. **Deleting** (`DELETE /organizations/{owner}/key`, an admin's) is refused while any `GitHubInstallation` is that organization's or names the key.

## Tested

**T130** (e2e, `api.internal`): on the public port, the API's name is refused in the handshake, and a request for it under the web UI's name gets a
404; the API answers on its own port, the web UI doesn't.

**T119** (e2e, kind, the fake GitHub's device flow, through the ingress gateway): a user logs in; no token, a forged
one or a client too old is refused; Alice sees her agent, run and decisions; Bob, through the API, sees none of
them (404 on each); a GitHub account that isn't a user gets no token; a user suspended is refused at the next
call, and let back in when active again. **T123** ([page 14](14-users.md#tests)): the same for a user with no
Kubernetes account. **T127** ([page 13](13-triggers.md#tests)): declaring a repository.

**T128** (e2e, the test playing the web UI's server and the browser): a browser's login gives the user's token; the same
code again, or without its verifier, is refused; an account that isn't a user is told which one it is, an admin adds
it, only with its own number, and it logs in; neither the client secret, a code nor a verifier is in the API's log.

**T120** (e2e, the same way in): Alice starts an agent, each step an event, then `done`; asking again resumes, and
the same name for another repository is `name_taken`; she extends and checks it; `exec` passes input, output, error
and the exit code, in the clone, and a terminal's size and resize; a frame against the protocol closes the session
with 1002; Bob gets 404 for her agent's exec, extend, check and delete; her run's output, followed, from its first
line to its last; Bob can neither read nor stop it, she stops it; she deletes her agent, and its grant is gone when the
API answers.

**T142** (e2e, step 13a): Carol, who only reads `angband-spike-other` on the fake GitHub (`FAKE_GITHUB_ROLES`), is
refused a read-write agent there, with both accesses named; a repository of the same name under her own account is
refused as outside the installation; neither leaves an agent. The unit tests (`internal/api/access_test.go`, envtest)
add a read-only profile, an extension after losing write, GitHub down, and `api.repositories` off.

**T172** (e2e, organization requests): Bob, who owns `org-f` on the fake GitHub, can't start before Alice accepts him; then he makes the App and
installs it, and his agent works there. Carol can't use his approval, and a withdrawn one is over. The policy is tried directly, as angband-api:
no object created, no link, no other key, no second App. `TestApproval` and `TestOwnership` (`internal/api/approval_test.go`) add the hour that
passes, and GitHub's answers about the role.

**T148** (e2e, step 14e): Alice onboards `org-c` on the fake GitHub's manifest flow (the test is the browser): Bob is
refused at each call (`403`), `org-b`, made by hand, can't be onboarded again (`409`); GitHub's code is exchanged
once, the object accepted once installed, and her agent on `org-c/angband-spike` reads it and not `org-a`'s; as the
API, the store refuses a new version of `org-b`'s key, signing, reading or deleting `org-c`'s, and importing over an
existing key; the API won't change or delete `org-b`; removed, `up` on `org-c` is refused. The unit tests
(`internal/api/onboard_test.go`, envtest) add a forged state, another owner's, an access token as state, an App made
on another account, and an import that fails (no object left).

**T156** (e2e, step 16c): Alice lists the Anthropic organizations, links `org-b` to a ready one, not to a refused
one, and unlinks it; Bob can't; unlinked, her grant on `org-b` is refused, and so is `up --anthropic federated`
there, in words, before anything is made; linked again, the grant works. T154c: the admins can't create an
organization linked, nor change the link with anything else. The unit tests (`internal/api/anthropic_test.go`,
envtest) add an old catalog's own installation, an unknown or unchecked Anthropic organization, one gone (`missing`), and a
grant where Angband isn't installed.

**T143** (e2e, step 13b): Alice can't create a grant in her own namespace; `up` and `extend` through the API still
work, and the grant carries the API's and Alice's labels and the StatefulSet as its owner; as the API, a grant in the
shared namespace, with two repositories, with no scope, or with Bob's label in Alice's namespace is refused by the
policy. The unit tests (`internal/agent/grants_test.go`) check that a writer, when set, does every write.

**T121** (e2e, the real CLI): `angband login` prints a code, the person approves it on the fake GitHub, and the login
is saved, mode 600; with no kubeconfig at all, `status` and `runs` go through the API; `logout` forgets it, and a
command is then refused, pointing at `angband login`. A GitHub account that isn't a user gets no login saved.
**T116, T117 and T99**, the users' tests, run the CLI through the API too (Alice, Bob and Carol logged in), with `-n`
for the kubeconfig's checks; so do **T63, T65 and T80–T88** (phase 9 and the CLI's checks: Alice's agents, in her
namespace). The kubeconfig's way keeps its own tests: T80 (no Roles, nothing created), T94 (`cache`), T117c (the
shared namespace).

Unit and envtest: the tokens, the configuration, the vocabulary; impersonation against a real API server with RBAC;
extending, preferences, stopping a run, and the refusals of a start, as JSON and as a stream (`internal/api`). The
CLI against a fake API: login and logout, the saved file's mode, an untrusted certificate, status, a start's steps
and its refusal, exec's input, output and exit code, an expired login, `-n` and `--api` choosing the way, no login and no kubectl flag refused
(`cmd/angband`); the vocabulary's round trip (`internal/apiclient`).
