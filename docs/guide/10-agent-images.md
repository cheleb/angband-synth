# 10. Agent images

Any image can run as an Angband agent if it follows the **agent image contract**. The contract is what the agent's pod
(`internal/agent`) asks of its image. [Ours](#our-images) follow it. So can any other, without Angband knowing what's inside it.

## The contract, version 2

| Rule | Why | Checked by `angband check` as |
|---|---|---|
| **It declares the version** in `/usr/share/angband/contract` (the number alone), plus the OCI label `io.angband.contract` | `up` reads the file before cloning, and refuses an image without it or with a version it doesn't support; a run's wrapper does the same, and exits 125 without cloning ([page 6](06-agents.md#runs)) | `contract` |
| **It names its harnesses** (from version 2): one entry each in `/usr/share/angband/harnesses/`, the harness's name, linked to its program | `up` refuses an image without its profile's harness, before cloning, and a run's wrapper does the same (exit 125). `angband open` and the web UI run that entry, so Angband knows no program's name | `harness` |
| **It runs as UID and GID 10001** (non-root) | The pod's security context sets them (PSA `restricted`), and files the image needs must be readable by that user | `user` |
| **`sh`, `mkdir`, `sleep` and `git` are present** | The pod's command is `sh -c 'mkdir …; trap "exit 0" TERM; sleep infinity & wait'`, which **replaces the image's entrypoint**; `up` clones with `git` | `tools` |
| **It needs nothing writable outside `/workspace` and `/tmp`** | The root filesystem is read-only. `HOME` is `/workspace/home`, on the workspace volume | `writable` |
| **Every HTTPS client trusts the mounted CA, taken from the environment** | The agent reaches the internet only through the gateway, whose certificates come from Angband's CA alone. The CA is mounted at `/etc/angband/ca.crt` and named by `SSL_CERT_FILE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO`, for Node, `NODE_OPTIONS=--use-openssl-ca`, and for Java, `JAVA_TOOL_OPTIONS` naming `/etc/angband/ca.p12` | `trust: <client>`, for `curl`, `git`, `gh`, `node` and `java` (a JDK: the probe is a source file) when present |
| **Credentials are placeholders, sent in headers** | The pod's environment holds `ANGBAND_PH_…` names, never values; the gateway swaps them in headers only | not checked (documented): a tool that puts its key in a URL or a body doesn't work |

**What a run's wrapper uses** ([page 6](06-agents.md#runs)): a POSIX `sh` with `head`, `tr`, `grep` and `mkdir`, and `git`. Every image built on Debian or Alpine has them; an image without them can still be a long-lived agent, but not a run.

**Not in the contract:** the base distribution, the architecture, a harness's
settings, and any tool beyond `git`. A harness's own settings (`DISABLE_AUTOUPDATER` for `claude`, for example) belong
in the image that carries it: the pod sets none.

**The trust rule, in practice.** `angband check` runs each client twice, through the gateway: once as the pod sets it
up (it must connect), then with every CA variable naming an empty file (it must refuse). A client that uses its own
bundle, or the system's, fails the first run. One that connects in the second run doesn't take the CA from the
environment. HTTP errors don't count: the probes hold no credentials, and only the TLS handshake is judged. Our image
has **no system CA bundle at all**, so a client that ignores the variables fails instead of trusting the public CAs.

## Declaring it

In the image's Dockerfile:

```dockerfile
RUN mkdir -p /usr/share/angband/harnesses && echo 2 > /usr/share/angband/contract && \
    ln -s /usr/local/bin/agy /usr/share/angband/harnesses/antigravity
LABEL io.angband.contract="2" io.angband.harness.antigravity="agy"
```

Not under `/etc/angband`: the pod mounts the CA over that whole directory, which would hide the file.

**The harnesses.** An entry has the name profiles use (`agents.harnesses` in the chart), and is a program, or a link to one. The labels
say the same, for people and registries: Angband reads the files, as Kubernetes doesn't show a pod its image's labels.

- **No harness** is valid for a base, but no agent starts on it: every profile wants a harness, `claude` when it names none.
- **Several** are allowed: each recipe adds its entry, so one goes on top of another, and two profiles can share the image. An agent still
  has one, its profile's: that one alone gets credentials and hosts.
- **On the agent,** the harness is recorded as the annotation `angband.io/harness`, at its start, and `angband status` shows it. Changing the profile
  later doesn't change it. An agent from before the record has none, and `angband open` says so.

**Version 1** is the same without the harnesses. Such an image still starts, unchecked. `angband open` then tries a program with the
harness's name, which is right for `claude`.

## Checking an image

Start an agent with it, then check it:

```
angband up <owner/repo> --profile <a profile naming the image>
angband check <agent>
```

`check` prints one line per rule (`pass` or `FAIL`, and why) and exits 1 if any rule fails. It needs no rights beyond
the CLI's Roles: the probes are a shell script sent through `exec`, using `sh` and the image's own tools. If `up` refuses
the image (no contract, an unsupported version, or another harness), the agent stays, uncloned, so that `check` can show the rest; remove
it with `angband down`.

**The negative controls.** The end-to-end tests (T88) build three broken variants of our base (`images/angband-e2e-agent`,
targets `broken-*`), each breaking one rule: no contract file, version 99, and a `curl` that trusts a CA of its own.
Each must fail on exactly its rule. T166 does the same for the harnesses, with an image that has another harness, one that has two, and one on version 1.

## The images agents may run

A list, kept in the cluster as `AgentImage` objects ([the plan](../../plans/agent-image-list.md)). Angband looks inside each image for its harnesses:

```
angband images                                          # the list, and the images profiles name that aren't in it
angband images add ghcr.io/acme/angband-agent-claude:v1 # an admin's: inspected, then "ready, with claude", or refused and why
angband images inspect <image>                          # again: a tag may name another image since
angband images remove <image>                           # one added this way, that no profile names
```

- **The web UI does the same,** for admins: *Admin*, *Images* ([page 16](16-web.md#the-agent-images-for-the-admins)). Its profile form offers the images that
  have the chosen harness.
- **Those the values name** (`agents.image`, `agents.harnesses`, the chart's profiles) are listed by the chart, and changed there.
- **An image is kept by its full name,** as Kubernetes reads it: `angband-agent-claude:dev` is `docker.io/library/angband-agent-claude:dev`.
- **Refused, saying why:** it can't be pulled; it declares no contract, or a version Angband doesn't support; it is on version 1, which names no harness; it
  has none; it has no `sh`.
- **The digest** is the one inspected (`kubectl get agentimages -o yaml`). What a tag names later isn't followed: inspect it again. An agent's start still
  checks its own image.

**Holding agents to the list** is `agents.images.enforce: true` in the chart. Then an image must be listed, `ready`, and have the profile's harness:

- **when an agent or a run starts.** For a labelled issue, the refusal is written on it. An agent that is there already goes on, and `angband up` on it is still
  harmless;
- **when an admin saves a profile,** through the API or the web UI. With `kubectl`, a profile takes any image, and its agents are refused at their start.

It is off by default, because an upgrade must not refuse images in use. Turn it on once `angband images` names no profile whose image isn't in the list, and once
every service and everyone's CLI are recent: an older one doesn't read this rule, and refuses to work until it's upgraded. The [install guide](../../install-guides/helm/README.md)
starts with it on.

**What it doesn't stop:** someone who may create pods in their namespace with `kubectl` can still run any image there. It gets no more than their grants allow.

**Where images may come from** is a chart value, so the admins who fill the list can't widen it:

```yaml
agents:
  images:
    registries: [ghcr.io/acme, docker.io/library/angband-agent-claude]   # none: anywhere
```

An entry allows itself and what is under it, by whole path parts: `ghcr.io/acme` allows `ghcr.io/acme/agent`, not `ghcr.io/acme-evil/agent`. Images built on the
node are Docker Hub's by name, so name each: `docker.io/library` alone allows all of Docker Hub's official images. An admission policy checks it, for
`kubectl` too, and the chart doesn't render when its own images are elsewhere.

**The inspection** is a pod on the image, started by angband-users and deleted once done, within 10 minutes:

- **Nobody has vouched for the image yet, so the pod gets nothing:** a namespace of its own (`angband-images`), no secret, no Kubernetes token, no volume, no
  network. An admission policy says so, and lets angband-users alone start a pod there.
- **Its result is in the pod's status** (its termination message), so nobody has the right to read logs or run commands there. The image wrote it, so Angband
  takes only what has the right shape.
- **An image can lie** about what it has. It then fails at an agent's start, or runs a program of its own, as any image can. The list says where an image comes from,
  not that it's safe.

## Choosing images per cluster

Which images agents may run is the cluster's choice, in the chart's values (a profile's `image`,
else its harness's in `agents.harnesses`, else `agents.image`, which is `claude`'s), not the user's: there is no `--image` flag. A profile that runs another image:

```yaml
agents:
  profiles:
    orca:                        # harness: claude, when it names none
      image: registry.example/angband-agent-claude-orca@sha256:…
      secrets: [GITHUB_APP_RW, ANTHROPIC_FEDERATED]
      hosts: [github.com, api.github.com, api.anthropic.com]
      repoScoped: [GITHUB_APP_RW]
      env: {GITHUB_TOKEN: ANGBAND_PH_GITHUB_APP_RW, GH_TOKEN: ANGBAND_PH_GITHUB_APP_RW, ANTHROPIC_AUTH_TOKEN: ANGBAND_PH_ANTHROPIC_FEDERATED}
```

A running agent keeps its image: after a change, `angband down` then `angband up`.

**Orca** runs this way on OrbStack (2026-12-07): the Orca image of angband-harnesses, the profile `orca` in
`deploy/values/orbstack.yaml` (with a 10 Gi workspace, for builds), and
`angband exec <agent> -- orca run quick_tested "<task>"`. Its flows open PRs, one at a time or several at once in
worktrees. They end by opening a PR, so the App token needs `pull_requests: write` (the
[cheatsheet](../cheatsheet.md): "Give the GitHub App a new permission").

- **Orca 0.2.1's built-in flows never run the project's tests.** Their review loop runs the `format` and `lint`
  commands of `.orca/settings.properties`, not `test`. Our Orca image adds `quick_tested` and
  `implement_tested`, which run `test` as a gate: failures go back to the coding agent, and the PR opens only if they
  pass.
- **What it reaches:** its harness's provider (`api.anthropic.com` for `claude`), `github.com` and `api.github.com`; and when it builds a project, the Maven
  hosts, through the artifact cache ([page 11](11-artifact-cache.md)). Orca itself and its flows come from the image.

How to run it, and what the runs found: angband-harnesses' README, its plan 1, and
[`plans/phase-7f-stage-2.md`](../../plans/phase-7f-stage-2.md).

## Our images

They are built in [angband-harnesses](https://github.com/cheleb/angband-harnesses), one per harness, with or without Orca:

| Image | What | Where it comes from |
|---|---|---|
| `angband-agent-base` | The contract: user 10001, `git`, `gh`, `curl`, `jq`, `ripgrep` | published: `ghcr.io/cheleb/angband-agent-base` |
| `angband-agent-orca-base` | The same on a JDK, with Orca, `sbt`, `scala-cli` and `cs` | published: `ghcr.io/cheleb/angband-agent-orca-base` |
| `angband-agent-claude`, `angband-agent-claude-orca` | One of the two, and `claude` behind a wrapper that marks its first-run setup done | **built by each operator:** `docker buildx bake --load claude claude-orca` |
| `angband-agent-antigravity`, `angband-agent-antigravity-orca` | One of the two, and `agy` ([page 17](17-antigravity.md)). With Orca, it's the agent Orca's flows run | **built by each operator:** `docker buildx bake --load antigravity antigravity-orca` |

**An image with a harness is never published:** that would be redistributing someone else's program.

**The tests' agents** are here, in `images/angband-e2e-agent`: the published base, pinned by digest, with network probes (`nc`, `dig`, `nslookup`,
`openssl`), and the `broken-*` variants of T88. `make e2e-real` puts the same probes on `angband-agent-claude:dev`.

## Changing the contract

A rule that a valid image could break is a **new contract version**. The CLI supports the previous version for at
least one release, so images can move at their own pace. Adding a check for a rule that was already in the contract
isn't a new version.

**Open question: a start-up hook.** The pod's command replaces the image's entrypoint, so an image can't run setup when
it starts. A JVM, which can't read a PEM file as its truststore, would need one: the truststore must be built from the
mounted CA at run time, and again after each rotation. It is added, as a new version, only if an image proves it needs
it ([`plans/phase-7a-image-contract.md`](../../plans/phase-7a-image-contract.md)).
