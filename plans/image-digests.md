# Image digests: a PR when CI publishes, or the tag

**Status: built (2026-12-09), the "done when" to check at the next change to one of the images.** Decided the same day, every proposal accepted; decision 7 changed in step 3 (below). Asked for after 7d: a restart of angband-controller pulled the previous `master`
image because CI hadn't published the new one yet.

## Goal

An environment chooses, per image, how its Angband images follow `master`:

- **digest** (pinned): after CI publishes a new image, it opens a PR that writes the image's digest into that
  environment's values. Merging the PR changes the Deployment's spec, so ArgoCD rolls it out by itself, and only
  once the image exists. What runs is what git says.
- **tag** (as today): the values keep `tag: master` and no digest. A merged change reaches the cluster at the next
  restart, done by hand **after** CI has published (the cheatsheet says how).

The images: **angband-authz, angband-controller and angband-cache**, the three CI publishes as `master`.

## What exists (checked 2026-12-09)

- **The chart already has the switch.** Each image has `repository`, `tag: master` and `digest: ""`: a digest, when
  set, wins over the tag (`repository@digest`). No values file sets one today.
- **CI rebuilds every image on every push to master**, even documentation only (the `changes` job answers
  `code=true` for any push), and pushes `:master` and `:<sha>`. Each image carries its commit as a label
  (`REVISION`), so **every build has a new digest**, even with the same code.
- **That makes a loop:** a digest PR merged → a push → a rebuild → a new digest → another PR, forever. It has to be
  broken first (decision 2).
- **A PR opened with `GITHUB_TOKEN` starts no workflow** (GitHub's rule against recursive runs), so the bot's PR would
  have no checks. **`workflow_dispatch` is the exception:** a dispatch made with `GITHUB_TOKEN` does start a run.
- **`master` has no branch protection:** no check is required today. `e2e` is meant to become one (after a week of
  green, from about 2026-12-11), so the bot's PR must get its checks.
- **On OrbStack**, angband-authz and angband-controller use `pullPolicy: Always`; ArgoCD follows `master`.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **Which images** | angband-authz, angband-controller **and angband-cache**: the three `master` images. The e2e images (local tags) and the agent images (built on your machine) are out. |
| 2 | **Break the loop: build only what changed** | On a push to master, CI rebuilds an image **only when its inputs changed** since the previous push (`git diff` between `github.event.before` and the pushed commit): `go.mod`, `go.sum`, `api/`, `internal/`, `cmd/<image>/`, `images/<image>/`. A digest PR touches only `deploy/values/`: no build, no new digest, no PR. The weekly schedule and a manual run still build everything. |
| 3 | **Who opts in, per image** | A values file opts an image in by **pinning it once** (a non-empty `digest`). The bot updates only the digests that are already set: an environment, or an image, left on `digest: ""` stays on the tag, untouched. OrbStack opts in for all three in step 3. |
| 4 | **The PR** | One job, `digests`, after the images are pushed on master. It reads each pushed image's digest (`build-push-action`'s output: the multi-arch index), writes it with `yq` into each opted-in values file, and opens or updates **one PR** on a fixed branch, `bot/image-digests`, force-pushed. A second push before the merge replaces the PR's content: one pending PR at most, always the latest. Its body lists the old and new digest of each image, the commits since the last pinned one, and the CI run. No change, no PR. |
| 5 | **Its checks** | The job opens the PR with `GITHUB_TOKEN`, then **dispatches CI on the bot's branch** (`gh workflow run ci.yml --ref bot/image-digests`; CI gains `workflow_dispatch:`). The run's checks attach to the PR's commit, so a required check can pass. A dispatched run never pushes images (that's `push` only). **Rejected:** a personal token or another App just to open PRs, a credential to keep for no gain. |
| 6 | **Merging** | **By you**, as every PR here. Auto-merge can come later, as a repository setting, once the checks are required: nothing in this plan depends on it. |
| 7 | **The first pin** | Step 3 writes OrbStack's current digests by hand (what runs now), so the opt-in starts from a known state, not from the next build. |
| 8 | **The tag, documented** | Guide page 9 and the cheatsheet: the two modes, how to switch (set or empty a digest), and for the tag, the restart **after** CI has published: `gh run watch` on master's run, then `kubectl rollout restart`. |

## Steps

