# Onboarding an organization: Angband's GitHub App

What to do so that Angband can work in a GitHub organization's repositories: clone them, push branches, open pull requests, and
start runs from labels on their issues. All of it goes through **one GitHub App**, owned by the organization and installed on it.

Once this is done, a repository is added in a few minutes: [onboard-new-repo.md](onboard-new-repo.md).

## Before you start

**One App per organization.** An App's installation belongs to one account, so each organization Angband works in
has its own App, key and installation. The first is the catalog's (steps 2 to 6); each other one is
[another organization](#another-organization): an App, a key and a cluster object, in the same Angband. Users,
profiles and the web UI are shared; a repository's organization picks the installation.

**Two GitHub apps, with close names.** This page is about the first one:

| | The **GitHub App** (this page) | The **OAuth app** ([page 16](guide/16-web.md#the-github-oauth-app-step-by-step)) |
|---|---|---|
| What it's for | the agents', the controller's and angband-api's access to repositories | saying who is logging in, to the CLI and the web UI |
| Reaches repositories | yes, those of its installation | no |
| Its secret | a private key, in the secret store's Transit engine | a client secret |

**Who does what:**

| Step | Who |
|---|---|
| Create the App, install it, generate its key | an **owner of the organization** on GitHub |
| Import the key, write the catalog | whoever installs Angband: the cluster and the secret store's writer token |

**An owner who isn't an Angband admin** can ask for their organization on the web UI, and create and install the App there once an admin accepts
([page 16](guide/16-web.md#an-organization-its-owner-asks-for)). The steps below are for doing it by hand.

**Ready beforehand:** the secret store, set up for the environment ([install guide, step 2](../install-guides/helm/2-secrets.md)),
with `secretStore.transit.enabled: true` in the values. Below, `<org>` is the organization's login and `<env>` the environment's name
(`deploy/values/<env>.yaml`).

## 1. What the App may do

Decide this first: an App never gives more than its own permissions, and each new one must later be accepted by the organization.

| Repository permission | Level | Needed by | For |
|---|---|---|---|
| **Contents** | Read and write | agents (`GITHUB_APP_RW`), runs | clone, push branches |
| **Pull requests** | Read and write | agents (`GITHUB_APP_RW`); the controller reads them | open PRs; the end-of-run comment lists the run's PRs |
| **Issues** | Read and write | the controller (`GITHUB_APP_TRIGGERS`) | read labelled issues, swap labels, comment |
| **Metadata** | Read | everything; GitHub adds it by itself | list the repositories; angband-api checks who is a repository's admin (`GITHUB_APP_CHECK`) |

**No organization or account permission,** and no event: Angband polls, it has no webhook.

**No *Workflows* permission, on purpose.** Without it, GitHub refuses any push from the App that creates or changes a
file under `.github/workflows/`. With it, an agent could write a workflow on its branch, and that workflow would run
on its own pull request: code the agent chose, on GitHub's runners, outside the egress gateway, with the repository's
Actions secrets. That would leave the grant behind.

So a task that touches CI ends without a pull request. Orca's log says `could not push the branch`, and the run still
reads *succeeded* on the issue. The branch was only in the run's workspace, so it's gone: a person writes the workflow
instead.

**Without triggers** (no `controller`, no *Repositories* page), *Issues* isn't needed. It can be added later
([new permission](cheatsheet.md), "Give the GitHub App a new permission").

## 2. Create the App

On GitHub, as an owner of the organization:

1. Open **`https://github.com/organizations/<org>/settings/apps/new`**. (Or: the organization's *Settings*, *Developer settings*,
   *GitHub Apps*, *New GitHub App*.) Created there, the App belongs to the organization, not to you: it outlives your account
   and other owners can manage it.
2. Fill in the form:

   | Field | Value |
   |---|---|
   | **GitHub App name** | for example `angband-<org>`. Its pull requests are signed `<app-name>[bot]` |
   | **Homepage URL** | any address, required but unused: the web UI's, say |
   | **Callback URL**, *Expire user authorization tokens*, *Request user authorization (OAuth) during installation*, *Enable Device Flow* | leave empty and unticked: nobody logs in through this App |
   | **Setup URL** | empty |
   | **Webhook: Active** | **untick it**. Otherwise the form asks for a webhook URL |
   | **Repository permissions** | those of step 1. Leave the rest at *No access* |
   | **Organization permissions**, **Account permissions** | *No access* |
   | **Subscribe to events** | none |
   | **Where can this GitHub App be installed?** | **Only on this account** |

3. **Create GitHub App.** Its page opens.
4. **Note its Client ID** (`Iv23…`), at the top. It's an identifier, not a secret; we keep it out of the public repository with the
   other account IDs.

## 3. Its private key

On the App's page, under *Private keys*: **Generate a private key**. The browser downloads `<app-name>.<date>.private-key.pem`.

```sh
chmod 600 ~/Downloads/<app-name>.*.private-key.pem
```

**Whoever holds this file can act as the App** in every repository of the installation, until the key is deleted on GitHub. It
goes into the store at step 5, then nowhere else.

## 4. Install it on the organization

1. On the App's page: **Install App**, then **Install** next to `<org>`.
2. **Repository access** is the organization's choice, and **it is the list:** Angband keeps none of its own (decision 33).
   - **Only select repositories:** those Angband may work on.
   - **All repositories:** every one, new ones included. Agents still reach only what their user may reach on GitHub,
     but the organization's Anthropic access (`federated`), the App's identity and triggers then apply everywhere.
3. **Install.** GitHub opens the installation's page:
   `https://github.com/organizations/<org>/settings/installations/<number>`.
4. **Note that number: it is the installation ID.** Found later in the organization's *Settings*, *GitHub Apps*, *Configure* next to the App.

**Check:** a chosen repository's *Settings*, *GitHub Apps*, lists the App.

## 5. The key into the store

```sh
scripts/store.sh import-app-key --env <env> ~/Downloads/<app-name>.*.private-key.pem
```

- The key is wrapped on your machine for the store only, and lands in its **Transit** engine as `github-app-<env>`. It can't be
  exported: the store signs the App's requests itself, and angband-authz never sees the key
  ([details](../deploy/secret-store/README.md#the-github-apps-key-in-transit)).
- **It prints the key's fingerprint.** Keep it for step 8.
- **Then delete the `.pem`**, once an agent has reached GitHub (step 8). There is no backup of a key that can't be exported: if the
  store is lost, generate another key on GitHub and import it. The App and its installation don't change.

## 6. The catalog, and the organization

Since step 17 ([plans/catalog-free-organizations.md](../plans/catalog-free-organizations.md)) the catalog says what a
token may do, and the organization is a cluster object, a `GitHubInstallation`, as every other one is
([page 4](guide/04-credential-sources.md#a-catalog-with-no-organization-of-its-own)).

**The catalog:** four secrets, for whichever organization's App, each asking for the least it needs. **No list of repositories:** the
installation (step 4) is the limit, and angband-api asks GitHub whether the person starting an agent may reach its
repository. Each agent's grant narrows the token to that one repository.

```yaml
GITHUB_APP_RO:            # agents that only read
  placeholder: ANGBAND_PH_GITHUB_APP_RO
  hosts: [github.com, api.github.com]
  surfaces: [authorization]
  source:
    type: github-app                         # no clientId, installationId, key or owner: the organizations'
    permissions: {contents: read}
GITHUB_APP_RW:            # agents and runs: push, open PRs
  # the same, with:
    permissions: {contents: write, pull_requests: write}
GITHUB_APP_TRIGGERS:      # angband-controller
  # the same, hosts: [api.github.com] only, with:
    permissions: {issues: write, pull_requests: read}
GITHUB_APP_CHECK:         # angband-api, for declaring a repository and checking access
  # the same, hosts: [api.github.com] only, with:
    permissions: {metadata: read}
    installation: true    # the only one a grant may hold unscoped: angband-api lists the installation
```

- **Every other App secret is scoped** in each grant, to one repository (decision 33): angband-authz refuses a grant
  that holds one unscoped (`ScopeRequired`). The profiles' `repoScoped` and the controller's grant do it.

- **A `repositories` list is still possible**, as a ceiling, names in full (`<org>/<repo>`): a grant's scope must then be within
  it. Don't give one to `GITHUB_APP_TRIGGERS` or `GITHUB_APP_CHECK`: a repository declared outside the controller's
  stops the controller for all of them ([page 13](guide/13-triggers.md)).
- **Without triggers,** leave those two out, with `controller.enabled` and `api.repositories.enabled` at `false`.

**Where the catalog goes**, as your installation does it:

| Installed with | The catalog is | Applied by |
|---|---|---|
| [the install guide](../install-guides/helm/README.md) | `catalog.secrets` in your private values (`values.example.yaml`) | `helm upgrade`, or ArgoCD |
| this repository's environments (OrbStack) | [`deploy/catalog/grants.yaml`](../deploy/catalog/grants.yaml), no private ID | hand: `scripts/render-grants.sh <env> \| kubectl apply -f -` |

angband-authz reloads the catalog by itself, with no restart.

**The organization,** a `GitHubInstallation` named after it, lower-cased, with the key of step 5:

```yaml
apiVersion: angband.io/v1alpha1
kind: GitHubInstallation
metadata: {name: <org-lower-cased>}
spec:
  owner: <org>                               # as GitHub spells it
  clientId: Iv23xxxxxxxxxxxxxxxx             # step 2
  installationId: "12345678"                 # step 4: a number, in quotes
  signer: {transit: {key: github-app-<env>}}
  anthropic: <name>                          # optional: its Anthropic organization (page 4)
```

In this repository's environments, its IDs are in `~/.config/angband-catalog/<kube context>/github-app.env` (mode 600,
never in git), and the script renders it:

```sh
# github-app.env: GH_APP_CLIENT_ID=Iv23…  GH_APP_INSTALLATION_ID=12345678  GH_APP_SIGNER=transit:github-app-<env>  GH_APP_OWNER=<org>
scripts/render-installation.sh --first [--anthropic <name>] <env> <org> | kubectl apply -f -
```

angband-authz checks it with GitHub within seconds: `kubectl get ghi <org-lower-cased>` says `Valid`, or why not
([another organization](#another-organization) has the reasons). A catalog with the installation in it (`clientId`,
`installationId`, `signer`, `owner` on each secret: before step 17) still works, for the rollback
(`scripts/render-grants.sh --with-ids <env>`).

## 7. The rest of the values

```yaml
agents:
  git: {name: angband-agent, email: angband-agent@users.noreply.github.com}   # the commits' author
controller:                    # triggers, optional
  enabled: true
api:
  repositories: {enabled: true}   # the web UI's Repositories page, and angband repositories
```

The commits' author is `agents.git`; the pull requests' is the App (`<app-name>[bot]`). Triggers need more than this:
[page 13, setting it up](guide/13-triggers.md#setting-it-up).

## 8. Check

```sh
angband users organizations <you> <org> grant             # each user's organizations are an admin's to grant, yours too
angband up <org>/<repo>                                  # a repository of step 4, where you have write
angband exec <agent> -- git ls-remote origin              # <agent>: the repository's name, lower-cased
angband exec <agent> -- gh api repos/<org>/<repo> --jq .full_name
kubectl -n angband-egress logs deploy/angband-authz | grep 'github app token minted' | tail -1
```

The last line shows:

- **`key`**: the fingerprint `import-app-key` printed. Another one means another key signs.
- **`permissions`** and **`repositories`**: what the token got. GitHub adds `metadata:read`.

**Triggers:** on the web UI, *Repositories*, *Add a repository*, *Up* ([page 16](guide/16-web.md#your-repositories)). *Up* asks
GitHub, with `GITHUB_APP_CHECK`, whether the App reaches it and whether you're its admin. Then a label on an issue starts a run,
and the controller comments on the issue.

Once it all works: delete the `.pem` (step 5).

## In the organization's settings

- **Who may declare a repository** for triggers: its **admins** on GitHub. Being an Angband admin isn't enough.
- **Who may start a run with a label:** people with **write** on the repository. GitHub lets *triage* add labels too; the
  controller refuses theirs.
- **Branch protection and rulesets:** agents push branches and open pull requests; they don't merge. Protecting the default branch
  doesn't get in their way, and shouldn't list the App among those allowed to bypass it.
- **Rate limit:** the installation has its own, at least 5,000 requests an hour, shared by everything Angband does there. The
  controller warns past half ([page 13](guide/13-triggers.md)).

## Later

| Change | How |
|---|---|
| Another repository | [onboard-new-repo.md](onboard-new-repo.md): the installation, nothing in Angband |
| Another permission | the [cheatsheet](cheatsheet.md), "Give the GitHub App a new permission": the App, then the installation accepts, then the catalog |
| A new key (rotation, a leak) | [the store's README](../deploy/secret-store/README.md#the-github-apps-key-in-transit), *Rotating the key* |
| Another organization | [below](#another-organization): an App, a key and a `GitHubInstallation` |
| Repositories moving to another account | [moving repositories](onboard-new-repo.md#moving-repositories-to-another-account) |
| Stop everything at once | the organization's *Settings*, *GitHub Apps*, *Configure*: **Suspend**. Every token is refused until *Unsuspend*; nothing to change in Angband |

**The order always matters: GitHub first, the catalog after.** A catalog that asks for more than the App has gets every
token of that secret refused.

## Another organization

Steps 2 to 4 again, in the other organization, then its key and **one cluster object**, a `GitHubInstallation`, in
place of a second catalog ([plans/several-organizations.md](../plans/several-organizations.md), step 14d). Its
repositories then work as the first organization's: GitHub's installation and each person's access decide. Below,
`<Other>` is its login, as GitHub spells it, and `<other>` the same lower-cased.

**On a catalog with an installation of its own** (before step 17), first its `owner`: the first organization's secrets
name their account, `owner: <org>` next to `clientId` (`GH_APP_OWNER=<org>` in `github-app.env`, then `scripts/render-grants.sh
--with-ids`). Without it, the first organization's repositories have no owner placeholder, and the controller, its
grant then spanning two installations, has no plain one to use ([page 4](guide/04-credential-sources.md#github-app-installation-tokens)).
Since step 17 there is nothing to do: the first organization is a `GitHubInstallation` too.

1. **The App, on the other organization** (steps 1 to 4 above, as one of its owners): created at
   `https://github.com/organizations/<Other>/settings/apps/new`, **Only on this account**, with the same permissions,
   installed on the repositories Angband may reach. Note its Client ID and its installation ID; download its key.
2. **Its key into the store**, as its own Transit key, `github-app-<env>_<other>`:

   ```sh
   scripts/store.sh import-app-key --env <env> --owner <Other> ~/Downloads/<app-name>.*.private-key.pem
   ```

   One key per organization: an App's key can't reach another organization's repositories. If the store was set up
   before step 14a, run `scripts/store.sh setup` again first, so angband-authz may sign with `github-app-<env>_*`.
3. **Its IDs**, in `~/.config/angband-catalog/<kube context>/github-app_<other>.env` (mode 600, never in git):

   ```sh
   GH_APP_CLIENT_ID=Iv23xxxxxxxxxxxxxxxx
   GH_APP_INSTALLATION_ID=87654321
   ```

4. **The object**, printed from those IDs and applied (a cluster admin's; or all of this through angband-api, below):

   ```sh
   scripts/render-installation.sh <env> <Other> | kubectl apply -f -
   kubectl get githubinstallations          # short: ghi
   ```

   It's named `<other>`, and says which App, which installation and which key. **The catalog's secrets apply to it**,
   each with its own permissions: nothing to add there. Without the script, the object is:

   ```yaml
   apiVersion: angband.io/v1alpha1
   kind: GitHubInstallation
   metadata: {name: <other>}
   spec:
     owner: <Other>
     clientId: Iv23xxxxxxxxxxxxxxxx
     installationId: "87654321"
     signer: {transit: {key: github-app-<env>_<other>}}
   ```

5. **angband-authz checks it** within a few seconds, as that App: `kubectl get ghi <other> -o
   jsonpath='{.status.conditions[0].reason}'` is `Valid`. Anything else, [page 4](guide/04-credential-sources.md#github-app-installation-tokens)
   says why (`Unauthorized`: the key isn't that App's; `WrongAccount`: the installation is another account's;
   `NotFound`: the App has no such installation). Until it's `Valid`, `up` on its repositories is refused (`409`,
   "isn't accepted") and its declared repositories are `NotInstalled`.
6. **Grant it to who works there**, yourself included: `angband users organizations <handle> <Other> grant`
   ([page 14](guide/14-users.md#the-organizations-a-user-works-in-by-grant)). Without it, nothing of theirs starts there.
7. **Check**, as in step 8, on one of its repositories: `angband up <Other>/<repo>`. Two organizations may each have a
   repository of the same name: an agent's name is the repository's, so the second needs `--name`.

**Users and the organization's Claude access:** an admin's grant of the organization's access (`federated`) is per
organization ([page 14](guide/14-users.md#the-organizations-claude-access-by-grant)): `angband users federated
<handle> <Other> both` for those who should have it there too. A person's own subscription needs nothing more.

**Removing it:** `kubectl delete ghi <other>`. Its agents' grants stop being accepted at once
(`UnknownInstallation`), its declared repositories become `NotInstalled`. Then, by hand, the key
(`github-app-<env>_<other>`, the store's root token: Angband never deletes one), the IDs file, and the App on GitHub.

## Through angband-api

With `api.organizations.enabled: true`, an Angband admin onboards an organization without a `.pem`, an IDs file or
`kubectl` ([plans/several-organizations.md](../plans/several-organizations.md), step 14e), from the web UI or the CLI. It's GitHub's [App manifest flow](https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest):
Angband describes the App, GitHub creates it, and the key goes from GitHub to angband-api to the store, never to a
person.

```sh
angband organizations add <Other>        # --app-name: the App's name on GitHub (default angband-<other>, 34 characters at most)
```

It prints a page on this machine to open (`http://127.0.0.1:<port>/`), **in a browser signed in to GitHub as an owner
of `<Other>`** (or one of its App managers), within the hour:

1. The page posts Angband's manifest to GitHub: the App's name, the permissions of step 1, no webhook, *Only on this
   account*. GitHub shows it; **Create GitHub App**.
2. GitHub sends the browser back with a one-time code. angband-api exchanges it for the App, **imports its key into
   Transit as `github-app-<env>_<other>`**, keeps no copy, and creates the `GitHubInstallation` `<other>` (no
   installation yet). The browser goes on to the App's installation page.
3. **Install** it on the repositories Angband may reach. GitHub sends the browser back with the installation's ID;
   angband-api writes it, angband-authz checks it (step 5 above), and the command prints `<other>: ready`.

**From the web UI** (14e2): *Admin*, **Organizations**, *Onboard an organization*: its login, the App's name if not
`angband-<other>`, then **Continue on GitHub**, in a browser signed in to GitHub as an owner of `<Other>`. The same
three steps, the web UI in place of the command's page: its `onboard/<Other>` page posts the manifest, GitHub sends
the browser back to `organizations/<Other>`, which hands the code to angband-api, then goes on to the installation,
and once installed shows `checking`, then `ready`. The page lists every organization with its state; an
`installing` one has its *Install its App on GitHub* link, and one onboarded here has **Remove** (asked first).
([page 16](guide/16-web.md#the-organizations-for-the-admins)).

**By its owner, not an admin:** `angband organizations accept <Other> <handle>` lets that Angband user do it, within the hour: they run
`angband organizations add <Other>` themselves, signed in to GitHub as an owner. They are granted the organization at the same time. Until the App is
made, `angband organizations remove <Other>` withdraws both ([page 15](guide/15-api.md#an-organizations-owner-onboards-it-themselves)).

`angband organizations` lists them all, each with its state: `ready`; `installing`, the App made but not installed
(the command was stopped before step 3: install it from the address the API gives, `installUrl` in `GET
/v1/organizations`, then `PUT /v1/organizations/<other>/installation` with its ID); `checking`; or `refused`, with
angband-authz's reason. **`angband
organizations remove <Other>`** deletes the object (its agents and runs lose GitHub at once). angband-api changes and
removes only what it created (label `angband.io/created-by: angband-api`): an object applied by hand (the first
organization's included), and an old catalog's own organization, stay a cluster admin's.

**Its Anthropic organization** (step 16c): a new organization has none, so no organization's Claude access
(`federated`) there, only people's own subscriptions. An admin links it to one that is ready, added by an admin (`angband organizations anthropic add`, step 17e) or an
operator:
`angband organizations anthropic <Other> <name>` (`angband organizations anthropic` lists them), or the web UI's
*Organizations*; `none` unlinks it ([guide 4](guide/04-credential-sources.md#more-anthropic-organizations)).

**Its Google Cloud project** (step 18e), for the organization's Gemini access: the same, with `angband organizations google <Other> <name>`.

**What it needs, once:**
- the store's policy for angband-api: `scripts/store.sh setup --env <env> --egress-namespace angband-egress` again
  (from 14e it may **create** a Transit key, `import` on a name that doesn't exist yet, and nothing else: not a new
  version of one, not sign, not read, not delete; so an API taken over can add an organization, never swap the key of
  one that exists);
- `api.organizations.enabled: true` in the environment's values (it needs `secretStore.transit.enabled`); the App's
  homepage is the web UI's address, or the API's.

**Removing it all:** `angband organizations remove <Other>`, then the key, with the store's root token:
`scripts/store.sh delete-app-key --env <env> --owner <Other>` (it refuses while the object is there), then the App on
GitHub (its *Advanced* settings). A key left behind blocks a new onboarding of the same organization (`409`: the
message gives the command).

## When it doesn't work

angband-authz's log has GitHub's answer: `kubectl -n angband-egress logs deploy/angband-authz | grep '"deny"'`, its `detail`.

| What you see | Why |
|---|---|
| `UnknownInstallation` for every grant on the organization | its `GitHubInstallation` is missing, or not `Valid` (`kubectl get ghi`, step 6) |
| `OwnerRequired`, the grant not accepted | a scope names a short repository name: since step 17 it's `<org>/<repo>` (`angband extend` rewrites an older grant) |
| `credential unavailable` for every GitHub secret, and the catalog still says `__GH_APP_…__` | a catalog rendered `--with-ids` without `github-app.env` (the rollback, step 6) |
| `Integration not found`, or `A JSON web token could not be decoded` | the client ID isn't this App's, or the key isn't its key (compare the fingerprints, step 8) |
| GitHub refuses the App's JWT for its time (`exp`, `iat`) | the cluster's clock is off: the JWT is backdated 60 s, no more |
| `404` when a token is minted | the installation ID isn't this App's installation, or it was uninstalled |
| GitHub refuses the token for one repository | the repository isn't in the installation (step 4) |
| `repository … is outside GITHUB_APP_RW's ceiling`, the grant not accepted | the catalog gives that secret a `repositories` list without it (step 6) |
| `… reaches the repositories its grant names: scope it`, the grant not accepted (`ScopeRequired`) | a grant holds an App secret unscoped: only `GITHUB_APP_CHECK`, `installation: true`, may |
| `angband up`: `you have … access to … on GitHub` | the person's own access to the repository, on GitHub |
| `Resource not accessible by integration` on one call | a permission is missing: the App's, its acceptance by the organization, or the catalog's |
| `Angband's GitHub App has no access to …` | the repository isn't in the installation (step 4) |
| The controller's grant isn't accepted (`GrantNotAccepted`) | a repository outside `GITHUB_APP_TRIGGERS`'s ceiling, if it has one: it stops them all |
| `Angband isn't installed on <owner>` (`409`), or a `Repository` `NotInstalled` | no accepted installation names that organization: its `GitHubInstallation` (`kubectl get ghi`), or the catalog's `owner` |
| `agent … already exists, for …: choose another name with --name` | two organizations each have a repository of that name |
| `organizations add`: `GitHub created the App on X, not Y` | the browser's GitHub account chose another account on GitHub's page: the App is on X now, delete it there |
| `organizations add`: `the secret store has a key named github-app-<env>_<other> already` (`409`) | an earlier onboarding's: *Delete its App's key* on the web UI's `organizations/<other>` page, or `scripts/store.sh delete-app-key`, then again |
| `organizations add`: `GitHub refused the code` | it was used, or the hour passed: start again (and delete the App GitHub made, if any) |
| `onboarding organizations isn't on here` (`501`) | `api.organizations: {enabled: true}` in the values (nested: a dotted key is refused) |
| `organizations add`: `only an Angband admin manages organizations` (`403`) | not in `api.admins` |
| `organizations add`: `angband-api failed: see its logs`, `permission denied` there | the store's policy predates 14e: `store.sh setup` again |
