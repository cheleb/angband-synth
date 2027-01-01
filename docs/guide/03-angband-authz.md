# 3. angband-authz

angband-authz is an Envoy **ext_authz gRPC service** (Go, `spike/secret-injection/angband-authz/`, port 9000). For every agent request the gateway forwards, it decides **allow** (with headers to overwrite) or **deny** (403, with a short reason).

| File | What it does |
|------|--------------|
| `main.go` | gRPC server, informers (pods, catalog ConfigMap, AgentGrants), wiring |
| `identity.go` | Source IP → pod → agent |
| `subst.go` | Placeholder scan, leak detection, substitution (pure logic, no I/O) |
| `policy.go` | The secret catalog: parsing, sources, token-endpoint allowlist |
| `agentgrant.go`, `grantwatch.go` | Grant checks, the grant store, the `Accepted` status |
| `source.go`, `github.go`, `egress.go` | Minting sources (federation, GitHub App), their shared cache, the egress dialer |

## A decision, in order

1. **Who is calling?** Map `attributes.source.address` to a pod, then to its `angband.io/agent` label. Unknown → `unknown caller`.
   A pod's first request can come before its `Running` event: an unknown IP waits up to a second for it, 100 requests at most at a time, then is refused. A
   **terminating** pod's IP doesn't wait, so that the next pod to get it never answers for it.
