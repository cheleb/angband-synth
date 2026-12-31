# Agent images: inspected, listed, then chosen

**Status: done (2026-12-31), steps A, B and C, live on OrbStack** ([installation.md](../docs/installation.md), part AQ). Next: OpenCode (step 19).

**Goal:** an admin adds an image, Angband finds which harnesses it has, and a profile offers only the images that fit its harness. Today a profile takes any image, and a wrong one shows only when an agent starts.

**The flow**
1. An admin adds `angband-agent-antigravity:dev`. Angband keeps its full name, `docker.io/library/angband-agent-antigravity:dev`.
2. Angband inspects it: *ready: antigravity*, or why not (can't be pulled, no contract, no harness).
3. In a profile: choose the harness, then one of the images that have it.

**The list: a cluster object, `AgentImage`,** like `Profile`. The CLI and angband-api read it too, which they can't do with the web UI's database.
```yaml
spec:   {image: "docker.io/library/angband-agent-antigravity:dev"}
status: {state: ready, contract: 2, harnesses: [antigravity], digest: "sha256:…"}
```

**The registries: a chart value,** changed by pull request, so the admins who fill the list can't widen it.
```yaml
agents:
  images:
    registries: [ghcr.io/cheleb, docker.io/library/angband-agent-antigravity]
    enforce: false      # true: agents run listed images only
```
- An entry allows itself and what is under it, by whole path parts: `ghcr.io/cheleb` doesn't allow `ghcr.io/cheleb-evil`. An empty list allows any registry.
- For local images, name each one: `docker.io/library` alone would allow all of Docker Hub's official images.

**Steps, each its own pull request**
1. **Plan:** this file.
2. **A, the object and its inspection:** angband-users, which always runs, starts a short pod on the image, reads its contract and harnesses, and deletes it. An admission policy checks the registry, for `kubectl` too. API and CLI: `angband images`, `add`, `inspect`, `remove`.
3. **B, the checks:** with `enforce`, an image must be listed, ready, from an allowed registry and have the profile's harness. Checked when a profile is saved, and when an agent or a run starts. Also closes three gaps in profiles: a provider's credential, or a harness without an image, set through `kubectl`; and hosts that only another harness uses.
4. **C, the web UI:** an *Images* page for admins, and the filtered choice in profiles.

**Decisions**
- **The inspection pod gets nothing:** a namespace of its own, no secret, no Kubernetes token, no network, a time limit. Its result comes back in the pod's status, so nobody needs the right to read logs or run commands there.
- **A tag can move:** the inspected digest is shown, with *Inspect again*. The check inside each agent at its start stays, so a changed image is still refused if it lacks the harness.
- **The chart's own images** are listed by the chart, and changed only there.
- **Version 1 images** name no harness: they can't be listed. Rebuild them on version 2 first.
- **A harness the cluster doesn't have** is shown, and can't be chosen until the chart gives it its credentials.
- **An image a profile uses can't be removed.** Agents already running are never stopped.

**Checks**
- End-to-end: one image per outcome (one harness, two, none, version 1, can't be pulled); a refused registry and its near-miss name; a profile and a start refused for each reason; the inspection pod reaches nothing.
- OrbStack, a new part AQ: add your images, set the registries, then turn `enforce` on.
- `wiremap/`, guide pages 6, 10, 15 and 16, and the learnings are updated along the way.

**Risks**
- **Turning `enforce` on too early** would refuse OrbStack's `orca` profiles. So it's off by default, and `angband images` names the profiles whose image isn't listed.
- **The service `angband-users` gains the right to create pods** (the program, not the people: no user gets it, nor any admin). In that one namespace only, and a policy fixes what such a pod may be. Only admins may add, inspect again or remove an image.
- **The list says where an image comes from, not that it's safe.** Signatures (cosign) would, later, with the cloud installs.

**Not in this plan:** signatures, vulnerability scans, passwords for private registries, and OpenCode, which comes next.

**The default:** `enforce` is off in the chart, because a chart can't tell a new install from an upgrade, and an upgrade must not refuse images in use. The install guides turn it on, so new installs start with it.
