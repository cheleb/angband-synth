# 9. Operations and production

## Setup order

The spike's step-by-step setup is in `spike/secret-injection/README.md`. The order matters:

| # | Step | Who |
|---|------|-----|
| 1 | Create the egress namespace; `istioctl install -f istio/mesh-overlay.yaml` (gateway + ext_authz provider + access log) | cluster admin |
| 2 | Create the agents' namespace (PSA `restricted`, no injection); install the AgentGrant CRD | cluster admin |
| 3 | Check that NetworkPolicy is enforced (`scripts/netpol-probe.sh`) | — |
| 4 | Make the CA and the gateway certificate (`ca/make-ca.sh`); load them (`scripts/load-ca.sh`: the TLS Secret in the egress namespace, the CA ConfigMap in the agents' namespace) | operator |
| 5 | Gateway routing: ServiceEntries, Gateways, VirtualServices, DestinationRules, the internal Service (`manifests/10`–`13`) | operator |
| 6 | Real values: `scripts/load-secrets.sh` (from local files, `--from-file`); federation and App setup ([page 4](04-credential-sources.md)) | credential owner |
| 7 | angband-authz: image, Deployment, ext_authz policy, RBAC (`manifests/40`–`42`) | operator |
| 8 | The catalog (`scripts/render-grants.sh \| kubectl apply -f -`) | credential owner |
| 9 | NetworkPolicies: agents' namespace (`30`), egress namespace (`scripts/render-egress-netpol.sh`) | operator |
| 10 | Agents: grants and workloads (`scripts/agent.sh up <repo>`) | control plane |

`scripts/check-prereqs.sh` checks steps 1–3 and 6 (key names only, never values).

## Routine tasks

| Task | How |
|------|-----|
| Revoke an agent at once | `kubectl delete agentgrant <agent>` (0.1 s) |
| Extend an agent's session | `scripts/agent.sh extend <repo>` (patches `expiresAt`) |
| Rotate a static secret | update the local file → `scripts/load-secrets.sh` (it restarts angband-authz) |
| Rotate the GitHub App key | generate a second key on GitHub (two can be active) → load it → restart → delete the old one on GitHub |
| The cluster's signing key rotated | `scripts/wif-rotate-jwks.sh` (re-uploads the inline JWKS to Anthropic) |
| Add a provider host | a ServiceEntry, a route and a DestinationRule; add it to the gateway certificate's names; add it to the catalog secret's `hosts` and to the agents' `hostAliases` |
| Stop federation entirely | delete the federation rule in Anthropic's Console or Admin API; federated secrets become unavailable |

## Troubleshooting

| Symptom | Likely cause |
|---------|--------------|
| Every request 403, `reason: no policy loaded` or nothing in the logs | angband-authz isn't serving: caches not synced (is the CRD installed? is the catalog valid?) |
| 403 `unknown caller` | the pod has no `angband.io/agent` label, isn't `Running` yet, or a source NAT hides its IP |
| 403 `no grant for agent X` | no AgentGrant with that name in the pod's namespace |
| 403 `grant … not accepted (UnknownSecret)` | the grant names a secret missing from the catalog; see `kubectl get agentgrant` |
| 403 `host X not allowed` | the host isn't in the grant's `hosts` |
| 403 with `leak: true` | a placeholder on the wrong host or header, or a secret not granted |
| 403 `credential unavailable for secret X` | the value isn't loaded, the source isn't configured, or minting failed: the `detail` field in the authz log says which |
| `token exchange: HTTP 401` (federation) | the rule doesn't match: look in the Console's authentication history with the `request_id` |
| `token exchange: HTTP 400 … not a well-formed …` | a malformed ID in the federation settings |
| `installation token: HTTP 404` (GitHub) | a wrong installation ID, or the App isn't installed on the account |
| GitHub `404` on a repo the agent should see | the repo is outside the token's scope (the grant's `scopes`, or the catalog ceiling) |
| curl exit 35 from an agent | an unknown host: no gateway listener for that name |
| curl exit 60 from an agent | the pod doesn't trust our CA (check the per-client setting, [page 6](06-agents.md)) |
| `503 … CERTIFICATE_VERIFY_FAILED` | the upstream's certificate is bad (expired, wrong name) |
| Pods take ~30 s to stop | PID 1 ignores SIGTERM ([page 6](06-agents.md)) |

## Limitations

| Limitation | Notes |
|------------|-------|
| The gateway pods' IP-level rule is "public 443" | Envoy only connects to configured hosts, but a compromised gateway pod could do more. Production: a perimeter firewall or network-plugin rules with domain names. |
| Data can still be sent **to** an allowed host in request bodies (a gist, a prompt) | Scoped tokens and per-agent host lists reduce this, but don't remove it. An optional deny-only body scan (`includeRequestBodyInCheck`) is possible. |
| Hosts passed through without decryption (planned for package registries) skip angband-authz | Per-agent host lists can't cover them |
| Identity by pod IP needs no source NAT between agents and the gateway | Recheck on the production network plugin |
| Upstream attribution is per service account (Anthropic) or per App (GitHub) | Per-agent attribution exists only in our logs |
| Measured on one quiet node | Recheck latency, start-up timing and IP preservation on the target cluster |
| Not tested: the JVM truststore (Orca); other harnesses (`codex`, `opencode`, `pi`, `gemini`) | — |

## What changes for production

The design carries over unchanged; most of the spike's tooling doesn't:

| Spike | Production |
|-------|------------|
| `kubectl apply` by hand; `istioctl install` | **ArgoCD**, Helm or Kustomize; Istio through its charts or operator, version-pinned |
| A CA made with `openssl`, keys on a laptop | **cert-manager + trust-manager** (the CA bundle distributed to agent namespaces) |
| Real values loaded from laptop files | A secret store (Vault, a cloud KMS); the GitHub App key in a KMS signer |
| angband-authz: one replica, in-memory caches, logs only | Several replicas (each caches its own tokens), metrics, alerts on leaks and denials, a PodDisruptionBudget |
| `tests.sh` in bash, against real accounts | Go end-to-end tests in CI on a disposable cluster; real accounts only in a separate stage |
| `agent.sh` in bash | A CLI and a control-plane service using the same AgentGrant API; later Orca |
| OrbStack facts (API server endpoint, probes through default-deny, `local-path` storage, no source NAT) | Rechecked on the target cluster and network plugin |
| `hostAliases` with the gateway's IP written into each pod | Generated by the control plane, or a DNS approach |
| — | A perimeter firewall or network-plugin domain rules, as the outer layer |
