# 9. Operations and production

## Setup order

**Installing on a cluster of your own? Follow [`install-guides/helm`](../../install-guides/helm/README.md).** What was done by hand on ours, step by step with its checks, is recorded in [`docs/installation.md`](../installation.md).

Since phase 1, **ArgoCD deploys Angband from git.** What stays by hand is the bootstrap and the secrets. (The spike's fully manual order is in `spike/secret-injection/README.md`.)

| # | Step | Who |
|---|------|-----|
| 1 | Check that NetworkPolicy is enforced (`spike/secret-injection/scripts/netpol-probe.sh`) | — |
| 2 | Istio: `istioctl install -f deploy/istio/overlay.yaml`, then `scripts/check-istio.sh` ([`deploy/istio/README.md`](../../deploy/istio/README.md)) | cluster admin |
| 3 | cert-manager and trust-manager (helm), then the CA: `scripts/rotate-ca.sh init`, then `scripts/check-prereqs.sh`; the rotation cron job ([`deploy/cert-manager/README.md`](../../deploy/cert-manager/README.md)) | cluster admin |
| 3b | ArgoCD, once per cluster (it may be shared with other workloads) | cluster admin |
| 3c | The monitoring: the OpenTelemetry Collector and kube-prometheus-stack (helm, [`deploy/monitoring/README.md`](../../deploy/monitoring/README.md)), or your own OTLP backend | cluster admin |
| 4 | `deploy/values/<env>.yaml`: namespaces, API server endpoint, provider hosts, image | operator, through git |
| 5 | `scripts/render-argocd.sh <env> \| kubectl apply -f -`: the AppProject `angband` and two Applications, the CRD and the chart. ArgoCD then creates the namespaces, the gateway, the routes, angband-authz and the policies | cluster admin |
| 6 | The secret store and External Secrets, then the values: `scripts/store.sh init`, `setup`, `put`, and the GitHub App's key into Transit with `import-app-key` ([`deploy/secret-store/README.md`](../../deploy/secret-store/README.md)); federation and App setup ([page 4](04-credential-sources.md)) | credential owner |
| 7 | The catalog: `scripts/render-grants.sh <env> \| kubectl apply -f -` (the template `deploy/catalog/grants.yaml`, no private ID since step 17), then each organization: its `GitHubInstallation` (`scripts/render-installation.sh --first <env> <Owner>` for the first), its `AnthropicOrganization`, linked ([page 4](04-credential-sources.md#a-catalog-with-no-organization-of-its-own)); their IDs in `~/.config/angband-catalog/<kube context>/` | credential owner |
| 8 | Who may run agents: the values' `users`, each with a namespace of their own ([page 14](14-users.md)), or RoleBindings in the shared namespace ([page 6](06-agents.md)); then agents with the CLI (`angband up <owner/repo>`) | cluster admin, then users |

Steps 6–7 need the namespaces, so they come after step 5. Until they're done, angband-authz denies everything. The gateway certificate and the agents' CA bundle need no manual step: the chart asks cert-manager and trust-manager for them.

### What is in git, what is manual

| Piece | Owner | Defined in |
|---|---|---|
| istiod, the mesh settings (access log, the `angband-authz` provider) | cluster admin, `istioctl` | `deploy/istio/overlay.yaml` |
| The egress gateway (Deployment, Services; gateway injection) | ArgoCD | `deploy/charts/angband` |
| Gateways, ServiceEntries, routes, DestinationRules | ArgoCD | the chart, generated from `providers` in the values |
| angband-authz, its RBAC and AuthorizationPolicy | ArgoCD | the chart |
| Namespaces (PSA labels), NetworkPolicies | ArgoCD | the chart |
| cert-manager, trust-manager | cluster admin, `helm` | `deploy/cert-manager/*.values.yaml` |
| The CA generations, the ClusterIssuer `angband-ca` | the rotation job (cron) | `angband-rotate-ca`, never git |
| The gateway Certificate, the CA Bundle, the rotation job's namespaced rights | ArgoCD | the chart (`pki` in the values) |
| The AgentGrant CRD | ArgoCD | `deploy/crds/` |
| OpenBao, External Secrets, the store's TLS | cluster admin, `helm` | `deploy/secret-store/` |
| The values in the store | the credential owner: `scripts/store.sh put` | the store only |
| The SecretStore, the ExternalSecret, the store-CA Bundle | ArgoCD | the chart (`secretStore` in the values) |
| The real-values Secret | External Secrets | never by hand |
| The catalog | manual | |
| Agents (StatefulSets, AgentGrants) | the control plane | never ArgoCD |

ArgoCD doesn't track the manual objects, so it never prunes them.

## Routine tasks

| Task | How |
|------|-----|
| Revoke an agent at once | `kubectl delete agentgrant <agent>` (0.1 s) |
| Extend an agent's session | `angband extend <agent>` (patches `expiresAt`) |
| Rotate a static secret | `scripts/store.sh put --env <env> <KEY> <file>`: in use within about 2 minutes, no restart |
| Rotate the GitHub App key | generate a second key on GitHub (two can be active) → `store.sh import-app-key …` (in Transit; or `store.sh put … GITHUB_APP_PRIVATE_KEY` while it's a file) → wait for `github app token minted` with the new `key` fingerprint in angband-authz's log → delete the old key on GitHub, and the new `.pem` |
| The store's pod restarted | it comes back sealed: `scripts/store.sh unseal`. Agents keep working meanwhile |
| The cluster's signing key rotated | re-upload its keys to every Anthropic organization and Google Cloud project: [below](#the-clusters-signing-key-rotated) |
| Add a provider host | add it to `providers` in `deploy/values/<env>.yaml` (`tokenEndpoint: true` if angband-authz mints tokens there); ArgoCD creates the ServiceEntry, route, DestinationRule and gateway server, and adds the host to the gateway certificate (measured: served about 4 minutes after the push). Still by hand: the catalog secret's `hosts`, the agents' `hostAliases` |
| Run tests that change managed objects | pause auto-sync first (`kubectl -n argocd patch application angband --type=merge -p '{"spec":{"syncPolicy":{"automated":null}}}'`), or self-heal undoes the changes mid-run. Afterwards, re-apply `scripts/render-argocd.sh <env>`: ArgoCD restores everything |
| Rotate the CA | automatic, by cron: `angband-rotate-ca run` every night does one step when due (every 180 days: a new CA, 2 days of overlap, the switch, then the old CA removed a day later). Check with `angband-rotate-ca status`; [`deploy/cert-manager/README.md`](../../deploy/cert-manager/README.md). A JVM build server running since before the new CA fails after the switch: restart it ([page 6](06-agents.md#trusting-the-ca-per-client)) |
| Renew the gateway certificate | automatic (cert-manager: 30 days, renewed 10 days before, a new key each time). Force one with `cmctl renew -n <egress ns> angband-mitm`; istiod serves it with no gateway restart |
| Upgrade Istio | [`deploy/istio/README.md`](../../deploy/istio/README.md), then restart the gateway so it gets the new proxy |
| Stop federation entirely | delete the federation rule in Anthropic's Console or Admin API; federated secrets become unavailable |
| Look at angband-authz | Grafana's **Angband / angband-authz** dashboard: log in as in [`deploy/monitoring/README.md`](../../deploy/monitoring/README.md) (step 4), the password read into a file, never onto the screen |
| See what is exported | logs (angband-authz's and the gateway's access logs) and metrics go over OTLP to the collector. Until a log store exists (phase 4b part 2), the collector only counts log records (`debug/logs` in its log); `kubectl logs` remains where to read them. To see records' content for a while: `--set 'config.exporters.debug/logs.verbosity=detailed'` on the collector's `helm upgrade`, then back to `basic` |

### The cluster's signing key rotated

Each Anthropic organization's federation rule trusts the cluster's public keys, uploaded inline: they never refresh
by themselves (decision 9 of [plans/anthropic-organizations.md](../../plans/anthropic-organizations.md)). After the
cluster's ServiceAccount signing key rotates, every exchange fails with an opaque `401` (the Console's
authentication history says *unknown kid*), `AngbandMintFailures` fires for `anthropic-wif`, and the
`AnthropicOrganization`s go `Refused`. A planned rotation, where the cluster serves the old and new keys together for a while: upload them **before the
new key signs**, and nothing fails.

1. `scripts/wif-rotate-jwks.sh`: the cluster's key IDs, and each issuer to upload them to: the catalog's
   (`--catalog`), then every `AnthropicOrganization` (`kubectl get anthropicorganizations`). One with the catalog's
   IDs is done with `--catalog`; one with no `wif_<name>.env` locally: its admin uploads them
   (`scripts/wif-rotate-jwks.sh --keys`, pasted in the issuer in the Console).
2. For each: `ANTHROPIC_AUTH_TOKEN=<an org:admin token of that organization> scripts/wif-rotate-jwks.sh --apply
   --catalog` (or `--apply <name>`; `WIF_ISSUER_ID` in `wif.env` or `wif_<name>.env`, in
   `~/.config/angband-catalog/<kube context>/`).
3. Check: within 10 minutes every `AnthropicOrganization` is `Valid` again (`kubectl get anthropicorganizations`);
   angband-authz's log `federated token minted`.

A `GoogleCloudProject`'s provider has the cluster's public keys too: upload them there as well, both keys together before a planned rotation:
`kubectl get --raw /openid/v1/jwks > jwks.json`, then `gcloud iam workload-identity-pools providers update-oidc <provider> --location=global
--workload-identity-pool=<pool> --project=<project> --jwk-json-path=jwks.json`. `kubectl get gcproj` says `Refused` until then.

An organization missed keeps failing alone: its GitHub organizations' federated agents and runs get no token, the
others work.

## Our images: by digest, or by tag

angband-authz, angband-controller and angband-cache are published by CI as `ghcr.io/cheleb/<image>:master` (and
`:<commit>`). Each environment chooses, **per image**, how it follows them (`plans/image-digests.md`):

| Mode | In `deploy/values/<env>.yaml` | A merge that changes the image reaches the cluster… |
|------|-------------------------------|------------------------------------------------------|
| **Digest** (OrbStack) | `<image>.image.digest: sha256:…` | through **a PR** CI opens after publishing (`bot/image-digests`, "images: pin the digests CI published"), with the old and new digest and the commits between. Merging it changes the Deployment: ArgoCD rolls it out, only once the image exists |
| **Tag** | `digest: ""` (the chart's default): `tag: master` | at the next restart, by hand, **after** CI has published (`gh run watch` on master's run, then `kubectl rollout restart`): a sync doesn't change the spec, so it restarts nothing |

- **CI builds an image only when its inputs change**: `go.mod`, `go.sum`, `images/<image>/`, and the module's
  packages its command imports (`go list -deps`; `scripts/image-changed.sh`), test files and Markdown aside. A change
  to `internal/agent` rebuilds angband-controller, not angband-authz. Every build has a new digest (its commit is a label), so a digest PR's own merge must build
  nothing. The weekly run builds all three.
- **One digest PR at most,** with every digest waiting to be merged: a later build adds to it. A digest you change on
  `master` yourself, such as a rollback, wins over the one waiting.
- **A new image is private at first.** GitHub makes a new container package private, and a cluster that pulls
  without credentials gets `denied` (ImagePullBackOff). After CI first publishes it, open the package's settings
  (`https://github.com/users/<owner>/packages/container/<image>/settings`) and change its visibility to public.
  GitHub's API can't do it. angband-logs (7g step 2b, since retired) and angband-api needed it.
- **CI compares a push with the last successful run on the branch**, not with the previous push. Only one run per
  branch may wait: a newer push replaces it, and its changes would otherwise be built by no one (#76's new Go version
  was skipped that way).
- **The bot updates only digests that are set**: pinning an image once opts it in; emptying its digest returns it to
  the tag. It writes the new digest in place of the old one, so the file's layout doesn't move.
- **One bot PR at most**, always with the latest digests. CI runs on it through a dispatch (a PR opened with
  `GITHUB_TOKEN` starts no workflow). You merge it.
- **The repository must allow it**: Settings → Actions → General → Workflow permissions, "Allow GitHub Actions to
  create and approve pull requests" (`gh api -X PUT repos/<owner>/<repo>/actions/permissions/workflow -f
  default_workflow_permissions=read -F can_approve_pull_request_reviews=true`). Without it, the `digests` job pushes
  its branch and fails on "GitHub Actions is not permitted to create or approve pull requests"; once it's set,
  re-run the job (`gh run rerun <run> --failed`). The bot's PR also starts a `pull_request` run that waits for an
  approval ("action_required"): ignore it, the dispatched run is the one whose checks count.

## Alerts

angband-authz pushes its metrics with OpenTelemetry. With the included backend ([`deploy/monitoring/`](../../deploy/monitoring/README.md)), the chart's `PrometheusRule` holds these alerts (the last two only when a provider is cached: [the artifact cache](11-artifact-cache.md)), unit-tested with promtool (`make rules`). With another backend (Datadog, …), set `telemetry.prometheusRule: false` and recreate them from this table: it doesn't depend on Prometheus.

Metric names below are as OpenTelemetry emits them; Prometheus shows them with `_` and a `_total` suffix on counters (`angband.authz.leaks` → `angband_authz_leaks_total`). Every counter is cumulative, per replica (`service.instance.id`, the pod name).

| Alert | Severity | Condition | What to do |
|---|---|---|---|
| **AngbandLeak** | critical | `angband.authz.leaks` increased in the last 5 minutes, per `secret` and `reason`. Fire at once | An agent sent a placeholder to a host, header or caller it isn't for; it was denied and nothing was forwarded. Find the agent in angband-authz's log (`"msg":"deny"`, `"leak":true`) and look at what it was doing |
| **AngbandDenyRateHigh** | warning | The share of `angband.authz.decisions` with `decision=deny` over 10 minutes is above 50 %, higher than the same share an hour before, with at least 0.05 checks/s; for 10 minutes | Break the denials down by `reason`: `no_grant` / `grant_expired` (a grant missing or expired), `grant_not_accepted` (a catalog change made grants invalid), `host_not_allowed` (an agent probing hosts) |
| **AngbandMintFailures** | warning | `angband.authz.mints` with `result=error` increased in each 5-minute window, per `source`; for 5 minutes | Requests using those secrets are denied ("credential unavailable"). The log's `token exchange` / `installation token` errors say why: a revoked or rotated key, a wrong installation, the provider down |
| **AngbandAuthzDown** | critical | No replica reported `angband.authz.up` = 1 in the last 2 minutes; for 1 minute. Replicas stopping cleanly report 0, so it fires after about 1.5 minutes when they're all stopped; after about 3 when they crashed | If no replica is serving, every agent request is denied. It also fires when metrics stop arriving (the collector or the backend down): check the pods first |
| **AngbandCacheDown** | critical | angband-cache hasn't reported `angband.cache.up` = 1 in the last 2 minutes; for 1 minute | Agents' requests to the cached hosts fail (503), so builds needing a missing dependency fail. Check the pod (`app=angband-cache`) and its volume first |
| **AngbandCacheUpstreamErrors** | warning | More than 10 % of `angband.cache.requests` have `result=error` over 10 minutes; for 10 minutes | Misses fail upstream (expired copies are still served). The log's `upstream failed` says why: Maven Central down, the pass-through listener refusing a host, a certificate |

Details that matter when recreating them:
- angband-authz creates the leak and mint-failure series at **zero** when it loads the catalog, so the first leak is an increase. A backend that only sees a series from its first non-zero value would miss it otherwise.
- `angband.authz.up` is 0 while a replica drains: during a rollout one replica reports 0 and the other 1, and the alert stays quiet.
- A restarted replica's counters start again from zero under a new `service.instance.id`: compare increases, not raw values.

## Troubleshooting

| Symptom | Likely cause |
|---------|--------------|
| Every request 403, `reason: no policy loaded` or nothing in the logs | angband-authz isn't serving: caches not synced (is the CRD installed? is the catalog valid?) |
| 403 `unknown caller` | the pod has no `angband.io/agent` label, isn't `Running` a second after it asked, is terminating, or a source NAT hides its IP |
| 403 `no grant for agent X` | no AgentGrant with that name in the pod's namespace |
| 403 `grant … not accepted (UnknownSecret)` | the grant names a secret missing from the catalog; see `kubectl get agentgrant` |
| 403 `host X not allowed` | the host isn't in the grant's `hosts` |
| 403 with `leak: true` | a placeholder on the wrong host or header, or a secret not granted |
| 403 `credential unavailable for secret X` | the value isn't loaded, the source isn't configured, or minting failed: the `detail` field in the authz log says which |
| `token exchange: HTTP 401` (federation) | the rule doesn't match: look in the Console's authentication history with the `request_id` |
| `token exchange: HTTP 400 … not a well-formed …` | a malformed ID in the federation settings |
| `installation token: HTTP 404` (GitHub) | a wrong installation ID, or the App isn't installed on the account |
| GitHub `404` on a repo the agent should see | the repo is outside the token's scope (the grant's `scopes`), or not in the App's installation |
| curl exit 35 from an agent | an unknown host: no gateway listener for that name |
| curl exit 60 from an agent | the pod doesn't trust our CA (check the per-client setting, [page 6](06-agents.md)) |
| `503 … CERTIFICATE_VERIFY_FAILED` | the upstream's certificate is bad (expired, wrong name) |
| Pods take ~30 s to stop | PID 1 ignores SIGTERM ([page 6](06-agents.md)) |
| No log records counted in the collector | `telemetry.logs` off, or no `logs: exporting OTLP` line at angband-authz's start; the gateway's: `kubectl get telemetry -n <egress ns>`, the provider in the mesh settings, and the gateway's NetworkPolicy (egress to the collector on 4317) |
| Grafana restarts, `OOMKilled` | its memory limit: Grafana 13 needs more than 256 MiB at start-up (512 MiB in the included values) |

## Limitations

| Limitation | Notes |
|------------|-------|
| The gateway pods' IP-level rule is "public 443" | Envoy only connects to configured hosts, but a compromised gateway pod could do more. Production: a perimeter firewall or network-plugin rules with domain names. |
| Data can still be sent **to** an allowed host in request bodies (a gist, a prompt) | Scoped tokens and per-agent host lists reduce this, but don't remove it. An optional deny-only body scan (`includeRequestBodyInCheck`) is possible. |
| Hosts passed through without decryption (planned for package registries) skip angband-authz | Per-agent host lists can't cover them |
| Identity by pod IP needs no source NAT between agents and the gateway | Recheck on the production network plugin |
| Upstream attribution is per service account (Anthropic) or per App (GitHub) | Per-agent attribution exists only in our logs |
| Measured on one quiet node | Recheck latency, start-up timing and IP preservation on the target cluster |
| Users are a list in the values, or sign up and wait for an admin | No quotas per user ([page 14](14-users.md#not-yet)) |
| Not tested: other harnesses (`codex`, `opencode`, `pi`, `gemini`) | `claude` and Orca are, on OrbStack (Orca: 2026-12-07, angband-orca's plan 1) |

## What changes for production

The design carries over unchanged; most of the spike's tooling doesn't:

| Spike | Production |
|-------|------------|
| `kubectl apply` by hand; `istioctl install` | **Done in phase 1:** ArgoCD and a Helm chart for Angband. Istio stays an `istioctl` prerequisite; managing it with ArgoCD is later platform work |
| A CA made with `openssl`, keys on a laptop | **Done in phase 2:** cert-manager + trust-manager, the CA rotated by a cron job. Later: the CA key in Vault PKI or a KMS |
| Real values loaded from laptop files | **Done in phase 3:** OpenBao and External Secrets. Later: the GitHub App key in the store's Transit signer (phase 4); a highly available store with cloud auto-unseal |
| angband-authz: one replica, in-memory caches, logs only | **Done in phase 4:** two replicas, a PodDisruptionBudget, a drained shutdown, one status writer. Metrics and alerts: phase 4, steps 2–3 |
| `tests.sh` in bash, against real accounts | Go end-to-end tests in CI on a disposable cluster; real accounts only in a separate stage |
| `agent.sh` in bash | **Done in phase 6:** the `angband` CLI (Go). Later: a control-plane service, so users need no Kubernetes rights; Orca |
| OrbStack facts (API server endpoint, probes through default-deny, `local-path` storage, no source NAT) | Rechecked on the target cluster and network plugin |
| `hostAliases` with the gateway's IP written into each pod | Generated by the control plane, or a DNS approach |
| — | A perimeter firewall or network-plugin domain rules, as the outer layer |
