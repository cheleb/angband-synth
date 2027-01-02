# 16. The web UI: signing in, and asking to join

**angband-web** is Angband in a browser: pages, and the server they call. Today it signs people in with GitHub, lets
someone who isn't a user **ask to join**, gives admins the page that answers them, lets users **start and
stop their agents**, shows what those and **their runs** do, and lets them **onboard a repository**. Its code is in [`web/`](../../web/README.md).

The question behind it: **how do you put a web application in front of Angband without making it something worth
breaking into?** It holds no right of its own. What it does for someone, it asks angband-api, with their token.

## Where things are

```
browser ──HTTPS──▶ ingress gateway ──HTTP──▶ angband-web ──their token──▶ angband-api ──as the user──▶ Kubernetes
 (a cookie,        (angband-ingress,          (angband-web)
  no token)         web.host)                      │
                                                   └──5432──▶ angband-web-db (who asked to join, the repositories people prepared)
```

| Piece | What it has | What it doesn't |
|-------|-------------|-----------------|
| **The browser** | a session cookie that scripts can't read | an Angband token: it never leaves the server |
| **angband-web** | people's tokens, in memory, as long as their sessions; its database | a Kubernetes token or role, the internet, the store |
| **angband-web-db** (PostgreSQL) | the registrations, the organizations asked for, and the repositories and profiles that wait to be applied | anything that decides who may do what |

All of it runs in the namespace `angband-web`, with Pod Security `restricted`. The NetworkPolicies let the ingress gateway into
the server, the server to angband-api and to its database, and nothing else.

**Who breaks into the server** gets the tokens of those signed in at that moment, so what they can do, and no more. **Who
breaks into the database** can make up a registration; an admin still has to approve it, and angband-api asks GitHub
whether the account's number and name go together (T129e). They can change what someone prepared for a repository, too: nothing runs
until that person puts it up, with their own rights and no more (T136b). Look at what the page shows before pressing *Up* or *Apply*.

## Joining

1. Someone logs in with GitHub and says why they want in. That is a line in the database: **no `User` yet**, nothing in the
   cluster.
2. An admin (`api.admins`) sees them under *Admin*, *People*, on top, and approves, or refuses with a reason.
3. Approving goes through angband-api **as that admin**: Kubernetes decides whether they may. The `User` is made,
   `active`, and the person logs in once more.

A refusal stays: asking again doesn't change it. `angband users add <handle>` is the way round it.

***Log out***, at the top right of every page, ends the session here and leads to the home page. It doesn't log out of GitHub: whoever logs in next
in that browser may come back as the same person, with no question asked.

### The harnesses' icons

