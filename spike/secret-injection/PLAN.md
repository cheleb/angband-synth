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

## Phase 8: lock down the egress namespace

**Goal:** `angband-spike-egress` holds every real secret (the static values, the App's private key, the authz ServiceAccount that mints federated tokens), yet today it has **no NetworkPolicy**:
- any pod in the cluster can call `angband-authz` on 9000 and the gateway on 8080/8443;
- `angband-authz` and the gateway can connect anywhere.

Phase 8 closes that with **standard Kubernetes NetworkPolicy only** (no new Istio feature), and adds one code-level guard where NetworkPolicy can't help.

**Facts on OrbStack (checked 2026-11-30)**
- Pods and Services share `192.168.194.0/24`. The node is `192.168.139.2`.
- The API server's endpoint is `192.168.139.2:26443`. Policies see it **after** the Service address is translated (learned in phase 2), so the rule targets that IP and port, not `kubernetes.default:443`.
- `istiod` is a pod in `istio-system`, reached for config on 15012.
- IPv4 only.

**What each pod needs**

| Pod | Ingress | Egress |
|-----|---------|--------|
| Gateway (`istio: angband-egress`) | From `angband-spike` pods on **8443** only (not 8080). Kubelet probe on 15021. | kube-dns 53; `istiod` 15012; `angband-authz` 9000; **443 to public addresses** (the upstream hosts) |
| `angband-authz` (`app: angband-authz`) | From the gateway pods on **9000** only. Kubelet gRPC probe on 9000. | kube-dns 53; **the API server** (pods, grants, TokenRequest); **443 to public addresses** (token endpoints: `api.anthropic.com`, `api.github.com`) |
| Anything else in the namespace | Nothing | Nothing (default deny) |

"Public addresses" means `0.0.0.0/0` except the private, link-local and shared ranges (`10/8`, `172.16/12`, `192.168/16`, `100.64/10`, `169.254/16`). So neither pod can reach other cluster services, the node, or a cloud metadata endpoint through the 443 rule.

**Limit: NetworkPolicy has no hostnames.** It can say "443 to the internet", not "only `api.github.com`". Options to narrow further:

| Option | Stability | Effort | Notes |
|--------|-----------|--------|-------|
| **A. NetworkPolicy + allowlist in `angband-authz` (recommended)** | Stable (core Kubernetes) | Small | The gateway already connects only to hosts that have a ServiceEntry and route; its Envoy has no other upstreams. The gap is `angband-authz`: its token URLs come from the grants (`tokenUrl`, `apiUrl`), so whoever can edit the ConfigMap could send the ServiceAccount JWT or the App JWT to their own server. **Fix in code:** these URLs must be `https` and their host must be on a fixed list (`api.anthropic.com`, `api.github.com`); otherwise the secret is unavailable. Extra hosts can only come from an env var on the Deployment. |
| B. `angband-authz` in the mesh, with `outboundTrafficPolicy: REGISTRY_ONLY` (Sidecar resource) | Stable | Medium | A sidecar on authz, and mTLS between the gateway and authz. More moving parts on the path that decides every request. |
| C. A network plugin with name-based rules (Cilium `toFQDNs`, Calico Enterprise) | Not core Kubernetes | Depends on the cluster | Not available on OrbStack. Worth it in production if the target cluster has it. |

**Recommendation: A** for the spike. B and C are recorded as production options.

**Unknown to settle first: the kubelet probes.** Some network plugins always let the node reach its pods, others apply ingress policies to probes too. If OrbStack blocks them, the pods go unready. Fallback: allow the node IP (`ipBlock 192.168.139.2/32`) on the probe ports only.

**Changes**

| File | Change |
|------|--------|
| `manifests/31-egress-netpol.tmpl.yaml` | Default deny in `angband-spike-egress`, then one allow policy each for the gateway and `angband-authz`, as in the table. `__API_SERVER_IP__`/`__API_SERVER_PORT__`, filled from the `kubernetes` EndpointSlice. |
| `scripts/render-egress-netpol.sh` | Renders and applies it (`--delete` removes it, for the before/after checks) |
| `angband-authz/source.go`, `github.go` + tests | Token endpoint allowlist: `https` only, host in `api.anthropic.com`, `api.github.com`, plus `ANGBAND_EXTRA_TOKEN_HOSTS`. The fake servers in unit tests use that env var. |
| `tests.sh` | `phase8` |

**Tests.** Each "blocked" test first runs **without** the policies and must succeed there. That is its control, as in phase 2.

The probes run from inside the real pods' network namespace through an **ephemeral debug container** (`kubectl debug --target`, agent image, it has `curl`, `nc` and `dig`). `angband-authz` is distroless, and a look-alike pod would get a different IP and labels. An ephemeral container stays in the pod's spec until the pod restarts; T56 restarts both pods anyway.

| ID | Check | Expected |
|----|-------|----------|
| T50 | Probe pod in `angband-spike-egress` (no special labels) → `angband-authz:9000`, gateway `8443`/`8080`, public `443`, API server | Before: all reachable. After: **all blocked** (exit 7/28) |
| T51 | From the gateway's network: `angband-authz:9000`, `istiod:15012`, `api.github.com:443` | Allowed |
| T52 | From the gateway's network: another cluster service (`argocd-server`), the node's kubelet `10250`, the API server, public port `80` | Before: reachable. After: blocked |
| T53 | From `angband-authz`'s network: the API server, `api.anthropic.com:443`, `api.github.com:443`, kube-dns | Allowed |
| T54 | From `angband-authz`'s network: `argocd-server`, kubelet `10250`, `istiod:15012`, the gateway, public port `80`, `169.254.169.254` | Before: reachable (except the metadata address, which doesn't exist on OrbStack). After: blocked |
| T55 | Token URL allowlist: grants with `tokenUrl: https://example.com/...` or `apiUrl: http://api.github.com` | Unit tests: the secret is unavailable and nothing is sent. Live: a deny with `credential unavailable` |
| T56 | Restart both pods under the policies | Ready again: probes pass, informers sync through the API server, the gateway gets its config and certificate from `istiod` |
| T57 | Whole suite, phases 1–7, under the policies | All pass |

