# 6. Agents and harnesses

## The agent pod

Defined once, in `internal/agent` (`objects.go`), used by the CLI and the end-to-end tests. The image it runs must follow the **agent image contract** ([page 10](10-agent-images.md)).

| Setting | Why |
|---------|-----|
| **Outside the mesh** (`istio-injection: disabled`) | The gateway is the single enforcement point; Jobs never hang on a sidecar |
| PSA **`restricted`** on the namespace: non-root, `seccompProfile: RuntimeDefault`, all capabilities dropped, `allowPrivilegeEscalation: false` | No raw sockets, no `NET_ADMIN`, no way around the network rules |
| `readOnlyRootFilesystem`, with `emptyDir` (or the workspace volume) for `HOME` and `/tmp` | Nothing persists outside the intended places |
| `automountServiceAccountToken: false` | Agents can't talk to the Kubernetes API, let alone manage grants (T64) |
| `hostAliases`: the provider hosts → the gateway's ClusterIP | Sends the chosen hosts to the gateway without DNS tricks or a mesh |
| Label `angband.io/agent: <name>` | The name of its AgentGrant |
| Environment: placeholders only | `GITHUB_TOKEN=ANGBAND_PH_…`, `ANTHROPIC_AUTH_TOKEN=ANGBAND_PH_…` |
| Trusts **only** our CA (below) | Stricter than adding it to the system bundle; the network reaches only the gateway anyway |

## Trusting the CA, per client

The CA file is the ConfigMap `angband-ca` (key `ca.crt`), written by trust-manager in each namespace labelled `angband.io/agents: "true"`, mounted at `/etc/angband/ca.crt`. During a CA rotation it holds two CAs. The kubelet refreshes the mounted file within about 1–2 minutes of a change; clients that read it per connection (curl, Node with `--use-openssl-ca`, checked through two rotations) pick up the change with no restart.

| Client | Setting |
|--------|---------|
| curl (OpenSSL) | `CURL_CA_BUNDLE` (and `SSL_CERT_FILE`) |
| git | `GIT_SSL_CAINFO` |
| gh (Go) | `SSL_CERT_FILE` |
| Node (Claude Code) | `NODE_OPTIONS=--use-openssl-ca` plus `SSL_CERT_FILE`. The `NODE_EXTRA_CA_CERTS` fallback wasn't needed. |
| JVM (sbt, Maven, Gradle, coursier, scala-cli, Orca) | `JAVA_TOOL_OPTIONS=-Djavax.net.ssl.trustStore=/etc/angband/ca.p12 -Djavax.net.ssl.trustStoreType=PKCS12`. Java ignores `SSL_CERT_FILE`; trust-manager writes the same CAs as PKCS12 (key `ca.p12`, no password) next to `ca.crt`. Every JVM prints `Picked up JAVA_TOOL_OPTIONS` on stderr: that's Java, not an error. **A native launcher isn't a JVM:** the `scala-cli` and `cs` binaries (GraalVM) ignore the variable and trust the CAs built into them. They must be given the same options on their command line (scala-cli `-D…`, cs `-J-D…`) to download anything: angband-orca's image does it in their wrappers |

**A JVM reads its trust store once,** at its first TLS connection, and never again. During a rotation:

| A JVM started… | After the switch |
|----------------|------------------|
| after the new CA reached the pod (the 2 days of overlap, or later) | keeps working: it holds both CAs |
| before the new CA reached the pod, and still running at the switch | **fails** (`PKIX path validation failed`) until restarted |

Short-lived JVMs (a `coursier fetch`, `mvn`, `scala-cli --server=false`, an Orca flow, a test run) are never in the
second row. Build servers can be: **after a rotation, a build server failing with a certificate error is restarted**
(`sbt shutdown`, `gradle --stop`, `bloop exit`); the next command starts a new one. Nothing restarts them for you.
Tested on kind through a real rotation (two JVMs connecting every 5 s: the one started before the new CA failed from
the switch on; the one started during the overlap never failed, nor after the old CA was removed; curl never failed).

