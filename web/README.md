# Angband Mairon Console

Angband's web UI, the `angband-web` module: ZIO and Tapir on the JVM, Scala.js in the browser, one sbt build.
The plan: [`plans/phase-8-api-and-web.md`](../plans/phase-8-api-and-web.md), step 8.

**Today** the pages are there, but logging in and registering don't work yet: their buttons are disabled until step 8c.
Nothing deploys it yet either (step 8d).

## How it fits

- The browser talks only to this server, never to angband-api.
- angband-api decides who may do what. This module's database holds registrations, never an access right.
- The browser's endpoints are declared once, in `shared`, and compiled into both sides.
- The endpoints of angband-api are written by hand, and a test checks them against [`api/openapi.yaml`](../api/openapi.yaml).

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

```bash
./init.sh                            # once: generates scripts-managed/, installs the node modules
make -C .. web-db                    # PostgreSQL, on 127.0.0.1:5432
./scripts-managed/serverRun.sh       # the server, restarted on change (http://localhost:8080)
./scripts-managed/npmDev.sh          # Vite (http://localhost:5173)
./scripts-managed/fastLink.sh        # recompiles the client on change
```

Open http://localhost:5173: Vite forwards `/api` to the server. The endpoints' documentation is at http://localhost:8080/docs.

From the repository's root, what CI runs:

| Command | What it does |
|---|---|
| `make web` | Format check, compile, tests, the pages' production build, and the image's content |
| `make web-image` | The image, from [`images/angband-web`](../images/angband-web/Dockerfile) |
| `make web-vuln` | Known vulnerabilities in the Scala, Java and npm packages (needs osv-scanner) |

The database's tests run when `TEST_DATABASE_URL` is set; `make web-db` prints the line to copy.

## Configuration

`modules/backend/server/src/main/resources/application.conf`, from environment variables:

| Variable | Default |
|---|---|
| `SERVER_PORT` | `8080` |
| `SERVER_DOCS` | `false`; `true` serves `/docs` |
| `DATABASE_JDBC_URL` | `jdbc:postgresql://localhost:5432/angband_web` |
| `DATABASE_USER`, `DATABASE_PASSWORD` | none: without them the server doesn't start |

The development server gets its own values from `build.sbt`.
