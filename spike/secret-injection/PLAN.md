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

## Phase 4: per-run identity and grants

**Files**
- `angband-authz/identity.go` + tests: a pod informer on `angband-spike` mapping IP → (pod UID, `angband.io/run` label). Only `Running` pods are mapped; an entry is dropped when its pod is deleted. Unknown IP → deny.
- `angband-authz/grants.go` + tests: watches the ConfigMap `angband-grants` (`angband-spike-egress`) and reloads it on change. Format as in the spec:
  ```yaml
  secrets:
    GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [github.com, api.github.com], surfaces: [authorization]}
  runs:
    spike-1: [GITHUB_TOKEN]
  ```
- `manifests/42-authz-rbac.yaml`: a Role in `angband-spike` (pods: get, list, watch) and a Role in `angband-spike-egress` (configmaps `angband-grants`: get, list, watch), each bound to the `angband-authz` ServiceAccount.
- `manifests/43-grants.yaml`, plus a second agent pod `agent-spike-2` (run `spike-2`, no grant) and `agent-nolabel` (no run label).

**Tests**

| ID | Check | Expected |
|----|-------|----------|
| T5 | Rerun from `agent-spike-1` | `200` |
| T8a | T5 from `agent-spike-2` (no grant) | `403` |
| T8b | T5 from `agent-nolabel` | `403` |
| T8c | `curl https://api.github.com/zen` (no placeholder) from `agent-spike-2` | `200`. Hosts without a placeholder stay reachable, because network access is decided by the gateway's host list, not by grants. *Open question: should a run without a grant be denied completely?* |
| T9 | Remove `spike-1` from `angband-grants`, then poll T5 every second | `403` within **N s** (record N) |
| T10a | Unit test: pod deleted, then a new pod with the same IP and a different run | The old run's grant is never returned for the new pod |
| T10b | Live: delete `agent-spike-1`, check the authz log/metric | The IP is removed from the map within N s |

On OrbStack we can't force a new pod to reuse a given IP, so the IP-reuse case is covered by the unit test (T10a) plus the live check that entries are removed (T10b).

**Gate:** all pass. N for T9 and T10b recorded.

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
