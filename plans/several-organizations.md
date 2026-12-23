# Several GitHub organizations in one Angband

**Status: proposed (2026-12-19), revised the same day** with four answers: an organization is only a GitHub
installation for now, tenants an option for later; one Anthropic organization for now, later each GitHub
organization linked to 0 or 1 Anthropic organization (0: no federation); **an Angband admin onboards an
organization**; profiles are shared. Asked for after step 13 (decision 33): today, a second organization means a
second Angband, and so a second cluster.

**Step 15** (added the same day): a person's Claude subscription is the default for agents and runs, and an admin
grants the organization's (`federated`) per user and per organization.

## Goal

One Angband works in the repositories of **several GitHub organizations**, each with its own App installation, and
**an Angband admin adds one from the web UI**, without a `.pem` file to handle or a catalog to edit. Users, profiles,
the web UI and the controller stay shared. Decision 33 holds unchanged: within each installation, **GitHub decides**
who may start an agent on which repository.

**Progressive and safe:** each pull request works alone, changes nothing for an Angband with one installation, and
can be rolled back without touching the others. A second organization is added first by hand (14d), and from the
web UI only after that (14e).

Not in scope now, but not made harder (below, *Later*): tenants, and Anthropic organizations per GitHub
organization. Not in scope at all: several Angbands on one cluster.

## What exists (checked 2026-12-19)

- **One Angband per cluster.** The chart's namespaces, ClusterRoles and admission policies have fixed names, and
  `User`, `Profile` and `Repository` are cluster-scoped. This plan doesn't change that: it puts the organizations in
  one Angband instead.
- **The catalog: one installation per secret, written four times.** Each `github-app` secret (`GITHUB_APP_RO`,
  `GITHUB_APP_RW`, `GITHUB_APP_TRIGGERS`, `GITHUB_APP_CHECK`) carries its own `clientId`, `installationId` and
  `signer` (or `privateKey`), all four the same (`internal/authz/github.go`, `GitHubAppConfig`). The catalog is
  parsed strictly: a field the running angband-authz doesn't know fails the whole catalog (learning 77). It is
  applied by hand, since it holds private IDs.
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
- **The store: one Transit key, `github-app-<env>`,** imported by `store.sh import-app-key` with the writer's token.
  angband-authz's policy signs with that exact key; angband-api has no access to Transit at all.
- **Objects that admins create through the API already exist:** `Profile` (step 12) and `Repository` (step 7), each
  with an admission policy holding what angband-api may write, and a status written by whoever checks it.
