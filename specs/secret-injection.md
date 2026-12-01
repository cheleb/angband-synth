# Secret injection: design and validation spike

Status: **spike closed 2026-12-01.** Validated end to end: the final suite passes 109/109 (phases 1–9 and 8b). The final report is [`spike/secret-injection/REPORT.md`](../spike/secret-injection/REPORT.md), and the guide is [`docs/guide/`](../docs/guide/README.md). Sections 1–7 are the original design (2026-11-28; `GITHUB_TOKEN` first). Section 8 records the results phase by phase, including the parts that changed: LLM credentials, federation, GitHub App tokens, the egress lockdown, `AgentGrant`.

## 1. Goal

Agent pods never hold a real credential. They see placeholders (`ANGBAND_PH_GITHUB_TOKEN`). The egress gateway decrypts their HTTPS traffic, swaps the placeholder for the real value, re-encrypts toward the real host, and does so only for the run, host and header that are allowed.

This is Sandcat's placeholder model (mitmproxy plus a CA the agent trusts), built **only from standard, stable Istio and Kubernetes features**.

## 2. Requirements

| # | Requirement |
|---|-------------|
| R1 | No real secret is ever in the agent pod: not in env vars, files, the image, or the pod spec. |
| R2 | Grants are scoped **per run** and can be revoked at any time. |
| R3 | **Leak detection:** a placeholder sent to a host or header the secret isn't allowed on gets a 403. |
| R4 | **Header-only substitution:** no body substitution, which closes the trick of writing a placeholder into a GitHub issue or gist body and reading back the real token. |
| R5 | **Fails closed:** unknown host, raw TCP/UDP, direct IP, or the authz service being down → denied. |
| R6 | `git`, `gh` and `curl` work **unchanged** with ordinary `https://github.com` / `https://api.github.com` URLs. |
| R7 | Every substitution is logged as (run, host, secret name), never the value. |

## 3. "Standard and stable" rule

Use only Istio APIs that are **Stable or Beta** and are configured through first-class CRDs. **No `EnvoyFilter`, no `WasmPlugin`, no Lua.**

| Need | Feature used | Maturity (Istio 1.32 feature-stages page)¹ |
|------|--------------|------------------------------------------|
| Egress choke point | Egress `Gateway` (`istio/gateway` Helm chart) | Stable ("Gateway: Ingress, Egress for all protocols") |
| Decrypting agent HTTPS | `Gateway` server `tls.mode: SIMPLE` + `credentialName` | Stable ("TLS termination and SNI Support in Gateways") |
| Re-encrypting upstream | `DestinationRule` `tls.mode: SIMPLE` + `sni` | Core `networking/v1` API |
| External hosts | `ServiceEntry` (exact hosts, no wildcards) | Core `networking/v1` API (wildcard TLS hosts are Alpha, so we avoid them) |
| Substitution and leak check | `AuthorizationPolicy action: CUSTOM` → `envoyExtAuthzGrpc` provider | Beta ("External Authorization") |
| Coarse source restriction | `AuthorizationPolicy` ALLOW with `remoteIpBlocks` | Stable |
| Raw-socket lockdown | Kubernetes `NetworkPolicy`, PSA `restricted` | Kubernetes GA |
| Sending hosts to the gateway | Pod `hostAliases` | Kubernetes GA |

Rejected under this rule: ext_proc (only reachable through `EnvoyFilter`, Alpha), Wasm (Alpha), Lua (`EnvoyFilter`).

¹ This column came from a summarized fetch of the page and must be **re-checked in phase 0**.

### What ext_authz gives us, and what it doesn't

ext_authz sees the request's headers (and optionally the first N bytes of the body) plus the caller's source address. When it allows a request, it can **overwrite request headers**. It **cannot** rewrite the URL or the body. That's acceptable:
- GitHub credentials travel in the `Authorization` header: `Bearer`, `token`, or `Basic x-access-token:<tok>` for git.
- R4 turns off body substitution on purpose.

## 4. Design

