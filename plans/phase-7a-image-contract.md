# Phase 7a: the agent image contract

**Status: done (2026-12-05):** #36 (the image), #39 (the contract in the CLI, `angband check`), #40 (stage 2 refuses to run while ArgoCD auto-syncs). Every proposal was accepted; the start-up hook stays an open question. Part of [`plans/phase-7-next.md`](phase-7-next.md) (decisions 3, 5 and 11).

## Goal

Any agent image, whether ours or `angband-orca`'s, works with Angband if it follows a **written, versioned contract**,
and a test says whether it does. Our own image leaves the frozen `spike/` for `images/agent/`, on Debian slim, built for
amd64 and arm64.

## What exists today (checked 2026-12-05)

- **Three images, and two of them are copies:**
  - `spike/secret-injection/images/agent`: Alpine 3.22, `curl`, `git`, `gh`, Node and `claude` (pinned through npm),
    `ripgrep`, and probes (`dig`, `ssh`). It is built by hand on OrbStack as `angband-spike/agent:dev`, which
    `deploy/values/orbstack.yaml` and `test/e2e/env_test.go` (stage 2) name.
  - `images/angband-e2e-agent`: the same without `claude`, plus test probes (`nc`, `openssl`, `jq`). It is built in CI
    for amd64 only and loaded into kind.
- **The contract exists only as code**, in `internal/agent/objects.go`. Phase 7's plan lists it: UID 10001, read-only
  root, `sh`, `mkdir` and `sleep`, `/workspace` and `/tmp` writable, the CA at `/etc/angband/ca.crt` named by four
  variables, and `git`.
