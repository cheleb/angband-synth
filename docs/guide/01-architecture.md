# 1. Architecture

## The goal

**Agent pods never hold a real credential.** Not in environment variables, files, the image, or the pod spec. An agent that is prompt-injected, or simply wrong, can only leak a placeholder, which is worthless outside the system.

The second goal follows from the first: **each agent can use only the credentials, and reach only the hosts, it was granted**, and that can be revoked at any time.

## Requirements

| # | Requirement | How it's met |
|---|-------------|--------------|
| R1 | No real secret in the agent pod | Agents get placeholders only; values live in the egress namespace (T15a–d) |
| R2 | Grants per agent, revocable at any time | One `AgentGrant` per agent; deleting it takes effect in 0.1 s (T61) |
| R3 | Leak detection | A placeholder on a host, header or agent it isn't allowed for gets a 403, logged as a leak (T11, T12, T26) |
| R4 | No reflection | Substitution in **headers only**, never bodies (T13) |
| R5 | Fails closed | An unknown host, a direct IP, raw TCP/UDP, outside DNS, or angband-authz being down: all denied (T3, T4, T14) |
| R6 | Clients work unchanged | `curl`, `git`, `gh` and `claude` with ordinary `https://` URLs (T5–T7, T24, T33) |
| R7 | Attributed logs, never values | Each substitution is logged as (agent, host, secret name) (T16, T38, T49) |

## The design

```
 agents' namespace (outside the mesh)          egress namespace                              internet
 ┌────────────────────────────────┐        ┌───────────────────────────────────────┐
 │ agent pod  angband.io/agent=X  │  TLS   │ egress gateway (Envoy)                 │  TLS
 │  git / gh / curl / claude      │───────▶│  8443: decrypt (our CA) → ext_authz ──┼─────▶ github.com,
 │  GH_TOKEN=ANGBAND_PH_…         │ 8443   │        → re-encrypt, verify upstream  │       api.anthropic.com …
 │  trusts only our CA            │        │  8444: pass-through by SNI ───────────┼─────▶ token endpoints
 │  hostAliases → gateway         │        └──────────────┬───────────▲────────────┘
 └────────────────────────────────┘                       │ gRPC Check│ token traffic
   NetworkPolicy: gateway:8443 + DNS only                  ▼           │
   AgentGrant X: secrets, hosts, expiry       ┌──────────────────────────────────────┐
                                               │ angband-authz                         │
                                               │  pod IP → pod → agent → AgentGrant    │
                                               │  catalog: placeholders, hosts, sources│
                                               │  values: Secret | federation | App    │
                                               └──────────────────────────────────────┘
```

**A request, step by step:**
1. The agent calls `https://api.github.com/...` with `Authorization: token ANGBAND_PH_GITHUB_APP_RW`. `hostAliases` send the name to the gateway.
2. The gateway terminates TLS with a certificate from **our CA**, which only agent pods trust. An unknown name has no listener, so the handshake fails.
3. An `AuthorizationPolicy` with `action: CUSTOM` sends the request's headers and the caller's address to angband-authz.
4. angband-authz:
   1. maps the source IP to a running pod, then the pod's `angband.io/agent` label to its `AgentGrant`;
   2. denies unless the grant is accepted and unexpired, and the host is on its list;
   3. scans every header for placeholders, decoding `Basic` credentials first;
   4. denies a placeholder for a secret not granted, or sent to a host or header the secret isn't allowed on (a **leak**);
   5. otherwise allows, **overwriting the header** with the real value, which it mints on demand if needed.
5. The gateway re-encrypts toward the real host and verifies its certificate.

**angband-authz's own traffic** (to mint tokens) leaves through the gateway's second listener, which passes TLS through and routes by name to the token endpoints only. Only the gateway pods can reach the internet at all ([page 7](07-network-lockdown.md)).

## Principles behind the design

1. **Whatever holds the secrets sits outside the agent's pod.** A sidecar shares the agent's network namespace, and Envoy's admin API listens on `localhost:15000`. Sandcat, the local sandbox this design replaces, does the same: the agent shares the WireGuard client's namespace, not mitmproxy's.
2. **Use only standard, stable Istio features:** first-class CRDs that are Stable or Beta. **No `EnvoyFilter`, `WasmPlugin` or Lua.** T17 checks that the cluster has none.
3. **Headers only.** ext_authz can only change headers, and that turns out to be a security feature: swapping inside bodies would let an agent write the placeholder into a GitHub issue and read the real token back (T13).
4. **Fail closed everywhere.** An unknown caller, host or secret, a missing value, or a component that is down all mean deny.
5. **Separate *what* a credential is from *who* gets it.** The catalog (egress namespace) defines secrets; an AgentGrant (agents' namespace) can only reference and narrow them ([page 5](05-grants.md)).
6. **Short-lived credentials where possible.** Federation and GitHub App tokens are minted on demand and renewed before expiry; the agent never sees them either way ([page 4](04-credential-sources.md)).

## Alternatives, and why they lost

| Idea | Why not |
|------|---------|
| ext_authz **adds** a header; agents call plain `http://` base URLs; no CA | Every harness would need a plain-HTTP base URL, and `gh` can't do it. No leak detection. |
| Sandcat's full model (placeholders swapped anywhere, including URLs and bodies) with `ext_proc` | `ext_proc` is only reachable through `EnvoyFilter` (Alpha). Body substitution enables reflection attacks. |
| A Wasm plugin | Alpha. Still needs a separate service for identity and grants, and caches secrets in the gateway. |
| The secret in a sidecar, injected with Lua or `ext_proc` inside the pod | The secret sits inside the agent's trust boundary. |
| **Chosen:** decrypt at the gateway, ext_authz (`CUSTOM`), header-only substitution | Stable and Beta features only. Clients unchanged. |

## Components

| Component | Where | Role |
|-----------|-------|------|
| Egress gateway `angband-egress` | egress namespace | The only path out: decrypts agent traffic (8443), passes authz's token traffic through (8444) |
| `angband-authz` | egress namespace | ext_authz decisions, placeholder swap, credential minting, grant status |
| Secret catalog (`angband-grants` ConfigMap) | egress namespace | What each secret is |
| Real values (`angband-real-secrets` Secret) | egress namespace | Static secrets and the GitHub App's private key, copied from the store (OpenBao) by External Secrets; readable by angband-authz only |
| `AgentGrant` CRD | cluster (definition), agents' namespace (objects) | Who gets what |
| Agent pods / StatefulSets | agents' namespace | The harnesses, with placeholders and our CA |
| Our CA | the gateway's TLS Secret, a ConfigMap in the agents' namespace | Lets the gateway decrypt agent traffic |
