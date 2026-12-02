# 6. Agents and harnesses

## The agent pod

Defined once in `spike/secret-injection/manifests/20-agent-pod.tmpl.yaml`. The long-lived StatefulSet is generated from it, so there's a single definition.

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
| JVM (Orca, scala-cli, coursier) | needs a truststore. **Not tested yet.** |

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

`spike/secret-injection/scripts/agent.sh`:

| Command | Does |
|---------|------|
| `up <repo> [--ttl 8h]` | create the grant (App token scoped to the repo, plus federated Anthropic), wait for `Accepted`, create the StatefulSet, make it the grant's owner, clone the repo |
| `exec <repo> -- <cmd…>` | run a command in the clone, through `kubectl exec` |
| `extend <repo> [--ttl 8h]` | push `expiresAt` forward |
| `status <repo>` | the grant, StatefulSet, pod and volume |
| `down <repo> [--keep-workspace]` | delete the StatefulSet: the pod, the grant (owner reference) and the volume (retention policy) go with it |

- **Commands go through `kubectl exec`,** that is, the API server and the kubelet, not the pod network. Agents still accept **no** connections. The control moves to Kubernetes permissions: whoever has `pods/exec` in the agents' namespace can drive the agents, and the API server's audit log records each exec.
- **`claude -p --continue` carries a conversation across separate execs** (T63: a code word given in one command was recalled in the next). It keys on the working directory and keeps sessions under `HOME`, so `HOME` lives on the workspace volume.
- **The workspace survives a pod restart.** The pod keeps its name but gets a new IP; the identity map follows, and access is unchanged (T63).
- **Teardown:** with `persistentVolumeClaimRetentionPolicy.whenDeleted: Delete`, the volume goes once its pod is gone (the `pvc-protection` finalizer waits for that). Measured: 1.5 s in total.
- **Measured:** `up` takes 6–10 s, with 0 denies.

**A PID 1 that ignores SIGTERM costs the whole grace period.** In `sh -c 'mkdir … && trap "exit 0" TERM && sleep infinity & wait'`, the `&` sends the whole `&&` chain to the background, trap included, so PID 1 had no trap and each stop waited 30 s. Write separate statements (`mkdir …; trap …; sleep infinity & wait`): 1.2 s per pod.

**Trade-offs of a long-lived agent per repo, and their mitigations:**

| Concern | Mitigation |
|---------|------------|
| Leftovers between tasks (a prompt-injected task leaves a git hook or a modified tool) | rebuild the pod on demand; optionally wipe the workspace |
| Two tasks at once share a workspace and an identity | one task at a time per repo (a lock in the CLI), or one agent per repo and branch |
| Different rights per task | change the grant between tasks (tokens are cached per scope) |
| Knowing which task did what | task IDs from the CLI; the gateway and authz logs carry the agent |