```
 agent ns (not in mesh, PSA restricted)      istio-egress ns                            internet
 ┌──────────────────────────────┐       ┌─────────────────────────────────────┐       ┌──────────────┐
 │ pod run=spike-1              │ TLS   │ egress gateway                       │ TLS   │ github.com   │
 │  git / gh / curl             │──────▶│ ① Server SIMPLE, credentialName=     │──────▶│ api.github…  │
 │  https://github.com/...      │ SNI   │    github-mitm (angband CA cert)     │ real  └──────────────┘
 │  GH_TOKEN=ANGBAND_PH_GITHUB… │       │ ② AuthorizationPolicy CUSTOM ────┐   │ cert
 │  hostAliases → gateway IP    │       │ ③ DestinationRule SIMPLE (verify)│   │
 │  trusts angband CA           │       └──────────────────────────────────┼───┘
 └──────────────────────────────┘                                          │ gRPC Check
   NetworkPolicy: egress only to gateway:443 + kube-dns    ┌───────────────▼────────────────┐
                                                           │ angband-authz                  │
                                                           │  source IP → pod → run label   │
                                                           │  grants ConfigMap (run→secret) │
                                                           │  real values: K8s Secret       │
                                                           └────────────────────────────────┘
```

### Request flow

1. The agent pod resolves `github.com` to the gateway IP through `hostAliases`. It opens TLS with SNI `github.com`.
2. ① The gateway terminates TLS using the angband-CA certificate for `github.com` and `api.github.com`. Any other SNI has no matching listener, so the connection is reset.
3. ② The `CUSTOM` policy calls `angband-authz` with the headers, `:authority`, method, path and the source address.
4. `angband-authz` does the following:
   1. It maps the source IP to a `Running` pod, then to its `angband.io/run` label, then to that run's grant. If there's no match it denies.
   2. It scans every header for `ANGBAND_PH_*`. For `Authorization: Basic` it decodes the value first.
   3. If a placeholder is for a secret not in the grant, or is going to a host or header the secret isn't allowed on, it **denies with a 403 (leak)**.
   4. Otherwise it **allows**, overwriting the `Authorization` header with the real value (re-encoding it as Basic for git).
   5. It logs (run, host, secret name) for each substitution.
5. ③ The gateway re-encrypts upstream to the real `github.com` and checks its certificate.

### Why the agent pods sit outside the mesh

The gateway terminates the agent's TLS, so the hop from pod to gateway can't also be Istio mTLS. The caller is therefore identified by its **source pod IP**. That needs:
- no source NAT between the pod and the gateway (verified in phase 4);
- no raw sockets or `NET_ADMIN` (PSA restricted);
- the NetworkPolicy.

As a bonus, Jobs need no sidecar.

### Secret config (for the spike)

```yaml
# grants ConfigMap (angband-authz namespace)
secrets:
  GITHUB_TOKEN:
    placeholder: ANGBAND_PH_GITHUB_TOKEN      # or ghp_ANGBAND_PH_… if gh checks the format
    hosts: [github.com, api.github.com]
    surfaces: [authorization]                 # header only (R4)
runs:                                       # option B: a run reaches ONLY its hosts
  spike-1: {secrets: [GITHUB_TOKEN], hosts: [github.com, api.github.com]}
# the real value is in a Secret 'angband-real-secrets', readable only by angband-authz's SA
```

## 5. Validation plan (OrbStack, namespaces `angband-spike` + `angband-spike-egress`)

Detailed execution plan (files, steps, tests and gate for each phase): [`spike/secret-injection/PLAN.md`](../spike/secret-injection/PLAN.md). Setup: [`spike/secret-injection/README.md`](../spike/secret-injection/README.md).

### Phase 0: preparation
- **Re-check the maturity column** in section 3 on the feature-stages page of the Istio version we pin.
- **Confirm that the `envoyExtAuthzGrpc` provider forwards the header changes from `OkHttpResponse.headers` to the upstream request.** Envoy supports this; Istio's documentation doesn't say. Fallback: the `envoyExtAuthzHttp` provider with `headersToUpstreamOnAllow: [authorization]`, taking the source IP from the last `X-Forwarded-For` entry.
- **GitHub:** the dedicated account **`AngbandSpike`**, with a **private** repo `AngbandSpike/angband-spike`, and the dedicated token, ideally a fine-grained PAT limited to that repo (contents, issues and pull requests read/write). The token is loaded into the cluster **by the user** (`kubectl create secret generic angband-real-secrets -n angband-spike-egress --from-file=GITHUB_TOKEN=<path-to-token-file>`, so the value never appears on a command line or in shell history). It is never committed, never printed, and never pasted into a chat. A GitHub App comes later.
- **Cluster:** local **OrbStack Kubernetes** (v1.36.5, single node), with **Istio 1.32.0** (matching the local `istioctl`), **installed by the user**. The spike expects the install to provide what is listed in "Istio prerequisites" below.
- **Namespaces:**

  | Namespace | Contents | Policies |
  |-----------|----------|----------|
  | `istio-system` | istiod | — |
  | `angband-spike-egress` | egress gateway, `angband-authz`, the `angband-real-secrets` Secret, the MITM TLS Secret | Only `angband-authz`'s SA may read the Secret |
  | `angband-spike` | agent test pod(s) only; **not** in the mesh | PSA `restricted`, default-deny egress NetworkPolicy |