## GitHub: git and gh

- **git over HTTPS**, with a credential helper supplied through environment variables only:
  ```
  GIT_CONFIG_COUNT=1
  GIT_CONFIG_KEY_0=credential.helper
  GIT_CONFIG_VALUE_0=!f() { echo username=x-access-token; echo "password=$GITHUB_TOKEN"; }; f
  ```
  git sends `Authorization: Basic base64(x-access-token:<placeholder>)`. The gateway decodes it, swaps the value and re-encodes it (T6). The same username works for a PAT and for App tokens.
- **`gh` accepts the plain placeholder** (no `ghp_` prefix needed), and only contacts `github.com` and `api.github.com` (T7).
- **Test against a private repo:** 200 with the swap and 404 without credentials is what proves the substitution (T5/T5b).

## Claude Code (`claude`)

- **Install:** `npm i -g @anthropic-ai/claude-code@<pinned>` on Alpine, plus `ripgrep` and `USE_BUILTIN_RIPGREP=0`.
- **Which variable sends which header:**
  - `ANTHROPIC_API_KEY` sends `x-api-key`: use it with a static key;
  - `ANTHROPIC_AUTH_TOKEN` sends `Authorization: Bearer`: use it with federation.

  The catalog secret's `surfaces` must match.
- **It accepts the plain placeholder** (no `sk-ant-` prefix needed, T24).
- **With `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` and `DISABLE_AUTOUPDATER=1`, it only contacts `api.anthropic.com`** (from its `--debug` log, T24b).
- Multi-step runs with tools (`--allowedTools Write --permission-mode acceptEdits`) work through the gateway (T25), as do long streams and large prompts ([page 2](02-istio-egress-gateway.md)).
- **Subscription and OAuth logins don't fit this model:** their tokens live in the agent's home. Use API keys or federation.

No fallback was needed for any client: no special placeholder formats, no alternative CA settings, no extra hosts, no route timeouts.

## Long-lived agents, one per repo

Agents are **long-lived workers, one per GitHub repo**, driven from a CLI. A StatefulSet with one replica and a workspace volume keeps the clone, the dependencies, the caches and Claude's conversations between tasks and across pod restarts. (Short-lived Job pods for autonomous tasks fit the same grant model; they aren't built yet.)

The CLI, **`angband`** (`cmd/angband`; install it with `go install github.com/cheleb/angband-synth/cmd/angband@<version>`):

