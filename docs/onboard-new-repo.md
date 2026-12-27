# Onboarding a new repository

What to do before an agent can work on a repository it has never seen. The organization itself, its GitHub App first:
[onboard-organization.md](onboard-organization.md). Agents reach GitHub with tokens of Angband's
GitHub App, minted by angband-authz. **GitHub decides** (decision 33); there is no list to keep in Angband:

- **The App's installation** includes the repository: its tokens reach nothing else.
- **The person starting the agent** has access to the repository on GitHub themselves, asked by angband-api at each
  start and extension: `write` for a read-write profile, `read` for a read-only one (not asked where
  `api.repositories` is off). It's GitHub's own collaborators and teams.

An agent's grant then narrows the App's token to that one repository.

## 1. Create the repository

Create it in an organization Angband is installed on (here, `AngbandSpikeOrg`). It can be empty: an agent can push
its first commit (`angband up` clones it all the same). Another organization's repository goes in that
organization's App's installation, the same way, once the organization is onboarded
([another organization](onboard-organization.md#another-organization)); a name both have is told apart by its owner.

## 2. Add it to the App's installation

1. Open the organization's installed Apps: **https://github.com/organizations/AngbandSpikeOrg/settings/installations**
   (or the organization's *Settings → GitHub Apps*, under *Third-party Access*).
2. Click **Configure** next to Angband's App.
3. Under **Repository access**:
   - **"All repositories":** nothing to do, the new one is already included.
   - **"Only select repositories":** open **Select repositories**, add the new repository, then **Save**.

No new permission is involved, so there's nothing to accept. To check, open the repository's *Settings → GitHub Apps*
(`https://github.com/AngbandSpikeOrg/<repo>/settings/installations`): it lists the App.

Until 13d (2026-12-19), the catalog listed the repositories too, and a third step added it there. A catalog secret
may still have `repositories`, as a ceiling: then the repository must be in it too.

## 3. Start an agent and check

```sh
angband up AngbandSpikeOrg/<repo>                   # or --profile orca, for Orca's image
angband check <agent>                            # the image follows the contract
angband exec <agent> -- git ls-remote origin     # GitHub, with the App's token (runs in the clone)
angband logs <agent>                             # angband-authz's decisions: an allow, and the token minted
```

**If GitHub refuses**, find which step was skipped:

| Symptom | Missing |
|---|---|
| `angband up` says "an admin hasn't granted you …" | the organization, granted to you by an Angband admin ([page 14](guide/14-users.md#the-organizations-a-user-works-in-by-grant)) |
| `angband up` is refused, naming the repository and your access on GitHub | your own access: a collaborator or a team on GitHub |
| `angband up` says "Angband's GitHub App has no access to …" | step 2 (the installation) |
| `angband up` says "Angband isn't installed on …" | the organization isn't onboarded, or its `GitHubInstallation` isn't accepted ([another organization](onboard-organization.md#another-organization)) |
| The agent's grant isn't accepted: "outside … ceiling" in angband-authz's log | the catalog has a ceiling for that secret, without this repository |
| `Resource not accessible by integration` on one call (a PR, say) | a permission, not the repository: the cheatsheet's "Give the GitHub App a new permission" |

## 4. Let its labels start runs (optional)

On the web UI, *Repositories*, then *Add a repository*, then *Up* ([page 16](guide/16-web.md#your-repositories)). Only
an admin of the repository on GitHub may declare it.

## Moving repositories to another account

The App's installation belongs to one account, and it doesn't follow a repository that is transferred. The catalog
holds one installation ID for all its App secrets, so the repositories move together. Until the last step, agents and
triggers get no App token, or one that can't reach the moved repository.

1. Transfer every repository Angband works on.
2. A private App can only be installed on its owner's account: transfer the App too (its settings, *Advanced →
   Transfer ownership*). Its client ID and key stay the same.
3. Install it on the new account, with those repositories selected.
4. Put the new installation ID (the number at the end of the installation's URL) in the organization's
   `GitHubInstallation`: `kubectl patch ghi <owner> --type merge -p '{"spec":{"installationId":"<id>"}}'` (and in its
   file in `~/.config/angband-catalog/<kube context>/`, `github-app.env` for the first). An account of another name is
   another `GitHubInstallation` ([onboard-organization.md](onboard-organization.md#another-organization)). On a catalog
   with an installation of its own (before step 17): `GH_APP_INSTALLATION_ID` in `github-app.env`, then
   `scripts/render-grants.sh --with-ids <env> | kubectl apply -f -`.
5. Change `controller.repositories` in `deploy/values/<env>.yaml`, and declare again, under their new names, those
   declared with `angband repositories`; remove the old ones.

GitHub redirects the old names, which can hide a step that was missed.

**Or keep both accounts:** onboard the new one as [another organization](onboard-organization.md#another-organization)
(its own App and installation), and move repositories one at a time; each one's agents and `Repository` follow its
new full name.

## For Orca

Nothing more on Angband's side. Orca's first run in the repository writes `.orca/settings.properties` (its test and
lint commands, among others) and commits it with that run's change. To choose those commands yourself, commit the
file first.
