# Building blocks

| Block | Role in Angband Synth | Upstream |
|-------|-----------------------|----------|
| **ArgoCD** | GitOps delivery of the whole platform: the mesh, the factory services, and their config. | https://argo-cd.readthedocs.io |
| **Istio** | Service mesh. It takes over the sandboxing role that Sandcat plays on a workstation: egress allowlisting, secret injection, and isolation of agents. | https://istio.io |
| **Orca** (VirtusLab) | Deterministic workflow engine. Each flow is a Scala 3 script; AI coding agents run inside `stage`s; progress is checkpointed in git. | https://orca.virtuslab.com · https://github.com/VirtusLab/orca |

Reference only, not deployed: **Sandcat** (VirtusLab), https://sandcat.virtuslab.com. It is the Docker Compose sandbox (mitmproxy + WireGuard) whose job Istio has to take over.

---

## ArgoCD: platform delivery

- App-of-apps (or ApplicationSets) for: Istio (base, istiod, gateways), the factory control plane, and per-tenant/project namespaces.
- **ArgoCD deploys the factory, not the runs.** Orca runs are short-lived workloads that a factory service creates on demand, for example a Kubernetes `Job` per run. If ArgoCD tracked them, they would show up as drift. Exclude them, or label them so ArgoCD ignores them.

## Istio: replacing Sandcat

Each Sandcat feature and the Istio / Kubernetes mechanism that would replace it:

| Sandcat feature | Istio / Kubernetes equivalent |
|-----------------|-------------------------------|
| Allow/deny list for HTTP(S) and DNS | Agents (outside the mesh) reach only the egress gateway; it has a listener and route only for allowed hosts (`ServiceEntry` per host); each agent's `AgentGrant` lists its hosts. *Validated by the spike.* |
| All egress goes through one proxy | Dedicated **egress gateway**, the only component allowed to reach the internet (NetworkPolicy); agents are identified by pod IP and checked by `angband-authz` (ext_authz). *Validated by the spike.* |
| Drop raw TCP/UDP, iptables kill switch | `NetworkPolicy` that only lets agent pods reach the egress gateway and kube-dns. This still holds if the sidecar is bypassed. Consider **ambient mode** (ztunnel), where traffic capture is not inside the pod. |
| Secrets injected at the proxy; the agent never sees real values | ⚠️ **Not built into Istio.** Decided: the egress gateway terminates TLS with certificates from an internal CA (cert-manager) that agent images trust, an `ext_authz` service (`angband-authz`, AuthorizationPolicy CUSTOM) swaps Sandcat-style placeholders in headers per run, and the gateway re-encrypts upstream. See [secret-injection.md](secret-injection.md). |
| No `NET_ADMIN`, `no-new-privileges`, no sudo | Pod Security Admission `restricted` on agent namespaces |
| Leak detection | `angband-authz` refuses a placeholder on a host, header or agent it isn't allowed for (403, logged as a leak). Header-only substitution blocks reflection. A deny-only body scan remains optional. *Validated by the spike.* |

**Secret injection was the hardest part of the swap.** The spike validated it: [`spike/secret-injection/REPORT.md`](../spike/secret-injection/REPORT.md).

## Orca: deterministic workflows

- Flows are Scala 3 scripts run with `scala-cli` on JVM 21. Control flow is plain code; side effects only happen inside `stage(...)`.
- Durability is **git-checkpointed**. Each stage commits to the feature branch, with a progress log in `.orca/runs/`. If a run is re-run with the same prompt, it skips the stages that already finished.
  This fits Kubernetes well: a run pod is disposable, and a restarted `Job` resumes from the branch.
- Agent harnesses: `claude`, `codex`, `opencode`, `pi`, `gemini`. Each is a CLI that must already be logged in, so credentials have to be supplied to run pods. Ideally they come in as placeholders that the egress gateway resolves (see above).
- Upstream describes Orca as a **local, single-developer CLI**; Kubernetes is not mentioned. Angband Synth has to add the server-side layer: run API, queueing, scheduling, workspace provisioning, and git/forge credentials.