**Gate 8:** T50–T57 pass. A test that couldn't be checked against a "before" run counts as not passed.

**✅ Result 8 (2026-11-30): gate passed.** `./tests.sh phase8` gives **10/10**. **T57:** the whole suite, phases 1–7, gives **82/82** with the policies applied.
- **Probes:** OrbStack lets the kubelet's health checks through a default-deny ingress policy (from the node, `192.168.139.2`). Both pods are Ready within seconds, and **no node `ipBlock` is needed.** Other network plugins differ, so recheck on the target cluster.
- **T50:** a plain pod in the egress namespace reaches authz, the gateway (443 and the health port 15021), the internet and the API server **before** the policies, and **nothing after.** Agents still can't reach authz directly (T50b).
- **T51/T53:** what each pod needs keeps working:
  - the gateway reaches authz, `istiod:15012` and `api.github.com:443`;
  - authz reaches the API server endpoint (`192.168.139.2:26443`), both token hosts and kube-dns.
- **T52/T54:** what they don't need is cut. Each target is reachable before and blocked after: the gateway can no longer reach istiod's other ports, the kubelet, the API server or public port 80; authz can no longer reach istiod, the kubelet, the gateway or public port 80.
- **T55:** a grants edit that points the federated source's `tokenUrl` at `example.com` makes that secret unavailable (`403 credential unavailable`, "host example.com is not allowed"). Nothing is sent, and it recovers once restored. The unit test also covers `http://`, look-alike hosts (`api.github.com.example.com`), userinfo and other ports; mutations are caught.
- **T56:** after a cold restart of both pods under the policies: informers sync, the gateway gets its config and certificate from `istiod`, and fresh tokens are minted. PAT, App and federation all return `200`.

**Findings**
- The probes run from **ephemeral debug containers** (`kubectl debug -c netprobe --profile=general`, agent image) inside the real pods' network namespace: the only way to test a distroless pod's network. They stay in the pod's spec until a restart; T56 restarts both.
- Test fixes:
  - T50 first used the gateway's port 80. Nothing listens on 8080, so it was unreachable even without the policies. The before-run caught it (the phase 2 T4d lesson again); the test now uses Envoy's health port.
  - macOS `sed` doesn't expand `\n` in a replacement; the T55 grants edit uses `perl`.
  - YAML anchors don't cross `---` documents, so the public range is written out twice.

## Phase 9: `AgentGrant` CRD and a long-lived agent per repo