- **What doesn't depend on the organization:** users (a GitHub account, by number), their namespaces, profiles,
  the web UI, the API's sessions, and the triggers' check (`write` for the labeller, per repository).

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **The shape** | **One Angband, several installations,** one per organization. Not several Angbands: they'd need a cluster each, and users would have one account per organization. **An organization is only an installation** for now: no members, no admins of its own (tenants: *Later*). |
| 2 | **Where an installation is written** | **A cluster-scoped object, `GitHubInstallation`** (`angband.io/v1alpha1`), one per organization: its `owner` (the organization's login), the App's `clientId`, the `installationId`, and the Transit key that signs. Not in the catalog: an admin creates it through the API (14e), as profiles and repositories; a cluster admin can apply one by hand before that (14d). The catalog's `github-app` secrets keep saying what each asks for (`permissions`, `installation: true`) and apply to every installation. **The catalog's inline installation stays**, as the first one, and is never written by the API. |
| 3 | **Who checks an installation** | **angband-authz**, as it checks grants: it mints a token with the object's key and installation, reads the installation's account, and writes `status.conditions[Accepted]`: `True` only if the account's login is the object's `owner`. A token is never minted for a grant through an installation that isn't accepted. |
| 4 | **An App per organization, or one for all** | **An App per organization**, created for it (decision 11), so a key reaches one organization. One App installed on several is still possible by hand (the same `clientId` and key in several objects), not offered by the web UI. |
| 5 | **How a grant names the organization** | **Full names in scopes:** `scopes.GITHUB_APP_RW.repositories: [OrgB/api]`. The CRD allows one `/`. **A short name keeps meaning the first installation** (the catalog's inline one), forever: today's grants stay valid with no rewrite. |
| 6 | **Who decides which installation a token comes from** | **The grant's scope, never the request.** angband-authz doesn't read GitHub's URL paths to guess the owner (`/installation/repositories`, `/graphql` and `/search` have none). A token for `OrgB/api` comes only from `OrgB`'s installation, narrowed to `api`. |
| 7 | **Callers that span organizations** (angband-api, angband-controller) | **A placeholder per owner:** `ANGBAND_PH_<NAME>__<OWNER>`, the owner's login upper-cased with `-` as `_` (logins have no `_`, and are case-insensitive, so this is one-to-one). The plain placeholder means the scope's only owner, or the first installation for an unscoped `installation: true` secret; **with several owners, the plain placeholder is denied** (`ambiguous_installation`). An owner outside the grant's scope is denied. **Agents don't change:** a grant scoped to one repository has one owner, so their `GITHUB_TOKEN` keeps its plain placeholder. |
| 8 | **Which organizations are allowed** | **Those with an accepted installation.** A repository whose owner has none is refused at `up` and at declaring, with a message that says so. Within an installation, decision 33 decides (the App's installation, then the user's access on GitHub). |
| 9 | **The App keys in the store** | **One Transit key per installation:** `github-app-<env>` stays the first; the others are `github-app-<env>_<owner>` (the owner lower-cased). **The separator is `_`, which no environment name (`[a-z0-9-]`, checked by `store.sh setup` and, from 14a, by the chart's `secretStore.env`) nor GitHub owner (letters, digits, `-`) can hold**, so `github-app-<env>_*` can never reach another environment's key in a shared store: not sign with it, not create it before that environment is set up (decided 2026-12-20, in place of `-org-`, which needed a rule on names). angband-authz may **sign** with any of them; angband-api may **create** one (`import` on a name that doesn't exist yet) and nothing else: not sign, not `import_version` (replace), not read, not delete. So an API taken over can add an organization, never swap the key of one that exists. |
| 10 | **The controller across organizations** | **Still one grant**, its scope the watched repositories' full names, and the owner placeholders for its calls. An installation that fails (suspended, uninstalled) stops only its own repositories' calls; each `Repository`'s status says why. Today, one repository outside the scope stops them all: that stays true **within** an organization, not across. |
| 11 | **How an admin onboards an organization** | **GitHub's App manifest flow,** from the web UI's admin module. Angband describes the App (its name, the permissions of `onboard-organization.md` step 1, no webhook, *Only on this account*, a setup URL back to the web UI); the admin, or an owner of the organization they send the link to, confirms it on GitHub; GitHub returns a one-time code; **angband-api exchanges it for the App's ID and key, imports the key into Transit at once, and keeps neither**. Then the admin installs the App on the organization, and GitHub's setup redirect gives the installation's ID. Nobody downloads a `.pem`, and the App has exactly the permissions Angband asks for. |
| 12 | **Who may onboard** | **An Angband admin** (`api.admins`), and on GitHub an owner of the organization (or one of its *App managers*): GitHub asks that person, not Angband. Removing an organization is an admin's too: its `GitHubInstallation` deleted, its grants stop being accepted at once; its Transit key is deleted by hand (the API has no delete, decision 9). |
| 13 | **Profiles** | **Shared by every organization.** A profile names secrets and hosts, not an organization; the installation follows the repository. |
| 14 | **Anthropic, for now** | **One Anthropic organization** for every GitHub organization: `federated` stays Angband's, so an organization onboarded in 14e spends it too, until the admin's grants of step 15 exist. Nothing in step 14 ties a credential to an installation, so the link of *Later* (one Anthropic organization to many GitHub organizations, or none) can be added without changing what 14 builds. |
| 15 | **The order of the steps** | **Readers before writers, the hand before the web UI** (learnings 76 and 77). angband-authz understands owners and installations first; then the writers use full names; then angband-api and the controller pick the installation; then a second organization by hand; then the web UI's onboarding. |

## Steps

14. **Several organizations** (this plan's decisions). **Five pull requests**, in this order:

    - **14a, angband-authz understands installations and owners** (`internal/authz`, the CRDs). With no
      `GitHubInstallation`, nothing changes where it runs.
      - The `GitHubInstallation` CRD (decision 2), watched; its status written by angband-authz (decision 3). An
        object whose `owner` is the inline installation's, or another object's, isn't accepted (`Duplicate`).
      - The catalog's inline installation gains an optional `owner` (needed for full names to mean it; strict
        parser: the catalog gets it after the code is live).
      - Scopes and ceilings may hold `owner/repo`; the CRD's pattern allows one `/`. A short name is the first
        installation (decision 5). An owner with no accepted installation makes the grant not accepted
        (`UnknownInstallation`).
      - A token per (installation, repositories, permissions); its log line names the owner.
      - The owner placeholders (decision 7), and their denies: `ambiguous_installation`, an owner outside the scope.
      - The store's policy for angband-authz: sign with `github-app-<env>` and the `github-app-<env>_*` keys (decision 9).
      - The fake GitHub serves **two installations**, each with its own App and key, and a repository of the same
        short name in both.
      - **e2e, T145:** a `GitHubInstallation` for `org-b` is accepted, one whose installation belongs to another
        account isn't; a grant scoped to `org-b/angband-spike` reads `org-b`'s and not `org-a`'s repository of the
        same name, and the reverse; an owner placeholder outside the scope is denied; the plain placeholder, with
        two owners in the scope, is denied; a grant naming an owner with no installation isn't accepted; every test
        before T145 passes unchanged (one installation).
      - *Done 2026-12-21, but:*
        - **The object's name is its owner, lower-cased** (a CEL rule), and its owner never changes: two objects
          can't name one organization, so `Duplicate` is only an object naming the catalog's own owner.
        - **angband-authz checks an installation with `GET /app/installations/{id}`** as the App, not by minting a
          token: GitHub answers with the account, and a JWT the App's key didn't sign is refused (`Unauthorized`), an
          installation that isn't the App's is `NotFound`. Every installation is checked again every 10 minutes.
        - **A ceiling of short names is the first installation's**: another organization's repositories are outside
          it. (No catalog has one since 13d, but for `GITHUB_APP_RO` in e2e.)
        - **`store.sh import-app-key --owner`** (planned for 14d) came now: T145 needs org-b's key in Transit.
          `store.sh setup` gives angband-authz `sign` on `github-app-<env>_*` and the writer `import` there.
        - The chart refuses an environment name that isn't `^[a-z0-9-]+$` (decision 9).
        - **T145** a–g: also an installation deleted: its grants stop being accepted (`UnknownInstallation`).
    - **14b, the writers use full names** (`internal/agent`, `internal/api`, `internal/users`, the chart's
      policies). `up`, `extend` and the controller's reconciler write `owner/repo` in scopes **when an installation
      names that owner** (the inline one's `owner`, or an object's), short names otherwise: on today's catalog,
      nothing changes. The admission policies (`angband-api-grants`, the controller's runs) accept both forms;
      `angband-controller-repositories` holds full names. Grants written before keep working (decision 5) and expire.
      *Done 2026-12-21, as planned, but:*
        - **A full name also when no installation names the owner, if the catalog names its own**: a short name would
          then mean the catalog's organization's repository of that name. `up` and `extend` refuse it ("Angband isn't
          installed on `<owner>`"), and angband-users marks such a `Repository` `NotInstalled`, out of the
          controller's grant (one refused repository would stop them all). On a catalog with no `owner`, an owner no
          installation names keeps the short name, as before.
        - **Any `GitHubInstallation` names its owner, whatever its status**: a full name angband-authz doesn't accept
          is refused (`UnknownInstallation`), never sent to the wrong organization.
        - **The readers:** angband-api reads the catalog and lists the objects with its own identity, at every `up`
          and `extend` (either unread: `503`). angband-users reads the catalog uncached (`ANGBAND_CATALOG`), watches
          the objects, and reconciles every 10 minutes, so a catalog change reaches the controller's grant within 10
          minutes. **The controller's runs name their repository as the watched list does** (it reads
          `angband-controller-repositories`), so a run's grant and its admission policy always agree.
        - **`extend` rewrites a short name** to the full one, so an agent from before doesn't keep it for good.
        - The admission policies needed no change: none of them looked at a repository's form.
        - **An image and the chart out of step:** a new angband-users with an older controller would list full names
          its runs don't write, and their grants would be refused. Only once the catalog names its owner, which comes
          after 14c (*On OrbStack*), with every image pinned.
      - **e2e, T146:** with an `owner` in the e2e catalog, Alice's agent's grant holds `org-a/angband-spike`, the
        controller's grant and its runs' hold full names, and a grant with a short name from before still works.
    - **14c, angband-api and the controller ask the right installation** (`internal/api`, `internal/controller`).
      angband-api reads the accepted installations' owners; `onGitHub` and declaring use the owner's
      `GITHUB_APP_CHECK` placeholder. An owner with no installation: `409`, "Angband isn't installed on `<owner>`"
      (decision 8). The controller uses each repository's owner placeholder, and reports a failing installation on
      that owner's `Repository` objects only (decision 10). angband-api's grant stays unscoped
      (`installation: true`, every installation).
      *Done 2026-12-21, as planned, but:*
        - **angband-api picks the installation per owner:** an accepted `GitHubInstallation`'s own placeholder, else
          the plain one (the catalog's). An owner whose object isn't accepted, or none on a catalog that names its
          own, is `409` before GitHub is asked ("isn't accepted (`<reason>`)" or "isn't installed on"). The same
          check guards declaring.
        - **The controller uses an owner's placeholder for every owner its watched list names in full** (read at
          each poll), the catalog's included: a grant spanning two owners has no plain placeholder. A call that
          doesn't name its owner in its path (GraphQL, an account by number) says it.
        - **Decision 10's report is angband-users'**: a repository whose owner's `GitHubInstallation` isn't accepted
          is `NotInstalled` with angband-authz's reason, and left out of the controller's grant, so the others' grant
          stays accepted. A suspended installation (tokens refused, the object still `Valid`) fails only its own
          organization's polls, in the controller's log.
        - **A second organization needs the catalog's `owner` first** (page 4): written down, not enforced.
        - The fake GitHub: roles and admins by `owner/repo`, and a door that suspends an installation.
      - **e2e, T147:** Alice starts agents on `org-a/angband-spike` and `org-b/angband-spike`, each reaching only its
        own; Bob, with access on `org-a` only, is refused on `org-b`'s; a repository of an owner with no
        installation is refused with its message; a label on an issue in each organization starts a run; the
        `org-b` installation made unreachable (the fake refuses its tokens) leaves `org-a`'s repositories watched.
    - **14d, a second organization by hand.** `store.sh import-app-key --owner` (the `github-app-<env>_<owner>` key); a
      `GitHubInstallation` applied with `kubectl` (its IDs from `~/.config/angband-catalog/<context>/`, never in
      git). Docs: `onboard-organization.md` ("Another organization" becomes an App, a key and an object, not a
      second Angband), `onboard-new-repo.md`, guide pages 4, 5, 13 and 15, `learnings.md`.
      *Done 2026-12-21, as planned, but:*
        - **`scripts/render-installation.sh <env> <owner>`** prints the object from
          `~/.config/angband-catalog/<context>/github-app_<owner>.env` (its name, its key's name, its fields checked
          as the CRD would), so the step is one command and is tested (`test/chart`), not YAML copied from a page.
        - **The catalog's `owner` is a private setting** (`GH_APP_OWNER` in `github-app.env`, which `render-grants.sh`
          puts on every `github-app` secret), not a line in `deploy/catalog/grants.yaml`: the kind environments
          render that file too, against other Apps.
        - `store.sh import-app-key --owner` came with 14a. No image changes; wiremap unchanged (no new call: a
          `GitHubInstallation` is read and checked as in 14a).
    - **14e, an admin onboards an organization from the web UI** (decisions 11 and 12). angband-api: start
      (the manifest, with a one-time `state`), the manifest's callback (the code exchanged, the key imported into
      Transit, the `GitHubInstallation` created without its installation ID), the setup callback (the installation
      ID, checked by angband-authz's status), list, remove. Its store role gains `import` on new `github-app-<env>_*` keys only;
      an admission policy holds what it writes (an object it didn't create can't be changed; `owner`, `clientId`
      and the key's name never change). The web UI's admin module: *Organizations*, with each one's status.
      **Wiremap:** angband-api's calls to GitHub's manifest conversion and to the store's Transit (Update mode, then
      `wiremap check`).
      - **e2e, T148:** Alice (an admin) onboards `org-c` against the fake GitHub's manifest flow: the key lands in
        Transit, the object is accepted, an agent on `org-c`'s repository works; Bob (not an admin) gets `403`;
        a replayed code or `state` is refused; the API can't import a version of an existing key, nor sign.
      - *14e1 done 2026-12-21, but:*
        - **Two pull requests:** 14e1, angband-api, the store's rule, the admission policy, the fake GitHub's manifest
          flow, the CLI (`angband organizations`, add, remove) and T148; **14e2, the web UI's *Organizations* page**,
          later. The CLI plays the web UI's part meanwhile: a page on `127.0.0.1` posts the manifest, and GitHub's
          redirects come back to it.
        - **The store's rule is `transit/keys/+/import`, any new key, not `github-app-<env>_*`:** OpenBao can't hold
          a prefix to `import` and still refuse `import_version` (learning 90). `import` on a name that exists is
          refused by Transit itself, so the API still can't swap a key; the prefix is held where it signs: the
          admission policy fixes the object's key to `github-app-<env>_<name>`.
        - **The `state` is stateless:** the owner, the admin and an expiry, signed with the API's token key (prefix
          `angorg1.`, so an access token isn't one). A replay is refused because the object exists, or GitHub refuses
          the used code; nothing to clean up.
        - **The object first, then the key:** creating it claims the name (two admins at once: one gets `409`); if the
          import fails, the object is deleted. A key left by an earlier onboarding is a `409` naming
          `scripts/store.sh delete-app-key`, the operator's (root token) command, new here.
        - `api.organizations.enabled` (off by default, on in e2e); the App's homepage is the web UI's address.
        - **Wiremap:** no new edge. The conversion goes through angband-api's existing call to the egress gateway (to
          `api.github.com`), the import through its `write openbao`; one anchor moved.
      - *14e2 done 2026-12-22:* the web UI's *Organizations* page (*Admin*), listing each organization's state,
        onboarding one and removing one onboarded here.
        - **`onboard/<org>` is a page of its own,** served by the web UI as the terminal's is: it asks angband-api for
          the manifest, with `organizations/<org>` as both of GitHub's return addresses, and answers a form posting it
          to GitHub, no script. Its policy allows that form to go to GitHub's origin only; every other page keeps
          `form-action 'none'` (learning 94).
        - **GitHub's returns land on a page of the app,** which hands the code, then the installation's ID, to the
          web UI's `/api/organizations/<org>/…`: the session's cookie is `SameSite=Strict`, so the redirect from
          GitHub carries none, but the page's own calls do.
        - **e2e, T153:** Alice onboards `org-d` through the web UI against the fake GitHub, then removes it; Bob gets
          `403` at each step. Wiremap unchanged: angband-web already calls angband-api.

    **On OrbStack, by hand** (recorded in `docs/installation.md`), after 14a to 14c are live:
    1. The catalog gains `owner: AngbandSpikeOrg` on its inline installation (`GH_APP_OWNER`, from 14d); then 14b's
       writers use full names.
    2. After 14d: a second test organization, its App (*Only on this account*), installed on a repository whose
       short name also exists in `AngbandSpikeOrg` (`angband-spike`); its key imported with `--owner`, its
       `GitHubInstallation` applied. Checks: an agent on each `angband-spike`, each reaching only its own; a
       declared repository in each, a label in each starting a run.
    3. After 14e: a third organization onboarded from the web UI, then removed.

    **Rolling back:** a `GitHubInstallation` deleted (its grants stop being accepted: `UnknownInstallation`); the
    inline installation's `owner` out of the catalog (writers go back to short names). No code change.

    **Left as they are:** one Angband per cluster; the triggers' check (`write` for the labeller).

15. **Claude access: a person's subscription by default, the organization's by an admin's grant** (asked
    2026-12-19). Independent of 14: with one organization it already applies, so it can come before or after it.
    - **The default is always the user's own subscription** (`personal`, `CLAUDE_OAUTH`), for agents **and** runs. A
      run is its labeller's: in their namespace, on their subscription. This reverses today's defaults
      (`agents.credentials.anthropic.default: federated`, triggers' `runAs: federated`), and it settles decision 7 of
      `plans/claude-subscription.md` (unattended runs on a subscription): **its terms are to be confirmed before
      `allowPersonal` is turned on** (15d). `controller.allowPersonal` stays the operator's switch: off, a run needs the grant below.
    - **An admin may grant a user `federated` per organization, for agents, for runs, or both:** on the `User`
      (`spec.federated: {<owner>: {agents: true, runs: true}}`, the owner as GitHub spells it, ignoring case).
      Without it, `federated` is refused for that organization's repositories, and their runs use the labeller's
      subscription. An organization with no Anthropic organization (*Later*) can't be granted.
    - **No subscription and no grant:** refused, with what to do (`angband secrets set CLAUDE_OAUTH`, or ask an
      admin for `federated` on `<owner>`). A labeller who isn't a user: refused, as `runAs: labeller` does today.

    **Four pull requests**, so nobody is locked out:

    - **15a, the grant** (`api/v1alpha1`, `internal/api`, the web UI's admin module). *Done 2026-12-19, as planned,
      but:* `PUT /v1/users/{user}/federated/{owner}` with `{agents, runs}` (one left out is `false`, neither takes it
      back), and `federated` in `User` and `Me`; the owner is any GitHub login, lower-cased (no list of organizations
      before 14); not for a pending user; **an admin may grant themselves** (the admission policy now keeps only their
      state out of their reach), and neither the API nor an admin creates a user with it; `angband users federated
      <who> <org> agents|runs|both|none` too, for OrbStack by hand. Planned: `User.spec.federated`; the API
      sets and clears it (admins only, as approving), and shows it to the user; nothing reads it yet.
      - **e2e, T149:** Alice (an admin) grants Bob `federated` on `org-a` for agents only; Bob sees it; Bob can't
        grant himself; clearing it works.
    - **15b, the grant is required** (`internal/api`, `internal/controller`, `internal/authz`). *Done 2026-12-20, but:*
      the choice the values mark `byGrant: true` is the organization's (angband-api, the controller); for
      angband-authz, any `anthropic-wif` secret, in a user's namespace only (the shared one is the operator's until
      15d); a grant names its repository (annotation `angband.io/repo`, held to its scopes), and `extend` adds it to
      one from before; angband-authz watches the `User`s. **Runs as no one go with 15d**, not here: most trigger tests
      use them, and 15d changes the triggers' default anyway. The e2e users Alice and Bob get the grant at the start
      of the run; the subscription a run falls back to is unit-tested (the e2e values keep `allowPersonal` off). As
      planned: angband-api refuses
      `federated` at `up` and `extend` without the grant for the repository's owner; the controller picks the
      labeller's `federated` only with the grant for runs, else their subscription; angband-authz refuses a grant
      holding the federated secret whose user lacks it (`FederatedNotGranted`), checked on the grant's repository
      owner and on who wrote it (angband-api: agents; the controller: runs). Admins' `federated` runs as no one,
      and `labeller-or-federated`, go: a run is always a user's.
      - **e2e, T150:** Bob, granted for agents only, starts a federated agent and his labelled run is refused with
        what to do (planned: uses his subscription, which needs `allowPersonal`); Carol, with no grant, is refused
        `federated`; a grant written by hand with the federated secret for an ungranted user isn't accepted, and is
        once she's granted; Bob's grant taken back stops his running agent and `extend`.
    - **15c, the text that runs is the text the labeller vouched for** (`internal/controller`, the fake GitHub; asked
      2026-12-20). *Done 2026-12-20, but:* **the refusal of an issue edited after its label was there already**
      (phase 7d, `lastEditedAt` and `renamed` events, T110), and the fake GitHub already had both: what 15c added is
      what ran, said (the comment's last edit and hash, the Job's annotation), and T151 (an edit of the title by the
      issue's author, refused, then labelled again: the comment and the Job's hash). As planned: A run's command takes the issue's title and body (`{{.Task}}`, never its comments), and the label
      is the labeller's word for that text: it runs on their access, and after 15d on their subscription. But the
      controller polls, so the text can change between the label and the run, by the issue's author or any writer.
      Not asked: that the labeller be the issue's author (a maintainer labelling someone's report is the common case,
      and the label is already their confirmation), nor who updated the issue last (`updated_at` moves with every
      comment, label and reaction).
      - **Edited after the label: refused.** Before starting, the controller compares the label event's time with the
        body's last edit (GraphQL `lastEditedAt`) and the title's (the issue's `renamed` events). Anything later,
        whoever edited it, the labeller included: not started, the label removed, and a comment: "the issue was edited
        after the label was put on: read it again, and put the label on again". Edited before: as today.
      - **What ran, said:** the "Started" comment gives the time of the text's last edit and a short hash of the title
        and body as the run got them (SHA-256, 12 hex digits), so anyone can tell afterwards what the labeller
        vouched for. The run's Job carries the same hash (annotation `angband.io/task-sha256`).
      - **For every trigger** (`federated`, `labeller` and `labeller-or-federated` alike), with no setting to turn it
        off. A trigger option to wait for the labeller's confirmation when the issue isn't theirs (`confirm: others`,
        a comment `/angband run`) is left for later, if a repository labels in bulk without reading.
      - **The fake GitHub** gains `lastEditedAt` (GraphQL) and `renamed` events, and a way for a test to edit an
        issue as someone.
      - Docs: guide page 13 (*What a label means*), `learnings.md`.
      - **e2e, T151:** an issue edited after the label (its body by its author, then its title) is refused with that
        comment, and runs once labelled again; an issue edited before the label runs, and its "Started" comment
        gives the hash of its text.
    - **15d, the new defaults** (the chart, the values, the docs, the controller: the runs as no one go, from 15b).
      *Done 2026-12-20, but:* **`runAs` is kept and reinterpreted** (asked 2026-12-20: stored Repositories hold
      `federated`): every run is its labeller's, who must be a user, in their namespace; `labeller` (now the default,
      in the CRD, the chart and `internal/trigger`) uses their own choices; `federated` the organization's access,
      whatever they prefer, if granted for runs, else refused with what to do; `labeller-or-federated` is `labeller`.
      `controller.credentials` is gone (the chart refuses it). **The chart's `controller.allowPersonal` stays `false`**
      until the terms are confirmed; the e2e values turn it on (made-up subscriptions). The operator's shared
      namespace has no subscription: there, `--anthropic federated`. As planned: `agents.credentials.anthropic.default: personal`;
      triggers run as the labeller; `controller.allowPersonal: true` where the terms allow it. Docs: guide pages 6,
      12, 13 and 14, `learnings.md`.
      - **e2e, T152:** with no `--anthropic`, an agent and a run use their user's subscription; a user with no
        subscription is told what to do.
        *As done:* T152a (Alice's agent), T152b (in T118a: her labelled run), T152c (Carol, no subscription: `up`
        refused with `angband secrets set CLAUDE_OAUTH`); T150c's labelled run now uses Bob's subscription; T108–T115
        are labelled by Alice (a user).

    **On OrbStack, by hand** (recorded in `docs/installation.md`): after 15a, the grants given to today's users on
    `AngbandSpikeOrg` (agents and runs), so 15b changes nothing for them; after 15b, a user without a grant tried
    with `federated`; after 15c, an issue edited after its label, refused; 15d's `allowPersonal` only once the terms
    are confirmed. **Rolling back** 15d is the old defaults in the values; 15c and 15b, their pull requests reverted
    (the grants stay, unread).

## Safety, step by step

| After | With one installation (OrbStack today) | What could go wrong, and what stops it |
|-------|----------------------------------------|----------------------------------------|
| 14a | Nothing changes: no object, no `owner` | A token from the wrong organization: the owner comes from the scope only (decision 6); T145 checks the same short name in both. An object pointing at someone else's installation: not accepted (decision 3) |
| 14b | Nothing changes until the catalog names its `owner`; then scopes hold full names | An old grant with a short name: it keeps meaning the first installation (decision 5) |
| 14c | The API asks the same installation as before | An owner with no installation slipping through: refused at `up`, at declaring, and by angband-authz (`UnknownInstallation`) |
| 14d | The second organization is one object and one key | A key reaching the other organization: one key per installation, exact store policies (decision 9) |
| 14e | Nothing changes until an admin onboards | An API taken over: it may create new keys and objects, never replace a key, sign, or change an existing installation (decisions 9 and 12). A key in transit: held in memory for one request, never logged or stored but in Transit |

## Later, not designed yet

- **Tenants (an option).** An organization as a group of people, not only an installation: its members (from
  GitHub's organization membership, or a list), its own admins who manage its repositories and profiles, and users
  who see only their tenants' things in the web UI. Step 14 keeps the door open: a `GitHubInstallation` is the
  natural thing a tenant would own, and nothing in 14 assumes every user sees every organization's repositories
  other than through GitHub's own access.
- **Anthropic organizations, one to many with GitHub organizations** (planned as step 16, 2026-12-22:
  [anthropic-organizations.md](anthropic-organizations.md)). A GitHub organization has **0 or 1**
  Anthropic organization; an Anthropic organization serves **0 or more** GitHub organizations. Each Anthropic
  organization is a credential of its own (a `federated`-like catalog secret: its federation rule, its billing), and
  the link lives on the `GitHubInstallation` (which one, or none). **`federated` means the repository's
  organization's**: nobody chooses which. **0 means no federation** there: step 15's grant can't be given
  for that organization, and only subscriptions work. At the switch, the first installation is linked to today's
  `ANTHROPIC_FEDERATED`, so nothing changes; whether onboarding (14e) asks for the link is settled then.

## Open questions

- **The web UI:** filter repositories and agents by organization? Not needed to work; useful past a few.
- **Rate limits** are per installation: the controller's warning past half (page 13) should name the owner.
- ~~**Environment names:** decision 9 needs `-org-` to be impossible in one.~~ Settled 2026-12-20: the separator is `_`
  (decision 9), which no environment name can hold. 14a adds the chart's check of `secretStore.env`
  (`^[a-z0-9-]+$`, as `store.sh setup` has), so the two agree.
- **Store roles have the same overlap, already:** `angband-<env>` and `angband-<env>-api` (and `-authz`, `-users`…)
  mean an environment named `orbstack-api` would get orbstack's API role name, and its `setup` would overwrite it.
  Only the root token runs `setup`, so it's an operator's mistake, not an attack. The same separator
  (`angband-<env>_api`) would fix it, with a migration of every environment's roles: not in step 14.
