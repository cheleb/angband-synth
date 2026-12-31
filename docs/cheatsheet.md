# Cheatsheet

The everyday commands, by topic. Run them from the repo root, with the right `kubectl` context. On OrbStack the
namespaces are `angband-agents` (agents) and `angband-egress` (gateway, angband-authz); the environment is
`orbstack` (`deploy/values/orbstack.yaml`). The why and the details are in [the guide](guide/README.md), mostly
[page 9, operations](guide/09-operations.md).

**Secrets never go on a command line or on the screen.** Values go from a file (mode 600) to the store; keys and
tokens the scripts create are written under `~/.config/…`, never printed.

## ArgoCD

| What | Command |
|---|---|
| Pause auto-sync (before tests that change managed objects, or self-heal undoes them mid-run) | `kubectl -n argocd patch application angband --type=merge -p '{"spec":{"syncPolicy":{"automated":null}}}'` |
| Is it paused? (empty output: paused) | `kubectl -n argocd get application angband -o jsonpath='{.spec.syncPolicy.automated}'` |
| Resume auto-sync; ArgoCD restores everything from git | `scripts/render-argocd.sh orbstack \| kubectl apply -f -` |
| Follow a branch instead of master (testing a PR) | `scripts/render-argocd.sh orbstack <branch> \| kubectl apply -f -` |
| State of the two Applications | `kubectl -n argocd get application angband angband-crds` |
| Which commit is synced, and is it healthy (compare with `git fetch && git rev-parse origin/master`) | `kubectl -n argocd get application angband -o jsonpath='{.status.sync.revision}  {.status.sync.status}  {.status.health.status}{"\n"}'` |
| Check git now instead of waiting for the next poll (about 3 minutes) | `kubectl -n argocd annotate application angband argocd.argoproj.io/refresh=normal --overwrite` |
| **Why the last sync failed** (its message) | `kubectl -n argocd get application angband -o jsonpath='{.status.operationState.phase}: {.status.operationState.message}{"\n"}'` |
| Preview what applying the AppProject and Applications would change | `scripts/render-argocd.sh orbstack \| kubectl diff -f -` |
| Apply them (ArgoCD never syncs the AppProject itself: a cluster admin applies it) | `scripts/render-argocd.sh orbstack \| kubectl apply -f -` |
| Watch the sync | `kubectl -n argocd get application angband -w` |
| Sync now: after a failed sync has used its 5 retries, ArgoCD doesn't try the same commit again by itself | `kubectl -n argocd patch application angband --type merge -p '{"operation":{"sync":{"revision":"master"}}}'` |
| **Is angband-authz (or angband-cache) running master's code?** Pinned by digest (OrbStack: [page 9](guide/09-operations.md#our-images-by-digest-or-by-tag)): it runs what the values say; a pending bot PR (`bot/image-digests`) means newer images wait for your merge. On the tag (`digest: ""`), a sync that doesn't change the spec restarts nothing, so the pods keep the image they pulled: compare the running digest with GHCR's | `kubectl -n angband-egress get pods -l app=angband-authz -o jsonpath='{range .items[*]}{.status.containerStatuses[0].imageID}{"\n"}{end}'` and `docker buildx imagetools inspect ghcr.io/cheleb/angband-authz:master` |
| On the tag: run master's code, **after** CI published it (pulls the tag again; two replicas and a disruption budget: no outage). Pinned: merge the bot's PR instead | `kubectl -n angband-egress rollout restart deploy/angband-authz` |

A new resource kind must be allowed in the AppProject (`render-argocd.sh`, applied) **before** the commit that uses
it reaches master, or the sync fails and gives up. `TestArgoCDProjectAllowsEveryKind` (test/chart) fails on a kind
the project doesn't allow.