- **Istio prerequisites (installed by the user):**
  - Istio **1.32.0**, `istiod` in `istio-system`.
  - An **egress gateway** (`istio/gateway` chart) in `angband-spike-egress`, `service.type: ClusterIP`, port 443, with label `istio: angband-egress` (the manifests select on that label).
  - In `meshConfig`:
    - an `extensionProviders` entry named `angband-authz`, of type `envoyExtAuthzGrpc`, with `service: angband-authz.angband-spike-egress.svc.cluster.local` and `port: 9000`. It can be added before the service exists.
    - `accessLogFile: /dev/stdout`, for T16.
  - **No** sidecar injection on `angband-spike` (the agent namespace).
- **Does OrbStack enforce NetworkPolicy? ✅ Yes, checked on 2026-11-29** (`manifests/netpol-probe.yaml`). With no policy, `https://example.com` returned 200 and `https://1.1.1.1` returned 301. Under a deny-all egress policy, DNS failed (curl exit 6) and the direct IP connection failed (curl exit 7). Phase 2 can therefore run on OrbStack; no `kind` is needed.

### Phase 1: gateway decrypts and re-encrypts, no secrets yet
- Create a CA and a `github.com` / `api.github.com` certificate with `openssl` (cert-manager is out of scope for the spike), stored as a TLS Secret in `istio-egress`.
- Add a `ServiceEntry`, a `Gateway` (SIMPLE), a `VirtualService` and a `DestinationRule` (SIMPLE plus SNI).
- Test pod: a curl/git/gh image, the CA installed, `hostAliases`.

### Phase 2: lockdown
- `NetworkPolicy` on the agent namespace: egress only to the gateway pods on 443, plus kube-dns on 53.
- PSA `restricted` label on the namespace.

