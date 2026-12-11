# 15. The API: GitHub login, and every call as the user

Until phase 8, every client of Angband was the CLI with a kubeconfig. **angband-api** puts the CLI's logic in the
cluster behind an HTTP API, described by [`api/openapi.yaml`](../../api/openapi.yaml), so a client needs no Kubernetes
at all: a person logs in with GitHub and gets a token. Plan:
[`plans/phase-8-api-and-web.md`](../../plans/phase-8-api-and-web.md). Step 2 serves what reads: who I am, profiles,
credentials, agents, runs and an agent's decisions (live, as server-sent events). Starting and stopping come in step 3.

The question behind it: **how does a service act for many people without becoming a second authorization model?** It
doesn't decide; it asks Kubernetes, as them.

## The path of a call

```
client ──HTTPS──▶ ingress gateway ──HTTP──▶ angband-api ──as the user──▶ Kubernetes API server
 (CLI, web)       (angband-ingress)          (angband-api)
                                                  │
                                                  └──8444, by SNI──▶ egress gateway ──▶ github.com, api.github.com
```

| Piece | Where | What it does |
|-------|-------|--------------|
| **Ingress gateway** | `angband-ingress` | The one way in from outside. TLS for `api.host` (cert-manager, `angband-ca` by default), routes that name to angband-api and nothing else. Istio's own `Gateway` and `VirtualService` on an injected gateway Deployment, like the egress gateway: no Gateway API CRDs to install |
| **angband-api** | `angband-api` | Alone in its namespace, Pod Security `restricted`, outside the mesh. Its own rights: impersonating the users, and reading angband-authz's logs |
| **Egress gateway** | `angband-egress` | Passes the API's GitHub traffic through on 8444, by SNI, as it does angband-authz's token traffic. The API has no internet of its own |

## Logging in: GitHub's device flow, run by the API

1. The client asks the API for a login (`POST /v1/login/device`). The API asks GitHub for a device code with the
   OAuth app's client ID and hands back a **user code** and the login's handle.
2. The person opens `https://github.com/login/device`, signs in, types the code, and approves the app.
3. The client asks for the token (`POST /v1/login/device/token`): 202 while the person hasn't approved, then 200.
   The API gets GitHub's token, asks `api.github.com/user` **whose** it is, and throws it away.
4. The account's **number** (`id`, not the handle: a handle can be renamed, then taken) is looked up in `users[]`'s
   `githubId`. Not there: 403 `not_a_user`, no token. There: an Angband token, 12 hours by default.

The API keeps no state between the calls: the login's handle is GitHub's device code. Its tokens are signed with an
Ed25519 key (`ang1.<payload>.<signature>`); the key is a cert-manager certificate's, kept across renewals, so only a
new key logs everyone out.

**Every call checks the list again.** A user removed from `users[]` is refused at their next call (401), whatever
their token says: the API re-reads its configuration every 10 seconds. No revocation list is needed.

## Acting as the user: impersonation

The API calls Kubernetes with the user's own identity (`Impersonate-User`), so **RBAC, the admission policies and the
per-user namespaces stay the boundary**: Bob asking the API for Alice's agent gets what Kubernetes gives Bob, nothing
(404). Its ClusterRole may impersonate **only the users' subjects, by name**, rendered from `users[]`:

| `kube` in `users[]` | Impersonated as | Its rule |
|---------------------|-----------------|----------|
| `{user: alice@example.com}` | user `alice@example.com` | `users` `impersonate`, by name |
| `{group: team-bob}` | user `angband-api:<id>` in group `team-bob` | `users` and `groups` `impersonate`, by name |
| `{user: "system:serviceaccount:<ns>:<name>"}` | that ServiceAccount | a Role in `<ns>`: `serviceaccounts` `impersonate`, by name (Kubernetes checks a ServiceAccount's impersonation on the ServiceAccount) |

An empty `resourceNames` would mean anyone: the chart never renders one, and `test/chart` checks it.

The one thing the API reads as itself is angband-authz's logs, an agent's decisions: it first looks the agent up **as
the user**, and answers only for the user's namespace.

## Setting it up

1. **A GitHub OAuth app** (GitHub: Settings, Developer settings, OAuth Apps, New OAuth App). Homepage: anything.
   Callback URL: `https://<api.host>/v1/login/` (GitHub requires one; the device flow doesn't use it, the web UI's
   login will). Tick **Enable Device Flow**. No client secret is needed. Its **client ID** is not a secret.
2. **Each user's `githubId`:** `gh api users/<handle> --jq .id`. The chart refuses the API without one for every user.
3. The values:

   ```yaml
   users:
   - {id: …, github: alice, githubId: 1234567, kube: {user: alice@example.com}}
   api:
     enabled: true
     host: angband.example.com        # what clients reach; the ingress certificate's name
     github: {clientId: Ov23li…}
   ```

   `github.com` and `api.github.com` must be in `providers` (they are by default): the egress gateway passes them
   through.
4. **Reaching it.** The ingress gateway's Service is a LoadBalancer (`api.ingress.serviceType`): point `api.host` at
   its address. Its certificate comes from `api.ingress.issuer` (default `pki.issuer`, Angband's private CA): clients
   must trust that CA, or use a public issuer.

## Trying it

```sh
API=https://angband.example.com/v1
curl -s $API/info
curl -s -X POST $API/login/device                                     # {"loginId":…,"userCode":"WDJB-MJHT",…}
# approve WDJB-MJHT on https://github.com/login/device, then:
curl -s -X POST $API/login/device/token -d '{"loginId":"…"}' -H 'Content-Type: application/json'
curl -s $API/agents -H "Authorization: Bearer $TOKEN"
curl -sN "$API/agents/orca/decisions?follow=true" -H "Authorization: Bearer $TOKEN"   # live
```

## Tested

**T119** (e2e, kind, the fake GitHub's device flow, through the ingress gateway): a user logs in; no token, a forged
one or a client too old is refused; Alice sees her agent, run and decisions; Bob, through the API, sees none of
them (404 on each); a GitHub account not in the list gets no token; a user removed from the list is refused at the
next call, and let back in when restored. Unit and envtest: the tokens, the configuration, the vocabulary, and
impersonation against a real API server with RBAC (`internal/api`).
