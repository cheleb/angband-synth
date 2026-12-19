# Onboarding a new repository

What to do before an agent can work on a repository it has never seen. The organization itself, its GitHub App first:
[onboard-organization.md](onboard-organization.md). Agents reach GitHub with tokens of Angband's
GitHub App, minted by angband-authz. A token can reach a repository only if both of these allow it:

- **GitHub:** the App's installation includes the repository.
- **Angband:** the catalog's ceiling for the App's secrets (`GITHUB_APP_RO`, `GITHUB_APP_RW`) lists it. An agent's
  grant narrows the token to its own repository, which must be within that ceiling.

And the person starting the agent must have access to the repository on GitHub themselves, asked by angband-api at each
start and extension: `write` for a read-write profile, `read` for a read-only one (decision 33, step 13a; not asked
where `api.repositories` is off). Nothing to do for it here: it's GitHub's own collaborators and teams.

**The order matters:** GitHub first, the catalog after. With the catalog first, GitHub refuses tokens that name a
repository the installation can't reach.

## 1. Create the repository

Create it in the account the App is installed on (here, the `AngbandSpikeOrg` organization). It can be empty: an agent
can push its first commit (`angband up` clones it all the same).

## 2. Add it to the App's installation

1. Open the organization's installed Apps: **https://github.com/organizations/AngbandSpikeOrg/settings/installations**
   (or the organization's *Settings → GitHub Apps*, under *Third-party Access*).
2. Click **Configure** next to Angband's App.
3. Under **Repository access**:
   - **"All repositories":** nothing to do, the new one is already included.
   - **"Only select repositories":** open **Select repositories**, add the new repository, then **Save**.

No new permission is involved, so there's nothing to accept. To check, open the repository's *Settings → GitHub Apps*
(`https://github.com/AngbandSpikeOrg/<repo>/settings/installations`): it lists the App.

## 3. Add it to the catalog's ceiling

1. **In git (a PR):** in [`deploy/catalog/grants.yaml`](../deploy/catalog/grants.yaml), add the repository's name
   (without the owner) to `repositories` under **both** `GITHUB_APP_RO` and `GITHUB_APP_RW`:

   ```yaml
   repositories: [angband-spike, angband-spike-other, <repo>]   # ceiling: …
   ```

2. **On the cluster, once merged:** the catalog is applied by hand, since it holds private IDs (in
   `~/.config/angband-catalog/<kube context>/`):

   ```sh
   scripts/render-grants.sh orbstack | kubectl apply -f -
   ```

   angband-authz reloads it, with no restart.

Skip this step and the agent's grant isn't accepted: angband-authz says "repository `<repo>` is outside
`GITHUB_APP_RW`'s ceiling" and denies everything for that agent.

## 4. Start an agent and check

```sh
angband up AngbandSpikeOrg/<repo>                   # or --profile orca, for Orca's image
angband check <agent>                            # the image follows the contract
angband exec <agent> -- git ls-remote origin     # GitHub, with the App's token (runs in the clone)
angband logs <agent>                             # angband-authz's decisions: an allow, and the token minted
```

**If GitHub refuses**, find which step was skipped:

| Symptom | Missing |
|---|---|
| The agent's grant isn't accepted: "outside … ceiling" in angband-authz's log | step 3 (the catalog) |
| GitHub refuses the token for this repository (the error is in angband-authz's log) | step 2 (the installation) |
| `Resource not accessible by integration` on one call (a PR, say) | a permission, not the repository: the cheatsheet's "Give the GitHub App a new permission" |

## 5. Let its labels start runs (optional)

On the web UI, *Repositories*, then *Add a repository*, then *Up* ([page 16](guide/16-web.md#your-repositories)). Triggers have secrets of their own, so add
the repository to the ceiling of `GITHUB_APP_TRIGGERS` and `GITHUB_APP_CHECK` too, as in step 3.

## Moving repositories to another account

The App's installation belongs to one account, and it doesn't follow a repository that is transferred. The catalog
holds one installation ID for all its App secrets, so the repositories move together. Until the last step, agents and
triggers get no App token, or one that can't reach the moved repository.

1. Transfer every repository of the catalog's ceiling.
2. A private App can only be installed on its owner's account: transfer the App too (its settings, *Advanced →
   Transfer ownership*). Its client ID and key stay the same.
3. Install it on the new account, with those repositories selected.
4. Put the new installation ID (the number at the end of the installation's URL) in `GH_APP_INSTALLATION_ID`, in
   `~/.config/angband-catalog/<kube context>/github-app.env`, then apply the catalog as in step 3 above.
5. Change `controller.repositories` in `deploy/values/<env>.yaml`, and declare again, under their new names, those
   declared with `angband repositories`; remove the old ones.

GitHub redirects the old names, which can hide a step that was missed.

## For Orca

Nothing more on Angband's side. Orca's first run in the repository writes `.orca/settings.properties` (its test and
lint commands, among others) and commits it with that run's change. To choose those commands yourself, commit the
file first.
