# Angband Mairon Console

Angband's web UI, the `angband-web` module: ZIO and Tapir on the JVM, Scala.js in the browser, one sbt build.
The plan: [`plans/phase-8-api-and-web.md`](../plans/phase-8-api-and-web.md), step 8.

**Today**: logging in with GitHub, asking to join, the admins' page that answers who asked, and a user's agents, to start, extend and stop, with their
requests live, their runs, with their output, and their repositories, to onboard and put up or down. Deploying it: [page 16 of the guide](../docs/guide/16-web.md).

## How it fits

- The browser talks only to this server, never to angband-api. It holds a session cookie that scripts can't read; the
  user's Angband token stays here, in the session.
- angband-api decides who may do what. This module's database holds registrations, the organizations asked for and prepared repositories, never an access right.
- The browser's endpoints are declared once, in `shared`, and compiled into both sides.
- The endpoints of angband-api are written by hand, and a test checks them against [`api/openapi.yaml`](../api/openapi.yaml).

### Logging in, and joining

1. `POST /api/login` gives GitHub's address, and the browser a short-lived cookie for this login.
2. GitHub sends the browser back to `/login/callback`. The server checks the login's `state`, and angband-api turns the
   code into a token.
3. **A user** gets a session that lasts as long as the token, and lands on the home page. **An account that isn't a user** gets a
   session without a token: they can ask to join, and see where that stands.
4. **An admin approves** at `/users`, *People*. angband-api creates the user, as that admin; then the database notes it. The
   person logs in once more.

angband-api is asked who someone is, and whether they're an admin, at every call that depends on it. Sessions are in
memory: a restart signs everyone out, and there can be one replica only.

A request that changes something must come from our own pages (its `Origin`), and the pages load nothing from elsewhere
(`Content-Security-Policy`): see `http/Guard.scala`.

### The terminal

`http/Terminal.scala`: a raw zio-http route beside Tapir's, `/api/agents/<agent>/terminal`, a WebSocket speaking
`angband.exec.v1` (`api/exec.md`), which it opens on angband-api with the user's token (`AngbandClient.exec`) and relays,
both ways. It checks the `Origin` itself (a WebSocket opens with a `GET`), the session, and the subprotocol, before the
upgrade. Its page is a document of its own, `terminal.html` and `terminal.js` (xterm.js, in plain JavaScript), with its own
policy: xterm.js writes styles.

- **Reading angband-api goes through the JDK's WebSocket,** which reads a frame only when asked: zio-http's queues what it
  reads without bound, so a slow page would fill our memory. Writing waits with zio-http too.
- **zio-http upgrades without the subprotocol** when the client offers another, or none: we check what is offered, and
  what angband-api answers.

### Repositories: saved, then up

`/api/repositories` answers with two things side by side: what waits here (`repositories`, in the database) and what is up, from
angband-api. A row is what waits, never a copy of what is live ([the plan](../plans/drafts-only.md)). `up` declares the repository in angband-api as
the person, or applies the changes, then its row goes; `down` saves its settings as a row, then removes it there. Profiles do the same.

There is no transaction over the two, so the order matters, in `OnboardingService` and `AgentProfileService`:

- **What must not be lost is written first.** Stopped between the two writes, a row says what is live already: the next list drops it.
- **A row is deleted only as it was read** (`changed_at`): what another tab saved meanwhile stays.
- **A list reads the rows, then what is live,** and `down` writes its row again at the end: otherwise a list read meanwhile
  takes that row for one already applied, and its settings are lost. `WaitingRowsSpec` plays these.

### An agent's requests, live

`GET /api/agents/{name}/decisions` is a stream of Server-Sent Events, read by the page's `EventSource` with the session
cookie. Behind it is one stream of angband-api's per open page, with an HTTP client of its own: shutting that down is the
only sure way to close it. It ends when the page closes, or within 5 seconds of signing out.

### An agent's start

angband-api stops a start when its client goes away. That client is this server, not the page: `POST /api/agents/{name}/start` answers once
`StartService` has the start going in a fiber of its own. `GET /api/agents/{name}/start` is a stream of `start` events, each with the whole `Start`
(its steps and its end), or `null`. So a page opened at any moment needs only the next event. An ended start is forgotten after ten minutes, and all of
them when the server stops. angband-api says whether the agent is up; a `Start` never does.

### A run's output, live

