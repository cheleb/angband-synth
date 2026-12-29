# Agent images in their own repository, `angband-harnesses`

**Status: accepted (2026-12-28); steps 2 to 6 done the same day** (angband-harnesses #9 and #10; #383, live on OrbStack: [installation.md](../docs/installation.md), parts AG and AH). **Step 7 too, then 18c (2026-12-29).** It replaces step 18b of [antigravity-harness.md](antigravity-harness.md).

**Goal:** one image per harness, with or without Orca, from one definition of each part. Today the contract, `gh` and `claude` are
installed twice, here (`images/agent`) and in `angband-orca`, whose `claude` lacks the first-run wrapper (#261).

**Why the harness goes last:** harnesses release every few days, and Orca's layers are the heavy ones (JDK, sbt, dependencies). An update
then replaces one layer, and a new harness is one recipe, whatever is under it.

## Decisions

- `cheleb/angband-orca` is renamed `angband-harnesses`: its history, CI, smoke tests and flows stay.
- Two bases: `angband-agent-base` (Debian, the contract, git, gh) and `angband-agent-orca-base` (Azul's JDK image, the same contract, plus sbt, scala-cli, Orca).
- One install script writes the contract, git and gh into both bases.
- The harness is always the last layer: `angband-agent-claude`, `angband-agent-claude-orca`, then the same for `antigravity` and `opencode`.
- `angband-synth` keeps the contract, `angband check`, profiles, credentials and hosts. The new repository never lists a host or a secret.
- Only the bases are published, for amd64 and arm64. Images with `claude` or `agy` are built by each operator, on their machine: publishing them would be redistributing someone else's program.
- No private registry for now. It is needed once a cluster can't see the images of the machine that builds them: it comes with the cloud installs (7e, postponed).

## Steps, each its own pull request

1. **Plan:** this file as `plans/agent-images.md` in `angband-synth`, with 18b in `antigravity-harness.md` pointing to it.
2. **Rename,** by hand in GitHub's settings. Then its CI and Renovate, and the links in `angband-synth`. No repository declared on OrbStack uses the old name.
3. **Base and `claude`,** next to today's Orca image: the script and the `claude` wrapper come from `images/agent`. A smoke test per image; Renovate for versions and checksums.
4. **Orca on the shared contract:** Azul's image stays the parent. `claude` goes last, with the first-run wrapper it lacks today. `HOME` stays `/workspace/home`.
5. **`angband-synth` switches:** OrbStack's values name `angband-agent-claude`; the `orca` profile's image is changed by hand on the web page. The test image and its `broken-*` variants build on the published base, pinned by digest. The rest of `images/agent` and `make agent-image` go.
6. **`harness` in profiles:** an agent gets its harness's credentials only. No `harness` means `claude`, so existing profiles don't change. CRD, API, CLI and web UI. Its plan: [profile-harness.md](profile-harness.md).
7. **`agy`:** its recipe, its wrapper (`modelProvider`), and `play.googleapis.com` at 127.0.0.1 in agents' pods (those of a harness other than `claude`). *Done 2026-12-28: angband-harnesses #11, and the pull request that adds this line.* Then 18c, personal keys. OpenCode follows as step 19.

## Checks

- Steps 3 and 4: `angband check` passes on each image, and today's Orca smoke tests pass unchanged. Bumping a harness rebuilds its last layer only.
- Step 5, on OrbStack: a new `claude` agent works, and a labelled Orca run opens its pull request. Recorded in `docs/installation.md`.
- Step 6, end to end: a `claude` agent starts with no Gemini key, and its grant has no Gemini secret.

## Risks and costs

- Keeping Azul's image as a parent protects Orca's trust store and offline dependencies, which depend on its JDK. In exchange:
  - about 250 MB more on disk, as the two bases share a script, not layers;
  - two parent images to keep up to date, and a fix to git or gh rebuilds both bases;
  - the bases can drift apart. Today both have Debian trixie, git 2.47.3 and gh 2.108.0; CI fails if their Debian releases differ;
  - Azul decides when its image moves to a new Debian or JDK build.
- A contract change takes two pull requests: `angband-synth` accepts both versions first, then the images move.
- Rollback until step 5 is merged: the current images stay usable, as nothing `angband-synth` runs has changed.
