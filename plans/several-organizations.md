# Several GitHub organizations in one Angband

**Status: proposed (2026-12-19).** Asked for after step 13 (decision 33): today, a second organization means a second
Angband, and so a second cluster.

## Goal

One Angband works in the repositories of **several GitHub organizations**, each with its own App installation. Users,
profiles, the web UI and the controller stay shared. Decision 33 holds unchanged: within each installation, **GitHub
decides** who may start an agent on which repository.

**Progressive and safe:** each pull request works alone, changes nothing for a catalog with one installation, and can
be rolled back without touching the others. The second organization arrives last, by hand, and leaves by removing
its catalog entry.

Not in scope: several Angbands on one cluster (below), and anything per organization other than GitHub access
(Anthropic credentials, admins, quotas: open questions).

## What exists (checked 2026-12-19)

- **One Angband per cluster.** The chart's namespaces, ClusterRoles and admission policies have fixed names, and
  `User`, `Profile` and `Repository` are cluster-scoped. This plan doesn't change that: it puts the organizations in
  one Angband instead.
- **The catalog: one installation per secret, written four times.** Each `github-app` secret (`GITHUB_APP_RO`,
  `GITHUB_APP_RW`, `GITHUB_APP_TRIGGERS`, `GITHUB_APP_CHECK`) carries its own `clientId`, `installationId` and
  `signer` (or `privateKey`), all four the same (`internal/authz/github.go`, `GitHubAppConfig`). The catalog is
  parsed strictly: a field the running angband-authz doesn't know fails the whole catalog (learning 77).
- **Scopes hold short names.** `scopes.<SECRET>.repositories` are names without the owner; the CRD's pattern
  (`^[A-Za-z0-9._-]+$`) forbids a `/`. That was safe with one installation: the short name could only mean its
  repository. With two, `OrgA/api` and `OrgB/api` would be the same scope.
- **angband-authz mints one token per (secret configuration, sorted repositories)**, at
  `POST /app/installations/{id}/access_tokens`, from the secret's own installation. A secret has **one placeholder**
  (`ANGBAND_PH_<NAME>`, matched by `ANGBAND_PH_[A-Z0-9_]+`), so a request can't say which installation it means.
- **angband-api's check** (`internal/api/access.go`, `onGitHub`) lists `/installation/repositories` with
  `GITHUB_APP_CHECK` (one installation, unscoped, `installation: true`), then reads the caller's permission on the
  repository GitHub returns. It already uses the full `owner/repo` (step 13a).
- **angband-controller has one grant** for all watched repositories: `GITHUB_APP_TRIGGERS` scoped to their short
  names (`internal/users/repositories.go`). The same list, in the ConfigMap `angband-controller-repositories`, holds
  its runs' grants (`deploy/charts/angband/templates/controller.yaml`). `Repository` objects are already named
  `<owner>.<repo>`.
- **The store: one Transit key, `github-app-<env>`.** angband-authz's policy signs with that exact key, and the
  writer's imports to it (`scripts/store.sh`).
