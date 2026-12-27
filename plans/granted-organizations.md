# The organizations a user works in: granted by an admin

**Status: accepted (2026-12-26); done 2026-12-27, live on OrbStack** (steps A to E; #355, #359, #362, #364). Follows the dropdown of organizations (#347), and replaces the plan to filter by each
user's access on GitHub (#353). Amends decision 33 of [phase-8-api-and-web.md](phase-8-api-and-web.md).

## Goal

**An Angband admin says which GitHub organizations each user works in.** Then, to start an agent or add a repository:

1. the user chooses among **their** organizations;
2. the repository's field offers those Angband's App reaches there, **private ones too**, and still takes any name typed;
3. once a repository is chosen, their access is checked, and the form says so there, rather than after *Start* or *Up*.

**The grant is a permission, not a filter.** Decision 33 said that access on GitHub is enough. It now takes both:

| | Access on GitHub | None |
|---|---|---|
| **Granted the organization** | yes | refused, as today |
| **Not granted** | **refused, by Angband alone: GitHub isn't asked** | refused |

Not in scope: changing anything on GitHub (nobody is added to an organization there); a grant for one repository.

## The grant

**On the `User`, `spec.organizations`:** the logins, lower-cased, beside `federated` (the organization's Claude access), which an admin
also gives per organization. Only an admin sets it, through angband-api; the chart never renders it, so ArgoCD leaves it.

| Where it counts | What happens without it |
|---|---|
| Starting or extending an agent (angband-api) | refused: "an admin hasn't granted you `<organization>`" |
| Declaring or changing a repository (angband-api) | the same |
| A run started by a label (angband-controller) | none, and the issue says why, as for an access that is missing today |

## Decisions

| # | Question | Decided or proposed |
|---|----------|---------------------|
| 1 | A user without the grant, with access on GitHub | **Refused** (decided 2026-12-26) |
| 2 | Private repositories in the list | **Listed** (decided 2026-12-26): the admin vouches for the user. The cost: a granted user may read the name of a private repository they can't open on GitHub, such as another team's |
| 3 | Admins | They need it too, and may give it to themselves, as for `federated` |
| 4 | New users | None, until an admin gives some: *Users* asks for them once a request is accepted (not while it's pending, as for `federated`) |
| 5 | Users of today | **None either, so they are granted before the check goes live:** the grant and its pages come first (step B), the check after (step C) |
| 6 | Taken back | It counts at the next start or extension; an agent that runs keeps its grant until it ends, as when access is lost on GitHub. Taking an organization back takes its `federated` too, which stops a running agent's use of the organization's Claude access within seconds, as today; `federated` can't be given without it |
| 7 | An organization that is removed from Angband | The entry stays and gives nothing. Added again, it counts again |
| 8 | The shared namespace | Unchanged: no `User` there, the admins' own (break-glass) |

## The form

| Operation of angband-api | Answer |
|---|---|
| `GET /v1/owners` | the organizations that are ready **and granted to the caller** |
| `GET /v1/owners/{owner}/repositories` (new) | the names of the repositories the App reaches there, without the archived ones (`GET /installation/repositories`); refused without the grant |
| `GET /v1/owners/{owner}/repositories/{repo}/access` (new) | for `use=agent` with a `profile`, or `use=declaration`: the repository as GitHub spells it, or the refusal a start or a declaration would give |

- **The check is the code that decides at a start** (`onGitHub`, and the permission the profile's secrets need), so the two
  can't disagree. The start still makes it: a page can't be trusted to.
- **It's made** when a name is picked, or the field is left; again if the organization or the agent's profile changes. Not
  at each key. *Start* and *Save* aren't blocked by it.
- **The field** is an `<input>` with a `<datalist>`: the browser's own list with free typing. If the list can't be read, the
  name is typed, and the form says why.
- **No organization granted:** "No organization is granted to you: ask an admin."

## Steps

Each is its own pull request, in this order.

- **A, check on GitHub how access is read: done 2026-12-26.** One call for everyone's access to a repository isn't whole, and
  doesn't say so ([learnings.md](../docs/learnings.md), 103). Asked about one account on one repository, GitHub is right.
- **B, the grant, which decides nothing yet.** The field and its CRD, the chart's admission policy for what an admin may change on a
  `User`, `api/openapi.yaml`, angband-api,
  `angband users organizations <handle> <organization> grant|revoke`, the *Users* page, and `scripts/objects.sh`, which must
  keep what only an admin decided.
  - **Tests:** only an admin, also with `kubectl`; not `federated` without it, and both gone together; ArgoCD's render leaves it; the backup.
  - **Docs:** [14-users.md](../docs/guide/14-users.md), [16-web.md](../docs/guide/16-web.md), and in
    [installation.md](../docs/installation.md) the step to grant today's users.
- **C, the check.** angband-api and angband-controller, and `GET /v1/owners`. **Before it goes live: every user has their
  organizations** (step B's page).
  - **Tests:** the table of the goal, for a start, an extension, a declaration and a label; taken back while an agent runs.
    On kind: Bob, with access on GitHub, refused until granted. The other tests' users are granted in `setup.sh`.
- **D, the repositories' list and the check of one,** in angband-api. The list leaves out what no agent can work on (a name
  that starts with a dot, such as `.github`); the check for a declaration also says when the repository is declared already.
  - **Tests:** several pages, archived ones, an organization not granted or not ready; each permission and use; the check
    and the start agree; GitHub not answering.
- **E, the form,** in the web UI: `RepositoryField`, the Tapir client, the fake angband-api, which now has the grants too and one rule for
  the list, the check, a start and a declaration. The browser asks angband-web by query (`/api/owners/repositories?owner=…`,
  `/api/owners/access?repository=…`): what someone types isn't a path.
  - **Tests:** those of the server, with a user who isn't an admin; both forms in a browser.

No new service, store or connection.

## Rejected

- **The grant as a filter only:** a name typed, or the CLI, would go around it.
- **Lists filtered by the user's access on GitHub:** a call for each user and repository, so a cache, a limit on the
  repositories and a time to wait.
- **The collaborators' list,** one call for each repository, whoever asks: not whole with `metadata: read` (step A).
- **Membership of the organization on GitHub:** it needs *Members: read*, which each organization's owner would have to
  approve, and leaves out outside collaborators.
