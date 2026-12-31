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
| `hostAliases`: `play.googleapis.com`, `www.googleapis.com` and `businessaicode.googleapis.com` → `127.0.0.1`, unless the harness is `claude` | `agy` calls them with no way to turn it off, and works without. Agents can't reach them, and waiting for that took 5 s at the end of each run, and a minute at each start on an organization's project |
| `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_LOCATION` | Only with the organization's Gemini access ([page 17](17-antigravity.md#on-your-organizations-gemini)): its Google Cloud project's ID, not a secret |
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

Agents are **long-lived workers, one per GitHub repo**, driven from a CLI. A StatefulSet with one replica and a workspace volume keeps the clone, the dependencies, the caches and Claude's conversations between tasks and across pod restarts. Short-lived **runs** (below) use the same pod and grant model, one Job per task.

The CLI, **`angband`** (`cmd/angband`; install it with `go install github.com/cheleb/angband-synth/cmd/angband@<version>`):

| Command | Does |
|---------|------|
| `up <owner/repo> [--ttl 8h] [--profile repo-rw] [--name N]` | create the grant from the profile (by default an App token scoped to the repo, plus the user's own Claude subscription, `personal`, since step 15d; `--anthropic federated` for the organization's, by an admin's grant), wait for `Accepted`, create the StatefulSet, make it the grant's owner, clone the repo. Rerunning it resumes a start that stopped half-way and changes nothing else |
| `open <agent>` | start its harness (`claude`, `agy`, …) in the clone, by the program its image names ([page 10](10-agent-images.md#declaring-it)) |
| `exec <agent> [-T] -- <cmd…>` | run a command in the clone; a terminal when stdin is one (`claude` interactive), the command's exit code returned. Without a terminal (`-T`, or output redirected), stdin is passed on only when piped or redirected: `claude -p "…"` from a terminal no longer waits for input that never comes |
| `extend <agent> [--ttl 8h]` | push `expiresAt` to now + ttl |
| `status [<agent>]` | every agent in the namespace (or one): repository, harness, pod, grant, expiry, workspace |
| `check <agent>` | the agent's image against the agent image contract, one line per rule ([page 10](10-agent-images.md)) |
| `logs <agent> [--since 10m] [-f] [--json]` | angband-authz's records for that agent only, from every replica |
| `cache stats \| ls [prefix] \| rm <prefix>\|--all` | angband-cache: its hosts and counts, what it holds, wiping a prefix. Needs the Role `angband-cache-admin` ([page 11](11-artifact-cache.md#browsing-and-wiping)) |
| `down <agent> [--keep-workspace] [--yes]` | delete the StatefulSet: the pod, the grant (owner reference) and the volume (retention policy) go with it. It asks first. Given a run's name, it stops the run (below) |
| `runs [<run>]` | the runs in the namespace (or one): repository, harness, state, start, duration, exit code, and the wrapper's reason when it failed before the command |
| `output <run> [-f]` | the run's output (its pod's log); `-f` follows it to the end |

- **Which way: the API, logged in; the kubeconfig for admins.** After `angband login` ([page 15](15-api.md#the-cli-through-the-api)), every user command goes through angband-api, as the GitHub account you logged in with, in your own namespace; no kubeconfig is needed. Without a login, a user command is refused and points at `angband login`. The kubeconfig's way is an admin's, asked for with `--kubeconfig`, `--context` or `-n` (break-glass), and always taken by `cache`: `--kubeconfig`, else `$KUBECONFIG`, else `~/.kube/config`; the current context or `--context`; the namespace `-n`, else the context's, else `angband-agents`. `up`, `extend` and `down` say where the change goes before making it: `angband-api <url>, as <github>`, or the context and namespace.
- **The defaults come from the cluster:** the chart's ConfigMap `angband-agents` (the image, the credentials chosen apart from them with `--anthropic`, the CA bundle, the hosts for `hostAliases`, git's identity), so an ArgoCD sync updates every user. A profile's environment holds placeholders only: the CLI refuses any other value (`internal/agent`, unit-tested with Kubernetes' own Pod Security evaluator at `restricted`). A profile is a convenience, not a security boundary: what limits an agent is still the catalog's ceilings.
- **The profiles are `Profile` objects** (phase 8, step 12a), cluster-scoped and named after the profile: the chart
  renders one per entry of `agents.profiles`, with no `declaredBy`, and the ConfigMap holds none since format 5. Anyone
  may read them (`kubectl get profiles`). An Angband admin declares others through angband-api (step 12b,
  [page 15](15-api.md#profiles-declared-by-an-admin-step-12b)), with their id in `declaredBy`. Their schema holds what the CLI
  checked (placeholders only in `env`, `repoScoped` among `secrets`, a size for the workspace), and the admission
  policy `angband-profiles` the rest, for `kubectl` too: a harness the cluster has, hosts among the providers', secrets among the catalog's when
  the chart writes it, and no person's secret (`CLAUDE_OAUTH`, `secretStore.personalKeys`) in one triggers may use
  (`triggers: true`, from `controller.profiles`); no provider's credential, neither its secret nor its variables; no host that only another
  harness's credentials use; and an image of its own when its harness has none. Its image may have to be a listed one
  ([page 10](10-agent-images.md#the-images-agents-may-run)). The policy's parameters are the ConfigMap `angband-profiles` in the agents'
  namespace.
- **A profile may set its workspace size** (`workspace: {size: 10Gi}`), for builds whose caches need room; the default is `agents.workspace.size` (1 Gi). It applies to agents created after the change: a StatefulSet's volume template can't change, so `down` then `up`. The field needs the ConfigMap's format version 2; the runs' defaults (`runs: {deadline, ttlAfterFinished}`) need version 3. Format 5 moved the profiles out (above), and format 6 has the harnesses (below). The CLI reads versions 1 to 6, and an older CLI refuses a newer one ("upgrade angband").
- **A profile may name its harness** (`harness`, step 6 of [agent-images.md](../../plans/agent-images.md)): the coding agent
  its image runs, `claude` when it names none. The cluster's harnesses are the chart's `agents.harnesses`, each with the
  `credentials` it uses and, if wanted, the `image` of its profiles that name none. An agent or a run gets one credential for
  each of its harness's providers, and nothing of another harness's: no secret, variable or host.
  `--credential` for another harness's provider is refused, and a saved default for one isn't used. An admin declares a
  profile's harness on the web UI ([page 16](16-web.md#the-profiles-for-the-admins)) or through the API.
- **Who may run agents** is the cluster admin's decision. Since phase 7g, a user listed in the values' `users` gets a namespace of their own, `angband-u-<id>`, where angband-users binds them, and nowhere else ([page 14](14-users.md)). In the shared namespace, the chart defines two Roles and binds them to nobody: **`angband-agent-operator`** in the agents' namespace (grants, StatefulSets, Jobs, pods, `pods/exec` and `pods/log`, the workspace volumes, the defaults ConfigMap) and **`angband-agent-logs`** in the egress namespace (the gateway Service, for `up`; its name is from when it also reached angband-logs). Someone running agents there the kubeconfig's way needs both:

  ```
  kubectl -n <agents ns> create rolebinding <user>-agents --role angband-agent-operator --user <user>
  kubectl -n <egress ns> create rolebinding <user>-agent-logs --role angband-agent-logs --user <user>
  ```

  Without them the API server refuses `up` and nothing is created (T80).
  There, no one's subscription can serve (no user): since step 15d, when the default is a person's own, ask for the
  organization's access, `angband up … --anthropic federated`.
- **`angband logs` goes through angband-api** (phase 8, decision 10): the API reads angband-authz's pods' logs itself and answers with the caller's namespace's decisions only ([page 15](15-api.md)). Users don't read those pods' logs themselves: that couldn't be narrowed to one user's lines (7g, decision 13). The kubeconfig's way reads them directly, which only an admin may. angband-logs, the service that did this before the API (7g), is retired. Decisions keep the same lifetime (until the kubelet rotates the log, or the pod goes); a log store with tenants would go behind the API later.
- **Personal secrets** (7g, decision 5): a catalog secret marked `scope: user`, such as a Claude subscription, has a value per user. An agent in `angband-u-<id>` gets that user's value; in a namespace with no user, or for a user with none, its grant isn't accepted and `up` says what to store ([page 12](12-claude-subscription.md)). The user is the namespace's label, which only an admin sets, never anything in the grant.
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

## Runs

A **run** is a command run once, in its own pod, with its own grant, on a fresh clone: what an unattended task needs
([page 13](13-triggers.md): angband-controller starts them from labelled issues). It's a **Job** built from the same
pod spec as a long-lived agent (one definition in `internal/agent`), with these differences:

| | A long-lived agent | A run |
|--|--|--|
| Workload | StatefulSet, one replica | Job, one pod, never restarted (`backoffLimit: 0`) |
| Workspace | a volume, kept across restarts | an `emptyDir` of the profile's size, gone with the pod |
| Clone | through `exec`, once the pod is ready | by the pod's **wrapper**, at start |
| Grant | owned by the StatefulSet; `expiresAt` from `--ttl` | owned by the Job; expires 5 minutes after the run's deadline |
| End | `down` | its deadline (`activeDeadlineSeconds`, `runs.deadline`: 2 h); the finished Job stays `runs.ttlAfterFinished` (1 h) for `runs` and `output`, then Kubernetes deletes it, its pod and its grant |
| Name | the repository's | `<agent name>-<5 random characters>`: two runs of a repository run side by side |

**The wrapper** runs before the command, with its arguments, never script text:

1. **the contract:** the image's version must be one this Angband supports, and from version 2 the image must have the profile's harness;
2. **the clone**, into `/workspace/<repo>`, in the main container (angband-authz maps Running pods only: an init
   container couldn't use the grant). A clone that fails on the connection itself is tried again each second for up
   to 30 s: a new pod's network may not be ready at its first instant ([page 13](13-triggers.md#a-new-pods-network));
3. **`exec` the command** in the clone: its exit code is the run's.

The wrapper's own failures exit **125** and write `angband: <reason>` as the pod's termination message; `runs` shows
the reason only when it's there, so a command that exits 125 itself isn't taken for the wrapper. **Only the Job says a
run ended:** at the deadline Kubernetes stops the pod before setting the Job's condition, so a finished pod the Job
hasn't judged yet reads `Ending`. A run's pod loses all access as it stops (angband-authz maps Running pods only, T104).
