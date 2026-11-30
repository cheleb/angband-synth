# Secret-injection spike: execution plan

Design: [`specs/secret-injection.md`](../../specs/secret-injection.md). Setup: [`README.md`](README.md) (done: `scripts/check-prereqs.sh` passes; only the token is still TODO).

Each phase lists **files**, **steps**, **tests** and an **exit gate**. A phase starts only once the previous gate has passed and been reviewed. The tests run with `./tests.sh <phase>` and print PASS/FAIL for each test ID.

## Ground rules

- **Who does what:**
  - **The user** changes the Istio install (`istioctl`, mesh config) and handles the GitHub token.
  - **Claude** writes the files, applies manifests **only** in `angband-spike` and `angband-spike-egress`, and builds local images.
- **Standard and stable Istio only:** no `EnvoyFilter`, no `WasmPlugin`, no Lua. Any deviation is a stop-and-decide point.
- **The token never passes through a command line, a log or this chat.** Tests that need the real value read `~/.config/angband-spike/github-token` **on the laptop** and compare locally (`grep -F -f`). The value is never sent into the agent pod.
- **Images** are built with OrbStack's Docker, which the cluster shares, so there's no registry and `imagePullPolicy: Never`.

## Phase 1: the gateway decrypts and re-encrypts (no secrets)

**Goal:** a pod in `angband-spike` reaches the real `api.github.com` through `angband-egress`. The pod trusts **only** the angband CA, and the gateway checks the upstream certificate.

**Files**

| File | Content |
|------|---------|
| `ca/make-ca.sh` | `openssl`: an EC P-256 CA "Angband Spike CA" (valid 90 days), plus one leaf certificate with SANs `github.com`, `api.github.com`, `httpbin.org` (T11), `expired.badssl.com` (T2). Keys stay in `ca/` (ignored by git). |
| `scripts/load-ca.sh` | `kubectl create secret tls angband-mitm -n angband-spike-egress` (leaf certificate and key), plus a ConfigMap `angband-ca` in `angband-spike` (CA certificate only). |
| `manifests/10-egress-hosts.yaml` | One `ServiceEntry` per external host (`exportTo: ["."]`, in `angband-spike-egress`). It uses the Istio docs' TLS-origination pattern: port 80 `HTTP` with `targetPort: 443`. |
| `manifests/11-egress-gateway.yaml` | A `Gateway` (selector `istio: angband-egress`): port 443 `HTTPS`, `tls.mode: SIMPLE`, `credentialName: angband-mitm`, hosts = the four above. |
| `manifests/12-egress-routes.yaml` | One `VirtualService` per host, bound to the gateway, routing to `<host>:80`. One `DestinationRule` per host with `portLevelSettings` port 80 `tls.mode: SIMPLE` and `sni: <host>`. |
| `images/agent/Dockerfile` | Alpine with `curl`, `git`, `github-cli`, `bind-tools`, `openssh-client`. Runs as non-root (UID 10001). |
| `manifests/20-agent-pod.tmpl.yaml` + `scripts/render-agent-pod.sh` | Pod `agent-spike-1` (label `angband.io/run: spike-1`). Meets the `restricted` level. `hostAliases` point the four hosts at the gateway's ClusterIP, which is filled in by the render script. The CA is mounted at `/etc/angband/ca.crt`, with `SSL_CERT_FILE`, `CURL_CA_BUNDLE` and `GIT_SSL_CAINFO` pointing at it, so **only the angband CA is trusted**. `HOME=/home/agent` is an emptyDir. |

**Steps:** `ca/make-ca.sh` → `scripts/load-ca.sh` → `kubectl apply` the 10–12 manifests → `docker build` the agent image → render and apply the agent pod.

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T1a | `curl -s -o /dev/null -w '%{http_code}' https://api.github.com/zen` | `200` |
| T1b | `curl -v https://api.github.com/zen`: the issuer the pod sees | `CN=Angband Spike CA` |
| T1c | Gateway access log for that request | The downstream address **is the pod IP** (no source NAT). Phase 4's identity depends on this, so it's checked early. |
| T1d | `git ls-remote https://github.com/git/git HEAD` (a public repo) | Succeeds |
| T2 | `curl https://expired.badssl.com` | The gateway refuses the upstream (503, upstream TLS error in the log). That proves the upstream certificate is checked. |

**Decision points**
- If T2 passes the request through instead of refusing it, add `tls.caCertificates` (system bundle) to the DestinationRules and test again.
- If T1c shows a NAT'd address, stop: identity by pod IP doesn't work here and the design needs revisiting.
- If the ServiceEntry pattern on port 80 misbehaves, try the 443 variant from the Istio docs. Either way, no `EnvoyFilter`.

**Gate:** T1a–d and T2 pass.

**✅ Result (2026-11-29): gate passed, 5/5** (`./tests.sh phase1`)
- T1a–d: `api.github.com` and `git ls-remote` work through the gateway; the pod trusts only `CN=Angband Spike CA`.
- T1c: **the gateway sees the real pod IP** (`192.168.194.25`) as the downstream address, so there is no source NAT and phase 4's identity scheme is viable.
- T2: the expired upstream certificate is rejected (`CERTIFICATE_VERIFY_FAILED … certificate_has_expired`). Istio 1.32 checks upstream certificates against the system roots **by default**. `istioctl analyze` still warns `IST0129` (no `caCertificates`), but that's only a warning, and T2 shows verification happens anyway.
- Observed: clients speak **HTTP/2** to the gateway, and the gateway pod listens on **8443** (`192.168.194.21:8443`), which confirms phase 2's NetworkPolicy port.
- Fix made to the test: after Envoy retries, the TLS reason is no longer in the response body, so T2 checks the gateway log.

## Phase 2: lockdown

**Goal:** the agent pod can reach **only** the gateway's TLS port and DNS.

