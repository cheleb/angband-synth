# Choosing among the repositories one can use

**Status: proposed (2026-12-26); decisions 1 to 3 agreed.** Follows the dropdown of organizations (#347).

## Goal

**Starting an agent or adding a repository offers what the user has access to on GitHub:** the organizations where they can
use at least one repository, then those repositories, by name. Today both forms list every organization that is ready,
to everyone, and the repository's name is typed.

**It's a convenience, not a check.** What decides stays where it is: angband-api asks GitHub at each start, each extension
and each declaration (decision 33 of [phase-8-api-and-web.md](phase-8-api-and-web.md)). A list that is wrong or old
can't let anyone in; at worst, a name is missing and has to be typed.

Not in scope: the CLI; any change to who may do what; listing an organization's repositories to its Angband admins.

## Access, not membership

| | Filter on membership | Filter on access |
|---|---|---|
| An outside collaborator with write access | hidden, though they may start an agent | shown |
| A member with access to none of the App's repositories | shown, for nothing | hidden |
| GitHub permission | *Members: read*, which our Apps don't ask for: each organization's owner would have to approve it | *Metadata: read*, which they have |

## How

**One call for each repository, whoever asks.** `GET /repos/{owner}/{repo}/collaborators` gives everyone's access to it:
outside collaborators, members through a team or the organization's default, owners. So the answer is kept per
repository and serves every user, where today's check (`…/collaborators/{user}/permission`) is one call for each user
and repository. GitHub's documentation lists it under *Metadata: read* for an installation's token.

For each organization a start isn't refused for (`NotInstalled`), angband-api:

1. lists the installation's repositories (`GET /installation/repositories`, as `Installed` does), without the archived ones;
2. reads each one's collaborators, and keeps only account numbers and permissions;
3. answers with the caller's own, found by their GitHub number: a login can change hands.

**The answer:** `GET /v1/owners` grows, so an older web UI keeps working:

| Field | Meaning |
|-------|---------|
| `owners` | as today, but only those with a repository for the caller, or that are in `incomplete` |
| `repositories` (new) | `{owner, name, permission}`: `read`, `write` or `admin` |
| `incomplete` (new) | the owners whose list isn't whole: too many repositories, or GitHub didn't answer |
| `others` | as today |

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | Where the lists are kept | **In angband-api's memory, 5 minutes.** It has one replica; with several, each has its own, which costs calls and nothing else. A restart empties it |
| 2 | Many repositories | **Up to 100 for each organization** (one page of the list). Beyond, no collaborators are read: the organization is `incomplete`, shown to everyone, and the name is typed |
| 3 | Slow or failing GitHub | **At most 5 seconds for the whole answer,** 8 calls at a time for each organization. What isn't there yet is `incomplete`, and goes on being read for the next request. One organization that fails doesn't hide the others |
| 4 | Two requests at once | They share the same reading |
| 5 | A name that isn't in the list | **Can always be typed** (*Another one*, as `owner/name`): a repository or an access added a minute ago, or a public repository one only reads |
| 6 | Starting an agent | All the caller's repositories, those they only read marked *read only*. The page doesn't guess what a profile needs: the start says it |
| 7 | Adding a repository | Those they are an admin of, as declaring one requires |
| 8 | Who sees what | Only the caller's own. The organizations' names stop being readable by everyone, but for the `incomplete` ones. Nobody else's access is in an answer, nor in a log |

**The cost in calls:** 1 + the number of repositories, for each organization, at most every 5 minutes and only while
someone opens a form; more when a repository has over 100 collaborators. So 100 repositories are about 1,200 calls an
hour at worst, of the 5,000 at least GitHub gives an installation, which the controller's polling shares. If GitHub says the
limit is near, the organization is `incomplete` rather than read again.

## Steps

Each is its own pull request, in this order.

- **A, check it on GitHub** (no code to merge). The documentation also says that the caller "must have write, maintain, or admin
  privileges" for the collaborators' list, which may or may not concern an App. So, with a `GITHUB_APP_CHECK`-like token
  (`metadata: read` only), on a private and a public repository:
  - does the list answer at all?
  - are there a member through the organization's default permission, one through a team, an outside collaborator?
  - are its permissions those of `…/{user}/permission`?
  - for a public repository, are those who only read it as anyone does left out?

  **If it doesn't answer,** the fallback is today's call for each user and repository, kept per user, with a lower limit
  (30 repositories) and only `write` or more: GitHub says `read` for anyone on a public one. The answer above doesn't change.
  Recorded in [learnings.md](../docs/learnings.md).
- **B, angband-api.** `api/openapi.yaml`, the list and its cache, the fake GitHub's collaborators' list.
  - **Tests:** a user with some repositories, all, none; an outside collaborator; the limit; an organization that fails
    or is slow beside one that answers; two requests at once make one reading; the time it's kept; a renamed login.
    One on kind: Bob sees his repositories and not Alice's.
  - **Docs:** [15-api.md](../docs/guide/15-api.md), and the calls in [13-triggers.md](../docs/guide/13-triggers.md), where the
    controller's are.
- **C, the web UI.** The Tapir client, the fake angband-api, then `RepositoryField`: organization, repository, *Another one*.
  - Nothing to offer: "No repository of yours is ready here", and the name can still be typed.
  - With an older angband-api (no `repositories`), the name is typed, as today.
  - **Tests:** those of the server, with a user who isn't an admin; both forms in a browser.
  - **Docs:** [16-web.md](../docs/guide/16-web.md).

No new service, store or connection: angband-api already calls GitHub through the gateway, with this secret.

## Rejected

- **The user's own token** (`GET /user/installations`): each organization has its own App, and a user's token only knows
  the App they logged in with.
- **Asking when an organization is chosen,** rather than for all of them: the organizations couldn't be filtered.
- **Keeping the lists in the database or in objects:** a copy of GitHub's rights, to keep right and to protect, for what
  5 minutes in memory gives.
