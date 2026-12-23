# Anthropic organizations, linked to GitHub organizations

**Status: proposed (2026-12-22).** The *Later* item of [several-organizations.md](several-organizations.md), asked
for after step 14: a GitHub organization has **0 or 1** Anthropic organization, an Anthropic organization serves
**0 or more** GitHub organizations (decided 2026-12-19). **0 means no federation** there: only people's own
subscriptions work.

## Goal

The organization's Claude access (`federated`, step 15) is **the repository's organization's Anthropic
organization**: its federation rule, its workspace, its bill. Nobody chooses which: the repository decides, as it
decides the GitHub installation (step 14). An admin links each GitHub organization to one, or to none.

**Progressive and safe**, as step 14: each pull request works alone, changes nothing until a link is written, and
rolls back without the others. With one Anthropic organization (OrbStack today), nothing changes.

Not in scope: Anthropic API keys per organization (only federation, `anthropic-wif`); a person's subscription
(`personal`, unchanged); tenants.

## What exists (checked 2026-12-22)

- **One `anthropic-wif` secret,** `ANTHROPIC_FEDERATED`, in the catalog, with one federation rule, organization and
  workspace (`__WIF_RULE_ID__`… rendered from the environment's IDs). angband-authz exchanges a fresh
  ServiceAccount token of its own for a 10-minute Anthropic token ([guide 4](../docs/guide/04-credential-sources.md)).
  Anthropic never calls the cluster: the organization's federation rule trusts the cluster's issuer and keys,
  uploaded once.
- **`federated` is a credential choice** in the values (`agents.credentials.anthropic.choices.federated`,
  `byGrant: true`): it adds `ANTHROPIC_FEDERATED` and `ANTHROPIC_AUTH_TOKEN=ANGBAND_PH_ANTHROPIC_FEDERATED` to a
  grant. Step 15: only for a user an admin granted it on the repository's GitHub organization, for agents or runs;
  such a grant names its repository (annotation `angband.io/repo`), and angband-authz holds it to that.
- **GitHub organizations** are the catalog's inline installation plus `GitHubInstallation` objects (step 14), each
  checked by angband-authz. Today every one of them spends the same Anthropic organization when `federated`.
- **The fake upstream** knows one federation rule and one organization.

## Decisions

| # | Question | Decision |
|---|----------|----------|
| 1 | **Where an Anthropic organization is written** | **A cluster-scoped object, `AnthropicOrganization`** (`angband.io/v1alpha1`): `organizationId`, `workspaceId`, `federationRuleId`. IDs only: federation needs no secret, so there is nothing to put in the store. Its name is Angband's (`acme`), for the links. |
| 2 | **Where the link is** | **On the `GitHubInstallation`: `spec.anthropic: <name>`**, optional. Absent: **no federation** for that organization. One-to-many falls out: several installations may name the same one. |
| 3 | **The catalog's own** | **The catalog's `ANTHROPIC_FEDERATED` settings stay, as the catalog installation's Anthropic organization**, as step 14 kept the inline installation as the first one. Another installation that should share it links to an `AnthropicOrganization` with the same IDs (two descriptions of one organization: harmless, two token caches). |
| 4 | **Which settings a token is minted with** | **angband-authz picks them from the grant's repository:** its owner → the catalog's (if the catalog's owner) or that owner's `GitHubInstallation` → its `spec.anthropic` → that object's IDs. **The grant doesn't change:** same secret, same placeholder, same profiles and CLI. The token cache is already per settings. No link, or a link to an object that isn't accepted: the grant isn't accepted (`NoAnthropicOrganization`), saying which organization and what to do. |
| 5 | **Who checks an `AnthropicOrganization`** | **angband-authz**, when it changes: one exchange with its IDs (`Valid`; or `Refused` with Anthropic's answer: an unknown rule, an organization that doesn't trust this cluster). As it checks a `GitHubInstallation`. |
| 6 | **Who writes what** | **The object: an operator** (`kubectl`, or the chart's values), because it follows a setup in the Anthropic Console by that organization's admin (the federation rule trusting the cluster). **The link: an Angband admin**, through angband-api (CLI and the web UI's Organizations page), on any `GitHubInstallation`, onboarded through the API or by hand. An admin can only link to an organization that already trusts this cluster: linking can't reach an Anthropic organization that didn't agree. |
| 7 | **Onboarding (14e)** | **Not asked:** a new organization has no link, so no federation, until an admin links it. A change from today, where every organization spends the one Anthropic organization; it's what "0 means no federation" says. |
| 8 | **Step 15's grants** | Unchanged in meaning. angband-api **refuses a new grant** on a GitHub organization with no link ("link it to an Anthropic organization first"); one already there stays, inert, and works once linked. `up --anthropic federated` on such a repository is refused by angband-api first, in words, before angband-authz would. A labelled run falls back to the labeller's subscription, as without a grant. |
| 9 | **The cluster's keys** | Each Anthropic organization's federation rule holds the cluster's public keys. A rotation of the cluster's signing key means uploading them to **each** one: the runbook lists the linked organizations (`kubectl get anthropicorganizations`). |

## Steps

16. **Anthropic organizations, linked to GitHub organizations.** Readers before writers, the hand before the API.

    - **16a, the object, checked** (`api/v1alpha1`, `internal/authz`, the chart). `AnthropicOrganization` and its
      CRD; `GitHubInstallation.spec.anthropic`; angband-authz watches them and sets each object's status (decision
      5). Nothing reads a link yet. The fake upstream learns several organizations (rule and organization pairs),
      and says which one each token is from.
      - **e2e, T154:** an object with the fake's second organization's IDs is `Valid`; one with an unknown rule is
        `Refused`, with the fake's answer; the catalog's agents work as before.
      - *16a done 2026-12-22, as planned, but:* `workspaceId` is optional, as in the catalog, and `serviceAccountId`
        is there too; the object's name is a DNS label. The check takes the token endpoint and audience from the
        catalog's first `anthropic-wif` secret (`NoCatalog` without one), runs on the elected replica when an object
        changes, when the catalog does, and every 10 minutes; a `4xx` from Anthropic is `Refused`, anything else
        `Unreachable`. angband-api's admission policy holds `spec.anthropic` out of the admins' reach until 16c
        (neither at creation nor after); an operator writes it. `scripts/render-anthropic-organization.sh` prints an
        object from the private IDs (`wif_<name>.env`, or `--catalog`: `wif.env`). Wiremap unchanged: angband-authz
        already calls Anthropic's token endpoint.
    - **16b, tokens from the repository's organization** (`internal/authz`). Decision 4. **Before it goes live
      anywhere with a second GitHub organization,** that organization is linked by hand (`kubectl patch ghi`), or
      its federated agents stop at the next grant check: the order is objects, links, then 16b.
      - **e2e, T155:** Bob, granted `federated` on `org-b`, starts an agent on `org-b/angband-spike`: its tokens
        are the second Anthropic organization's (the fake says so); on `angband-e2e`, the catalog's. `org-b`
        unlinked: his grant isn't accepted (`NoAnthropicOrganization`); linked again, it is.
      - *16b done 2026-12-22, as planned, but:* T155 is Alice's, since Bob has no access to `org-b` in the fake
        GitHub; the fake's `count_tokens` names a federated token's organization. A grant naming no repository (the
        shared namespace's) spends the catalog's, and so does any owner when the catalog names no `owner` and Angband
        has no installation there (one organization, as before). A linked organization's tokens use the catalog
        secret's token endpoint and audience. An accepted `AnthropicOrganization` stays accepted when Anthropic
        can't be asked (learning 96). Wiremap unchanged.
    - **16c, the admin links one** (`internal/api`, `cmd/angband`, the web UI). `PUT
      /v1/organizations/{owner}/anthropic` with `{name}` or `null`; `anthropic` in `Organization` (the link, and
      the object's state); `GET /v1/anthropic-organizations` (the objects, for choosing). The admission policy lets
      angband-api change `spec.anthropic`, and only that, on any `GitHubInstallation`. Decision 8 in angband-api.
      `angband organizations anthropic <owner> <name>|none`; the Organizations page shows each link and changes
      it. **Wiremap:** probably nothing new (angband-api already writes `GitHubInstallation`s).
      - **e2e, T156:** Alice links `org-b` from the API, then unlinks it; Bob can't; a grant on an unlinked
        organization is refused; `up --anthropic federated` there is refused in words.
      - *16c done 2026-12-22, as planned, but:* the body is `{name?}`, `{}` for none (the web UI's contract check
        knows no `nullable`); `GET /v1/anthropic-organizations` gives names and states only, and the web UI's is
        `GET /api/organizations/anthropic`. `Organization.anthropic` is `configuration`, `none` or the linked one's
        state (`missing` when it's gone). A grant is refused where Angband isn't installed, too (T149 now grants on
        an `e2e-org` an operator links). `extend` reads the installations before its checks. Linking goes with
        `api.organizations.enabled`, as onboarding does. Wiremap unchanged.
    - **16d, the docs** (if not done along the way): guides 4, 12 and 14, `onboard-organization.md` (*Its
      Anthropic organization*), the key rotation runbook (decision 9).
      - *16d done 2026-12-22:* guides 4, 14, 15, 16 and `onboard-organization.md` were written with 16a–16c; guide 12
        says whose Anthropic organization `federated` spends. The runbook is in guide 9 (*The cluster's signing key
        rotated*), with a new `scripts/wif-rotate-jwks.sh`: with no argument, the cluster's key IDs and every issuer
        to upload them to (the catalog's, then each `AnthropicOrganization`, one with the catalog's IDs counted
        once); `--apply --catalog` or `--apply <name>` with that organization's admin token; `--keys` for the
        Console. The spike's script knew the catalog's issuer only (learning 97). Step 16 done.

    **On OrbStack, by hand** (recorded in `docs/installation.md`):
    1. After 16a: an `AnthropicOrganization` with today's IDs (the same as the catalog's), `Valid`.
    2. Before 16b: `worldofscala` linked to it (`kubectl patch ghi worldofscala …`), so its federated agents keep
       working. Check after 16b: an agent with `federated` on `WorldOfScala` gets a token, the same organization.
    3. After 16c: the link changed from the web UI, and `none`: `federated` there refused in words.
    4. With a second Anthropic organization (if one exists): its federation rule trusting OrbStack's issuer and
       keys, its object `Valid`, one GitHub organization linked to it, and the usage showing in its console.

    **Rolling back:** 16b's image back, and every organization spends the catalog's again (today's behaviour);
    links and objects stay, unread. 16c: the links written stay; change them by hand.

## Safety, step by step

| After | With one Anthropic organization | What could go wrong, and what stops it |
|-------|---------------------------------|----------------------------------------|
| 16a | Nothing changes: nothing reads a link | An object pointing at an organization that doesn't trust the cluster: `Refused`, used by nobody |
| 16b | The catalog's organization as before; another GitHub organization needs its link first | A token from the wrong Anthropic organization: settings come from the grant's repository only, and the grant is held to that repository (step 15). An unlinked organization: no token, said in the grant's status |
| 16c | Nothing changes until an admin links | An API taken over: it may point a GitHub organization at another Anthropic organization that already trusts this cluster, and nothing else (the admission policy); the federation rule is the boundary |

## Open questions

*Decisions 3 and 6 below: settled by step 17, [catalog-free-organizations.md](catalog-free-organizations.md).*

- **Decision 6, the objects through the API too?** IDs only, and the federation rule is the real boundary, so an
  admin could add one from the web UI as well. Proposed: by hand first (as 14d), the API later if wanted.
- **Decision 3, move the catalog's to an object?** Then every Anthropic organization is an object and the catalog's
  installation names one like the others. Cleaner, but it touches the catalog and its render scripts: later, if
  ever.
- **Usage per GitHub organization within one Anthropic organization:** Anthropic bills the organization or
  workspace; Angband's logs already name the agent and its repository. A workspace per GitHub organization
  (one object each, same organization, other workspace) would split it in Anthropic's console: worth saying in the
  docs, nothing to build.
