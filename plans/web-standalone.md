# The web UI, standalone: `docker compose up` and iterate

**Status: done (2026-12-23).** For work on `web/` ([phase-8-api-and-web.md](phase-8-api-and-web.md), step 8)
with no cluster and no GitHub.

## Goal

**One `docker compose up` in `web/` gives everything the pages call:** PostgreSQL and a stand-in for angband-api and
GitHub's login page. Vite and sbt stay on the host, so a change shows up in seconds. **The stand-in stays true to the
real angband-api:** CI checks it against `api/openapi.yaml`, as `verify` checks the generated Go code.

Not in scope: the chart, OrbStack, the published angband-web image (none of them changes); running the Go
angband-api itself locally (it needs a cluster).

## What exists (checked 2026-12-23)

- **`web/docker-compose.yml` runs PostgreSQL only** (`make web-db` at the root).
- **The stand-in, `FakeAngbandApi`, lives in the server's test sources.** The specs use it, so it already answers what
  the pages need:
  - login and sign-up, through its own version of GitHub's page;
  - agents with their live start, runs with their live output, and the terminal (a fake `exec`);
  - organizations, Anthropic organizations, profiles, repositories.
- **`scripts/fake-api.sh` starts it** with `sbt server/Test/runMain`. That ties up an sbt, compiles every test first,
  and forgets everything when it stops. Its accounts: alice (admin), bob, carol (suspended), dan and erin (nobody yet).
- **Three terminals besides the database:** the fake, `scripts-managed/serverRun.sh` (the server on :8080, restarted on
  change), and `scripts-managed/npmDev.sh` (Vite on :5173).
- **Our client's endpoints of angband-api** (`AngbandApi`, written by hand) are checked against `api/openapi.yaml` by
  `AngbandApiContractSpec`. The fake's answers are not checked against it.

## Decisions

| # | Topic | Decision |
|---|-------|----------|
| 1 | **Where the fake lives** | **A module of its own,** `modules/backend/fake-api`, depending on `angbandApi` and `shared`. The server's tests depend on it (`% Test`): the fake the pages run against is the one the specs check. |
| 2 | **Where the server runs** | **On the host by default** (`serverRun.sh`, restarted on change). In compose only behind a `server` profile, for work on the pages alone. |
| 3 | **The fake's image** | **Local only, never published:** staged by sbt, with a Dockerfile copied from `images/angband-web`'s (distroless, a JRE), built by `make web-fake-image`. |
| 4 | **The fake in sync with the real API** | **It must stay in sync, checked in CI** (step D): its routes, its answers' shapes and its errors, against `api/openapi.yaml`. A change to the spec without the matching change in the fake fails `make web`. |

## Steps

Each step is a pull request that works alone.

- **A, the module:**
  - `FakeAngbandApi` and its `main` moved out of the server's tests into `fake-api`;
  - the specs and `scripts/fake-api.sh` follow;
  - nothing else changes.
  - *A done 2026-12-23, as planned, but:* `fake-api` depends on `angbandApi` only (it never used `shared`), and has
    its own few lines for PKCE's `S256` and random values, where it used the server's `session.Secrets`: a module the
    server's tests depend on can't depend on the server. The fake stays out of the server's packaging (`% Test`).
- **B, the image and compose:**
  - `make web-fake-image`;
  - `fake-api` on 127.0.0.1:8888 in `web/docker-compose.yml`, beside `db`;
  - the `server` profile runs the angband-web image built from the current code (`make web-image`).
  - **The wiring is in compose and in the scripts' defaults, with nothing to set by hand:** `ANGBAND_API_URL`, the
    database variables, the GitHub login going to the fake's page, and the origin `http://localhost:5173`, which
    `Guard.sameOrigin` accepts.
  - **Two ways to work:**
    - *The pages only:* `docker compose --profile server up`, then `fastLink.sh` and `npmDev.sh`. Only Scala.js is
      recompiled, and Vite reloads the page.
    - *The server too:* `docker compose up` (db and fake), then `serverRun.sh` and `npmDev.sh`.
  - *B done 2026-12-23, as planned, but:* the fake's Dockerfile is `web/modules/backend/fake-api/Dockerfile`, not
    in `images/`, so it stays a web-only change, out of CI's published images. Its image is `angband/web-fake:dev`.
    The fake listens on `FAKE_API_BIND` (127.0.0.1, or 0.0.0.0 in its image). `make web-db` starts `db` alone, so
    the database's tests don't need the fake's image. The README's "Working on it" already says how to use it:
    step E keeps the CI part.