- **Versions:** the ConfigMap's format has a version (`ConfigVersion = 1`), checked by the CLI. The image has none.
- **Multi-arch:** CI already builds `angband-authz` for amd64 and arm64. The agent images aren't.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **What the contract says (version 1)** | What the pod already asks of the image: <br>• it runs as UID and GID 10001; <br>• `sh`, `mkdir` and `sleep` are present, and the pod's command replaces the image's entrypoint; <br>• it needs nothing writable outside `/workspace` (with `HOME=/workspace/home`) and `/tmp`; <br>• `git` is present; <br>• **every HTTPS client in the image trusts only the CA named by the environment** (`SSL_CERT_FILE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO`, Node through `NODE_OPTIONS=--use-openssl-ca`), or is set up in the image to read `/etc/angband/ca.crt`. A client that can't be made to (a JVM without a truststore) is the image's problem, and the contract says so; <br>• its tools accept placeholders as credentials and send them in headers; <br>• it declares the contract version it follows (decision 2). <br>**Not in the contract:** which harnesses, which tools beyond `git`, the base distribution, and the architecture. |
| 2 | **How an image declares its version** | **A file in the image, `/usr/share/angband/contract`, holding `1`**, plus the OCI label `io.angband.contract=1` for people and registries. The CLI reads the **file**, through `exec`, once the pod is running and before cloning. A label can't be read without a registry client, its credentials, and a different path for local images (`imagePullPolicy: Never` on OrbStack and kind). A file works the same everywhere. `up` refuses an image without the file, or with a version it doesn't support, and says why. This **refines phase 7's decision 3**: the version is the CLI's to support, so it is not in the ConfigMap. **Changed at step 1:** the plan first said `/etc/angband/contract`, but the pod mounts the CA over the whole `/etc/angband` directory, which would hide any file the image puts there. |
| 3 | **How an image is checked** | **A new command, `angband check <agent>`**, that runs the contract's probes in a running agent and prints one line per rule: pass or fail, and why. The probes are a shell script built into the CLI and sent through `exec`, so they need only `sh`. Among them: `id`, `/` not writable, `$HOME` writable, `git --version`, the contract file, and **for each HTTPS client found** (`curl`, `git`, `gh`, `node`), a request to a gateway host that succeeds with the mounted CA and **fails when `SSL_CERT_FILE` names an empty bundle**, which proves the client uses the variable and not the system's bundle. **`angband-orca` tests its image with the released CLI's `check`**: the contract is tested the same way in both repositories, and the new command needs no extra rights. |
| 4 | **Proving the check catches mistakes** | Stage 1 runs `check` on the e2e agent (it passes), then on **broken agents**, each of which must fail on exactly its rule: no contract file, a version the CLI doesn't support, and a client using the system bundle. The broken agents are **targets of the same Dockerfile**, built in CI and loaded into kind, so no test pulls from the internet. A pod without `git` is covered by `up`'s own error. |
| 5 | **One Dockerfile, several targets** | `images/agent/Dockerfile` on `debian:trixie-slim`: <br>• **`base`**: the contract (user 10001, `git`, `gh`, `curl`, the contract file and label); <br>• **`e2e`**: `base` + the test probes (`nc`, `openssl`, `jq`, `dig`), with no `claude` (stage 1); <br>• **`claude`**: `e2e` + `claude`, pinned. **This is the image** (OrbStack, stage 2, and the chart's default once published). It is built on `e2e` because stage 2 runs the same probes; <br>• **`broken-*`**: decision 4's controls, used only by tests. <br>`images/angband-e2e-agent` goes, and the e2e image becomes a target of the real one: what stage 1 checks is what ships, minus `claude`. **Debian trixie.** **Found at step 1:** <br>• Debian's `gh` is 2.46 (2024), so `gh` comes from GitHub's apt repository, pinned, with GitHub's signing key kept in the repo; <br>• `claude` is now a **native binary**. npm only installs the build for the platform, so the image gets that one file from a `node:22` build stage, with no Node and no npm; <br>• **no target has a system CA bundle** (`ca-certificates` is purged with `dpkg`, which refuses rather than removing what depends on it), so a client ignoring `SSL_CERT_FILE` fails instead of trusting the public CAs. |
| 6 | **Architectures** | CI builds `base`, `claude` and `e2e` for **amd64 and arm64** (`docker buildx`, as for `angband-authz`) without pushing. The amd64 `e2e` target is loaded into kind. Running on arm64 is checked by hand on OrbStack, on an Apple Silicon Mac, and later on Kapsule's ARM pools (7e). |
| 7 | **Building it on OrbStack** | **`make agent-image`** builds the `claude` target as `angband/agent:dev`, for the machine's architecture. `deploy/values/orbstack.yaml` and `test/e2e/env_test.go` switch to that name. The spike's image stays in the frozen `spike/` for its own scripts. |
| 8 | **Pinning and updates** | The base by digest, `claude` by version (an `ARG` with a Renovate comment), and `gh` by version if it comes from GitHub's repository. Renovate opens the PRs, and stage 1 checks them. Debian's own packages follow the base digest. |
| 9 | **Publishing** | **Not in 7a** (phase 7, decision 5). CI builds the images and doesn't push them. |
| 10 | **The guide** | A new page, `docs/guide/10-agent-images.md`: the contract (decision 1), how to declare it (decision 2), how to check an image (`angband check`), the pitfalls (a JVM's truststore, a client with its own CA bundle, an entrypoint that matters), and how the contract changes: **a new version for any rule a valid image could break**, with the CLI supporting the previous version for at least one release. Also the cheatsheet and `docs/learnings.md`. |

## Open question: a start-up hook

**Not decided in 7a; settled when an image proves it needs one.**

The pod sets its own command, which **replaces the image's entrypoint**, so an image can't run any setup when it starts.
For most tools this doesn't matter: they read the CA through the environment. **A JVM does:** it can't use a PEM file such
as `/etc/angband/ca.crt` as its truststore, so one would have to be built from the CA **at run time**. It can't be built
into the image, because the CA is mounted per cluster and rotates.

- **If `angband-orca` shows that the JVM connects nowhere** (Orca resolved at build time and run offline, phase 7
  decision 2), no hook is needed, and the contract stays as it is.
- **If something in an image must connect from a JVM**, the contract gains a hook, as a new contract version:
  - the pod runs `/etc/angband/init` if the image provides one, before waiting;
  - it runs it again when the CA changes (the kubelet refreshes the mounted file within 1–2 minutes of a rotation);
  - `angband check` tests it.

  How to rerun it, whether by watching the file or through an agreed signal, is decided then.

`angband-orca`'s first plan records which case it is.

## What is where

| Piece | Where |
|---|---|
| The contract (the rules) | `docs/guide/10-agent-images.md` |
| The probes, the supported versions | `internal/agent` (`contract.go`), used by `up` and `check` |
| `angband check` | `cmd/angband` |
| The images | `images/agent/Dockerfile` (targets `base`, `claude`, `e2e`, `broken-*`) |
| The broken-image tests | `test/e2e` (stage 1) |

## Steps

### 1. The image
- `images/agent/Dockerfile` with its targets, on Debian trixie slim; `make agent-image`.
- Check by hand on OrbStack (arm64): `angband up` with the new image, `claude` through the gateway, then
  `docs/babystep.md` from start to finish.
- **Check:** phase 9 passes in stage 2 with `angband/agent:dev`.

### 2. The contract in the CLI
- `internal/agent/contract.go`: the supported versions and the probes. `up` reads `/usr/share/angband/contract` before cloning.
  `angband check <agent>`.
- Unit tests for the probes' output parsing.
- **Check:** `angband check` passes on OrbStack's agent and fails on a pod given a wrong `SSL_CERT_FILE` by hand.

### 3. CI and the tests
- CI builds the targets for amd64 and arm64; stage 1 uses the `e2e` target. `images/angband-e2e-agent` goes.
- Stage 1: `check` on the e2e agent, and on each broken agent (decision 4).
- **Check:** stage 1 green in CI; each broken agent fails on its own rule and on no other.

### 4. Docs
- The guide page, the cheatsheet, `docs/learnings.md`, `PLAN.md` (the layout's `images/agent/`).

## Done when

- [x] The contract is written down, version 1, and `up` refuses an image without it.
- [x] `angband check` passes on our image and fails on each broken image, on the right rule.
- [x] `images/agent/` builds for amd64 and arm64; phase 9 passes in both stages with it (stage 1 in CI, with T87 and T88; stage 2 on OrbStack, 2026-12-05, after #40).
- [x] `images/angband-e2e-agent` is gone, and the spike's image is no longer used outside `spike/`.