- **What doesn't depend on the organization:** users (a GitHub account, by number), their namespaces, profiles,
  the web UI, the API's sessions, and the triggers' check (`write` for the labeller, per repository).

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **The shape** | **One Angband, several installations,** one per organization. Not several Angbands: they'd need a cluster each, and users would have one account per organization. |
| 2 | **Where the installations are written** | **Once, at the top of the catalog,** in a new list `github.installations`: each with its `owner` (the organization's login), `clientId`, `installationId`, and `signer` or `privateKey`. A `github-app` secret then says only what it asks for (`permissions`, `installation: true`), for every installation. **Today's inline form stays valid**, as the one installation, and gains an optional `owner`. |
| 3 | **An App per organization, or one for all** | **Either.** One App per organization (each its own client ID and key) is what `onboard-organization.md` recommends: a key reaches one organization. One App installed on several (set to *Any account*) is also an entry per installation, with the same client ID and key. The catalog doesn't care. |
| 4 | **How a grant names the organization** | **Full names in scopes:** `scopes.GITHUB_APP_RW.repositories: [OrgB/api]`. The CRD allows one `/`. **A short name keeps meaning the first installation** (the inline one, or the list's first), forever: today's grants stay valid with no rewrite. |
| 5 | **Who decides which installation a token comes from** | **The grant's scope, never the request.** angband-authz doesn't read GitHub's URL paths to guess the owner (`/installation/repositories`, `/graphql` and `/search` have none). A token for `OrgB/api` comes only from `OrgB`'s installation, narrowed to `api`. |
| 6 | **Callers that span organizations** (angband-api, angband-controller) | **A placeholder per owner:** `ANGBAND_PH_<NAME>__<OWNER>`, the owner's login upper-cased with `-` as `_` (logins have no `_`, and are case-insensitive, so this is one-to-one). The plain placeholder means the scope's only owner, or the first installation for an unscoped `installation: true` secret; **with several owners, the plain placeholder is denied** (`ambiguous_installation`). An owner outside the grant's scope is denied. **Agents don't change:** a grant scoped to one repository has one owner, so their `GITHUB_TOKEN` keeps its plain placeholder. |
| 7 | **Which organizations are allowed** | **The catalog's list.** A repository whose owner has no installation there is refused at `up` and at declaring, with a message that says so. Within an installation, decision 33 decides (the App's installation, then the user's access on GitHub). |
| 8 | **The App keys in the store** | **One Transit key per installation:** `github-app-<env>` stays the first; others are `github-app-<env>-<owner>` (lower-cased). **Policies name each key exactly, no glob**: `store.sh import-app-key --owner <owner>` imports, and `store.sh setup` writes angband-authz's policy from the keys present. A glob like `github-app-<env>-*` would also match another environment called `<env>-something`. |
| 9 | **The controller across organizations** | **Still one grant**, its scope the watched repositories' full names, and the owner placeholders for its calls. An installation that fails (suspended, uninstalled) stops only its own repositories' calls; each `Repository`'s status says why. Today, one repository outside the scope stops them all: that stays true **within** an organization, not across. |
| 10 | **The order of the steps** | **Readers before writers, the catalog last** (learnings 76 and 77). angband-authz understands owners first; then the writers use full names; then angband-api and the controller pick the installation; then the store and the docs, and the second organization by hand. |

## Steps

14. **Several organizations** (this plan's decisions). **Four pull requests**, in this order:

    - **14a, angband-authz understands owners** (`internal/authz`, the CRD). No catalog in the repository changes, so
      nothing changes where it runs.
      - The catalog's `github.installations` (decision 2), and the inline `owner`. A `github-app` secret with no
        inline installation uses the list's; with both, the catalog is refused (one or the other).
      - Scopes and ceilings may hold `owner/repo`; the CRD's pattern allows one `/`. A short name is the first
        installation (decision 4). An owner the catalog doesn't name makes the grant not accepted
        (`UnknownInstallation`).
      - A token per (installation, repositories, permissions); its log line names the owner.
      - The owner placeholders (decision 6), and their denies: `ambiguous_installation`, an owner outside the scope.
      - The fake GitHub serves **two installations**, each with its own key and client ID, and a repository of the
        same short name in both.
      - **e2e, T145:** a grant scoped to `org-b/angband-spike` reads `org-b`'s and not `org-a`'s repository of the
        same name, and the reverse; an owner placeholder outside the scope is denied; the plain placeholder, with two
        owners in the scope, is denied; a grant naming an owner the catalog doesn't have isn't accepted; every test
        before T145 passes unchanged (one installation).
    - **14b, the writers use full names** (`internal/agent`, `internal/api`, `internal/users`, the chart's
      policies). `up`, `extend` and the controller's reconciler write `owner/repo` in scopes **when the catalog
      names that owner**, short names otherwise: on a catalog still without `owner`, nothing changes. The admission
      policies (`angband-api-grants`, the controller's runs) accept both forms; `angband-controller-repositories`
      holds full names. Grants written before keep working (decision 4) and expire.
      - **e2e, T146:** with an `owner` in the e2e catalog, Alice's agent's grant holds `org-a/angband-spike`, the
        controller's grant and its runs' hold full names, and a grant with a short name from before still works.
    - **14c, angband-api and the controller ask the right installation** (`internal/api`, `internal/controller`).
      angband-api reads the owners from the catalog, as it already reads `permissions`; `onGitHub` and declaring use
      the owner's `GITHUB_APP_CHECK` placeholder. An owner with no installation: `409`, "Angband isn't installed on
      `<owner>`" (decision 7). The controller uses each repository's owner placeholder, and reports a failing
      installation on that owner's `Repository` objects only (decision 9). angband-api's grant scope stays
      unscoped (`installation: true`, every installation).
      - **e2e, T147:** Alice starts agents on `org-a/angband-spike` and `org-b/angband-spike`, each reaching only its
        own; Bob, with access on `org-a` only, is refused on `org-b`'s; a repository of an owner the catalog doesn't
        list is refused with its message; a label on an issue in each organization starts a run; the `org-b`
        installation made unreachable (the fake refuses its tokens) leaves `org-a`'s repositories watched.
    - **14d, the store, the docs, and a second organization by hand.** `store.sh import-app-key --owner`, `setup`
      writing the exact keys (decision 8); `render-grants.sh` reading one `github-app.env` per installation
      (`github-app-<owner>.env` beside today's). Docs: `onboard-organization.md` ("Another organization" becomes an
      App, a key and a catalog entry, not a second Angband), `onboard-new-repo.md` (the owner's installation),
      guide pages 4, 5, 13 and 15, the install guide's values example, `learnings.md`. **Wiremap:** probably nothing
      (the same calls, through the same gateway): checked with Update mode, then `wiremap check`.

    **On OrbStack, by hand** (recorded in `docs/installation.md`), after 14a to 14c are live:
    1. The catalog gains `owner: AngbandSpikeOrg` on its inline installation; then 14b's writers use full names.
    2. A second test organization, its App (*Only on this account*), installed on a repository whose short name
       also exists in `AngbandSpikeOrg` (`angband-spike`); its key imported with `--owner`; `store.sh setup` again.
    3. The catalog gains that installation, applied with `render-grants.sh`.
    4. Checks: an agent on each `angband-spike`, each reaching only its own; a declared repository in each, a label
       in each starting a run.

    **Rolling back:** the second installation out of the catalog (its grants stop being accepted:
    `UnknownInstallation`); the first one's `owner` out (writers go back to short names). No code change.

    **Left as they are:** one Angband per cluster; the Anthropic credentials, admins and quotas, shared by every
    organization (open questions); the triggers' check (`write` for the labeller).

## Safety, step by step

| After | With one installation (OrbStack today) | What could go wrong, and what stops it |
|-------|----------------------------------------|----------------------------------------|
| 14a | Nothing changes: no catalog has `owner` or a list | A token from the wrong organization: the owner comes from the scope only (decision 5); T145 checks the same short name in both |
| 14b | Nothing changes until the catalog names its `owner`; then scopes hold full names | An old grant with a short name: it keeps meaning the first installation (decision 4) |
| 14c | The API asks the same installation as before | An owner with no installation slipping through: refused at `up`, at declaring, and by angband-authz (`UnknownInstallation`) |
| 14d, by hand | The second organization is one catalog entry | A key reaching the other organization: one key per installation, exact store policies (decision 8) |

## Open questions

- **Anthropic credentials per organization?** `federated` is Angband's, shared by every organization's agents and
  triggers. Separate billing would need a credential per organization, chosen like the GitHub installation.
- **Admins per organization?** Angband's admins are global. An organization's owner on GitHub already decides who may
  declare its repositories (decision 23).
- **The web UI:** filter repositories and agents by organization? Not needed to work; useful past a few.
- **Rate limits** are per installation: the controller's warning past half (page 13) should name the owner.