`GET /api/runs/{name}/output` (and `/api/organization-runs/{name}/output`, an admin's) is the same kind of stream. angband-api answers nothing before the run's first byte, so there's no
time limit on it. Its answer stops the same way when the run ends and when it's cut: the server then asks for the run's state,
for up to 5 seconds as Kubernetes is a little
late to say so, and sends `end` only if it's over. Without `end`, the browser opens the stream again, and gets it from the start.

The streams share `session/LiveEvents.scala` on the server, and `app/LiveStream.scala` in the page.

## Stack

- **Server:** ZIO, zio-http, Tapir, zio-config, zio-logging, OpenTelemetry
- **Database:** PostgreSQL, [ZIO-Magnum](https://github.com/cheleb/zio-magnum), Flyway migrations
- **Client:** Scala.js, [Laminar](https://laminar.dev), [frontroute](https://frontroute.dev), [WebAwesome](https://github.com/nguyenyou/webawesome-laminar), [zio-laminar-tapir](https://github.com/cheleb/zio-laminar-tapir)
- **Build:** sbt, [sbt-fullstack-js](https://github.com/cheleb/sbt-fullstack-js), Vite, bun

## Layout

```
modules/
  domain/                 # The domain, pure (JVM + JS)
  shared/                 # Endpoints, views, errors, page paths, shared by server and client (JVM + JS)
  backend/
    domain/               # Ports: traits the persistence adapters implement
    persistence/magnum/   # Their PostgreSQL adapters
    angband-api/          # Our client of angband-api, and its check against api/openapi.yaml
    server/               # HTTP server: controllers, config, migrations, Main
  client/                 # Scala.js app + Vite
project/Dependencies.scala  # Every version
```

## Working on it

Needs a JDK (CI uses 25), sbt, [scala-cli](https://scala-cli.virtuslab.org/), [bun](https://bun.sh/) and Docker.

No cluster and no GitHub: [`docker-compose.yml`](docker-compose.yml) runs PostgreSQL and a stand-in for angband-api
and GitHub's page ([`modules/backend/fake-api`](modules/backend/fake-api), the one the server's tests use), on
127.0.0.1 only. Their images are built here, never pulled.

```bash
./init.sh                            # once: generates scripts-managed/, installs the node modules
make -C .. web-fake-image            # once, and after a change to the stand-in
```

**The server too**, the usual way: the server and the pages are rebuilt on change.

```bash
docker compose up -d --wait          # PostgreSQL (:5432) and the stand-in (:8888, FAKE_API_PORT)
./scripts-managed/serverRun.sh       # the server, restarted on change (http://localhost:8080)
./scripts-managed/fastLink.sh        # recompiles the client on change
./scripts-managed/npmDev.sh          # Vite (http://localhost:5173)
```

**The pages only:** the server runs from its image, built from the current code, so only Scala.js is recompiled.

```bash
make -C .. web-content web-image     # the server's image, after a change to the server
docker compose --profile server up -d --wait
./scripts-managed/fastLink.sh
./scripts-managed/npmDev.sh
```

**Asking for an organization, on the stand-in:** its name says what GitHub answers. With `closed` in it, GitHub can't say; with `theirs`, you aren't an owner; any
other, you are. Ask as `bob`, accept as `alice`.

**The stand-in's data:** `FAKE_SCENARIO` chooses it when it starts (`FAKE_SCENARIO=busy docker compose up -d --wait`),
and `curl -X POST 'http://localhost:8888/fake/reset?scenario=busy'` changes it live, without signing anyone out:

- `empty`: an Angband just installed, with alice, its admin, and its configuration's profiles;
- `default`: a little of everything;
- `busy`: lists long enough to scroll: many agents and runs, a thousand lines of output, four organizations, an
  Anthropic organization still checking, pending sign-ups.

It answers every angband-api call the pages make, as [`api/openapi.yaml`](../api/openapi.yaml) says: each answer is
checked against it on its way out, and one that disagrees becomes a 500 saying why (in the stand-in's log too). The
tests run against the same stand-in, so a change to the contract that it doesn't follow fails `make web`.

`docker compose down` stops them; the stand-in forgets everything when it stops. Without Docker,
`./scripts/fake-api.sh` runs the stand-in from sbt, and `make -C .. web-db` starts PostgreSQL alone.

Open http://localhost:5173: Vite forwards `/api` (the terminal's WebSocket too) and `/login/callback` to the server. On the stand-in's page, choose who
you are: alice (admin), bob (user), carol (suspended), dan or erin (nobody yet). Use Chrome or Firefox: Safari refuses
our `Secure` cookies on `http://localhost`. The endpoints' documentation is at http://localhost:8080/docs.

From the repository's root, what CI runs:

| Command | What it does |
|---|---|
| `make web` | Format check, compile, tests, the pages' production build, and the image's content |
| `make web-image` | The image, from [`images/angband-web`](../images/angband-web/Dockerfile) |
| `make web-content` | The image's content alone, without the checks (the e2e tests' setup) |
| `make web-image-vuln` | Known vulnerabilities in the image, its base's packages included: fails on those a newer version fixes |
| `make web-vuln` | Known vulnerabilities in the Scala, Java and npm packages (needs osv-scanner) |

The database's tests run when `TEST_DATABASE_URL` is set; `make web-db` prints the line to copy.

## Configuration

`modules/backend/server/src/main/resources/application.conf`, from environment variables:

| Variable | Default |
|---|---|
| `SERVER_PORT` | `8080` |
| `SERVER_DOCS` | `false`; `true` serves `/docs` |
| `SERVER_ORIGIN` | none: the pages' address, `https://<host>` |
| `ANGBAND_API_URL` | none: angband-api's address, without `/v1` |
| `DATABASE_JDBC_URL` | `jdbc:postgresql://localhost:5432/angband_web` |
| `DATABASE_USER`, `DATABASE_PASSWORD` | none |

Without those that have no default, the server doesn't start. angband-api's `api.webLogin.callbackUrl` must be
`<SERVER_ORIGIN>/login/callback`, and the GitHub app's callback too.

The development server gets its own values from `build.sbt`.
