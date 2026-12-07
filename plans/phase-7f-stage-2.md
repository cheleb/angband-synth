# Phase 7f, stage 2: real builds through the cache

**Status: decided (2026-12-07), every proposal accepted; steps 1–3 done.** The second half of [`plans/phase-7f-artifact-cache.md`](phase-7f-artifact-cache.md),
whose step 4 gives stage 2 one line: "`coursier fetch` of a real library in two agents, with one download in the
cache's log, then an Orca flow building a Scala repository". This plan spells it out. It spans both repositories:
the tools live in angband-orca's image, the checks in Angband.

## Goal

The two open boxes of 7f's "Done when":
- **Agents build Scala and Java repositories** with their tools' default settings, through the gateway.
- **An artifact is downloaded from the internet once for the cluster**: seen on the real Maven Central, not only the
  fake upstream.

Concretely: on OrbStack, an Orca agent builds and tests a real Scala project; a second agent's build downloads nothing
from the internet; and an Orca flow changes that project and opens a PR, its tests run as a gate.

## What exists (checked 2026-12-07)

- **The cache works on OrbStack:** `repo1.maven.org`, `repo.maven.apache.org` and `repo.scala-sbt.org` are cached
  hosts, in `repo-rw`'s and `orca`'s grants. An agent's `curl` of a real POM went through it (2026-12-07). Stage 1
  (T89–T96) tests it against the fake upstream.
- **Only angband-orca's image has a JVM.** Angband's own image (`images/agent`) doesn't, and stays so: Angband knows no
  harness or toolchain (phase 7, decision 2).
- **The Orca image is offline by design** (its plan 1, decision 4). The `scala-cli` wrapper adds `--offline`; the
  coursier cache (`/opt/orca/coursier`) is read-only. A dependency that isn't in the image fails at once. Online,
  coursier also fails: it wants a lock file in that read-only cache.
- **The native `scala-cli` ignores `JAVA_TOOL_OPTIONS`:** it downloads with its own TLS stack and must get Angband's trust
  store as `-D` options on its command line. Given them, it downloaded through the cache (2026-12-07).
- **The image has no `sbt`, no `cs`** (coursier's CLI), no Maven, no Gradle.
- **The workspace is 1 Gi** (`agents.workspace.size`), for the clone and `HOME`. A Scala build's caches (coursier,
  sbt's boot, `target/`) take several hundred MB per project. A profile can't change it, and the `angband-agents`
  ConfigMap is parsed strictly, so a new field needs a format version (lesson 19).
- **Agent pods set no CPU or memory requests or limits.**
- **The test repositories** `AngbandSpike/angband-spike` and `angband-spike-other` hold a README; the e2e tests push
  branches and open PRs there.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **Where the tools go** | **angband-orca's image**, the one with a JVM: **`sbt`** (its launcher script and jar, pinned, checksummed) and **`cs`** (coursier's native CLI, pinned, checksummed). `scala-cli` is there already. Maven runs through a project's own `mvnw` (the JDK is enough). **Gradle is out of scope:** its wrapper and plugins come from `services.gradle.org` and `plugins.gradle.org`, which aren't cached hosts. Angband's image is unchanged. |
| 2 | **Online, through the cache** | The image **stops forcing `--offline`** for builds. The versions stay pinned, so a run still doesn't change because something released. What a build downloads goes through the gateway and angband-cache, and appears in `angband logs`. |
| 3 | **Orca's own dependencies stay in the image** | **The image's cache becomes a read-only local repository,** listed before Maven Central (`COURSIER_REPOSITORIES`), and `COURSIER_CACHE` moves to `HOME`, writable. Orca and its built-in flows then resolve from the image, with no download. The coursier cache's layout under `https/repo1.maven.org/maven2/` is a Maven repository's. **To check first** (step 1): that coursier accepts it as a `file:` repository, checksums included. **If it doesn't:** the image's cache is copied to `HOME` on first use, which costs about its size per agent. |
| 4 | **Trust for native launchers** | **The wrappers for `scala-cli` and `cs` copy the `-D` options from `JAVA_TOOL_OPTIONS`** onto the native binary's command line. That's generic, with no path written in the image: Angband's environment stays the only source. `sbt` is a script that starts a JVM, which reads the variable itself. |
| 5 | **The workspace** | **A profile may set its workspace size** (`profiles.<name>.workspace.size`). That's a new field in `angband-agents`, so the ConfigMap's format goes to version 2, read by the CLI with version 1 still accepted. **The `orca` profile gets 10 Gi** on OrbStack. The default stays 1 Gi. |
| 6 | **CPU and memory** | **Not in this stage.** sbt wants about 1–2 GB; OrbStack doesn't limit pods. Requests and limits per profile belong with the production cluster (7e), where they matter. |
| 7 | **The Scala test repository** | **A new repository, `AngbandSpike/angband-scala`** (created by you, added to the App's installation and to the catalog's ceiling for `GITHUB_APP_*`). A small sbt project: Scala 3, one library dependency (cats), a munit test, and `.orca/settings.properties` naming `sbt test` as the test command and `sbt scalafmtCheck` as lint. The e2e test repositories keep their README only, so their tests don't change. |
| 8 | **Proof of "once for the cluster"** | **Automated, in stage 2 of the e2e suite (`make e2e-real`), with no JVM:** a new test, T98, has two agents `curl` the same real release jar from Maven Central. angband-cache's `/stats` shows one miss and one hit, and its log one `cached` line. The jar's name is fixed in the test. **By hand, with the tools** (step 5): two Orca agents build `angband-scala`, and the second build's requests to Maven hosts are all cache hits. |
| 9 | **"The JVM connects nowhere," revised** | Plan 1's proof was the offline image. Now: **a built-in Orca flow on a repository without dependencies makes no request to a Maven host** (angband-authz's log): the image's repository is enough. Builds of a project do go to Maven hosts, through the cache, which the grant allows. |

