# Installation record

What was done by hand to install Angband, in order, with the check that says each step worked. It is the raw material of
the full installation guide, now [`install-guides/helm`](../install-guides/helm/README.md): a command is marked done only once it ran on a real cluster and its check passed. What ArgoCD
deploys from git isn't here.

**For each step:** what it's for, the command, the check, and what surprised us. Write it while doing it. Never a secret, a
token or a private ID: this repository is public.

## The whole order

Parts A to F were installed on OrbStack before this record began. Their pages have the commands; the guide will have to run them
again on an empty cluster, in this order.

| Part | What | Where it's written | Recorded here |
|------|------|--------------------|---------------|
| A | Istio | [`deploy/istio`](../deploy/istio/README.md) | no |
| B | cert-manager, trust-manager, the CA and its rotation | [`deploy/cert-manager`](../deploy/cert-manager/README.md) | no |
| C | ArgoCD, the monitoring, then Angband's Applications | [page 9](guide/09-operations.md#setup-order), [`deploy/monitoring`](../deploy/monitoring/README.md) | no |
| D | The secret store, External Secrets, the values, the GitHub App's key | [`deploy/secret-store`](../deploy/secret-store/README.md), [page 4](guide/04-credential-sources.md) | no |
| E | The catalog, the users, the triggers | [page 9](guide/09-operations.md#setup-order), [page 14](guide/14-users.md), [page 13](guide/13-triggers.md#setting-it-up) | no |
| F | The API and its GitHub OAuth app | [page 15](guide/15-api.md#setting-it-up) | no |
| G | The web UI | [page 16](guide/16-web.md#setting-it-up) | **yes, below** |
| H | The repositories whose labels start runs | [page 16](guide/16-web.md#your-repositories) | **yes, below** |

## G. The web UI, on OrbStack

Started 2026-12-14. From the repository's root, on an up-to-date `master`, with `orbstack` as the kubectl context
(`kubectl config current-context`). Steps 1 to 8 come **before** the merge that turns the web UI on: ArgoCD deploys on merge.

| # | Step | State |
|---|------|-------|
| 1 | GitHub: the OAuth app's redirect URI | done 2026-12-14 |
| 2 | GitHub: a client secret, generated and stored | done 2026-12-14 |
| 3 | The namespace | done 2026-12-14 |
| 4 | trust-manager covers the namespace | done 2026-12-14 |
| 5 | The store's role for the web UI | done 2026-12-14 |
| 6 | The third External Secrets | done 2026-12-14 |
| 7 | The database's password | done 2026-12-14 |
| 8 | The prerequisites, checked together | done 2026-12-14 |
| 9 | Merge the pull request that turns it on (#160) | done 2026-12-14 |
| 10 | The deployment, checked | done 2026-12-14 |
| 11 | The first login | done 2026-12-14 |

### 1 and 2. The GitHub OAuth app

[Step by step in page 16](guide/16-web.md#the-github-oauth-app-step-by-step). The redirect URI is
`https://angband-web.k8s.orb.local/login/callback`; the secret goes into the store only.

Check: `scripts/store.sh status --env orbstack --api` lists `GITHUB_OAUTH_CLIENT_SECRET`. A wrong redirect URI or secret shows only
at the first login (step 11).

### 3. The namespace

By hand, because steps 4 and 6 need it before ArgoCD makes it. The chart adopts it, with its labels.

```sh
kubectl create namespace angband-web
```

Check: `kubectl get namespace angband-web` says `Active`.

### 4. trust-manager covers the namespace

The web UI's namespace needs the store's CA certificate, and trust-manager writes only in the namespaces it's given. The
list **replaces** the old one: a namespace left out stops being updated.

```sh
helm upgrade trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 \
  --namespace cert-manager -f deploy/cert-manager/trust-manager.values.yaml \
  --set 'app.targetNamespaces={angband-agents,angband-egress,angband-user-secrets,angband-api,angband-web}'
```

Check: the rollout ends, and the five namespaces are listed.

```sh
kubectl -n cert-manager rollout status deploy/trust-manager
helm -n cert-manager get values trust-manager
```

### 5. The store's role for the web UI

Adds a role that reads `angband/orbstack/web/` and nothing else, for step 6's External Secrets. Safe to run again.

```sh
scripts/store.sh setup --env orbstack --egress-namespace angband-egress
```

Check: it ends without an error. Step 10 proves the role works.

### 6. The third External Secrets

One release has rights on Secrets in one namespace only, so the web UI gets its own.

```sh
helm install external-secrets-web external-secrets/external-secrets --version 2.15.0 \
  --namespace external-secrets -f deploy/secret-store/external-secrets-web.values.yaml
```

Check: `kubectl -n external-secrets get pods` shows an `external-secrets-web` pod `Running` and ready.

### 7. The database's password

Random, and nobody needs to know it. Once only: PostgreSQL reads it when its volume is empty, so another `put` after step 9
locks the web UI out ([page 16](guide/16-web.md#running-it)).

```sh
openssl rand -hex 24 | scripts/store.sh put --env orbstack --web DATABASE_PASSWORD -
```

Check: `scripts/store.sh status --env orbstack --web` lists `DATABASE_PASSWORD`.

### 8. The prerequisites, checked together

```sh
scripts/check-prereqs.sh --egress-namespace angband-egress --agents-namespaces angband-agents
```

Check: no failure, and `external-secrets-web` is scoped to `angband-web`.

### 9. Merge the pull request that turns it on

`deploy/values/orbstack.yaml`: `web.enabled`, its host, its image's digest, `api.webLogin.callbackUrl`, and `api.signup` off.

Check: `kubectl -n argocd get application angband` says `Synced` and `Healthy`, at the merge's commit.

### 10. The deployment, checked

```sh
kubectl -n angband-web get externalsecret,pods
kubectl -n angband-ingress get certificate angband-web-tls
kubectl -n angband-agents get configmap angband-ca -o jsonpath='{.data.ca\.crt}' > angband-ca.crt
curl https://angband-web.k8s.orb.local/api/health

# the gateway's own certificate, past OrbStack's proxy
GATEWAY=$(kubectl -n angband-ingress get svc angband-ingress -o jsonpath='{.status.loadBalancer.ingress[0].ip}')
openssl s_client -connect $GATEWAY:443 -servername angband-web.k8s.orb.local -CAfile angband-ca.crt \
  -verify_return_error </dev/null 2>/dev/null | grep 'Verify return code'
```

Check: `SecretSynced`; both pods ready (the server may restart a few times while the database starts); the certificate `True`;
`OK`; `Verify return code: 0 (ok)`.

**Corrected 2026-12-16:** this step used `curl --cacert angband-ca.crt` to check the certificate. It proved nothing: macOS's `curl`
also accepts the CAs the Mac trusts, and what answers is
[OrbStack's proxy](guide/16-web.md#on-orbstack-two-addresses), with its own certificate.

**What we saw:** nine minutes from the merge to a server that answers, nearly all of it spent downloading the two images (about
330 and 310 MB). The database's first download was cancelled (`ErrImagePull`); Kubernetes tried again by itself. The server
restarted three times, then stayed up. Nothing to do but wait.

### 11. The first login

In a browser, `https://angband-web.k8s.orb.local`. On OrbStack there is no warning: its proxy answers with a certificate from
OrbStack's CA, which the Mac trusts.

**On another cluster**, the certificate comes from Angband's own CA, so the browser warns: accept it **for this site
only**. Adding that CA to the laptop's trusted roots also removes the warning, but nothing limits the CA to our names:
whoever got its key from the cluster could then pass for any site on that laptop.

Check: signed in with the GitHub account of a user. If not, [page 16](guide/16-web.md#when-it-doesnt-work) has the causes.

**What we saw:** it worked the first time, against the real GitHub, which the tests never call. angband-api's log has a `login` line
with the GitHub account. Not tried here yet: a second person asking to join, and an admin approving them (the e2e tests
do it, with a fake GitHub).

## H. The repositories, on OrbStack

`AngbandSpikeOrg/angband-scala` moves from `deploy/values/orbstack.yaml` to the web UI's database. On a new installation, only
*Add a repository* and *Up* are needed, with the profiles in `controller.profiles`.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | On *Repositories*, *Save it here* on `angband-scala` | it says *someone else's*, from Angband's configuration | done 2026-12-17 |
| 2 | Merge the pull request that takes it out of the values, while none of its runs is going | `kubectl get repositories.angband.io` no longer lists it | done 2026-12-17 |
| 3 | *Up* | the same command lists it again, `Watched` | done 2026-12-17 |
| 4 | Put `angband:implement` on an issue | a run starts, and is on *Runs* | done 2026-12-17 |

**What we saw:** its label started nothing for three minutes, between the merge and *Up*. Three minutes after *Up*, a label on an issue had its run; it took
two minutes, and its end was on the issue. The command was changed on the page and applied, with no commit and no deployment.

## I. Agents from the web UI, on OrbStack

Nothing to install: angband-web and angband-api's images of step 10a (#189, their digests in #191). Tried with `AngbandSpikeOrg/angband-scala`.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Log in again: angband-web restarted | the *Agents* page has *Start an agent* | done 2026-12-18 |
| 2 | *Start an agent*, profile `orca` | its page shows the steps, then *done*; angband-authz mints its GitHub token | done 2026-12-18 |
| 3 | *Stop*, *keep the workspace*, then start it again | it starts on the same workspace | done 2026-12-18 |
| 4 | *Stop*, *delete the workspace* | no volume of `angband-scala` is left (`kubectl get pvc -A`) | done 2026-12-18 |

**What we saw:** the first start took the personal credential (the user's preference), the second the federated one, chosen in the form. The agent's
page showed *denied* requests with no request in them: angband-authz's lines about the agent's pod, taken for decisions. Fixed in the next pull request.

## J. A terminal in an agent, on OrbStack

Nothing to install: angband-web's image of step 10c (#196, its digest in #197). Tried on the agent `angband-spike`.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Log in again: angband-web restarted | the agent's page has *Open claude* and *Open a shell* | done 2026-12-18 |
| 2 | *Open a shell* | bash answers in its own tab; angband-web logs `terminal angband-spike: bash, opened by …`, then `closed` | done 2026-12-18 |
| 3 | *Open claude* | claude answers; angband-api logs `exec` with status 101 | done 2026-12-18 |

**What we saw:** four terminals, all closed without a warning. In the first, claude tried to reach `platform.claude.ai`: the agent was an older one,
probably still with an old API key. Closed by hand; the next ones worked.

## K. The settings, on OrbStack

Nothing to install: angband-web's image of step 10d (#202, its digest in #203).

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Log in again: angband-web restarted | the header has *Settings* | done 2026-12-18 |
| 2 | Open *Settings* | the default credential for `anthropic`, and `CLAUDE_OAUTH` with its date if stored; angband-api logs `GET /v1/me/secrets` from `angband-web` | done 2026-12-18 |
| 3 | Store, replace or delete a value; choose another default | angband-web logs `personal secret CLAUDE_OAUTH: stored by …` (never the value); the start form opens on the default | not yet |

**What we saw:** the page, for three accounts. Nothing was stored or chosen through it yet: the logs have no `PUT` nor `DELETE`
on `/v1/me/`.

## L. The profiles as objects, on OrbStack

Step 12a (#208, its digests in #209): the chart renders `agents.profiles` as `Profile` objects, and the `angband-agents`
ConfigMap goes to format 5, with no profiles. ArgoCD doesn't manage its own AppProject: a new kind of object the chart
renders needs it applied by hand, **before** the merge on a new installation.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | `kubectl apply -f deploy/argocd/project.yaml` | `kubectl -n argocd get appproject angband -o yaml` allows `angband.io/Profile`; ArgoCD no longer says "resource angband.io:Profile is not permitted in project angband" | done 2026-12-18 |
| 2 | Merge the digests pull request (#209) right after the code's: an older image refuses a format 5 ConfigMap | angband-api, angband-controller, angband-users restarted, no error in their logs | done 2026-12-18 |
| 3 | Check the profiles | `kubectl get profiles` lists `orca` (`TRIGGERS true`) and `repo-rw`; the ConfigMap says `version: 5`; `kubectl get repositories.angband.io` still says `Watched` | done 2026-12-18 |
| 4 | Rebuild the `angband` CLI (`go install ./cmd/angband` in the repository): an older one says "upgrade angband" | `angband up` works | not yet |

**What we saw:** the merge came first, so ArgoCD refused to sync until step 1: meanwhile it applied nothing, and the old
release kept running. A minute after step 1 everything was synced, the profiles were there, angband-users watched them,
and `angband-scala` stayed `Watched`.

## M. The profiles, moved to the page, on OrbStack

Step 12c (#213, its digests in #215): *Admin → Profiles*. `orca` moves from `deploy/values/orbstack.yaml` to the page:
saved there first, then taken out of the values, then applied.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge #213 and its digests (#215) | ArgoCD Synced and Healthy at `d9371ec`; *Admin* has *Profiles* | done 2026-12-19 |
| 2 | Save `orca` on the page. #213 refused a configuration profile's name, so it was saved as `orca2`, and applied; the fix (save it, apply it later) is the pull request after #213 | `kubectl get profiles` lists `orca2`, declared by the admin | done 2026-12-19, as `orca2` |
| 3 | Once the fix is live: *Add a profile* `orca`, as the configuration's (`kubectl get profile orca -o yaml`): hosts `github.com`, `api.github.com`, `repo1.maven.org`, `repo.maven.apache.org`, `repo.scala-sbt.org`; secret `GITHUB_APP_RW`, narrowed to the repository; variables `GH_TOKEN` and `GITHUB_TOKEN`, both `ANGBAND_PH_GITHUB_APP_RW`; image `angband/orca:dev`; workspace `10Gi`; *Triggers may use it* | the page says *Angband's configuration* and offers *Apply* | done 2026-12-19, without `repo.maven.apache.org` |
| 4 | Merge the pull request that takes `orca` out of `agents.profiles` and `controller.profiles` in `deploy/values/orbstack.yaml` | ArgoCD deletes the configuration's `orca`; the page says *saved, not applied*. Until step 5, `orca` can't be started, and a labelled issue on `angband-scala` (its trigger names `orca`) starts no run: label none meanwhile | done 2026-12-19 (#218): deleted at 11:51:19 |
| 5 | *Apply* `orca` | `kubectl get profile orca` has `declaredBy`, `triggers: true`; `angband-controller-limits` still holds `angband/orca:dev` and `GITHUB_APP_RW`; a labelled issue on `angband-scala` starts a run | done 2026-12-19, 11:52:04; no run tried yet |
| 6 | *Remove*, then *Forget*, `orca2` | `kubectl get profiles` has no `orca2`; the page neither | done 2026-12-19 |

**What we saw:** `orca2` differs from the configuration's `orca`: no variables (`GH_TOKEN`, `GITHUB_TOKEN`), which
Orca's `gh` and clones need, and `api.anthropic.com` among its hosts, which a profile doesn't need (the Anthropic
credential is chosen apart). No repository's trigger names it. It was changed on the page afterwards: the variables,
and no `api.anthropic.com`.

`orca`, saved after #216 and its digests (#217), has the configuration's settings but one host:
`repo.maven.apache.org`, where Maven Central's artifacts are also downloaded from. Add it (*Change*) before step 5, or
*Apply again* after. It was added before step 4.

**Steps 4 to 6:** ArgoCD synced #218 a few minutes after the merge, and deleted the configuration's `orca` at 11:51:19.
angband-users recomputed `angband-controller-limits` at once, from the triggers' profiles left (`orca2`: same image
and secret). `orca` was applied 45 seconds later: declared by the admin, `triggers: true`, the same settings as the
configuration's. The limits went back to `profiles: orca`, and `angband-scala`, whose trigger names `orca`, was
*Watched* again at the same second (its `Ready` condition changed then). `kubectl get profiles` now lists `orca`,
declared, and `repo-rw`, the chart's default; the page has one saved row, `orca`.

**The first triggered run on the declared `orca`** (issue #22 on `angband-scala`, "Add CI check on PR", 2026-12-19):
the run started, its builds downloaded through the cache, Orca implemented the task, reviewed it and committed it. But
GitHub refused the branch, which added `.github/workflows/ci.yml`: the App has no *Workflows* permission, on purpose
([onboarding an organization](onboard-organization.md#1-what-the-app-may-do), learning 74). The workflow was written by
hand instead (angband-scala#23).

## N. No unscoped App secret, on OrbStack

Step 13c (decision 33): angband-authz refuses a grant holding a `github-app` secret without a scope (`ScopeRequired`),
unless the catalog marks the secret `installation: true`. The catalog's parser is strict: **today's angband-authz
refuses a catalog with that field**, so the catalog changes after the new image is live, not before. Between the two,
angband-api's own grant (`GITHUB_APP_CHECK`, unscoped) isn't accepted: starts and declarations answer `503` for those
minutes; running agents keep working (their grants are scoped).

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Before the merge, list the grants 13c would refuse: `kubectl get agentgrants -A -o json \| jq -r '.items[] \| (.spec.scopes // {}) as $s \| [.spec.secrets[]? \| select(startswith("GITHUB_APP_")) \| select(. as $n \| $s \| has($n) \| not)] as $u \| select($u \| length > 0) \| "\(.metadata.namespace)/\(.metadata.name): \($u \| join(","))"'` | only `angband-api/angband-api: GITHUB_APP_CHECK`, which `installation: true` covers | done 2026-12-19: only that one |
| 2 | Merge the pull request and its digests | ArgoCD Synced and Healthy; angband-authz runs the new image | done 2026-12-19: #226 and its digests (#227); angband-authz runs `sha256:c67227c2…`, 2 ready |
| 3 | At once: `scripts/render-grants.sh orbstack \| kubectl apply -f -` (the catalog with `installation: true` on `GITHUB_APP_CHECK`) | `kubectl -n angband-api get agentgrant angband-api -o jsonpath='{.status.conditions[0].reason}'` is `Valid`; `angband up` on a repository works | done 2026-12-19: `Valid` ("all secrets known, scopes within their ceilings"); `angband up` not tried yet |
| 4 | The list of step 1 again | empty but for `angband-api/angband-api` | done 2026-12-19: only `angband-api/angband-api`; every grant `Valid` but `world-of-scala-app`, refused since 2026-12-18 (`ScopeNotAllowed`: its repository is outside `GITHUB_APP_RW`'s ceiling, the list 13d drops) and expired |

## O. The catalog without its lists, on OrbStack

Step 13d (decision 33): the catalog's `repositories` lists go, so **the App's installation becomes the only list**: any
repository in it can get an agent from someone with access to it on GitHub. No new code is needed for this:
angband-authz has always read no list as the whole installation. **Rolling back** is putting the lists back in the
catalog and applying it again.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | On GitHub, the organization's *Settings*, *GitHub Apps*, *Configure* next to Angband's App: see which repositories it has. *Only select repositories* or *All repositories* is the organization's choice, not Angband's | the installation holds what agents may reach from now on (today's catalog had `angband-spike`, `angband-spike-other`, `angband-scala`) | |
| 2 | Merge the pull request and its digests | ArgoCD Synced and Healthy | |
| 3 | `scripts/render-grants.sh orbstack \| kubectl apply -f -` | `kubectl -n angband-egress get cm angband-grants -o jsonpath='{.data.grants\.yaml}' \| grep -c 'repositories:'` is `0`; every grant `Accepted=True` (`kubectl get agentgrants -A`) | |
| 4 | `angband up` on a repository of the installation, from the web UI or the CLI | the agent starts; `angband exec <agent> -- git ls-remote origin` works | |

## P. The organization's Claude access, by grant, on OrbStack

Step 15 ([plans/several-organizations.md](../plans/several-organizations.md)): 15a lets an admin grant a user the
organization's Claude access (`federated`) per GitHub organization; 15b makes it required. **The grants come first**,
so 15b changes nothing for today's users. **Rolling back** 15b is its pull request reverted (the grants stay, unread).

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | After 15a is live: for each user who starts agents or puts trigger labels on, `angband users federated <handle> AngbandSpikeOrg both` (or the web UI's *Admin*, *Users*) | `angband users`: their `FEDERATED` is `angbandspikeorg(agents,runs)` | done: `cheleb`, `nullclaw-cheleb`, `AngbandSpike` have `angbandspikeorg(agents,runs)` (checked 2026-12-20) |
| 2 | Merge 15b and its digests | ArgoCD Synced and Healthy; `kubectl auth can-i list users.angband.io --as system:serviceaccount:angband-egress:angband-authz` is `yes` | done 2026-12-20: Synced and Healthy; `can-i` is `yes` |
| 3 | The running agents: `kubectl get agentgrants -A -o custom-columns=NS:.metadata.namespace,NAME:.metadata.name,REASON:.status.conditions[0].reason`. A grant from before 15b, in a user's namespace with `ANTHROPIC_FEDERATED`, names no repository: `angband extend <agent> --ttl 8h` adds it | every grant `Valid` (but those already refused for another reason) | done 2026-12-20: every grant `Valid` but `world-of-scala-app` (nullclaw-cheleb): `FederatedNotGranted`, a grant from before 15b with no repository, expired 2026-12-18, so `extend` can't help: delete or start the agent again |
| 4 | A user without the grant tries `federated`: an admin takes one user's grant back (`... none`), that user runs `angband up <repo>`, then gets it back (`... both`) | refused before anything is made, with what to do; after, `up` works | not tried |

## Q. A person's own subscription by default, every run its labeller's, on OrbStack

Step 15d ([plans/several-organizations.md](../plans/several-organizations.md)): `agents.credentials.anthropic.default`
becomes `personal` (the user's own subscription), and every triggered run is its labeller's, in their namespace
(`runAs: federated` now means the labeller on the organization's access, if granted for runs). **The chart keeps
`controller.allowPersonal: false`**: until the subscription's terms are confirmed (decision 7 of
[plans/claude-subscription.md](../plans/claude-subscription.md)), a run on a subscription is refused, with what to do.
**Rolling back** is `agents.credentials.anthropic.default: federated` in `deploy/values/orbstack.yaml` (agents), and
15d's pull request reverted (runs as no one).

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Before merging: part P's grants are in place (`angband users`: `angbandspikeorg(agents,runs)` for whoever starts agents or puts labels on). For each of them who wants the organization's access by default: `kubectl -n angband-u-<id> create configmap angband-user --from-literal=anthropic=federated` (theirs to do, in their namespace). Or, once the terms are read and allow it, `controller.allowPersonal: true` in `deploy/values/orbstack.yaml` | the ConfigMaps exist, or the value is set | done 2026-12-20: `nullclaw-cheleb` prefers `federated`; `cheleb` prefers `personal` (so, with `allowPersonal` off, their labels are refused); `AngbandSpike` has none (the default, `personal`); `allowPersonal` not set |
| 2 | Merge 15d and its digests | ArgoCD Synced and Healthy; `kubectl -n angband-agents get cm angband-controller -o yaml` has no `credentials`; `kubectl get repositories.angband.io -o custom-columns=NAME:.metadata.name,RUNAS:.spec.triggers[*].runAs` | done 2026-12-20: #240 and its digests (#241); Synced and Healthy; no `credentials`; `angbandspikeorg.angband-scala` is `labeller` |
| 3 | An agent with no `--anthropic`: `angband up <repo>` by a user with no preference | its grant holds `CLAUDE_OAUTH` (their stored subscription), or the refusal says `angband secrets set CLAUDE_OAUTH`; with the preference of step 1, `ANTHROPIC_FEDERATED` | not tried |
| 4 | A labelled run on `angband-scala` (orca) | "Started run … as @<handle>, in their namespace"; its Job in `angband-u-<id>`, not `angband-agents`; or, on a subscription with `allowPersonal` off, refused with what to do | done 2026-12-20, on a subscription (after step 5): `cheleb`'s label on issue 24 started `angband-scala-2tu1v` in their namespace, its grant `Valid` with `GITHUB_APP_RW` and `CLAUDE_OAUTH`. Before step 5 it was refused, the comment saying only `(controller.allowPersonal)`: it now says what to do (#244) |
| 5 | Once the terms are read and allow it: `controller.allowPersonal: true` in `deploy/values/orbstack.yaml`, merged; then, until the controller restarts on a new configuration by itself (#244), `kubectl -n angband-agents rollout restart deployment/angband-controller` | `kubectl -n angband-agents get cm angband-controller -o yaml` has `allowPersonal: true`; the controller's pod started after it changed (`kubectl -n angband-agents get pods -o custom-columns=NAME:.metadata.name,START:.status.startTime`); a label by someone on their subscription starts a run | done 2026-12-20: #243; the ConfigMap changed at 20:50 UTC while the pod, started at 20:03, kept `false` until restarted by hand at 21:03 |

## R. angband-authz understands organizations, on OrbStack

Step 14a ([plans/several-organizations.md](../plans/several-organizations.md)): the `GitHubInstallation` CRD, which
angband-authz reads and checks, and scopes that may name `owner/repo`. **With no `GitHubInstallation` and no `owner` in
the catalog, nothing changes**: a short name still means the catalog's installation. The catalog's `owner` comes after
14b and 14c are live (this plan's *On OrbStack*), and a second organization with 14d. **Rolling back** is the pull
request reverted (the CRD stays, unused).

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge 14a and its digests | ArgoCD Synced and Healthy (`angband-crds` too); `kubectl get crd githubinstallations.angband.io`; `kubectl auth can-i watch githubinstallations.angband.io --as system:serviceaccount:angband-egress:angband-authz` is `yes`; angband-authz's log has `caches synced, serving` | done (checked 2026-12-21): Synced and Healthy, the CRD there, `can-i` `yes`, `caches synced, serving` |
| 2 | Nothing else | every grant as before (`kubectl get agentgrants -A`); an agent's GitHub call works; `kubectl get ghi` is empty | checked 2026-12-21: every grant `Valid` but `world-of-scala-app` (part P step 3); `ghi` empty; an agent's GitHub call not tried |
| 3 | Before 14d (part U): `scripts/store.sh setup --env orbstack --egress-namespace angband-egress` again, so angband-authz may sign with `github-app-orbstack_*` keys | `scripts/store.sh status` | |

## S. Angband writes full names, on OrbStack

Step 14b ([plans/several-organizations.md](../plans/several-organizations.md)): `up`, `extend`, angband-users and the
controller write `owner/repo` in scopes when an installation names the owner. **OrbStack's catalog names no `owner`,
so nothing changes** until it does, after 14c. **Rolling back** is the pull request reverted; with an `owner` in the
catalog, the `owner` taken out first (the writers go back to short names).

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge 14b and its digests | ArgoCD Synced and Healthy; `kubectl auth can-i list githubinstallations.angband.io --as system:serviceaccount:angband-api:angband-api` and `--as system:serviceaccount:angband-egress:angband-users` are `yes` | done (checked 2026-12-21): both `yes` |
| 2 | Nothing else | `kubectl -n angband-agents get agentgrant angband-controller -o jsonpath='{.spec.scopes}'` and `kubectl -n angband-agents get cm angband-controller-repositories -o jsonpath='{.data.repos}'` still hold short names; every `Repository` `Watched`; an `up` and a label work as before | checked 2026-12-21: the grant's scope `[angband-scala]`, the list `angband-scala`, `angbandspikeorg.angband-scala` `Watched`; an `up` and a label not tried |
| 3 | After 14c, as part U step 2: the catalog's `owner: AngbandSpikeOrg` (`GH_APP_OWNER` in `github-app.env`, from 14d), then `scripts/render-grants.sh orbstack \| kubectl apply -f -` | within 10 minutes, the list and the controller's grant hold `AngbandSpikeOrg/…`; a new agent's grant too; `angband extend` rewrites an older one | |

## T. angband-api and the controller ask the right installation, on OrbStack

Step 14c ([plans/several-organizations.md](../plans/several-organizations.md)): each organization's calls to GitHub go
through its own installation. **With no `GitHubInstallation`, nothing changes**: every call uses the plain
placeholders, as before. **Rolling back** is the pull request reverted.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge 14c and its digests | ArgoCD Synced and Healthy | done 2026-12-21: #251 and its digests (#252); Synced and Healthy, angband-api and the controller restarted at 14:05 UTC |
| 2 | Nothing else | an `up` works; a label starts a run; every `Repository` `Watched`; the controller's log has no `isn't installed` | checked 2026-12-21: `Watched`, no `isn't installed`, the controller watching `AngbandSpikeOrg/angband-scala`; an `up` and a label not tried |
| 3 | Part S step 3: the catalog's `owner` (then 14d) | as there | |

## U. A second organization, by hand, on OrbStack

Step 14d ([plans/several-organizations.md](../plans/several-organizations.md)): another organization is its own App,
its key in Transit, and a `GitHubInstallation`
([onboard-organization.md, another organization](onboard-organization.md#another-organization)). No new image.
Below, `<Other>` is the second organization's login, `<other>` lower-cased. **Rolling back** is `kubectl delete ghi
<other>` (its grants stop being accepted), then the catalog's `owner` taken out (writers go back to short names).

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Part R step 3: `scripts/store.sh setup --env orbstack --egress-namespace angband-egress` again | `scripts/store.sh status` || done 2026-12-21 (your run; WorldOfScala's key then signed, step 5) |
| 2 | Part S step 3, the catalog's `owner`: `GH_APP_OWNER=AngbandSpikeOrg` in `~/.config/angband-catalog/orbstack/github-app.env`, then `scripts/render-grants.sh orbstack \| kubectl apply -f -` | `kubectl -n angband-egress get cm angband-grants -o jsonpath='{.data.grants\.yaml}' \| grep -c 'owner: AngbandSpikeOrg'` is `4`; within 10 minutes, `kubectl -n angband-agents get agentgrant angband-controller -o jsonpath='{.spec.scopes}'` holds `AngbandSpikeOrg/angband-scala`, the controller's log `watching` it, the `Repository` still `Watched`; a new agent's grant holds `AngbandSpikeOrg/…`; `angband extend` rewrites an older one || done 2026-12-21: `4`; the controller's grant `[AngbandSpikeOrg/angband-scala]`, `Valid`; the list `AngbandSpikeOrg/angband-scala`; the `Repository` `Watched`, the controller's log with no error; `angband extend angband-spike` rewrote its grant's `angband-spike` to `AngbandSpikeOrg/angband-spike`; a new agent's grant not tried |
| 3 | On GitHub: a second test organization, `<Other>`; a repository named `angband-spike` in it (the name `AngbandSpikeOrg` has too); its App, **Only on this account**, the permissions of onboard-organization.md step 1, installed on that repository. Its Client ID, installation ID, and a private key | the repository's *Settings*, *GitHub Apps*, lists the App | |
| 4 | `scripts/store.sh import-app-key --env orbstack --owner <Other> <its .pem>` | it prints `github-app-orbstack_<other>` and a fingerprint; `scripts/store.sh status` | done 2026-12-21: `<Other>` is `WorldOfScala`; `github-app-orbstack_worldofscala`, a new key, version 1, rsa-2048, fingerprint `8080e58edee97f42` |
| 5 | `~/.config/angband-catalog/orbstack/github-app_<other>.env` (mode 600): `GH_APP_CLIENT_ID=…`, `GH_APP_INSTALLATION_ID=…`; then `scripts/render-installation.sh orbstack <Other> \| kubectl apply -f -` | `kubectl get ghi <other> -o jsonpath='{.status.conditions[0].reason}'` is `Valid` || done 2026-12-21: `worldofscala`, owner `WorldOfScala`, key `github-app-orbstack_worldofscala`, `Valid` ("installation … of the App … is WorldOfScala's") |
| 6 | For each user who uses the organization's Claude access there: `angband users federated <handle> <Other> both` | `angband users`: `<other>(agents,runs)` too || done 2026-12-21: `cheleb`, `worldofscala(agents,runs)` (by kubeconfig, `--context orbstack`: the CLI wasn't logged in; `<handle>` typed as is is a shell redirect) |
| 7 | `angband up <Other>/angband-spike --name spike-other` and `angband up AngbandSpikeOrg/angband-spike` | each grant holds its full name; `angband exec spike-other -- gh api repos/<Other>/angband-spike --jq .full_name` works, `… repos/AngbandSpikeOrg/angband-spike` is `404`, and the reverse from the other agent || done 2026-12-21: `cheleb`'s agent `lopoe` on `WorldOfScala/angband-spike` (private): its token's `/installation/repositories` is that one only. It also reads `AngbandSpikeOrg/angband-spike`, which is **public**: GitHub serves public data to any token, so this proves nothing; the private side is the test. `angband-spike` (extended, see step 2) gets `404` on `WorldOfScala/angband-spike`. Before `extend`, its expired grant was refused by angband-authz in plain text, which `gh` misread as JSON (`invalid character 'a'`) |
| 8 | A repository of `<Other>` declared from the web UI, with a trigger; a label on an issue in each organization | each `Repository` `Watched`; each label starts a run, in its labeller's namespace, its grant holding its full name || partly 2026-12-21: `worldofscala.angband-spike` `Watched`; the controller's grant `Valid` on both full names, polling with 120 calls an hour; `cheleb`'s label on issue 1 started `angband-spike-hfoyt` in their namespace, failed: the repository was empty (Orca needs a commit), then `angband-spike-2b9hi`, `angband:done`; its grant `WorldOfScala/angband-spike`, minted with key `8080e58edee97f42` (step 4). On `AngbandSpikeOrg`'s side, a label since the owner not tried (the last, `angband-scala-jnjl2`, at 14:20 UTC) |
| 9 | Clean up whenever: the agents down; keep `<Other>` for 14e, or `kubectl delete ghi <other>`, the key and the App || done 2026-12-23: `WorldOfScala` kept, on purpose (onboarded, linked to `cheleb`: its `GitHubInstallation`, key and App stay); `y-check` down (its grant expired 2026-12-22); `angband-spike` and `lopoe` stopped too (their workspace volumes kept); part Q's leftover grant `world-of-scala-app` deleted by hand (expired 2026-12-18, a short name, `FederatedNotGranted`): only the controller's and angband-api's grants left, both `Valid`; both installations `Valid` |

## V. An organization onboarded through angband-api, on OrbStack

Step 14e1 ([plans/several-organizations.md](../plans/several-organizations.md)): an admin onboards an organization
with GitHub's App manifest flow, from the CLI until the web UI's page (14e2)
([onboard-organization.md, through angband-api](onboard-organization.md#through-angband-api)). New angband-api and
fake images; the API's part is off until step 2. Below, `<Third>` is a third test organization, `<third>`
lower-cased. **Rolling back** is `api.organizations.enabled: false`; an object already made stays, as one made by
hand.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | After the PR and its digests are synced: `scripts/store.sh setup --env orbstack --egress-namespace angband-egress` again, for angband-api's new rule | `bao policy read angband-orbstack-api` (root token) holds `transit/keys/+/import` and `transit/wrapping_key` | done 2026-12-21: the import below worked, so angband-api's role had the rule (the policy itself not read: root token) |
| 2 | `api.organizations.enabled: true` in `deploy/values/orbstack.yaml` (a PR), synced; rebuild the CLI (`go install ./cmd/angband`) | angband-api's env has `ANGBAND_STORE_ENV=orbstack` and `ANGBAND_HOMEPAGE`; `kubectl get validatingadmissionpolicy angband-api-installations`; `angband organizations` lists `AngbandSpikeOrg` (not managed) and `worldofscala` (not managed), both `ready` | done 2026-12-21 after #258 (#257's dotted key was ignored, learning 91): the policy there; `ANGBAND_STORE_ENV=orbstack`, `ANGBAND_HOMEPAGE=https://angband-web.k8s.orb.local`; the list answers `200` |
| 3 | On GitHub: a third test organization, `<Third>`, with a private repository (a first commit in it). Then `angband organizations add <Third>`, and the page it prints opened in a browser signed in to GitHub as `<Third>`'s owner: *Create GitHub App*, then install it on that repository | the command ends with `<third>: ready`; `kubectl get ghi <third>` `Valid`, labelled `angband.io/created-by=angband-api`, its key `github-app-orbstack_<third>`; angband-api's log `organization: App kept` with the same fingerprint as angband-authz's next `github app token minted`; no `.pem` anywhere | done 2026-12-21: `<Third>` is `metabookmarks`. Started 22:34:53 (App `angband-metabookmarks`); the App kept 22:36:07, client ID `Iv23li…`, key `github-app-orbstack_metabookmarks`, fingerprint `88a5889783b50127`; the object first `NotInstalled`, then installation set 22:36:15 and `True/Valid` 0.4 s later ("installation … is metabookmarks's"), angband-authz's accepted list `[metabookmarks worldofscala]`. Under 2 minutes from start to ready, no `.pem` downloaded |
| 4 | `angband up <Third>/<repo>` (after `angband users federated <handle> <Third> both`, or with your subscription) | `angband exec <agent> -- gh api /installation/repositories --jq '.repositories[].full_name'` is `<Third>/<repo>` only | not tried (no agent on it before its removal) |
| 5 | Refusals: `angband organizations remove WorldOfScala --yes`; `angband organizations add WorldOfScala` | `409`, "wasn't onboarded here"; `409`, "Angband knows worldofscala already" | not tried |
| 6 | Remove it: the agent down; `angband organizations remove <Third> --yes`; `scripts/store.sh delete-app-key --env orbstack --owner <Third>`; the App deleted on GitHub (its *Advanced* settings) | `kubectl get ghi` without `<third>`; `delete-app-key` prints `transit/keys/github-app-orbstack_<third>: deleted` | done 2026-12-21: removed 22:37:55 (`204`), angband-authz dropped it at once; `kubectl get ghi`: `worldofscala` only; `scripts/store.sh delete-app-key --env orbstack --owner metabookmarks`: `transit/keys/github-app-orbstack_metabookmarks: deleted, with all its versions`; the App `angband-metabookmarks` deleted on GitHub (your word, 2026-12-22) |

## W. An organization onboarded from the web UI, on OrbStack

Step 14e2 ([plans/several-organizations.md](../plans/several-organizations.md)): the web UI's *Organizations* page
([page 16](guide/16-web.md#the-organizations-for-the-admins)). A new angband-web image only; `api.organizations` is on
since part V. Below, `<Fourth>` is a test organization Angband isn't in (`metabookmarks` again will do, its App and key
deleted in part V), `<fourth>` lower-cased.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | After the PR and its digests are synced: the web UI, *Admin*, **Organizations** | the list: `angbandspikeorg` (configured) and `worldofscala`, both `ready` | done 2026-12-22: the page listed them (`GET /v1/organizations` `200`); `kubectl get ghi`: `worldofscala` (`True/Valid`), `AngbandSpikeOrg` being the catalog's |
| 2 | *Onboard an organization*: `<Fourth>`, then *Continue on GitHub*, in a browser signed in to GitHub as `<Fourth>`'s owner; *Create GitHub App*, then install it on one repository | the page ends with `<fourth>: ready`; `kubectl get ghi <fourth>` `Valid`; the browser's console has no policy violation; no `.pem` anywhere | done 2026-12-22 with `<Fourth>` = `metabookmarks`, after #268 (the first try showed the app's "Page not found": its router took the link, learning 95). Started 07:13:57 (App `angband-metabookmarks`, the onboard page served by the web UI); the App kept 07:14:46 through the page (client ID `Iv23li…`, key `github-app-orbstack_metabookmarks`, fingerprint `b591e53076cfaf54`), `NotInstalled`; installation `195962096` set 07:14:53 through the page, `True/Valid` 0.37 s later. Under a minute, no `.pem`. The console not looked at |
| 3 | *Remove* `<fourth>` from the page; `scripts/store.sh delete-app-key --env orbstack --owner <Fourth>`; the App deleted on GitHub | `kubectl get ghi` without `<fourth>`; `delete-app-key` prints `deleted`, and run again says it isn't there | removed from the page 07:18:12 (`204`), angband-authz dropped it at once; `kubectl get ghi`: `worldofscala` only. `delete-app-key`: deleted, then `store: transit/keys/github-app-orbstack_metabookmarks: not found` (its existence check works, the question of part V settled). the App `angband-metabookmarks` deleted on GitHub (your word, 2026-12-22) |

## X. Anthropic organizations as objects, on OrbStack

Step 16a ([plans/anthropic-organizations.md](../plans/anthropic-organizations.md)): the `AnthropicOrganization` CRD,
checked by angband-authz ([page 4](guide/04-credential-sources.md#more-anthropic-organizations)). A new angband-authz
image and a CRD; nothing reads a link until 16b. Below, `<main>` is Angband's name for today's Anthropic organization
(the catalog's, `wif.env`), a DNS label such as `main`. **Rolling back:** delete the objects; the CRD can stay.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | After the PR and its digests are synced (ArgoCD's CRDs application, then angband-authz) | `kubectl get crd anthropicorganizations.angband.io`; angband-authz's pods ready (they wait for the CRD) | Done 2026-12-22: the CRD and both angband-authz pods ready |
| 2 | `scripts/render-anthropic-organization.sh --catalog <main> \| kubectl apply -f -` (the IDs from `wif.env`, never in git) | `kubectl get anthorg <main>`: `True`, `Valid`, within seconds; angband-authz's log `anthropicorganization status` | Done with `<main>` = `cheleb`: `True`, `Valid` (the token exchanged with the catalog's rule), logged by angband-authz |
| 3 | Before 16b: link the second GitHub organization to it, `kubectl patch ghi worldofscala --type merge -p '{"spec":{"anthropic":"<main>"}}'` | `kubectl get ghi worldofscala -o jsonpath='{.spec.anthropic}'` is `<main>`, still `Valid`; its federated agents unchanged (nothing reads the link yet) | Done: `worldofscala` links `cheleb`, still `True`, `Valid` |

## Y. Tokens from the repository's Anthropic organization, on OrbStack

Step 16b ([plans/anthropic-organizations.md](../plans/anthropic-organizations.md)): angband-authz takes a federated
grant's Anthropic organization from its repository's owner ([page 4](guide/04-credential-sources.md#more-anthropic-organizations)):
the catalog's for `AngbandSpikeOrg`, `cheleb` for `WorldOfScala` (linked in part X). A new angband-authz image only.
**Rolling back:** the previous image; every organization spends the catalog's again.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Before syncing: every GitHub organization with federated agents is linked (part X) | `kubectl get ghi -o custom-columns=NAME:.metadata.name,ANTHROPIC:.spec.anthropic`: none empty | Done 2026-12-22: `worldofscala` links `cheleb` (`True`, `Valid`) |
| 2 | After the PR and its digests are synced (angband-authz) | `kubectl get agentgrants -A -o custom-columns=NS:.metadata.namespace,NAME:.metadata.name,REASON:.status.conditions[0].reason`: no `NoAnthropicOrganization`; angband-authz's log `anthropic organizations changed` with `cheleb` | Done: the #276 digest running, both replicas logged `cheleb`; no `NoAnthropicOrganization` (`world-of-scala-app` still `FederatedNotGranted`, part Q's leftover) |
| 3 | An agent with `federated` on a `WorldOfScala` repository (`angband up WorldOfScala/<repo> --anthropic federated`), and `claude -p hi` in it | it answers; angband-authz's log `federated token minted` for `ANTHROPIC_FEDERATED`; the usage in the Anthropic organization's console | Done: `y-check` on `WorldOfScala/angband-spike`, its grant `Valid`; `federated token minted` for `ANTHROPIC_FEDERATED`, then `allow` of `POST /v1/messages` with it; `claude` answered. The console not checked: `cheleb` has the catalog's IDs, so it looks as before |

## Z. Anthropic links from the API and the web UI, on OrbStack

Step 16c ([plans/anthropic-organizations.md](../plans/anthropic-organizations.md)): an admin links an organization to
an Anthropic organization from the CLI or the web UI ([page 4](guide/04-credential-sources.md#more-anthropic-organizations)).
New angband-api and angband-web images, and the chart's admission policy and angband-api's right to list
`anthropicorganizations`. **Rolling back:** the previous images and chart; links written stay.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | After the PR and its digests are synced | `angband organizations`: `AngbandSpikeOrg` *the configuration's*, `WorldOfScala` `cheleb (ready)`; `angband organizations anthropic`: `cheleb ready` | Done 2026-12-22: the #279 digests running; both lists as expected; the admission policy has `linkOnly`; angband-api may list `anthropicorganizations`; linking `AngbandSpikeOrg` refused (`409`) |
| 2 | Web UI, *Admin*, *Organizations*: `WorldOfScala`, *Its Anthropic organization* `none`, **Unlink**; then `cheleb`, **Link** | each shows at once; meanwhile `angband up WorldOfScala/angband-spike --anthropic federated` is refused, *linked to no Anthropic organization*, in words | Done: unlinked from the web UI (angband-api logged it, `anthropic` empty); the `up` in between changed nothing (`angband-spike`'s grant and pod as before: a refusal comes as an `error` event in a `200` stream) |
| 3 | `angband organizations anthropic WorldOfScala cheleb` (if not linked again) | `kubectl get ghi worldofscala -o jsonpath='{.spec.anthropic}'` is `cheleb`; a federated agent there works (part Y) | Done: linked again from the CLI; `.spec.anthropic` is `cheleb`; `angband organizations` shows `cheleb (ready)` |

## AA. Organizations without the catalog's, on OrbStack

Step 17 ([plans/catalog-free-organizations.md](../plans/catalog-free-organizations.md)): `AngbandSpikeOrg` becomes a
`GitHubInstallation` like `WorldOfScala`, linked to `cheleb`, and the catalog loses its installation and its Anthropic
IDs ([page 4](guide/04-credential-sources.md#a-catalog-with-no-organization-of-its-own)). Same App, same installation,
same Transit key (`github-app-orbstack`): nothing changes on GitHub or in the Anthropic Console. The images are 17a to
17c's (#285, #287, #289 and their digests). **Rolling back:** `scripts/render-grants.sh --with-ids orbstack |
kubectl apply -f -`, then `kubectl delete ghi angbandspikeorg`: the state before step 2.

| # | Step | Check | State |
|---|------|-------|-------|
| 0 | Any time: the shared namespace's spike leftovers, `kubectl -n angband-agents delete agentgrant spike-1 spike-3 spike-4 spike-5 spike-6` and `kubectl -n angband-agents delete pod agent-nolabel` | `kubectl -n angband-agents get agentgrants`: `angband-controller` and the runs' only | done 2026-12-22: the shared namespace holds `angband-controller`'s grant only, `agent-nolabel` gone |
| 1 | After 17a to 17c and their digests are synced | nothing changes: `angband organizations` shows `AngbandSpikeOrg` with *the catalog's own installation, and the catalog's Anthropic organization* (17b's wording), `WorldOfScala` `cheleb (ready)`; agents and runs as before | not checked apart: the #290 digests running (angband-authz, angband-api, angband-users, the controller, as pinned) before step 2 |
| 2 | In one apply, the catalog without its installation and IDs, and `AngbandSpikeOrg`'s object: `{ scripts/render-grants.sh orbstack; echo ---; scripts/render-installation.sh --first --anthropic cheleb orbstack AngbandSpikeOrg; } \| kubectl apply -f -` | `kubectl -n angband-egress get cm angband-grants -o jsonpath='{.data.grants\.yaml}' \| grep -cE 'clientId\|organizationId'` is `0`; within seconds `kubectl get ghi angbandspikeorg`: `True`, `Valid`, `.spec.anthropic` `cheleb`; angband-authz's log `anthropic-wif secret: linked organizations only` and `github-app secret: organizations' installations only` | done 2026-12-22 at 23:22 UTC: the catalog with no installation, owner or Anthropic IDs left (`0`); `angbandspikeorg`, key `github-app-orbstack`, `cheleb`, `True`, `Valid` within a second; both angband-authz replicas logged `linked organizations only` and `organizations' installations only` for the four App secrets, then `angbandspikeorg` and `worldofscala` accepted |
| 3 | Check | `kubectl get agentgrants -A -o custom-columns=NS:.metadata.namespace,NAME:.metadata.name,REASON:.status.conditions[0].reason`: no `OwnerRequired`, `UnknownInstallation` or `NoAnthropicOrganization` (an older agent's grant with a short name is `OwnerRequired`: `angband extend <it>` rewrites it); the `Repository` objects `Watched`; `angband-spike` and `lopoe` read their repositories (`angband exec <agent> -- gh api repos/<owner>/angband-spike --jq .full_name`); a federated agent on each organization answers (`angband up <Owner>/angband-spike --anthropic federated`, then `claude -p hi`); `angband organizations`: both `cheleb (ready)`, no *catalog's own* | done: every grant `Valid` (the controller's on `AngbandSpikeOrg/angband-scala` and `WorldOfScala/angband-spike`; `angband-spike`, `lopoe`, `y-check` in full names), but `world-of-scala-app`, part Q's leftover (`FederatedNotGranted`, a short name); both `Repository` objects `Watched`; the controller's GitHub calls allowed after the switch, no deny; `angband organizations`: both `cheleb (ready)`, no *catalog's own*. The agents' checks done 2026-12-23 (by hand, reported ok): on `AngbandSpikeOrg`, `angband-spike` federated (angband-authz minted its organization's token at 06:52 and 07:20 UTC, `cheleb`) and `GITHUB_APP_RW` minted for `AngbandSpikeOrg`; on `WorldOfScala`, `lopoe` on a subscription (`CLAUDE_OAUTH`), its federated token not in angband-authz's last 12 hours of log |
| 4 | After a week without a rollback: `mv ~/.config/angband-catalog/orbstack/wif.env ~/.config/angband-catalog/orbstack/wif_cheleb.env` (`cheleb`'s IDs, by its name: the key rotation is then `scripts/wif-rotate-jwks.sh --apply cheleb`, [page 9](guide/09-operations.md#the-clusters-signing-key-rotated)). `github-app.env` stays: `--first` renders `AngbandSpikeOrg`'s object from it, as `github-app_worldofscala.env` does `WorldOfScala`'s | `scripts/wif-rotate-jwks.sh` lists `cheleb` with its file, no `--catalog` | done 2026-12-23, before the week (no rollback needed): `~/.config/angband-catalog/orbstack/` holds `wif_cheleb.env` only |

## AB. The agent image's claude wrapper, on OrbStack

#261: in an agent, `claude` is a wrapper that marks its first-run setup done, so an interactive `claude` on a
subscription doesn't start the login step, which calls `platform.claude.com`, a host no agent may reach
([page 12](guide/12-claude-subscription.md)). **On OrbStack the agents' image is built on this machine**
(`angband/agent:dev`, `imagePullPolicy: Never`, `deploy/values/orbstack.yaml`): the digest PRs don't touch it. After
any change under `images/agent`, rebuild it, then start new agents; running ones keep the old image. **Rolling back:**
the previous image, rebuilt from its commit.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | `make agent-image` | `docker images angband/agent:dev`: built after the change | done 2026-12-23: the image of 2026-12-05 (before #261) rebuilt; a new agent on the old one had said `Failed to connect to platform.claude.com: ECONNREFUSED`, with nothing in angband-authz's log (the egress refuses a host no grant names) |
| 2 | `angband down <agent>`, then `angband up <owner/repo> --anthropic personal`, and `angband exec <agent> -- claude` | `/usr/local/bin/claude` a shell script, the binary at `/usr/local/lib/angband/claude`; `jq .hasCompletedOnboarding ~/.claude.json` is `true`; `claude` starts with no login; angband-authz allows `api.anthropic.com` with `CLAUDE_OAUTH` | done 2026-12-23 on `AngbandSpikeOrg/angband-scala`: the wrapper in place, `true`, two calls to `api.anthropic.com` allowed with `CLAUDE_OAUTH`, three to `github.com`, no deny |

## AC. The web UI's rows go once applied, on OrbStack

[drafts-only.md](../plans/drafts-only.md), step C. The database stops keeping a copy of what is live: from the first page opened, a row
that says what is live already is deleted. **So the two backups come first,** before the digest PR that brings the new web image is merged:
ArgoCD deploys it by itself. Both files are private, kept out of this repository. The migration (V004) only adds two columns.
**Rolling back:** the previous image runs on the new schema, and shows what is live as *not saved here*. Step 2's
file, restored then, brings back the rows as they were, and the schema before V004. Not tried on OrbStack.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | `scripts/objects.sh export <private folder>/angband-objects-<date>.json`, on OrbStack's context | `scripts/objects.sh restore <file>` (writes nothing) says `same` for each | done 2026-12-25, 25 minutes before step 3. Another 2026-12-26, with part AD's grants: `same` for all nine |
| 2 | `pg_dump`, as in [page 16](guide/16-web.md#the-databases-backup), to the same folder | the file ends with `PostgreSQL database dump complete` | done 2026-12-25, 25 minutes before step 3: complete, the schema at V003. Another 2026-12-26, at V004: complete |
| 3 | Merge the digest PR; ArgoCD deploys angband-api and angband-web | the web UI's log: `now at version v004` | done 2026-12-25 (#340): V004 installed at 08:13 UTC |
| 4 | Open *Repositories*, then *Profiles* | what was *up* or *applied* still is, with nothing waiting; what differs says *changes waiting*, and *Apply* asks first | to do |
| 5 | Change a repository, *Discard the changes*; then *Down* and *Up* on one without a run | the same settings each time | to do |

## AD. The organizations each user works in, on OrbStack

[granted-organizations.md](../plans/granted-organizations.md), step B. Nothing is refused yet, but for a new grant of the
organization's Claude access. **To do before step C goes live:** from then on, a user without a grant can't start an agent, nor an admin.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge the digest PR that follows step B's; ArgoCD deploys the CRD, angband-api and angband-web | `kubectl explain users.angband.io.spec.organizations` answers | done 2026-12-26 (#357): it answers; both on that PR's digests, ArgoCD `Synced` and `Healthy` |
| 2 | The web UI, *Admin*, *Users*: grant each user, yourself included, the organizations they work in. Or `angband users organizations <handle> <organization> grant` | `angband users`: no `-` under `ORGANIZATIONS`, but for whoever should have none | done 2026-12-26: `cheleb` has `angbandspikeorg`, `metabookmarks` and `worldofscala`; `nullclaw-cheleb` and `AngbandSpike` have `angbandspikeorg`. Read from the `User` objects, all three `Ready`: **step C can go live** |

## AE. The organizations' grants, required, on OrbStack

[granted-organizations.md](../plans/granted-organizations.md), step C. From here on, nobody starts or extends an agent, declares a
repository, or starts a run with a label, in an organization an admin hasn't granted them. **Part AD's grants come first.** Agents that
run keep their grants. **Rolling back:** the previous images; the grants stay, and nothing requires them.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Before merging the digest PR that follows step C's: `angband users` | everyone who works has their organizations under `ORGANIZATIONS` (part AD, step 2) | done: part AD's grants, read again after the rollout, are the same, and all three users are `Ready` |
| 2 | Merge it; ArgoCD deploys angband-api and angband-controller | both on its digests, `Synced`, `Healthy` | done 2026-12-27 (#360): both on that PR's digests, as are angband-authz and angband-users; ArgoCD `Synced` and `Healthy` |
| 3 | `angband up <a repository of a granted organization>`, or *Start* on the web UI; then a label on an issue | both start | the label: done 2026-12-27, a run of `cheleb`'s on `angband-scala` started, succeeded and opened its pull request; a repository was declared too. An agent: done 2026-12-27, `nullclaw-cheleb`'s on `angband-spike`, from the web UI; then stopped |
| 4 | An organization taken back from a user (`angband users organizations <handle> <organization> revoke`), who tries `up` there; then granted again, with its Claude access, which went with it (`angband users federated <handle> <organization> …`) | refused: "an admin hasn't granted you"; then as before | done 2026-12-27, on the web UI, with `nullclaw-cheleb` and `angbandspikeorg`: taken back; granted again, then its Claude access, and their agent started. No start was sent while it was taken back (the form offers only the organizations granted), so **the refusal's words were seen on kind only** (T160a). Two starts after the grant were refused for another reason, GitHub's: read access, where the profile needs write. Taken back once more at the end: **`nullclaw-cheleb` has no organization now** |

## AF. PostgreSQL 19 for the web UI's database, on OrbStack

The commands are [page 16's](guide/16-web.md#a-new-major-version-of-postgresql), on OrbStack's context, in one shell. Run on kind 2026-12-27, there
and back, from the page itself. The dump is private: kept out of this repository. **The new version refuses to start until step 3:** expected.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Page 16, step 1: count the rows, `pg_dump` to a private folder. The web UI isn't used until step 4 is done | the file has `database dump complete` | done 2026-12-27, by the user |
| 2 | Merge #317; ArgoCD deploys it | the database's log: `appears to be PostgreSQL data in: /var/lib/postgresql/18/docker` | done 2026-12-27: merged at 14:52 UTC; ArgoCD `Synced` and `Healthy` on it |
| 3 | Page 16, step 3: `move18 docker docker-old`, and the pod again | it prints `docker-old`; the rollout ends | done 2026-12-27: the volume has `18/docker-old` and `19/docker`; the pod started at 14:56 UTC, no restart since |
| 4 | Page 16, step 4: restart the web UI, restore | `rows` says 19 and step 1's numbers; the web UI shows what waited | done 2026-12-27: 19.0, with 2 registrations, 2 repositories and no profile; the migrations have their dates of before (2026-12-14 to 25), so this is the dump's data. The web UI answers since 14:58 UTC |
| 5 | Some days later: remove 18's folder | only `19` in `/var/lib/postgresql` | to do |

## AG. The agents' images from angband-harnesses, on OrbStack

[agent-images.md](../plans/agent-images.md), step 5. The images are built on this machine, from a clone of
[angband-harnesses](https://github.com/cheleb/angband-harnesses), and the digest PRs don't touch them. **Step 1 comes before the merge:** with
`imagePullPolicy: Never`, an agent whose image isn't there doesn't start. Running agents keep their image. **Rolling back:** the previous names in
the values and on the page; `angband/agent:dev` and `angband/orca:dev` stay until step 6.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | In the clone: `git pull`, then `docker buildx bake --load claude claude-orca` | `docker images` lists `angband-agent-claude:dev` and `angband-agent-claude-orca:dev` | done 2026-12-28: both built from angband-harnesses' `main` |
| 2 | Merge step 5's pull request; ArgoCD applies the values | `kubectl -n angband-agents get configmap angband-agents -o jsonpath='{.data.config\.yaml}'` has `image: angband-agent-claude:dev` | done 2026-12-28: #383, merged at 13:14 UTC; ArgoCD `Synced` and `Healthy`, the values name it |
| 3 | The web UI, *Admin*, *Profiles*, `orca`: image `angband-agent-claude-orca:dev`, save, *Apply* | `kubectl get profile orca -o jsonpath='{.spec.image}'` says so, and `angband-controller-limits` holds it | done 2026-12-28: the profile and the limits both name it |
| 4 | `angband down <agent>`, then `angband up <owner/repo>`; `angband check <agent>` | every rule passes; `claude` starts with no login | done 2026-12-28, twice: `angband-scala` on `angband-agent-claude:dev`, and `angband-spike`, with the profile `orca`, on `angband-agent-claude-orca:dev`, where `trust: java` passes too. Every rule passes. `claude` reached Anthropic on `angband-spike`; on `angband-scala`, only `claude --version` was run |
| 5 | A label on an issue whose trigger uses `orca` | the run succeeds and opens its pull request | done 2026-12-28: a run on `angband-scala` succeeded on the new image and opened its pull request, in 2 minutes |
| 6 | Once no agent runs on them: `docker rmi angband/agent:dev angband/orca:dev` | an agent still starts | done 2026-12-28: both removed |

## AH. A profile names its harness, on OrbStack

[profile-harness.md](../plans/profile-harness.md). **The order matters:** a program from before 6a refuses the configuration's format 6, so the
readers (6a) and the user's own CLI come before the chart that writes it (6b). **Rolling back:** revert 6b alone; 6a reads both formats.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge 6a (#388), then its digests (#389) | the pods run the images `deploy/values/orbstack.yaml` pins | done 2026-12-28 |
| 2 | `git pull && go install ./cmd/angband` | `go version -m $(which angband)` names a commit from after #388 | done 2026-12-28 |
| 3 | Merge 6b (#390); ArgoCD applies the chart | `angband-agents`, in the agents' namespace and each user's, says `version: 6` with `harnesses`; running agents keep their pod and grant | done 2026-12-28: `Synced` and `Healthy`, format 6 in all four namespaces, both agents untouched |
| 4 | Merge 6c (#392), then its digests (#394) | *Admin*, *Profiles*: `orca` says *claude (the cluster's default)*; the start form has *Credential for anthropic*; the tab *Anthropic* lists the organizations | done 2026-12-28: the pods run the pinned images, and the three pages were checked by the user |
| 5 | Start an agent from the web UI, and label an issue whose trigger uses `orca` | both work as before | done 2026-12-28: an agent on the default image, `angband-agent-claude:dev`, was up in 9 s, then stopped; a run on `angband-scala` (issue 36) succeeded on `orca`'s image in under 2 minutes, its grant with `CLAUDE_OAUTH` and `api.anthropic.com` |

## AI. Antigravity on your own Gemini key, on OrbStack

[page 17](guide/17-antigravity.md), step 18c. Nothing changes for `claude`'s agents, and nothing can use `agy` until step 5. **Rolling back:** revert
the pull request, after deleting the profile.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Read [Google's terms](guide/17-antigravity.md#turning-it-on), then merge the pull request; ArgoCD applies the chart | `angband-agents` has the harness `antigravity` | done 2026-12-29: `Synced` and `Healthy` |
| 2 | `git pull`, then the catalog: `scripts/render-grants.sh orbstack \| kubectl --context orbstack apply -f -` | angband-authz logs the catalog as reloaded, with no error | done 2026-12-29: 9 secrets instead of 8, no error |
| 3 | In `angband-harnesses`: `git pull && make images` | `docker images` lists `angband-agent-antigravity:dev` | done 2026-12-29 |
| 4 | `angband secrets set GEMINI_API_KEY`, or *Settings* on the web UI | `angband secrets` lists it as stored | done 2026-12-29: External Secrets synced it, and angband-authz has it for one user |
| 5 | The web UI, *Admin*, *Profiles*: `antigravity`, on that harness, with `repo-rw`'s hosts, secrets and variables; *Apply* | the start form with it shows *Credential for gemini* | done 2026-12-29, under the name `orca-antigravity`, with `repo-rw`'s hosts and variables but **not its secret**: its agents clone a public repository, and can't push or use `gh` until `GITHUB_APP_RW` is added. *Added the same day, for step 7* |
| 6 | Start an agent with it, then `angband exec <agent> -- agy -p "Reply with PONG only"` | `PONG`; the agent's log has `allow` with `GEMINI_API_KEY`, and its variable is the placeholder | done 2026-12-29: it answered, on `gemini-3.6-flash`; one `allow` with `GEMINI_API_KEY`, the placeholder in the agent, and no key in its files |
| 7 | **Orca:** `make images` with angband-harnesses #12; the profile gets the image `angband-agent-antigravity-orca:dev`, `GITHUB_APP_RW` and triggers; label an issue whose trigger uses it | the run says `coding=antigravity:gemini-4-hydrogen` and opens a pull request; no `deny` | done 2026-12-29: `orca run quick` on `metabookmarks/testapp` opened its pull request (#3) in 2 min 19 s, on a free key: 35 calls to Gemini, no `deny`. Before #12, Orca started `claude`, which the image doesn't have |

## AJ. A Google Cloud project for Gemini, on OrbStack

[page 4](guide/04-credential-sources.md#google-cloud-projects), step 18d1. angband-authz checks the project; nothing uses it yet. **The project
itself** (billing, the pool, the provider `orbstack`, the two roles) was made by hand on 2026-12-29, and a token from it got an answer from Gemini on
Vertex AI. **Rolling back:** delete the object.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge the pull request, then its digests | `kubectl get crd googlecloudprojects.angband.io`; the pods of angband-authz run the pinned image | done 2026-12-29: #404 and #405; ArgoCD rolled it out 4 minutes after the digests' merge |
| 2 | In `~/.config/angband-catalog/orbstack/`: `mv gcp.env gcp_<name>.env` | the file has `GCP_PROJECT_ID`, `GCP_PROJECT_NUMBER`, `GCP_POOL`, `GCP_PROVIDER` | done 2026-12-29: `gcp_angband.env` |
| 3 | `scripts/render-google-cloud-project.sh <name> \| kubectl --context orbstack apply -f -` | `kubectl --context orbstack get gcproj` says `True`, `Valid`, within seconds | done 2026-12-29: `angband`, `True`, `Valid`, by a real exchange with Google. It was applied before the new angband-authz ran, so it had no state at all for its first 2 minutes: the old one doesn't know the kind |

## AK. Google tokens from the linked project, on OrbStack

[page 4](guide/04-credential-sources.md#google-cloud-projects), step 18d2. No agent asks for one yet. **The order matters:** an angband-authz from
before this step refuses a whole catalog that has the source `google-wif`, and keeps the previous one. **Rolling back:** the previous catalog first.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge the pull request, then its digests; wait for the rollout | the pods of angband-authz run the pinned image | done 2026-12-29: #407, then #408; both pods ran the pinned image within 20 seconds of the digests' merge |
| 2 | `git pull`, then the catalog: `scripts/render-grants.sh orbstack \| kubectl --context orbstack apply -f -` | angband-authz logs the catalog as loaded, with one more secret, and `google-wif secret: linked organizations only` | done 2026-12-29: 10 secrets, `linked organizations only`. **It was applied 11 minutes too early,** before #408: the old angband-authz refused it (`unsupported source type`) and kept the previous one, so nothing broke. Had one of its pods restarted in between, it would have had no catalog at all. The new pods loaded it by themselves |
| 3 | Link the organization whose repositories may use the project: `kubectl --context orbstack patch ghi <name> --type merge -p '{"spec":{"google":"angband"}}'` | `kubectl --context orbstack get ghi` says it's still `Valid` | done 2026-12-29: `metabookmarks`, linked to `angband`, `True`, `Valid` |

## AL. An agent and a run on the organization's Gemini, on OrbStack

[page 17](guide/17-antigravity.md#on-your-organizations-gemini), step 18d3. **It spends the project's money.** **Rolling back:** take the grant back
(`angband users federated <you> metabookmarks none`); a running agent's access stops within seconds.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge the pull request, then its digests | the pods of angband-api and angband-controller run the pinned images | done 2026-12-29: #409, then #411; both pods ran the pinned images within 30 seconds of the digests' merge |
| 2 | In `angband-harnesses`: merge its pull request, `git pull`, `make images` | `make -k -j3 smoke-images` passes | done 2026-12-29: angband-harnesses #13 |
| 3 | `angband users federated <you> metabookmarks both` | `angband users` shows `metabookmarks(agents,runs)` | done 2026-12-30 |
| 4 | `angband up metabookmarks/<repo> --profile <one on antigravity> --credential gemini=federated`, then `angband exec <agent> -- agy -p "Reply with PONG only"` | an answer; angband-authz's log has `answer` for `oauth2.googleapis.com`, then `allow` for `aiplatform.googleapis.com` | done 2026-12-30: the agent `testapp` answered, on `agy`'s own default model (`gemini-4-carbon` in the log), its token request answered by angband-authz |
| 5 | A labelled Orca run there, with a trigger whose `runAs` is `federated` | its pull request; the same two lines in the log | done 2026-12-30: the run took 3 minutes 46, on Orca's `gemini-4-hydrogen`; the run opened metabookmarks/testapp#4 |

## AM. A Google Cloud project added and linked by an admin, on OrbStack

[page 4](guide/04-credential-sources.md), step 18e1: the CLI, in place of `kubectl`. The project of part AJ stays an operator's; a second object with the same
IDs tries the rest. **Rolling back:** `angband organizations google metabookmarks angband`, the link there is now.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge the pull request, then its digests; `git pull` and install the CLI again | the pods of angband-api and angband-authz run the pinned images; `angband organizations google` lists `angband`, `ready`, linked by `metabookmarks` | done 2026-12-30: #415, then #416; the pods run the pinned images; the CLI installed again. Its list was not tried: the web UI's was |
| 2 | `. ~/.config/angband-catalog/orbstack/gcp_angband.env`, then `angband organizations google add angband-2 --project-id "$GCP_PROJECT_ID" --project-number "$GCP_PROJECT_NUMBER" --pool "$GCP_POOL" --provider "$GCP_PROVIDER"` | `angband-2: ready`; the list shows it as managed, and no ID | done 2026-12-30 on the web UI (part AN); not tried with the CLI |
| 3 | `angband organizations google metabookmarks angband-2` | it names you as already granted, and asks; then `angband organizations` shows `angband-2 (ready)` | done 2026-12-30 on the web UI (part AN); not tried with the CLI |
| 4 | `angband organizations google remove angband-2` | refused: `linked by metabookmarks: unlink it first` | done 2026-12-30, with the CLI: refused (409) |
| 5 | `angband organizations google metabookmarks angband`, then `angband organizations google remove angband-2` | linked to `angband` again; `angband-2: removed` | done 2026-12-30: linked back on the web UI, removed with the CLI; `metabookmarks` is on `angband`, the only project left, and every grant is valid |

## AN. The same on the web UI, on OrbStack

[page 16](guide/16-web.md), step 18e2, after part AM.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge the pull request, then its digest | the pod of angband-web runs the pinned image; *Admin* has a *Google* tab, with `angband`, `ready`, linked by `metabookmarks` | done 2026-12-30: #417, then #418; the pod runs the pinned image |
| 2 | *Google*: add `angband-2`, with the IDs in `gcp_angband.env` | `angband-2: ready` | done 2026-12-30: accepted by angband-authz at once |
| 3 | *Organizations*, `metabookmarks`: choose `angband-2`, then *Link* | it names you as already granted, before the button; then `angband-2 (ready)` | done 2026-12-30 |
| 4 | Link `metabookmarks` to `angband` again; *Google*: remove `angband-2` | `angband (ready)`; `angband-2` is gone | done 2026-12-30: linked back on the web UI; `angband-2` removed with the CLI (part AM), not on the page |

## AO. The admin UI's new pages, on OrbStack

[The plan](../plans/admin-ui.md): the web UI only. **Rolling back:** revert the digest.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Step A: merge its pull request, then its digest | *Admin* has *People*, *Organizations*, *AI providers* and *Profiles*; *AI providers* shows `cheleb` and `angband`, both `ready`; the old addresses `/requests` and `/google` open *People* and *AI providers* | done 2026-12-30: #424, then #425 |
| 2 | Step B: merge its pull request, then its digest | *Organizations* is a line for each; `metabookmarks`'s page shows Gemini from `angband` and you under *Who works here*, with the organization's agents and runs | done 2026-12-30: #426, then #427 and #428. Onboarding an organization from the new page was not tried here |
| 3 | On a page where it costs nothing: *Change* what you use in one organization, then back | the row follows; *People* says the same | done 2026-12-30 on `worldofscala`: changed, then put back 41 seconds later; the access is what it was before |
| 4 | Step C: merge its pull request, then its digest | *Admin* opens *Overview*: *All is well*, with the counts, or lines that each lead to the right page | done 2026-12-30: #429, then #431; the pod runs the pinned image |

## AP. An agent knows its harness, on OrbStack

[The plan](../plans/agent-harness.md), [page 10](guide/10-agent-images.md). **Rolling back:** revert the digests; an agent's record is then ignored.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Step A: merge its pull request, then its digests; `git pull` and install the CLI again | the pods of angband-api and angband-controller run the pinned images; `angband status` has a *HARNESS* column, `-` for agents started before | done 2026-12-30: #434, then #435 and #438; the pods run the pinned images; opening an agent from before is refused, and says why |
| 2 | Start an agent on `claude`, with today's image (version 1) | `angband status` shows `claude`, and `angband open <agent>` opens it | done 2026-12-30: `angband-scala`, on the image `angband-agent-claude-orca` |
| 3 | Step B: merge its pull request in angband-harnesses; there, `git pull && make images` | `docker run --rm angband-agent-antigravity-orca:dev ls /usr/share/angband/harnesses` says `antigravity` | done 2026-12-30: angband-harnesses#15 and #439; every image of ours is on version 2 |
| 4 | Start an agent on each harness again (`down`, then `up`) | `up` says *contract version 2*; `angband open` opens `claude` in one, `agy` in the other; `angband check` passes its `harness` line | done 2026-12-30: `angband-scala` on `claude`, `testapp` and `angband-spike` on `antigravity`, each on version 2 with its record; the harness opened in the first two |
| 5 | Step C: merge its pull request, then its digest; log in to the web UI again | *Agents* shows each one's harness; *Open antigravity* opens `agy` in `testapp`, *Open claude* opens `claude` in `angband-scala`, and neither offers the other | done 2026-12-30: #441, then #442; the pod runs the pinned image, and both harnesses opened from their agent's page |

## AQ. The images agents may run, on OrbStack

[The plan](../plans/agent-image-list.md), [page 10](guide/10-agent-images.md#the-images-agents-may-run). **Rolling back:** revert the pull request and its digests;
the `AgentImage`s then mean nothing, and no agent depends on them.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Step A, **before** merging its pull request, from its branch: `scripts/render-argocd.sh orbstack \| kubectl --context orbstack apply -f -` | the AppProject allows `AgentImage`; without it, every sync fails | done 2026-12-31: the project has the kind, and both Applications are synced |
| 2 | Merge the pull request, then its digests; `git pull` and install the CLI again | the pods of angband-users and angband-api run the pinned images; `angband images` lists `angband-agent-claude:dev` and `angband-agent-antigravity:dev`, each `ready` with its harness, and says that the two Orca images aren't in the list | done 2026-12-31: #448, then #449; the pods run the pinned images; both images `ready`, on contract version 2 |
| 3 | `angband images add angband-agent-claude-orca:dev`, then `angband images add angband-agent-antigravity-orca:dev` | `ready, with claude`; `ready, with antigravity`; no pod stays in `angband-images` | done 2026-12-31: both `ready`, each with its harness; no pod left in `angband-images` |
| 4 | `angband images add alpine:3` | refused: from none of the registries allowed | not reported; the policy and its four registries are in place, and T168 tries it on kind |
| 5 | Step B: merge its pull request, then its digests; `git pull` and install the CLI again | the pods of angband-api, angband-users and angband-controller run the pinned images; `angband images` names no profile whose image isn't in the list | done 2026-12-31: #451, then #452; the pods run the pinned images, the CLI is built from #452; the three profiles' images are listed, `ready`, each with its profile's harness |
| 6 | Turn it on: `enforce: true` under `agents.images` in `deploy/values/orbstack.yaml`, by a pull request | the ConfigMap `angband-agents` is on format 7, in your namespace too; an agent started before goes on | done 2026-12-31: #453; format 7 in `angband-agents` and the three users' namespaces; the two agents from 30 December go on |
| 7 | Start an agent on each harness; then, on the web UI, save a copy of a profile with the image `alpine:3` | the agents start; the profile is refused: not one agents may run | done 2026-12-31: `testapp` started on `angband-agent-claude-orca`, then on `angband-agent-antigravity-orca`. Saving the profile only keeps a draft: *Apply* was refused, `isn't one agents may run`, and the draft was forgotten |
| 8 | Step C: merge its pull request, then the one with its digests; open *Admin*, *Images* on the web UI, then *Profiles*, *Add a profile* | the four images are listed, `ready`, with their harnesses and profiles; the profile's image is a choice among those with its harness | done 2026-12-31: #454, then #456; the four images are `ready`, two with `claude` and two with `antigravity`, and one was inspected again from the page. The profile form's choice wasn't reported here: it was tried in Chrome against the stand-in |

## AR. An organization its owner asks for, on OrbStack

[The plan](../plans/organization-requests.md), [page 16](guide/16-web.md#an-organization-its-owner-asks-for). Two accounts: an admin of Angband, and an active user who
isn't one and owns the organization on GitHub. **Rolling back:** revert the digests; the requests' table stays, unused.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Merge steps A to C's pull requests, each with its digests | the pods of angband-api and angband-web run the pinned images; the web UI's database is on migration 5 | done 2027-01-01: #468, #470 and #473, the last digests with #474; both pods run the pinned images, migration 5 applied |
| 2 | As the owner, *Your organizations*, *Ask for an organization*, and yes on GitHub | the request waits; the admin sees it in *Organizations* | done 2027-01-01 for `AngbandSpikeOrg`: *not verified*, GitHub didn't say who owns it |
| 3 | As the admin, *Accept* | the request goes; the owner's home page says *Finish onboarding* | done 2027-01-01, 41 seconds after the request, by the other account |
| 4 | As the owner, *Make the App on GitHub*, then install it | the organization is `ready`, its `GitHubInstallation` `Accepted` | done 2027-01-01: `ready` 38 seconds after *Accept*; no request left in the database |
| 5 | As the admin, link its Claude and Gemini access | its page names both | done 2027-01-01: the Anthropic organization `cheleb`, the Google Cloud project `angband` |
| 6 | As the owner, start an agent on one of its repositories | its grant is `Accepted`, and it works | done 2027-01-01: `angband-scala`, started by the owner two minutes after the installation; its grant is `Valid` and its pod runs |
| 7 | A refusal with its reason; an approval left for more than an hour, then *Accept again* | the owner reads the reason; `expired`, then `approved` | the approval, done 2027-01-02 for `AngbandSpikeOrg`: accepted at 12:36 UTC, its hour passed, *Accept again* at 15:14 withdrew it and wrote a new one, and the App was made and installed within a minute. The refusal, done the same day for a made-up name, `AngbandSpikeOrgBis`: asked *not verified*, refused 22 seconds later. And `test`, whose owner GitHub knows to be someone else, never became a request |

## AS. A removed organization's key deleted from the web UI, on OrbStack

[Page 16](guide/16-web.md#the-organizations-for-the-admins). **Rolling back:** revert the pull request and its digests, then run step 1 again from `master`.

| # | Step | Check | State |
|---|------|-------|-------|
| 1 | Once the pull request is merged: `git pull`, then `scripts/store.sh setup --env orbstack --egress-namespace angband-egress` on the `orbstack` context, for angband-api's new rule | its last lines say angband-api `imports and deletes transit/keys/github-app-orbstack_*` | done 2027-01-02, by hand; it printed that line |
| 2 | Merge its digests | the pods of angband-api and angband-web run the pinned images | done 2027-01-02 (#482): both, and angband-authz, run them; ArgoCD healthy, no errors in their logs |
| 3 | Next time an organization is removed: *Remove*, *Delete its App's key* ticked | no error; onboarding it again isn't stopped by a leftover key | done 2027-01-02 for `AngbandSpikeOrg`: removed, and its key deleted at once; onboarded again the same day, its new App's key kept under the same name |

## What the full guide settled

[`install-guides/helm`](../install-guides/helm/README.md), run on an empty kind cluster on 2026-12-16:

| Question | Answer |
|----------|--------|
| **An empty cluster** | Parts A to G ran in one go, with made-up accounts |
| **The namespaces' chicken and egg** | All five are made first; the chart adopts them (`--take-ownership` with Helm; ArgoCD needs nothing) |
| **trust-manager's list**, typed by hand | A file in the environment's own repository |
| **Three External Secrets releases** | Still three, installed by a loop |
| **The images' size** | Between 1.5 and 2 GB in all, and a node downloads one at a time |
| **The browser and the private CA** | A public issuer, with DNS-01. Not tested yet |

Still open: a cloud provider's cluster, and what [its production page](../install-guides/helm/production.md) lists.
