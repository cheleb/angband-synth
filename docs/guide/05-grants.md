# 5. Grants: the AgentGrant CRD

**What each agent may do is one Kubernetes object,** an `AgentGrant` (`angband.io/v1alpha1`) in the agents' namespace, named after the agent. The definition is `spike/secret-injection/manifests/05-agentgrant-crd.yaml`.

```yaml
apiVersion: angband.io/v1alpha1
kind: AgentGrant
metadata:
  name: angband-spike            # = the agent: pods labelled angband.io/agent=angband-spike, same namespace
  namespace: angband-agents
  ownerReferences: [{apiVersion: apps/v1, kind: StatefulSet, name: agent-angband-spike, uid: …}]
spec:
  secrets: [GITHUB_APP_RW, ANTHROPIC_FEDERATED]       # names from the catalog
  hosts: [github.com, api.github.com, api.anthropic.com]
  expiresAt: "2026-12-01T18:00:00Z"                   # optional
  scopes:                                             # optional: github-app secrets only
    GITHUB_APP_RW: {repositories: [angband-spike]}
status:
  conditions:
  - {type: Accepted, status: "True", reason: Valid, observedGeneration: 1, …}
```

## Design rules

- **The agent is the object's name.** Names are unique in a namespace, so two grants can never claim the same agent. The pod's label **plus its own namespace** locate the grant.
- **Catalog and grants are separate.** The catalog (egress namespace) says what a secret *is*: placeholder, hosts, headers, source, ceiling. A grant can only **reference** catalog secrets and **narrow** them. Whoever can create grants chooses *which* credentials an agent gets, never where a value comes from or where it may be sent.
- **One source of truth.** The catalog ConfigMap has no `runs:` section any more; a leftover one is rejected.
- **No grant, no network.** An agent without an accepted grant gets a 403 for every request, with or without a placeholder.

## Two-step validation

| Step | Who | Checks |
|------|-----|--------|
| **Shape** | the API server (OpenAPI schema + CEL rules) | the name is a DNS label of at most 63 characters; secret names are `UPPER_SNAKE`; hosts have no scheme, port or path; non-empty `hosts`; at most 32 entries per list; lists are sets; `expiresAt` is a real date-time; every scope names a granted secret |
| **Meaning** | angband-authz | every secret exists in the catalog; scopes only on `github-app` secrets, and within their ceiling |

All of these are stable features. `format: date-time` is enforced, and CEL rules can read `metadata.name` and compare fields (T59).

angband-authz writes the result to **`status.conditions[Accepted]`**:

| Status / reason | Meaning |
|-----------------|---------|
| `True` / `Valid` | the agent may work |
| `False` / `UnknownSecret` | a secret isn't in the catalog. The message names it (T60). |
| `False` / `ScopeNotAllowed` | a repository is outside the secret's ceiling, or the secret can't be scoped (T65) |
| `False` / `ScopeRequired` | a `github-app` secret without a scope, which the catalog doesn't mark `installation: true` (T144) |
| `False` / `NoAnthropicOrganization` | an `anthropic-wif` secret, for a repository whose organization has no Anthropic organization: its `GitHubInstallation` is unlinked, or linked to one that isn't accepted, or Angband has no accepted installation there ([page 4](04-credential-sources.md#more-anthropic-organizations), T155) |
| `False` / `NoRepository` | an `anthropic-wif` secret with no IDs of its own (step 17's catalog), in a grant naming no repository, such as the shared namespace's: no organization to take an Anthropic organization from ([page 4](04-credential-sources.md#more-anthropic-organizations), T157) |
| `False` / `OwnerRequired` | a `github-app` secret with no installation of its own (step 17's catalog), and a scope naming a repository without its owner: name it `owner/repo` ([page 4](04-credential-sources.md#github-app-installation-tokens)) |
| `False` / `FederatedNotGranted` | in a user's namespace, an `anthropic-wif` secret (the organization's access) and no admin's grant to that user on the organization the grant names (`angband.io/repo`), for agents, or for runs if the controller wrote it ([page 14](14-users.md#the-organizations-claude-access-by-grant), T150) |
| `False` / `UnknownInstallation` | a scope names `owner/repo` of an organization Angband has no accepted installation on: neither the catalog's `owner` nor an accepted `GitHubInstallation` ([page 4](04-credential-sources.md#github-app-installation-tokens), T145) |
| `False` / `NoCatalog` | no catalog loaded |

A refused grant **denies everything** for its agent. The deny log says `grant for agent X not accepted (Reason)`. The status is rewritten whenever the catalog changes, since acceptance depends on it.

**Implementation notes:**
- **No code generation is needed:** a dynamic informer, then a JSON round trip from `unstructured` into a Go struct.
- **Write the status only when it changes.** Your own write triggers the informer again, so writing unconditionally would loop. A unit test checks that an unchanged status isn't rewritten.

## Lifecycle

| Action | How | Measured |
|--------|-----|----------|
| Grant | create the object; wait for `Accepted=True` | — |
| Revoke | `kubectl delete agentgrant <agent>` | 403 after **0.1 s**, and 200 again 0.1–0.3 s after it's recreated (T61) |
| Expire | `spec.expiresAt`; extend it by patching | 403 `grant … expired` at the deadline; 200 again after extending (T62) |
| Clean up with the agent | an owner reference to the agent's workload | the grant disappears **0.1 s** after the StatefulSet (T63b) |

**Start an agent only once its grant is accepted:**
1. create the AgentGrant;
2. wait for `Accepted=True`;
3. create the workload;
4. set the workload as the grant's owner.

The agent's first request is then allowed, with 0 denies (T63). `angband up` does exactly this ([page 6](06-agents.md)).

## Per-agent scope

- **GitHub decides which repositories** (decision 33): the catalog lists none, angband-api asks GitHub whether the
  user may reach the repository before it writes the grant ([page 15](15-api.md)), and the App's installation is the
  limit of every token.
- A `github-app` secret may still have `repositories` in the catalog, as a **ceiling**: a grant's
  `scopes.<SECRET>.repositories` must then be a **subset**, or the grant is `ScopeNotAllowed`. Since step 17 a ceiling names
  `owner/repo`; a short name in it is the catalog's own installation's repository, on a catalog that has one.
- **A scope's repository is `owner/repo`**, that owner's installation ([page 4](04-credential-sources.md#github-app-installation-tokens)).
  Since step 17 the catalog has no installation of its own, so a short name is refused (`OwnerRequired`); `angband
  extend` rewrites one from before. On a catalog that still has one (step 14a, the rollback), a short name means it.
  Angband writes `owner/repo` itself (step 14b) for every owner a `GitHubInstallation` names
  ([onboarding one](../onboard-organization.md#another-organization), step 14d).
- **A grant's repository** (its annotation `angband.io/repo`, which Angband writes) is where its federated tokens'
  Anthropic organization comes from: its owner's link. A grant without one gets none (`NoRepository`).
- **A `github-app` secret must be scoped** (decision 33, step 13c): a grant that holds one without a scope is
  `ScopeRequired`, so no grant reaches the whole installation by default. The one exception is a secret the catalog
  marks **`installation: true`** (in its `source`): `GITHUB_APP_CHECK` only, with which angband-api lists the
  installation's repositories (`metadata: read`). Such a secret, unscoped, gets the whole installation.
- A profile holding a `GITHUB_APP_*` secret not in its `repoScoped` makes no grant: `up` says so, with the profile's
  name, and angband-api refuses to declare one.
- **Tokens are cached per scope.** Scopes are sorted first, so `[a, b]` and `[b, a]` share a token. Agents with the same scope share one token, and different scopes get different tokens (T65: two repo agents each read only their own repo; a third grant with the same scope reused a token).

## Who may manage grants

| Who | Rights |
|-----|--------|
| Agents | **none**: no ServiceAccount token in their pods, and the namespace's default ServiceAccount has no rights (T64) |
| angband-authz | `get`, `list`, `watch` on `agentgrants`; `update` on `agentgrants/status` only, **not** the spec (T64) |
| The control plane (later Orca or a CLI service) | the `agentgrant-admin` Role: create, update, patch, delete. Bound to nobody in the spike, where the tests and scripts run as the cluster admin. |

The CRD itself is cluster-scoped, so whoever administers the cluster installs it, like Istio.