## Steps

1. **Check decision 3 locally** (no cluster): the image's cache as a `file:` repository, with `COURSIER_CACHE` in a fresh
   `HOME`. Orca starts and a built-in flow compiles, with `--network none`. If not, take the fallback and say so here.
2. **angband-orca (a PR there):**
   - the wrappers (no `--offline`; the trust options; `cs`);
   - `sbt` and `cs`;
   - `COURSIER_REPOSITORIES` and `COURSIER_CACHE`;
   - smoke tests: everything still works with no network, for Orca and the built-in flows; `sbt --version` and
     `cs --version`.
3. **Angband (a PR here):**
   - the profile's `workspace.size` (format version 2, unit tests for both versions);
   - `orca` at 10 Gi on OrbStack;
   - T98 (decision 8);
   - the catalog's ceiling gains `angband-scala`.
4. **The test repository:** you create `AngbandSpike/angband-scala` and add it to the App's installation. An agent pushes
   its first commit (decision 7).
5. **By hand on OrbStack:**
   - agent A: `sbt test` in `angband-scala`, then `scala-cli` and `cs fetch` of a library;
   - agent B, the same: every Maven request a cache hit (`angband cache stats`, the cache's log);
   - an Orca flow that changes `angband-scala` (a small function and its test), runs `sbt test` as its gate, and opens a
     PR;
   - decision 9's check;
   - `make e2e-real` with T98.
6. **Docs:**
   - angband-orca's README (building, the tools, trust for native launchers);
   - guide pages 10 and 11, and the cheatsheet;
   - this plan's "As built", 7f's "Done when", the lessons in both repositories.

## As built

- **Step 1:** decision 3 holds, no fallback needed. With the image's cache as a `file:` repository first in
  `COURSIER_REPOSITORIES`, with no network and a fresh `HOME`, Orca 0.2.1 starts and all five built-in flows compile;
  coursier reads the repository in place, and `HOME`'s cache stays empty. The control, without the variable, fails.
- **Step 2 ([angband-orca#5](https://github.com/cheleb/angband-orca/pull/5)):**
  - sbt 2.1.2 (its runner builds sbt 1 projects too: it downloads the version in `project/build.properties`) and cs
    2.1.27.
  - **Native launchers trust the CAs built into them,** not the image's empty Java trust store: a missing option goes
    unnoticed on a laptop. They also take Java options differently: scala-cli `-D…` before its command, cs `-J-D…`.
    `make trust` checks both with a trust store holding no CA (every download must fail on the certificate); it needs
    the network, so it runs apart from the offline smoke tests, in CI too.
  - The smoke test is `sbt --script-version`, not `sbt --version`: the latter boots sbt, which downloads.
  - Online on a laptop: `cs fetch`, `scala-cli` with a dependency and `sbt test` on a small project with cats and munit
    pass, leaving 248 MB in `HOME`.
- **Step 3:**
  - **The ConfigMap's format 2:** `profiles.<name>.workspace.size`. The CLI reads versions 1 and 2, and refuses the field
    in a version 1 ConfigMap. The size applies to agents created after it: a StatefulSet's volume template can't
    change.
  - **An older CLI refuses version 2** ("upgrade angband"): rebuild it before the chart reaches a cluster.
  - **T98 passed on OrbStack.** Its control, with the jar already cached, fails: no miss and no `cached` line. It
    deletes its one key, not the whole cache, which serves real agents on OrbStack. It checks at least one miss and one
    hit, since other agents may use the cache meanwhile, and exactly one `cached` line for its key.
  - **The catalog's ceiling** lists `angband-scala`. Apply it only once the repository is in the App's installation.

## Done when

- [ ] In an Orca agent, `sbt test`, `scala-cli` and `cs fetch` work through the gateway, with default settings.
- [ ] A second agent's build of the same project downloads nothing from the internet (cache hits only), and T98 passes in
      `make e2e-real`.
- [ ] An Orca flow builds and tests `angband-scala` and opens a PR.
- [ ] A built-in flow on a repository without dependencies makes no request to a Maven host.
- [ ] 7f's "Done when" boxes 1 and 2 are checked.