Agents, runs, repositories, images and profiles have their harness's icon before their name. A repository's are those of its triggers' profiles.
A harness with no icon in `web/modules/client/public/img/harness/` is only named: add its file there, and its name in `HarnessLogo.scala`.
**Claude's is our own,** a C of six pebbles: [Anthropic's guidelines](https://www.anthropic.com/legal/trademark-guidelines) want its logo approved beforehand.

### The overview, for the admins

*Admin*, in the header of an admin, leads to **Overview** (`/admin`): what needs them, each line leading to where it's dealt with. Beside it:
*People*, *Organizations*, *AI providers*, *Images* and *Profiles* ([the plan](../../plans/admin-ui.md)).

- **It lists** those who ask to join (on the web UI, or with `angband signup`), the organizations and AI providers that aren't `ready`, a link to one
  that is gone, the agent images refused or (where agents are held to the list) named by a profile and not listed, and the profiles saved but not applied. A refused provider is said once, with the organizations linked to it.
- **Each list is read apart:** one that can't be read is named, and the others still show. *All is well* needs every one of them.
- **It's read once,** when the page opens: reload it to look again.

### The users, for the admins

*Admin*, **People**: those who ask to join, if any, then everyone who has a `User`, with their state.

- **Suspend** (asked first) refuses someone from their next call, in the web UI and on the command line alike, as
  `angband users suspend` does ([page 14](14-users.md#signing-up)); their session here ends. **Their agents keep running:**
  stop them separately if they must stop too.
- **Let back in** makes a suspended user active again; **Approve** does the same for one who signed up with
  `angband signup` and waits. They log in again.
- **Not your own state:** another admin changes it.
- **Works in** (active and suspended users): their organizations, granted from the ones Angband knows, and taken back
  (asked first), as `angband users organizations` does ([page 14](14-users.md#the-organizations-a-user-works-in-by-grant)).
  **Required:** without one, they start no agent and declare no repository there. Grant it once someone is approved.
- **Whose Claude and Gemini access they use there:** their own subscription or key, or the organization's, for their agents,
  their runs or both. ***Change*** sets it, as `angband users federated` does ([page 14](14-users.md#the-organizations-claude-access-by-grant)).
  An admin may grant themselves.
- **Each organization's name leads to its page,** which has the same rows, by person.
- **angband-api decides,** at each call, as the admin: the page doesn't check who is one, it only hides itself from
  others. A user who calls it anyway is refused by Kubernetes.

### The agent images, for the admins

*Admin*, **Images** (`/agent-images`): the images agents may run, with the harnesses Angband found in each, the profiles that use it, and when it was
inspected. It does what `angband images` does ([page 10](10-agent-images.md#the-images-agents-may-run)); nothing of it is in the web UI's database.

- ***Add an image***, by the name `docker pull` takes. It's `inspecting`, then `ready`, or `refused` with why; the page follows it.
- ***Inspect again*** when its tag names another image since.
- ***Remove*** (asked first) is for one added this way that no profile uses.
- **Images that profiles name and that aren't listed** are on top. The page says whether agents are held to the list.

### The profiles, for the admins

*Admin*, **Profiles** (step 12c, decision 32): what an agent started with a profile may use and reach. The same two
phases as a repository:

| | In the web UI's database | In the cluster |
|---|---|---|
| **Saved** | the profile, who saved it, when | nothing |
| **Applied** | nothing | the `Profile`: the start form, `angband up` and triggers offer it |
| **Changed** | the changes that wait | the `Profile`, as it was applied |
| **Removed** | its settings, for next time | nothing |

- **The form chooses within the boundary, never widens it:** hosts among the providers' (the chart's `providers`, a
  reviewed change), secrets among the catalog's, by name. Variables are `NAME=ANGBAND_PH_…`: a placeholder, never a
  value. *Triggers may use it* lets runs hold its secrets and image (never a person's secret, `CLAUDE_OAUTH`).
- **Its harness** is one of the cluster's (`agents.harnesses`, [page 6](06-agents.md)), `claude` when the profile names none:
  the coding agent its image runs. Its agents get a credential for each provider that harness uses, and no other.
- **Its image** is chosen among [the listed ones](#the-agent-images-for-the-admins) that have the harness. One set before that doesn't fit stays
  shown, with why. Where agents aren't held to the list, any name may be written, and the listed ones are suggested.
- **Each says where it stands:** *saved, not applied*, *applied* (however it was declared), *changes waiting* (what is applied
  beside what waits: *Apply* puts the changes in place, *Discard the changes* drops them), and **Angband's
  configuration**, read-only: changed in the values, not here.
- **What a profile leaves to the cluster stays so:** its harness, image and workspace size are shown as *the cluster's default*,
  and changing something else doesn't fix them to today's.
- ***Remove*** (asked first) takes the object away and saves its settings, for whoever declared it (changes that waited are
  kept instead); agents running with it keep their grant until it ends. A profile a
  repository's trigger names can't be removed: angband-api says which. ***Forget*** then drops
  what is saved.
- **Moving a configuration profile here:** add a profile of the same name. It's saved and waits, the configuration's
  still listed; *Apply* is refused until the configuration lets it go (a reviewed change of the values), then makes it
  again, declared. In between, minutes, it can't be started; agents running with it keep theirs.
- **angband-api decides,** as the admin, as for users: a host no provider has, a secret the catalog hasn't, or a
  configuration profile's name is refused there, in words, and the page shows them.

### An organization its owner asks for

An owner of a GitHub organization can bring it to Angband without being an Angband admin ([the plan](../../plans/organization-requests.md)):

1. **They ask,** on *Your organizations* (`/onboardings`, from the home page's *Profile* or the *Repositories* page), with a message if they like. GitHub asks
   them to let Angband **read their organizations** (`read:org`): angband-api checks their role once, then drops the token. An organization
   already in Angband, or that someone else waits for, is refused.
2. **An admin answers,** in *Admin*, *Organizations* (the *Overview* says so too). Each request says ***owner, checked on GitHub***, or ***not verified***: the
   organization blocks third-party apps, so GitHub couldn't say. Who GitHub says isn't an owner never gets that far. A refusal's reason is shown to them.
3. **Accepted, they have an hour.** Their home page says *Finish onboarding `<org>`*, and the menu counts what is left. On `onboardings/<org>` they make
   Angband's App on GitHub, then install it, as an admin does below. GitHub sends them back there.
4. **They may work there at once,** on their own Claude and Gemini access; the organization's is for an admin to link and grant.

Too late, the organization is `expired`: an admin opens its page and *Accepts again*. ***Remove*** before the App exists withdraws the approval, and the right to
work there with it. **Nobody is told by mail:** people see it when they next open Angband.

A request is a row in the database and gives no right. The approval is a `GitHubInstallation` with no App yet, which angband-api writes as the admin.

### The organizations, for the admins

*Admin*, **Organizations** (step 14e, with `api.organizations.enabled`) shows the GitHub organizations Angband works in,
a line each: its state (`ready`, `installing`, `checking`, `refused` and why) and its links. Its name leads to **its own page,
`organizations/<org>`**: its state, where its Claude and Gemini access comes from, and *Who works here*, each with whose access they use
(*Let someone in*, *Change*, *Take back*). The list also has onboarding another, with GitHub's App
manifest flow ([onboard-organization.md](../onboard-organization.md#through-angband-api)). The App's key goes from
GitHub to angband-api to the store: neither the browser nor the web UI holds it.

- ***Onboard a GitHub organization***: its login (and the App's name, if not `angband-<org>`), then *Continue on GitHub*,
  as one of its owners on GitHub. **`onboard/<org>` is a page of its own,** served by the web UI: it asks angband-api
  for the manifest and answers a form that posts it to GitHub, with no script. Its policy lets that one form go to
  GitHub (`form-action https://github.com`), where every other page's says `form-action 'none'`.
- **GitHub sends the browser back to `organizations/<org>`,** a page of the app: once with a code, which the page
  gives to the web UI, then to angband-api, before going on to the App's installation; once more with the
  installation's ID. The page then shows the state until angband-authz has checked it, and is the organization's page from there on. The session's cookie is
  `SameSite=Strict`, so GitHub's redirect itself carries none; the page's own calls, from Angband's origin, do.
- ***Remove*** (asked first), for one onboarded here: its agents and runs lose GitHub at once. **Its App's key goes with it** unless you untick
  *Delete its App's key*: for good, and only once no organization names it. A key left behind stops the next onboarding: its page,
  `organizations/<org>`, still offers *Delete its App's key*. The App on GitHub is for the organization's owners to delete. The catalog's organization and
  one applied by hand are listed, not changed here.
- ***Claude, the organization's access*** (step 16c): where each one's `federated` comes from: the Anthropic
  organization it's linked to (with its state), or none. *Change* offers the ready ones and
  *none*; **Link** (or **Unlink**) writes it through angband-api. An old catalog's own installation (one with an
  installation of its own, before step 17) has no link: *the catalog's, as said above*, until an operator makes it
  an object ([catalog-free-organizations.md](../../plans/catalog-free-organizations.md)).
- **The *AI providers* tab** (`/ai-providers`), beside *Organizations*, first has the Anthropic organizations (step 17e): each Anthropic organization's state and the GitHub organizations linked to it,
  and *Add an Anthropic organization*, with its IDs. *Remove* is for one added here and linked by none
  ([page 4](04-credential-sources.md#more-anthropic-organizations)).
- ***Gemini, the organization's access*** (step 18e): the same, with a Google Cloud project, and *AI providers* has
  the projects, below: *Add a Google Cloud project*, with its IDs ([page 4](04-credential-sources.md)).
- **Making either link names who may use it at once:** everyone already granted the organization's access there, since one grant covers
  Claude and Gemini. The *Link* button only appears once their names are known.
- **angband-api decides,** as for users: only its admins, an organization it doesn't know yet, a code used once.

With the web UI on, `angband signup` isn't needed. **Switch it off** (`api.signup.enabled: false`): angband-api then loses
its own right to create a `User`.

## Your agents

**Agents** lists yours: state, repository, and how long the grant still lasts, or why it was refused. They
are grouped by their repository's organization. The list is read again every 5 seconds.

An agent's page adds **what it asks the gateway, live**: each request, the verdict, and the secrets put in, or why it was
denied. It starts with the last ten minutes. *Denied only* leaves the rest out. A **leak** is a placeholder sent to a host
its secret isn't for: look at those first.

**Only what reaches the gateway is there.** A host that isn't in the catalog never does: the network drops the request, so
the agent times out and the page shows nothing.

```
angband-authz's log ──▶ angband-api ──▶ angband-web ──Server-Sent Events──▶ the page
                         (their token)                  (their cookie)
```

- **A dropped connection reopens by itself,** and the page says *connecting* meanwhile. The browser sends the last decision it has, so
  nothing between is missed.
- **Signing out, in any tab, closes the stream** within 5 seconds.

### Starting one

*Start an agent*: its repository, a profile, a credential for each provider the profile's harness uses (yours to begin with, if you have a preference), and for how long.
The form says what each profile may use and reach. It does what `angband up` does, and the same checks answer.

- **The repository:** its organization, among those an admin granted you, then its name. The field offers the repositories Angband's GitHub App
  reaches there, **private ones too**, and takes any name typed, or `owner/name` pasted. A name offered isn't a promise: once it's picked, or you
  leave the field, angband-api says there whether you may use it, with the profile chosen. *Start* doesn't wait for that, and checks again.
- **"No organization is granted to you"?** Ask an admin ([page 14](14-users.md#the-organizations-a-user-works-in-by-grant)).
- **It goes on if you leave the page,** unlike `angband up` when you close the terminal. The agent's page shows its steps as they come, and finds
  them again for ten minutes after the end.
- **It stopped half-way?** The page says why, and *Try again* resumes it. If angband-web restarts meanwhile, the steps are lost: start the same
  repository again from the form, which resumes too.
- **A name belongs to one repository.** If yours is taken, the form says by which: give this one another name.
- **The personal credential needs your own secret first:** `angband secrets set` ([page 14](14-users.md)).

### Extending and stopping one

- **Extend** moves the grant's end to that long *from now*. It can shorten it too.
- **Stop asks what becomes of the workspace,** with the work nobody pushed. *Keep*: the next agent of that name starts on it. *Delete*: it's lost.
  There's no default, and the server refuses a stop that doesn't say. (`angband down` deletes it unless given `--keep-workspace`.)

### A terminal in it

*Open claude* (or *Open antigravity*: the harness this agent runs) and *Open a shell*, on the agent's page, open a
terminal in a tab of its own (`/terminal/<agent>`), in the agent's clone, as `angband open` and `angband exec` do.

- **Only its own harness is offered.** Angband records it as the agent starts, and the lists of agents and runs show it.
  An agent from before that has only *Open a shell*, and its page says why: stop it, keeping its workspace, and start it
  again. The program comes from the agent's image ([page 10](10-agent-images.md)).
- **Closing the tab ends the command,** as closing a terminal does: the page asks first while it runs. A lost connection,
  a new version of the web UI, or signing out (within 5 seconds) ends it too. Nothing keeps it going without you.
- **The page speaks `angband.exec.v1`** ([`api/exec.md`](../../api/exec.md)) to the web UI, which opens it on angband-api
  with your token: the browser never has it. What angband-api refuses before the command starts (an agent that isn't
  yours, for one) comes back as an `exit` frame with the problem: a browser can't read why a WebSocket was refused.
- **It checks where it's opened from.** A WebSocket opens with a `GET`, which the other guards let through; another
  site's page would otherwise open a terminal with your cookie.
- **Only this page allows written styles** (`style-src 'unsafe-inline'`): xterm.js writes them. Its scripts still come from
  our host only, and the other pages keep the strict policy.
- **A command that writes fast waits for the page.** The web UI reads from angband-api only as fast as the page reads
  from it, so a slow browser slows the command down instead of filling the server's memory.

## Your settings

**Settings**, in the header and on the profile page, holds what is yours, kept by angband-api for the web UI and the
command line alike:

- **Default credentials:** for each provider (`anthropic`), the credential your agents use unless you choose another when
  starting one. The start form starts from it, as `angband up` does. *your own* marks a personal one; the page says so
  when you haven't stored its secret yet.
- **Your secrets:** your own values of the personal secrets (`CLAUDE_OAUTH`, your Claude subscription), by name, with
  when you stored yours. *Store* or *Replace* sends a value, *Delete* removes it; agents see the change within about a
  minute, as with `angband secrets set` ([page 14](14-users.md#personal-secrets)).
- **A value goes one way.** The field is emptied as it is sent, no answer has it (not even to you: replace it instead),
  and neither the web UI nor angband-api logs it. angband-web passes it on to angband-api, which writes it in the store,
  and keeps nothing.

## Your runs

**Runs** lists yours, the newest first: state, repository, harness, the issue whose label started it, when, and for how long. A run's
page adds **what it writes, live**, then *complete*.

- **Only yours are there:** those of the labels you put on: since step 15d every run is its labeller's
  ([page 13](13-triggers.md#whose-run-it-is)).
- **The organization's runs are for Angband's admins** (`api.admins`): those that ran as no one before step 15d (`federated`, the
  default then), whoever put the label on, until their TTL ends. An admin has a link to them above their own: the same pages, at `/organization-runs`. They
  may read them, and not stop them.
- **Stop** a run, or **remove** one that is over, from its page: its output goes with it. **An issue keeps `angband:running`** if its
  run is stopped this way, as no run is left to report its end: take the label off on GitHub.
- **Silence is normal.** `claude -p` writes nothing until it's done: the page says *Nothing yet*, and waits.
- **A dropped connection starts the output over,** from the beginning: nothing is missing, and nothing is there twice.
- **The output goes with the run.** Kubernetes removes a finished run after an hour (`agents.runs.ttlAfterFinished`), and its page with it. The page shows
  the last million characters; `angband output <run>` has everything.

## Your repositories

**Repositories** is where a repository's labels get to start runs ([page 13](13-triggers.md)), in two steps: **save it, then put it up**.

| | In the web UI's database | In the cluster |
|---|---|---|
| **Saved** | the repository, its profile and its triggers | nothing: its labels start none |
| **Up** | nothing | a `Repository` object: its labels start runs |
| **Changed** | the changes that wait | the object, as it was |
| **Down** | its settings, for next time | nothing |

**The database holds what waits, the cluster what is live:** never two copies of the same thing.

1. *Add a repository*: chosen [as for an agent](#starting-one), and checked there for what *Up* needs; a profile, and its triggers. A trigger is a label and a command, with **one argument on each line**: no
   shell reads it, so there's nothing to quote.
2. *Up*. angband-api checks it all now, as you: you're its admin on GitHub, the GitHub App reaches it, its profile is one triggers may use here. A
   refusal says which, and what you saved stays.

- **What runs changes when you say so.** Save a change to one that is up, and the page says *changes waiting*, with what runs beside what
  waits. *Apply* puts yours in place; *Discard the changes* leaves what runs as it is.
- **What runs changed meanwhile,** with the CLI or by an admin? The page says so, and *Apply* asks first: it would undo that. The same for a
  profile. Changes saved before the web UI kept what they began from are asked about too, once.
- **Down keeps its settings,** for whoever declared it, even when an admin does it. Changes that waited are kept instead: the page asks first.
- **No *Down* while a run is going:** the button is off, and the issues it waits for are named
  ([why](13-triggers.md#declaring-a-repository)). *Forget* comes once it's down.
- **Declared another way?** One you declared with `angband repositories` is there like any other: the CLI and the web UI change the same
  object. But **`angband repositories remove` saves nothing:** put it down from the page to keep its settings.
- **You see yours.** An admin sees everyone's, and may put them down. Only who saved one puts it up: it runs in their name.
- **One repository, one object.** Two people may both save it; the second *Up* is refused, and says who was first.
- **From the values to the page.** A repository in `controller.repositories` is the configuration's: the page can't change it. An admin presses *Save it here*,
  takes it out of the values, and once that is deployed, puts it up. Between the two, its labels start nothing.
  - **Keep its profile in `controller.profiles`** (its `Profile` then says `triggers: true`): the triggers in the values allowed theirs by being there. Without it, *Up* is refused.
  - **Not during one of its runs.** ArgoCD removes the object without asking, so the run couldn't report its end.

## Setting it up

angband-api comes first ([page 15](15-api.md#setting-it-up)), and the secret store
([`deploy/secret-store`](../../deploy/secret-store/README.md)).

1. **The GitHub OAuth app:** its redirect URI becomes `https://<web.host>/login/callback`, and it needs a client secret:
   [step by step](#the-github-oauth-app-step-by-step), below. The CLI's login doesn't change.
2. **The store:** what the web UI needs is in
   [its README](../../deploy/secret-store/README.md#the-web-uis-database-password): the namespace, trust-manager, a third
   External Secrets, `setup` again. Then the two values:

   ```sh
   scripts/store.sh put --env <env> --api GITHUB_OAUTH_CLIENT_SECRET -                  # asks for it, without showing it
   openssl rand -hex 24 | scripts/store.sh put --env <env> --web DATABASE_PASSWORD -    # nobody needs to know it
   ```
3. **The values:**

   ```yaml
   api:
     webLogin: {callbackUrl: "https://web.example.com/login/callback"}   # the same as on GitHub
     signup: {enabled: false}
   web:
     enabled: true
     host: web.example.com
   ```

   The chart refuses a callback that isn't the web UI's. `web.host` points at the ingress gateway's Service, as `api.host` does. Its
   certificate comes from the same issuer: with Angband's private CA, browsers must trust that CA.

**A database elsewhere** (production): `web.database.external`, with its `url` (no password in it; `sslmode=verify-full`) and
its `cidrs`, the one place outside the server may reach. The chart then runs no PostgreSQL. The user `web.database.user` must own
the database: the server makes its tables when it starts.

## The GitHub OAuth app, step by step

It's **the one angband-api has already** ([page 15](15-api.md#setting-it-up)), not a new one: the CLI and the web UI log in
through the same app. There is one per environment.

**Two things on GitHub have close names.** The *OAuth app* says who is logging in, and gets no access to any repository.
The *GitHub App* (its private key is in the store's Transit) gives the agents their repository tokens. Only the first
changes here.

1. **Find it.** On GitHub: your picture, *Settings*, *Developer settings*, *OAuth Apps*, then the app. Its page is
   `https://github.com/settings/applications/<number>`. For an app an organization owns, start from the organization's
   *Settings*.
2. **Check that it's the right one.** The **Client ID** on that page must be the environment's `api.github.clientId`:

   ```sh
   grep clientId deploy/values/<env>.yaml
   ```
3. **Change the redirect URI** (the chart calls it `callbackUrl`). In *Redirect URI*, replace what is there with
   `https://<web.host>/login/callback`, exactly: `https`, and no `/` at the end. It's where GitHub sends the browser back
   after a login. Leave **Enable Device Flow** ticked (the CLI's login uses it), and press *Update application*.
4. **Generate the client secret.** On the same page, under *Client secrets*, press *Generate a new client secret*. GitHub
   shows it **once**: copy it, and leave the page open until the next step is done. With it, angband-api proves to GitHub
   that it's the app, when it exchanges a login's code.
5. **Store it**, from the repository's root, on the cluster's kubectl context, after `scripts/store.sh setup`:

   ```sh
   scripts/store.sh put --env <env> --api GITHUB_OAUTH_CLIENT_SECRET -    # paste it; nothing is shown
   scripts/store.sh status --env <env> --api                              # lists the key's name, never its value
   ```

   It goes nowhere else: not in a values file, not in Git, not to the web UI, which never sees it.

**Lost, or leaked?** Generate another on the same page, store it with the same command, log in once to check, then delete
the old one on GitHub. angband-api reads it at each login, so nothing restarts.

**For OrbStack:** `<env>` is `orbstack`, and the redirect URI is `https://angband-web.k8s.orb.local/login/callback`.

## On OrbStack: two addresses

**`https://<web.host>` is the front door**, here `https://angband-web.k8s.orb.local`:

```
browser ──▶ OrbStack's HTTPS proxy ──▶ angband-ingress :443 ──▶ angband-web.angband-web.svc.cluster.local:8080
            OrbStack's certificate     Angband's certificate,    plain HTTP, inside the cluster
                                       the route, by host name
```

- **The name:** OrbStack resolves every name under `k8s.orb.local` on the Mac, and sends it to the cluster's LoadBalancer. Ours
  is the only one. `web.host` is what our gateway knows; another name gets a 502.
- **The certificate:** OrbStack's proxy ends the browser's TLS and opens its own to the gateway. Its CA is trusted on the Mac,
  so the browser doesn't warn. The same goes for `api.host`: there, use the CLI **without** `--ca`, which trusts
  the given CA only, and refuses OrbStack's certificate.

**`http://angband-web.angband-web.svc.cluster.local:8080` is the Service's own address.** OrbStack's window links to it, as it
does for any Service. From the Mac the name resolves, but **the connection times out, on purpose**: the NetworkPolicy
lets only the ingress gateway in. Opening it wouldn't help: the session's cookies need HTTPS, the server accepts changes only
from pages at `https://<web.host>`, and GitHub sends people back there.

OrbStack (2.2.5) documents no way to change that link: its label `dev.orbstack.domains` is for Docker containers. Use a
bookmark.

## Running it

- **One replica, and `Recreate`.** The sessions are in memory. A restart signs everyone out, and they click once to come back.
- **The server restarts a few times on a first install:** it stops when its database doesn't answer yet, and Kubernetes
  starts it again.
- **The chart's PostgreSQL has no backup:** [make one](#the-databases-backup).
- **A new major version of PostgreSQL starts empty:** each keeps its data in a directory of its own. Back up before, restore
  after.
- **Changing the database's password.** PostgreSQL reads it once, when its volume is empty. So change it there first,
  then in the store, then restart the server (not tried yet, unlike the rest of this page):

  ```sh
  kubectl -n angband-web exec -it deploy/angband-web-db -- psql -U angband_web -d angband_web -c '\password'
  scripts/store.sh put --env <env> --web DATABASE_PASSWORD -
  kubectl -n angband-web annotate externalsecret angband-web-db force-sync="$(date +%s)" --overwrite   # or wait a minute
  kubectl -n angband-web rollout restart deploy/angband-web
  ```

### The database's backup

Losing the database loses who is waiting (to join, or for an organization), who was refused, and the repositories and profiles that waited to be applied. **What is up stays up,**
with every user, agent and run: none of that is in it. So this backup alone brings back nothing that was live: that is
[the objects'](#the-objects-backup). Take both.

```sh
kubectl -n angband-web exec deploy/angband-web-db -- \
  pg_dump -U angband_web --clean --if-exists angband_web > web.sql       # back up
kubectl -n angband-web exec -i deploy/angband-web-db -- \
  psql -U angband_web -d angband_web -v ON_ERROR_STOP=1 --single-transaction -q < web.sql     # restore: replaces what is there
```

- **Keep it private.** It has people's GitHub names, what they wrote when they asked to join, and their commands. No password, no token.
- **Run it on a schedule of your own:** nothing here does. With `web.database.external`, use your provider's backups.
- **On a rebuilt cluster:** install, let the web UI start once, restore, then restore [the objects](#the-objects-backup). Without theirs, the
  repositories and profiles that were live are lost. People need the same Angband id as before: those in the values keep theirs, and who joined through
  the web UI gets the same one again.

### A new major version of PostgreSQL

From 18 to 19, the image doesn't convert the data: it finds the old version's folder on the volume and **refuses to start**. So: dump, set the old
folder aside, restore. What is up stays up meanwhile; only the web UI is out, for a few minutes. Not for `web.database.external`.

**1. Back up,** and don't use the web UI until the end: what is saved after this is lost.

```sh
rows() { kubectl -n angband-web exec deploy/angband-web-db -- psql -U angband_web -d angband_web -At -c "select current_setting('server_version'),
  (select count(*) from registrations), (select count(*) from repositories), (select count(*) from agent_profiles),
  (select count(*) from organization_requests)"; }
rows                                                                     # 18.x, and how many rows: note them
kubectl -n angband-web exec deploy/angband-web-db -- \
  pg_dump -U angband_web --clean --if-exists angband_web > web-18.sql
grep 'database dump complete' web-18.sql                                 # nothing printed: stop here
```

**2. Deploy the new version** (merge its pull request). Its pod restarts again and again, as it should. Go on only once its log says so:

```sh
kubectl -n angband-web logs deploy/angband-web-db | grep -A1 'appears to be PostgreSQL data'       # /var/lib/postgresql/18/docker
```

**3. Set the old folder aside,** from a pod of its own, as the database's can't start. It refuses if the old version still runs, or didn't
stop cleanly. (The image leaves an empty `docker` folder when it refuses: that one, `move18` removes.)

```sh
move18() { kubectl apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata: {name: move18, namespace: angband-web}
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  securityContext: {runAsNonRoot: true, runAsUser: 70, runAsGroup: 70, fsGroup: 70, seccompProfile: {type: RuntimeDefault}}
  containers:
  - name: move
    image: $(kubectl -n angband-web get deploy angband-web-db -o jsonpath='{.spec.template.spec.containers[0].image}')
    command: [sh, -c, "cd /data/18 && if [ -e $1/postmaster.pid ]; then echo 'refused: 18 runs, or was cut off'; exit 1; fi;
      rmdir $2 2>/dev/null; if [ -e $2 ]; then echo 'refused: $2 has data'; exit 1; fi; mv $1 $2 && ls"]
    securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}
    volumeMounts: [{name: data, mountPath: /data}]
  volumes: [{name: data, persistentVolumeClaim: {claimName: angband-web-db}}]
EOF
kubectl -n angband-web wait pod/move18 --for=jsonpath='{.status.containerStatuses[0].state.terminated}' --timeout=60s
kubectl -n angband-web logs move18; kubectl -n angband-web delete pod move18; }
move18 docker docker-old                                                 # prints docker-old, and nothing else
kubectl -n angband-web delete pod -l app=angband-web-db                  # tries again at once
kubectl -n angband-web rollout status deploy/angband-web-db --timeout=120s
```

**4. Restore.** The web UI restarts first, and makes its tables; the restore replaces them.

```sh
kubectl -n angband-web rollout restart deploy/angband-web
kubectl -n angband-web rollout status deploy/angband-web --timeout=180s
kubectl -n angband-web exec -i deploy/angband-web-db -- \
  psql -U angband_web -d angband_web -v ON_ERROR_STOP=1 --single-transaction -q < web-18.sql
rows                                                                     # 19.x, and the same numbers
```

**Going back:** the old data is as it was; what was saved since is lost. Deploy the old version again (revert the pull request): it finds 19's folder
and refuses too. Then, in the same shell:

```sh
move18 docker-old docker                                                 # prints docker
kubectl -n angband-web delete pod -l app=angband-web-db
kubectl -n angband-web rollout status deploy/angband-web-db --timeout=120s
kubectl -n angband-web rollout restart deploy/angband-web
rows                                                                     # 18.x
```

19's folder stays then: remove it before another try, or 19 starts on it (`exec deploy/angband-web-db -- rm -rf /var/lib/postgresql/19`).
**Once you're sure of 19,** the old data can go: `kubectl -n angband-web exec deploy/angband-web-db -- rm -rf /var/lib/postgresql/18`.

**The development database** (`web/docker-compose.yml`) refuses in the same way. If its data doesn't matter: `docker compose up -d -V db`, in `web/`,
gives it a new volume.

### The objects' backup

What is up is in the cluster only: **neither git nor the database has all of it.** The users who joined, the repositories and profiles people
declared, the GitHub and Anthropic organizations, the Google Cloud projects, the agent images. `scripts/objects.sh` keeps them in a file, as a cluster admin, on the current kube context:

```sh
scripts/objects.sh export angband-objects.json             # a new file each time
scripts/objects.sh restore angband-objects.json            # what a restore would do: writes nothing
scripts/objects.sh restore --apply angband-objects.json    # does it
```

- **What the chart renders isn't in it:** git has it. Except, on a user from the values, what an admin decided since: suspended or not, and the
  organization's Claude access. So on a rebuilt cluster, **install the chart first**; the script refuses otherwise.
- **It creates what is missing.** What is there and differs is kept, and named; `--overwrite` puts the file's back. Never over what the chart
  makes now, nor over a repository with a run going.
- **All checked first.** The cluster says whether it takes each object, its policies included (a profile's hosts are the providers'). One refused,
  and nothing is written.
- **Keep it private,** out of git: GitHub names, and what triggers run. No secret value is in it. **The GitHub Apps' keys aren't either:** the
  secret store has them, and an organization works again only once its key is back there.
- **Not in it:** agents, runs and their grants. They are started again.
- **On a schedule of your own,** and before an upgrade: nothing here does it.

## When it doesn't work

| What you see | Why |
|--------------|-----|
| `angband-web-db` waits in `ContainerCreating`, `angband-web` in `CreateContainerConfigError` | no password yet: `kubectl -n angband-web get externalsecret` says why |
| `angband-web` restarts, its log says `password authentication failed` | the store's password isn't the one PostgreSQL was made with (above) |
| `angband-web-db` restarts, its log says `there appears to be PostgreSQL data in` | a new major version, on the old one's data: [the steps](#a-new-major-version-of-postgresql). Nothing is lost |
| Back from GitHub on `/?failed=expired` | more than ten minutes on GitHub's page, the server restarted meanwhile, or the login started in another browser |
| `/?failed=unavailable` | angband-api or GitHub didn't answer: `kubectl -n angband-web logs deploy/angband-web`, then angband-api's log. Often the client secret isn't in the store |
| The link in OrbStack's window times out | it's the Service's internal address: use `https://<web.host>` ([above](#on-orbstack-two-addresses)) |
| GitHub says the redirect URI doesn't match | the OAuth app's redirect URI isn't `https://<web.host>/login/callback` |

## Tests

**T129** (e2e, kind, through the ingress gateway, the test playing each person's browser):

| Test | What it shows |
|------|---------------|
| T129a | A stranger sees the pages and nothing else; a request from another site's page is refused |
| T129b | Users sign in; one is an admin, the other isn't |
| T129c | Someone asks to join: waiting, and no `User` exists |
| T129d | Only an admin sees who is waiting, approves or refuses; the web UI itself has no right to create a `User` |
| T129e | A registration written straight into the database, with a number that isn't the account's: refused at the approval |
| T129f | GitHub's answer to someone else's login, slipped into a browser: refused |
| T129g | Who is waiting outlives the database's pod |
| T129h | Refused: they're told why, and asking again changes nothing |
| T129i | Approved: they sign in, then out, and the old cookie is worth nothing |
| T129j | Suspended: an open session ends at the next call, and logging in says why |
| T129k | The server reaches its database and angband-api, nothing else; nobody else reaches the database |
| T129l | No browser received an Angband token; neither a token, GitHub's codes nor the database's password is in the log |

**T131**, the agents' pages, the same way:

| Test | What it shows |
|------|---------------|
| T131a | Alice sees her agent; Bob gets a 404 for it, and a stranger a 401 |
| T131b | A leaked placeholder, denied now, reaches the open page now, through the ingress gateway |
| T131c | Opened again from the last decision seen, the stream has what happened meanwhile |
| T131d | Signed out, an open stream ends |
| T131e | No browser received an Angband token |

**T132**, the runs' pages:

| Test | What it shows |
|------|---------------|
| T132a | Alice sees her run; Bob gets a 404 for it, and a stranger a 401 |
| T132b | Its output reaches the open page as it's written, after 35 seconds of silence too, then its end |
| T132c | Once it's over, the page has all of it, once, and its exit code |
| T138a, b | Alice, an admin, sees a run of the organization's, apart from her own, and its output |
| T138c | Bob gets a 403 for all of it, from the web UI and from angband-api, and a stranger a 401. Alice can't stop it: Kubernetes lets her read, nothing more |

**T133**, starting, extending and stopping:

| Test | What it shows |
|------|---------------|
| T133a | The profiles and the credentials Alice can choose |
| T133b | The page closed at the first step, the start goes on; opened again, it has all the steps, and the agent has its clone |
| T133c | Her agent's name for another repository: refused, and the message says which one has it |
| T133d | Bob can't see, extend or stop it, nor see its start |
| T133e | Extended by two hours |
| T133f | A stop that doesn't say what becomes of the workspace is refused. Kept, and started again at once: the file nobody pushed is there. Deleted, and started again at once: it's gone, and there's a new clone |
| T133g | Alice stops her run, and Bob can't |

**T134**, the terminal, through the ingress gateway, in a real agent:

| Test | What it shows |
|------|---------------|
| T134a | Alice types a command and reads its answer and exit code; `stty size` follows the window |
| T134b | Bob gets the problem as an `exit` frame and no output; a stranger a 401; Alice's cookie from another site's page, or no `Origin`, a 403 |
| T134c | Only the terminal's page allows written styles |
| T134d | Signed out, it closes within 10 seconds |

**T135**, the settings, Carol's (she has no value of her own, before and after):

| Test | What it shows |
|------|---------------|
| T135a | Stored from the page, her value reaches her secret in the cluster; the page learns only when |
| T135b | The value is in no answer of the web UI, nor in angband-web's or angband-api's log |
| T135c | A default credential chosen there is angband-api's (`/me`) and the start form's; one the cluster doesn't offer is refused |
| T135d | Another site's page, or a stranger, can't store one |
| T135e | Deleted from the page, it leaves the cluster |

**T137**, the users, Alice an admin, Bob suspended and let back in:

| Test | What it shows |
|------|---------------|
| T137a | Alice sees every user, and which one is her; Bob is refused the list |
| T137b | Suspended from the page, Bob's next call to angband-api fails, and so does his page; let back in, he gets answers again |
| T137c | Not her own state, not from another site's page, and not by Bob |

**T141**, the profiles, Alice an admin:

| Test | What it shows |
|------|---------------|
| T141a | Saved, nothing is in the cluster; the configuration's are listed and can't be applied from the page |
| T141b | Applied, the `Profile` is Alice's, and Bob's start form offers it; nothing waits any more, and the default image isn't taken for its own |
| T141c | Removed, it's gone from the cluster and its settings are saved; applied again, it's back |
| T141d | Bob gets `403` on every one of these, and the profile stays |
| T141e | Saved under a configuration profile's name, it waits: applying it is refused, the configuration's is left as it was |

**T171**, the agent images, Alice an admin:

| Test | What it shows |
|------|---------------|
| T171a | Added, it's inspected, then ready with its harnesses; one from a registry that isn't allowed is refused |
| T171b | Bob gets `403` on every one of these, the list too, and nothing changes |
| T171c | Inspected again, it's ready again; removed, it's gone; the configuration's can't be removed |

**T136**, onboarding a repository:

| Test | What it shows |
|------|---------------|
| T136a | Bob saves a repository: no object exists. An admin sees it, Carol doesn't, and neither can put it up |
| T136b | Not its admin on GitHub, or the organization's access written straight into the database: refused at *Up*. A second person is told whose it is |
| T136f | The form: the organization's repositories, and the check of one, which answers as *Up* and a start do; not to a stranger, nor for an organization Angband isn't in |
| T136c | Changed, the old trigger still runs until *Apply*. *Down* is refused during the run, for an admin and the CLI too |
| T136d | Up, nothing waits. Down, its settings are saved and its label starts nothing; up again, it does |
| T136e | The changes that wait lost, then restored with the commands above; what is up never was. Put down by an admin, its settings are Bob's |

**T173**, an organization its owner asks for (T172 is the same through the API):

| Test | What it shows |
|------|---------------|
| T173a | Bob asks for `org-g`, which GitHub says nothing of: *not verified*. He can't accept himself. Alice refuses, and he reads why |
| T173b | He asks for `org-f`, which he owns: *verified*. Alice accepts, he is reminded, makes the App from `onboardings/org-f`, installs it, and it's `ready` |

**T153**, onboarding an organization, Alice an admin, against the fake GitHub's manifest flow:

| Test | What it shows |
|------|---------------|
| T153a | `onboard/org-d` answers a form posting the manifest to GitHub, its policy allowing that origin only, the manifest sending GitHub back to `organizations/org-d`; Bob gets `403` and no form |
| T153b | GitHub sends Alice back to the page; its code, through the web UI, keeps the App: `installing`. Bob, with her code: `403` |
| T153c | Installed, GitHub sends her back with its ID; the organization is `ready`, its `GitHubInstallation` `Valid` |
| T153d | Removed from the page: gone. Then its App's key: Bob `403`, Alice once, then `404`. The chart's organization isn't the page's to remove; Bob's attempt is `403` |

The chart's tests (`test/chart/web_test.go`) hold what it may reach and who may reach it. The module's own are in
[`web/`](../../web/README.md).
