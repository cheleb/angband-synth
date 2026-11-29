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