- **C, data worth looking at:** a scenario chosen by `FAKE_SCENARIO`:
  - `empty`;
  - `default`: today's accounts;
  - `busy`: many agents and runs (running, failed, done), streamed output, three organizations, Anthropic
    organizations ready and refused, pending sign-ups.
  - `POST /fake/reset` brings a scenario back without a restart.
  - A page the fake doesn't serve yet gets a line in the README, not a hidden 404.
  - *C done 2026-12-23, as planned, but:* `busy` has four organizations, not three (one linked to a ready Anthropic
    organization, one to a refused one), and a third Anthropic organization, still checking. A reset keeps the
    sessions: no one is signed out. No page lacks its endpoint: the fake's one gap, `GET /v1/info`, isn't called by
    the pages, and step D's route check will cover it.
- **D, the fake in sync with the real angband-api**, three checks in `make web`, so in CI:
  - **Its routes:** the fake serves angband-api's endpoints through `AngbandApi`'s own Tapir definitions, which
    `AngbandApiContractSpec` checks against `api/openapi.yaml`. A test adds that the fake implements every endpoint
    in the spec, so a new one fails the build until the fake answers it.
  - **Its answers:** while the specs run, every answer the fake sends is validated against `api/openapi.yaml`'s
    schema for that path and status, with an OpenAPI validator on the JVM. A field renamed, or a state added, in the
    real API breaks the build.
  - **Its errors:** each refusal carries a code and status `api/openapi.yaml` lists for it. Where the Go API's own
    tests assert a message, the fake gives the same words.
  - *D done 2026-12-23, as planned, but:*
    - **Routes:** the fake must answer every endpoint the web UI calls (`AngbandApi.all`), not every one in the
      contract: the five the web UI doesn't call (the command line's login, sign-up, turning a sign-up down, an
      agent's check) are listed in `FakeContractSpec`, and a new operation fails it until it's one or the other.
      The fake gained `GET /v1/info`.
    - **Answers:** `ContractCheck` (swagger-request-validator) checks each JSON answer under /v1, in every spec and in
      development; one that disagrees becomes a 500 saying why. Streams (Server-Sent Events, outputs, `exec`) aren't
      checked, but every problem the fake makes must pair a status and a code the contract lists.
    - **Errors:** a problem's code must be one the contract lists for its status. The Go tests' messages aren't
      copied: the code is the contract, the words are for people.
    - **What it found:** the fake answered every problem with HTTP 400 (our client's endpoints declare no status);
      `Me` lacked `federated`, `User` and `DeclaredRepository` `createdAt` (both now read, `createdAt` optional
      since the web UI doesn't use it); a refused grant was `403 refused`, a code the contract doesn't have, where
      angband-api says `409 conflict`.
- **E, docs and CI:**
  - `web/README.md`'s "Developing" section and `AGENTS.md`'s dev-mode line;
  - `make web` builds the image too, to keep it from rotting. Compose itself isn't run in CI.
  - *E done 2026-12-23, as planned, but:* the docs came with B, C and D. CI's web job builds the fake's image
    (`make web-fake-image`, after `make web-image`) rather than `make web` doing it, and checks that
    `docker-compose.yml` reads (`docker compose config`). **The plan is done.**

**Wiremap:** no change. The fake is a development tool, outside the deployed topology (`deploy/charts/angband`).

## Safety, step by step

| After | What could go wrong, and what stops it |
|-------|----------------------------------------|
| A | The specs lose their fake: they run against the same code, moved, and `make web` runs them |
| B | A real credential in compose: there is none, since the fake's accounts and tokens are made up, and its ports bind to 127.0.0.1 only |
| C | Scenarios that break the specs: the specs keep `default`, as today |
| D | The fake drifting from the real API: the three checks fail `make web` until the fake follows `api/openapi.yaml` |