2. **What may it do?** Look up the `AgentGrant` named after the agent, **in the pod's namespace**. None → `no grant for agent X`. Not accepted (an unknown secret, a scope outside its ceiling) → `grant … not accepted (Reason)`. Expired → `grant … expired`.
3. **May it reach this host?** It must be on the grant's `hosts`. Otherwise → `host X not allowed`. This applies **with or without a placeholder**: no grant means no network ("option B").
4. **Placeholders.** Scan every header for `ANGBAND_PH_*`, decoding `Authorization: Basic` first. Each placeholder must be:
   - for a secret the agent was granted;
   - on a host the secret allows;
   - in a header (**surface**) the secret allows (`authorization`, `x-api-key` …);
   - for a `github-app` secret's owner placeholder (`…__<OWNER>`, step 14a), an owner the grant's scope names.

   Anything else → **leak**, 403, logged with `leak: true`. A `github-app` secret's plain placeholder when its scope
   spans several organizations → denied (`ambiguous_installation`): which installation is unsaid
   ([page 4](04-credential-sources.md#github-app-installation-tokens)).
5. **Swap.** Replace each placeholder with the real value, obtained from its source ([page 4](04-credential-sources.md)) and narrowed to the agent's scope, if any. Re-encode `Basic` for git.
6. **Inject.** For each granted injected secret whose hosts include this one, set its header (overwriting the agent's, and any swap in that header). Two for one header → denied (`credential_unavailable`), rather than picking one. Return the headers to overwrite.
7. **Log** the decision as (agent, pod, host, method, path, secrets used). **Never a value.**

## Caller identity by pod IP

The gateway terminates the agent's TLS, so the hop from the agent to the gateway can't also be Istio mTLS. The caller is identified by its **source pod IP**, which needs no source NAT between the pod and the gateway (true on OrbStack, T1c; recheck on your network plugin).

The pod informer must be careful:
- **map only `Running` pods that aren't terminating** (no `deletionTimestamp`);
- **remove entries by UID,** so a late event for an old pod can't evict a new pod that reused its IP (unit tests);
- pods are mapped before kubelet reports them Ready, so **no timing gap at start** (T8e);
- a deleted pod is unmapped in **0.1 s** (T10b);
- a StatefulSet pod that restarts gets a new IP, and the informer remaps it before it's Ready (T63).

## The secret catalog

The ConfigMap `angband-grants` (egress namespace) defines what each secret *is*:

```yaml
secrets:
  GITHUB_TOKEN:                                    # source: file (the default)
    placeholder: ANGBAND_PH_GITHUB_TOKEN
    hosts: [github.com, api.github.com]
    surfaces: [authorization]
  ANTHROPIC_API_KEY:
    placeholder: ANGBAND_PH_ANTHROPIC_API_KEY
    hosts: [api.anthropic.com]
    surfaces: [x-api-key]
  ANTHROPIC_FEDERATED:                             # minted on demand
    placeholder: ANGBAND_PH_ANTHROPIC_FEDERATED
    hosts: [api.anthropic.com]
    surfaces: [authorization]
    source: {type: anthropic-wif, federationRuleId: fdrl_…, organizationId: …, workspaceId: wrkspc_…}
  GITHUB_APP_RW:
    placeholder: ANGBAND_PH_GITHUB_APP_RW
    hosts: [github.com, api.github.com]
    surfaces: [authorization]
    source: {type: github-app, clientId: Iv23…, installationId: "…", privateKey: GITHUB_APP_PRIVATE_KEY,
             permissions: {contents: write}}   # no repositories: the installation's (an optional list is a ceiling)
  MIRROR_READ:                                     # injected: no placeholder (page 11)
    hosts: [repo1.maven.org, repo.maven.apache.org]
    inject: {header: Authorization, scheme: basic} # the value is user:password
```

- **Who may get each secret is not here.** That's the AgentGrant ([page 5](05-grants.md)).
- Static values come from files named after the secret, in the mounted Secret `angband-real-secrets` (written by External Secrets from the store). When the kubelet swaps in new files, angband-authz reloads them within 10 s, with no restart.
- **Injected secrets** (`inject`) have no placeholder and no surfaces: angband-authz sets the header itself on every request of an agent granted the secret, to one of its hosts, overwriting what the agent sent. Schemes: `basic` (the value is `user:password`), `bearer`, `none` (the value as is). Values come from files only. They exist for a corporate repository manager's read account behind an external cache backend ([page 11](11-artifact-cache.md#a-corporate-repository-manager-instead)): the agent's tools must not be configured, and the agent must not hold anything of it.
- **A bad catalog is rejected as a whole and the previous one is kept.** Strict parsing: unknown fields, a missing placeholder, hosts or surfaces, or settings of another source type are all errors.

## Failure behaviour

| Situation | Behaviour |
|-----------|-----------|
| angband-authz down | The gateway denies everything (T14) |
| Starting up | gRPC health stays `NOT_SERVING` until the pod, catalog and grant caches are synced: an empty policy would mean deny |
| Stopping (SIGTERM: a rollout, a deletion, an eviction) | Health turns `NOT_SERVING` at once, the replica **keeps answering for the drain** (`authz.drainSeconds`, 10 s) while the gateways drop its endpoint, then stops gracefully. Its caches stay live meanwhile. Stopping at once would deny the checks still on their way (Envoy fails closed) |
| One replica crashes (SIGKILL, a node lost) | The other keeps serving. Checks in flight on the crashed one are denied; Envoy doesn't retry ext_authz. Measured on OrbStack: 3 SIGKILLs at ~60 checks/s denied nothing (a check lasts about a millisecond), but that's luck, not a promise |
| A secret's value is missing, or its source isn't configured | **Only that secret is unavailable**: requests using it get `credential unavailable for secret X`, everything else works. (At first, one missing value rejected the whole catalog, and after a restart *every* request was denied.) |
| A minting source fails (Anthropic 401, GitHub 404) | That request is denied, never forwarded (`UAEX`), and the next request retries (T36, T47) |
| Configuration left as a placeholder (`fdrl_...`, `__WIF_RULE_ID__`) | Treated as "not configured", never sent upstream. IDs are checked as `<prefix><letters and digits>`. |
| A token URL in the catalog points elsewhere | Refused: token endpoints must be `https` on `api.anthropic.com` or `api.github.com`; more only through the Deployment's `ANGBAND_EXTRA_TOKEN_HOSTS` (T55). Google's is in no catalog: it's fixed in the program. |

**Keep internal details out of what the agent sees.** The 403 body carries a short reason (`angband-authz: credential unavailable for secret X`). The detail (for example `token exchange: HTTP 401 …`) goes to the log only.

## Logs

JSON on stdout, always. With `telemetry.logs: true` (env `ANGBAND_OTLP_LOGS`), every record is **also** exported over OTLP/gRPC to `telemetry.otlpEndpoint`, the same endpoint as the metrics: the same record (message, level, fields, the logger's groups), plus `service.name` = `angband-authz` and `service.instance.id` = the pod. stdout stays the record of last resort: what's logged before export starts, a panic, a collector that's down. Export is batched; a full queue drops records rather than slowing a check. The exporter's own errors go to stdout only.

`path` is the request's path **without its query string**, which can carry a credential (`?access_token=…`); the gateway's OTLP access log drops it the same way. (Until phase 4b the query was logged.)

The fields to grep for:

| `msg` | Fields |
|-------|--------|
| `allow` | `agent`, `pod`, `source`, `host`, `method`, `path`, `secrets` |
| `answer` | the same as `allow`: angband-authz answered `oauth2.googleapis.com/token` itself, with the placeholder ([page 4](04-credential-sources.md#google-cloud-projects)) |
| `deny` | the same, plus `reason`, `leak`, `detail` |
| `federated token minted` / `github app token minted` | `secret`, `expires_in_s`, `renew_in_s`, `took_ms`, and for GitHub `owner`, `installation`, `repositories`, `permissions` |
| `githubinstallation status` / `organization installations changed` / `organization installation removed` | `installation`, `accepted`, `reason`, `message` / `accepted` (the owners) |
| `anthropic organizations changed` / `anthropic organization removed` | `accepted` (the accepted `AnthropicOrganization`s' names) / `organization` |
| `anthropicorganization status` / `anthropicorganization check: Anthropic unreachable, keeping it accepted` (warn) | `organization`, `accepted`, `reason`, `message` / `organization`, `err` ([page 4](04-credential-sources.md#more-anthropic-organizations)) |
| `google token minted` / `google cloud projects changed` / `google cloud project removed` | `secret`, `pool`, `provider`, `expires_in_s`… / `accepted` (their names) / `project` |
| `googlecloudproject status` / `googlecloudproject check: Google unreachable, keeping it accepted` (warn) | `project`, `accepted`, `reason`, `message` / `project`, `err` ([page 4](04-credential-sources.md#google-cloud-projects)) |
| `agentgrant loaded` / `agentgrant status` / `agentgrant removed` | `grant`, `generation`, `accepted`, `reason`, `message` |
| `pod mapped` / `pod removed` | `ip`, `pod`, `agent` |
| `waited for the pod` | the same, and `took_ms`: its first request came before its event |
| `status writer: leading` / `not leading` / `another replica leads` | `lease`, `identity`, `leader` |
| `stopping: not ready, still serving while the gateways update` / `stopped` | `drain` |
| `secret unavailable` | `secret`, `err` |
| `secret store: Transit signing` (start-up) | `addr`, `role`, `mount`: the GitHub App's key is in the store ([page 4](04-credential-sources.md)) |
| `metrics: pushing OTLP` (start-up) / `metrics export failed` | `endpoint`, `interval` / `err` |
| `logs: exporting OTLP` (start-up, stdout only) / `logs: final flush failed` | `endpoint` / `err` |

**Parse them as JSON.** `grep -o '"detail":"[^"]*"'` stops at the first escaped quote ([page 8](08-testing.md)).

## Metrics

angband-authz pushes OpenTelemetry metrics over OTLP/gRPC every 15 s to `telemetry.otlpEndpoint` (env `ANGBAND_OTLP_ENDPOINT`; empty: none). Any OTLP receiver will do; the included one is the collector of [`deploy/monitoring/`](../../deploy/monitoring/README.md), which forwards to Prometheus. Each series carries `service.instance.id` = the pod (Prometheus: `instance`). A collector that's down or missing never stops angband-authz: it logs `metrics export failed` and carries on.

| Metric (OTel name; in Prometheus) | Kind | Attributes |
|---|---|---|
| `angband.authz.decisions` (`angband_authz_decisions_total`) | counter | `decision` (allow, deny), `reason`: a fixed code (`no_grant`, `host_not_allowed`, `credential_unavailable`, …) |
| `angband.authz.leaks` (`…_leaks_total`) | counter | `secret` (the catalog's name), `reason`: a placeholder sent where it mustn't go |
| `angband.authz.mints` (`…_mints_total`) | counter | `source` (`anthropic-wif`, `github-app`), `result` (ok, error) |
| `angband.authz.mint.duration` (`…_mint_duration_seconds`) | histogram | the same |
| `angband.authz.token_cache` (`…_token_cache_total`) | counter | `source`, `result` (hit, miss) |
| `angband.authz.catalog.loads` (`…_catalog_loads_total`) / `values.reloads` | counter | `result` / none |
| `angband.authz.grants` (`…_grants`) | gauge | `state` (accepted, rejected, expired) |
| `angband.authz.up` (`…_up`) | gauge | 1 serving, 0 draining |

**No secret, host or agent name is ever an attribute**: only fixed codes and catalog names, so the series stay few and safe to export. The leak and mint counters start at 0 for every secret when the catalog loads, so the first event shows as an increase. The alerts built on them: [page 9](09-operations.md#alerts).

## Deployment details

- **Two replicas** (`authz.replicas`), a PodDisruptionBudget keeping one available, and a preferred spread across nodes. Each replica watches everything and decides on its own; each caches its own minted tokens (twice the mints, far below the providers' limits).
- **One replica writes AgentGrant status**: the holder of the Lease `angband-authz-status` in the egress namespace. It releases the Lease when it stops, so the other replica takes over at once. Without this, two replicas would race to write the same status.

- **Distroless image, non-root.** It reads the Secret volume through `fsGroup` plus `defaultMode: 0440`. With `0400` the files are root-owned and unreadable (it crashed in phase 3).
- **Its ServiceAccount may:**
  - read pods and AgentGrants in the agents' namespace;
  - update **only** `agentgrants/status`;
  - read the catalog ConfigMap;
  - create tokens for **itself only** (`serviceaccounts/token`, `resourceNames: [angband-authz]`);
  - create Leases, and read and renew **only** `angband-authz-status`, in the egress namespace.
- Its own ServiceAccount name comes from the downward API (`fieldRef: spec.serviceAccountName`).
