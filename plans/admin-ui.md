# Admin UI: an overview, and one page per organization

**Status: done 2026-12-30: steps A (#424), B (#426) and C (#429), live on OrbStack ([installation.md](../docs/installation.md), part AO).** Left to try there: onboarding an organization from its new page. After step 18, before OpenCode (step 19).

**Goal:** an admin sees at once what needs them, and sets up an organization on one page. Today there are six tabs, one per kind of object: linking an organization is on *Organizations*, granting it is on *Users*, and nothing says what waits.

**The tabs become:** Overview · People · Organizations · AI providers · Profiles

**Steps, each its own pull request**
1. **Plan:** this file, as `plans/admin-ui.md`.
2. **A, the tabs.** *People* is *Users*, with those who ask to join on top. *AI providers* puts Anthropic and Google on one page, with the add forms closed until asked for. The home page's *Admin* tiles follow.
3. **B, an organization's page,** at `/organizations/<org>`. The *Organizations* list becomes short: a name, a state and its links, one line each.
4. **C, the overview,** at `/admin`, where *Admin* in the header leads. It comes last, because its lines lead to the pages of A and B.

**An organization's page (B)**
```
metabookmarks   ready · onboarded here                  [Remove]
Claude   none: people's own subscriptions only          [Change]
Gemini   angband (ready)                                [Change]

Who works here                 organization's Claude and Gemini
  alice                        agents, runs     [Change] [Take back]
  bob                          own keys only    [Change] [Take back]
  [Let someone in]
```

**The overview (C)**
```
Needs you
  2 people ask to join                                 -> People
  worldofscala: refused, Anthropic refused …           -> its page
  Profile orca: changes saved, not applied             -> Profiles
All is well: 3 organizations, 2 AI providers, 4 profiles
```
- **Listed:** people waiting, organizations and providers that aren't ready, broken links, profiles saved or changed but not applied.
- **One source failing** shows as a line of its own. It never hides the others, and never counts as "all is well".

**Decisions**
- **Web client only:** the API, permissions and chart don't change. The pages combine lists that angband-api already gives.
- **Old addresses keep working:** `/users`, `/requests`, `/anthropic` and `/google` open the new pages. GitHub's return to `/organizations/<org>` during onboarding works as today, then shows the organization's page.
- **People keeps its grants too:** they answer "what may Bob do?", and the organization's page answers "who may work here?". Both use the same code.
- **Making a link still names who gains access** before the button appears.
- **The look stays:** same colours and cards, with smaller buttons in lists. *Take back* still asks first.

**Checks**
- Each step: `make web`, then every action tried in a browser on your hot-reload app, with the stand-in API. I'd add refused and waiting cases to it where they're missing.
- What needs an admin is worked out in shared code, with unit tests. The existing end-to-end tests must pass unchanged.
- On OrbStack: a short new part AO in `docs/installation.md`, for you to try. Guide pages 14 and 16 are updated along the way.

**Risks**
- **Onboarding through GitHub** can't be fully tried on the stand-in. Step B changes the page GitHub returns to, so OrbStack is its real test.
- **Long lists:** no search or paging. Fine for your numbers, to look at again with dozens of people.

**Not in this plan:** seeing or stopping other people's agents (step D, a permissions decision), the download cache, and OpenCode.
