# Secret-injection spike: final report

**Status: closed on 2026-12-01. This directory is a frozen reference.** The how-to built from it is [`docs/guide/`](../../docs/guide/README.md).

## The question

Angband Synth replaces Sandcat (a local Docker sandbox: mitmproxy plus WireGuard) with Istio on Kubernetes. Sandcat's hardest feature to replace is **secret injection**: agents use placeholders, and the proxy swaps in real credentials, so agents never hold them. Istio has no such feature.

> **Can Istio inject secrets so that AI agents never hold a real credential, using only standard, stable Istio and Kubernetes features?**

## The answer

**Yes.** The egress gateway decrypts agent HTTPS with certificates from a CA only agents trust. An ext_authz service, `angband-authz` (`AuthorizationPolicy action: CUSTOM`), swaps placeholders for real values **in headers only**, per agent. The gateway re-encrypts toward the real host and verifies its certificate.

- No `EnvoyFilter`, no `WasmPlugin`, no Lua. External Authorization is Beta in Istio 1.32; everything else is Stable or core.
- `curl`, `git`, `gh` and `claude` work **unchanged**, with ordinary `https://` URLs.
- The final suite, `./tests.sh phase1 … phase9` (with phase 8b), passes **109/109 in one run**, on OrbStack Kubernetes 1.36.5 with Istio 1.32.0.

## What was built and proven, phase by phase

| Phase | Date | What | Result |
|-------|------|------|--------|
| 1 | 11-29 | The gateway decrypts and re-encrypts; upstream certificates are verified | ✅ |
| 2 | 11-29 | Lockdown: agents reach only the gateway and DNS | ✅ |
| 3 | 11-29 | ext_authz header substitution: Bearer, token, Basic (git) | ✅ |
| 4 | 11-29 | Per-run identity (pod IP → label) and grants; revocation in 0.1 s | ✅ |
| 5 | 11-29 | Leaks, reflection, failure, logs | ✅ 45/45 (phases 1–5) |
| 6a | 11-29 | LLM traffic with a static key; the `claude` harness | ✅ 59/59 |
| 6b | 11-29 | Anthropic workload identity federation: no stored Anthropic key | ✅ 69/69 |
| 7 | 11-30 | GitHub App installation tokens: no stored PAT, narrowed tokens | ✅ 82/82 |
| 8 | 11-30 | The egress namespace locked down; token endpoints limited in code | ✅ 10/10, and 82/82 under it |
| 9 | 11-30 → 12-01 | The `AgentGrant` CRD; a long-lived agent per repo; per-agent GitHub scope | ✅ 9/9, suite 101/101 |
| 8b | 12-01 | One exit to the internet (the gateway), limited to named hosts | ✅ 18/18, **suite 109/109** |

**Against the requirements:**

| Requirement | Evidence |
|-------------|----------|
| R1: no real secret in the agent pod | No token in the environment, `/proc/1/environ`, filesystem or spec; no Secret in the agents' namespace. The leak detector is first checked against the deployed secrets (T15). |
| R2: per-agent grants, revocable | AgentGrant per agent; deletion takes effect in 0.1 s (T9, T61); `expiresAt` (T62); garbage-collected with the agent (T63b) |
| R3: leak detection | A placeholder on a host, header or agent it isn't allowed for → 403, never forwarded (`UAEX`) (T11, T12, T26, T35, T46) |
| R4: no reflection | An issue created with the placeholder as its body stores the literal placeholder (T13) |
| R5: fails closed | Unknown hosts, direct IPs, ssh, outside DNS → blocked; angband-authz down → 403 (T3, T4, T14); minting failures → denied (T36, T47) |
| R6: clients unchanged | curl, git clone/push, gh, claude including streaming, tools and `--continue` (T5–T7, T21–T25, T33, T63) |
| R7: attributed logs, no values | Every decision logged with agent, host and secret names; no token, JWT or key in any log (T16, T38, T49) |

## The architecture we ended with

```
agent ──8443 (decrypted, ext_authz)──┐
                                      ├─ gateway ── named hosts only ──▶ internet
authz ──8444 (pass-through, by SNI)──┘
authz ──▶ API server, kube-dns          (no internet)
```

- **Agents:**
  - outside the mesh, PSA `restricted`, no ServiceAccount token;
  - placeholders only, trusting only our CA;
  - NetworkPolicy: the gateway on 8443 and DNS only.
- **angband-authz:**
  - identifies the caller by pod IP → label → AgentGrant;
  - swaps placeholders in allowed headers;
  - mints short-lived credentials on demand: Anthropic federation (600 s) and GitHub App tokens (1 h), alongside static secrets.