**Decisions (2026-11-30)**
- **One long-lived agent per repo**, driven from a CLI. Each agent is a **StatefulSet** with one replica and a workspace volume. The clone, dependencies, caches and Claude's conversation survive between tasks and across pod restarts. Short-lived Job runs for autonomous tasks are a later option; the same grant object will serve them.
- **Renamed:** "run" becomes "agent". The object is **`AgentGrant`** and the pod label is **`angband.io/agent`**. Existing manifests and tests are updated in this phase.
- Commands reach the agent with **`kubectl exec`** (through the API server, not the pod network), so agent pods still accept no incoming connections. The full CLI (task IDs, one task at a time, logs, reset) is phase 10. Phase 9 ships the lifecycle script the tests need.

**Goal:** replace the hand-edited `runs:` section of the `angband-grants` ConfigMap with **one Kubernetes object per agent**:
- it lives and dies with the agent (owner reference, garbage collection);
- it is validated by the API server;
- `angband-authz` reports on it in its `status`.

The agent of repo X can also **narrow a GitHub App secret to X** (the per-agent scope left open in phase 7).

**Split**
- **9a:** the CRD replaces `runs:`, with the rename, status, lifecycle, expiry and the per-repo StatefulSet.
- **9b:** per-agent GitHub App scope.

**Prerequisite (user): install the CRD.** A CRD is cluster-scoped, outside the two spike namespaces, so it's yours to apply, like Istio:
```sh
kubectl apply -f spike/secret-injection/manifests/05-agentgrant-crd.yaml
```
Everything else stays in `angband-spike` and `angband-spike-egress`.

**The object**

```yaml
apiVersion: angband.io/v1alpha1
kind: AgentGrant
metadata:
  name: angband-spike           # = the agent: pods labelled angband.io/agent=angband-spike in this namespace
  namespace: angband-spike      # the agents' namespace (so it can be owned by the agent's StatefulSet)
  ownerReferences: [{apiVersion: apps/v1, kind: StatefulSet, name: agent-angband-spike, uid: …}]
spec:
  secrets: [GITHUB_APP_RW, ANTHROPIC_FEDERATED]
  hosts: [github.com, api.github.com, api.anthropic.com]
  expiresAt: "2026-12-01T00:00:00Z"   # optional: denied after this time (the CLI extends it while in use)
  scopes:                             # 9b, optional: narrow a github-app secret for this agent only
    GITHUB_APP_RW: {repositories: [angband-spike]}
status:
  conditions:
  - {type: Accepted, status: "True", reason: Valid, observedGeneration: 1}
  # or status "False", reason UnknownSecret / ScopeNotAllowed, with a message
```

**Design decisions**
- **The agent is the object's name.** Names are unique in a namespace, so two grants can never claim the same agent. A pod's `angband.io/agent` label plus **its own namespace** locate the grant, which also prepares for several agent namespaces.
- **The secret catalog stays in the egress namespace** (the `secrets:` section of `angband-grants`): placeholders, hosts, sources and their ceilings, as today. An AgentGrant can only *reference* secrets and *narrow* them, never define or widen them. Whoever creates AgentGrants decides **which** credentials an agent gets, never **what** a credential is or where its value comes from.
- **`runs:` is removed from the ConfigMap**, with no fallback: a single source of truth. The test fixtures (`spike-1`, `spike-3` … `spike-6`) become AgentGrants in `manifests/44-agentgrants.yaml`; their bare test pods get the new label.
- **Two-step validation:**
  - **The API server** checks the shape (OpenAPI schema plus CEL rules, both stable): a DNS-label name, secret names in `UPPER_SNAKE`, hosts without scheme or port, non-empty lists, at most 32 entries.
  - **`angband-authz`** checks the meaning: secrets that exist, scopes within the ceiling. It writes `status.conditions[Accepted]`. A grant that isn't accepted **denies everything** for that agent, with the reason in the deny log.
- **Reading the objects:** a dynamic informer, converted from unstructured into a Go struct (no code generation, no new dependency).
- **RBAC:**
  - `angband-authz` may get, list and watch `agentgrants` in `angband-spike`, and update `agentgrants/status` only;
  - agents can't touch grants (no ServiceAccount token, and the namespace's default SA has no rights);
  - the control plane's rights are their own Role (`agentgrant-admin`, given to nobody in the spike: the tests and the script run as you).