1. **CI: build only what changed** (decision 2). The `changes` job gains one output per image, computed on push from
   the diff, `true` for the schedule and a dispatch. Each build step is conditional on its image. Checked with a
   documentation-only push (nothing built) and a push changing `cmd/angband-controller` (only it built).
2. **CI: the `digests` job** (decisions 4–5) and `workflow_dispatch:` on CI. A dry run on a branch first (it prints
   the PR it would open).
3. **OrbStack opts in** (decision 7): the three digests in `deploy/values/orbstack.yaml`, from GHCR's current
   `master`. ArgoCD then runs exactly those; the pods restart once.
4. **Docs** (decision 8), and the lessons in `docs/learnings.md`.

Steps 1–2 in one PR, 3 and 4 in another.

*As built (steps 1–2):* the `changes` job says, per image, whether its inputs changed (a pull request's files; on a
push, `compare` between the previous and the pushed commit; on a dispatch, the branch against master; the schedule,
a new branch or an unreadable or 300-file list build all). Each build step runs only for its image and exposes its
digest. The `digests` job runs `scripts/image-digests.sh` (also `--dry-run` locally): only the images built, and in
each values file only those it already pins; the branch rebuilt from master each time, force-pushed; the PR created
or its body updated; CI dispatched on the branch. Tested: the selection shell against eight cases (a docs-only or a
values-only push builds nothing; a command's change builds its image; `internal/` all three; a new branch, the
schedule all), and the script's dry run (pinned and changed; not pinned; same digest; a bad digest).

*Fixed on 2027-01-01:* the job starts from the latest `master`, not its run's commit (a digest PR merged meanwhile made the next one conflict),
and the branch keeps the digests already waiting in an open PR: a run that built only the web UI dropped them. `master` wins where it has
changed a digest since, and an image built from an older commit than the pinned one is left out (`test/chart/digestpr_test.go`).

*Refined after #86* (whose `internal/agent` and `internal/controller` change rebuilt all three images, so the bot
pinned two new digests for unchanged binaries): an image's Go inputs are now the module's packages its command
imports (`go list -deps ./cmd/angband-<image>`, at the checked-out commit), by directory, test files and Markdown
aside: `scripts/image-changed.sh`, which the `changes` job runs per image. On #86's files: controller only.

*As built (steps 3–4):* **decision 7 changed, by your choice:** what ran on OrbStack was older than master's code
(angband-authz and angband-cache hadn't restarted since several merges: the problem this plan solves), so the first
pin is GHCR's current `master` for all three, and the merge rolls them out once. **The script writes in place:** `yq
-i` reformatted the whole values file (blank lines, list indentation, comment spacing), so `yq` only reads, and the
old digest is replaced by the new one where it stands; a test (`--files-only`) changed exactly one line. Docs: page 9
("Our images: by digest, or by tag") and the cheatsheet.

*Refined after #102* (the digest PR whose dispatched run ran everything, e2e included, for one changed digest): a
change to values files only (`deploy/values/*.yaml`, but `e2e.yaml`, which the e2e job installs) runs the chart job
alone, which lints, renders and validates every values file, and its alerts. A dispatch is now classified like a pull
request, its branch against master; a dispatch on master still runs everything.

## Done when

- [x] A merge that changes angband-controller's code ends, with no command, in a PR updating its digest in
      OrbStack's values; that PR's checks run; merging it rolls the controller out, with the new image. #86's merge
      (run 48296451735) opened #90, once the repository allowed Actions to create PRs (its first attempt was refused:
      page 9); #90's dispatched run checked it; merged, OrbStack runs the three new digests, and #90's own merge built
      nothing (run 48303120174).
- [x] A documentation-only merge, and the digest PR's own merge, build no image and open no PR: #81's merge (CI, a
      script, plans) and #82's (values, docs: like a digest PR's) skipped all three builds and the `digests` job (runs
      48231893792, 48237545320).
- [ ] An image left on its tag isn't touched by the bot, and still follows `master` at a restart. Half seen: #90
      changed only `deploy/values/orbstack.yaml`; the chart's defaults and e2e's values, on tags, were left as they
      were. The restart isn't checked yet.
- [ ] Two merges before the digest PR is merged leave one PR, with the latest digests.

## Not in this plan

- Auto-merge (decision 6), Renovate for our own images, and signing or verifying images (cosign): later, if wanted.
- Digests for the upstream images in the chart's prerequisites (Istio, cert-manager, OpenBao): they're pinned by
  version, by their own charts.