- **Grants:**
  - the catalog (egress namespace) says what each secret is;
  - an `AgentGrant` per agent (agents' namespace) says who may use it, and can only narrow it;
  - shape is checked by the API server (CEL), meaning by angband-authz (status `Accepted`).
- **The egress namespace is locked down too:** only the gateway pods can reach the internet, and only configured hosts.
- **Agents are long-lived, one per repo:** a StatefulSet with a workspace volume, driven through `kubectl exec` (`scripts/agent.sh`).

Details: [`docs/guide/01-architecture.md`](../../docs/guide/01-architecture.md).

## Decisions taken

| Date | Decision | Why |
|------|----------|-----|
| 11-28 | Standard, stable Istio features only | Maintainability; rules out `EnvoyFilter`, Wasm, Lua |
| 11-28 | Decrypt at the gateway + ext_authz, header-only substitution | The only stable path; header-only also blocks reflection |
| 11-29 | Option B: no grant → no network at all | A run reaches only its own hosts, with or without placeholders |
| 11-29 | LLM credentials: static key first, then federation, **both kept** | Simplicity now, no stored secret later; each agent gets one or the other |
| 11-30 | GitHub App tokens next to the PAT, both kept | Short-lived, narrowed tokens; the PAT stays for simple setups |
| 11-30 | Lock down the egress namespace | It holds every secret; any pod could call angband-authz before |
| 11-30 | One long-lived agent per repo (StatefulSet), driven by a CLI; `AgentGrant` instead of `RunGrant` | A warm workspace and conversation; the grant model also fits future short-lived Jobs |
| 12-01 | One exit to the internet through the gateway | NetworkPolicy can't name hosts; the same design works on OrbStack and in production |

**Rejected alternatives:**
- plain-HTTP base URLs with header injection;
- `ext_proc` and body substitution (Alpha via `EnvoyFilter`, and reflection attacks);
- a Wasm plugin;
- secrets in a sidecar or in the pod;
- a sidecar on angband-authz with `REGISTRY_ONLY`.

Reasons: [`docs/guide/01-architecture.md`](../../docs/guide/01-architecture.md) and [`07-network-lockdown.md`](../../docs/guide/07-network-lockdown.md).

## Key numbers

| Measure | Value |
|---------|-------|
| Grant revocation (delete → 403) | 0.1 s |
| Deleted pod removed from the identity map | 0.1 s |
| First byte of a streamed response | 0.5 s of 1.5 s |
| Longest stream completed without route timeouts | 32 s |
| Largest request body | 700 KB |
| Federated token renewal | 3 exchanges in ~140 s with the cache capped at 60 s, 0 failed requests |
| GitHub App token renewal | 3 mints in ~140 s, 0 failed requests |
| Extra hop for token traffic through the gateway | +16 ms per federated mint (median 176.5 → 192.5 ms) |
| Repo agent start (`agent.sh up`) | 6–10 s, 0 denies |
| Repo agent teardown (grant + pod + volume) | 1.5 s (31.7 s before the SIGTERM fix) |
| Cost of a full suite run | well under $0.10 (Haiku and `count_tokens`) |

## Findings that weren't expected

- The `istio/gateway` Helm chart lagged behind `istiod`, so the gateway was installed with `istioctl`.
- `IST0129` warns about missing CA certificates, yet upstream verification is on by default.
- The gRPC ext_authz header override works upstream, although Istio's docs don't say so.
- Anthropic federation needs a **Team** organization. The Console wizard only takes public issuers; the Admin API takes inline keys.
- Kubernetes ServiceAccount tokens carry a `jti`, so each federation exchange needs a **fresh** token from the TokenRequest API.
- `gh auth status` works with an App installation token.
- `istiod` opens a Gateway port that the istioctl Service doesn't expose.
- GitHub's limit of 60 unauthenticated requests per hour per IP, and a degrading third-party test host, both produced failures that looked like ours.

The full list, with evidence, is in [`docs/learnings.md`](../../docs/learnings.md).

## Limitations still open

- The gateway pods' IP-level rule is "public 443". Production adds a perimeter firewall or network-plugin domain rules.
- Data can still be sent **to** allowed hosts in bodies.
- Hosts passed through without decryption (registries) skip angband-authz.
- Identity by pod IP needs no source NAT. Everything was measured on one quiet OrbStack node.
- Not tested: the JVM truststore (Orca); `codex`, `opencode`, `pi`, `gemini`; cert-manager and trust-manager; short-lived Job agents.

## What carries over, and what gets rebuilt

| Keep (design and code) | Rebuild |
|-------------------------|---------|
| The design: gateway decryption, ext_authz, header-only placeholders, catalog vs grants, one exit | Everything under `spike/`, names `angband-spike*` → real components and namespaces |
| angband-authz's Go code and unit tests (identity, substitution, sources, grants, egress) | `kubectl apply` by hand → ArgoCD with Helm or Kustomize |
| The `AgentGrant` CRD | The openssl CA → cert-manager + trust-manager |
| The NetworkPolicies and Istio resources | Secrets from laptop files → a secret store or KMS |
| The test cases, as the specification of end-to-end tests | `tests.sh` (bash) → Go end-to-end tests in CI |
| `docs/learnings.md` and `docs/guide/` | `agent.sh` (bash) → a Go CLI and control-plane service; later Orca |
| | angband-authz: one replica → several replicas, metrics, alerts |
| | OrbStack assumptions → rechecked on the target cluster |

## Where to find things

| What | Where |
|------|-------|
| The design, the requirements, results per phase | [`specs/secret-injection.md`](../../specs/secret-injection.md) |
| The execution plan, every test and its evidence | [`PLAN.md`](PLAN.md) |
| Setting up the spike | [`README.md`](README.md) |
| The guide (by topic) | [`docs/guide/`](../../docs/guide/README.md) |
| The raw log of lessons | [`docs/learnings.md`](../../docs/learnings.md) |
| Code | `angband-authz/`, `manifests/`, `scripts/`, `tests.sh` |