- **The agent workload (StatefulSet, one replica):**
  - the pod template is the agent pod as today (placeholders, CA trust, `hostAliases`, PSA `restricted`, no token);
  - the main process just waits (`sleep infinity` under `tini`, or `sh -c 'trap exit TERM; sleep infinity & wait'`);
  - one `local-path` volume (OrbStack's default class) mounted at `/workspace`;
  - the existing agent NetworkPolicy applies unchanged (it selects every pod in the namespace);
  - after a pod restart (new IP), the identity map follows the new pod, since it reads labels, not IPs, from the start.
- **Start without a 403 window** (`scripts/agent.sh up <repo>`):
  1. create the AgentGrant;
  2. wait for `Accepted=True`;
  3. create the StatefulSet;
  4. set the StatefulSet as the grant's owner.

  `agent.sh down <repo>` deletes the StatefulSet. The grant goes with it (garbage collection); the workspace volume is deleted too, unless `--keep-workspace`.
- **9b, scope per agent:** a `github-app` secret's `repositories` become its **ceiling** (`GITHUB_APP_RO`/`RW` widened to both test repos). An agent's `scopes.<SECRET>.repositories` must be a subset, otherwise `Accepted=False` (`ScopeNotAllowed`). Tokens are cached **per (secret, scope)**: agents with the same scope share one token, different scopes get different tokens. An agent without a scope gets the secret's full ceiling.

**Changes**

| File | Change |
|------|--------|
| `manifests/05-agentgrant-crd.yaml` | The CRD: schema, CEL rules, status subresource, printer columns (Accepted, Secrets, Expires) |
| `manifests/20-agent-pod.tmpl.yaml`, `scripts/render-agent-pod.sh` | Label `angband.io/agent` (test pods) |
| `manifests/21-agent-statefulset.tmpl.yaml` | The per-repo agent: same pod spec, waiting main process, `/workspace` volume claim |
| `manifests/42-authz-rbac.yaml` | `agentgrants` get/list/watch and `agentgrants/status` update in `angband-spike`; Role `agentgrant-admin` (unbound) |
| `manifests/43-grants.yaml` | `runs:` removed; App secrets' ceiling widened to both test repos |
| `manifests/44-agentgrants.yaml` | The test fixtures as AgentGrants |
| `angband-authz/agentgrant.go` + tests | The AgentGrant type, its checks (accepted, expired, scope subset), the store, status writing |
| `angband-authz/identity.go`, `policy.go`, `main.go` | The label rename; `Authorize` looks up namespace + agent in the store; App tokens minted per scope |
| `scripts/agent.sh` | `up <repo>` / `exec <repo> -- <cmd>` / `down <repo> [--keep-workspace]` |
| `tests.sh` | Phases 3–8 use AgentGrants (T9 revokes with `kubectl delete agentgrant`); new `phase9` |

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T58 | Unit tests: grant checks (unknown secret, scope outside the ceiling, expired), store lookups by namespace and agent, cache per scope | Pass (`-race`) |
| T59 | The API server rejects malformed grants (`--dry-run=server`): uppercase name, empty `hosts`, `https://` in a host, lowercase secret, 33 secrets | Each one refused, with the CEL or schema message |
| T60 | `status`: a valid grant gets `Accepted=True`; one naming an unknown secret gets `Accepted=False` / `UnknownSecret`, and its agent gets a `403` for everything | As stated |
| T61 | Revoke: `kubectl delete agentgrant spike-1` → `403`; recreate → `200` (old T9, timed) | ≤ ~1 s each way |
| T62 | Expiry: `expiresAt` 20 s ahead → `200`, then after it passes `403` "grant expired"; extending it restores `200` | As stated |
| T63 | Lifecycle of a repo agent (`agent.sh`): `up angband-spike` → the **first** request is `200`. Two `exec` commands: a file written in `/workspace` by the first is seen by the second. Pod deleted → recreated by the StatefulSet with a new IP: the workspace is still there, and access is `200` again. `down` → the grant is garbage-collected and the pod is gone. | As stated, timed |
| T64 | Agents can't manage grants: no token in the pod; `kubectl auth can-i create agentgrants --as system:serviceaccount:angband-spike:default` → no; `angband-authz` may update status but not spec | As stated |
| T65 | 9b: agents for `angband-spike` and `angband-spike-other`, both granted `GITHUB_APP_RO` scoped to their own repo. Each reads its repo (`200`) and gets `404` on the other's. Two tokens are minted; a third grant with the same scope reuses one. A scope outside the ceiling → `Accepted=False` / `ScopeNotAllowed`. | As stated |
| T66 | Whole suite, phases 1–8, on AgentGrants | All pass |

**Gate 9:** T58–T66 pass. Every negative check has its positive counterpart in the same run.

**✅ Result 9 (2026-12-01): gate passed.** `./tests.sh phase9` gives **9/9**. **T66:** the whole suite, phases 1–9, gives **101/101** in one run.
- **T58:** unit tests pass with `-race`. Mutations are caught: no expiry check, no ceiling check, status always rewritten, unsorted scopes.
- **T59:** the API server refuses empty hosts, a scheme in a host, a lowercase secret, 33 secrets, a scope for an ungranted secret, a bad date and a bad name; a valid grant passes.
- **T60:** an unknown secret gives `Accepted=False` / `UnknownSecret` and a 403 for everything ("not accepted (UnknownSecret)"); once fixed, `True` / `Valid` and 200.
- **T61:** deleting a grant blocks the agent in **0.1 s**; recreating it restores access in 0.1–0.3 s.
- **T62:** with `expiresAt` 15 s ahead: 200, then 403 "expired" about 13 s later; extending it restores 200.
- **T63:** `agent.sh up` takes 6–10 s with **0 denies** (the grant is accepted before the pod exists).
  - A file written by one command is seen by the next.
  - `claude -p --continue` recalls a code word given in the previous command.
  - After a pod deletion, the StatefulSet recreates the pod with a new IP; the workspace is intact, the API returns 200 and `git pull` works.
  - `down`: the grant is garbage-collected in 0.1 s and the volume in 1.5 s.
- **T64:** agents have no token; the namespace's default SA can't create grants; `angband-authz` may list grants and update their status, not their spec.
- **T65:** the agents for `angband-spike` and `angband-spike-other` each read only their own repo (200/404 and 404/200). One token is minted per scope, and `spike-6` (same scope) reuses one. A scope outside the ceiling gives `ScopeNotAllowed`.

**Findings**
- **Bug: agent pods ignored SIGTERM.** In `mkdir … && trap … && sleep infinity & wait`, the `&` backgrounds the whole chain, trap included, so every stop waited the 30 s grace period (teardown 31.7 s). Fixed with separate statements: 1.2 s per pod, 1.5 s per teardown.
- **GitHub's 60 unauthenticated requests per hour per IP** drained during a suite run. T60–T62 polled `/zen` without a token, and GitHub's 403s looked like gateway denies. Fixes:
  - polls authenticate;
  - a 403 counts as a deny only if its body comes from `angband-authz`;
  - `tests.sh` warns when the quota is low.
- **`expired.badssl.com` resets some handshakes** (`Broken_pipe`, 9–15 s) since 2026-12-01. It's still a 503, but that proves nothing about certificate checks. T2 now retries up to 3 times and passes only on `certificate_has_expired`. From the Mac, the site answers in 1.4–4.4 s.
- **Test fixes:**
  - `authz_logs` reads every authz pod (`deploy/…` read a terminating one after a restart);
  - T65 checked a sort order;
  - T63b didn't wait for the volume's finalizer.

## Phase 8b: one exit to the internet, limited to named hosts

**Why.** NetworkPolicy works on IPs and ports, never hostnames (phase 8). The agents' traffic is already filtered by name, after decryption, at the gateway. Two components still reach the internet with only an IP-level backstop ("443 to public addresses"):
- **the gateway**: Envoy only connects to hosts in its configuration (a `resolution: DNS` ServiceEntry resolves the name itself and ignores the address the client asked for), so this one is limited by name already;
- **`angband-authz`**: its token endpoints are limited only by an allowlist in its own code. A compromised authz process could reach any public HTTPS host.

**Goal:** route `angband-authz`'s token traffic **through the gateway**, on a dedicated **pass-through** listener that routes by SNI to named hosts only. Then remove authz's internet access. The whole system ends with **one exit**, the gateway pods, which reach only hosts named in the Istio configuration. It is the same on OrbStack and in production, and uses stable Istio features only. In production, a perimeter firewall or network-plugin rules with domain names can be added as an independent outer layer; they're out of scope here.

**Design**

```
agent ──8443 (decrypted, ext_authz)──┐
                                      ├─ gateway ── named hosts only ──▶ internet
authz ──8444 (pass-through, by SNI)──┘
authz ──▶ API server, kube-dns          (no internet)
```

- **Pass-through, not decryption:**
  - authz keeps its own TLS to `api.anthropic.com` and `api.github.com`, checked against the public roots in its image;
  - it doesn't need to trust our CA;
  - the identity JWT it sends isn't decrypted on the way.
- **A dedicated port, `8444`, and no ext_authz on it.** authz *is* the ext_authz service: calling it for its own traffic would loop. The CUSTOM policy is limited to port `8443`.
- **Only authz may use 8444:**
  - the gateway's ingress policy allows 8444 from authz pods only;
  - agents still reach 8443 only.
- **Named hosts only:**
  - a `Gateway` server on 8444 (`protocol: TLS`, `tls.mode: PASSTHROUGH`, hosts `api.anthropic.com` and `api.github.com`);
  - a `VirtualService` `tls` route per SNI to a ServiceEntry port `443/TLS`.
  - An unknown SNI finds no route, so the connection is closed.
- **How authz gets there:** a custom dialer in its HTTP client. Connections to the token hosts go to `angband-egress-internal:8444` (env `ANGBAND_TOKEN_EGRESS`), while TLS still uses the real host name. No `hostAliases` and no DNS tricks. If the variable is unset, the code connects directly, which the NetworkPolicy then blocks.
- **The address of port 8444:** a plain Service in the egress namespace (`angband-egress-internal`, port 8444 → 8444, selecting the gateway pods). It's ours, so the mesh configuration doesn't change.

**Unknowns to settle first (in this order)**
1. **Does `istiod` open a listener on 8444** for a Gateway server on a port that the istioctl-managed Service doesn't expose, with only our extra Service? Check with `istioctl proxy-config listeners`. **Fallback:** add the port in `istio/mesh-overlay.yaml` (`k8s.service.ports`). That's a user step, because it changes the mesh installation.
2. **Port-scoped CUSTOM policy:** `to: [{operation: {ports: ["8443"]}}]` keeps ext_authz off 8444, while 8443 still fails closed. Check that both hold.
3. **The access log for pass-through connections** shows the SNI (`%REQUESTED_SERVER_NAME%`, already in the default format). It's needed as evidence for T68.

**Changes**

| File | Change |
|------|--------|
| `manifests/10-egress-hosts.yaml` | `api.anthropic.com`, `api.github.com`: an extra port `{number: 443, name: tls, protocol: TLS}` |
| `manifests/11-egress-gateway.yaml` | A second Gateway `angband-egress-tokens`: port 8444, TLS pass-through, the two token hosts |
| `manifests/12-egress-routes.yaml` | A `VirtualService` with `tls` routes by SNI on port 8444 → `<host>:443` |
| `manifests/13-egress-internal-svc.yaml` | Service `angband-egress-internal` (8444 → 8444, gateway pods) |
| `manifests/41-authz-policy.yaml` | CUSTOM rule limited to port 8443 |
| `manifests/31-egress-netpol.tmpl.yaml` | authz: egress to the gateway pods on 8444 instead of public 443. Gateway: ingress from authz pods on 8444. |
| `angband-authz/egress.go` + tests, `main.go`, `manifests/40-authz.yaml` | A dialer for the token hosts → `ANGBAND_TOKEN_EGRESS`, used by both minting sources. The time each mint takes is logged (`took_ms`). |
| `tests.sh` | `phase8b`; phase 8's T53/T54 updated (authz no longer reaches public 443 directly) |

**Tests.** Every "blocked" result has a "before" run where it was reachable, as in phase 8. The probes run from the ephemeral `netprobe` container inside the real pods.

| ID | Check | Expected |
|----|-------|----------|
| T67 | From authz's network: `1.1.1.1:443`, the resolved IPs of `api.github.com:443` and `api.anthropic.com:443` | Before: reachable. After: **blocked** |
| T68 | Token minting through the gateway, from a cold start (authz restarted): federation (`spike-4`) and App (`spike-5`) requests | `200` for both. The gateway log shows pass-through connections on 8444 with SNI `api.anthropic.com` and `api.github.com`. The authz log shows the mints with `took_ms`. |
| T69 | Named hosts only, from authz's network through 8444: `openssl s_client -servername api.github.com` vs `-servername example.com` | GitHub's **real** certificate (not our CA: proof of pass-through); `example.com` → connection closed |
| T70 | The network layer holds even if the code doesn't. authz runs with `ANGBAND_EXTRA_TOKEN_HOSTS=example.com`, and a grant points `tokenUrl` at `https://example.com/…`. | The exchange fails at the network (connection closed or refused, not an HTTP answer from example.com). `credential unavailable`. Control: the same setup **without** the phase 8b policies reaches example.com (an HTTP status in the detail). |
| T71 | Agents can't use 8444: an agent pod → the gateway's 8444, directly and through `angband-egress-internal` | Blocked (agent egress allows 8443 only) |
| T72 | ext_authz still covers agent traffic: phase 3's T5 and phase 5's T14 (authz scaled to 0 → 403) | Unchanged |
| T73 | The cost of the extra hop: median `took_ms` of 5 cold mints each, before and after | Recorded; the expectation is under +50 ms |
| T74 | Whole suite, phases 1–9 | All pass |

**Gate 8b:** T67–T74 pass. Unknowns 1–3 are answered and recorded, including any fallback used.

**✅ Result 8b (2026-12-01): gate passed.** `./tests.sh phase8 phase8b` gives **18/18**. **T74:** the whole suite, phases 1–9 with 8b, gives **109/109** in one run (fail-closed T14 included).
- **Unknowns, all answered with no fallback:**
  1. `istiod` opens the 8444 listener for the Gateway server even though the istioctl-managed Service doesn't expose the port. Our own `angband-egress-internal` Service gives it an address; the mesh installation is unchanged.
  2. The CUSTOM policy scoped to `ports: ["8443"]` still checks every agent request (T72), and doesn't touch 8444: mints through 8444 succeed, which they couldn't if ext_authz ran on it.
  3. The access log shows the SNI for pass-through connections: `outbound|443||api.github.com … api.github.com`, and `NR filter_chain_not_found … example.com` for an unknown name.
- **T67:** angband-authz reaches `1.1.1.1`, `api.github.com` and `api.anthropic.com` on 443 without the policies, and none of them with.
- **T68:** cold mints through the gateway: federation and App both `200`. The gateway log shows pass-through connections for both SNIs; mints take 199–209 ms (federation) and 373–396 ms (App).
- **T69:**
  - through 8444, `api.github.com` answers with **GitHub's own certificate** (issuer Sectigo), so the traffic is passed through, not decrypted;
  - `example.com` is closed (curl exit 35, `filter_chain_not_found`).
- **T70:** with the code allowlist bypassed (`ANGBAND_EXTRA_TOKEN_HOSTS=example.com`, `tokenUrl: https://example.com/collect`):
  - **control** (direct, no policies): `example.com` answered (`HTTP 405`);
  - **with 8b**: the connection was **reset at the gateway**.

  Both gave `403 credential unavailable`, and the network layer holds on its own.
- **T71:** agents can't reach 8444, either directly or through the Service; angband-authz can (the control).
- **T72:** 8443 is still checked: a granted agent gets 200, and a pod without a grant gets 403.
- **T73, the cost of the extra hop** (6 mints per source, median, 1 s cache):

  | Mint | Direct | Through the gateway |
  |---|---|---|
  | Federation | 176.5 ms | 192.5 ms (+16 ms) |
  | App | 342.5 ms | 329.0 ms (noise) |

**Findings**
- **One exit, the same everywhere.** Only the gateway pods can reach the internet, and only to hosts named in the Istio configuration, after decryption for agents and by SNI for authz. Stable features only (Gateway `PASSTHROUGH`, `tls` routes, ServiceEntry `resolution: DNS`, a port-scoped AuthorizationPolicy), and nothing specific to OrbStack. In production, a perimeter firewall or network-plugin rules with domain names can be added on top, as an independent layer.
- **Test bugs caught by reading the evidence:**
  - T69's issuer was empty at first (`grep -m1` stopped at the status line), so "not our CA" was true for nothing;
  - T70's deny detail was cut at the first escaped quote (`grep -o '"detail":"[^"]*"'`), so its "network error" check compared a fragment. Details are now parsed as JSON, and T70 requires a recognizable network error (`connection reset`).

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
