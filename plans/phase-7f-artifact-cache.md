# Phase 7f: a shared artifact cache

**Status: done (2026-12-07).** Decided 2026-12-05, every proposal accepted. Part of [`plans/phase-7-next.md`](phase-7-next.md). Wanted as soon as possible:
before Orca builds real Scala repositories in agents.

## Goal

Agents build Scala and Java repositories. Their tools (coursier, sbt, scala-cli, Maven, Gradle) download from Maven
Central. Each artifact should be **downloaded from the internet once for the whole cluster**, not once per agent, so
that a fleet of agents doesn't hammer Maven Central. A person must be able to **browse the cache and wipe paths** in it.

Without changing how the build tools are configured, and **without a path from one agent to another**.

**`angband-cache` is the default.** As an **opt-in**, the cache can be **replaced by a corporate repository manager** (Nexus, Artifactory) by configuration alone,
including managers that **require credentials**, as many companies enforce. The agent never sees those credentials.

## What exists today (checked 2026-12-05)

- **Agents can't build yet:** the default profile `repo-rw` allows `github.com`, `api.github.com` and
  `api.anthropic.com` only. No Maven host is among the providers.
- **Each long-lived agent already keeps its own caches** (`~/.cache/coursier`, `~/.m2`, `~/.ivy2`) under `HOME`, on its
  workspace volume, so a warm agent doesn't download twice. Different agents do.
- **The gateway can send an allowed host somewhere else than the internet:** the e2e tests route every provider to a
  fake upstream (`testUpstreams`, `deploy/charts/angband/templates/routing.yaml`). The client still sees the real
  name, with a certificate from Angband's CA.
- **angband-authz already sets request headers** on the way out: its answer to the gateway carries headers that
  overwrite the agent's (`internal/authz/server.go`, `OVERWRITE_IF_EXISTS_OR_ADD`). That's how placeholders become
  secrets today. A secret in the catalog has a placeholder, hosts and surfaces (`internal/authz/policy.go`).
- **The gateway may reach any public address on 443** (NetworkPolicy, minus `cluster.nonPublicCIDRs`). A corporate
  manager on a private network is outside that today.
- **One exit to the internet:** angband-authz has no internet access; its token calls leave through the gateway's
  **pass-through listener** (port 8444, by SNI, named hosts only, phase 8b).
- **The rejected alternative, a shared volume** (as in the Sandcat POC, with a Docker volume across sandboxes): every
  agent writing into one `~/.m2` or coursier cache lets a prompt-injected agent replace a jar that other agents, on other
  repositories with other grants, then run. Neither Maven nor coursier re-checks what's already in the local cache. A
  volume shared between pods also needs shared-filesystem storage (NFS, CephFS, EFS), which not every cluster has
  (phase 7, decision 11).

## The design

```
agent ── https://repo1.maven.org/maven2/… ──▶ gateway :443  (TLS ends, angband-authz checks the grant)
                                               └─ http ──▶ angband-cache :8080  (hit: served from disk)
                                                              └─ miss ──▶ gateway :8444 (pass-through, SNI) ──▶ repo1.maven.org
person ── angband cache ls / rm ──▶ API server (services/proxy, RBAC) ──▶ angband-cache :8081 (admin API)
```

Or, with a corporate repository manager instead (decisions 12 and 13), and no `angband-cache` deployed:

```
agent ── https://repo1.maven.org/maven2/… ──▶ gateway :443  (angband-authz checks the grant, adds the manager's credential)
                                               └─ https, path rewritten ──▶ nexus.corp.example/repository/maven-central/…
```

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **How build tools find it** | **They don't need to.** A provider marked `cache: true` is routed by the gateway to `angband-cache` instead of the internet. The tools keep their default URLs (`https://repo1.maven.org/maven2`) and trust the gateway's CA as for any host. No mirror settings per tool, nothing in the images. |
| 2 | **Which hosts first** | Maven Central under both names (`repo1.maven.org` for coursier, sbt and scala-cli; `repo.maven.apache.org` for Maven and Gradle), and `repo.scala-sbt.org` (sbt plugins). Gradle's plugin portal, npm or PyPI later, when someone needs them: each is one provider line. |
| 3 | **Who may use it** | Unchanged: a host is reachable only if the agent's grant lists it (angband-authz, logged per agent). The default profile `repo-rw` gains the three hosts. These are public, read-only artifacts, and they're what building a repository needs. |
| 4 | **The cache itself** | **`angband-cache`, a small Go service in this repo** (`cmd/angband-cache`), generic: an HTTP caching reverse proxy keyed by host and path, with no knowledge of Maven's format beyond the expiry rules below. A generic nginx (`proxy_cache`) can't list its cache or remove a prefix without paid or third-party modules, and the admin API is a requirement. Its image is built and published like angband-authz's (GHCR, amd64 and arm64): it's our code, so there's no redistribution question. |
| 5 | **What it caches** | `GET` and `HEAD` only. Status 200 is kept; 404 is kept for **10 minutes**: coursier and sbt probe several paths per artifact, and missing ones are most of the upstream load. **Expiry by path:** `maven-metadata.xml` (and its checksums), and any path under a `-SNAPSHOT` version: 10 minutes. Everything else: never, since releases on Maven Central are immutable. The rules are values, per host. Concurrent misses for one path become one upstream request. |
| 6 | **Private content stays out of `angband-cache`** | A request carrying `Authorization` or a cookie is **refused** (403, logged), never forwarded or cached. `angband-cache` serves public repositories only, so one agent's credentials can't fill it with content another agent then reads. Repositories that need credentials go through a manager (decisions 12 and 13), which keeps its own access rules. |
| 7 | **Where it downloads from** | Through the gateway's **pass-through listener** (8444), by SNI, as angband-authz's token calls do. Cached hosts are added to the listener's named hosts. The cache verifies the real host's certificate against the public CAs (it's platform code, not an agent). The cache has no internet access of its own (NetworkPolicy), so the gateway stays the only exit. |
| 8 | **Storage** | **One replica, one ReadWriteOnce volume** (`cache.size`, default 20Gi; 50Gi until 2026-12-06), which works on any vendor. When it's full, the least recently used entries go first (`cache.maxBytes`). If the cache pod is down, cached hosts fail for agents (503): it's a build dependency, not a security control. Alerts on its availability and fill level, like angband-authz's. |
| 9 | **The admin API** | On a separate port (8081), never routed by the gateway: <br>• `GET /entries?prefix=<host>/<path>`: path, size, when cached, last used, expiry; <br>• `DELETE /entries?prefix=…`: removes one path, or everything under a prefix; <br>• `GET /stats`: size, entries, hits, misses, upstream bytes. <br>**People reach it through the API server's service proxy**, so Kubernetes RBAC decides who may: a new Role **`angband-cache-admin`** (egress namespace; `services/proxy` on `angband-cache`, `get` to browse, `delete` to wipe), bound to nobody, like the CLI's Roles. The NetworkPolicy admits 8081 from the API server only. |
| 10 | **The CLI** | `angband cache ls [<host>/<prefix>]`, `angband cache rm <host>/<path>` (a prefix asks for confirmation unless `--yes`), and `angband cache stats`. |
| 11 | **Telemetry** | OTLP, like angband-authz: hits, misses, upstream bytes and latency, refusals, evictions, and the fill level. No path in metrics labels; paths appear in logs only. |
| 12 | **The backend is configuration; `angband-cache` by default** | `cache: true` means **`angband-cache`** (decisions 4–8): that's what the chart ships and what every cluster gets unless someone opts out. A **corporate manager is an opt-in**, per host: <br>`cache: {backend: external, url: https://nexus.corp.example/repository/maven-central/, caConfigMap: corp-ca, credential: NEXUS_READ}`. <br>With `external`, the gateway rewrites the authority and the path prefix (`/maven2/` → the URL's path) and opens TLS to the manager, verified against `caConfigMap` (or the public CAs). That uses stable Istio only: a VirtualService rewrite, a ServiceEntry and a DestinationRule. `angband-cache` isn't deployed when no host uses it. A manager on a private network goes in a new value, `cache.externalCIDRs`, which the gateway's NetworkPolicy admits on 443 despite `nonPublicCIDRs`. Each mirrored host maps to its own manager repository (`repo.scala-sbt.org` → an Ivy-layout proxy repository). The build tools still change nothing. |
| 13 | **Credentials for the manager** | **angband-authz adds them; the agent never sees them.** A new kind of catalog secret: no placeholder, but **`inject: {header: Authorization, scheme: basic}`** (or `bearer`), for the manager's host. For a request to a host whose backend has a `credential`, angband-authz checks the grant as usual, then sets the header from the store's value, overwriting anything the agent sent. The value lives in the secret store like the others (`secretStore.keys`). <br>**One read-only account for the whole cluster** (a manager service account with read access to the mirrors only). Every agent whose grant lists the host reads what that account can read, so it must not reach company-private repositories unless every such agent may. The guide page says so. <br>The grant still decides per agent (decision 3); angband-authz logs the injection, never the value. |
| | **As built (step 2b, 2026-12-06)** | The manager's CA is a **Secret** (`caSecret`, key `ca.crt`): the gateway's DestinationRule takes a Secret (`credentialName`), not a ConfigMap. The provider has **no `credential` field**: the catalog's injected secret names its hosts, and the grant (the profile) says who gets it, as for every other secret. `pathPrefix` says what the URL replaces. |
| 14 | **Company-private libraries** | Out of scope here, and they already work: a repository that publishes to or reads from `nexus.corp.example` **directly** names that host as an ordinary provider, with the password as a placeholder in `settings.xml` or sbt's credentials file. The gateway swaps it inside Basic auth, as it does for git. |