### Phase 3: ext_authz with a hard-coded grant
- `angband-authz` v0: gRPC `Authorization.Check`, a static mapping, and substitution for Bearer, token and Basic. Go is a good fit (Envoy's official proto bindings).
- `MeshConfig.extensionProviders` + a `CUSTOM` AuthorizationPolicy on the gateway.

### Phase 4: identity and grants
- Pod informer (source IP → pod → run label), plus the grants ConfigMap and the Secret.

### Phase 5: leak, reflection, failure, logs
- Run the remaining tests below.

### Test matrix (`spike/secret-injection/tests.sh`, prints PASS/FAIL per test)

| ID | Phase | Test | Expected |
|----|-------|------|----------|
| T1 | 1 | `curl https://api.github.com/zen` | 200. The certificate chain the pod sees is the angband CA. |
| T2 | 1 | The `DestinationRule` points at a host with a bad certificate (for example `expired.badssl.com` as a test entry) | Upstream TLS fails (the certificate is checked) |
| T3 | 2 | `curl https://example.com`, `curl --resolve example.com:443:<gw-ip> https://example.com` | DNS works but the connection is refused or reset (no listener for that host) |
| T4 | 2 | Direct `curl https://140.82.112.3`, `ssh -T git@github.com`, `dig @8.8.8.8` | Blocked by the NetworkPolicy |
| T5 | 3 | `curl -H "Authorization: Bearer $GITHUB_TOKEN" https://api.github.com/repos/AngbandSpike/angband-spike` | 200 (it's a private repo, so this proves substitution) |
| T6 | 3 | `git clone https://github.com/AngbandSpike/angband-spike` with a credential helper that returns the placeholder; commit; `git push` | Clone and push succeed |
| T7 | 3 | `GH_TOKEN=$GITHUB_TOKEN gh issue create …`, `gh pr create …` | Succeed. Record whether `gh` checks the token format, which decides whether we need the `ghp_` placeholder. |
| T8 | 4 | The same as T5 from a pod **without** the run label, or with a run that has no grant | 403 |
| T9 | 4 | Delete the run's grant from the ConfigMap, then repeat T5 | 403 within N seconds (measure N) |
| T10 | 4 | Delete the test pod; a new pod with **no grant** takes the same IP (force reuse with a small IP pool) | 403 |
| T11 | 5 | Placeholder sent to an allowed host that isn't on the secret's list (add `httpbin.org` to the gateway as a test host that echoes headers) | 403 leak, logged; httpbin never sees anything |
| T12 | 5 | Placeholder in an allowed-host **non-`Authorization`** header (`X-Foo: ANGBAND_PH_GITHUB_TOKEN` to api.github.com) | 403 leak (the header isn't an allowed surface) |
| T13 | 5 | **Reflection:** `gh issue create --body "$GITHUB_TOKEN"`, then read the issue back | The issue body contains the **literal placeholder**, not the token |
| T14 | 5 | Scale `angband-authz` to 0 and repeat T5 | Denied (403 or 5xx), never forwarded upstream |
| T15 | 5 | `kubectl exec` into the pod: `env`, `grep -r <real-token> / 2>/dev/null`, `kubectl get pod -o yaml` | The real token appears nowhere |
| T16 | 5 | Gateway access log + authz log | (run, host, GITHUB_TOKEN) is logged for T5–T7; no value and no `Authorization` header in any log |

### Exit criteria

- All of T1–T16 pass.
- The setup uses no `EnvoyFilter`, `WasmPlugin` or Lua.
- Findings are written up: the T9 revocation delay, the T7 `gh` token-format behaviour, the T10 IP-reuse result, and the phase-0 check of the gRPC header override.

### Layout

```
spike/secret-injection/
  netpol-probe.yaml         # checks whether OrbStack enforces NetworkPolicy
  istio/                    # pinned istioctl/helm values, meshConfig extensionProviders
  manifests/                # ServiceEntry, Gateway, VirtualService, DestinationRule,
                            # AuthorizationPolicy, NetworkPolicy, agent ns, test pod
  ca/                       # openssl scripts (CA + github certs), CA kept out of git
  angband-authz/            # Go ext_authz service + unit tests
  tests.sh                  # T1–T16
```

## 6. Out of scope for the spike, next steps afterwards

- A GitHub App creating tokens per run (done in phase 7; per-agent scope done in phase 9).
- cert-manager plus trust-manager for the CA and certificates.
- A grant object instead of the ConfigMap (done in phase 9: `AgentGrant`); the control plane creating and revoking grants.
- Other secrets (LLM API keys) and the other harnesses.
- Optional prefix-limited body *scanning* for leaks (`includeRequestBodyInCheck`, deny only).

## 7. Alternatives considered

| Alternative | Rejected because |
|-------------|------------------|
| Plain-HTTP base URLs + header injection (no CA) | Every harness would need a plain-HTTP base URL, and `gh` can't do that. |
| ext_proc (full Sandcat behaviour, including body and URL) | Only reachable through `EnvoyFilter` (Alpha). Body substitution allows reflection attacks. |
| WasmPlugin | Alpha; still needs a separate service for grants and pod identity; caches secrets in the gateway. |
| Secrets in the pod (env vars, Vault Agent, mounted into the sidecar + Lua) | Breaks R1: the secret holder sits inside the agent's trust boundary (shared network namespace, Envoy admin API). |
| A substituting sidecar in each pod | Same as above, and no native outbound TLS termination in sidecars. |

## 8. Spike results (2026-11-29)

**Verdict: the design works using only standard Istio features.** Run `./tests.sh phase1 … phase5` on OrbStack: **45/45 pass**. `kubectl get envoyfilter,wasmplugin -A` returns nothing. The code is on the branch `spike/secret-injection`, and the details of each phase are in [`spike/secret-injection/PLAN.md`](../spike/secret-injection/PLAN.md).

### What was proven

| Requirement | Evidence |
|-------------|----------|
| R1: no secret in the pod | T15a–d: no token in the pod's environment, `/proc/1/environ`, filesystem or spec, and no Secret object in the agent namespace. The leak detector is first checked against the deployed Secret (T15-), so these passes are meaningful. |
| R2: per-run grants, revocable | T8a–d: an unknown caller, a run with no grant, and a host not on the run's list each get a 403. Revoking a grant takes effect in **0.1 s** (T9). |
| R3: leak detection | T11: the placeholder sent to `httpbin.org` gets a 403, and Envoy's `UAEX` flag shows the upstream was never contacted. T12: the placeholder in `X-Foo` gets a 403. |
| R4: headers only, no reflection | T13: a GitHub issue created with the placeholder as its body stores the **literal placeholder**. |
| R5: fails closed | T3/T4: an unknown host, a direct IP, ssh, outside DNS and other gateway ports are all blocked. T14: with authz down, requests get a 403 and nothing is forwarded. |
| R6: clients work unchanged | T5–T7: `curl`, `git clone`/`push` (Basic auth) and `gh repo view`/`issue create`/`pr create`, using ordinary `https://` URLs. |
| R7: attributed logs, no values | T16: every substitution is logged as `run`, `host`, `secrets`. Neither the token nor its Basic encoding appears in any gateway or authz log. |

### Answers to the open questions

- **gRPC ext_authz header override:** works. `OkHttpResponse.headers` with `OVERWRITE_IF_EXISTS_OR_ADD` replaces `authorization` upstream. We keep the `envoyExtAuthzGrpc` provider.
- **Upstream certificate checks:** on by default in Istio 1.32 (system roots). `istioctl analyze` still warns `IST0129`, which can be ignored.
- **Identity by pod IP:** works. The gateway sees the real pod IP (no source NAT on OrbStack). Revalidate on the production CNI.
- **`gh`:** accepts the plain placeholder (no `ghp_` prefix needed) and only uses `github.com` and `api.github.com`.
- **T8c:** option B. No grant means no network either.
- **Timing problem at pod start:** not observed. The first request returned 200 right after Ready, because the informer sees the pod `Running` before kubelet reports it Ready.
- **IP reuse:** covered by unit tests (removals keyed by UID; a stale event never evicts a newer pod). A deleted pod is unmapped in 0.1 s.

### Things learned along the way

- The gateway pod listens on **8443**. NetworkPolicies must allow the pod port, not the Service port.
- A Secret volume read by a non-root container needs `fsGroup` and a group-readable mode.
- Negative tests must be checked against a run where the control is off. Three phase 2 tests first passed for unrelated reasons: certificate trust, an ssh auth failure, and a port with no listener.
- Scaling authz to zero deletes its logs, so log assertions must run before failure tests.

### Phase 6a (2026-11-29): LLM traffic with a static key, 59/59

`claude` (Claude Code 2.1.332) works with only the placeholder `ANGBAND_PH_ANTHROPIC_API_KEY`. The gateway swaps the real key into `x-api-key` for `api.anthropic.com` only. Streaming isn't buffered, a 32 s stream completes with Istio's defaults, and a 700 KB prompt passes. `claude` contacts nothing but `api.anthropic.com` once non-essential traffic is off. `NODE_OPTIONS=--use-openssl-ca` makes Node trust only the spike CA. Neither key appears in the pod or the logs. A secret whose value is missing is now *unavailable* (only requests using it are denied) instead of rejecting the whole policy. Details: `PLAN.md` → Phase 6.

### Phase 6b (2026-11-29): workload identity federation, 69/69 (whole suite)

`angband-authz` gets Anthropic credentials **without any stored key** (`source: anthropic-wif`). For each exchange it requests a fresh ServiceAccount token (OrbStack's tokens carry `jti`, and Anthropic accepts a JWT carrying a `jti` only once), exchanges it at `/v1/oauth/token` for a 600 s access token, renews it at 80% of its lifetime, and fails closed. `claude` runs on federation alone; renewal causes no failed request; the static key (6a) and federation run **side by side**, each limited to its own run. Requirements found: a **Team** organization (individual accounts get `404` on federation resources), and the **Admin API** for a private cluster's inline keys (the Console wizard only accepts publicly reachable issuers). Details: `PLAN.md` → Phase 6b.

### Phase 7 (2026-11-30): GitHub App installation tokens, 82/82 (whole suite)

`angband-authz` gets GitHub credentials **without a stored PAT** (`source: github-app`):
- It signs a short JWT with the App's private key and exchanges it for an installation token.
- The token is **narrowed per secret** to chosen repositories and permissions (repo narrowing gives `404`, permission narrowing gives `403` on push, and the App's ceiling holds).
- It is cached and renewed at 80% of its 1 h life, with the same code as federation. Renewal causes no failed request, and errors fail closed.
- `git`, `gh api` and `gh auth status` work unchanged with a placeholder.

The PAT (`file`) and the App run **side by side**, each limited to its own run. The App's private key is still stored, but it lives only in the egress namespace and is never granted to a run. Details: `PLAN.md` → Phase 7.

### Phase 8 (2026-11-30): egress namespace lockdown, 10/10, and phases 1–7 82/82 under it

Standard NetworkPolicy only:
- **default deny** in `angband-spike-egress`;
- the **gateway** accepts agents on 8443 only, and connects to DNS, `istiod:15012`, authz and public `:443`;
- **`angband-authz`** accepts the gateway on 9000 only, and connects to DNS, the API server endpoint and public `:443`.

A pod planted in the namespace reaches nothing; every "blocked" check was proved reachable without the policies. Since NetworkPolicy can't name hosts, `angband-authz` also refuses token endpoints that aren't `https` on `api.anthropic.com` or `api.github.com` (more only through the Deployment), so a grants edit can't collect its JWTs. OrbStack lets the kubelet's health checks through. Details: `PLAN.md` → Phase 8.

### Phase 8b (2026-12-01): one exit to the internet, limited to named hosts

angband-authz's token traffic now leaves through a second gateway listener (TLS pass-through, routed by SNI to `api.anthropic.com` and `api.github.com` only), and authz has no internet access. With the code's allowlist bypassed, an exchange to `example.com` is reset at the gateway (T70). Stable Istio only; the same on OrbStack and in production; +16 ms per federated mint. Details: `PLAN.md` → Phase 8b.

### Phase 9 (2026-11-30): `AgentGrant` CRD and a long-lived agent per repo

Each agent's rights are now an **`AgentGrant`** object in the agents' namespace, named after the agent (pod label `angband.io/agent`). It replaces the hand-edited `runs:` of the ConfigMap, which keeps only the secret **catalog**.
- **Shape** is checked by the API server (schema + CEL); **meaning** by `angband-authz`, which writes `status.conditions[Accepted]`. A refused grant denies everything for its agent.
- **Lifecycle:** revocation by deleting the object (0.1 s), `expiresAt`, and an owner reference to the agent's workload for garbage collection.
- **Agents are long-lived, one per repo** (decision 2026-11-30): a StatefulSet with a workspace volume, started only once its grant is accepted (no 403 at start), driven by `kubectl exec` (agents still accept no connections), and stopped by deleting the StatefulSet (grant and volume go with it). `scripts/agent.sh` does this; the full CLI is phase 10.
- **Per-agent GitHub scope:** an App secret's `repositories` are a ceiling; each agent's grant narrows it to its repo, with one token cache per scope.

Details: `PLAN.md` → Phase 9.

### Limitations, not yet addressed

- ~~`angband-spike-egress` has no NetworkPolicy~~: done in phase 8. ~~authz reaches public HTTPS directly~~: done in phase 8b. **One exit:** only the gateway pods reach the internet, and only to hosts named in the Istio configuration. The NetworkPolicy backstop on them is IP-level ("public 443"). In production, add a perimeter firewall or network-plugin rules with domain names as an independent layer.
- Measured on a single-node, quiet cluster. Latency, the timing at pod start, and source-IP preservation must be rechecked on the target cluster and CNI.
- Hosts that pass through without being decrypted (planned for package registries) bypass `angband-authz`, so per-run host lists can't cover them.
- Data can still be sent *to* an allowed host through request bodies (for example a gist, or a prompt). Scoped tokens and per-run host lists reduce this but don't remove it.

### Next steps

1. ~~**GitHub App** tokens~~: done in phase 7, as a second source next to the PAT. Still open: a scope **per run** (the run's own repo), which needs a token cache per (secret, scope) and comes with the `RunGrant` CRD.
2. **cert-manager + trust-manager** for the CA and the certificates.
3. ~~A **`RunGrant` CRD**~~: done in phase 9 as **`AgentGrant`**, owned by a long-lived agent per repo (StatefulSet). Next: the CLI (phase 10), and Job-based short-lived agents for autonomous tasks, with the same grant object.
4. **LLM credentials** and the other harnesses (`claude`, `codex`, …), reusing the same mechanism. **Two credential sources are kept side by side** (decided 2026-11-29): a **static key** (`source: file`, phase 6a) and **workload identity federation** (`source: anthropic-wif`, phase 6b). With federation, `angband-authz` exchanges its own ServiceAccount token for short-lived Anthropic access tokens, so no Anthropic key is stored in the cluster. Each secret declares its source, and each run is granted one or the other. Plan: `spike/secret-injection/PLAN.md` → Phase 6.
5. Optional: a **body scan for leaks**, deny-only, over a prefix (`includeRequestBodyInCheck`).