**What happens when it isn't** (2026-12-07): the cache's PersistentVolumeClaim wasn't allowed. From #45 on, every
sync to OrbStack failed **as a whole**, with `resource :PersistentVolumeClaim is not permitted in project angband`.
Nothing merged after it was deployed, while CI and kind (Helm, not ArgoCD) stayed green. The recovery, in order:
merge the AppProject fix (#51); apply it (the `apply` row above, `diff` first); watch the sync; if it stays
`OutOfSync`, sync now. **After each merge, check the synced commit** (the row comparing with `origin/master`), not
only CI.

## Tests

| What | Command |
|---|---|
| Lint, unit and CRD tests | `make lint test` |
| Chart: lint, render and validate with every values file | `make chart` |
| Secret scan of the whole history | `make secrets` |
| Generated files and go.mod current | `make verify` |
| Alert rules (promtool) | `make rules` |
| e2e stage 1: build the kind cluster `angband-e2e` (~3 min) | `make e2e-cluster` |
| e2e stage 1: the suite (~10 min) | `make e2e` |
| e2e stage 1: some tests only | `make e2e E2E_ARGS='-run TestPhase7'` |
| e2e stage 1: one half of the suite, as CI runs it (1, 2, or web) | `make e2e E2E_ARGS="$(test/e2e/shard.sh 1)"` |
| e2e stage 1: delete the cluster | `test/e2e/setup.sh delete` |
| e2e stage 1: dump state and logs after a failure | `test/e2e/dump-logs.sh <dir>` |
| e2e stage 2, real GitHub and Anthropic on OrbStack (pause auto-sync first, resume after; it refuses to start otherwise) | `make e2e-real` |
| Is NetworkPolicy enforced on this cluster? | `spike/secret-injection/scripts/netpol-probe.sh` |

Stage 2 creates and closes an issue and a pull request in the test repo, and pushes branches it deletes again.

## Secrets (the store: OpenBao + External Secrets)

| What | Command |
|---|---|
| Sealed or not; key names stored (never values) | `scripts/store.sh status --env orbstack` |
| After the store's pod restarted (it comes back sealed; agents keep working) | `scripts/store.sh unseal` |
| Store or rotate a static value (in use within ~2 min, no restart) | `scripts/store.sh put --env orbstack <KEY> <file>` |
| The same, pasted at a prompt that doesn't echo (or piped): no file at all | `scripts/store.sh put --env orbstack <KEY> -` |
| Your Claude subscription's token, or its renewal (about yearly; [page 12](guide/12-claude-subscription.md)) | `claude setup-token`, then `scripts/store.sh put --env orbstack CLAUDE_OAUTH -` |
| Remove a value no longer used | `scripts/store.sh delete --env orbstack <KEY>` |
| Store your own personal value (`scope: user`, e.g. your Claude subscription), see when you did, delete it | `angband secrets set CLAUDE_OAUTH` (paste it; or pipe it in), `angband secrets`, `angband secrets delete CLAUDE_OAUTH` |
| Without angband-api, a user's own store token: writes their values only (a file to hand to them) | `scripts/store.sh setup-user --env <env> --user <id>` |
| The same for a user, as an admin | `scripts/store.sh put --env <env> --user <id> CLAUDE_OAUTH -` |
| Which personal values a user has | `scripts/store.sh status --env <env> --user <id>` |
| angband-api's own value, the web UI's | `scripts/store.sh put --env <env> --api GITHUB_OAUTH_CLIENT_SECRET -`, `… --web DATABASE_PASSWORD -` |
| GitHub App key into Transit (new key, or a new version: a rotation) | `scripts/store.sh import-app-key --env orbstack <file.pem>` |
| Once per cluster / per environment | `scripts/store.sh init`, then `scripts/store.sh setup --env <env> --egress-namespace <ns>` |

The unseal key, root token and writer token are in `~/.config/angband-store/<kube context>/` (mode 600).

**Rotate the GitHub App key:** generate a second key on GitHub → `import-app-key` → wait for `github app token
minted` with the new `key` fingerprint in angband-authz's log → delete the old key on GitHub, and the new `.pem`.

## Credentials and the catalog

| What | Command |
|---|---|
| Apply the catalog (no private ID since step 17) | `scripts/render-grants.sh orbstack \| kubectl apply -f -` |
| … the rollback: the catalog with its IDs (`wif.env`, `github-app.env` in `~/.config/angband-catalog/<kube context>/`) | `scripts/render-grants.sh --with-ids orbstack \| kubectl apply -f -` |
| The first organization's `GitHubInstallation` (from `github-app.env`, the catalog's Transit key), linked | `scripts/render-installation.sh --first --anthropic <name> orbstack <Owner> \| kubectl apply -f -` |
| An Anthropic organization (from `wif_<name>.env`) | `scripts/render-anthropic-organization.sh <name> \| kubectl apply -f -` |
| An Anthropic organization, as an admin (its rule trusting this cluster) | `angband organizations anthropic add <name> --organization-id … --federation-rule fdrl_…`; `remove <name>` once unlinked |
| An image agents may run, as an admin | `angband images add <image>`; `angband images` lists them; `inspect <image>` after its tag moved; `remove <image>` once no profile names it |
| A Google Cloud project, as an admin (its pool trusting this cluster) | `angband organizations google add <name> --project-id … --project-number … --pool … --provider …`; `remove <name>` once unlinked |
| … an organization's Gemini access from it, or from none | `angband organizations google <org> <name>`, `… <org> none` |
| A new repository for agents (the App's installation; nothing in Angband) | [onboard-new-repo.md](onboard-new-repo.md) |
| The cluster's signing key rotated: which Anthropic organizations to re-upload the keys to | `scripts/wif-rotate-jwks.sh` ([runbook](guide/09-operations.md#the-clusters-signing-key-rotated)) |
| … then each one (its admin's token) | `ANTHROPIC_AUTH_TOKEN=… scripts/wif-rotate-jwks.sh --apply <name>` (`--apply --catalog` for a catalog with IDs) |
| Stop federation entirely | delete the federation rule in Anthropic's Console |

**A new organization: its GitHub App**, created, installed, its key in the store, the catalog: [onboard-organization.md](onboard-organization.md).

**Give the GitHub App a new permission** (for example, Pull requests: write, so agents can open PRs). A token can
never have more than the App itself has, so the order matters: GitHub first, the catalog after.

1. **The App asks for the permission.** On GitHub, open the App's settings: *Settings → Developer settings →
   GitHub Apps → Edit* next to the App (an App owned by an organization: the organization's *Settings → Developer
   settings → GitHub Apps*). Under *Permissions & events → Repository permissions*, set *Pull requests* to
   *Read and write*, then *Save changes* at the bottom of the page.
2. **The installation accepts it.** An installed App doesn't get a new permission until the account it's installed
   on accepts it. On that account (here the organization holding `angband-spike`): *Settings → GitHub Apps*
   (under *Integrations*) → *Configure* next to the App. A banner says the App is requesting updated permissions:
   *Review request → Accept new permissions*. The owner also gets an email with the same link. Until then, tokens
   keep the old permissions.
3. **The catalog asks for it in each token.** In `deploy/catalog/grants.yaml`, add it to the
   secret's `permissions`, e.g. `GITHUB_APP_RW`: `{contents: write, pull_requests: write}`. Then apply the catalog
   (the first row of this table). angband-authz reloads it, with no restart.
4. **Check.** Run something that uses the secret (`gh pr list` in an agent), then look at angband-authz's log:
   `github app token minted` lists the token's `permissions`, which must now include `pull_requests:write`.

Done in the wrong order (the catalog before GitHub), GitHub refuses every token that secret asks for: until step 2
is done, its agents can't reach GitHub at all. If a call still fails with `Resource not accessible by integration`
after these steps, the token lacks a permission: check the `permissions` in the log against what the call needs.

## CA and certificates

| What | Command |
|---|---|
| The current CA, its key's age, the rotation stage | `scripts/rotate-ca.sh status` (or `~/bin/angband-rotate-ca status`) |
| Rotation | automatic: the nightly cron, `angband-rotate-ca run`; log in `~/.angband/rotate-ca.log` |
| Rebuild the cron binary (after updating the repo) | `go build -o ~/bin/angband-rotate-ca ./cmd/angband-rotate-ca` |
| The cron job's kubeconfig | `scripts/rotate-ca-kubeconfig.sh` (writes `~/.kube/angband-rotate-ca`) |
| Force a renewal of the gateway certificate (istiod serves it, no restart) | `cmctl renew -n angband-egress angband-mitm` |
| Check Istio, cert-manager, trust-manager and the CA | `scripts/check-prereqs.sh --egress-namespace angband-egress --agents-namespaces angband-agents` |

Details: [`deploy/cert-manager/README.md`](../deploy/cert-manager/README.md).

## Agents and grants

| What | Command |
|---|---|
| Install the CLI | `go install github.com/cheleb/angband-synth/cmd/angband@<version>` |
| The cluster is ready for agents: the defaults and the two Roles (from the chart) | `kubectl -n angband-agents get configmap angband-agents && kubectl -n angband-agents get role angband-agent-operator && kubectl -n angband-egress get role angband-agent-logs` |
| Build the agents' images on OrbStack, with claude and with Orca (before the first `up`, and for a new version) | in a clone of [angband-harnesses](https://github.com/cheleb/angband-harnesses): `git pull && docker buildx bake --load claude claude-orca` |
| Which agent image `up` will use | `kubectl -n angband-agents get configmap angband-agents -o jsonpath='{.data.config\.yaml}' \| grep -E '^(image\|imagePullPolicy):'` |
| Add a user, with a namespace of their own (cluster admin; [page 14](guide/14-users.md#adding-a-user)) | In the values' `users`: `{id: <uuidgen \| tr A-F a-f>, github: <handle>, githubId: <number>, kube: {user: <name>}}`; after the sync, angband-users makes their namespace (`kubectl get user <id>`: `Ready`); for kubectl, a kubeconfig whose context names `angband-u-<id>` |
| Who asked to join, and everyone else (an admin, [page 14](guide/14-users.md#signing-up)) | `angband users` |
| Let someone in, or not (an admin) | `angband users approve <handle>`, `angband users reject <handle>` |
| Make someone a user who hasn't asked (an admin) | `angband users add <handle>` |
| Grant a user an organization to work in, or take it back (an admin; nothing starts there without it) | `angband users organizations <handle> <organization> grant\|revoke` |
| Suspend a user: refused at once, their namespace and agents stay (an admin) | `angband users suspend <handle>`; back in: `approve`. With kubectl: `kubectl patch user <id> --type merge -p '{"spec":{"state":"suspended"}}'` |
| Each user's personal Secrets, and whether they're synced | `kubectl -n angband-user-secrets get externalsecrets` |
| The users, and whether each one's namespace and bindings are in place | `kubectl get users` (`kubectl get user <id> -o yaml`: the reason in `status.conditions`) |
| A user's ServiceAccount and kubeconfig (cluster admin; run again to renew its token) | `scripts/user-context.sh <name> <id>`, then `export KUBECONFIG=~/.kube/angband-<name>` |
| Your default Anthropic credential (a user, in your namespace) | `kubectl create configmap angband-user --from-literal=anthropic=personal` (`--anthropic` on `up` still wins) |
| Let someone run agents in the shared namespace (cluster admin) | `kubectl -n <agents ns> create rolebinding <user>-agents --role angband-agent-operator --user <user>`, and in the egress namespace `--role angband-agent-logs` |
| Start a per-repo agent (StatefulSet + workspace + grant) | `angband up <owner/repo> [--ttl 8h]` |
| The same from the web UI, and extend or stop it | the *Agents* page ([page 16](guide/16-web.md#starting-one)) |
| The same, with `claude` on your Claude subscription instead of federation ([page 12](guide/12-claude-subscription.md)) | `angband up <owner/repo> --anthropic personal` (Orca: `--profile orca --anthropic personal`) |
| Open its harness: `claude`, `agy`, or what its profile names | `angband open <agent>` |
| Run a command in it (interactive when in a terminal) | `angband exec <agent> -- <cmd…>` |
| Extend its session | `angband extend <agent> [--ttl 8h]` |
| Every agent, or one | `angband status [<agent>]` |
| Does the agent's image follow the agent image contract? ([page 10](guide/10-agent-images.md)) | `angband check <agent>` |
| What angband-authz decided for it (through angband-api: your own namespace's agents only) | `angband logs <agent> [--since 10m] [-f]` |
| Stop it (asks first) | `angband down <agent> [--keep-workspace]` |
| **An Orca agent** (the image `angband-agent-claude-orca`, built as above; the App needs `pull_requests: write`, below) | `angband up <owner/repo> --profile orca`, then `angband exec <agent> -- orca run quick_tested "<task>"` |
| Orca with the project's tests as a gate (`test` in `.orca/settings.properties`; Orca's built-in flows never run it): the PR opens only if they pass | `orca run quick_tested "<task>"` or `orca run implement_tested "<task>"` |
| A bigger workspace for a profile's agents (builds' caches; new agents only: `down`, then `up`) | `workspace: {size: 10Gi}` under `agents.profiles.<name>` in the values |
| The profiles (`Profile` objects: the chart's, from `agents.profiles`, have no `declaredBy`) | `kubectl get profiles` |
| What a profile may hold, beyond its schema (the admission policy's parameters) | `kubectl -n angband-agents get configmap angband-profiles -o yaml` |
| What the controller's runs may hold (angband-users': the chart's floor and the trigger profiles') | `kubectl -n angband-agents get configmap angband-controller-limits -o yaml` |
| Declare a profile, as an Angband admin ([page 15](guide/15-api.md#profiles-declared-by-an-admin-step-12b)) | `curl -X PUT $API/profiles/<name> -d '{"hosts":[…],"secrets":[…]}'`, or the web UI from step 12c |
| Orca's worktrees (`orca run --worktree`; Orca never removes them) | `angband exec <agent> -- git worktree list`, then `git worktree remove .orca/worktrees/<key>` and `git branch -D <branch>` |

`angband` picks the cluster as kubectl does (`--context`, `--kubeconfig`), and the namespace from `-n`, else the
context's, else `angband-agents`, the agents' namespace in every environment: no `-n` needed. A namespace set on
the context wins: unset it (`kubectl config set-context --current --namespace=`) if it still names `angband-spike`.
| Revoke an agent at once (0.1 s) | `kubectl -n angband-agents delete agentgrant <agent>` |
| Grants and whether they're accepted | `kubectl -n angband-agents get agentgrant` |

## Istio

| What | Command |
|---|---|
| Install or update the mesh (cluster admin) | `istioctl install -f deploy/istio/overlay.yaml` |
| Check it | `scripts/check-istio.sh` |
| After an upgrade, give the gateway the new proxy | `kubectl -n angband-egress rollout restart deploy/angband-egress-gateway` |

Details: [`deploy/istio/README.md`](../deploy/istio/README.md).

## Observability

| What | Command |
|---|---|
| angband-authz's log (JSON; denies: `"msg":"deny"`) | `kubectl -n angband-egress logs -l app=angband-authz --tail=100` |
| The gateway's access log | `kubectl -n angband-egress logs -l istio=angband-egress --tail=100` |
| Grafana's admin password, into a file (never on screen) | `kubectl -n monitoring get secret kube-prometheus-stack-grafana -o jsonpath='{.data.admin-password}' \| base64 -d > ~/.config/angband-monitoring/$(kubectl config current-context)/grafana-admin-password` |
| …then into the clipboard | `pbcopy < ~/.config/angband-monitoring/$(kubectl config current-context)/grafana-admin-password` |
| Prometheus / Alertmanager UIs | `kubectl -n monitoring port-forward svc/kube-prometheus-stack-prometheus 9090` / `… svc/kube-prometheus-stack-alertmanager 9093` |

Grafana's dashboard: **Angband / angband-authz**. Details: [`deploy/monitoring/README.md`](../deploy/monitoring/README.md).

## The artifact cache

Needs the Role `angband-cache-admin` ([guide page 11](guide/11-artifact-cache.md)). `P=/api/v1/namespaces/angband-egress/services/angband-cache:admin/proxy`

| What | Command |
|---|---|
| Size, entries, hits and misses | `angband cache stats` |
| What's cached under a prefix | `angband cache ls repo1.maven.org/maven2/org/scala-lang/` |
| Wipe a prefix (the next request downloads again; it asks) | `angband cache rm repo1.maven.org/maven2/org/example/` |
| Wipe everything | `angband cache rm --all` |
| The same without the CLI | `kubectl get --raw "$P/stats"`, `kubectl delete --raw "$P/entries?prefix=…"` |
| Its log (`cached`, `refused`, `upstream failed`) | `kubectl -n angband-egress logs -l app=angband-cache --tail=100` |
| Make it bigger | `cache.maxGi` (always), and `cache.size` if the storage class allows expansion: [guide page 11](guide/11-artifact-cache.md#making-it-bigger) |
| Can the volume grow in place? | `kubectl get storageclass` (column `ALLOWVOLUMEEXPANSION`; OrbStack's `local-path`: no, but it doesn't enforce the size) |

## Triggers (angband-controller: labelled issues start runs; [page 13](guide/13-triggers.md))

| What | Command |
|---|---|
| Start a run from an issue (as someone with `write`) | put the trigger label on it (OrbStack: `angband:implement` on `angband-scala`) |
| Run it again (after `angband:done`, `angband:failed`, or a refusal) | remove the outcome label, put the trigger label on again |
| Have a repository's labelled issues start runs (you're its admin on GitHub), see the declared ones, remove one | `angband repositories declare <owner/repo>`, then `angband repositories trigger <owner/repo> <label> --profile <p> -- <command> '{{.Task}}'`; `angband repositories`; `angband repositories remove <owner/repo>` |
| The same from the web UI: prepare one, put it up or down | the *Repositories* page ([page 16](guide/16-web.md#your-repositories)) |
| What's watched, with which labels, or why not | `kubectl get repositories.angband.io` (the message: `kubectl describe repository.angband.io <name>`) |
| Watch another repository, with its own triggers (an admin) | a `Repository` object ([page 13](guide/13-triggers.md#what-it-watches-repository-objects)), or `controller.repositories` in the values |
| A trigger whose runs act as the label's author, in their namespace | `runAs: labeller` (or `labeller-or-federated`) on the trigger; their subscription only with `controller.allowPersonal: true` |
| A labeller's run, from the user's own context (their namespace) | `angband runs`, `angband output <run> -f` |
| The runs, their state and exit codes | `angband runs [<run>]` |
| A run's output (stays an hour after it ends) | `angband output <run> [-f]` |
| The organization's runs (triggers with `runAs: federated`), an Angband admin | `angband runs --organization`, `angband output <run> -f --organization`, or the web UI's `/organization-runs` |
| Stop a run (its pod and grant go with it) | `angband down <run>` |
| What the controller decided | `kubectl -n angband-agents logs deploy/angband-controller` (`run started`, `refused`, `run reported`) |
| Its GitHub calls, as angband-authz saw them | `angband logs angband-controller` |
| A new controller image: pinned (OrbStack), merge the bot's PR; on the tag, restart **after** CI published it | `gh pr list --head bot/image-digests`, or `kubectl -n angband-agents rollout restart deploy/angband-controller` |
| Its grant, and whether angband-authz accepted it | `kubectl -n angband-agents get agentgrant angband-controller -o jsonpath='{.status.conditions}'` |

## The API (angband-api; [page 15](guide/15-api.md))

| To | Run |
|---|---|
| A user's GitHub account number (`users[].githubId`) | `gh api users/<handle> --jq .id` |
| Is it up, which version | `curl --cacert <angband-ca> https://<api.host>/v1/info` |
| Log in (device flow): start, approve the code on github.com/login/device, then ask for the token | `curl -X POST …/v1/login/device`, then `curl -X POST …/v1/login/device/token -H 'Content-Type: application/json' -d '{"loginId":"…"}'` |
| Whom it may impersonate | `kubectl get clusterrole angband-api-users -o yaml` (angband-users writes it) |
| Its log (logins refused, calls) | `kubectl -n angband-api logs deploy/angband-api` |
| Its configuration as it reads it (the OAuth app, defaults; the users are `kubectl get users`) | `kubectl -n angband-api get configmap angband-api -o jsonpath='{.data.config\.yaml}'` |
| The ingress gateway's address and certificate | `kubectl -n angband-ingress get svc angband-ingress`, `kubectl -n angband-ingress get certificate angband-api-tls` |
| Start an agent, each step as it happens | `curl -N -X PUT …/v1/agents/<name> -H 'Accept: text/event-stream' -H 'Content-Type: application/json' -d '{"repository":"owner/repo"}'` |
| Extend, check, delete an agent | `curl -X POST …/v1/agents/<name>/extend -d '{"ttlSeconds":7200}'`, `curl …/v1/agents/<name>/check`, `curl -X DELETE …/v1/agents/<name>` |
| A run's output, followed; stop it | `curl -N '…/v1/runs/<run>/output?follow=true'`, `curl -X DELETE …/v1/runs/<run>` |
| Change my credential choices | `curl -X PUT …/v1/me/preferences -H 'Content-Type: application/json' -d '{"credentials":{"anthropic":"personal"}}'` |
| Ask to join (not a user yet) | `angband signup --api https://<api.host> [--ca <angband-ca>]`, then wait for an admin |
| Use the CLI through the API (no kubeconfig needed) | `angband login --api https://<api.host> [--ca <angband-ca>]`, then any user command (without a login, a user command is refused); `angband logout` to forget it |
| The kubeconfig's way (an admin's, break-glass) | add `--kubeconfig <file>`, `--context <ctx>` or `-n <ns>`; `angband cache` always is |
| e2e: the API tests only | `make e2e E2E_ARGS="-run TestAPI"` (T119 reads, T120 actions); `-run TestCLILogin` (T121) |

## The web UI (angband-web; [page 16](guide/16-web.md))

| To | Run |
|---|---|
| Is it up | `curl --cacert <angband-ca> https://<web.host>/api/health` |
| Its log (logins, who approved or refused whom) | `kubectl -n angband-web logs deploy/angband-web` |
| Who asked to join | the *Requests* page, as an admin; or `kubectl -n angband-web exec deploy/angband-web-db -- psql -U angband_web -d angband_web -c 'select github, state, requested_at from registrations'` |
| Its database's password, synced from the store or not | `kubectl -n angband-web get externalsecret angband-web-db` |
| Back up its database (restore: [page 16](guide/16-web.md#the-databases-backup)) | `kubectl -n angband-web exec deploy/angband-web-db -- pg_dump -U angband_web --clean --if-exists angband_web > web.sql` |
| Move its database to a new major version of PostgreSQL | [page 16](guide/16-web.md#a-new-major-version-of-postgresql): dump, set the old folder aside, restore |
| Back up Angband's objects: users, repositories, profiles, organizations ([page 16](guide/16-web.md#the-objects-backup)) | `scripts/objects.sh export angband-objects.json`; then `restore angband-objects.json` shows what it would do, `restore --apply` does it |
| e2e: that backup (T159) | `make e2e E2E_ARGS="-run TestObjectsBackup"` |
| Sign everyone out | `kubectl -n angband-web rollout restart deploy/angband-web` |
| Its image, built here and scanned (needs a JDK, sbt, bun, osv-scanner) | `make web-content web-image web-image-vuln` |
| e2e: the profiles as objects, and declared through the API (T139, T140) | `make e2e E2E_ARGS="-run 'TestProfileObjects|TestAPIProfiles'"` |
| e2e: the profiles, for the admins, in the web UI (T141) | `make e2e E2E_ARGS="-run TestWebProfiles"` |
| e2e: the agent images, for the admins, in the web UI (T171) | `make e2e E2E_ARGS="-run TestWebImages"` |
| e2e: the web UI's tests only | `make e2e E2E_ARGS="-run TestWeb"` (T129, T131, T132, T133, T134, T135, T136, T137, T138, T141, T171) |

## When something is denied

Read `reason` in angband-authz's log, then the troubleshooting table in [page 9](guide/09-operations.md#troubleshooting):
`no grant for agent X`, `host X not allowed`, `leak: true`, `credential unavailable for secret X` (the `detail`
field says why), curl exit 35 (unknown host) or 60 (the pod doesn't trust the CA).