## Steps

### 1. `angband-cache`
- The proxy (decisions 4–7), the LRU and expiry rules, single-flight misses, the admin API.
- angband-authz: the `inject` secret kind (decision 13): the catalog's validation, the header, the log line.
- Unit tests: hit and miss, 404 kept 10 minutes, metadata and snapshot expiry, `Authorization` refused and not
  cached, one upstream call for concurrent misses, eviction order, prefix delete.

### 2. The chart
- `cache: true` on providers: the gateway's route to `angband-cache`, the hosts added to the pass-through listener.
  The Deployment, Service, volume, NetworkPolicies (gateway → 8080; cache → the gateway's 8444; API server → 8081),
  the Role, alerts. The three hosts in `providers` and in `repo-rw`.
- `backend: external` (decision 12): the rewrite, ServiceEntry, DestinationRule with the corporate CA, the
  NetworkPolicy's `cache.externalCIDRs`, and no `angband-cache` objects when unused.
- Chart tests: the rendered routes, policies and Role.

### 3. The CLI
- `angband cache ls | rm | stats`, through `services/proxy`.

### 4. The tests
- **Stage 1** (the fake upstream serves a small Maven repository and counts requests):
  - two agents fetch the same artifact: the upstream sees **one** request;
  - `maven-metadata.xml` is fetched again after its expiry; a release artifact isn't;
  - a request with `Authorization` is refused, and nothing is cached;
  - an agent whose grant lacks the host is denied by angband-authz, and the cache sees nothing (the control: with the
    host, it works);
  - agents can't reach the cache's ports directly (NetworkPolicy), and the cache can't reach the internet except
    through 8444;
  - `cache rm` makes the next fetch go upstream again; without `angband-cache-admin`, `ls` and `rm` are refused;
  - the cache survives a restart (the volume);
  - **`backend: external`**: a fake repository manager, on a different host and path, with its own CA and **Basic auth
    required**. An agent fetches `https://repo1.maven.org/maven2/…` and gets the artifact; the manager sees the
    rewritten path and the injected credential. The agent's own `Authorization` header is overwritten. **The
    controls:** without `credential`, the manager answers 401; the agent's environment and files hold no value of the
    credential; an agent whose grant lacks the host is denied before anything is injected.
- **As built (stage 1):** T89–T96 in `test/e2e/phase7f_test.go`. The restart is T93's (its new rules restart the pod).
  The cache's own NetworkPolicy is T92. A test control: with every entry expiring at once, T89 fails.
- **Stage 2** (OrbStack, real Maven Central): `coursier fetch` of a real library in two agents, with one download in the
  cache's log, then an Orca flow building a Scala repository.
- **As built (stage 2):** its own plan, [`phase-7f-stage-2.md`](phase-7f-stage-2.md). T98 in `make e2e-real`: two agents
  `curl` one real jar from Maven Central, one miss and one hit. By hand: sbt, scala-cli, cs and Maven's wrapper in an
  Orca agent; the same builds in a second agent were cache hits only.

### 5. Docs
- A guide page on the cache (the design, the expiry rules, the admin API and its Role), the cheatsheet, the lessons.

## Done when

- [x] Agents build Scala and Java repositories with their tools' default settings, through the gateway (stage 2: sbt,
      scala-cli, cs, Maven's wrapper).
- [x] An artifact is downloaded from the internet once for the cluster (tested with the fake upstream: T89; and seen on
      Maven Central in stage 2: T98).
- [x] People with `angband-cache-admin` can browse and wipe paths; others can't (T94).
- [x] No agent can write into what another agent reads, and the gateway is still the only exit (agents only read the
      cache: T90; NetworkPolicy: T92).
- [x] Switching a host to a corporate manager that requires credentials is a values change only, and agents never
      see the credential (T95).
