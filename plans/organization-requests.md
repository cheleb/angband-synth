# Plan: a GitHub admin asks to onboard their organization

**Status: done (2027-01-01).** Steps A (#468), B (#470) and C (#473), then live on OrbStack ([part AR](../docs/installation.md)). Completes decision 11 of [several-organizations.md](several-organizations.md), where an owner of the organization could finish the onboarding an admin started.

Goal: someone who manages a GitHub organization (the *GHAdmin*) asks for it in Angband, an Angband admin accepts, and the GHAdmin finishes alone.

## How it goes
1. The GHAdmin signs in to Angband, as an active user.
2. They ask for an organization, with an optional message, and GitHub asks them to let Angband read their organizations. Refused if they aren't an owner, or if it's already onboarded or already asked for.
3. An Angband admin sees the request, marked "owner, checked on GitHub" or "not verified", and accepts or refuses it with a reason.
4. The GHAdmin finds "Finish onboarding `<org>`" on their home page, with a count in the menu.
5. They create the App on GitHub, install it, and see `checking`, then `ready`.

## Decisions
- **The role is checked at the request, as an owner.** A second GitHub consent (`read:org`), for this request only: login still asks for nothing. angband-api reads their role in that organization, then drops the token.
- **If the organization blocks third-party apps,** GitHub can't answer: the request goes through as "not verified", and the admin decides. People who are only App managers are refused; an owner has to ask.
- **GitHub proves it again at step 5:** only someone who manages the organization's Apps can create one there, and angband-api already checks which account the App landed on.
- **No link is sent or stored.** Clicking *Create the App* signs a fresh one-hour state, as today.
- **The request is a database row** (migration V005), like requests to join. It gives no right.
- **The approval is a `GitHubInstallation`, written as the admin,** with the GHAdmin's id in a new `onboarder` field and no App yet. It reserves the organization's name.
- **Accepting also grants the GHAdmin that organization,** so they can work there afterwards. No Claude or Gemini access: that stays a separate grant.
- **An approval lasts 1 hour** until the App is created. After that, the admin accepts again. The admin can withdraw it with the existing *Remove*.
- **The admins' direct onboarding stays,** for organizations they manage themselves.

## Security: the sensitive part
- angband-api gets the right to update a `GitHubInstallation` as itself, never to create or delete one.
- An admission policy limits that to filling in an empty App, key name and installation ID, once each. Owner, onboarder and links can't change.
- angband-api checks that the caller is the `onboarder` and that the approval hasn't expired. The policy can't check those two.
- The key is imported before the object is updated. The import only accepts a new name, so two tabs can't both win.

## Steps, one pull request each
- **A. The object, readers first:** `clientId` and `signer` become optional, `onboarder` is added, and angband-authz reports `AwaitingApp`. Nothing writes it yet.
- **B. The API, chart and CLI:** the owner check, accept, list my onboardings, start and finish as the onboarder, the policy, and `angband organizations accept <org> <handle>`.
- **C. The web UI:** the request form, the admin's list with accept and refuse, the home page task and count, and the GHAdmin's own onboarding page. The stand-in API follows.
- **D. Live on OrbStack:** recorded as a new part of `docs/installation.md`, with the guides and learnings. It needs a second GitHub account that owns a test organization.
- Each step that changes the architecture also updates `wiremap/`, then runs `wiremap check`.

## Tests
- End to end: ask, accept, create, install, `ready`, then an agent starts for the GHAdmin.
- Refused: a request from someone who isn't an owner, another user finishing, an expired or withdrawn approval, an App made on another account, an organization already known.
- The policy, tried directly as angband-api: creating an object, changing its owner, replacing an App already set.

## Not in this plan
- Email, and asking to join and to onboard in one form.