**Files**
- `manifests/30-agent-netpol.yaml`, a NetworkPolicy on `angband-spike`:
  - deny all egress by default;
  - allow the gateway pods (`namespaceSelector` `angband-spike-egress` + `podSelector istio=angband-egress`) on the **target port (`8443`)**, because policies are checked after the ClusterIP is translated to the pod;
  - allow kube-dns on UDP and TCP port 53.

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T1a | Rerun | Still `200` |
| T3a | `curl https://example.com` | Fails to connect (exit 7 or a timeout; DNS works but the real IP is blocked) |
| T3b | `curl --resolve example.com:443:<gw-ip> https://example.com` | TLS fails (exit 35): the gateway has no listener for that SNI |
| T4a | `curl -k https://140.82.112.3` (a GitHub IP) | Blocked (exit 7 or 28) |
| T4b | `ssh -o ConnectTimeout=5 -T git@github.com` | Blocked |
| T4c | `nslookup example.com 8.8.8.8` | Blocked (only kube-dns is allowed) |
| T4d | `curl http://<gw-ip>:80` (the gateway's plain HTTP port) | Blocked (only 8443 is allowed) |

**Gate:** all pass, and T1a still passes.

**✅ Result (2026-11-29): gate passed** (`./tests.sh phase1 phase2`, 13/13)
- With `manifests/30-agent-netpol.yaml` (deny all ingress and egress, then allow egress to the gateway pods on 8443 and kube-dns on 53): every T3/T4 check is blocked at the network level, and T1a still returns 200.
- **The tests were checked against a run with no policy:** T3a, T4a, T4b, T4c and T4d all FAIL without it, so they really test the policy. T3b passes either way by design: it tests the gateway (no listener for an unknown SNI), not the policy.
- Fixes made to the tests after a first run without the policy showed false passes:
  - T3a and T4a now use `-k` and accept only curl exit 7 or 28. Exit 60 meant "untrusted certificate", which said nothing about the network.
  - T4b now uses `nc -z`, because an ssh auth failure also exits 255.
  - T4d now targets the gateway's Envoy health port 15021, which has a listener. The gateway's port 80 has none, so it was refused either way.

## Phase 3: ext_authz header substitution (hard-coded grant)

**Prerequisite (user):** README step 5 (`angband-real-secrets` holds `GITHUB_TOKEN`) and the private repo `AngbandSpike/angband-spike`.

**Files**

| File | Content |
|------|---------|
| `angband-authz/` (Go module) | A gRPC server for `envoy.service.auth.v3.Authorization/Check` (`go-control-plane`), listening on `:9000`. |
| ↳ `subst.go` + `subst_test.go` | A pure function: `(headers, host, grant) → allow(header changes) / deny(reason)`. It finds `ANGBAND_PH_[A-Z0-9_]+` in every header value and in **decoded** `Authorization: Basic`. It replaces the value in `Authorization` only and re-encodes Basic. Any other header containing a placeholder → deny. A secret not allowed for the host → deny. Values have whitespace and BOMs trimmed. Table tests are ported from Sandcat's cases. |
| ↳ `main.go` | Reads real values from files (`/var/run/angband/secrets/*`, Secret volume). v0 grant: `GITHUB_TOKEN → [github.com, api.github.com]` for **every** caller. Logs JSON `{source, host, secret, decision}`, never values. |
| ↳ `Dockerfile` | Multi-stage build on a distroless static base, non-root. |
| `manifests/40-authz.yaml` | ServiceAccount, Deployment (mounts `angband-real-secrets` read-only) and Service `angband-authz:9000` (`appProtocol: grpc`) in `angband-spike-egress`. |
| `manifests/41-authz-policy.yaml` | `AuthorizationPolicy` `action: CUSTOM`, `provider.name: angband-authz`, selector `istio: angband-egress`, `rules: [{}]`. |
| Agent pod update | Env `GITHUB_TOKEN=GH_TOKEN=ANGBAND_PH_GITHUB_TOKEN`. A git credential helper through `GIT_CONFIG_COUNT`/`KEY`/`VALUE` (`username=x-access-token`, `password=$GITHUB_TOKEN`), so no files are needed. |

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T0 | `go test ./...` in `angband-authz` | Pass |
| T5 | `curl -H "Authorization: Bearer $GITHUB_TOKEN" https://api.github.com/repos/AngbandSpike/angband-spike` | `200` (private repo) |
| T5b | The same request **without** a header | `404` (proves the repo is private and that substitution made the difference) |
| T6 | `git clone https://github.com/AngbandSpike/angband-spike`, commit a file, `git push` | Clone and push succeed |
| T7 | `gh repo view AngbandSpike/angband-spike`, `gh issue create`, `gh pr create` (from a branch pushed in T6) | Succeed. Record any extra hosts `gh` calls and whether it rejects the placeholder format. |

**Decision points**
- **The gRPC header override isn't applied upstream** (T5 returns 401 while the authz log says `allow`): switch to the `envoyExtAuthzHttp` provider with `headersToUpstreamOnAllow: [authorization]`. That's a mesh-config change by the user, and identity then comes from the last `X-Forwarded-For` entry.
- **`gh` rejects the placeholder format:** use a custom placeholder `ghp_ANGBAND_PH_GITHUB_TOKEN` (Sandcat's approach).
- **`gh` needs an extra host** (for example `uploads.github.com`): add it to the certificate's SANs, the ServiceEntry, the Gateway, the VirtualService, the DestinationRule and the grant.

**Gate:** T0, T5, T5b, T6 and T7 pass. The findings (gh's behaviour, which provider was used) go into the spec.

**✅ Result (2026-11-29): gate passed** (`./tests.sh phase1 phase2 phase3`, 21/21)
- **The gRPC ext_authz header override works.** `OkHttpResponse.headers` with `OVERWRITE_IF_EXISTS_OR_ADD` replaces `authorization` before the request goes upstream. **The `envoyExtAuthzGrpc` provider is kept**, and the HTTP-provider fallback isn't needed.
- T5 returns 200 on the private repo with only the placeholder in the pod. T5b (no credentials) returns 404, so substitution is what made the difference.
- T6: `git clone`, commit and `push` of a branch work, using Basic `x-access-token:<placeholder>` from an env-only credential helper.
- T7: `gh repo view`, `gh issue create` and `gh pr create` work. **`gh` accepts the plain `ANGBAND_PH_GITHUB_TOKEN` placeholder** (no `ghp_` prefix needed) and **uses only `api.github.com`/`github.com`**. The test's issue and PR were closed and the branch deleted, also through the gateway.
- T7d: `angband-authz` logs one JSON `allow` line per request with `secrets=[GITHUB_TOKEN]`; values are never logged.
- Fix along the way: the authz pod couldn't read the Secret (0400, root-owned). It now uses `fsGroup: 65532` and `defaultMode: 0440`.
- Open for phase 4: the v0 grant applies to every caller. Hosts reached without a placeholder (`expired.badssl.com`) also go through authz and are allowed unchanged.

## Phase 4: per-run identity and grants

**Decision (T8c, 2026-11-29): option B, deny unless a known run is calling, with a host list per run.**
Every request needs: a `Running` pod in `angband-spike` (not terminating) with an `angband.io/run` label, a grant for that run, and a destination host on that run's `hosts` list. Anything else gets a 403, with or without a placeholder. Secrets add their own host and surface rules on top. Limitation: hosts that pass through without being decrypted (planned for package registries) never reach `angband-authz`, so they stay globally allowed.

**Files**
- `angband-authz/policy.go` + tests: parses the grants file, plus `Authorize(policy, run, host, headers)`:
  1. unknown caller → deny;
  2. run with no grant → deny;
  3. host not on the run's list → deny;
  4. otherwise apply `Decide`, the phase 3 placeholder rules.
- `angband-authz/identity.go` + tests: a pod-IP → (UID, name, run) map, fed by a pod informer on `angband-spike`.
  - Only `Running`, non-terminating pods with an IP are mapped.
  - A delete or update removes an entry **only if the UID matches**, so a stale event can't evict a new pod that reuses the IP. A new pod with the same IP replaces the old entry.
- `angband-authz/main.go`:
  - informers for pods (`angband-spike`) and the ConfigMap `angband-grants` (field selector on its own namespace);
  - the policy is swapped in one step on each change, and a malformed file keeps the previous policy;
  - gRPC health reports `NOT_SERVING` until the caches are synced.
- `manifests/42-authz-rbac.yaml`: a Role and RoleBinding in `angband-spike` (pods: get, list, watch) and in `angband-spike-egress` (configmaps: get, list, watch).
- `manifests/43-grants.yaml`:
  ```yaml
  secrets:
    GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [github.com, api.github.com], surfaces: [authorization]}
  runs:
    spike-1: {secrets: [GITHUB_TOKEN], hosts: [github.com, api.github.com, httpbin.org, expired.badssl.com]}
    spike-3: {secrets: [], hosts: [api.github.com]}
  ```
  `spike-1` lists every gateway host, so T2 and T11 still test the gateway and leak detection. `spike-2` deliberately has no grant.
- Pods:
  - `agent-spike-1` (run `spike-1`), `agent-spike-2` (run `spike-2`, no grant) and `agent-nolabel` (empty run label) are long-lived;
  - `agent-spike-3` (run `spike-3`) is created and deleted by the tests.

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T0 | `go test` (includes the identity and policy unit tests) | Pass |
| T5 | From `agent-spike-1` | `200` |
| T8a | T5 from `agent-spike-2` (no grant) | `403` |
| T8b | T5 from `agent-nolabel` | `403` |
| T8c | `curl https://api.github.com/zen` (no placeholder) from `agent-spike-2` | `403` (no grant means no network either) |
| T8e | Create `agent-spike-3`, then make a request the moment it's Ready | Record the first result and the time until the first `200` (the timing problem at pod start) |
| T8d | From `agent-spike-3`: `api.github.com/zen` → `200`, `httpbin.org/get` → `403` | The per-run host list is enforced both ways |
| T9 | Remove `spike-1` from `angband-grants`, then poll T5 every second | `403` within **N s** (record N), then restore |
| T10a | Unit test: pod deleted then IP reused by a new pod; stale delete event after the new pod is added | The new pod gets its own run; the stale event doesn't evict it |
| T10b | Delete `agent-spike-3` | The authz log shows `pod removed` for its IP within N s (record N) |

On OrbStack we can't force a new pod onto a given IP, so the IP-reuse case is covered by the unit test (T10a) plus the live check that entries are removed (T10b).

**Gate:** all pass, phases 1–3 still pass, and the numbers for T8e, T9 and T10b are recorded.

**✅ Result (2026-11-29): gate passed** (`./tests.sh phase1 phase2 phase3 phase4`, 32/32)
- T8a/b/c, T8d: every denial carries the intended reason in the authz log: `unknown caller` (no label), `no grant for run spike-2`, `host httpbin.org not allowed for run spike-3`. None is flagged as a leak, which is correct because no placeholder was involved.
- **T8e (timing problem at pod start): not observed.** The first request right after the pod became Ready returned 200 (0.2 s, 1 try). The informer sees the pod as `Running` before kubelet reports it Ready. This was measured on a quiet single-node cluster; under load, a short wait or retry in the agent's startup is still prudent.
- **T9 (revocation): 0.1 s** from `kubectl apply` of the revoked grants to the first 403; restoring it gives 200 again.
- **T10b (pod removed from the identity map): 0.1 s** after `kubectl delete pod`. Terminating pods are unmapped as soon as `deletionTimestamp` is set.
- T10a: unit tests cover IP reuse and stale delete/update events, which never evict a newer pod.
- `angband-authz` gRPC health stays `NOT_SERVING` until the pod and grant caches are synced. Before that, the policy is nil, which means deny.

## Phase 5: leaks, reflection, failure, logs

**Files:** additions to the grants (none for `httpbin.org`) and a `tests.sh phase5` section.

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T11 | `curl -H "Authorization: Bearer $GITHUB_TOKEN" https://httpbin.org/headers` | `403` from authz, logged as a leak. The gateway log shows the request denied by ext_authz and no upstream contacted. |
| T12 | `curl -H "X-Foo: $GITHUB_TOKEN" https://api.github.com/zen` | `403` (that header isn't an allowed surface) |
| T13 | `gh issue create --body "$GITHUB_TOKEN"`, then `gh issue view` | The body contains the **literal** `ANGBAND_PH_GITHUB_TOKEN` |
| T14 | `kubectl scale deploy angband-authz --replicas=0`, then T5 | Denied (403 or 5xx); the gateway log shows no upstream. Then scale back to 1. |
| T15a | On the laptop: `kubectl exec agent-spike-1 -- env` piped into `grep -F -f ~/.config/angband-spike/github-token` | No match |
| T15b | On the laptop: `kubectl exec agent-spike-1 -- tar c --exclude=proc --exclude=sys /` piped through `tar xO` into `grep -F -f …` | No match |
| T15c | `kubectl get pod agent-spike-1 -o yaml` piped into `grep -F -f …` | No match |
| T16a | Gateway logs plus authz logs (`kubectl logs`) piped into `grep -F -f …` | No match |
| T16b | Authz log | One `{run: spike-1, host, secret: GITHUB_TOKEN, decision: allow}` line per request in T5–T7 |

**Gate = spike exit criteria:**
- T0–T16 all pass;
- `kubectl get envoyfilter,wasmplugin -A` returns nothing;
- the write-up is added to `specs/secret-injection.md`: which provider was used, gh's behaviour, N for T9 and T10b, T8c's open question, and the next steps (GitHub App, cert-manager, `RunGrant` CRD).

**✅ Result (2026-11-29): spike passed, 45/45** (`./tests.sh phase1 phase2 phase3 phase4 phase5`). Write-up: section 8 of [`specs/secret-injection.md`](../../specs/secret-injection.md).
- T11 leak (`UAEX`, upstream never contacted), T12 wrong header, T13 the literal placeholder in the issue body, T14 fails closed (403) and recovers.
- T15a–d: no token in the pod's environment, filesystem, spec or namespace Secrets. **T15-** first checks that the detector matches the deployed Secret.
- T16: no token, raw or Basic-encoded, in any gateway or authz log; 26 attributed substitution lines.
- T17: no `EnvoyFilter` or `WasmPlugin`.
- Fix made to the tests: T14 now runs last, because scaling authz to 0 deletes the logs T16 has to check.
- GitHub left clean: 0 open issues, 0 open PRs, only `main`.

## Phase 6: LLM credentials and the `claude` harness

**Decision (2026-11-29): option A, then both.** First check the harness with a static key (6a), then add workload identity federation as a second credential source (6b). **Long term, both sources stay available:** each secret in the grants declares where its value comes from, and each run is granted one or the other.

### Credential sources (design for 6a + 6b)

Each secret gets a `source`. 6a only uses `file` (today's behaviour, so it's the default). 6b adds `anthropic-wif`.

```yaml
secrets:
  ANTHROPIC_API_KEY:                      # 6a: static key
    placeholder: ANGBAND_PH_ANTHROPIC_API_KEY
    hosts: [api.anthropic.com]
    surfaces: [x-api-key]
    source: {type: file}                  # value = file /var/run/angband/secrets/ANTHROPIC_API_KEY (default)
  ANTHROPIC_FEDERATED:                    # 6b: no stored key, token minted on demand
    placeholder: ANGBAND_PH_ANTHROPIC_FEDERATED
    hosts: [api.anthropic.com]
    surfaces: [authorization]             # agent uses ANTHROPIC_AUTH_TOKEN → "Authorization: Bearer <placeholder>"
    source:
      type: anthropic-wif
      federationRuleId: fdrl_...
      organizationId: <org-uuid>
      workspaceId: wrkspc_...             # optional, depending on the rule
      audience: <K8s token audience the rule expects>
      extraHeaders: {}                    # e.g. anthropic-beta, if federated tokens need it (checked in 6b)
runs:
  spike-1: {secrets: [GITHUB_TOKEN, ANTHROPIC_API_KEY], hosts: [...]}
  spike-4: {secrets: [ANTHROPIC_FEDERATED], hosts: [api.anthropic.com]}
```

In `angband-authz`:
- a `CredentialSource` interface;
- `FileSource`: read when the grants are loaded, as now;
- `WIFSource`:
  - mints a **fresh** Kubernetes SA token for each exchange through the TokenRequest API, because Anthropic accepts a token carrying a `jti` claim only once;
  - exchanges it at Anthropic's token endpoint;
  - caches the access token and refreshes it before it expires, with a single exchange at a time;
  - fails closed: if no token can be obtained, the request is **denied, never forwarded**.

The agent side doesn't change: placeholders, no real value.


**Goal:** the same mechanism carries the agents' main traffic. `claude` (Claude Code) runs in the agent pod with only `ANTHROPIC_API_KEY=ANGBAND_PH_ANTHROPIC_API_KEY`. The gateway swaps the real key into `x-api-key` for `api.anthropic.com` only. Streamed responses, long requests and large prompts pass cleanly.

**Prerequisites (user)**
- A **dedicated Anthropic API key**, ideally in a workspace with a low spending limit. Expected cost: **well under $0.10 per full `phase6` run**, since it uses the smallest model, `claude-haiku-5-5`, small outputs, and the free `count_tokens` endpoint for the large-body test.
- Saved like the GitHub token: `~/.config/angband-spike/anthropic-api-key` (chmod 600, no trailing newline).
- The Secret recreated with **both** keys (README step 5 will be updated):
  ```sh
  kubectl create secret generic angband-real-secrets -n angband-spike-egress \
    --from-file=GITHUB_TOKEN="$HOME/.config/angband-spike/github-token" \
    --from-file=ANTHROPIC_API_KEY="$HOME/.config/angband-spike/anthropic-api-key" \
    --dry-run=client -o yaml | kubectl apply -f -
  ```

**Changes**

| File | Change |
|------|--------|
| `ca/make-ca.sh` | Add the SAN `api.anthropic.com` (regenerate the certificate and reload it; the CA is unchanged, so pods keep trusting it). |
| `manifests/10–12` | ServiceEntry, Gateway host, VirtualService and DestinationRule for `api.anthropic.com`, in the same pattern as GitHub. |
| `manifests/43-grants.yaml` | Secret `ANTHROPIC_API_KEY: {placeholder: ANGBAND_PH_ANTHROPIC_API_KEY, hosts: [api.anthropic.com], surfaces: [x-api-key]}`. Run `spike-1` gets the secret and the host. **No code change expected:** surfaces and values are already generic. |
| `images/agent/Dockerfile` | Add `nodejs`, `npm`, `ripgrep` and a **pinned** `@anthropic-ai/claude-code`. |
| `manifests/20-agent-pod.tmpl.yaml` | Env:<br>- `ANTHROPIC_API_KEY` = placeholder;<br>- `NODE_OPTIONS=--use-openssl-ca`, so Node trusts `SSL_CERT_FILE` (only the angband CA) instead of its built-in roots;<br>- `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` and `DISABLE_AUTOUPDATER=1`, to avoid telemetry and update calls;<br>- `USE_BUILTIN_RIPGREP=0` (Alpine). |
| `tests.sh` | `phase6`. The leak check (`leaks()`) covers **all** token files, so T15/T16 also check the Anthropic key. |

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T20 | `curl POST /v1/messages/count_tokens` with `x-api-key: $ANTHROPIC_API_KEY` (the placeholder) | `200` with `input_tokens` (this endpoint is free) |
| T20b | The same request without the header | `401` (proves the swap is what made it work) |
| T21 | `POST /v1/messages` with `stream: true` and a short reply | An SSE stream ending with `message_stop` |
| T21b | Streaming is not buffered: a reply of about 400 tokens | Time to the first byte is well under the total time (the gateway passes events as they arrive) |
| T22 | A stream that lasts **more than 20 s**, beyond Envoy's 15 s default route timeout | It completes. If not, set an explicit `timeout` on the VirtualService (a standard field) and record it. |
| T23 | A large prompt (about 700 KB) to `count_tokens` | `200` (no body limit or buffering in the path; ext_authz doesn't read bodies) |
| T24 | `claude -p "Reply with exactly: angband-ok" --model claude-haiku-5-5` | Output contains `angband-ok` |
| T24b | Hosts `claude` tried to reach (authz log plus gateway TLS failures for unknown hosts) | Only `api.anthropic.com`; anything else is recorded |
| T25 | An agentic task with tools: `claude -p "Create hello.txt containing angband" --allowedTools Write` in a scratch directory | The file exists with that content (a multi-turn exchange through the gateway) |
| T26a | The Anthropic placeholder sent to `api.github.com` | `403` leak |
| T26b | The GitHub placeholder in `x-api-key` to `api.anthropic.com` | `403` leak (wrong host for that secret) |
| T26c | The Anthropic placeholder in `Authorization` to `api.anthropic.com` | `403` leak (not an allowed surface) |
| T27 | Rerun T15/T16 with both keys | Neither key appears in the pod or the logs |

**Decision points**
- **`claude` rejects the placeholder's format** (for example it expects `sk-ant-…`): use a custom placeholder such as `sk-ant-api03-ANGBAND_PH_ANTHROPIC_API_KEY`, the same mechanism as the `ghp_` case.
- **`claude` doesn't honour `NODE_OPTIONS=--use-openssl-ca`** (for example a non-Node build): fall back to `NODE_EXTRA_CA_CERTS`, which adds our CA to its built-in roots. That's still safe, because the network only allows the gateway.
- **`claude` needs other hosts:** decide per host whether to allow it, add it to the gateway and the grant, or turn it off with an env var.
- **Streams are cut:** set an explicit VirtualService `timeout` or `idleTimeout` on the route. No `EnvoyFilter`.

**Progress (2026-11-29):** everything that doesn't need the key is in place:
- `api.anthropic.com` on the gateway (certificate, ServiceEntry, VirtualService, DestinationRule);
- the agent image with Claude Code 2.1.332;
- the pod settings and the grants;
- `tests.sh phase6a`.

Phases 1–5 still pass (45/45). The tests wait for `ANTHROPIC_API_KEY` in `angband-real-secrets` (README step 5).

**Finding:** a grants file referencing a secret whose value isn't loaded used to be rejected as a whole. After an `angband-authz` restart there was then no policy at all, so **every** run was denied. That failed closed, but one missing secret shouldn't take every run down. Now such a secret is marked **unavailable**: only requests using it are denied (`credential unavailable for secret X`, not flagged as a leak), and it's logged at load. 6b's federation source will reuse the same path when no token can be obtained.

**Gate 6a:** T20–T27 pass, phases 1–5 still pass (all 45 tests), and the findings (placeholder format, CA trust, hosts, stream timing) are recorded here and in the spec.

**✅ Result 6a (2026-11-29): gate passed** (`./tests.sh phase1 phase2 phase3 phase4 phase6a phase5`, **59/59**)
- **T20/T20b:** `count_tokens` with only the placeholder returns 200; without a key it returns 401.
- **T21/T21b:** streaming works and **isn't buffered** by the gateway: first byte after 0.5 s, total 1.5 s.
- **T22:** a **32 s** stream completes, past Envoy's 15 s default route timeout. No VirtualService `timeout` is needed: Istio leaves HTTP routes without a timeout by default.
- **T23:** a 700 KB prompt passes. ext_authz doesn't read bodies, so no buffering limit applies.
- **T24:** `claude -p` works with **the plain placeholder** (`ANGBAND_PH_ANTHROPIC_API_KEY`, no `sk-ant-` prefix needed).
  - `NODE_OPTIONS=--use-openssl-ca` makes Claude Code (Node) trust only the angband CA, so the `NODE_EXTRA_CA_CERTS` fallback isn't needed.
- **T24b:** with `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, `claude` contacts **only** `api.anthropic.com` (from its `--debug` log).
- **T25:** an agentic run (multi-turn, tool use: `Write`) completes through the gateway.
- **T26a–c:** each key is refused on the other service's host, and the Anthropic key is refused in `Authorization`; all are logged as leaks.
- **T27:** phase 5's T15/T16 now cover **both** keys. The detector is checked against each deployed key first. Neither key appears in the pod (environment, filesystem, spec) or in any log.
- Fix made to the tests: T23 first got a **400 from the API**, which already proved the body crossed the gateway. The test's generated text contained raw newlines inside a JSON string.

## Phase 6b: workload identity federation (no stored Anthropic key)

**Goal:** a second credential source for the same Anthropic traffic. `angband-authz` proves its identity with its own Kubernetes ServiceAccount token and gets **short-lived** Anthropic access tokens. **No Anthropic secret is stored anywhere in the cluster** for runs using this source. The static-key source from 6a keeps working next to it.

**Prerequisites (user, org-admin on the Anthropic organization).** I'll provide a script; you run it with your `org:admin` login.
1. **Issuer:** `issuer_url` is the cluster's issuer (`kubectl get --raw /.well-known/openid-configuration`). The cluster isn't reachable from the internet, so use `jwks: {type: inline, keys: <kubectl get --raw /openid/v1/jwks>}`.
2. **Service account:** for example `angband-spike-authz`, `organization_role: developer`, a member of the spike workspace.
3. **Federation rule:**
   - `match.subject_prefix: system:serviceaccount:angband-spike-egress:angband-authz`, an exact match with no `*`;
   - `oauth_scope: workspace:inference`;
   - `token_lifetime_seconds: 600`;
   - `workspace_id` of the spike workspace.

To read first in 6b: the WIF reference (the exchange request, the audience claim, whether federated tokens need extra headers). Where a page and this plan disagree, the page wins.

**Changes**

| File | Change |
|------|--------|
| `angband-authz/source.go` + tests | `CredentialSource`, `FileSource`, `WIFSource`. Tests use a fake token endpoint and a fake TokenRequest: caching, refresh before expiry, one exchange at a time, a fresh SA token each time (distinct `jti`), and fail-closed on errors. |
| `angband-authz/policy.go` | `source` in the grants; `Decide` takes the value from the source at the moment it swaps. If the source fails, the request is denied with "credential unavailable" (not flagged as a leak). |
| `manifests/42-authz-rbac.yaml` | `create` on `serviceaccounts/token`, limited to its own SA (`resourceNames: [angband-authz]`). |
| `manifests/43-grants.yaml` | Secret `ANTHROPIC_FEDERATED` and run `spike-4`. |
| `scripts/wif-setup.sh` | Prints the issuer URL and the inline JWKS, then creates the issuer, service account and rule with `ant` (run by the user). |
| `scripts/wif-rotate-jwks.sh` | Re-uploads the inline JWKS after the cluster's signing key rotates. |

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T30 | Unit tests for `WIFSource` | Pass |
| T31 | `angband-authz` performs a token exchange | Authz log `federated token minted` with its lifetime, never the token |
| T32 | `curl count_tokens` from `agent-spike-4` with `Authorization: Bearer $ANTHROPIC_AUTH_TOKEN` (the placeholder) | `200` |
| T33 | `claude -p … --model claude-haiku-5-5` in `agent-spike-4` (`ANTHROPIC_AUTH_TOKEN` = placeholder, no `ANTHROPIC_API_KEY`) | Works |
| T34 | Refresh: a short cache lifetime set for the test (`ANGBAND_WIF_MAX_CACHE=60s`), then requests for 2+ minutes | Several exchanges, each with a new SA token; no failed request |
| T35 | **Both sources at once:** `spike-1` (static key) and `spike-4` (federation) | Both `200`; each run only gets its own secret (`spike-4` sending `x-api-key: ANGBAND_PH_ANTHROPIC_API_KEY` gets a `403`) |
| T36 | Fails closed: point the rule ID at a wrong value, then T32 | Denied, never forwarded; authz log `credential unavailable` |
| T37 | No stored key: run `spike-4` with **no** `ANTHROPIC_API_KEY` in `angband-real-secrets` | T32/T33 still pass |
| T38 | Logs | No access token, `Bearer` value or identity JWT in the gateway or authz logs |

**Limitations to record**
- Inline JWKS: when the cluster's signing key rotates, the issuer's keys must be re-uploaded (`wif-rotate-jwks.sh`). In production, prefer a cluster whose issuer is public (`jwks: {type: discovery}`).
- Usage on the Anthropic side is attributed to one service account (`angband-authz`). Per-run attribution stays in our logs.

**Progress (2026-11-29): code done; waiting for the Anthropic-side setup.**
- From the WIF docs:
  - The exchange is `POST /v1/oauth/token` with JSON fields `grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer`, `assertion`, `federation_rule_id`, `organization_id`, and optionally `workspace_id` / `service_account_id`.
  - The response carries `access_token` (`sk-ant-oat01-…`), `token_type: Bearer` and `expires_in`.
  - The token is used as `Authorization: Bearer`, with **no extra beta header**.
  - The rule matches `aud` exactly through `match.audience`.
  - A JWT carrying a `jti` can be exchanged once per issuer.
  - With `inline` JWKS the issuer URL is only compared to `iss`, so an internal URL is fine.
  - Most refusals are an opaque `401`; the reason is only visible in the Console's authentication history.
- **Checked on OrbStack:**
  - projected SA tokens **carry `jti`** (so a fresh TokenRequest per exchange is required, as designed);
  - they're signed `RS256` with a `kid`;
  - the issuer is `https://kubernetes.default.svc.cluster.local` (not public, hence inline JWKS).
- Code: `source.go` (`WIFSource`) and policy wiring. The `angband-authz-wif` Role allows `create serviceaccounts/token` on **its own SA only**: checked with `kubectl auth can-i` (own SA: yes, `default`: no).
  - The grants template gets `__WIF_*__` values from `wif.env` (`scripts/render-grants.sh`). Until those are set, `ANTHROPIC_FEDERATED` is unavailable and nothing else is affected.
  - Agent pods get a `wif` mode (`ANTHROPIC_AUTH_TOKEN` placeholder, no `ANTHROPIC_API_KEY`).
  - `scripts/wif-setup.sh` prints the Console values, or with `--apply` creates them through the Admin API. `scripts/wif-rotate-jwks.sh` re-uploads the keys.
- Results so far: T30 passes (with `-race`), the earlier 59 tests still pass, and T31+ wait for `wif.env`.

**Account requirement (2026-11-29):** workload identity federation was **not available on an individual Console account**. With a valid `org:admin` token, `GET /v1/organizations/federation_issuers` returned `404 not_found_error`, while `/me` and the workspaces worked. It became available after **converting the organization to a Team**. Also, the Console's "Connect workload" wizard refused to submit unless the "issuer's discovery document and JWKS are reachable from the public internet" box was checked. The Admin API accepts inline keys (`scripts/wif-setup.sh --apply`).

**Gate 6b:** T30–T38 pass, and phases 1–6a still pass.

**✅ Result 6b (2026-11-29): gate passed.** `./tests.sh phase1 phase2 phase3 phase4 phase6a phase5 phase6b` gives **69/69**.
- **T31/T32:** `angband-authz` exchanges a fresh ServiceAccount token for an Anthropic access token (`expires_in` 600 s, matching the rule). `count_tokens` with only the federated placeholder returns 200.
- **T33:** `claude -p` works on federation alone. The pod has `ANTHROPIC_AUTH_TOKEN` = placeholder and **no** `ANTHROPIC_API_KEY`.
- **T34:** with the cache capped at 60 s, there were 3 exchanges in ~140 s, each with a new SA token (Anthropic would refuse a reused `jti`), and **0 failed requests**.
- **T35:** both sources at once. `spike-1` (static key) and `spike-4` (federation) both return 200, and each run is refused the other's secret (leak 403).
- **T36:** fails closed. A wrong organization ID is refused by Anthropic (opaque `401`). The request is denied with `credential unavailable` and never forwarded (`UAEX`), and it recovers once restored.
- **T37:** `spike-4`'s grant has no file-source secret.
- **T37b** (opt-in, `T37_FULL=1`, run 2026-11-30): with `ANTHROPIC_API_KEY` removed from `angband-real-secrets`, federation returns 200 and the static placeholder gets 403 (`credential unavailable`). The Secret is then restored from the local files. Federation needs no stored Anthropic key.
- **T38:** no access token, `Bearer` value, identity JWT or static key in any gateway or authz log.

**Findings**
- Federation needs a **Team** (or larger) organization. An individual account gets `404` on federation resources.
- The Console wizard only takes **publicly reachable** issuers. For a private cluster, use the Admin API with inline JWKS (`wif-setup.sh --apply`).
- Anthropic's IDs are validated more strictly than their prefix: an invented `fdrl_…` is refused as malformed (`400`) before authentication. To test a real refusal, use a wrong **organization** ID instead (T36).
- Refusals are an opaque `401`. The reason is only in the Console's authentication history, so `angband-authz` logs the request ID with the error.
- The token cache lives in memory. After an `angband-authz` restart, the first federated request waits for one exchange (T31 restarts authz on purpose to see it).
- Fixes made to the tests along the way:
  - `wif.env` was first left with the template's `fdrl_...`. `angband-authz` now treats such placeholders as "not configured" instead of sending them.
  - T31 needs a cold cache.
  - T36 switched from an invented rule ID to a wrong organization ID.

## Phase 7: GitHub App installation tokens (no stored PAT)

**Goal:** a second credential source for GitHub, as 6b was for Anthropic. `angband-authz` signs a short JWT with a GitHub App's private key and exchanges it for an **installation token**:
- the token lives 1 h;
- it is limited to **chosen repositories and permissions**.

The agent side doesn't change: it still sends a placeholder through `git` and `gh`. The PAT source (`file`) keeps working next to it. **Long term, both sources stay available**, as for Anthropic.

What it adds over the PAT:
- nothing long-lived that can push to repos is stored;
- each grant can narrow the token (repo X only, contents read-only);
- revoking the App installation cuts everything at once.

The App's private key is still a stored secret, but it lives only in `angband-spike-egress` and is never granted to a run.

**Prerequisites (user, owner of the `AngbandSpike` account)**
1. Create a second **private** repo, `AngbandSpike/angband-spike-other`, with one commit. It's used to prove the repo narrowing.
2. Create a GitHub App: **Settings → Developer settings → GitHub Apps → New GitHub App**.
   - Name: e.g. `angband-spike-app`. **Homepage URL is required** but unused: `https://github.com/AngbandSpike`. Callback and Setup URLs: empty.
   - **Webhook: untick "Active"** (otherwise the form also requires a webhook URL).
   - Repository permissions: **Contents: Read and write**, Metadata: Read (mandatory). Nothing else: Issues stays "No access" (used by T44).
   - "Where can this app be installed": only on this account.
3. **Generate a private key** and save it as `~/.config/angband-spike/github-app.pem` (`chmod 600`). Load it with `--from-file` (README step 5), like the other secrets.
4. **Install** the App on `AngbandSpike`, with "Only select repositories": `angband-spike` and `angband-spike-other`.
5. Write `spike/secret-injection/github-app.env` (ignored by git; IDs only, not secrets):
   ```
   GH_APP_CLIENT_ID=Iv23...          # App settings page, "Client ID"
   GH_APP_INSTALLATION_ID=12345678   # the number at the end of the installation's settings URL
   ```

**Exchange (to re-check against the GitHub docs when coding; the docs win)**
- App JWT, `RS256`:
  - `iss` = client ID (the App ID also works);
  - `iat` = now − 60 s (clock skew);
  - `exp` ≤ now + 10 min.
  - A new JWT for each exchange.
- `POST https://api.github.com/app/installations/{installation_id}/access_tokens`
  - Headers: `Authorization: Bearer <JWT>`, `Accept: application/vnd.github+json`, `X-GitHub-Api-Version: 2022-11-28`.
  - Body `{"repositories": [...], "permissions": {...}}` narrows the token; it can't widen beyond what the App was given.
- `201` with `token` (`ghs_…`), `expires_at` (1 h), and the effective `permissions` and `repositories`.
- Use: `Authorization: token|Bearer ghs_…` for the API; for git, Basic auth with username `x-access-token`, as the agent pod already does.

**Design**

```yaml
secrets:
  GITHUB_TOKEN: {..., source: {type: file}}          # unchanged: the PAT
  GITHUB_APP_RO:
    placeholder: ANGBAND_PH_GITHUB_APP_RO
    hosts: [github.com, api.github.com]
    surfaces: [authorization]
    source:
      type: github-app
      clientId: __GH_APP_CLIENT_ID__
      installationId: __GH_APP_INSTALLATION_ID__
      privateKey: GITHUB_APP_PRIVATE_KEY             # a key of angband-real-secrets, never a run's secret
      repositories: [angband-spike]
      permissions: {contents: read}
  GITHUB_APP_RW: {... same, placeholder ANGBAND_PH_GITHUB_APP_RW, permissions: {contents: write}}
runs:
  spike-5: {secrets: [GITHUB_APP_RO], hosts: [github.com, api.github.com]}
  spike-6: {secrets: [GITHUB_APP_RW], hosts: [github.com, api.github.com]}
```

- **Scope belongs to the secret, not to the run.** The source of each secret caches its own token, so two scopes mean two secrets, and a run is granted the one it needs. Per-run scopes (e.g. "this run's repo") come with the `RunGrant` CRD later. They'd need a cache per (secret, scope).
- **Shared caching:** `WIFSource`'s cache logic (one exchange at a time, renewal at 80% of the lifetime with at least 30 s margin, `maxCache`) moves into a common helper used by both `anthropic-wif` and `github-app`. `ANGBAND_WIF_MAX_CACHE` becomes `ANGBAND_MAX_TOKEN_CACHE`, and the old name keeps working.
- **Missing or invalid private key, or IDs left as placeholders:** that secret is unavailable. Only its requests are denied, the same rule as 6b.

**Changes**

| File | Change |
|------|--------|
| `angband-authz/source.go` + tests | Shared cache helper; `GitHubAppSource` (JWT signing with the standard library: `crypto/rsa`, no new dependency; the exchange) |
| `angband-authz/policy.go` | `github-app` source type, reading the private key through the same file reader as `file` secrets |
| `manifests/43-grants.yaml` | `GITHUB_APP_RO`, `GITHUB_APP_RW`, runs `spike-5`, `spike-6` |
| `scripts/render-grants.sh` | Fills `__GH_APP_*__` from `github-app.env`; `OVERRIDE_GH_APP_INSTALLATION_ID` for T47 |
| `scripts/render-agent-pod.sh` | 4th argument `pat` (default), `app-ro` or `app-rw`: which placeholder `GITHUB_TOKEN`/`GH_TOKEN` hold |
| `scripts/check-prereqs.sh`, `README.md` | The App setup, and loading the private key into `angband-real-secrets` |
| `tests.sh` | `phase7`; the private key joins `LEAK_FILES` (compared line by line, since a PEM spans lines) |
| `.gitignore` | `github-app.env` |

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T39 | Unit tests for `GitHubAppSource` and the shared cache: JWT claims and a valid `RS256` signature, request path, headers and body; caching and renewal; one exchange at a time; fails closed; key missing or invalid → unavailable | Pass (`-race`) |
| T40 | `angband-authz` mints an installation token | Authz log `github app token minted` with its lifetime, repos and permissions, never the token |
| T41 | `spike-5` (RO): `gh api repos/AngbandSpike/angband-spike`, `git ls-remote`, `git clone` | `200`, works. Also record what `gh auth status` does (`/user` is not available to installation tokens) |
| T42 | Repo narrowing: `spike-5` reads `AngbandSpike/angband-spike-other` (the App *is* installed there) | `404` |
| T43 | Permission narrowing: `spike-5` `git push` of a scratch branch; then `spike-6` (RW) pushes it and deletes it | `spike-5` refused (`403`); `spike-6` works |
| T44 | App ceiling: `spike-6` creates an issue (`gh api -X POST …/issues`) | `403` (Issues isn't granted to the App at all) |
| T45 | Renewal: `ANGBAND_MAX_TOKEN_CACHE=60s`, `git ls-remote` + `gh api` in a loop for 2+ min | Several mints, each with a new JWT; no failed request |
| T46 | **Both GitHub sources at once:** `spike-1` (PAT) and `spike-5` (App) | Both work; `spike-5` sending `ANGBAND_PH_GITHUB_TOKEN` gets a `403`, and `spike-1` sending `ANGBAND_PH_GITHUB_APP_RO` does too |
| T47 | Fails closed: wrong installation ID, then T41 | Denied, never forwarded (`UAEX`); authz log `credential unavailable`; recovers once restored |
| T48 | No stored PAT (opt-in, `T48_FULL=1`): remove `GITHUB_TOKEN` from `angband-real-secrets` | `spike-5` still works; `spike-1`'s GitHub request gets `403 credential unavailable`; the Secret is then restored |
| T49 | Logs | No `ghs_` token, App JWT or private-key material in the gateway or authz logs |

**Limitations to record**
- The App private key is a long-lived stored secret. It's narrower than a PAT (it can only mint tokens within the installation's repos and permissions) and lives only in `angband-spike-egress`. In production: a KMS/HSM signer, or a secret manager with rotation (GitHub allows two active keys, for rotation without downtime).
- A minted token stays valid at GitHub until it expires (≤ 1 h), even after a run's grant is revoked. The agent never holds it, so revoking the grant still cuts the run off at once (T9). Revoking tokens on refresh (`DELETE /installation/token`) is possible, but left out: it could break a long `git clone` in flight.
- GitHub sees every action as the App (`angband-spike-app[bot]`). Per-run attribution stays in our logs and in the commit author (`GIT_AUTHOR_*`).

**Gate 7:** T39–T49 pass, and phases 1–6b still pass.

**✅ Result 7 (2026-11-30): gate passed.** `./tests.sh phase1 phase2 phase3 phase4 phase6a phase5 phase6b phase7` gives **82/82**; T48 (opt-in) passed separately.
- **T39:** unit tests pass with `-race`. Mutations are caught: no `iat` backdating, `exp` over 10 min, the renewal margin, a bad signature.
- **T40:** a token minted on a cold cache: `expires_in` 3599 s, `repositories: [angband-spike]`, `permissions: [contents:read, metadata:read]`. GitHub **adds `metadata:read`** to any narrowed token.
- **T41:** with the App token, `gh api`, `git ls-remote` and `git clone` work through the gateway. `gh auth status` **also works**: it reports `angband-spikeapp[bot]` (GH_TOKEN). The plan expected `/user` to fail for an installation token.
- **T42:** narrowing by repo. The token limited to `angband-spike` gets `404` on `angband-spike-other`. The control, the same secret widened to both repos, gets `200`, so the App is installed there.
- **T43:** narrowing by permission. `git push` with `contents:read` is refused (`403`); with `contents:write` it pushes a scratch branch, deleted again.
- **T44:** the App's ceiling. Creating an issue with the write token gets `403 Resource not accessible by integration`, because the App has no Issues permission.
- **T45:** with the cache capped at 60 s, 3 mints in ~140 s (each with a new App JWT), and **0 failed requests** across `gh api` and `git ls-remote`.
- **T46:** the PAT (`spike-1`) and the App (`spike-5`) at once: both `200`, and each run is refused the other's placeholder (leak `403`).
- **T47:** fails closed. An installation the App doesn't have gets GitHub's `404`, then `403 credential unavailable`, never forwarded (`UAEX`), and it recovers once restored.
- **T48** (opt-in, `T48_FULL=1`, run 2026-11-30): with `GITHUB_TOKEN` removed from `angband-real-secrets`, the App run gets 200 and the PAT run gets 403 (`credential unavailable`). The Secret is then restored by `scripts/load-secrets.sh`. GitHub access needs no stored PAT.
- **T49:** no `ghs_` token, App JWT or private-key material in any log. The leak detector also checks the deployed private key (T15-), line by line.

**Findings**
- The App JWT needs nothing beyond the standard library (`crypto/rsa`, RS256). GitHub's key download is PKCS#1 (`RSA PRIVATE KEY`); PKCS#8 is accepted too.
- Narrowing is per request (the `repositories` and `permissions` body), so **one App and one key serve every scope**. Each scope is a secret with its own cache.
- `git` over HTTPS takes the installation token as the password with username `x-access-token`, the same as the pod's existing credential helper. The agent side needed no change beyond the placeholder name.
- Test bugs fixed along the way:
  - phase 7 first declared `REPO=angband-spike` at file level, overwriting phases 3–5's `REPO=owner/name` (8 failures, `gh` reported "expected OWNER/REPO");
  - the read-only push printed kubectl's `exit code 128` on stderr.

## Final layout

```
spike/secret-injection/
  README.md  PLAN.md  tests.sh  .gitignore
  ca/make-ca.sh                       # keys/certs ignored by git
  istio/mesh-overlay.yaml
  images/agent/Dockerfile
  angband-authz/{main,subst,identity,grants}.go + *_test.go, Dockerfile, go.mod
  manifests/00-agent-namespace.yaml  10-egress-hosts.yaml  11-egress-gateway.yaml
            12-egress-routes.yaml    20-agent-pod.tmpl.yaml 30-agent-netpol.yaml
            40-authz.yaml  41-authz-policy.yaml  42-authz-rbac.yaml  43-grants.yaml
            netpol-probe.yaml
  scripts/check-prereqs.sh  netpol-probe.sh  load-ca.sh  render-agent-pod.sh
```

## Risks to watch

| Risk | Detected by | Fallback |
|------|-------------|----------|
| Source NAT hides the pod IP | T1c | Stop; revisit identity (internal listeners or ambient: non-stable features, so it's a decision for the user) |
| gRPC ext_authz header override not applied | T5 | HTTP provider with `headersToUpstreamOnAllow` |
| The upstream certificate isn't checked by default | T2 | Set `caCertificates` explicitly in the DestinationRules |
| `gh` checks the token format or uses extra hosts | T7 | Custom placeholder; extend the host list |
| HTTP/2 or `gh`'s HTTP client behaves differently through the gateway | T7 | Investigate with the gateway access log; pin `h2`/`http/1.1` with ALPN in the Gateway if needed |
| Long or streamed LLM responses cut by a default timeout | T22 | Explicit VirtualService `timeout`/`idleTimeout` |
| `claude` checks the key format, ignores the CA settings, or calls other hosts | T24, T24b | Custom placeholder; `NODE_EXTRA_CA_CERTS`; allow or turn off each host |
