# AGENTS.md - Angband Mairon Console

Full-stack Scala 3 application: ZIO + Tapir server, Scala.js client, one sbt build. Base package: `dev.cheleb.angband.web`.

## Build & test

| Command | Description |
|---|---|
| `sbt compile` | Compile all modules |
| `sbt test` | Run all tests |
| `sbt server/test` | Server tests only |
| `sbt "server/testOnly dev.cheleb.angband.web.SomeSpec"` | A single suite |
| `sbt client/fastLinkJS` | Link the Scala.js client |
| `sbt scalafmtAll` / `sbt scalafmtCheckAll` | Format / check formatting |
| `sbt scalafix` | OrganizeImports, RemoveUnused |
| `./init.sh` | Generate `scripts-managed/` (sbt-fullstack-js) and install node modules |

Dev mode: `./scripts-managed/serverRun.sh`, `./scripts-managed/npmDev.sh`, `./scripts-managed/fastLink.sh` (Vite on :5173, server on :8080, Swagger on :8080/docs).
PostgreSQL: `make web-db` at the repository's root. The adapters' tests need `TEST_DATABASE_URL` (it prints it); without it they are skipped, except in CI, where they fail.
Before pushing: `make web` at the root, as CI does.

## Modules (sbt ids)

| sbt id | Folder | Content |
|---|---|---|
| `domain` (`domainJVM`, `domainJS`) | `modules/domain` | Pure domain model, cross-compiled |
| `shared` (`sharedJVM`, `sharedJS`) | `modules/shared` | Tapir endpoint definitions, views (JSON), errors |
| `domainBackend` | `modules/backend/domain` | Ports: traits implemented by adapters |
| `persistenceMagnum` | `modules/backend/persistence/magnum` | ZIO-Magnum adapters |
| `angbandApi` | `modules/backend/angband-api` | Our client's endpoints of angband-api, checked against `../api/openapi.yaml` |
| `server` | `modules/backend/server` | Controllers, services, config, `Main.scala` |
| `client` | `modules/client` | Scala.js app, bundled by Vite |

All versions and dependencies live in `project/Dependencies.scala`.

## Code style

- Scala 3, significant indentation, `end` markers for long blocks. Max line width 120.
- Dependency injection with ZLayer: `trait FooService`, `class FooServiceLive private (...)`, `object FooServiceLive { val layer = ZLayer.derive[FooServiceLive] }`.
- JSON with zio-json (`derives JsonCodec`), Tapir schemas with `derives Schema`.
- Entity <-> domain mapping with Chimney (`transformInto[...]`).
- Only comment non-obvious code.

## Recipes

### Add an endpoint

1. Declare it in `shared` (`object FooEndpoint extends BaseEndpoint`), starting from `baseEndpoint`. No security input in `shared`: the session is a cookie the page's scripts can't read.
2. Implement it in the server: `class FooController private (...) extends BaseController[ZioStreams]`, with `serverLogic` / `zServerLogic`. An endpoint that needs a session declares the cookie here, on the server.
3. Register the controller in `http/HttpApi.scala` (`makeControllers`), and provide the layers it needs in `resolvedEndpoints`.
4. Call it from the client: `FooEndpoint.bar(payload).emit(eventBus)` (imports `dev.cheleb.ziotapir.*` and `dev.cheleb.ziotapir.laminar.*`).
5. Map new exceptions to HTTP status codes in `shared/.../domain/errors/HttpError.scala`.

### Call another operation of angband-api

`../api/openapi.yaml` is the source of truth. Nothing is generated from it here.

1. Write the Tapir endpoint and its types in `AngbandApi.scala`, and **add it to `AngbandApi.all`**: only what is there is checked.
2. Run `sbt angbandApi/test`. `AngbandApiContractSpec` compares our endpoints with the file: paths, parameters, statuses, and each field we send or read.
3. Keep a type that may grow (a status, a code, a login method) as text, so that a new value stays readable.
4. A construct the check doesn't know is reported, never ignored: teach it to `Contract.scala`, with a case in `ContractSpec`.

### Add a table

1. New Flyway migration: `modules/backend/server/src/main/resources/db/migration/V00N__description.sql`.
2. Domain model in `modules/domain`, port (trait) in `modules/backend/domain`.
3. Entities (`@Table(PostgresDbType, SqlNameMapper.CamelToSnakeCase)`, `derives DbCodec`) and adapter in `modules/backend/persistence/magnum`, exposed as `val layer`.
4. Provide the adapter layer in `HttpApi.resolvedEndpoints`.

### Add a page

1. Create a Laminar component (`object FooPage { def apply(): HtmlElement = ... }`) under `modules/client/src/main/scala/dev/cheleb/angband/web/app`.
2. Add its path to `Pages` (`shared`): the server answers those paths, and only those, with `index.html`. Then add the route in `app/Router.scala`; link to it with `a(href := "/foo", ...)`.
3. A page for someone logged in reads `Session.account` (see `auth/ProfilePage.scala`).
