# An agent knows its harness

**Status: accepted; steps A (#434) and B (angband-harnesses#15, #439) done and live on OrbStack (2026-12-30), step C built, checked there in [installation.md](../docs/installation.md), part AP.** Before OpenCode (step 19).

**Goal:** Angband knows which harness an agent runs, and opens that one. Today the harness is read from the profile at the start, used for the image and the credentials, then forgotten: the web UI offers *Open claude* on an agent that runs Antigravity.

**The idea:** the profile says which harness is *wanted*, the image says which ones it *has*, and the start checks one against the other. What passed is written on the agent.

**The image contract, version 2** ([page 10](../docs/guide/10-agent-images.md))
- An image has one entry per harness in `/usr/share/angband/harnesses/`: the harness's name, linked to its program.
  ```
  /usr/share/angband/harnesses/antigravity -> /usr/local/bin/agy
  ```
- `up` refuses an image without its profile's harness, before cloning: `the image has claude, not antigravity`. A run's wrapper does the same, with its exit code 125.
- Opening an agent's harness is running that entry, so no program name is written in Angband, its chart or its web UI.
- The same facts are OCI labels, `io.angband.harness.antigravity="agy"`, for people and registries.
- An image with no harness, such as our bases, is valid: only a profile that wants one is refused.

**Decisions**
- **Files are what Angband checks, not labels.** Kubernetes doesn't show a pod its image's labels. Reading them would take calls to each registry, with its credentials, and OrbStack's images are in none. The contract's version works this way already.
- **The record** is an annotation, `angband.io/harness`, on the agent and on a run's Job. It stays right when the profile changes or goes. An agent that is there keeps its own: `up` again with another profile doesn't change it.
- **Version 1 still works,** unchecked. Opening then tries a program with the harness's name (right for `claude`), else says to rebuild the image.
- **An agent from before this has no record:** its page offers only a shell. Nothing is guessed from its image or its credentials.
- **Several harnesses in one image: allowed.** Each adds its own entry, so they stack: `claude`'s recipe on `antigravity`'s image. **An agent still has one,** its profile's: only that one gets credentials and hosts, and opens. Two profiles can share such an image.
- **Ours keep one harness each.** Together they'd be bigger, rebuilt for either's updates, and share settings meant for one: `orca.properties` would send Orca to `agy` in a `claude` agent.

**Steps, each its own pull request**
1. **Plan:** this file.
2. **A, Angband reads it:** contract versions 1 and 2, the check in `up`, in the wrapper and in `angband check`; the annotation; `harness` on agents and runs in the API; opening it through the API. The CLI lists the harness, and `angband open <agent>` starts it; `angband exec` is unchanged.
3. **B, the images** (angband-harnesses): version 2, an entry and a label per harness, a smoke test that each entry runs. After A is live, as an older Angband refuses version 2.
4. **C, the web UI:** *Open antigravity* or *Open claude* from the record, and the harness in the lists of agents and runs.

**Checks**
- End-to-end, with test images: the right harness starts; a missing one is refused with nothing cloned, for an agent and for a run; an image with two serves two profiles; a version 1 image still starts.
- Web: the button for each harness, and none for an agent without a record.
- On OrbStack: rebuild the images, start an agent on each harness, open both from the web UI and the CLI.

**Risks**
- **Order:** the CLI, the API and the controller must all read version 2 before an image declares it. So B waits for A's digests, and for you to update the CLI.
- **An image can lie** about its harness. It's an admin who chooses images, and the grant doesn't depend on what the image says: it can't gain a credential or a host this way.

**Not in this plan:** several harnesses in one agent (its credentials would be the sum of theirs), checking an image when its profile is saved, and OpenCode.