| Command | Does |
|---------|------|
| `up <owner/repo> [--ttl 8h] [--profile repo-rw] [--name N]` | create the grant from the profile (by default an App token scoped to the repo, plus federated Anthropic), wait for `Accepted`, create the StatefulSet, make it the grant's owner, clone the repo. Rerunning it resumes a start that stopped half-way and changes nothing else |
| `exec <agent> [-T] -- <cmd…>` | run a command in the clone; a terminal when stdin is one (`claude` interactive), the command's exit code returned |
| `extend <agent> [--ttl 8h]` | push `expiresAt` to now + ttl |
| `status [<agent>]` | every agent in the namespace (or one): repository, pod, grant, expiry, workspace |
| `check <agent>` | the agent's image against the agent image contract, one line per rule ([page 10](10-agent-images.md)) |
| `logs <agent> [--since 10m] [-f] [--json]` | angband-authz's records for that agent only, from every replica |
| `cache stats \| ls [prefix] \| rm <prefix>\|--all` | angband-cache: its hosts and counts, what it holds, wiping a prefix. Needs the Role `angband-cache-admin` ([page 11](11-artifact-cache.md#browsing-and-wiping)) |
| `down <agent> [--keep-workspace] [--yes]` | delete the StatefulSet: the pod, the grant (owner reference) and the volume (retention policy) go with it. It asks first |

- **Which cluster: as kubectl.** `--kubeconfig`, else `$KUBECONFIG`, else `~/.kube/config`; the current context or `--context`; the namespace `-n`, else the context's, else `angband-agents`. `up`, `extend` and `down` print the context and namespace before changing anything.
- **The defaults come from the cluster:** the chart's ConfigMap `angband-agents` (the image, the profiles, the CA bundle, the hosts for `hostAliases`, git's identity), so an ArgoCD sync updates every user. A profile's environment holds placeholders only: the CLI refuses any other value (`internal/agent`, unit-tested with Kubernetes' own Pod Security evaluator at `restricted`). A profile is a convenience, not a security boundary: what limits an agent is still the catalog's ceilings.
- **A profile may set its workspace size** (`workspace: {size: 10Gi}`), for builds whose caches need room; the default is `agents.workspace.size` (1 Gi). It applies to agents created after the change: a StatefulSet's volume template can't change, so `down` then `up`. The field needs the ConfigMap's format version 2. The CLI reads versions 1 and 2, and an older CLI refuses version 2 ("upgrade angband").
- **Who may run agents** is the cluster admin's decision. The chart defines two Roles and binds them to nobody: **`angband-agent-operator`** in the agents' namespace (grants, StatefulSets, pods and `pods/exec`, the workspace volumes, the defaults ConfigMap) and **`angband-agent-logs`** in the egress namespace (pod logs, for `logs`; the gateway Service, for `up`). A user needs both:

  ```
  kubectl -n <agents ns> create rolebinding <user>-agents --role angband-agent-operator --user <user>
  kubectl -n <egress ns> create rolebinding <user>-agent-logs --role angband-agent-logs --user <user>
  ```

  Without them the API server refuses `up` and nothing is created (T80). `angband-agent-logs` can't be narrowed to angband-authz's pods, so it also reads the gateway's access log: both hold decisions and paths, never values.
- **Commands go through the `exec` subresource,** that is, the API server and the kubelet, not the pod network. Agents still accept **no** connections. The control moves to Kubernetes permissions: whoever has `pods/exec` in the agents' namespace can drive the agents, and the API server's audit log records each exec.
- **`claude -p --continue` carries a conversation across separate execs** (T63: a code word given in one command was recalled in the next). It keys on the working directory and keeps sessions under `HOME`, so `HOME` lives on the workspace volume.
- **The workspace survives a pod restart.** The pod keeps its name but gets a new IP; the identity map follows, and access is unchanged (T63).
- **Teardown:** with `persistentVolumeClaimRetentionPolicy.whenDeleted: Delete`, the volume goes once its pod is gone (the `pvc-protection` finalizer waits for that). Measured: 1.5 s in total.
- **Measured:** `up` takes 6–10 s, with 0 denies.
- **Tested as users run it:** phase 9's end-to-end tests run the built `angband` binary with a kubeconfig holding only the two Roles (T63, T65, T80–T86), in both stages.

**A PID 1 that ignores SIGTERM costs the whole grace period.** In `sh -c 'mkdir … && trap "exit 0" TERM && sleep infinity & wait'`, the `&` sends the whole `&&` chain to the background, trap included, so PID 1 had no trap and each stop waited 30 s. Write separate statements (`mkdir …; trap …; sleep infinity & wait`): 1.2 s per pod.

**Trade-offs of a long-lived agent per repo, and their mitigations:**

| Concern | Mitigation |
|---------|------------|
| Leftovers between tasks (a prompt-injected task leaves a git hook or a modified tool) | rebuild the pod on demand; optionally wipe the workspace |
| Two tasks at once share a workspace and an identity | one task at a time per repo (a lock in the CLI), or one agent per repo and branch |
| Different rights per task | change the grant between tasks (tokens are cached per scope) |
| Knowing which task did what | task IDs from the CLI; the gateway and authz logs carry the agent |
