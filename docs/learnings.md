# Angband Synth: what we learned

A running log of every lesson from building and testing Angband Synth. The organized version is the guide, [`docs/guide/`](guide/README.md). Keep adding to this log as work goes on, and fold new lessons into the guide.

- **Scope so far:** the secret-injection spike, phases 1–9 and 8b, 2026-11-28 → 2026-12-01 (closed; report: `spike/secret-injection/REPORT.md`).
- **Environment:**
  - OrbStack Kubernetes 1.36.5 (single node, arm64);
  - Istio 1.32.0;
  - Claude Code 2.1.332;
  - GitHub through a dedicated account (`AngbandSpike`);
  - Anthropic API on a Team organization.
- **Result:** the final suite (`spike/secret-injection/tests.sh`, phases 1–9 and 8b) passes **109/109**.

Each entry says **what** we learned, **how we know** (test IDs refer to `spike/secret-injection/PLAN.md`), and, where it matters, **what to do**.

---

## 1. The architecture we ended up with, and why

**The goal:** agent pods never hold a real credential.

**The design that works:**
- Agents see only placeholders (`ANGBAND_PH_<NAME>`).
- All their traffic goes to an Istio **egress gateway**.
- The gateway decrypts it, using certificates from a CA that only agent pods trust.
- It asks `angband-authz` (an ext_authz gRPC service) whether to allow the request.
- `angband-authz` swaps the placeholder for the real value **in an allowed header only**.
- The gateway re-encrypts toward the real host and checks its certificate.

```
agent pod (outside the mesh, PSA restricted)        egress gateway (Envoy)                 internet
 curl/git/gh/claude → https://api.x ──TLS──▶  terminate (spike CA) → ext_authz → re-encrypt ──▶ api.x
 env: X=ANGBAND_PH_X, trusts only spike CA             ▲ AuthorizationPolicy CUSTOM
 hostAliases: api.x → gateway ClusterIP                │
 NetworkPolicy: gateway:8443 + DNS only     angband-authz: pod IP → run → grant → swap header value
                                            values from: file (Secret) | anthropic-wif (federation)
```

**How the design evolved** (each step was a lesson):

| Step | Idea | Why we moved on |
|---|---|---|
| 1 | ext_authz **adds** a header; agents call plain `http://` base URLs; the gateway re-encrypts (no CA) | Every harness would need a plain-HTTP base URL. `gh` can't do it. No leak detection. |
| 2 | Sandcat's model (VirtualLab's local agent sandbox): **placeholders** swapped anywhere (URL, headers, Basic auth, body), mitmproxy plus a trusted CA | Proven with real harnesses, and clients need no changes. That's the model we kept. |
| 3 | Do it with `ext_proc` (can change bodies) | Only reachable through `EnvoyFilter` (Alpha). Body substitution enables **reflection attacks** (see §5). |
| 4 | Wasm plugin | Alpha. Still needs a separate service for identity and grants. Caches secrets in the gateway. |
| 5 | Secret in a sidecar, injected with Lua or ext_proc inside the pod | The secret sits **inside the agent's trust boundary**: shared network namespace, and Envoy's admin API on `localhost:15000`. |
| 6 | **Chosen:** decrypt at the gateway + ext_authz (`CUSTOM` AuthorizationPolicy) + **header-only** substitution | Only Stable/Beta Istio features. No body substitution, which is a feature, not a gap. |

**Rule we adopted:** use only standard, stable Istio features (first-class CRDs). No `EnvoyFilter`, no `WasmPlugin`, no Lua. T17 checks the cluster has none.

**Principle:** whatever holds the secrets must sit **outside the agent's pod**. Sandcat does the same thing: the agent shares the network namespace of `wg-client`, not mitmproxy's.

---

## 2. Istio

### Installation
- **The `istio/gateway` Helm chart lagged behind:** its newest version was 1.30.8 while `istiod` was 1.32.0. Install the egress gateway as a component of `istioctl` instead (`components.egressGateways` in the `IstioOperator` overlay), so it matches `istiod`'s version. File: `spike/secret-injection/istio/mesh-overlay.yaml`.
- **`istioctl install -f overlay.yaml` replaces the whole configuration.** The overlay must carry every option, or anything left out is dropped.
- `meshConfig.extensionProviders` can point at a service that **doesn't exist yet**. Declare it at install time.
- `meshConfig.accessLogFile: /dev/stdout` is needed to see decisions. The default format includes the **downstream address (the pod IP)**, response flags and the SNI.

### Egress gateway
- **The gateway pod listens on 8080 and 8443**; the Service exposes 80 and 443. A `Gateway` resource uses the Service port (443).
- **Decrypting agent HTTPS:** a `Gateway` server with `protocol: HTTPS`, `tls.mode: SIMPLE`, `credentialName: <secret>`. The TLS Secret must be **in the gateway's namespace**. One certificate with several names (SANs) covers several hosts.
- **An SNI the gateway doesn't know has no listener, so the TLS handshake fails** (curl exit 35). That's a free fail-closed for unknown hosts (T3b).
- **The re-encryption pattern that works:** a `ServiceEntry` with port `80/HTTP, targetPort: 443`, `resolution: DNS`; a `VirtualService` bound to the gateway, routing to `<host>:80`; a `DestinationRule` with `portLevelSettings` port 80 `tls: {mode: SIMPLE, sni: <host>}`. Use `exportTo: ["."]` to keep these private to the gateway's namespace.
- **Istio 1.32 checks the upstream certificate by default,** against the system roots. `istioctl analyze` still warns `IST0129` ("no caCertificates"), but T2 proves verification happens: an expired certificate gives `CERTIFICATE_VERIFY_FAILED … certificate_has_expired`. **The warning is misleading here.**
- **After a failed upstream connection, Envoy retries, and the 503 body no longer carries the TLS reason.** Read the gateway access log, not the response body (this was T2's first false failure).
- **HTTP routes have no timeout by default in Istio,** so a 32 s stream completes with no `timeout` setting (T22). Envoy's own 15 s default doesn't apply.
- **Streamed responses (SSE) aren't held back:** first byte at 0.5 s of 1.5 s (T21b).
- Clients talk **HTTP/2** to the gateway without any configuration.

### External authorization (ext_authz)
- `AuthorizationPolicy` with `action: CUSTOM` and `provider.name` referencing the `envoyExtAuthzGrpc` provider. Maturity on the 1.32 feature-stages page: **External Authorization: Beta**; "Enabling custom filters in Envoy" (EnvoyFilter): Alpha; WebAssembly: Alpha. (These came from a summarized fetch of the page.)
- **The gRPC provider's header override works:** `OkHttpResponse.headers` with `AppendAction: OVERWRITE_IF_EXISTS_OR_ADD` replaces the header **upstream** (T5). The HTTP-provider fallback wasn't needed. Istio's docs don't say this; Envoy's behaviour does.
- **ext_authz can only change headers,** not the URL or the body. With header-only substitution, that's enough.
- **ext_authz doesn't read bodies** unless configured to. So **no buffering limit** applies: a 700 KB prompt passes (T23).
- **The check request carries the caller's address** (`attributes.source.address`): the real pod IP, because there's no source NAT on OrbStack (T1c).
- **When the authz service is down, requests are denied** (403) by default (T14).
- **Requests denied by ext_authz carry the `UAEX` flag in the gateway log,** with no upstream host, which proves the upstream was never contacted (T11).

---

## 3. Kubernetes and OrbStack

- **OrbStack enforces NetworkPolicy,** even though no network-plugin pods are visible. Proven by `scripts/netpol-probe.sh`: without a policy, 200/301; with deny-all, DNS fails (exit 6) and connections fail (exit 7).
- **NetworkPolicy is checked after the ClusterIP is translated to the pod,** so allow the gateway **pod port 8443**, not the Service port 443. The same holds for the API server: allow its **endpoint** (`192.168.139.2:26443` on OrbStack, from the `kubernetes` EndpointSlice), not `kubernetes.default:443` (phase 8, T53).
- **OrbStack lets kubelet health checks through a default-deny ingress policy** (they come from the node). No node `ipBlock` was needed (phase 8). This differs between network plugins: recheck on the target cluster.
- **One exit to the internet, limited to named hosts, with stable Istio only** (phase 8b). angband-authz's token traffic goes through a second gateway listener (`tls.mode: PASSTHROUGH`, `tls` routes by SNI to `resolution: DNS` ServiceEntries), and authz loses direct internet access. Only the gateway pods reach the internet, and only to configured hosts. The same manifests work on OrbStack and in production. Cost: +16 ms per federated mint.
  - **istiod opens a Gateway port the istioctl Service doesn't expose;** a plain Service of our own gives it an address. No change to the mesh installation.
  - **Scope the CUSTOM policy to the agents' port** (`to: [{operation: {ports: ["8443"]}}]`): ext_authz on authz's own traffic would loop.
  - **Pass-through keeps the upstream's own certificate** (GitHub's Sectigo chain, T69), so the client doesn't need our CA and its credentials aren't decrypted again.
  - **In Go, a custom `DialContext` sends every connection to the exit point** while TLS still checks the URL's name.
- **NetworkPolicy has no hostnames.** "HTTPS to the internet" is expressed as `0.0.0.0/0` minus the private, shared and link-local ranges (`10/8`, `172.16/12`, `192.168/16`, `100.64/10`, `169.254/16`). That also keeps pods away from other cluster services, the node and cloud metadata. Narrowing to hosts needs the mesh (`REGISTRY_ONLY`) or a network plugin with FQDN rules.
- **Lock down the namespace that holds the secrets, not just the agents.** Before phase 8, any pod in the cluster could call `angband-authz` and get decisions, and authz and the gateway could connect anywhere. A plain pod planted in `angband-spike-egress` now reaches nothing (T50).
- **To test a distroless pod's network, attach an ephemeral container** (`kubectl debug <pod> -c netprobe --image=<tools image> --profile=general -- sleep …`). It shares the pod's network namespace, so the pod's policies apply. It stays in the spec until the pod restarts.
- **OrbStack's cluster shares Docker's images:** build locally and use `imagePullPolicy: Never`, with no registry.
- **`hostAliases` are a simple, standard way to send chosen hosts to the gateway** (its ClusterIP), without DNS tricks or a mesh.
- **Agent pods sit outside the mesh** (no sidecar, `istio-injection: disabled`). Jobs then never hang on a sidecar, and the gateway is the single enforcement point.
- **PSA `restricted`:** non-root, `seccompProfile: RuntimeDefault`, drop all capabilities, `allowPrivilegeEscalation: false`. Use `readOnlyRootFilesystem` with `emptyDir` for `$HOME` and `/tmp`.
- **A non-root container reading a Secret volume needs `fsGroup` plus `defaultMode: 0440`.** With `0400` the files are root-owned and unreadable (authz crashed in phase 3).
- **Pod informer, identity by pod IP:**
  - only map `Running` pods that aren't terminating (no `deletionTimestamp`);
  - remove entries **by UID**, so a late event for an old pod can't evict a new pod that reused the IP (T10a, unit tests);
  - a pod is `Running` before kubelet reports it Ready, so **no timing problem at pod start** was seen (T8e);
  - a deleted pod is unmapped in **0.1 s** (T10b), and a revoked grant takes effect in **0.1 s** (T9);
  - on OrbStack we can't force a new pod onto a given IP, so IP reuse is covered by unit tests.
- **ServiceAccount tokens (OrbStack):** `iss: https://kubernetes.default.svc.cluster.local` (not public); signed `RS256` with a `kid`; **they carry `jti`**. Public keys: `kubectl get --raw /openid/v1/jwks`. Issuer: `kubectl get --raw /.well-known/openid-configuration`.
- **Requesting a token for a pod's own ServiceAccount:** a Role with `serviceaccounts/token: create` and `resourceNames: [<own SA>]`. Check with `kubectl auth can-i create serviceaccounts/<sa> --subresource=token --as=system:serviceaccount:<ns>:<sa>` (own: yes, `default`: no).
- The pod's own ServiceAccount name is available through the downward API: `fieldRef: spec.serviceAccountName`.
- **Scaling a Deployment to 0 deletes its pods' logs.** Run log assertions before any failure test that scales down (phase 5's first T16 run read only post-restart logs).
- **A CRD gets real validation from the API server, with stable features only** (phase 9, T59): OpenAPI patterns, `minItems`/`maxItems`, `x-kubernetes-list-type: set`, `format: date-time` (enforced), and CEL rules, including on `metadata.name` and across fields ("every scope must name a granted secret").
- **No code generation is needed to watch a CRD:** a dynamic informer, then a JSON round trip from `unstructured` into a Go struct. Writing `status` needs only `update` on the `…/status` subresource. Write it only when it changes, or your own write triggers the informer again.
- **Owner references do the cleanup:** an AgentGrant owned by the agent's StatefulSet disappears 0.1 s after the StatefulSet (T63b). With `persistentVolumeClaimRetentionPolicy.whenDeleted: Delete`, the workspace volume follows once the pod is gone (the `pvc-protection` finalizer waits for it).
- **A PID 1 that ignores SIGTERM costs the whole grace period.** `sh -c 'mkdir … && trap "exit 0" TERM && sleep infinity & wait'` backgrounds the whole `&&` chain, trap included, so PID 1 had no trap: each pod stop took 30 s (teardown measured at 31.7 s). Separate statements (`mkdir …; trap …; sleep infinity & wait`) bring it to 1.2 s for a pod, 1.5 s for a full teardown.
- **A StatefulSet keeps the pod name across restarts, not the IP** (T63: `.90` → `.91`). Identity by pod IP is fine because the informer remaps the new pod before it's Ready.

---

## 4. Clients and harnesses through a decrypting gateway

**Trusting only the spike CA**, per runtime. That's stricter than adding it to the system bundle, and the network only reaches the gateway anyway:

| Client | Setting |
|---|---|
| curl (OpenSSL) | `CURL_CA_BUNDLE` (and `SSL_CERT_FILE`) |
| git | `GIT_SSL_CAINFO` |
| gh (Go) | `SSL_CERT_FILE` |
| Node (Claude Code) | `NODE_OPTIONS=--use-openssl-ca` plus `SSL_CERT_FILE` (the `NODE_EXTRA_CA_CERTS` fallback wasn't needed) |
| JVM (Orca, scala-cli, coursier) | a truststore is needed. Not tested yet. |

**GitHub**
- **`git` over HTTPS:** a credential helper supplied through environment variables only (`GIT_CONFIG_COUNT/KEY_0/VALUE_0`). It returns `username=x-access-token` and `password=$GITHUB_TOKEN`, which is the placeholder. git sends `Authorization: Basic base64(x-access-token:<placeholder>)`, and the gateway decodes, swaps and re-encodes it (T6).
- **`gh` accepts the plain placeholder.** No `ghp_` prefix is needed. It only uses `github.com` and `api.github.com` (T7).
- A **private** test repo is what makes the check meaningful: 200 with the swap, 404 without credentials (T5/T5b).

**Claude Code (`claude`)**
- Installed with `npm i -g @anthropic-ai/claude-code@<pinned>` on Alpine, plus `ripgrep` and `USE_BUILTIN_RIPGREP=0`.
- **`ANTHROPIC_API_KEY` sends `x-api-key`; `ANTHROPIC_AUTH_TOKEN` sends `Authorization: Bearer`.** Choose the placeholder variable to match the credential source (§6).
- **`claude` accepts the plain placeholder.** No `sk-ant-` prefix is needed (T24).
- **With `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` (and `DISABLE_AUTOUPDATER=1`), `claude` only contacts `api.anthropic.com`.** Verified from its `--debug` log (T24b).
- A multi-step run with tools (`--allowedTools Write --permission-mode acceptEdits`) completes through the gateway (T25).
- Subscription or OAuth logins don't fit this model: their tokens live in the agent's home. Use API keys or federation.

**General**
- **None of the planned fallbacks were needed:** no special placeholder formats, no alternative CA settings, no extra hosts, no route timeouts.
- **`claude -p --continue` carries a conversation across separate `kubectl exec` calls** (T63: a code word given in one command was recalled in the next). It keys on the working directory and keeps sessions under `HOME`, so a long-lived agent puts `HOME` on its workspace volume, and they survive pod restarts.

---

## 5. How secrets are handled

**Placeholders and leak detection (from Sandcat)**
- Each secret has a placeholder, a list of allowed **hosts**, and a list of allowed **surfaces** (headers).
- **A placeholder on the wrong host, in the wrong header, in the URL, or for a secret the run wasn't granted gets a 403, logged as a leak** (T11, T12, T26a–c).
- Basic credentials are **decoded** before scanning, which makes git work.

**Header-only substitution is a security feature**
- Swapping placeholders inside bodies would let an agent write `$TOKEN` into a GitHub issue or gist and read the real token back. Swapping in headers only blocks that: the issue stores the **literal placeholder** (T13).

**Per-run grants: option B, decided for T8c**
- **A request needs:** a known pod, a run label, a grant for that run, and a host on that run's list. Anything else gets a 403, **with or without a placeholder**.
- Pods without a label and runs without a grant get no network at all (T8a–c), and each run reaches only its own hosts (T8d).
- **Limitation:** hosts that pass through without being decrypted (planned for package registries) never reach `angband-authz`, so per-run lists can't cover them.

**Robustness lessons**
- **One missing secret must not take every run down.** At first, a grants file referencing a secret whose value wasn't loaded was rejected as a whole. After a restart there was no policy at all, and **every request was denied**. Now such a secret is marked **unavailable**: only requests using it are denied (`credential unavailable for secret X`), and it's logged when the grants load.
- **Configuration placeholders must be rejected locally.** A `wif.env` still holding the template's `fdrl_...` passed a prefix check and reached Anthropic. IDs are now checked as `<prefix><letters/digits>`, and anything else counts as "not configured".
- **Keep internal error details out of what the agent sees.** The 403 body carries only a generic reason; the detail (for example `token exchange: HTTP 401…`) goes to the authz log only.
- **gRPC health stays `NOT_SERVING` until the pod and grant caches are synced.** Before that the policy is empty, which means deny.

**Where real values live**
- Real values sit only in the Secret `angband-real-secrets`, in `angband-spike-egress`, readable only by `angband-authz`.
- The agent namespace has **no Secret objects at all** (T15d).
- **Tokens are loaded with `--from-file`, never `--from-literal`, and never printed.** `scripts/check-prereqs.sh` only reports whether each key is present.
- **Separate *what* a credential is from *who* gets it** (phase 9). The catalog (egress namespace) defines each secret: placeholder, hosts, source, ceiling. An `AgentGrant` (agents' namespace, created by the control plane) can only reference catalog secrets and narrow them. Whoever creates grants chooses which credentials an agent gets, never where a value comes from or where it may be sent.
- **One grant object per agent, named after the agent,** found from the pod's label and namespace: two grants can't claim the same agent, revocation is `kubectl delete` (0.1 s, T61), expiry is a field (T62), and the grant's status says why it's refused (`UnknownSecret`, `ScopeNotAllowed`, T60/T65).
- **Start an agent only once its grant is accepted** (create grant → wait for `Accepted=True` → create the workload → make it the grant's owner). The repo agent's first request was allowed, with 0 denies (T63).
- **Per-agent narrowing needs a token cache per scope.** Agents with the same repositories share one installation token, and different scopes get different ones (T65). Scopes are normalized (sorted) so `[a, b]` and `[b, a]` share a cache.
- **Configuration that says where to send credentials is itself sensitive.** The grants could set `tokenUrl` and `apiUrl`; whoever could edit the ConfigMap could have sent the ServiceAccount JWT or the App JWT to their own server. Token endpoints are now limited in code to `https` on `api.anthropic.com` and `api.github.com`; more only through the Deployment's `ANGBAND_EXTRA_TOKEN_HOSTS` (phase 8, T55).

---

## 6. Credential sources: a static key and workload identity federation

**Decision:** keep **both** sources for the long term. Each secret declares `source: {type: file | anthropic-wif | github-app}`, and each agent is granted one or the other. They work side by side (T35, T46). **Federation needs no stored Anthropic key at all** (T37b): with `ANTHROPIC_API_KEY` removed from the cluster, federated agents still work, and an agent asking for the static key gets `credential unavailable`, not a crash.

### Static key (`file`), phase 6a
- The value is read from the Secret when the grants load. Rotating it means updating the Secret and restarting `angband-authz`.

### Anthropic workload identity federation (`anthropic-wif`), phase 6b

**The exchange**
- `POST https://api.anthropic.com/v1/oauth/token`, JSON body:
  - `grant_type: urn:ietf:params:oauth:grant-type:jwt-bearer`
  - `assertion`
  - `federation_rule_id`
  - `organization_id`
  - optionally `workspace_id` and `service_account_id`
- The response carries `access_token` (`sk-ant-oat01-…`), `token_type: Bearer` and `expires_in`.
- The token is used as `Authorization: Bearer`. **No beta header is needed.**

**Tokens and their lifetime**
- **A JWT carrying a `jti` can be exchanged only once per issuer.** Kubernetes tokens carry one, so **request a fresh token through the TokenRequest API for every exchange**. Re-reading the mounted file doesn't work, because the kubelet only rotates it occasionally.
- **Lifetime:** the rule's `token_lifetime_seconds` (600). `angband-authz` renews at **80%** (8 min), runs one exchange at a time, and keeps the cache across grant reloads.
- **Measured:** with the cache capped at 60 s, 3 exchanges in about 140 s and **0 failed requests** (T34).
- **The cache lives in memory,** so after a restart the first federated request waits for one exchange.

**A private cluster works**
- **Anthropic never connects to the cluster.** The cluster's **public keys are uploaded once** (`jwks: {type: inline, keys: [...]}`), and the issuer URL is only compared, as text, with the token's `iss`. The only requirement is that `angband-authz` can reach `api.anthropic.com` **outbound**.
- Inline keys never refresh by themselves. **After the cluster's signing key rotates, re-upload them** (`scripts/wif-rotate-jwks.sh`).

**Account and setup requirements (found the hard way)**
- **Federation requires a Team (or larger) organization.** On an *individual* account, the federation endpoints return `404 not_found_error` even with a valid `org:admin` token, while `/me` and the workspace listing work. Converting the organization to a Team fixed it.
- **The Console's "Connect workload" wizard only accepts publicly reachable issuers.** It won't submit unless the "discovery document and JWKS are reachable from the public internet" box is checked. For a private cluster, **use the Admin API** (`scripts/wif-setup.sh --apply`), which accepts inline keys.
- **Admin API access:**
  - install `ant` with `brew install anthropics/tap/ant`;
  - log in with `ant auth login --profile admin --scope "org:admin"` (opens a browser);
  - get the token with `ant auth print-credentials --profile admin --access-token`;
  - the federation endpoints only accept **OAuth** tokens, not Admin API keys.
- An individual account still has an organization. Its ID is available at `GET /v1/organizations/me`, and the script looks it up.

**The rule we use**
- `subject_prefix: system:serviceaccount:angband-spike-egress:angband-authz` (exact, no `*`)
- `audience: https://api.anthropic.com`
- `oauth_scope: workspace:inference` (only Messages, token counting and Models)
- `token_lifetime_seconds: 600`
- `workspace_id` set; the service account must be a member of that workspace

**Errors**
- **Refusals are an opaque `401 Authentication failed`.** The reason (unknown `kid`, mismatched subject, missing workspace…) is only shown in the Console's **authentication history**, so keep the `request_id`.
- **Anthropic's IDs are validated more strictly than their prefix.** An invented `fdrl_…`, even of the right length, is refused as **malformed (`400`)** before authentication. To test a real refusal, use a **wrong organization ID**, which is well-formed and gets an opaque `401` (T36).
- The `400` errors are explicit (for example "federation_rule_id is not a well-formed fdrl_ tagged ID"). Use them to catch configuration mistakes.

### GitHub App installation tokens (`github-app`), phase 7
- As far as we know, GitHub's API doesn't accept tokens from another identity provider. A **GitHub App** is the path to short-lived GitHub credentials. Its private key is the one stored secret (egress namespace only, never granted to a run); later, a KMS signer.
- **Exchange:**
  - an App JWT (RS256, `iss` = client ID, `iat` backdated 60 s, `exp` ≤ 10 min, standard library only);
  - then `POST /app/installations/{id}/access_tokens`;
  - the response is `201` with a `ghs_…` token valid 1 h (`expires_in` 3599 s).
- **Narrowing per request:** the body's `repositories` and `permissions` limit each token, so one App and one key serve every scope. GitHub **adds `metadata:read`** on its own. What a token may hold is capped by the App's permissions (T44: `Resource not accessible by integration`).
- **Refusal codes:**
  - a repo outside the token → `404`, not `403` (T42);
  - a push with `contents:read` → `403` (T43);
  - an unknown installation → `404` at minting time (T47).
- **Clients:** `git` takes the token as the password with username `x-access-token`; `gh api` works. **`gh auth status` works too**, showing `<app>[bot]`; we had expected it to fail on `/user`.
- **Setting up the App:**
  - the form requires a Homepage URL (unused);
  - turn the webhook off ("Active" unticked), or the form also asks for a webhook URL;
  - the installation ID is the number at the end of the installation's settings URL;
  - the client ID is on the App's page.
- **Scope:** the catalog secret's `repositories` are a ceiling; each agent's `AgentGrant` narrows it, with one token cache per (secret, scope) (phase 9, §5).
- A classic `ghp_` token is 40 characters; fine-grained ones are longer. A classic token reaches every repo of its account, which is acceptable only because `AngbandSpike` is dedicated to the spike.

---

## 7. Testing method (most of the bugs were in the tests)

- **Prove that each negative test can fail.** Run it without the control in place. In phase 2, three tests passed *without* the NetworkPolicy, each for an unrelated reason:
  - T3a: curl exit 60 came from untrusted-certificate errors, not from blocking. **Fix:** `-k`, and accept only exit 7 or 28.
  - T4b: ssh exits 255 on an auth failure, not only when blocked. **Fix:** `nc -z`.
  - T4d: the gateway's port 80 had no listener. **Fix:** target the Envoy health port 15021, which does have one.
- **Check the leak detector itself first.** It must find each **actually deployed** secret (T15-), otherwise "no leak found" means nothing.
- **An empty pattern matches every line.** A stray blank line in `grep -F -f` patterns produced false "leaks". The detector now refuses empty patterns.
- **Never put a real secret on a command line or into an agent pod, even to test for it.** Compare **locally**, streaming pod content out to the laptop. Read tokens from files; pass admin tokens to curl in a header file (`-H @file`, mode 600).
- **Check *why* something is denied, not just the status code.** Read authz's `reason` for every 403 (unknown caller / no grant / host not allowed / leak / credential unavailable).
- **Mind the order of tests:** log assertions (T16) run before T14, which scales authz to 0. The cache-sensitive exchange test (T31) starts from a **cold cache** (an authz restart).
- **Test bugs caught by reading the evidence:**
  - T2: Envoy's retries hid the TLS reason in the response body.
  - T23: generated text with raw newlines made invalid JSON. The API's 400 still proved the body crossed the gateway.
  - T36: invented IDs fail validation before authentication.
- **Measure, don't assume:** revocation 0.1 s, unmapping 0.1 s, first byte 0.5 s, a 32 s stream, 700 KB body, 3 exchanges in 140 s.
- **Cost control:** use the smallest model (`claude-haiku-5-5`) and the free `count_tokens` endpoint for large bodies. A full suite run costs well under $0.10.
- **Clean up external state:** tests that create GitHub issues, PRs and branches close or delete them through the gateway, then check (0 open, only `main`).
- **Shell traps met:**
  - in zsh, `path` is tied to `PATH`, so a loop variable named `path` wipes the command search path;
  - zsh doesn't word-split `$CMD`, so use functions;
  - `sed -E` on macOS differs from GNU;
  - `kubectl exec -- sh -c '…'` quoting: expand inside the pod (`\$VAR`) to keep placeholders, never on the laptop.
- **Mutation checks (break the code, the test must fail) must prove the mutation applied.** In phase 7, a `sed -E` mutation "survived" only because `(` is a group in ERE, so nothing was replaced. Use a literal replacement that asserts the old text is there.
- **A "before" run is not optional, even for a familiar kind of test.** Phase 8's first T50 targeted the gateway's port 80. Nothing listens there, so it was "blocked" with no policy at all, the same trap as phase 2's T4d. Only the before/after comparison showed it.
- **Choose a mutation's separator carefully:** a `|`-separated old/new pair broke on code that itself contains `||`. Assert the mutation applied (phase 8).
- **Validate shipped config with the real parser.** `TestShippedGrantsParse` renders `43-grants.yaml` and parses it with `ParseGrants`. YAML anchors and merge keys (`<<`) were avoided: the strict parser's handling of an overridden merged key is not worth relying on.
- **One script owns the real-secrets Secret** (`scripts/load-secrets.sh`, from whichever local files exist; `--without KEY` for the "no stored value" tests). The T37 restore rebuilt the Secret from a hard-coded key list, so adding the App key in phase 7 would have silently deleted it on the next `T37_FULL` run.
- **Upstream limits can pass for test results.** GitHub allows **60 unauthenticated requests per hour per IP**. In the phase 9 suite run, T60–T62 polled `/zen` without a token, drained the quota, and GitHub's 403s looked like gateway denies. Fixes: tests that poll authenticate; a 403 counts as a gateway deny only if its body starts with `angband-authz:`; `tests.sh` warns up front when the quota is low.
- **grep doesn't parse JSON:** `grep -o '"detail":"[^"]*"'` stops at the first escaped quote, and an empty capture can make a negative check pass (T69's issuer, T70's detail, phase 8b). Parse JSON with a parser, and make the evidence non-empty part of the assertion.
- **Third-party test hosts degrade:** on 2026-12-01, `expired.badssl.com` reset some TLS handshakes (`Broken_pipe`). The gateway still refused, but a reset proves nothing about certificate checks. T2 retries up to 3 times and passes only on the certificate reason, never on a bare 503.
- **After a restart, `kubectl logs deploy/<name>` may read the old, terminating pod.** T60 found no deny line for that reason; `authz_logs` now reads every pod by label.
- **Order-insensitive checks:** T65 expected two scopes in a sorted order that the locale didn't produce. Check each item separately.
- **Timings catch bugs the assertions don't:** T63b passed with a 31.7 s teardown; the number exposed PID 1 ignoring SIGTERM (§3).
- **`go build ./...` in a directory holding a single `main` package writes the binary** (it only discards output for several packages). `git add -A` then committed 81 MB in phase 7. Ignore the binary, add files by name, and read `git status` before committing.
- **Test scripts share one namespace of globals.** Phase 7's file-level `REPO=angband-spike` overwrote phases 3–5's `REPO=owner/name`, giving 8 failures in earlier phases. Run **the whole suite** after adding a phase, and keep a phase's variables `local` or uniquely named.
- **Don't edit a shell script while it runs:** bash reads the file as it executes, so the running copy can pick up shifted bytes (here only its final summary line was lost).
- **Writing `"\uFEFF"` into Go source through an editing tool can produce a literal BOM** (twice: phase 3 and phase 7). `go vet` reports `illegal byte order mark`; write the escape so it stays an escape.

---

## 8. Limitations and open items

- **Only the gateway pods reach the internet, and their IP-level rule is "public 443"** (phase 8b; before, authz too). Envoy only connects to configured hosts; a compromised gateway pod could do more. Production: a perimeter firewall or network-plugin rules with domain names, as an outer layer.
- **Hosts that pass through without decryption** (planned for registries) bypass per-run checks.
- **Data can still leave *to* allowed hosts** in request bodies (a gist, a prompt). Scoped tokens and per-run host lists reduce this but don't remove it.
- **Everything was measured on one quiet node.** Recheck latency, timing at pod start, and source-IP preservation on the target cluster and network plugin.
- **Usage on Anthropic's side is attributed to one service account** (`angband-authz`). Per-run attribution exists only in our logs.
- **Not yet tested:**
  - the JVM truststore (Orca);
  - the other harnesses (`codex`, `opencode`, `pi`, `gemini`);
  - cert-manager and trust-manager;
  - short-lived Job agents (the `AgentGrant` model supports them).

---

## 9. Process notes

- **Stay on stable Istio features; push back on anything Alpha or `EnvoyFilter`.** This shaped the whole design (§1).
- **Work in phases with gates, and record each result in `PLAN.md` as it happens.** That made the final write-up trivial.
- **The user owns:** the Istio install, real credentials, and admin consoles. **Claude owns:** files, the spike namespaces, local images and the tests.
- **Branches:** each body of work goes on a branch with a PR. PR #1 was merged as one commit (phase-by-phase history lost on `master`, though content identical); the PR keeps the commits.
- **Editor swap files leak ignored files.** `wif.env` was gitignored, but vim's `.wif.env.swp` was not, and it reached `master` in the PR #3 squash (only the four federation IDs, no credential; private repo). Fix: a root `.gitignore` for editor files (`*.swp`, `*~`, …), and check `git status`/the PR file list for dotfiles before committing or merging.
- **A secret leaked into history isn't fixed by deleting the file.** The swap file stayed in the history after PR #4 removed it. To make the repo public (2026-12-01):
  1. rewrite a fresh clone with `git filter-repo --path <file> --invert-paths`;
  2. check the tip's tree hash is unchanged and scan the history with `gitleaks`;
  3. **delete and recreate the GitHub repo**, rather than force-push, so old PR refs and diffs go too;
  4. push, then `git reset --hard` + `reflog expire` + `gc` locally.
- **A new GitHub repo can be created with SHA-256 object IDs.** Pushing SHA-1 history to it fails with `the receiving end does not support this repository's hash algorithm`. Check with `GIT_TRACE_PACKET=1 git ls-remote <url> | grep object-format`. Keep SHA-1: ArgoCD and the Go git library only partly support SHA-256.

## 10. Phase 0: from the spike to the real repo

- **"0 failed" isn't a pass; check the count.** The first run of the spike suite against the new image said `86 passed, 0 failed`. The command had named `phase6`, which doesn't exist (`phase6a`, `phase6b`), and `tests.sh` printed `command not found` and carried on, exiting 0. Only comparing with the expected total (109) caught it. The Go end-to-end tests (phase 5) must fail on an unknown selection, and report the expected count.
- **Prove a generated CRD by behaviour, not by diffing YAML.** The same table of objects goes to a real API server (envtest) with the new CRD and with the old one as the control. Agreement on every case, plus mutations (a removed rule → exactly its cases fail), is the evidence. Descriptions and the condition schema legitimately differ.
- **`metav1.Condition` is stricter than a hand-written condition schema.** `reason` (a pattern, at least 1 character), `message` and `lastTransitionTime` are required. A status write missing one is rejected by the API server, and our writer only logs a warning. Test the real write against envtest.
- **Pin tools in a separate module** (`tools/go.mod`, `go tool -modfile=tools/go.mod …`). Tool dependencies (controller-runtime, cel-go, otel, older grpc) then never raise the product's versions through Go's version selection. Check with `go list -m` before and after.
- **Adding a tool with `go get -tool` doesn't tidy `go.sum`;** CI's `go mod tidy -diff` caught it. Run `go -C tools mod tidy` after adding one.
- **staticcheck finds what the spike never checked** (an unused test helper). Run linters before moving code, so the move doesn't hide what was already there.
- **A secret scanner flags placeholders in auth headers.** Exempt the placeholder pattern (`ANGBAND_PH_[A-Z0-9_]+`), not individual findings, and prove a real-looking token is still caught.
- **The spike suite re-applies its own Deployment mid-run** (`40-authz.yaml`), resetting the image. To test a new image under it, give the new image the spike's tag, not a new one; keep the old one under a backup tag.
- **A public GHCR package can't be made private again.** Decide the visibility before the first push.

## 11. Phase 1: GitOps base

- **An injected gateway pod gets its port mapping only when a Service selects it.** istiod maps the Service's 443 to the pod's 8443 (a non-root proxy can't bind 443). During the takeover, the Service didn't select the new pod: it listened on 443, and the gateway refused connections on 8443 (curl exit 7). Fixing the selector moved the listener to 8443 with no pod change.
- **Client-side `kubectl apply` merges map fields such as a Service's selector.** The old `istioctl` selector key `app: istio-egressgateway` survived the apply of the chart's Service, so the Service selected nothing new. When taking over an object from another tool, compare the live object with the rendered one, and remove leftover keys by hand (or use server-side apply with field ownership).
- **`istioctl install` prunes only what it labelled.** It removes objects carrying `install.operator.istio.io/owning-resource` / `operator.istio.io/component`. Taking over its gateway therefore means removing those labels from the objects ArgoCD now owns; then the reinstall without `egressGateways` pruned exactly the 11 old gateway and ingress objects. Check with `istioctl install --dry-run` first.
- **Self-heal and tests that change managed objects fight.** The spike suite re-applies angband-authz with a local image and changes NetworkPolicies. Pause auto-sync (`automated: null`) for the run, then re-apply the Applications: ArgoCD restored the 6 changed objects within seconds, which is itself a check that the sync works. The Go end-to-end tests (phase 5) should change managed objects only through git or a test-only overlay.
- **No app-of-apps.** A root Application that renders Applications can create Applications in any project its own project allows, including `default`. Two Applications applied directly, in a project limited to this repo, the Angband namespaces and two cluster-scoped kinds (Namespace, CRD), are simpler and can't escalate.
- **Measured on OrbStack:** self-heal put a deleted VirtualService back in 1.2 s; a host added through git reached the gateway in 183 s, and its removal was pruned in 51 s (ArgoCD polls git every 3 minutes by default; a webhook would make it immediate).
- **A timing test is noise until it repeats.** T21b (streaming not buffered) failed once at 0.89 s of 1.78 s and passed in the next four runs (0.44–0.66 s of 1.5 s). The upstream (httpbin.org) was slow, not the gateway. The Go version should compare first-byte and total times against a local streaming upstream, not a public one.
- **A renamed Deployment breaks tests that name it.** T56 restarts the gateway by name; the frozen suite ran through a copy with that one name changed. Phase 5's tests should find the gateway by label.
- **A fresh cluster finds the suite's hidden preconditions.** On kind, phases 1–3 failed because they expect the test agent `agent-spike-1` to exist; only phase 4 on creates its pods (`ensure_pod`). On OrbStack it had been running since the spike's setup. Likewise T55 and T70 need `agent-spike-4`, which only phase 6b creates. Phase 5's tests must create what they use, and a run on a fresh cluster is the check.
- **kind enforces NetworkPolicy out of the box** (kindnet, kind v0.33, Kubernetes 1.37.0): the probe passed with no extra network plugin. That answers part of phase 5's CI-cluster question.
- **A per-cluster value is easy to keep out of the chart:** kind needed one change from OrbStack, the API server endpoint for NetworkPolicy (`kubectl get endpointslice kubernetes -n default`).

## 12. Phase 2: certificates

- **Distribute the new CA before serving a certificate from it.** A takeover in one sync would race: the gateway gets its new certificate within seconds, but agent pods see a changed ConfigMap only when the kubelet refreshes the mounted file (57 s here). Two commits: the bundle first (both CAs), the gateway certificate once every pod's file holds both. 5,926 requests through the takeover, no TLS failure.
- **trust-manager takes over an existing ConfigMap of the same name.** The manual `angband-ca` became the Bundle's target (owner reference added), with no deletion window.
- **Istio ignores `ca.crt` in a `SIMPLE`-mode `credentialName` Secret.** cert-manager always writes `ca.crt`; Istio uses it only for mutual TLS. Agents were never asked for a client certificate.
- **Select trust sources by label, not by name.** trust-manager 0.26 takes `selector` sources: a new CA joins the bundle when its labelled Secret appears, and leaves when it's deleted. The rotation then needs no trust list to maintain, and no right on Secrets: it reads a CA's certificate from its CertificateRequest and its age from its Certificate. With `enableCertificateOwnerRef`, deleting a Certificate deletes its Secret.
- **Keep what a cron job changes out of git.** The chart names only the ClusterIssuer and the trust label; the rotation repoints the issuer and creates and deletes CAs. ArgoCD and the job never edit the same object.
- **A CA renewal with the same key changes nothing for agents** (`rotationPolicy: Never`): the same subject and key verify the same leaves. Only a new key needs the overlap procedure.
- **`kubectl exec` without a terminal leaves the remote command running when killed.** A request loop stopped on the laptop kept running in two agent pods, flooding angband-authz's log; three tests that read the last 300 log lines failed (T16b, T34, T45) and passed once the loops were killed. Give in-pod loops their own stop condition (a file), and check for leftover traffic before a suite run.
- **istiod pushes a renewed certificate to the gateway with no restart:** a forced renewal was served within seconds, and the request loop saw no failure.
- **The kubelet's refresh of a mounted ConfigMap varies.** 57 s in one test, over 2 minutes for some pods in another. The rotation job can only see the ConfigMap, so its overlap must cover the kubelet's delay: `--overlap` under 5 minutes is refused.
- **An interrupted rotation must be resumable from what the cluster shows.** Killing the job right after it created a new CA, before it recorded anything, left a CA nobody pointed to. The next run adopts a CA newer than the current one instead of making another. Tested twice, under traffic.
- **A rotation under load:** two full rotations, with 5,558 curl requests and 430 from a Node client running throughout: no failure. After each, every pod's file held only the new CA within about a minute.
- **A host added in git reaches the served certificate in about 4 minutes** (ArgoCD's poll, then cert-manager's reissue), and leaves it the same way.
- **Lint gates need their exit status checked.** A commit went in while `make lint` failed, hidden by a `;` chain. And the gofmt check was missing from lint since phase 0: an import order had drifted unnoticed.
- **Name the cluster in every command of a second cluster's setup.** A pasted `helm install` lost its flags and ran against the default context (OrbStack); Helm refused only because the release's cluster-wide objects already belonged to another namespace. A script that first checks `kubectl config current-context` avoids it.

## 13. Phase 3: the secret store

- **A value read once is a value that needs a restart to change.** angband-authz read the value files only when its catalog loaded. Moving the values to a store didn't need a code change for delivery, but it did for "no restart": a watcher on the kubelet's `..data` link, re-parsing the catalog when the files change. Measured: 40–110 s from `store.sh put` to requests using the new value, with zero failed requests.
- **Watch the kubelet's `..data` link, not the files.** The kubelet writes a complete new directory and then swaps one link. Reading only through that link never sees a half-written set; the cheap check (has the link's target changed?) costs one `readlink` every 10 s. External Secrets rewrites the Secret at each refresh, so changes are decided by content hashes, not by the swap alone.
- **`creationPolicy: Owner` deletes the Secret with its ExternalSecret,** whatever `deletionPolicy` says: the owner reference makes Kubernetes garbage-collect it. Tested on a probe Secret before the real one. `Orphan` still adopts an existing Secret, writes exactly the declared keys and undoes hand edits at each refresh, but the Secret outlives its ExternalSecret: an ArgoCD prune can't take angband-authz's values.
- **A takeover with identical bytes is invisible.** The store was filled from the same files as the manual Secret, so External Secrets' first write changed nothing angband-authz could see: no reload, no `secret unavailable`, 1,646 requests without a failure, then the suite at 109/109.
- **Scope External Secrets to one namespace, and drop its cert controller.** Its defaults let it read and write Secrets in every namespace, and its cert controller reads every Secret in the cluster. `scopedNamespace` + `scopedRBAC` leave it Roles in the egress namespace only; cert-manager makes its webhook certificate instead.
- **Status flags can lie by silence.** With the store sealed, the `SecretStore` stayed `Ready` (its check doesn't log in); the `ExternalSecret` reported the error. With External Secrets' controller stopped, the `ExternalSecret` stayed `Ready`: nobody was left to update it. Its refresh time is what tells; `check-prereqs` fails when it's over 5 minutes old.
- **A store outage must not be an agent outage.** The copied Secret is the buffer: sealed store or stopped controller, agents kept working on the last values, and recovery needed nothing but `store.sh unseal` or the controller back.
- **Keep secrets off command lines even in setup scripts.** `store.sh` talks to the store's HTTP API through a port-forward: values go from a file into `jq --rawfile` and a pipe, tokens sit in curl header files (mode 600), and the init response goes straight from the API into files. The writer token can create and update but not read: even it can't leak a stored value.
- **Log a fingerprint, never the key.** To see a GitHub App key rotation, angband-authz now logs the first 8 bytes of the public key's SHA-256 with each mint. The same value computed locally from the `.pem` identifies which key is which.
- **Relative paths in a suggested command depend on the session's directory.** A `cd` into the spike left the next `KUBECONFIG=.scratch/…` pointing nowhere; kubectl fell back to `localhost:8080` and failed harmlessly. Return to the repo root after a `cd`, or give absolute paths.

## 14. Phase 4: angband-authz for production

- **Stopping at once denies requests.** Envoy fails closed: a check sent to a replica that has just closed its listener is a denied request. On SIGTERM, angband-authz reports not ready, keeps serving for 10 s while the gateways drop its endpoint, then stops gracefully. Its informers keep running during that time (a context that outlives the signal), so it still decides with fresh state.
- **Two writers of the same status race.** Decisions are read-only and can run everywhere; writing AgentGrant status can't. A Lease elects the writer, released at SIGTERM so the other replica takes over within the retry period rather than the lease duration. A unit test with two candidates checks both the single writer and the fast handover, and fails without the release.
- **Don't let ArgoCD own a Lease.** The election writes its holder; a Lease in the chart would be "out of sync" all the time, and self-heal would undo the holder. The chart ships only the Role, naming the Lease the code uses (a chart test ties the two).
- **Read failures by who produced them.** In the load test most errors were 429s: github.com rate-limiting a test that fetched `robots.txt` 50 times a second. The gateway's access log tells them apart: `via_upstream` is the upstream's answer, `UAEX` is angband-authz's. Count `UAEX`, not non-200s. And don't load-test against a real service you don't own: use httpbin sparingly, or a local upstream.
- **A Deployment's status lags a deletion.** The test script first waited for `readyReplicas == 2`, which was still true a second after deleting a pod. Wait for the pods themselves: exactly two, both ready.
- **A reason string is not a metric label.** The deny reasons sent to agents and logged name hosts and agents ("host example.com not allowed for agent spike-1"). As an attribute, that's unbounded cardinality and identifying data. Each deny now also has a fixed code; a test scans every exported attribute for values, placeholders, hosts and agent names, and fails if the text replaces the code.
- **Push makes "down" a missing series.** With OTLP push there's no failed scrape to alert on, so each replica reports `angband_authz_up` = 1 while it serves (0 while it drains). The alert is "no replica reported for 2 minutes".
- **A gRPC client backs off on a name that doesn't exist yet.** angband-authz started before the collector was installed; once the Service existed, its exports still failed for about a minute (gRPC's DNS resolver retries with a backoff), then recovered by themselves. No restart needed, but don't conclude "broken" in the first two minutes.
- **Chart notes can be generic.** kube-prometheus-stack's install notes describe Grafana, which these values turn off; the opentelemetry-collector chart rewrote a renamed exporter (`otlphttp` → `otlp_http`) and said so. Read the notes, then check what's actually running.
- **Allow a new kind in the AppProject before pushing the commit that uses it.** The PrometheusRule commit reached ArgoCD before the AppProject allowed the kind; auto-sync failed five times and gave up, and the fix needed a manual sync operation. Apply the project change first, then push.
- **Test that each alert fires, end to end, once.** promtool proves the rules' logic; only the cluster proves the series' names, the OTLP translation and the routing. Each alert was triggered for real (a leak, a wrong App installation, no replica) and seen in Alertmanager, and that's how the "down" alert turned out faster than its description said.
- **A key that signs needn't be a file.** OpenBao's Transit engine imports a key (BYOK: RSA-OAEP wraps an AES key, which wraps the key by RFC 5649) and only ever signs with it. The import wrap is 50 lines of standard library, checked against the RFC's vectors and a real OpenBao. angband-authz logs the public key's fingerprint with each token, the same whether the key is a file or in Transit, so the switch and each rotation are visible in the log.
- **Prove a secret is no longer used by taking it away.** After the switch the logs looked identical. Removing the key from the Secret and restarting with an empty cache, then seeing tokens still minted, is the evidence.
- **Shell redirects differ in zsh.** With MULTIOS, `cmd 2>&1 >/dev/null | grep` still sends stdout to the pipe: a check meant to show only errors printed a whole rendered catalog, private IDs included. Run such checks under `bash -c`, and count (`grep -c`) rather than print when the output may hold identifiers.
- **A test suite that sets up its own fixtures follows the system's state.** The spike suite rendered the catalog with the key file and required it in the Secret; after moving the key, it would have undone the switch. It now reads where the key is (`GH_APP_SIGNER`).
- **A test that restores state must restore what was there, not what it thinks should be there.** The spike suite removed the egress namespace's policies and the Deployment's token egress, then re-applied its own spike manifests: harmless while they matched the chart, wrong once the chart gave angband-authz egress to the store (all App requests denied for the rest of the run). It now saves the live objects and puts them back.
- **Commit test fixes the moment they work.** T1b's update for the platform CA's name was made locally during phase 3 and lost in a hard reset; phase 4's first run failed on it again.

## 15. Phase 4b: observability (OTLP logs, access logs, Grafana)

- **Export the record you already check.** angband-authz's logs go to stdout and over OTLP through one `slog` handler that hands the same record to both sides, the logger's attributes and groups replayed on the exporting side. A unit test compares the exported attributes with the JSON line (and fails when the replay is removed), so the leak checks that read `kubectl logs` cover the exported records too. The leak run confirmed it: 830 records at the collector's `detailed` verbosity, 0 hits, with a control that the detector finds both deployed tokens.
- **Logging must not wait on the network.** The exporter sits behind a batch processor with a bounded queue: with the exporter blocked, 20,000 log calls took under 2 s and all reached stdout. The exporter's own errors go to stdout only, or a collector outage would log about itself in a loop.
- **Fix an access-log format, and test it.** Istio's OpenTelemetry access-log provider takes our format: method, path **without its query** (`%REQ_WITHOUT_QUERY(:PATH)%`), host and the response fields, never a request header. The chart's test reads every `%REQ…%` operator of the provider's format and fails on anything else (checked by adding `Authorization`). angband-authz logged its `path` with the query since phase 1; exporting it made the question visible, and it now drops the query too (`logPath`, unit-tested).
- **Istio trims Envoy's stats; `/clusters` doesn't.** The gateway's counters for the collector's cluster weren't in `stats` (Istio's inclusion list), so "are access logs sent?" looked unanswerable. `pilot-agent request GET clusters` lists per-host `rq_total` / `rq_success` / `cx_connect_fail` for every cluster: 19 exports, all successful.
- **`kubectl logs -l` keeps 10 lines per pod unless told otherwise.** Counting access-log lines with a selector gave 10 against 30 requests; `--tail=-1` gave the real count. A count from logs needs `--tail=-1` (the suite's helpers already set it).
- **A component's memory limit needs a measurement, not a guess.** Grafana 13 at 256 MiB was OOM-killed at every start (its storage migrations); 512 MiB works. `lastState.terminated.reason` says `OOMKilled` where the log just stops.
- **A chart's install notes may print a secret.** kube-prometheus-stack's notes suggest `… | base64 -d ; echo` for Grafana's password. Ours reads it into a mode-600 file and copies from there; the API check used a temporary netrc file, deleted after.
- **A pod's first container isn't always the application.** Grafana's pod lists its dashboard sidecar first, and `check-prereqs` reported the sidecar's version (2.14.3) as Grafana's. It now takes the container named after the component.
- **Waiting for a rollout isn't waiting for the old pods.** With phase 4's drain, the replaced replica keeps serving checks for a while, with its old settings and its open connections (a NetworkPolicy doesn't cut established ones). T70 once hit it and saw example.com answer through a connection opened before the policies came back. The suite's `restart_authz` now also waits for the old pods to be gone, which exposed T69 probing from a pod that T68's restart had replaced: it now picks a current one.
- **zsh doesn't split an unquoted variable.** `for v in "" "--set a=b"; do helm template … $v; done` passed `--set a=b` as one argument and printed nothing useful. Loops that build arguments run under `bash -c`.

## 16. Phase 5: end-to-end tests in Go

*Stage 2 passed on OrbStack on 2026-12-04, and `tests.sh` is retired: the suite is `make e2e` / `make e2e-real`.*

- **Fake the providers, not the platform.** Stage 1 runs everything real (Istio, cert-manager, OpenBao and Transit, External Secrets, the chart) and fakes only GitHub and Anthropic: one small server (`cmd/angband-fake-upstream`) that verifies what the real ones verify (the App JWT's signature, issuer and lifetime; the federation assertion against the cluster's JWKS, its issuer, subject and audience; the installation's repositories and the App's permission ceiling) and answers with their shapes (GitHub's 404 for a private repository seen anonymously, `Resource not accessible by integration`, Anthropic's 401 for a wrong organization, server-sent events). The chart points the provider hosts at it with one test-only switch, rejected in every other values file by a chart test. With made-up credentials generated per cluster, the whole suite runs in CI.
- **The fake needs its own certificates.** cert-manager can't issue an expired certificate, and the gateway must verify the fake as it verifies GitHub. The fake issues its leaf certificates from a test CA per host (SNI), including an expired one for T2; the gateway trusts the test CA through the DestinationRule's `credentialName` (a Secret holding only `ca.crt` works), angband-authz through `ANGBAND_EXTRA_ROOTS` (a ConfigMap: angband-authz mounts exactly one Secret, the real values, and a chart test holds it to that).
- **A port is a chance to find the tests' blind spots.** The Go version made several of the suite's implicit assumptions explicit and wrong: an anonymous GitHub request for a private repository is a 404, not a 401; a TCP proxy's access-log line appears when the connection closes, minutes later; two angband-authz replicas see a Secret's new files up to a minute apart, so one 403 doesn't mean the change has landed; a StatefulSet's pod comes back under the same name. Each is now a helper or a rule in `08-testing.md`.
- **Cleanups are code, and they fail too.** Go's `t.Context()` is cancelled before cleanups run, so every cleanup's API call failed until the helpers switched to a context without cancellation. A cleanup registered in a subtest ran before the next subtest needed the object. And T63b, checking that `down` removes an agent's grant and volume, passed with nothing to check, because a cleanup had already removed both: it now fails when there's nothing there.
- **Server-side apply merges sets.** Re-applying the fixture grants after a test had widened a scope didn't narrow it again: the CRD's list is a `set`, and the other manager's item stayed. Fixtures are restored by replacing the spec.
- **The NetworkPolicy probe has to add an allow, not a deny.** Policies are additive: a deny-all next to the agents' allow blocks nothing. The probe checks that a path the agents' policies block is blocked, that an allow for the probe pod alone opens it, and that removing it closes it again. It runs first; every other test refuses to run without it.
- **Don't let a credential helper keep test credentials.** A git smoke test against the fake on a laptop stored its fake PAT in the macOS keychain for `github.com:<port>`, after which an "anonymous" clone succeeded. Git tests against fakes run with `-c credential.helper=`.

## 17. Phase 6: the CLI

- **Define the agent once, and test that definition.** The agent existed twice (`agent.sh`'s template and the e2e tests' Go copy); `internal/agent` is now the only one, used by the CLI and the tests. Its pod is checked with Kubernetes' own Pod Security evaluator at `restricted` (with a control: the evaluator does refuse a pod missing `allowPrivilegeEscalation: false`), rather than a hand-made list of settings.
- **Defaults in the cluster, not in a dotfile.** The chart publishes the agents' defaults in a ConfigMap, with a format version the CLI checks. When `providers` change, ArgoCD updates every user's `hostAliases` at once; a local config file would have drifted. The chart test parses the rendered ConfigMap with the CLI's own parser for every values file.
- **"Placeholders only" can be enforced, not just documented.** A profile's environment must hold `ANGBAND_PH_…` names, nothing else: the parser refuses a value, so a profile can't give an agent a secret by mistake.
- **Test the binary as a user runs it.** Phase 9 runs the built `angband` with a kubeconfig holding only the chart's two Roles (a ServiceAccount token from a TokenRequest), not the tests' admin rights: whatever the Roles miss fails there. Note that `up` needs both Roles, since it reads the gateway Service (its address goes in `hostAliases`) in the egress namespace.
- **A negative check needs a mutation, even a small one.** T81 (`logs` shows only this agent) and T84 (`down` deletes nothing without a yes) both passed at once; each was rerun against a CLI with the check removed, and failed. Running a mutation through `-run` needs care: a pattern anchored with `$` matched no subtest, and "no failure" there meant nothing ran.
- **`exec` the way kubectl does it:** WebSocket first, SPDY when the connection can't be upgraded (`NewFallbackExecutor`); the WebSocket path needs `pods/exec` with `get` as well as `create`. A terminal only when stdin and stdout are one (`-T` to refuse it), and the remote exit code becomes the CLI's.
- **Global flags go where kubectl users type them.** Go's `flag` package with subcommands only sees flags after the command, so `angband -n ns up o/r` failed with `unknown command "-n"`. The kubeconfig flags (`--kubeconfig`, `--context`, `-n/--namespace`) are now taken before the command as well; a command's own flags (`--ttl`) still go after it.
- **`exec` arguments go through your local shell first.** `angband exec a -- cat ~/marker` sent `/Users/<you>/marker` to the pod: `~`, `$VAR` and globs are expanded on the laptop. Quote them inside `sh -c '…'` so the agent's shell expands them (found in the manual test, `docs/babystep.md`).

## 18. Phase 7a: the agent image

- **A mount hides what the image put there.** The plan put the contract file at `/etc/angband/contract`, but the pod mounts the CA over the whole `/etc/angband`. An image's files must live where the pod mounts nothing: the file is at `/usr/share/angband/contract`.
- **`claude` is a native binary now.** The npm package `@anthropic-ai/claude-code` 2.1.x installs a platform-specific executable through an optional dependency; Node runs only the installer. The image copies that one file from a `node:22` build stage, so it carries neither Node nor npm. It still needs Node 22 or later to *install*: Debian trixie's Node 20 is refused.
- **No system CA bundle, and fail rather than trust the world.** Every target purges `ca-certificates` after use, with `dpkg --purge`: it refuses when something depends on the package (Debian's `npm` does), where `apt-get purge -y` would silently remove the dependents too. A client that ignores `SSL_CERT_FILE` then fails instead of trusting the public CAs.
- **Debian's `gh` lags by two years** (2.46 in trixie). It comes from GitHub's apt repository, pinned, with the signing key kept in the repo (fingerprint `7F38BBB59D064DBCB3D84D725612B36462313325`), so the build downloads no key.
- **OrbStack's Docker adds its own root CA to every container** (`/etc/ssl/certs/orbstack-root.crt`). It isn't in the image (`docker export` shows no such file), and Kubernetes pods don't get it, but `docker run` on OrbStack shows a CA bundle the image doesn't have.
- **Multi-arch without emulation:** the agent image runs apt and npm at build time, slow under QEMU. CI builds it on each architecture's own runner (`ubuntu-latest`, `ubuntu-24.04-arm`) instead.
- **No system bundle shows which probes leaned on one.** T69 probes from an ephemeral container in angband-authz's pod, with the agent image but no CA settings. curl then stopped at exit 77 (no CA bundle) before the gateway could close the connection (35, the expected result). The probe needs no trust at all, since it checks the certificate's issuer and the closing, so it now uses `-k` in both stages.
- **A probe needs three outcomes, not two.** `angband check` judges each HTTPS client from its exit code and error text: connected (an HTTP error still means the handshake worked), refused (a TLS error), or unreachable. The first draft had only two, and an unreachable host showed up as "doesn't take the CA from the environment". Tested both ways before the cluster: a local `openssl s_server` with its own CA, then a `curl` wrapper that ignores the environment.
- **zsh reads `$t:e2e` as `${t:e}2e`** (`:e` is a modifier: the extension). Shell loops building image tags need `${t}:e2e`.
- **Contract files must survive files without a final newline:** `read -r v < file` fails on one even though it read the value. `{ read -r v || [ -n "$v" ]; } < file` doesn't.
- **A forgotten pause looks like a security failure.** Stage 2 ran with auto-sync on: self-heal recreated the egress namespace's NetworkPolicies mid-run, and five controls (T50, T52, T54, T67, T70) failed in a way that read like the lockdown misbehaving. The cause was in ArgoCD's last sync (`status.operationState.syncResult`: the three policies "created" during the run). The e2e setup now refuses to start while the `angband` Application syncs automatically, before changing anything; a cluster without ArgoCD (kind) is unaffected.

## 19. Phase 7f: the artifact cache

- **A shared writable cache is a path between agents.** The Sandcat POC shared a Docker volume of `~/.m2` across sandboxes, which was fine for one developer. With agents on different repositories, any agent that can write there can replace a jar that the others then run, because neither Maven nor coursier re-checks a file already in its local cache. So agents only read: the cache is a proxy that alone downloads, behind the gateway.
- **nginx's `proxy_cache` can't be browsed or wiped by prefix** without paid or third-party modules. The admin API was a requirement, so the cache is about 1,100 lines of Go: an index in memory, files named by the SHA-256 of `host+path` (no key chooses its path on disk), an entry file written last so that a crash never leaves a half-written body counted as cached.
- **Forward no client header upstream.** Go's transport asks for gzip and decodes it, so the store holds plain bytes under a plain path; an agent's `Accept-Encoding: br`, or any header carrying a placeholder, never reaches the internet. Ranges and conditional requests are answered from the file (`http.ServeContent`).
- **Single-flight needs its own context.** A fetch shared by several requests must not die with the first client: it runs on a background context with its own timeout.
- **Don't follow redirects in the cache.** Its only exit is the gateway's pass-through listener, which routes named hosts only; a redirect is passed back, and the agent's own grant decides about the new host.
- **`encoding/json` matches field names case-insensitively,** even with `DisallowUnknownFields`: `notFoundTtl` sets `notFoundTTL`. A test for typos needs a really unknown field.
- **RBAC names a service proxy by its port too.** The resource name `kubectl get --raw …/services/angband-cache:admin/proxy/…` is checked against is `angband-cache:admin`, not `angband-cache`: a Role with `resourceNames: [angband-cache]` refuses it, and one with `angband-cache:admin` doesn't open the proxy port (tested on kind with `--as`). The bare name is the Service's first port.
- **A cached host has no DestinationRule.** The gateway doesn't open TLS for it (it routes plain HTTP to angband-cache); its ServiceEntry keeps only port 443, for the cache's misses through the pass-through listener. A chart test that expected "every ServiceEntry has a DestinationRule trusting the fake" had to become "every DestinationRule does".
- **Deleting a kind cluster leaves its store keys behind.** `~/.config/angband-store/kind-angband-e2e/` still held the old unseal key, so the next setup tried to unseal a new, uninitialised OpenBao (curl 400). Move the directory aside with the cluster.
- **An empty placeholder matches everything.** An injected secret has no placeholder, and `Decide` looked for each secret's placeholder with `strings.Contains`, which is true for `""` in every header. Injected secrets are now filtered out of that loop; a test fails if the filter goes.
- **Check ambiguity before reading values.** Two injected secrets for one header and host are denied. The first version read each value as it went, so a failing first value hid the conflict: the result depended on which value loaded. Duplicates are now found first.
- **Helm splits `-f` on commas.** A chart test wrote values into `t.TempDir()`, whose name comes from the subtest's, which had a comma: helm read two files, neither existing. Subtest names passed to helm stay without commas.
- **ext_authz sees the agent's host, not the rewritten one.** The rewrite to a repository manager (`rewrite.authority`, `rewrite.uri`) happens in Envoy's router, after the ext_authz filter: angband-authz checks the grant and injects for `repo1.maven.org`, and the manager receives the rewritten request with the header (tested on kind).
- **A refactor of templates can be proven neutral.** Rendering every values file before and after, and diffing: byte for byte the same.
- **A strictly parsed ConfigMap can't grow a field without a format version.** The CLI parses `angband-agents` strictly, so a new `cache` field would have made every older CLI refuse every command. `angband cache` instead takes the egress namespace from the existing `gateway.namespace`, with `--egress-namespace` for people who can't read that ConfigMap (a cache admin only).
- **Test a CLI's API paths against a fake API server.** `client-go`'s fake clientset doesn't serve subresources such as `services/proxy`; an `httptest` server behind a `rest.Config` does, and the test pins the exact path RBAC sees (`services/angband-cache:admin/proxy/…`).
- **A CLI test that passes only on a developer's machine may be reading their kubeconfig.** `angband cache` checked its arguments after loading the kubeconfig: locally a context existed and the usage test passed; CI has none and the CLI stopped at "no kubeconfig context". Check arguments before any I/O, and hide `KUBECONFIG` and `HOME` in the tests' `TestMain` so they see what CI sees.
- **Count what the upstream received, not what the cache says.** The fake upstream already logged one line a request: counting those lines proves "one download for two agents" without trusting the code under test. The cache's own counters restart with the pod, so a test of them compares before and after its own requests.
- **Prove a cache test can fail.** Setting every entry's TTL to 1 ns (a values change, no code) makes T89 see 2 downloads instead of 1: the test measures caching, not just success.
- **Java needs its own copy of the CA, and reads it once.** Java ignores `SSL_CERT_FILE`; trust-manager can write the same bundle as PKCS12 (`additionalFormats.pkcs12`, profile `Modern2023`: the default RC2 isn't read by Java 20+), and `JAVA_TOOL_OPTIONS` points every JVM at it. A running JVM never rereads it: on kind, through a real rotation, the JVM started before the new CA failed from the switch on, the one started during the overlap never did. The overlap protects everything short-lived; build servers are restarted by hand.
- **A pod test with another image needs a command.** The JDK image's default command is `jshell`, which exits at once without a terminal: the test pod died with 137 until it ran `sleep`.
- **`pkill -f pattern` from `sh -c` can kill its own shell**, whose command line contains the pattern. List `/proc/*/cmdline` and kill by PID.
- **`kind load` of a pulled multi-arch image can fail on CI's Docker** (`content digest … not found`): the saved image keeps its index, and the import looks for every platform's layers. A one-line `FROM <image@digest>` build holds the local platform only. OrbStack's image store hid the problem locally.
- **A chart that ArgoCD deploys must stay within its AppProject, and no test ran ArgoCD.** The cache's PersistentVolumeClaim wasn't in the project's allowed kinds: from #45 on, every sync to OrbStack failed as a whole ("resource :PersistentVolumeClaim is not permitted"), while kind (Helm) and CI were green. A chart test now checks every rendered kind against `deploy/argocd/project.yaml`. Look at the Application's sync status after merging, not only CI.

## 20. Orca's first runs (angband-orca plan 1, 2026-12-07)

- **A moving image tag redeploys nothing by itself.** angband-authz runs `ghcr.io/…:master`: a sync that leaves its spec unchanged restarts no pod, so OrbStack ran 35-hour-old code after several merges, and the cache's credential injection (#46) wasn't there. Compare the running digest with the registry's, then `rollout restart` (the cheatsheet). Digests in the values would make each merge a spec change.
- **A token can only do what its App was granted, and the catalog must ask last.** Orca's flow pushed its branch, then `gh pr create` failed with `Resource not accessible by integration`: `GITHUB_APP_RW` had `contents: write` only. A new permission is set on the App, accepted on the installation, and only then requested by the catalog; the other way round, GitHub refuses every token that secret asks for.
- **`JAVA_TOOL_OPTIONS` reaches JVMs, not native launchers.** scala-cli's binary is a GraalVM native image that downloads by itself: it ignored the variable and failed TLS against Angband's CA, while every JVM it started trusted it. `angband check`'s `trust: java` runs a real JVM, so it can't see this. A native tool needs the `-D` options on its command line (a wrapper in the image).
- **A program started by a JVM can't be a shell builtin.** Orca runs `kill -INT <pid>` after each agent turn; Debian slim images have no `procps`, so only the shell's `kill` existed, and `command -v kill` said yes. The image's smoke tests now check the file, not the command.
- **A run's controls can change under a plan.** The plan expected an online Orca run to be refused Maven Central; by then the gateway served it through the cache (7f). The proof that the image needs no network became the offline run instead: a missing library fails at once, with no request in angband-authz's log.

## 21. Renaming the namespaces (2026-12-07)

- **A namespace name reaches far beyond the chart.** Besides the values: the Istio mesh settings, trust-manager's targets, External Secrets' scope, the store's Kubernetes roles, the monitoring values, the catalog, a cron's arguments, and a federation rule at Anthropic. The plan found most of them by searching the repository; the three outside it (External Secrets, trust-manager's egress target, the cron) turned up while preparing the cluster.
- **Follow the branch before merging.** Pointing ArgoCD at the PR's branch made the switch and its checks happen before the merge; a merge would have deployed to OrbStack with no way back but a revert.
- **`Delete=false` doesn't stop a prune.** It only keeps a resource when its Application is deleted. When the values renamed the namespaces, the old Namespace objects left git and ArgoCD pruned them, with everything inside, though the chart said namespaces were never deleted. Keeping a resource through both takes `Delete=false,Prune=false`; a chart test now checks the namespaces and the cache's volume.
- **A finalizer needs its controller.** The old ExternalSecret, deleted with its namespace, waited forever: its finalizer is removed by External Secrets, which had just been scoped to the new namespace. Move the controller's scope after the deletion, or remove the finalizer by hand when the namespace is going anyway.
- **An external identity can be harder to change than a cluster.** Anthropic's Console can't edit a federation rule's subject, nor rename the issuer, service account or rule: they're replaced, with new IDs. Check what can be edited before planning a switch that depends on it.
- **A cron that fails quietly fails for days.** The CA rotation's binary vanished, and the only trace was one line in its log. A check that nothing reads isn't a check: `check-prereqs.sh` could report the log's last success.

## 22. Phase 7f, stage 2: real builds through the cache (2026-12-07)

- **A tool's settings file can name a command the tool never runs.** Orca's `.orca/settings.properties` has a `test` command, and the first flow's PR log showed `sbt test`. But that was the coding agent's own choice: Orca 0.2.1's review loop runs `format` and `lint` only. Read the tool's source (its sources jar) before trusting a gate, and look in its trace for what it ran itself. Putting the tests in `lint` would have worked but bent that setting's meaning; angband-orca now ships flows that run `test` as a gate.
- **A gate needs a control that fails.** A test broken on purpose, with an unrelated task: the agent declined to change it, and the flow stopped with no PR. That control also found that the first version asked the agent six times in a row; a fix turn that changes nothing now ends the loop.
- **An empty repository is a real first state.** `angband up` on a brand-new repository failed after cloning: its clone script printed the last commit, and there was none (#63). A new repository also needs two steps outside the repo (the App's installation, the catalog's ceiling): [`onboard-new-repo.md`](onboard-new-repo.md).
- **"Downloads nothing" and "makes no request" aren't the same claim.** With every artifact in the image's repository, a built-in Orca flow still asked Maven Central for `maven-metadata.xml`: coursier checks for newer versions of Orca's modules and of Scala. One check can be turned off (angband-orca#6); Scala's remains, kept 24 hours per `HOME`, and the cache serves it. The plan's decision 9 was reworded to what's true: no artifact downloaded.
- **Prove a shared cache with the second agent, not the first.** The first agent's build says the tools work; the second's, of the same project, says the cache works: every request a hit (768 for sbt, 284 for Maven), counted with `angband cache stats` before and after.
- **A test against a shared, live cache deletes only its own key.** T98 runs on OrbStack, whose cache serves real agents. It removes just its jar's key, expects at least one miss and one hit (other agents may use the cache meanwhile), and exactly one `cached` line for its key.
- **"Scala and Java" needs a Java build.** The plan tested sbt, scala-cli and cs; the Java side (Maven's wrapper) was run only when ticking the box. Check each word of a "Done when" before ticking it.
- **API latency flakes are tests to watch, not to rerun blindly.** T21b failed once in a full stage 2 run, then passed; T2 did the same in the namespace rename. Neither has a known cause yet.

## 23. Claude through a subscription (step 1, 2026-12-07)

- **An unknown placeholder is a free probe.** Before any secret existed, `claude` ran in an agent with `CLAUDE_CODE_OAUTH_TOKEN=ANGBAND_PH_CLAUDE_OAUTH`: angband-authz denied every request carrying it and logged its host, path and header. That answered "what does the client send, and where" with no real token, no catalog change and no code.
- **Claude Code checks no token format.** It sent the bare placeholder as `Authorization: Bearer …` (version 2.1.332), so the plan's fallback (a placeholder behind the `sk-ant-oat01-` prefix) isn't needed.
- **Two credentials in one environment are split, not chosen.** With `ANTHROPIC_AUTH_TOKEN` and `CLAUDE_CODE_OAUTH_TOKEN` both set, `/v1/messages` used the first, and one `/api/claude_code/settings` call the second. The call succeeded, so only the log showed it. The CLI must refuse a profile with both.
- **Check the valid path, not only the refused one.** The probe without a token showed where the token goes, but every call stopped at the first 403. Only the real token could show that nothing more happens after success: no refresh, no profile call, no other host. It didn't, here.
- **External Secrets writes exactly the keys it lists.** When ArgoCD reverted the hand-patched ExternalSecret, the key disappeared from the Secret too. `deletionPolicy: Retain` is about a key gone from the *store*, not from the list. The order also matters when adding one: the value in the store first, then the key in the list.
- **A catalog can name a value the volume doesn't have yet.** angband-authz loaded the new catalog with `CLAUDE_OAUTH` "unavailable" (no file), then picked the value up by itself when the kubelet updated the Secret's volume, about 50 s later. Wait for `secret values changed` on every replica before testing.
- **A secret with no file breaks a test that learns secrets from files.** The e2e leak detector reads every value from local files, and checks that it finds each value of the cluster's Secret (T15-). A person's token is never in a file, by design, so stage 2 would have failed once OrbStack's Secret held it, and the redactor wouldn't have hidden it in test output. A value that exists only in the store now comes from the cluster's Secret. When a secret's home changes, check every tool that assumed the old one.
- **Check that a mutation applied before trusting its run.** The first two negative controls on the catalog changed nothing: a pattern written for the source file's flow style didn't match helm's rendered block style, and then PyYAML wasn't installed. Both runs passed, and passing was what an unapplied mutation would show. The third checked the edited catalog first and stopped if the edit wasn't there; then T99b failed on angband-authz's refusal.
- **A cluster can exist outside your kubeconfig.** `kubectl config get-contexts` didn't list kind's e2e cluster, because `setup.sh` keeps it in its own kubeconfig (`.scratch/e2e/kubeconfig`). `kind get clusters` did. A failed `use-context` in a chain left the previous context current: run commands against a named kubeconfig, never against whatever is current.

## 24. Phase 7d, step 1: an admission policy for the controller (2026-12-07)

- **RBAC can't look inside an object; a ValidatingAdmissionPolicy can.** A right to create AgentGrants is a right to name any secret. A policy bound to one ServiceAccount narrows it to what triggered runs need: secrets, one repository, a bounded expiry, its own label. 31 cases on kind, each refusal with its control.
- **On update, check the old object.** The first policy read the `created-by` label from the new object, so an update that *added* the label adopted someone else's grant. Ownership rules read `oldObject` on update and delete; rules about content read `object`.
- **"Now" in admission is `creationTimestamp`.** CEL has no clock, but a new object's `creationTimestamp` is set before validating admission, so an expiry can be bounded from it. On a custom resource it's a string: `timestamp(object.metadata.creationTimestamp)`.
- **`kubectl patch --dry-run=server` prints "patched", without "(server dry run)".** `create` and `delete` say it, `patch` doesn't. A harness that looked for the suffix called two allowed patches refusals. Check what's printed in each case, and look at the object afterwards.
- **An issue's `updated_at` isn't "edited".** It moves when a label changes too, so the controller's own label swap would look like an edit. GraphQL's `lastEditedAt` moves only with the body, and a title change is a `renamed` event. Find the field that means exactly what the rule says, and show it moving only when it should.
- **A tool's error can hide its success.** `gh repo create` said the name already existed, and the repository had been created 40 seconds earlier, public. It wasn't clear whether that was another hand or the same call. Check the result itself (visibility, creation time), not only the message.

## 25. Phase 7d, step 2: runs (2026-12-07)

- **A wrapper's exit code can't be reserved, its reason can.** Any command may exit 125. The run's wrapper writes `angband: <reason>` to the pod's termination message when it fails, and `runs` reports the reason only when the message is there: a command's own 125 shows as just that.
- **Shell redirections apply left to right.** `printf … > /dev/termination-log 2>/dev/null` still printed the error when the file wasn't writable: the `>` failed before `2>` was set. `2>/dev/null >/dev/termination-log` is the order that hides it.
- **A layered check needs an exact test.** With the clone's own check removed, the wrapper still failed safely, on the next line (`cd`), and a test that looked for the word "clone" passed. Checking the exact reason made that mutation fail. Both layers stay, and the test now says which one acted.
- **An old test keeps a promise the new code can break.** `down` looked the name up (agent or run?) before asking, and `TestDownAsks`, written for agents, failed: the CLI reached for the cluster before the user said yes. The question now covers both, and comes first.

## 26. Phase 7d, steps 3–4: the fake's issues and angband-controller (2026-12-08)

- **A fake's clock and a real signature don't mix.** A test fixed the fake's clock at 10:00 to check timestamps, and the App's JWT, signed with the real time, came out "issued in the future": refused. The clock now starts at the real time, and the test checks times relative to it.
- **A mutation that doesn't compile proves nothing.** Turning the edit check into `if false` left two variables unused: the package didn't build, and the grep for failing tests found none, which looked like a surviving mutant. `if false && (…)` keeps it compiling, and the test then failed as it should.
- **A label value is a name with a length.** The run's issue as `<owner>.<repo>.<n>` can pass 63 characters; the number alone is the label, the repository an annotation.
- **Ask for what you list.** Reporting a run's PRs needs `pull_requests: read`, which the plan's secret didn't hold. The App had write already, so only the catalog asks for more; the other way round, GitHub refuses every token of the secret (lesson 20).
- **A Job ends after its pod.** At the deadline, Kubernetes kills the pod (Failed) and sets the Job's `DeadlineExceeded` a moment later. `Runs` read the pod first, so whoever looked in between saw Failed: CI caught it in T105, which had passed on kind. Only the Job's conditions (`FailureTarget` and `SuccessCriteriaMet` first) now end a run; a finished pod the Job hasn't judged is `Ending`. The controller would have reported a deadline as a plain failure.

## 27. Phase 7d, steps 5–6: the controller in the chart, and its e2e tests (2026-12-08)

- **A rebuilt image under the same tag runs nowhere.** `setup.sh` rebuilt the fake with a new feature, loaded it into kind, and re-applied an unchanged manifest: the old pod kept running, and the tests met the old fake. The e2e images keep one tag (`e2e`, `pullPolicy: Never`), so the script now restarts what it built. Lesson 20 again, in the test harness this time.
- **Times to the second make "after" ambiguous.** A label and an edit in the same second compared as "not after", so an edited issue ran. When the order can't be told, refuse: an edit at or after the label's second refuses the run; a never-edited issue has no `lastEditedAt` and isn't affected.
- **"Once" has to survive a restart.** The "Waiting" comment was remembered in memory only; the restart test (T114) brought it back. What the controller has already said is on the issue: it reads it there when its memory is empty.
- **A fake that forgets makes old objects lie.** A restarted fake numbers issues from 1 again; the previous run's Jobs (kept an hour) then named the new issues, and the tests counted them. On GitHub a number is never reused. Setup removes the controller's runs when it restarts the fake, and the tests count only Jobs newer than their issue.
- **Server-side apply remembers who wrote a field.** A test edits the catalog's ConfigMap; the next `helm upgrade` refused to take the field back (a conflict with the test's field manager). The setup forces the chart's values (`--force-conflicts`): the chart is the truth there.
- **A proxy keeps neither your Host nor your Authorization.** The API server's service proxy authenticates with Authorization and sets its own Host; the tests' calls to the fake carry both as `X-Fake-*` headers, a door that only the fake (a test fixture) has.
- **Run the CI target, not the part you changed.** `go test ./test/chart` passed; CI's `make chart` also lints and validates with kubeconform, which has no schema for our own CRD, and the chart had never rendered an AgentGrant before. kubeconform now skips that one kind, and the chart test decodes it strictly into its Go type (a misspelled field fails it: checked).

## 28. Phase 7d, step 7: the first triggered run on OrbStack (2026-12-08)

- **A new pod's network may not be ready at its first instant.** The first triggered run failed at once: its clone got "Failed to connect to github.com port 443 after 0 ms", and angband-authz never saw a request. The controller's very first poll had failed the same way, the same second its pod started. A long-lived agent clones later (through `exec`, once ready), and kind's network was ready in time, so neither showed it. The run's wrapper first tried the clone five times (#75); it now waits for the network instead: a clone that fails on the connection itself (git's "Failed to connect", "Could not resolve host"…) is tried again each second for up to 30 s, and any other failure is reported at once with git's own line. The controller waits for a TCP connection to the gateway before its first poll.
- **A failed Job has no completion time.** `runs` showed the failed run as 12 minutes long, counted to now; its end is its Failed condition's time.
- **A background job's redirection happens in the background.** `cmd > file &` creates the file when the job starts, not when the line runs. `store.sh` read that file at once, under `set -e`; once in CI, the read came first, and the missing file ended the setup. Create the file before starting the job.
- **Wait for the thing, not for a while.** A fixed delay guesses (too short on a slow node, waste on a fast one), and retrying the whole step hides real errors behind five attempts. Kubernetes has no portable signal for "this pod's network is ready", but the failure itself says which it is: git and libcurl name connection failures. Waiting only on those keeps a missing repository or a refused token a fast, clear failure. Tested both ways: never waiting fails the late-server case, always waiting makes a missing repository take 30 s.
- **A port that was free is anyone's** (2027-01-02). The tests of that wait found a free port by listening and closing, then expected silence there. Packages are tested in parallel: another
  one's server took the port and answered 404. `internal/testport` picks one below the range the system hands out by itself. (Binding the port without
  listening would reserve it too, but only Linux then refuses connections; macOS drops them, and the client hangs.)

## 29. Image digests (2026-12-09)

- **A label can make every build new.** Our images carry their commit (`REVISION`), so two builds of the same code have different digests. Pinning digests then needs builds that happen only when an image's inputs change, or a digest PR's own merge would build, change the digest, and open the next PR forever.
- **A PR opened with `GITHUB_TOKEN` starts no workflow; a dispatch does.** GitHub's guard against recursive runs covers the events `GITHUB_TOKEN` creates, with `workflow_dispatch` (and `repository_dispatch`) as the exceptions. The bot opens its PR, then dispatches CI on its branch: the run's checks attach to the PR's commit, with no extra credential.
- **A YAML tool that writes rewrites.** `yq -i` set one digest and reformatted the whole values file: blank lines gone, lists re-indented, comments respaced. A bot doing that would make every PR unreadable. Read with the tool, write the one value in place.
- **What runs isn't always what's merged.** Pinning "what runs now" would have pinned angband-authz and angband-cache builds older than master's code: no one had restarted them after several merges. The first pin is master's builds, which is what the plan was for.
- **A bot's first real run finds the setting the plan missed.** The digests job had only run as a dry run before #86's merge built a new image. Its first real run pushed its branch, then GitHub refused the PR: a repository has to allow Actions to create pull requests, and that setting is off by default. A dry run can't find that kind of gap: only a real run can. The fix was one setting and a re-run of the failed job; the script was safe to re-run (it force-pushes its branch and edits an open PR).
- **A bot's PR deserves the checks its change needs, not all of them.** The dispatch that gives the digest PR its checks ran everything, as a dispatch always had: the whole e2e suite for one changed digest. What reads a values file is the chart job (and e2e, for its own): classify the dispatch's files like a pull request's, and a values-only change runs the chart job alone.
- **A squash merge onto an unmoved master is the tree its PR already tested.** A pull request's run tests the PR merged into master as it is then, so if master hasn't moved, the push run's checks only repeat it, e2e included. The run's API gives the PR's head, not that merge commit, so each PR run uploads the tree it tested (`tested-tree`). The push run compares that tree with its own: if they match, it skips the checks and still builds the images. If master moved, the PR came from a fork, or anything can't be read, everything runs.
- **A skipped need skips the job, and the jobs after it.** `image` needs `test` and `verify`. When they're skipped on purpose, it only runs with a status function (`!cancelled()`) and an explicit check of their results. `digests`, which needs `image`, gets the same, or a skip upstream would skip it too.

## 30. Phase 7g, step 1: the credential, chosen apart (2026-12-09)

- **A choice that multiplies belongs on its own axis.** With the Anthropic credential inside profiles, each profile needed a `-sub` copy, and every new profile would have needed one more. As its own flag (`--anthropic`), it's two choices for any profile, and the rule "never both kinds" became a shape: exactly one per provider, so there's nothing left to check at the profile.
- **Keep the provider's name in the data, not the code.** The ConfigMap lists credentials per provider; the CLI only knows "provider=choice" (with `--anthropic` as a shorthand). A second harness adds a provider in the chart's values, with no new code, and a profile naming any provider's secret or variable is refused the same way.
- **Check what will be used, not what was written.** The controller's "no subscription for unattended runs" can't just look at what its values ask for: with nothing asked, the cluster's default applies, and the default could be the subscription. The chart and the controller both resolve the choice first (asked, else default), then refuse.

## 31. Phase 7g, step 2a: users and their namespaces (2026-12-09)

- **Trust where a namespace is, not what a pod says.** angband-authz now watches pods and grants in every namespace, and trusts them only in namespaces labelled `angband.io/agents=true`. Labelling a namespace takes cluster-scoped rights, which a user never has: a pod labelled as an agent, with a grant beside it, in any other namespace is denied. The unit test checked this through `Check` itself, and failed on exactly those cases once the namespace check was removed.
- **A label, not a list.** The gateway's NetworkPolicy, angband-authz's informer and trust-manager's Bundle select agents' namespaces by the same label, so adding a user restarts nothing. One list is left: trust-manager's `targetNamespaces` (where it may write), which `angband-check-prereqs` checks.
- **RBAC can't limit `create` to a name.** A user's preference ConfigMap is theirs to write. They may create ConfigMaps in their own namespace, but change only `angband-user`: the chart's `angband-agents` next to it stays out of reach (tested).
- **Narrow a test's rule; don't delete it.** "The chart never binds angband-agent-operator" was really "who runs agents is the admin's decision". With users, the admin decides through the list, so the rule became "only in a listed user's own namespace", and the shared namespace keeps the old guarantee.

## 32. Phase 7g, step 2b: angband-logs (2026-12-09)

- **A boundary that can't be expressed in RBAC moves into a service that asks RBAC.** `pods/log` on angband-authz's pods gave every user every user's decisions. angband-logs asks Kubernetes two questions per request: who this is (TokenReview) and whether they may read pods' logs in the namespace asked about (SubjectAccessReview). The answer is per namespace, as everything else in 7g, and a later log store fits behind the same API.
- **The service proxy eats `Authorization`.** The CLI sends its token again in a header of its own. It copies the header client-go actually sends, from a transport wrapper that runs inside client-go's authentication, so it works for a static token, a token file, an exec plugin or impersonation, without reading the kubeconfig. A client certificate has no token to pass on: the service says so (`no-token`), and the CLI reads the logs directly, which only an admin may.
- **Logs need the field you filter on.** Decisions carried the agent's name, not its namespace: two users' agents with the same name would have mixed. angband-authz now logs the namespace with every decision, and the service filters on it.
- **Never answer 401 through the API server's proxy.** client-go reads any 401 as its own credentials being refused: it replaces the body with "You must be logged in", and an exec plugin refreshes its credentials. The first e2e run caught it on the forged-token case. angband-logs now refuses with 400 (no token) or 403 (not a valid token, not allowed), with a Kubernetes `Status` body, whose message client-go keeps.
- **A new package is private, and an image you can't pull is a pod that waits.** angband-logs' first image was private on GHCR, as every new container package is; OrbStack pulls anonymously, so the pod stayed in ImagePullBackOff until the package was made public, by hand, in its settings.
- **"Only what changed since the previous push" loses a push whose run never ran.** A concurrency group keeps one pending run: a newer push replaces it, even with `cancel-in-progress: false`. #76 (a new Go version in every Dockerfile) was replaced that way, and the next run compared only its own push: nothing was built. Comparing with the branch's last successful run counts every change since.

## 33. Phase 7g, step 3: personal secrets (2026-12-09)

- **Whose value it is comes from what only an admin sets.** A personal secret takes the value of the grant's namespace's user, read from the namespace's `angband.io/user` label. A user can't label a namespace, while they can write their own grants. angband-authz fills in the user when it reads a grant, not when it stores one, so a relabelled namespace applies at once.
- **Refuse where the person is looking.** A missing personal value could have been "unavailable": denied at each call, and visible only in the log. Refusing the grant instead puts the reason and the `store.sh` command in `up`'s error, which already waits for the grant's verdict.
- **One missing key fails a whole ExternalSecret.** This is page 12's "order matters" again. With one ExternalSecret per user and key, a user's missing value hides nothing else. Ownership is the reverse of the environment's: the environment's values outlive a prune (Orphan, Retain), while a user's go with the user (Owner, Delete).
- **A projected Secret can only nest its files by naming its keys.** Secret keys can't hold `/`, so `users/<id>/<KEY>` needs `items`, and the chart must know the keys: `secretStore.personalKeys`. It is checked against the catalog when the chart renders it.
- **A new file layout re-opens the watcher.** angband-authz's value watcher skipped directories, which was fine while every value was at the top level. With `users/<id>/` it would have missed every personal value's change. The test writes the kubelet's layout, nested.
- **A fake that only says "valid" can't tell two users apart.** The fake upstream now says whose subscription answered (`subscriber` in `count_tokens`), so a test can show Bob's agent got Bob's value and not Alice's. Both are valid tokens.
- **A test that skips itself passes.** Most chart tests run only with `CHART_TEST=1`, which `make chart` sets. Run by hand as `go test ./test/chart`, they all reported ok, and CI found the one that still read angband-authz's old `secret:` volume. Run a suite the way CI does.

## 34. Phase 7g, step 4: runs as the labeller (2026-12-09)

- **An id in an error message goes wherever the message goes.** angband-authz's refusal names the user's id, to say which `store.sh` command to run. That is right in a terminal, but the controller posts a failed start on the issue, and the issue may be public. The controller writes `<id>` in its place, and the comment names the person by their GitHub handle, which the issue already shows.
- **An admission policy can hold an object to its namespace.** `namespaceObject` gives CEL the namespace's labels, so "a run's user label is its namespace's user" is one expression. A controller bug can then never put Bob's label on a run in Alice's namespace. Binding the policy by the agents' label instead of by a name means a new user's namespace needs no change to it.
- **A fallback should only cover the case it names.** `labeller-or-federated` could also have run a user federated when their own choice is refused. That would quietly swap the credential they chose for one they didn't, so only "not a user" falls back.
- **Not every error is the user's to fix.** A preference that isn't one of the cluster's choices is the user's mistake, so the run is refused with a comment. An API failure while reading that preference is the cluster's, so it is tried again at the next poll and the label stays. The two are told apart by type (`PreferenceError`), not by message.

## 35. Phase 7g, step 6: a page that collects (2026-12-10)

- **Docs written step by step scatter.** Each step of 7g documented itself where it touched: the namespaces on page 6, personal secrets on page 12, labeller runs on page 13. Together they never said what a user is, or what one user can't do to another. A page of its own (14) collects those answers and links to the details; the other pages point to it.
- **A model check nobody runs drifts.** `wiremap check` failed on four anchors that still quoted `go 1.27.4`, a line #99 had changed a day earlier. No CI job runs the check, so only the next person to open the model found it.
- **Where an identity lives decides who can borrow it.** A user's ServiceAccount in an agents' namespace could be borrowed by anyone allowed to create pods or Jobs there: any pod can name a ServiceAccount of its own namespace. angband-controller creates Jobs in every agents' namespace, so the user's ServiceAccount lives in `angband-users`, where only an admin creates pods.
- **`kubectl auth can-i create pods/exec` always says no.** kubectl doesn't parse a subresource out of the resource name, so the check said no even for a user whose `exec` works. Ask with `--subresource exec`. Before trusting a "no" from a check, test it on someone who should get a "yes".
- **A procedure that lives only in a PR description is lost at the merge.** #108's steps for OrbStack (store, sync, catalog, trust-manager, context) were written for that PR, while page 14's "Adding a user" had a different order: trust-manager before the sync, which can't work because the namespace doesn't exist yet. It also had no catalog step. Running it once showed the right order; the page now says it, and notes which steps are once per environment.
- **A terminal never ends its input.** `angband exec -T` passed the terminal's stdin to the command, as a pipe, so `claude -p` waited for piped input that never came. It gave up after 3 s with a warning. `kubectl exec` sends stdin only with `-i`; `exec` now sends it only when it is piped or redirected. A test needs a terminal that stays open: under `script(1)` with an empty stdin, the terminal sends end-of-input and the bug hides.

## 36. CI runs `wiremap check` (2026-12-10)

- **A check runs where every change passes.** §35's drift (anchors still quoting an old `go` line) is now a failed job: `wiremap` runs on every pull request, push and weekly run, documentation included, since an anchor can quote any file. A Go bump in `go.mod` (Renovate's too) now fails until its anchors are moved, which is the point: the model learns about it in the same PR.
- **Pin a downloaded tool by a checksum you keep.** The release publishes a `.sha256` next to the archive, but whoever can replace the one can replace the other. The workflow pins the version and the sha256 it was read with; a new version is a reviewed change of both.

## 37. The controller's Jobs carry no identity (2026-12-10)

- **Whoever creates a pod chooses its ServiceAccount.** Any pod may name any ServiceAccount of its namespace, so the right to create Jobs in an agents' namespace was the right to run as whatever account lives there. RBAC can't look inside a Job; the controller's Jobs policy now holds a run to the namespace's `default` account, with its token neither mounted (`automountServiceAccountToken: false`, which runs already set) nor projected into a volume. Both fields count: `serviceAccount`, deprecated, still names an account.
- **Check the Job, not the pod.** The Job controller creates the pods, as itself, so a policy bound to angband-controller never sees them. What a run's pod may be has to be checked in the Job's template.
- **A new refusal is proven by taking its rule away.** With the three rules removed from the live policy, the four new T113 cases failed; put back, they passed. A dry run never checks that a named ServiceAccount exists, so the test needs none.

## 38. Phase 8, step 1: the API's contract (2026-12-11)

- **Hiding Kubernetes means translating its words, not just leaving out its objects.** The CLI's status shows the pod's phase, the grant's condition and the volume's phase. The contract maps each to a small enum of Angband's own: an agent `starting`, `ready`, `failing` or `missing`, and a workspace `ready`, `pending`, `lost` or `missing`. Kubernetes' wording only appears in a free-text `detail`. A test fails if a Kubernetes word (namespace, pod, Job, ConfigMap, AgentGrant…) appears anywhere in the file, descriptions included, since client authors read those too.
- **A long operation needs a waiting model that survives a disconnect.** `up` takes minutes. The API keeps no background task: the start lives with the request, streamed as server-sent events or answered once done, and asking again resumes it, because `up` was already idempotent. A stateless API with several replicas then needs nothing more.
- **Don't relay Kubernetes' exec channels to clients.** `exec` has its own protocol, `angband.exec.v1` (`api/exec.md`): six channels, the exit code as a frame, and a problem when the command can't run. Otherwise clients would depend on Kubernetes' framing, which changed from SPDY to WebSocket in 1.30.
- **In YAML flow mappings, a comma ends the value.** `{description: Who it is, when known.}` parses as a description plus a key `when known.`. kin-openapi rejects it ("extra sibling fields"), which is how it was found. Quote any description written inside braces.

## 39. Phase 8, step 2a: angband-api, read-only (2026-12-11)

- **Base64 has more than one spelling.** An Ed25519 signature is 64 bytes, so 86 base64 characters with 4 unused bits in the last one. Go's lenient decoder ignores those bits, so one token could be written several ways and all would verify. A test that changed the last two characters passed or failed depending on the random key. The tokens now decode with `RawURLEncoding.Strict()`, and the test changes a character in the middle, plus one case that rewrites only the unused bits. Taking the strict decoding away makes that case fail.
- **The strongest test of impersonation takes the user's rights away.** With envtest's RBAC, deleting Alice's RoleBinding turns her `/v1/agents` into a 403, while the API's own identity (an admin there) could read everything. If the API ever acted as itself, this test would pass through.
- **oapi-codegen's strict middleware is given the operation id.** So the operations open without a token are a set of ids (`GetInfo` and the two login calls), not path prefixes. A stream (SSE) is a response type of our own with the generated `Visit…Response` method, flushing through `http.ResponseController`. The logging wrapper needs `Unwrap` for that flush to reach the connection.
- **Decoding JSON into a value that already holds data merges maps.** A test decoded Bob's `/v1/me` into the variable that held Alice's, and Bob seemed to have her preference. Decode each answer into a fresh value.
- **A tool added to `tools/go.mod` needs `go -C tools mod tidy` too.** `make verify` checks both modules; adding oapi-codegen left the tools' `go.sum` untidy, as merging master had left the main one in §38's PR.
- **A service the chart doesn't deploy isn't in the model yet.** The wiremap topology is the chart, so `cmd/angband-api` adds no node until 2b deploys it. The Update found nothing to change, and that is the right answer.

## 40. Phase 8, step 2b: angband-api deployed (2026-12-11)

- **Kubernetes checks a ServiceAccount's impersonation on the ServiceAccount.** An `Impersonate-User` of the form `system:serviceaccount:<ns>:<name>` is authorized as `impersonate` on the resource `serviceaccounts`, named `<name>`, in `<ns>`, not on `users`. The e2e users and OrbStack's are ServiceAccounts, so a ClusterRole on `users` would have refused them all. The chart renders a Role in each ServiceAccount's namespace instead, by name. A plain user or a group goes in the ClusterRole, by name. A rule with no names is never rendered, because empty `resourceNames` means anyone.
- **Helm reads YAML numbers as floats.** `toString` of a GitHub id above 10⁷ prints `1.2345678e+07`, which the API would refuse or mismatch. The chart converts it through `int64` first, and its test uses an id of nine digits.
- **Istio's own `Gateway` is enough for an ingress.** The plan said Gateway API, but neither cluster has its CRDs, and installing them would be a new prerequisite for the same result. An injected gateway Deployment (`inject.istio.io/templates: gateway`) with `networking.istio.io/v1` `Gateway` and `VirtualService` is the egress gateway's pattern, already proven here. The e2e tests reach it by port-forward, with the cluster's CA and the API's name as SNI: a real client's path, minus the LoadBalancer.
- **A shared helper moves into its own package before a second service imports it.** angband-api needed angband-authz's egress client (dial the pass-through listener, verify the real host). Importing `internal/authz` would have pulled Envoy's protos into the API's binary. It became `internal/egress`, which both use.
- **Test the client against the fake with the real client.** The fake GitHub's device flow is tested by driving `api.GitHubLogin` against it, so the two can't drift apart unnoticed. The person's step, typing the code on github.com, is the fake's own door: a POST with that person's token.
- **A fix pushed to a branch after its PR merged is lost.** The by-hand checklist (OAuth app, client ID, `githubId`) went to the 2a branch minutes after #126 merged, so master never had it. It was found missing in 2b and brought back. Check that a PR is still open before pushing to its branch.
- **A test that finds an object by name breaks when a second one shares it.** The ingress gateway's NetworkPolicy is named `gateway` too, in its own namespace. `TestAccessLogOTLP` kept the last `gateway` it saw and failed on master once OrbStack turned the API on. No values file had both the API and access logs on, so 2b's own CI was green. It now matches the namespace as well as the name.

## 41. Phase 8, step 3: angband-api's actions (2026-12-11)

- **An error the user can act on needs a kind, not only a sentence.** `internal/agent` said everything with
  `fmt.Errorf`, which is fine for a CLI that prints it and exits 1. Behind an API, a profile that doesn't exist and a
  cluster that failed both came out as `500 internal`. The errors a caller can act on are now an `agent.Refusal` with
  a kind (invalid, name taken, refused, unavailable, too slow). The API maps each to a problem code and keeps the
  CLI's sentence as the detail. The CLI prints them as before.
- **A stream must not answer 200 before it knows it can answer.** A run's output waits up to a minute for the pod.
  Writing the header first would turn a "never started" into a 200 with an empty body. The writer answers 200 at its
  first byte; until then, an error is still a problem.
- **A server-sent stream has a writer and a pinger.** The ping goroutine could write after the handler returned, once
  the stream had ended. The shared writer has a `closed` flag, set under the same lock as each write.
- **A terminal's end of input is a hang-up.** Through Kubernetes' exec with a TTY, closing stdin killed the shell
  before it wrote anything. That is a terminal closing, not a bug, and `api/exec.md` now says it. Likewise a
  terminal's size applies beside the command, not before it: `stty size` right at the start sees `0 0`.
- **client-go's port-forward ends for good at the first connection reset.** After each WebSocket, the ingress gateway
  resets the connection, because the client's close crosses its own. The test port-forward then refused every
  later connection, and the next test failed with "connection refused" at the start of a request Envoy had served. The
  e2e's port-forward now starts again when it ends. A user going through the LoadBalancer loses that one connection
  only.
- **Decoding into a reused value merges maps, again.** §39's lesson came back with preferences: a `{}` answer decoded
  into the variable that held `{"anthropic":"personal"}` kept it. Each answer goes into a fresh value.
- **No new wiremap edge.** Everything step 3 adds goes to the Kubernetes API server as the user: exec, creating and
  deleting StatefulSets and grants, pod logs. By convention, the API server is not a node. `wiremap check` passes
  unchanged.

## 42. Phase 8, step 4a: the CLI through the API (2026-12-11)

- **A thin client keeps its output by answering in the old types.** The CLI's printing works on `internal/agent`'s
  `Status`, `RunStatus`, `Result` and `Decision`. The API client turns the API's answers back into them, so `status`
  and `runs` print the same either way. A test checks that `internal/api`'s words and the client's inverse give back
  the original. Only two things differ, and the guide says so: where a change goes, and `logs --json`.
- **Two ways behind one interface, chosen once.** Each command calls a `backend`, either the kubeconfig's or the
  API's, chosen before the command runs. A kubectl flag still means the kubeconfig (break-glass); without a login,
  nothing changes. The kubeconfig is no longer loaded for a command that doesn't use it: a user of the API may have
  none.
- **The exec protocol is its own package.** The client needs the channel numbers and frames. Importing them from
  `internal/api` would have put the whole server in the CLI. `internal/execproto` holds them for both.
- **Tests must never pick up the developer's own login.** The CLI reads `~/…/angband/login.json` by default. The unit
  tests and every e2e CLI run without a login of their own set `ANGBAND_LOGIN` to a file that doesn't exist.
  Otherwise, on a machine with a real login, the kubeconfig tests would have gone to a real API.
- **A saved address must outlive a restarted port-forward.** The e2e logins save the port-forward's address. Since
  §41, the port-forward starts again after a reset, so it now starts on the same local port.
- **Only tracked files are formatted.** `make lint` runs `gofmt` on `git ls-files`. A new file isn't checked until
  it is added, so CI found what the local lint didn't (step 3). `git add -N` on new files before linting closes the gap.


## 43. Phase 8, step 4b: the kubeconfig for admins, angband-logs retired (2026-12-12)

- **"For admins only" means the kubeconfig's way is asked for, never fallen into.** Without a login, a user command
  no longer quietly reads `$KUBECONFIG`. It refuses and points at `angband login`. A kubectl flag (`--kubeconfig`,
  `--context`, `-n`) still chooses the kubeconfig, and `cache` always takes it. Users keep their RBAC (decision 14):
  this changes the default, not the boundary.
- **A service folded into the API leaves nothing behind but a Role's name.** angband-logs' Go code, its image, chart
  template, values, NetworkPolicy, CI build and digest pinning all went. Its Role `angband-agent-logs` stays, since it
  still grants the gateway Service's address to the kubeconfig's `up`. Renaming it would mean deleting and binding it
  again on every cluster, for nothing.
- **Tests that move to a user's namespace carry the namespace with them.** Phase 9's checks looked things up in the
  shared namespace (`E.ns`). Once Alice runs the agents, each helper that checks a StatefulSet, grant, pod or volume
  takes the user's namespace instead. Decisions through the API don't name the agent, so T81 tells two agents apart
  by the path each one calls.
- **A test CA with a lifetime needs renewing in the script that made it.** The e2e CA lasts 7 days. A week after
  setup, angband-api's login to the fake GitHub failed with "certificate has expired", which looked like a code
  failure. `setup.sh` now makes the CA again when it has less than a day left, and restarts everything that trusts it.

## 44. Phase 8, step 5a: users as objects, angband-users (2026-12-12)

- **A reconciler that writes RBAC should bind ClusterRoles, not write Roles.** Kubernetes lets you create a Role only
  if you hold every permission in it, or have `escalate`. To write the users' Roles, angband-users would have needed
  everything an agent operator can do, in every namespace. Instead, the chart defines the rules once as ClusterRoles,
  and angband-users binds them per namespace, with `bind` limited to those three names. Its rights are now "make
  RoleBindings to these", not "grant anything".
- **What RBAC can't scope, an admission policy can.** angband-users must write ConfigMaps, NetworkPolicies and
  RoleBindings in namespaces that don't exist when the chart is rendered, so its ClusterRole is cluster-wide. A
  ValidatingAdmissionPolicy, matched on its ServiceAccount, holds those writes to namespaces labelled as a user's,
  checks the namespaces it makes, and forbids deleting one.
- **A powerful ServiceAccount never lives where users create pods.** A pod may name any ServiceAccount in its own
  namespace. angband-users runs in the egress namespace, as `scripts/user-context.sh`'s accounts live in
  `angband-users`, not in an agents' namespace.
- **Copy from the shared namespace instead of rendering twice.** The agents' defaults, the NetworkPolicies and the CA
  bundle are copied from the shared namespace, so the chart stays their only source. A watch on the source keeps the
  copies current, and trust-manager no longer needs a list of every user's namespace.
- **Parity is about effect, not objects.** The objects changed (Roles became ClusterRoles, bindings were renamed),
  so a YAML diff against 7g would fail for no reason. The test expands every binding into the
  (group, resource, name, verb) tuples each subject holds in each namespace, and compares those with a fixture of 7g's
  render. It caught a removed rule when tried; Go's test cache had first hidden that (`-count=1`).
- **Taking objects over from Helm needs care on both sides.** A Helm upgrade deletes what the new chart no longer
  renders, a namespace included, unless the live object has `helm.sh/resource-policy: keep`. `setup.sh` sets it
  before the upgrade, and ArgoCD's `Prune=false` does the same on OrbStack. On the reconciler's side, an object has
  only one controller: trust-manager's bundle copies, owned by its Bundle, are deleted and recreated rather than
  applied over.
- **An envtest as admin can't catch a cache wider than the RBAC.** The manager watched ExternalSecrets cluster-wide,
  but angband-users may read them only in the egress namespace. On kind, the cache never synced and nothing was
  reconciled, while envtest, running as admin, passed. Each cached type's scope must match its Role:
  `cache.ByObject` limits ExternalSecrets to the egress namespace, and ConfigMaps and NetworkPolicies to its own
  label outside the shared namespace.
- **An admission policy's rules apply to deletes too, on the old object.** "What it writes carries the user's
  label" refused deleting trust-manager's unlabelled bundle copy. The label rule now covers writes only; a delete is
  still held to a user's namespace.
- **ArgoCD and Helm must not see the reconciler's objects as theirs.** Its objects carry
  `app.kubernetes.io/managed-by: angband-users` and never the chart's labels, which ArgoCD would take for its own and
  prune.
- **An e2e cleanup shouldn't go through the path under test.** T116's `down` went through the API and the tests'
  port-forward; when that broke (CI, a reset after a WebSocket), the agent stayed, and the next run's `up` found it
  already there and never wrote a fresh `allow`. Cleanups now delete with the tests' own rights.
- **Retrying hid the cause, and not for long.** §41 restarted the tests' port-forward when it ended, but only when the
  tests' own client dialled. The CLI is another process: it got an EOF, and a retry of its read-only commands then met
  a closed port. The cause is client-go's `PortForwarder`, which carries every connection on one stream connection and
  closes it at the first error on any. The e2e now forwards each connection on its own, so a reset ends only that one,
  as through a LoadBalancer. The retry is gone. Checked by logging the resets: 4 in a run of 100 passing tests.
- **A label does nothing until something selects it.** 5a labelled the shared namespace `angband.io/trust-bundle`, and
  its PR and docs said the Bundle selected it, but `pki.yaml` still selected `angband.io/agents`. On OrbStack,
  trust-manager then failed to patch the users' copies, which angband-users controls, and ArgoCD showed `angband` as
  Degraded. Kind didn't show it: trust-manager's `targetNamespaces` there left out the users' namespaces, so it skipped
  them. `TestUsers` now checks the selector against both namespaces' labels.
- **`Prune=false` keeps an object, but ArgoCD still tracks it.** A user's namespace from before 5a stayed, as meant,
  and kept the application OutOfSync. Once its `User` is Ready, an admin hands it over by removing the tracking
  annotation: `kubectl annotate namespace angband-u-<id> argocd.argoproj.io/tracking-id-`.

## 45. Phase 8, step 5b: a user needs no Kubernetes account (2026-12-12)

- **Impersonate one kind of name, made for it.** The API used to act as each user's `kube` subject, which took three
  forms (a user, a group, a ServiceAccount), each with its own impersonation rule. Acting as `angband:user:<id>` for
  everyone leaves one form, which nobody authenticates with. So an admission policy can check it with one regular
  expression, and the same binding serves a user with no Kubernetes account.
- **A rule without `resourceNames` means everyone.** With no active user, the impersonation list must have no rule at
  all, not a rule with an empty list. The renderer, its unit test and the admission policy each hold that.
- **`escalate` can be limited to one object.** angband-users must write a ClusterRole that grants what it doesn't hold
  itself. With `resourceNames` on that one ClusterRole, and an admission policy on its content, `escalate` gives no
  more than the list needs. With server-side apply, even the first create is authorized with the name.
- **Nobody should share the rules of one object with a GitOps tool.** The list has a name of its own, which the chart
  binds but never renders; otherwise ArgoCD would put back its own version at each sync.
- **Watching a namespace beats mounting a list.** angband-authz mounted one Secret per user, so its Deployment changed
  with each user. It now watches the personal Secrets' namespace: a value is in use within a second of its sync. The
  price is the right to read every Secret there, which is why nothing else lives in that namespace.
- **One External Secrets release, one namespace.** `scopedNamespace` takes a single namespace; the alternative is
  cluster-wide rights on Secrets. A second release with the controller only costs one small pod and keeps both scopes,
  in Kubernetes and in the store.
- **A configuration check can outlive its reason.** "runAs labeller, but there are no users" was right when users were
  a list in the values. They now come and go while everything runs, so the check was removed.
- **A new image must be pinned where the others are.** The digest PR updates only the images a values file already
  pins. 5a left angband-users on `master` on OrbStack, so after 5b the node reused its cached 5a image, which refused
  the new configuration and crash-looped. `TestOrbStackPinsOurImages` now checks that every image of ours is pinned.

## 46. Phase 8, step 6a: signing up (2026-12-12)

- **An id derived from the account makes signing up idempotent.** A random id needs a lock or a search to avoid two
  `User`s for one account. A UUID v5 of the GitHub number needs neither: the second create says "already exists".
- **A field GitOps renders can't be changed at runtime.** With `state: active` in the chart, ArgoCD would let a
  suspended user back in at its next sync. The chart now leaves the state out and the CRD defaults it. The default is
  applied before admission, so the policy still sees `active`, and refuses it, when the API omits the state.
- **Let Kubernetes decide who is an admin.** The API has no admin check of its own: it acts as the caller, and the
  ClusterRole bound to the listed admins answers. The one rule RBAC can't say, what an admin may change, is the
  admission policy's.
- **A device code works once.** GitHub answers with the token a single time, so "not a user" can't be followed by a
  sign-up with the same code. Signing up is its own flow rather than a step after a failed login.

## 47. Phase 8, step 6b: personal secrets through the API (2026-12-12)

- **Write-only can be the store's rule, not a promise.** OpenBao's KV engine splits `data/` (the values) from
  `metadata/` (names, dates, deletion). A policy with `create` and `update` on the first and `read` and `delete` on the
  second shows when a value was stored and never what it is. `+` in a policy path is one segment, so it can't list users.
- **One role for all users moves one check to the API.** The store can't tell whom the API acts for. The id comes from
  the token only, and the worst a stolen API can do is replace values.
- **Between a merge and its digest PR, the old image runs with the new chart.** The API refuses unknown configuration
  fields, so a new field would have stopped its new pods in that window (it did for angband-users, after 5b). New
  settings that the old image must ignore go in the environment.
- **A prerequisite set up by hand must not stop the pod.** The store CA's ConfigMap is mounted `optional`, and it and
  the token are read at each use: the API starts without them, and works as soon as they come.
- **External Secrets doesn't back off on a missing value** when `deletionPolicy` is `Delete`: no value is a normal
  state (`SecretDeleted`), looked at again at each `refreshInterval`. A user's first value comes within a minute.
- **`make secrets` reads commits, not the working tree.** Run before committing, it says nothing about the change. Run
  it after the commit and before the push. This time it was a false alarm, in the API description oapi-codegen embeds.

## 48. Phase 8, step 7a: repositories as objects (2026-12-13)

- **What the chart computes from a list must move when the list becomes objects.** The controller's GitHub access and
  its admission policy's parameters came from `controller.repositories`, at render time. With `Repository` objects they
  must change while everything runs, so a service writes them. It isn't the controller: a component that writes its own
  access has no limit.
- **Server-side apply doesn't take back what someone else added to a set.** `repositories` in an AgentGrant is a set:
  an apply, even a forced one, leaves the items another manager owns. To put a widened grant back, use an update.
- **But only an apply can create under a Role that names the object.** A plain create doesn't carry the name, so
  `resourceNames` refuses it. Hence an apply to create, and an update to change.
- **One parameter object per policy.** A ValidatingAdmissionPolicy with several parameter objects requires all of them
  to pass, so "one of the `Repository` objects" can't be said that way. A single list, written by a controller, can.
- **One grant for many is all or nothing.** One repository outside the ceiling stops every trigger. The `Ready`
  condition now says which one; checking before declaring is 7b's job.
- **An answer belongs to a generation.** angband-authz's "accepted" for the previous scope says nothing about the new
  one. Until it answers, a new repository waits, and those already watched stay watched.

## 49. Phase 8, step 7b: declaring a repository (2026-12-13)

- **A service that needs a token can be a caller like the others.** angband-api keeps no GitHub token. It calls through
  the gateway with a placeholder and an AgentGrant of its own, so angband-authz mints, caches and logs, and the API
  holds nothing to steal. It took a namespace label, a pod label, one grant and one port.
- **"Is the App installed here?" is a question for the installation, not the repository.** A public repository answers
  whether the App is there or not. `GET /installation/repositories` lists what the token really reaches, and gives the
  exact spelling, which matters: the ceiling compares short names with their case.
- **The first real declaration was refused, rightly.** On a personal account's repository, GitHub makes only the owner
  an admin; collaborators get `write` at most. The fake had an admin who wasn't the owner, which only an organization
  allows. The test repositories moved to an organization, `AngbandSpikeOrg`.
- **An App's installation doesn't follow a transferred repository.** The token was still minted, but no longer reached
  it. The repositories, the App and the installation ID in the catalog had to move together, while GitHub's redirects
  made the old names look fine.
- **Match people by number on both sides.** `GET /user/<id>` gives today's handle, and the permission's answer carries
  the account's number again: a handle renamed or taken in between can't pass for someone else.
- **Two ceilings that must agree need a test.** What can be declared (`GITHUB_APP_CHECK`) and what can be watched
  (`GITHUB_APP_TRIGGERS`) are two lists in one file. If they differ, one user's declaration could stop everyone's
  triggers.
- **Whoever writes a command isn't whoever pays for it.** With `labeller`, a repository's admin writes the command and
  the labeller's credentials run it. With `federated`, the organization pays, so that choice is an admin's.
- **Ask Kubernetes who is an admin, don't copy the list.** The API asks with a SelfSubjectAccessReview as the caller, so
  the chart's ClusterRole stays the one answer. The policy does need the ids, and the chart renders both.

## 50. Tokens that outlived their expiry: the laptop slept (2026-12-13)

- **Go's monotonic clock stops while the machine sleeps.** `time.Now()` carries two clocks, and `Before` compares the
  monotonic one when both sides have it. On Linux it doesn't count suspended time. After a 22-minute sleep,
  angband-authz still took a GitHub token for valid when it had expired: `401 Bad credentials` at each poll, until the
  monotonic clock caught up.
- **An expiry is a wall-clock time.** `.Round(0)` drops the monotonic reading, and the comparison then uses the wall
  clock. Durations (`time.Since`, timeouts) should keep the monotonic clock: there it protects from clock changes.
- **The 401 didn't look like an expiry.** The log said which token was minted and when: no renewal at 80% of its life
  was the clue, and the Mac's sleep log (`pmset -g log`) matched.
- **A fake clock hides this.** `clock.Add(d)` moves both clocks together, which a sleep doesn't, so every expiry test
  passed. Go offers no way to move only one: the new tests check that the stored time has no monotonic part.

## 51. Importing a generated web project (2026-12-13)

- **Clean the import before its first push.** A public history keeps everything: large images, sample secrets. The
  commit was rewritten while it was still local.
- **A hand-written client needs a check that can fail.** The contract's test has a case for each kind of drift, on
  altered copies of the API's file. One of them found the check looping forever on a type that refers to itself.
- **Tapir documents every list as optional**, though reading one fails when it's missing. Compared as is, the check
  would have missed the API making a list optional. The module's own list schema says "required".
- **YAML reads `on` and `off` as booleans.** An enum holding them isn't a list of strings, and the check read it as no
  enum at all: it now compares any value.
- **A single-page app needs its paths on the server.** `/login` worked in development, where Vite answers everything,
  and gave a 404 in the image. `staticResourceGetServerEndpoint` also answers below its path (`/login/anything`), so
  the pages use exact paths.
- **sbt has no lock file**, so a vulnerability scanner has nothing to read. The build writes one, in Gradle's format.

## 52. Logging in with a browser, without giving the browser anything (2026-12-13)

- **The state and the PKCE verifier stop two different thefts.** The state ties GitHub's answer to the browser that
  asked: without it, someone's own code can be slipped into another's browser, who then works in their account. The
  verifier ties the code to who asked for it: a code read in a log or a history is worth nothing.
- **Who makes them is who checks them.** The web backend keeps both with the browser's login in progress, so the API
  stays without state. The API has the client secret, so the web backend never does.
- **What a login learns has to travel with its refusal.** To register someone, the web UI needs their account as GitHub
  gave it, not as the browser says. A typed field of the problem carries it, not its text. An account two users share
  gets no such field: that is an admin's mistake, and mustn't lead to a registration.
- **One path segment can be the whole policy.** External Secrets may read `<env>/+`, one segment: a value under
  `<env>/api/` is out of its reach without a word changed, and the API's role reads that path only.
- **Don't let a check you skipped look like one that passed.** `go test` alone skips the tests that need a real API
  server, in half a second: `make test` runs them.

## 53. Sessions, and asking to join (2026-12-14)

- **Let the API say who is an admin, every time.** The web backend keeps no list of admins and no right of its own: it
  asks for the users' list with the person's token, and a refusal is the answer. An admin who loses their role loses
  the page at their next click.
- **Two writes that can't be one: the one that counts first.** Approving creates the user, then notes it in the
  database. If it stops in between, the person still waits in the list, approving again finishes, and refusing is
  refused, since the API knows them already.
- **`SameSite=Strict` isn't sent after GitHub's redirect, and that's fine.** The page it lands on needs no session; what
  the page then asks, from our own site, sends the cookie. Only the login's own cookie has to be `Lax`.
- **`SameSite` is about the site, `Origin` about the host.** Another host of the same domain is the same site. Checking
  `Origin` on everything that changes something closes that.
- **One stand-in for the tests and for development.** It serves the client's own Tapir endpoints, so it can't answer
  what the contract doesn't allow, and the tests go through the real client. The same journey on kind, against the real
  API, then worked the first time.
- **Two implementations, one list of tests.** The in-memory registrations of the tests pass what PostgreSQL's pass:
  otherwise the other tests would prove something about a fake only.
- **A refused write that escapes `either`.** zio-magnum 4.2.1's `zUpdate` ran the statement outside `attempt`: what
  PostgreSQL refused was a defect, and the wait held one of ZIO's own threads. The test of a refused write found it;
  fixed upstream in 4.2.2.
- **zio-http gives a server's port only once routes are installed.** Asking first waits forever: twenty tests hung, each
  until its timeout.
- **Tapir's documents describe a server.** They add the 400 it would answer to an unreadable body: for a client's
  contract check, that answer has to be left out.
- **A strict content policy finds what you didn't write.** A library sets one inline style: it's allowed by its hash,
  not with `unsafe-inline`.
- **Headless Chrome is never narrower than 500 pixels.** A "phone" screenshot made by the window's size is cut off on
  the right, whatever the page does. Emulate the device instead.

## 54. Deploying a web application that isn't trusted (2026-12-14)

- **The safest right is the one that isn't there.** The web UI has no Kubernetes token, no store role and no way to the
  internet. "It can't create a user by itself" is then a short test, not an argument.
- **A stand-in agrees with whoever wrote it.** Ours told a suspended user so at every call; the real API ends their
  session, and only the next login says why. The module's tests passed, and the first run against the real API didn't.
- **Test what the database says as if someone else wrote it.** A line inserted by hand, with a number that isn't the
  account's, is refused at the approval, because angband-api asks GitHub.
- **One External Secrets release per namespace adds up.** Three now. It is the price of none of them being able to read
  every Secret, and each new one is a values file and a command.
- **PostgreSQL's image reads its password once,** when its volume is empty. The store's copy can change without it.
- **Since PostgreSQL 18, its image keeps data in a directory per major version.** The volume goes one level higher than in
  older examples. A new major version refuses to start beside the old data (corrected 2026-12-27: this said it starts empty,
  which nobody had tried. A rehearsal on a copy took a minute, and changed the procedure).
- **PostgreSQL's first start listens on its socket before its port.** A readiness probe over the socket says yes too early.
- **A scan that always fails is one nobody reads.** Debian leaves some vulnerabilities open, so the image's scan fails only
  on what a newer version fixes, and counts the others. Try it on an old image first: it has to be able to fail.
- **An image pinned by digest can't be turned on before it exists.** The chart and the first publication come in one pull
  request, the environment that pins it in the next.
- **"Built when its inputs change" never builds what was there before the rule.** The web image's publishing job came in a
  pull request that changed nothing in the image, so the merge published nothing. The next change to the image did.

## 55. What answers may not be what you deployed (2026-12-16)

- **Look at the certificate's issuer, not only at "verified".** OrbStack puts its own HTTPS proxy before the cluster's
  LoadBalancer. The web UI answered, its certificate was valid, and it wasn't ours.
- **`curl --cacert` on macOS adds a CA to the system's, where Go's `RootCAs` replaces them.** So one said yes and the CLI's `--ca`
  would say no, for the same address. To check who signed, use `openssl s_client` with `-CAfile`, against the gateway's IP.

## 56. An installation guide is only true once it has run on an empty cluster (2026-12-16)

- **Install what is waited for before what waits.** Namespaces, platform, secrets, then Angband: every certificate and secret was
  ready 25 seconds after the chart. The order we grew in (the chart first) starts with everything denied.
- **A slow link looks like a broken installation.** `istioctl` gave up after 5 minutes on a pod that was only downloading, and
  ArgoCD on a 45 MB repository. A node downloads one image at a time, so one big image holds up all the others.
- **`--take-ownership` (Helm 3.17) adopts objects made by hand,** without the labels and annotations `test/e2e/setup.sh` writes. ArgoCD then
  took the release over from Helm with no pod restarted.
- **ArgoCD can read the chart from one repository and the values from another** (`sources`, with a `ref`). Nobody needs a fork of this one
  to keep private values.
- **ArgoCD says `Progressing` for as long as a LoadBalancer Service has no address.** On kind, for ever.
- **Made-up accounts test more than expected.** The provider's refusal (`invalid x-api-key`, `Integration not found`) proves the way out, the
  swap and the store's signature, with no real credential at risk.
- **Writing for someone else's cluster shows the assumptions.** One API server address, no annotations on the load balancer's Service, no pull
  secret for agents: none matters on a laptop, each can stop an installation elsewhere.

## 57. Three limits that looked alike, and one that wasn't (2026-12-16)

- **Two were a list and a map in the chart.** `cluster.apiServer.ips` and `api.ingress.annotations`, with the objects of every existing environment
  unchanged (compared before and after).
- **The third is a question of rights.** A registry password for agents' pods must be a Secret in each person's namespace, made while Angband runs by
  angband-users, which has no right on Secrets on purpose. Look at who would have to do the work before calling a change small.
- **A new folder is "code" to CI until told otherwise.** The installation guide's pull request ran every end-to-end test for examples nothing there
  reads. The default is the safe one; adding a folder includes saying which jobs read it.

## 58. A name that isn't in the DNS isn't hidden (2026-12-16)

- **Ask who calls it before publishing it.** The API was public because the CLI needed it. The browser never calls it: the web UI's server does, inside.
- **A gateway answers to the name the client sends,** not to what the DNS says. Without a record, anyone who knows the address and guesses the name still
  gets in. What isn't public needs a port the public Service doesn't have.
- **A public certificate publishes the name too,** in the certificate logs. What stays inside takes Angband's own CA.

## 59. A live page, and the connections it leaves behind (2026-12-16)

- **A test that fails one time in three was right.** "The page is closed: so is our connection to angband-api" looked like a flaky test. Opening
  30 streams and leaving at 0, 5, 12, 20 ms showed it: left while it was being opened, a stream stayed open for ever. The answer came once nobody was
  there to read it, or to close it.
- **Give a stream an HTTP client of its own,** and shut the client down with it. Cancelling a request on a shared one doesn't cover the moment
  between the answer and its first reader.
- **`EventSource` reopens a connection that drops, not one that is refused.** A single 503, as while a server restarts, stops it for good: the page
  has to try again itself.
- **A page can be right and unreadable.** Looking at it in a browser showed dark text on a dark background, and a checkbox whose tick our security
  policy blocked. No test says so.
- **Made-up samples invent behavior.** Ours showed `example.com` denied by the gateway. In the cluster that request never gets there: the network
  drops it, so there is no verdict to show. The end-to-end test said so; the stand-in had agreed with us.

## 60. Silence, an end, and a cut look the same (2026-12-17)

- **A time limit on the first answer is a limit on silence.** angband-api answers a run's output with its first byte, so that an error can still be an
  error. `claude -p` writes nothing until it's done: our 30 seconds, right for every other call, would have cut every real run.
- **A stream that stops doesn't say why.** The run ended, the API restarted, or the connection dropped: all three are the end of an answer. Ask
  something else, here the run's state, and tell the page explicitly. Otherwise `EventSource` reads a finished output again, for ever.
- **The state comes after the fact.** For a second after its last line, the cluster still said `running`. The stand-in changed both at once, so only the
  end-to-end test saw it.
- **Start over when you can't resume.** The decisions have times to resume from; text has none. Reading it again from the start is simple and right.
- **The contract check pays for itself.** It refused a duration we had as 64 bits and the API hadn't, before any page existed.

## 61. "My" run wasn't mine (2026-12-17)

- **The first real look at the runs' page showed nothing.** The person who put the label on expected their run; the trigger ran for the organization, in
  a namespace no user reads. Every part was right, and the result was useless.
- **Our tests started their runs as Alice, so Alice saw them.** The one deployment we have started them another way. Try a new page on the real setup, with
  what really happens there.
- **An empty page must say why it may be empty.** "You have no run" was true, and sent the reader looking for a bug.

## 62. A new view needs a right, not a filter (2026-12-17)

- **The organization's runs for admins took one small Role.** The API acts as the caller, so it asks Kubernetes in the shared namespace and passes on the
  answer. There is no "is this person an admin" in our code to get wrong.
- **A read-only view is three rights:** list the Jobs, list the pods, get the log. The test asks Kubernetes what an admin can't do, not only what they can.
- **A message shown to people goes stale too.** The issue's comment said "people with access to the cluster", true before there was a web UI. It now says who
  can follow the run, and where.

## 63. Removing something its own work still needs (2026-12-17)

- **Deleting a `Repository` took away the access its running work reports with.** The run went on, and its issue said "running" for ever. Ask of each delete:
  who still needs this, and how long?
- **There was a second way in:** taking the last trigger away drops the same access. Look for everything that causes the effect, not only for the button.
- **Say it before doing it.** The controller writes "a run is going" on the object, then starts the run. The delete names the version it read. Whichever comes
  first, the other is refused, with no lock.
- **Believe the runs, not the label.** Someone can leave a label behind; a run ends.

## 64. "The past, then what's new" leaves a hole (2026-12-17)

- **A decision made 70 ms after the page opened never showed.** The API read the log's past, then followed the log from its end, and the line fell between
  the two. The test failed now and then for days, and looked like a slow machine.
- **Overlap, then drop what was sent.** Following now starts a minute before the past was read. Reading twice is safe; reading with a gap isn't.
- **Reproduce the timing, not the load.** A test that writes a line exactly between the two reads failed every time with the old code.

## 65. What people want, and what runs (2026-12-17)

- **Two stores are fine when each answers one question.** The database says what someone prepared; the cluster says what is up. Trouble starts when one copies
  the other by itself. Here a person presses *Apply*, or *Keep what runs*.
- **So don't store "is it up" in the database.** It would be wrong as soon as someone used the CLI. The page asks, each time.
- **Put the checks where the effect is.** A row gives no right, so saving needs few checks, and changing one behind our back gains nothing: *Up* asks
  GitHub and Kubernetes, as the person.
- **A list read again every 5 seconds mustn't redraw the form someone is typing in.** Keep what they write apart from what the server says.

## 66. A name isn't an identity (2026-12-17)

- **Stop an agent, start it again at once, and the new start said "up" while looking at the old one.** The old pod has the same name, and stays ready for a
  second or two. The clone went into a workspace that was being deleted. 2 runs in 9.
- **Ask who owns the pod, not only its name and its state.** A start now waits for a pod of its own StatefulSet, by its UID. The deletion mark isn't enough:
  Kubernetes puts it on a moment later.
- **The command line had the bug too.** Nobody types `down` and `up` within a second; two buttons on a page make it ordinary.
- **One pass says little about a race.** The test passed the first time. It was repeated because the code left a doubt, and that found it.
- **What must outlive the page belongs to the server.** The API stops a start when its client goes away, so the client is our server, and the page only
  watches. Sending the whole state at each change, rather than what changed, makes a reload need nothing special.

## 67. Fail closed, but on the right lines (2026-12-18)

- **The agent's page showed requests "denied" with nothing in them.** angband-api took every line of angband-authz naming the agent as a decision, and
  reported anything but an *allow* as a *deny*. Its pod being mapped became a refusal.
- **Failing closed is for verdicts, not for everything in the log.** First choose the lines that are verdicts, by their kind; then be strict with them.
- **Our tests looked for the line they caused,** so they never saw the others. The first real use did. A test now refuses a decision with no request.
- **The same lines had no namespace,** so they reached anyone with an agent of that name. Choosing by kind closed that too.

## 68. Splitting a suite: what every half needs (2026-12-18)

- **The e2e job took 44 minutes; two halves side by side take 21.** The images, built one after the other, took 8 of them; built side by side
  with `docker buildx bake` and a warm cache, under a minute. The tests split by their length: the six longest are one half.
- **A half is defined by one list, run in one and skipped in the other.** No test is lost, and a new one lands somewhere without anyone choosing.
- **But some tests are everyone's.** The NetworkPolicy probe must pass first on each cluster; the first half left it out, and its tests
  refused to run. A split's list is of the tests that may go to one half; what every half needs runs in both.
- **Side by side isn't faster when the work is the same everywhere.** Six Dockerfiles each compiled every dependency: on four CPUs, together or one
  after the other, 7 minutes. One `go build` shares it; each image's build stage is replaced by its program (a named build context takes the
  place of the stage of that name), so the image is still the release's. The flags are read from the Dockerfiles, never copied.
- **A make variable eats `$`:** `-run '^(TestA)$'` passed through `make` loses its anchor. The halves' patterns have none.

## 69. A relay is as bounded as what it reads with (2026-12-18)

- **zio-http reads a WebSocket into a queue without bound.** Its own source says so. A writer sent 250 MB in under a second
  to a reader that had taken 43 frames: everything waited in the reader's memory. Its sends do wait for the socket, so only
  the reading side has no brake.
- **The JDK's WebSocket reads a frame when asked** (`request(1)`). Asking only once the previous frame is passed on
  carries the brake through the relay: in the test, a page reading a frame every 50 ms held the source to 63 frames in
  3 seconds. A terminal's `yes` with a slow browser now slows the command, not our memory.
- **zio-http upgrades whatever subprotocol the client offers,** without one if it doesn't match, and its client accepts a
  server that answers none. A protocol's name is checked by us, on both sides.
- **A WebSocket opens with a `GET`,** so a guard that lets reads through lets it through too: the terminal checks the
  `Origin` itself.
- **A listener that hands frames on must wait for each hand-over before asking for the next one,** or two frames in a
  row can swap places. The relay did; the tests' pretend page didn't, and in CI (#205) it once read the close before the
  `exit` frame that came just ahead of it.
- **A process started with `&` from my shell pauses between my turns:** an hour-long test ran four minutes in fifty. Long
  tests go in a background task of their own.

## 70. A button's action is read when it's clicked, or never again (2026-12-18)

Step 10d, the settings page.

- **An action kept in a `val` reads the form once, when the page is built.** `val save =
  PersonalEndpoint.choose(Defaults(chosen.map(_.now())))` would have saved the choices as they were on arrival, whatever
  the person picked: the ZIO is lazy, its argument isn't. A `def`, passed by name to the button, reads them at each click.
- **A field that sends a secret empties itself as it sends,** before the answer: whatever comes back, the page holds no
  value. The page never gets one back either, so *Replace* stands in for *Show*.
- **A secret's value is a type of its own whose `toString` hides it** (`SecretValue`, `PersonalSecretValue`), so that
  nothing printing a request, an error or a log line can leak it. The test looks for the value in every log line the
  server wrote, and finds none.

## 71. A CRD's rules have a cost budget, and YAML has its own escapes (2026-12-18)

Step 12a, the `Profile` object.

- **The API server refuses a CRD whose CEL rules may cost too much,** estimated from the worst case: `env` as a map,
  with one rule over its keys and one over its values (`self.all(k, self[k].matches(...))`), went 1.4 times over the
  budget, even with `MaxProperties`. A list of `{name, placeholder}` (`listType=map`) with a `Pattern` on each field
  says the same with no CEL at all: patterns are free. Try a CRD on a real API server (`kubectl apply --dry-run=server`)
  before writing the code around it; `controller-gen` doesn't estimate.
- **What the chart can't put in the schema goes in an admission policy with parameters** (`paramKind: ConfigMap`): the
  providers' hosts and the catalog's secrets are the installation's, not the CRD's. `parameterNotFoundAction: Deny`
  refuses everything if the ConfigMap is missing, rather than letting anything through.
- **`\'` is not an escape in a double-quoted YAML string.** A CEL message with an apostrophe inside `"..."` either breaks the
  document or needs `\\'`; rewording it is simpler.
- **Moving data from a ConfigMap to objects keeps the readers' code** when one function (`agent.LoadConfig`) fills the
  same structure from both, by format version: the older format still reads as before, so an older cluster and a newer
  CLI still agree.
- **Deleting the kind cluster orphans its store's keys.** OpenBao's data lives in the cluster, its unseal key and root
  token in `~/.config/angband-store/kind-angband-e2e`: `kind delete` alone leaves a key for a store that's gone, and the
  next setup unseals a fresh, uninitialised one (`400`). Set the folder aside (`.old-<date>`) with the cluster, or keep
  the cluster and let `make e2e-cluster` upgrade it.

## 72. A policy has one parameter: whoever computes it owns a ConfigMap of its own (2026-12-18)

Step 12b, profiles declared through the API.

- **A declared profile triggers may use needed the controller's runs' limits to follow it,** and those were the
  chart's: an admission policy's parameter, computed from the values. A policy binding names one ConfigMap, so the
  floor (the chart's) and what follows the objects (angband-users') can't be two keys of two writers: angband-users
  reads the chart's ConfigMap and writes the whole parameter into another, `angband-controller-limits`.
- **A new name, not a taken-over one:** had angband-users started writing the chart's ConfigMap, ArgoCD would prune
  it once the chart stopped rendering it (it carries ArgoCD's tracking), and the policies would deny every run until
  angband-users wrote it again. A new name leaves the old one to be pruned harmlessly.
- **Until the image that writes it runs, nothing does:** the chart and the images arrive in two merges (the code, then
  its digests), and the policies say `parameterNotFoundAction: Deny`. Between the two, runs are refused rather than
  let through.
- **The API checks what the cluster checks, for words:** the CRD and the admission policies hold every profile,
  `kubectl`'s too; angband-api says the same first, naming the host or the secret, and passes on a policy's own
  message when it's the policy that refuses.

## 73. A component library styles the native elements, and the page's policy may refuse what it draws (2026-12-19)

Step 12c, the profiles page.

- **WebAwesome's native styles reach a plain `<input type="checkbox">`:** sized like a text field, and its check mark
  is an `::after` masked with a `data:` SVG. The page's Content Security Policy (`default-src 'self'`) refuses that
  image: every checked box logged an error and showed no mark. Native checkboxes (`appearance: auto`, and the
  `::after` taken away) in a class of the page's own fix both, without loosening the policy.
- **Look at the page in a browser, with its console:** the tests went through the API and were green; only the
  screenshot and the console showed it.

## 74. An agent's push can't touch CI: its App has no *Workflows* permission, and should keep none (2026-12-19)

The first triggered run on the declared `orca`, on OrbStack (issue "Add CI check on PR").

- **The run worked up to the push:** Orca wrote `.github/workflows/ci.yml`, tested it, reviewed it and committed it.
  The token reached GitHub and was accepted. Then GitHub refused the branch: a GitHub App needs *Workflows* to create or
  change a workflow file, and ours has only *Contents* and *Pull requests*.
- **The access log says less than it seems:** the push (`POST …/git-receive-pack`) answers `200` even when a branch is
  refused. The refusal is in git's report, in the body, which the gateway doesn't log. A 200 with a short answer
  (202 bytes here) and no pull request afterwards is the sign.
- **Keep the refusal:** a workflow runs on its own pull request, on GitHub's runners, with the repository's Actions
  secrets. Granting *Workflows* would let an agent run code there, outside the gateway that is the whole point. GitHub
  makes this check for us; a person writes CI.
- **"Succeeded" doesn't mean a pull request:** the run exited 0, because Orca reports a failed push and goes on. The
  end-of-run comment lists the run's PRs, and here it listed none.

## 75. Two names for one repository: check the full name, scope the short one (2026-12-19)

Step 13a: GitHub decides who may start an agent on a repository.

- **A scope holds the short name only** (`angband-spike`), because the token is minted for one installation, under
  one owner. Asking GitHub about the name the *caller* typed would let someone admin of `their-account/angband-spike`
  pass for the installation's `angband-spike`. The check asks GitHub about the name the installation lists, and the
  agent is made with that spelling.
- **Derive what's needed from what the credential can do**, not from its name: the catalog says each App secret's
  `permissions`; one that may write needs `write` on GitHub. A catalog that can't be read needs the most, never less.
- **Ask again where access is renewed:** `extend` moves an expiry, so it's where losing access on GitHub can count
  without a background job.


## 76. A new writer for old objects: let its policy adopt them, and split reading from writing (2026-12-19)

Step 13b: angband-api, not the user, writes the users' `AgentGrant`s.

- **Objects from before the change have none of the new labels.** The API's admission policy requires
  `angband.io/created-by: angband-api` and the user's label. A policy that also required them on the *old* object
  would refuse every `extend` of an agent started before the upgrade. It accepts an old object with no `created-by`
  (a user's), never the controller's. Each write the API makes puts its labels back, so the next one finds them.
- **Read as the caller, write as yourself.** The grant is read with the user's rights (they keep `get`), and written
  with the API's own. So the API needs `create`, `update` and `patch` on grants, but no `get`, and no `delete`: the
  StatefulSet owns the grant, and garbage collection removes it.
- **A parity test that guards a past design must say what changed on purpose.** The 7g parity test compares users'
  rules with 7g's. It now removes the three grant verbs on purpose, with the reason, rather than being rewritten.

## 77. A strict parser makes a new field an ordered change (2026-12-19)

Step 13c: the catalog gains `installation: true`, which angband-authz needs before it refuses unscoped App secrets.

- **The catalog is parsed strictly** (`UnmarshalStrict`): a field the running version doesn't know makes the whole
  catalog fail to load. So the new field can't go first. The code goes first, then the catalog, and between the two
  the one grant that needs the field (angband-api's own) isn't accepted.
- **List what a new refusal would refuse, before it's live.** One `jq` over `kubectl get agentgrants -A` showed that,
  on OrbStack, the only unscoped App secret was angband-api's own: the window is a few minutes of `503` at starts,
  not broken agents.
- **A rule with two sides needs both reachable.** A github-app secret whose key was missing wasn't "scopable", so a
  grant could neither scope it (`ScopeNotAllowed`) nor leave it unscoped (`ScopeRequired`). Whether a secret may be
  scoped is about its kind, not about its key being there.
## 78. A list kept beside the source of truth drifts: drop it last, and guard its absence (2026-12-19)

Step 13d: the catalog's `repositories` lists go, once GitHub decides (13a), angband-api writes the grants (13b) and
no App secret is held unscoped (13c).

- **A copy of GitHub's answer is a second place to forget.** Each new repository needed the installation *and* four
  catalog lists, two of which had to stay equal; a repository declared outside the controller's list stopped it
  watching all of them. With the installation as the only list, there is one step and nothing to keep in sync.
- **Remove the copy only when nothing reads it.** The order was: the check that replaces it (13a), the writer that can
  be trusted to apply it (13b), the refusal that makes "no list" safe (13c), then the list. In that order, each pull
  request worked alone, and rolling back 13d is putting the lists back, with no code change.
- **Turn the old consistency test around.** A test compared two lists; now one checks that the shipped catalogs
  have none on the API's and the controller's secrets, and that only `GITHUB_APP_CHECK` is `installation: true`. The
  feature that stays optional (a ceiling) keeps one e2e user: `GITHUB_APP_RO` in the e2e catalog (T65).
- **Error messages carry the old procedure.** "Adds the repository to Angband's configuration" was still in the API's
  refusal; a grep for the removed step's words finds them in code as well as in docs.

## 79. A merge patch of a struct with `omitempty` can't say "false" (2026-12-19)

Step 15a: an admin grants a user the organization's Claude access per GitHub organization, `spec.federated` on the
`User`, written with a JSON merge patch.

- **`omitempty` turns `false` into "unchanged".** Marshalling the Go struct `{Agents: false, Runs: true}` sends
  `{"runs": true}`, so a merge patch keeps the old `agents: true`. The fix: build the patch by hand, `null` for each
  field that is off (which removes it), and `null` for the whole entry when it covers nothing.
- **A CEL rule on optional booleans needs `has()`.** With `omitempty`, a `false` field is absent, and `self.agents`
  on an absent field is an error, not `false`: `has(self.agents) && self.agents || has(self.runs) && self.runs`.
- **An admission rule written for one field can forbid another by accident.** "An admin can't change their own
  `User`" was meant for the state; it would also have kept an admin from granting themselves. The rule now compares
  the state, not the request's author alone.
- **A required boolean in a request body isn't checked** by the generated strict server: absent decodes as `false`.
  The spec says so instead (one left out is `false`), since a `PUT` replaces the grant anyway.

## 80. A rule enforced in three places needs each to see the same facts (2026-12-20)

Step 15b: the organization's Claude access only with an admin's grant, checked by angband-api (`up`, `extend`), the
controller (a labeller's run) and angband-authz (any grant in a user's namespace).

- **Each place names "the organization's access" its own way, so say where they meet.** angband-api and the
  controller read the agents' configuration, where nothing told the federated choice apart but its name: a
  `byGrant: true` marker on the choice. angband-authz reads the catalog, where it is the secret's kind
  (`anthropic-wif`). A mismatch fails closed: angband-authz refuses what the others let through.
- **A grant didn't say which organization it is for.** Its scopes hold short repository names until step 14, and an
  agent's StatefulSet holds `owner/repo`, which angband-authz doesn't read. The grant now carries the same annotation
  (`angband.io/repo`), and angband-authz holds its scopes to it, so the annotation can't name another organization
  than the one the token reaches. A grant from before has none: `extend` copies it from the StatefulSet, so a running
  agent recovers without being started again.
- **A check on a person's grant has to follow the grant.** Taking access back should stop a running agent, not only
  the next start: angband-authz watches the `User`s and re-checks every grant when one's `federated` changes (T150c).
- **Cut where the tests would have to change for another reason.** The plan's 15b also ended the runs that run as no
  one (`runAs: federated`), but most trigger tests use them; that part moved to 15d, which changes the triggers'
  default anyway. The e2e users get their grants at the start of the run, so every older test keeps its meaning.

## 81. Ready doesn't mean a pod's NetworkPolicies are in force (2026-12-20)

#234's CI: the NetworkPolicy probe reached the API server from its brand-new pod once, right after the pod was Ready,
and every lockdown test after it refused to run. The rerun passed; nothing in the change touched a policy.

- **The CNI programs a pod's policies on its own time**, after the kubelet reports the pod Ready. A check made at
  once can see the pod still open.
- **Wait for the state you expect, with a bound**, as the probe already did for its allow policy to open and to
  close: up to 30 s for the pod to be closed. A cluster that never enforces policies still fails, only later.

## 82. Before proposing a safeguard, look for it in the code (2026-12-20)

Asked whether a run should need a further check when the issue isn't the labeller's, I described a gap (the text
changing between the label and the run) and proposed refusing an issue edited after its label. Step 15c was planned
on it. Starting it, the controller turned out to have done exactly that since phase 7d (T110).

- **A design answer about existing behaviour starts with a search**, not with what the code probably does: here,
  `grep edited internal/controller` would have shown it in a second.
- **Say so as soon as it's found**, and shrink the step to what is new (here, the record of what ran: the text's
  hash in the comment and on the Job), rather than build the plan as written.

## 83. A default that needs a person breaks where there is none; a stored value is better reinterpreted than removed (2026-12-20)

Step 15d made a person's own subscription the default and every run its labeller's. Two things came up that the plan
hadn't said.

- **A default tied to a person has nowhere to go without one.** The operator's shared namespace has no user, so
  `personal` can't serve there: its agents now ask for `--anthropic federated` explicitly (the e2e operator's ups
  too). A hidden per-namespace default would have hidden the choice; the refusal already says what to do.
- **An enum value already stored is a contract.** Repositories hold `runAs: federated` (the CRD's old default was
  materialized at creation). Removing the value would have made them invalid at their next update; keeping its
  name with a meaning that fits the new rule (the labeller, on the organization's access, granted for runs) let
  every stored object keep working, and moved only the default (`labeller`).
- **A config field the binary reads strictly goes with the chart that renders it.** `controller.credentials` is
  gone from both at once, and the chart refuses it with why, rather than rendering a ConfigMap the new controller
  would refuse to start on.

## 84. A configuration read once needs its checksum on the pod; a refusal names every way out (2026-12-20)

On OrbStack, `controller.allowPersonal: true` was merged (#243), ArgoCD synced it, and the ConfigMap said `true`, yet
a label was still refused: the controller reads its configuration once, at start, and nothing restarted it. The pod
ran on the old value for 13 minutes, until `kubectl -n angband-agents rollout restart deployment/angband-controller`.

- **Every pod that reads a file once at start carries a checksum of it in its template.** angband-users and
  angband-cache already had one; the controller didn't. A chart test now checks that a changed value changes it.
- **A synced ConfigMap is not a running configuration.** The check after a values change is the pod's start time
  against the ConfigMap's change, or the behaviour itself, not ArgoCD's Synced.
- **A refusal says what to do, for every case, not only the one the code was written for.** The subscription
  refusal named the admin's grant only when it was missing; a labeller who had the grant got
  `(controller.allowPersonal)` and nothing else. It now names both ways: an admin allows subscriptions, or the
  labeller prefers the organization's access (granted first, when it isn't).

## 85. A placeholder is a whole token, not a prefix; an object named by its key needs no duplicate check (2026-12-21)

Step 14a gave `github-app` secrets a placeholder per organization, `ANGBAND_PH_<NAME>__<OWNER>`. angband-authz found
placeholders with `strings.Contains`, longest first. That was enough while no placeholder was another's prefix, but an
owner placeholder the grant doesn't have (`ANGBAND_PH_GITHUB_APP_RW__ORG_C`) contains the plain one: it would have been
swapped for the plain secret's token, with `__ORG_C` left after it, and sent to GitHub: a broken credential and a
puzzling `401`, instead of a clear deny that names the owner.

- **Read each placeholder as a whole token** (the regexp's longest match), and refuse one that is a known
  placeholder plus `__…` when that owner isn't the caller's (`owner_not_in_scope`). Swapping a prefix out of a longer
  token is never right; it only looked right because no secret's name began with another's.
- **A new variant of an old name is a new way for the old matching to go wrong.** The unit test for an owner outside
  the scope is the one that would have caught it; write it before trusting the matcher.
- **When an object's name is its key, the API server keeps it unique.** A `GitHubInstallation` is named after its
  owner, lower-cased (a CEL rule), and its owner can't change: two objects can't claim one organization, so the only
  duplicate left to check is against the catalog.

## 86. When two writers must agree on a spelling, one decides and the other copies (2026-12-21)

Step 14b made Angband name a repository `owner/repo` in a grant when an installation names its owner. Three writers
do it: angband-api (the users' grants), angband-users (the controller's grant and the watched list), and the
controller (its runs' grants). The runs' admission policy compares each run's repository, **as a string**, with
angband-users' list.

- **The controller doesn't decide the form; it copies the list's entry** for the repository, spelling included. Had it
  read the catalog and the `GitHubInstallation` objects too, any moment when the two read different states (a
  catalog just changed, an object just made) would refuse runs. And the case of `Org-A/x` versus `org-a/x` would be
  a second way to disagree.
- **When the short form is ambiguous, unknown means "refuse", not "short".** Once the catalog names its owner, a
  short name means that organization's repository. Writing `x` for `org-c/x`, an organization nobody installed,
  would reach `org-a/x`. A full name nobody accepts is refused instead (`UnknownInstallation`, or "Angband isn't
  installed on org-c" before anything is written).
- **A grant from before is rewritten at its next write, not migrated.** `extend` turns a short name into the full
  one. Every grant that is never extended expires. Nothing has to walk the cluster.

## 87. A fixture keyed by a short name can't test what a full name is for (2026-12-21)

Step 14c's test needed Bob to write `angband-e2e/angband-spike` and have no access to `org-b/angband-spike`. The fake
GitHub kept people's roles and admin rights by short name: one `angband-spike` key covered both repositories, so the
fixture could not express the case the step exists for.

- **Key a test fixture by what production keys by**: here `owner/repo`. Keep a short name as an alias, for the first
  account only, so the older tests still read as they did.
- **A failure the code must contain needs a switch in the fixture.** "An installation stops working" was a door on
  the fake (suspend, resume) that refuses that account's old and new tokens. Deleting the installation, the only
  way before, tests acceptance, not containment.
- **Where several things share one grant, one bad member stops them all.** angband-users leaves a repository whose
  installation isn't accepted out of the controller's grant, so the grant stays accepted for the other
  organizations' repositories.

## 88. A setting one environment needs goes in its private file; a hand-written object gets a script (2026-12-21)

Step 14d is a second organization by hand. It needs two settings: the catalog's `owner`, and an object for the new
organization. The plan put the `owner` in `deploy/catalog/grants.yaml`, but the kind environments render that file
too, against other Apps. And the object is an App's IDs, which stay out of git.

- **Put a value that's one environment's in that environment's private file,** next to the other IDs it belongs
  with: `GH_APP_OWNER` in `github-app.env`. A shared template stays the same for every environment, and applying it
  changes nothing until the private file says so.
- **When a hand step writes an object, give it a script that prints the object:**
  `scripts/render-installation.sh <env> <owner> | kubectl apply -f -`. The script checks what the API server would
  refuse (the login, the number), it derives the name and the key the same way every time, and a test can run it.
  A YAML snippet in a page gets copied with its typos.
- **Check that what a test's script reads cannot come from the machine running it:** both scripts take
  `ANGBAND_CATALOG_DIR`, so the test never reads the real `~/.config`.

## 89. Test isolation on a private repository: GitHub answers a public one for any token (2026-12-21)

On OrbStack, the agent on the second organization's repository read the first organization's `angband-spike` with
`200`, which looked like a leak. That repository is public: GitHub answers reads of public data for any token, even
one from another installation, or none at all. The e2e fake GitHub answers `404` for anything outside the token, so
it never showed this.

- **Check isolation against something only the token's installation can reach:** a private repository, or the
  token's own list (`gh api /installation/repositories`). A `200` on a public repository proves nothing.
- **A refusal from angband-authz isn't JSON.** With an expired grant, `gh` printed `invalid character 'a' looking for
  beginning of value`: angband-authz's plain-text refusal, not GitHub's answer. Its log (`"deny"`, `reason`) says
  which.

## 90. An OpenBao policy can't say "only new keys under this prefix" (2026-12-21)

Step 14e wanted angband-api to create `github-app-<env>_*` Transit keys and nothing else. Transit's
`keys/<name>/import` refuses a name that exists ("the import path cannot be used with an existing key"), so `import`
alone is create-only; `import_version` is the swap to keep out. No policy says both:

- **`*` only works at the end of a path, and `+` stands for one whole segment:** `transit/keys/github-app-e2e_*/import`
  isn't a glob, it's a literal; `transit/keys/github-app-e2e_*` matches `…_org-c/import` and `…_org-c/import_version` alike.
- **Among matching rules, the one whose first wildcard comes later wins,** not a deny: a deny on
  `transit/keys/+/import_version` loses to an allow on `transit/keys/github-app-e2e_*`.

So the API gets `transit/keys/+/import` (any new key) and `transit/wrapping_key`. What makes that safe is elsewhere: a
key signs nothing until a `GitHubInstallation` names it, and the admission policy holds the API to
`github-app-<env>_<name>` there.

- **Read the policy-matching rules before designing a prefix rule:** priority goes by where the first wildcard is, then
  by length; it's not "most specific deny wins".
- **Look for a path that refuses by itself,** as `import` on an existing key does, and let the policy name that path.
- **Test it as the role, in the store:** T148 logs in as the API's role in `openbao-0` and tries `import_version`,
  `sign`, `read`, `delete` and an import over an existing key.

## 91. A dotted key in a values file is one key, and Helm ignores it silently (2026-12-21)

`organizations.enabled: true` under `api:` in OrbStack's values looked like `--set api.organizations.enabled=true`.
In YAML it's one key named `organizations.enabled`, which no template reads: ArgoCD synced it, the chart rendered as
before, and the first sign was angband-api's `403` ("only an Angband admin manages organizations"), since the
admins had no right on `GitHubInstallations` without it.

- **Refuse what the chart can't mean:** `templates/checks.yaml` fails on a dotted key in the values' first two levels
  (the chart's own have none), naming the nesting to write.
- **A feature that is off should say so, before saying who you aren't:** angband-api now answers `501` with the value
  to set, for every organizations call, before its admin check.
- **Check a values change by its effect, not its sync:** `helm template … | grep` for what it should add (here the
  `angband-api-installations` policy) before merging.

## 92. A handler that ends the server's wait must have written its answer first: Shutdown, not Close (2026-12-21)

`angband organizations add` serves a page on `127.0.0.1` and waits for GitHub's redirect to `/installed`; that
handler signals the wait, and the command then returned and called `srv.Close()`. Close cuts open connections,
including the one still carrying the "Installed" page. In CI, Go's client saw its kept-alive connection die and
retried the GET on a new one: `connection refused` (`TestOrganizations`, once, on Linux under `-race`; 60 local runs
passed).

- **Stop a server whose handlers end its own wait with `Shutdown`** (bounded by a timeout): it lets the handler's
  response reach the browser before the listener goes.
- **A retried idempotent request hides the first failure:** `connection refused` on a server that answered a moment
  ago means the server was closed under a request, not that it never listened.

## 93. An interactive harness may run its own setup, and call home, whatever its credential (2026-12-22)

On OrbStack, `claude` started interactively in an agent ended with `Failed to connect to platform.claude.com`. The
subscription was fine: its calls to `api.anthropic.com` were allowed with `CLAUDE_OAUTH`. With a fresh HOME,
`claude` runs its first-run setup even when `CLAUDE_CODE_OAUTH_TOKEN` is set, and that setup's login step goes to
`platform.claude.com`, a host no agent may reach. Nothing in angband-authz's log showed it: the lockdown refuses an
unknown host before angband-authz is asked. The tests only ran `claude -p`, which skips the setup.

- **Test a harness the way people start it,** interactively too, not only its batch mode.
- **A failure with no deny in angband-authz's log is a host outside every grant:** look for the name in the error,
  not in the grant.
- **A harness's state goes where its settings go: the image.** The agent image's `claude` is a wrapper that marks
  the setup done in `~/.claude.json`, keeping the rest (`TestClaudeWrapper`); the pod spec stays harness-free.

## 94. A form to another site, from pages whose policy says `form-action 'none'`: a page of its own (2026-12-22)

GitHub's App manifest flow starts with a form the browser posts to GitHub, with the manifest in it; a script can't
do it for the page (a cross-site `fetch` gets no page to show, and GitHub wants the person on its own). The web UI's
pages all say `form-action 'none'`, and they should: no form of theirs goes anywhere. Loosening that for every page,
to `https://github.com`, would let any injected markup post to GitHub.

- **The one page that must post elsewhere is served apart,** with its own policy: `onboard/<org>` answers the form
  and nothing else (`default-src 'none'`, no script, `form-action` GitHub's origin only, taken from the address
  angband-api gives). The terminal was the precedent.
- **Where the other site sends the browser back, a `SameSite=Strict` cookie isn't sent:** the redirect is a
  navigation from GitHub. So the page it lands on is a page of the app, and its own calls, from Angband's origin,
  carry the session. The code GitHub adds is one-time, and the page takes it out of the address at once.

## 95. A link to a page the server serves apart must say so to the app's router (2026-12-22)

On OrbStack, *Continue on GitHub* on the Organizations page showed the app's "Page not found": frontroute's
`LinkHandler` takes every same-origin link without a `rel` (or with `rel="replace"`) as one of the app's routes,
and the router has no `onboard/<org>`, a page the server serves with its own policy (learning 94). Reloading
worked: the server was right, the browser never asked it. The server's tests and e2e play the browser's requests,
not its scripts, so none saw it.

- **A link to a server's document carries a `rel`** (`noopener`, as the terminal's has): the router leaves it to the
  browser. Any link to a path outside `Pages.all`/`Pages.lists` needs one.
- **A test that asks the server for a page doesn't show how the page gets there:** the way in is the client's.

## 96. A check that gates access mustn't take it away when it can't ask (2026-12-22)

Step 16a checked each `AnthropicOrganization` every 10 minutes and wrote `Unreachable` when Anthropic couldn't be
asked: harmless while nothing read the result. Step 16b makes an accepted organization the source of its linked
GitHub organizations' tokens, so one failed re-check would have refused every grant there until the next one
succeeded, ten minutes later: an outage of the check, turned into an outage of the agents, which mint their own
tokens and would have been refused anyway if Anthropic were really down.

- **An answer saying no changes the state; no answer leaves it.** `Refused` (Anthropic said no) takes the object
  away; `Unreachable` on an object already accepted at this generation keeps it, with a warning in the log
  (`TestAnthropicOrgUnreachableKeepsAccepted`). A changed spec has no previous answer: it's checked anew.
- **When a result starts being read, re-read how it's written.** A status that was informative becomes a gate the
  day something decides with it.

## 97. A runbook is checked like code: the command it names must exist and cover the case (2026-12-22)

Step 16d wrote the key rotation runbook (decision 9 of `plans/anthropic-organizations.md`). Guide 9 and page 4 already
said `scripts/wif-rotate-jwks.sh`, but the script only ever lived in the frozen `spike/` (the cheatsheet said so), and
it knew one issuer: the catalog's. With several Anthropic organizations, it would have fixed one of them during an
outage and left the others refused.

- **Run every command a runbook names, at least its dry run,** when writing it: a path that doesn't exist is found
  then, not during the incident. `scripts/wif-rotate-jwks.sh` with no argument lists what to do and changes nothing.
- **When one thing becomes many, the runbook lists them from the cluster** (`kubectl get anthropicorganizations`),
  not from memory, and says which ones it can't do (no local IDs: their admin does it).

## 98. A fallback that was harmless with one of a kind turns into a leak with many (2026-12-22)

Step 16b kept a fallback for the one-organization catalog: an owner with no installation spends the catalog's Anthropic
organization when the catalog names no owner. Planning step 17, the catalog was to stop naming its owner; with the
fallback still there, an organization nobody linked would have spent the catalog's organization, the opposite of
"0 means no federation".

- **A fallback is tied to what makes it safe.** 17a keeps it only while the catalog has an Anthropic organization of its
  own (IDs on its `anthropic-wif` secret); without, there is nothing to fall back to, by construction, not by a second
  setting (`TestCatalogFreeFederated`, T157).
- **Before removing a special case, list what still reads it.** The catalog's settings were also the endpoint of every
  organization's check and the source of grants naming no repository: each needed its own answer (defaults,
  `NoRepository`) before the IDs could go.

## 99. Move the test environment to the new shape before the real one: it finds what unit tests can't (2026-12-23)

Step 17c rendered the e2e catalog with no installation or IDs of its own, and `angband-e2e` as a `GitHubInstallation`,
before part AA does the same on OrbStack. Three things came out that no unit test had seen:

- **A check run at start needs its own retry.** angband-authz checked the new object before the egress was up, got
  `Unreachable`, and waited for the 10-minute round: CI's setup timed out, while two local runs, faster to start,
  passed. The catalog's inline installation had never been checked, so the case didn't exist before. An `Unreachable`
  object is now asked again within 20 seconds; on OrbStack it would have been `AngbandSpikeOrg` without GitHub after a
  restart.
- **Tests that bypass a writer bypass its rules.** The e2e tests start runs straight through `agent.Client`, without
  the controller that names the repository in full: their grants were short, and refused. In production only the
  controller starts runs. The fix was in the tests, but it showed which writer owns which rule.
- **A message written for one shape lies in the next.** With a refused token endpoint, the Anthropic organizations'
  check said "no anthropic-wif secret in the catalog": true when the catalog's IDs were the organization, wrong once
  the secret is only the endpoint. It now names the secret and why.

**How to apply:** when a step changes the shape of an environment, change the test environment's shape in the same
step, and run it on CI before the real one; a green local run doesn't prove timing.

## 100. A router that doesn't backtrack: a literal segment beside a parameter hides the parameter's routes (2026-12-23)

Step 17e added `DELETE /api/organizations/anthropic/{name}` to the web app, beside `DELETE /api/organizations/{owner}`.
At once `GET` and `POST /api/organizations/anthropic` answered 404 and 405, with the static pages' headers: Tapir
had put them in the `{owner}` group, and zio-http's routing tree, given a literal `anthropic` at that position, went
down the literal branch, found no two-segment route there, and fell through to the static catch-all. It never came
back to `{owner}`.

- **Give each kind of object a path of its own,** never a literal where another route has a parameter: Anthropic
  organizations are `/api/anthropic-organizations`, as angband-api's.
- **A 404 or 405 carrying the wrong route's headers names the router, not the handler.** The API's answers say
  `no-store`; this one didn't, so it came from another group. A probe of the existing `GET` showed the new route had
  broken an old one.

## 101. "Git has it" is said of an object, and true of a field (2026-12-24)

The backup of Angband's objects was to skip whatever the chart renders, since git has it. The first look at real objects
showed a `User` from the values with a `federated` grant an admin gave later. ArgoCD leaves such a field alone on purpose,
so nothing showed that git didn't have it, and a rebuilt cluster would have lost it silently.

- **Ask who writes each field, not who made the object.** One object can have two owners, and the backup follows the fields.
- **Look at the real objects before writing what copies them.** The plan was reviewed, and wrong on this point.
- **A restore that checks everything first can be tried without fear:** the server's dry run applies the schemas and the
  policies, so a refusal comes before the first write.

## 102. "Identical, so redundant" is also what a half-done move looks like (2026-12-24)

The web UI's rows were to go once they said what is live already, and *Down* was to save the live settings as a row, then
delete the object. Each is right alone. Together, a page that reads its list by itself between *Down*'s two writes sees a
row identical to the live object, drops it as redundant, and then the object goes: the settings are lost, with no error.

- **A cleanup that runs on a read runs at any moment,** in the middle of every other operation. List those before writing it.
- **Conditional deletes need the writer's help:** deleting a row only as it was read isn't enough, since the row hadn't changed.
  *Down* writes it again after the object went, with a new time, so a decision taken before no longer applies.
- **The order of two reads is part of the protocol:** the row first, then the live object. The other way round, *Down* fits
  whole between them.
- **Check that such a test can fail:** with the second write taken out, exactly the tests about it failed.

## 103. GitHub lists what the token may see, and doesn't say what it left out (2026-12-26)

The plan to offer a user their own repositories relied on `GET /repos/{owner}/{repo}/collaborators`: one call for everyone.
Its documentation puts it under *Metadata: read*, which our Apps have. On a real organization, it answered `200` with an empty
list for five repositories of six, though GitHub, asked about one account alone (`…/collaborators/{user}/permission`), said
`admin` on all six. Built on it, the page would have hidden repositories from the people who own them, with no error.

- **A `200` with a list isn't a whole list.** Ask first about someone known to be on it.
- **A check that starts from the answer can't find what the answer lacks.** Our first script compared each listed account
  with the single call, found no difference, and ended with "0 differ". What gave it away was that an organization
  always has an owner. The second went the other way round, from known accounts to the lists.
- **Say beforehand what would prove the plan wrong,** not only what would confirm it: "nothing refused, nothing different"
  was met by lists that were empty.
- **Ask who should decide before working out how to compute it.** An admin saying which organizations a user works in, and one
  check on the repository chosen, replaced a cache, a limit and a time to wait (plans/granted-organizations.md).

## 104. "Someone changed it" is most often our own controller (2026-12-26)

Granting an organization, then its Claude access, failed on every try in CI: "e2e-bob changed meanwhile: look again". No one
else had changed Bob. The second grant was written over the version it had read (`resourceVersion`), and `angband-users`,
woken by the first grant, wrote the User's status in between. A status write gives an object a new version, as any other.

- **On a conflict, read again and decide again** (`retry.RetryOnConflict`, the decision inside it). Only a change that
  matters to the decision then refuses it, and the other writer's is still kept.
- **A test against an API server alone has no other writer.** Ours passed on a real one, without the controller. The test
  now makes the status write itself, between the read and the write.

## 105. sbt 2 keeps results, and finds its own folders (2026-12-27)

The web UI's build went from sbt 1.13 to 2.1. The plugins were the visible part; what could have gone wrong without an error was elsewhere.

- **`test` skips what passed before.** `make web` runs `testFull`, or CI could be green on tests it didn't run. Compare the names of the tests
  that ran before and after, not only the result: 237 both times.
- **A task's result is cached.** One that writes a file of its own (`server/writeLockfile`) needs `Def.uncached`. Changing `api/openapi.yaml` still
  makes the contract tests fail: tried, with a first try that changed nothing in the file and so proved nothing.
- **A task that reads the environment is cached too, across folders and restarts.** `reStart / envVars` kept `FAKE_API_PORT=18888` from a test, and
  the development server then called that port with nothing set: "Angband doesn't answer". It needs `Def.uncached`. Missed at first: the server
  had been seen starting and restarting, but nobody had logged in.
- **A setting alone in `build.sbt` now goes to every module,** no longer to the root only: `name` gave them all one folder, and
  `Test / fork := false` would have changed how the server's tests run. Both are the root's now.
- **Commands go to a server in the background, which keeps the environment it started with:** `MOD=ESModule` could have built the pages in
  development mode. `web/.sbtopts` has `--server`: one of its own for each command, as before.
- **Its folders have the Scala version in their names** (`target/out/jvm/scala-3.10.1/server`). What the Makefile reads has a place of its own,
  `web/target/stage` and `web/target/gradle.lockfile`.

## 106. A second harness, seen from outside first (2026-12-28)

What `agy` does was found in small runs, before any product code ([antigravity-harness.md](../plans/antigravity-harness.md), 18a).

- **Record first, then use the gateway.** On a network with no way out, where every name leads to a TLS server of ours, a made-up key shows
  the header, the hosts and the first-run files. The gateway's deny log gives hosts only.
- **Our swap took a second provider with catalog data alone:** a host, a header, a placeholder.
- **A blocked host can cost time instead of an error.** Telemetry packets dropped by the NetworkPolicy made each run end 5 s late; the same host at
  `127.0.0.1` is refused at once.
- **"API key not valid" proves the way out, not the swap:** Google says the same of the raw placeholder. The swap is in angband-authz's log.
- **A valid key isn't a usable one:** the free tier's limit for the default model is 0.

## 107. One image per harness, in their own repository (2026-12-28)

The agents' images moved to angband-harnesses ([agent-images.md](../plans/agent-images.md), steps 3 to 5).

- **The harness goes last, on a named context:** a recipe says `FROM base`, and `docker-bake.hcl` says which base. `claude` has one recipe with or
  without Orca, and a new version changes 1 layer of 6, or of 14.
- **Two jobs that create the same GHCR package at once: one is refused.** On the first push of `angband-agent-orca-base`, amd64 and arm64 came 41 ms
  apart, and amd64 got `denied`. Run again, it passed: the package existed.
- **The tests' tools had leaked into the agents' image:** `nc`, `dig` and `openssl` were there for the tests alone. They are a layer of the
  tests' image now, on whichever image is tested.
- **An OrbStack restart seals both stores,** its own and kind's. The sign: `Vault is sealed`, or `openbao-0` at `0/1`.

## 108. A profile names its harness (2026-12-28)

An agent got one credential of every provider, which is right only while there is one ([profile-harness.md](../plans/profile-harness.md)).

- **The readers go out before the writer.** ArgoCD applies the chart at the merge, and new images only with their digests: a new
  configuration format is read by every program (the user's CLI too) one pull request before the chart writes it.
- **A second provider, made up, found what one never could:** `setup.sh` waited for one personal value per user, and the start form
  sent a choice for every provider.
- **angband-authz logs its personal values one line per key.** The last line alone isn't the total.

## 109. A second harness's image (2026-12-28)

`agy`, in [angband-harnesses](https://github.com/cheleb/angband-harnesses/pull/11) ([agent-images.md](../plans/agent-images.md), step 7).

- **A first-run screen isn't always one to skip.** `claude`'s calls a host agents can't reach; `agy`'s works offline, and holds
  Google's terms and a consent to data collection. The image leaves it to the person.
- **`agy` replaces a model name it doesn't know with its default,** which a free key can't use. The image's smoke test looks its
  model up in `agy models`, which answers with no network.
- **A new field in the agents' configuration costs a format version,** and an update of every CLI: it's read strictly. One
  telemetry host wasn't worth it, so it's in the code.

## 110. The second harness, for real (2026-12-29)

Step 18c ([antigravity-harness.md](../plans/antigravity-harness.md)): `agy` on each person's own Gemini key.

- **It took values only, no program:** a provider, a catalog secret with its own header, a credential, a harness. Step 6 had paid for it.
- **A made-up test double is best replaced once the real thing exists:** the e2e cluster's `other` is now `antigravity`, on a fake Gemini
  that refuses anything but the real key in `X-Goog-Api-Key`. It tests the configuration an operator writes.
- **CI can't have an image with a harness,** so the real `agy` was run by hand in the e2e cluster, against the same fake.

## 111. An organization's Gemini, without a key (2026-12-29)

Step 18d1 ([antigravity-harness.md](../plans/antigravity-harness.md)): a Google Cloud project, checked by one token exchange.

- **Google needs no service account in between:** Vertex AI takes the federated identity itself, with two roles on the project.
- **Without Gemini's own key, the bill is the project's:** Google's trial credit no longer covers Gemini, and a budget only alerts.
- **A host only our own service calls isn't a provider.** Providers are what agents may reach: a token endpoint listed there would have got a
  decrypting listener and a place in every profile's choices. It has its own list now, `tokenHosts`.
- **The new link had to be closed to admins explicitly:** the policy that lets them change one field compares the others by name, so a new field
  passes unless it's added there.

## 112. A token request answered at the gateway (2026-12-29)

Step 18d2: agents get an organization's Google tokens through its link.

- **ext_authz can answer, not only refuse:** a "denied" response with the status 200 and a body goes to the client as it is, and nothing is
  forwarded. So `agy` gets a token from "Google" with no program in its image, and the token is the placeholder.
- **A host that's only answered needs no way out:** the gateway's route there is a 403, so a mistake in angband-authz can't send anything to Google.
- **One grant for two providers is safe if the other half is per provider:** the admin's grant says who, the link says what. angband-authz checks
  both, so linking is the act that opens a project.

## 113. An agent on the organization's Gemini (2026-12-29)

Step 18d3: `gemini=federated`, for agents and runs.

- **A test value should differ wherever it may come from.** The credentials file and `GOOGLE_CLOUD_PROJECT` had the same project in the first tests, which hid that
  `agy` only reads the file. The wrapper writes it now.
- **"It works" isn't enough: time it, in a real pod.** The stand-in for Google answered 403 at once on hosts an agent can't reach. In a pod nothing answers, and `agy`
  waited a minute before each start. Refused in the pod itself, the same run took under a second.
- **A rule written for one provider hides in the words "the organization's access".** Granting it needed an Anthropic link, so an organization with only a Google
  Cloud project could not have been used by anyone.
- **In zsh, `"$i:e2e"` isn't `$i` then `:e2e`:** `:e` is a modifier. Images built that way got another name, and the tests ran the old ones. `${i}`.

## 114. A sign-in we could build, and won't (2026-12-30)

Step 18f, a personal Google sign-in for `agy`, dropped ([why](../plans/antigravity-harness.md#why-18f-is-dropped-2026-12-30)).

- **Read the terms again when the technical obstacle goes.** 18d2 made the sign-in look feasible; by then Google's terms had a clause on its OAuth
  tokens in other services. The same reading settled in our favour what had been an open question: starting `agy -p` from another program.

## 115. An admin UI by task, not by object (2026-12-30)

[The plan](../plans/admin-ui.md): a page per organization and an overview, in place of a tab per kind of object.

- **A path that leaves the site needs trying in the dev setup too.** Onboarding through GitHub had never worked there: Vite didn't proxy `/onboard`, and
  the page's `form-action` policy blocked the stand-in's redirect. No test had said so. The stand-in now shows a page with a button, as GitHub does.
- **What needs an admin is logic, not display.** Worked out in shared code, it has unit tests, and the page only draws it.

## 116. An agent knows its harness (2026-12-30)

[The plan](../plans/agent-harness.md): the profile says which harness is wanted, the image says which it has, the agent keeps the answer.

- **A fact used once and dropped gets guessed again later.** The start knew the harness, for the image and the credentials; the web UI, not told, offered
  *Open claude* on every agent.
- **Let the image say how to start its program, in a file.** Kubernetes shows a pod nothing of its image's labels. With a link per harness, the name `agy`
  is written nowhere in Angband.
- **Read a new version before anything writes it.** The CLI, the API and the controller took both versions of the contract a step before an image had the new one.
- **A browser can't read why a WebSocket was refused,** and neither can Java's client. The web UI's server looks at the record first, to have a reason to give.

## 117. A page one has left can still hold its connections (2026-12-30)

After three agents' pages opened by address, the fourth page never loaded.

- **Chrome keeps a page whole for the Back button, its live streams open too.** Over HTTP/1.1 a browser has six connections to a host, and an agent's page has two
  streams. They now close when the page is left (`pagehide`), and open again if it comes back (`pageshow`).
- **Production hid it:** the gateway speaks HTTP/2, where streams share one connection. Only the development setup hung.
- **It turned up in a browser script that opened several pages in a row,** not in a test of any one of them.

## 118. An image is asked what it has before anyone trusts it (2026-12-30)

[The plan](../plans/agent-image-list.md), step A: a list of images, each inspected for its harnesses.

- **A pod can answer without anyone reading its logs.** What a container writes in its termination message is in the pod's status: 4 KiB, enough for a list of
  names, and no right to logs or `exec` is needed.
- **The digest comes from the pod too** (`imageID`), so nothing of ours talks to a registry, and local images work like the others.
- **Compare registries by whole path parts,** on the full name. A plain prefix lets `ghcr.io/acme-evil` through for `ghcr.io/acme`; a short name hides that it is
  Docker Hub's.
- **The same rule in Go, in the chart and in an admission policy needs a test that compares them:** each shape of name goes through both the chart and the code.

## 119. A new rule must reach its readers before it's written (2026-12-31)

[The plan](../plans/agent-image-list.md), step B: agents run listed images only, where the cluster says so.

- **Write a new format only where the new setting is on.** The agents' defaults go to format 7 with `enforce`, and stay on 6 without: older services and CLIs go on
  until an operator chooses.
- **Refuse where someone reads it.** A run refused at its start would have been tried again for ever by the controller. The check is also where it
  prepares the run, so the reason lands on the issue. An image still being inspected is the one case worth trying again.
- **A profile saved with `kubectl` could stop everyone's agents:** one that held a provider's credential was refused at each reading of *all* the profiles. What the
  reader refuses, the admission policy must refuse first.

## 120. A pull request shows what it changes in the architecture (2026-12-31)

- **A check says the model is right, not what changed.** §36's job failed on a stale anchor, but a reviewer still had to read `wiremap/evidence.txt` to see a new service or call. [Wiremap's action](https://ghostdogpr.github.io/wiremap/guide/ci.html) (`.github/workflows/wiremap.yml`) runs the same check on a pull request, and keeps one comment with the nodes and edges added and removed. No comment when the architecture doesn't change.
- **One check, not two.** The action runs on pull requests only, so `ci.yml`'s own `wiremap` job (§36) could have stayed for `master`. It's gone: the action checks a pull request merged with `master`, so the next one finds what two merged ones broke together, and a second version and checksum to bump isn't worth finding it sooner.
- **Neither sees what the model leaves out.** A new call that nobody added to `wiremap/` passes and isn't in the comment. CLAUDE.md's rule and the reviewer still cover that.

## 121. Rebuilding a branch forgets what it held (2027-01-01)

- **A pull request rebuilt from `master` loses what only it knew.** The digest PR's branch was rebuilt from `master` by each run, with the images that run had built. With authz's digest waiting there, a change to the web UI alone dropped it, and nothing would have proposed it again before authz's next change. Found by reading the script, before it happened. The script now keeps the waiting digests, unless `master` has changed them since.
- **A job that edits a branch starts from that branch's latest, not from its own commit.** The digests job checked out the commit that had started it. A digest PR merged while it built had changed the same lines, and the next PR conflicted.

## 122. An admin accepts, the owner finishes (2027-01-01)

[The plan](../plans/organization-requests.md), step B: an organization's owner onboards it, who has no right on Angband's objects.

- **The approval is the object itself, without its App yet.** No second kind, no link to send, sign or store: an admin writes it with their own rights, and withdrawing it is deleting it.
- **A service that writes with its own identity needs a policy of its own.** angband-api did everything here as its caller. Completing an approval is the first write it makes as itself, so RBAC gives it `patch` alone, and an admission policy only the fields still empty. Neither knows who is calling, nor the hour: the API checks those, and says so in the code.
- **Try the policy on a real API server, as that identity, with its rights set aside.** In `envtest` it takes seconds: load the rendered policy, impersonate the service account in `system:masters`, and try each write that must fail. A refusal has to be read, too: two of ours first failed because YAML reads `y` as `true`, not because of the policy.
- **The e2e cluster's store is sealed after a restart.** `setup.sh` unseals it, but External Secrets, which has been failing since, waits minutes before it tries again, longer than the script waits. Annotating its stores and secrets (`force-sync`) makes it try at once.

## 123. A page for who GitHub sends back (2027-01-01)

[The plan](../plans/organization-requests.md), step C: the web UI's pages for asking, accepting and finishing.

- **A `SameSite=Strict` session isn't there when another site sends the browser back.** So a consent started while signed in keeps *who* started it on the server, beside its `state`,
  under the login's short-lived `Lax` cookie. The answer is for that person, whoever is signed in by then.
- **"One person waits" is the database's to hold.** A partial unique index (`lower(owner)` where not refused) settles two requests at the same instant; a check before
  the insert only makes the message kinder.
- **Two stores, one action: do first what can be done twice.** Accepting writes the approval, then deletes the request. If the second fails, the request still waits, and accepting it again finishes.
- **A proxy rule that is a prefix catches more than it says.** Vite's `/onboard` would have sent `/onboardings` to the server. A rule for one path says where that path ends.
- **A headless tab is hidden,** and pages that poll only when looked at never load there. And check what you start: the first try ran a stand-in built days before, from a folder sbt
  no longer writes to.
- **Expect *not verified*.** The first real request, from a real owner, came back so: GitHub doesn't tell a third-party app about an organization that restricts them. Refusing what
  GitHub can't say would have stopped it; an admin who knows the person decided in 41 seconds.

## 124. A pod is heard before it's known (2027-01-01)

- **Two ways to the same service race.** A new pod's first request reached angband-authz 17 µs before the event saying whose IP it was: `unknown caller`, one CI run in many, and a clone that failed.
  Fail closed stays; it now waits a second for the event first.
- **Waiting on an IP is waiting for whoever has it next.** A request from a terminating pod would have been answered as the pod that took its IP. Such an IP doesn't wait.
- **Whatever waits for strangers needs a limit,** or anyone can fill it.
- **`testing/synctest` makes a race a plain test:** the event comes 20 ms after the request, every time, on a clock that costs nothing.

## 125. Deleting what you may create (2027-01-01)

An admin removes an organization on the web UI, and its App's key with it.

- **A rule on a prefix, or a rule on an operation: OpenBao gives one** (§90). For import alone, `transit/keys/+/import` left out new versions. With deletion, `+` would have reached
  the environment's first key and other environments', so the rule is now `transit/keys/github-app-<env>_*`. New versions come with it, which adds nothing for who may already delete and import.
- **`allowed_parameters` narrows what a path can't.** An imported key must be told `deletion_allowed` before it goes, on a path that could make it exportable too: `exportable = [false]` refuses that.
- **Delete last, and only what nothing names.** The object goes first. A key left behind by a failure can still be deleted; an object whose key is gone can't work.
- **Try a policy on a throwaway store** (`bao server -dev` in a container, a token with that policy): a minute, before any code.
