# The secret store: a prerequisite

Angband's real values (the GitHub token, the Anthropic API key, the GitHub App's private key) live in **OpenBao**. The **External Secrets Operator** (ESO) copies them into the Secret `angband-real-secrets` in the egress namespace, which angband-authz reads. Both are cluster infrastructure, installed with `helm` once per cluster, like cert-manager ([`deploy/cert-manager/README.md`](../cert-manager/README.md)), which must be installed first.

**Tested with OpenBao 2.7.3 (chart `openbao` 0.30.8) and External Secrets v2.15.0.**

## What is where

| Object | Made by | Notes |
|---|---|---|
| OpenBao, namespace `openbao` | you, with `helm` | one server, data on a volume (Raft), **sealed** at each start. Reached only by External Secrets, angband-authz and angband-api (NetworkPolicy), and by you through `kubectl port-forward` |
| The store CA (`angband-store-ca`, in `cert-manager`) and the listener certificate (`openbao-tls`) | you: `store-tls.yaml` | cert-manager. The CA's key never leaves the `cert-manager` namespace |
| ESO, namespace `external-secrets` | you, with `helm` | **scoped to the egress namespace**: it has no rights on Secrets anywhere else, and no cluster-wide stores |
| The KV engine `angband/`, the Kubernetes auth method, the policies, ESO's role | you: `scripts/store.sh setup` | ESO's role `angband-<env>` reads `angband/<env>/<KEY>` only, and only for the ServiceAccount `angband-secrets` of the egress namespace; `angband-<env>-users` reads `angband/<env>/users/` only, for the one in `angband-user-secrets` |
| The values, one per key at `angband/<env>/<KEY>` (field `value`) | you: `scripts/store.sh put` | never in git, never on a command line |
| Each user's personal values, at `angband/<env>/users/<id>/<KEY>` | the user, with `angband secrets set`, through angband-api (role `angband-<env>-api`: writes and deletes them, never reads one of them); without it, with the token `scripts/store.sh setup-user` made for them, or you: `put --user` | the user's token writes their own path only (policy `angband-<env>-user-<id>`); a second ESO reads them, [below](#the-users-personal-secrets) |
| The `SecretStore`, the `ExternalSecret`, the ServiceAccount `angband-secrets`, the Bundle `angband-store-ca` | ArgoCD (the Angband chart) | |
| The Secret `angband-real-secrets` | ESO | don't edit it by hand: ESO puts it back |
| angband-api's own value, at `angband/<env>/api/GITHUB_OAUTH_CLIENT_SECRET`, only for logging in with a browser (`api.webLogin`) | you: `scripts/store.sh put --env <env> --api GITHUB_OAUTH_CLIENT_SECRET -` | read by angband-api itself at each login (the same role), by nothing else in the cluster; no Kubernetes Secret holds it |
| The web UI's database password, at `angband/<env>/web/DATABASE_PASSWORD` (`web.enabled`) | you: `scripts/store.sh put --env <env> --web DATABASE_PASSWORD -` | a third ESO reads it into the Secret `angband-web-db` of `angband-web`, [below](#the-web-uis-database-password) |
| An `ExternalSecret` and Secret `angband-user-<id>-<key>` per user and personal key (`secretStore.personalKeys`) | angband-users, then the second ESO | in `angband-user-secrets`, which angband-authz watches; deleted with the value, or the user |

`scripts/store.sh` talks to the store's API through a port-forward, over TLS checked against the store CA. It keeps the unseal key, the root token and a writer token in `~/.config/angband-store/<kube context>/`, mode 600, and never prints them. **Back that directory up**: without the unseal key, the store's data is lost.

## Install

From the repo root, with your admin kubeconfig. Each step ends with what to check. cert-manager, trust-manager and `rotate-ca.sh init` come first.

**1. trust-manager may write in the egress namespace**

ESO verifies the store with the store CA, which trust-manager copies into the egress namespace. Add it to trust-manager's namespaces (it writes ConfigMaps only):

```sh
helm upgrade trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 \
  --namespace cert-manager -f deploy/cert-manager/trust-manager.values.yaml \
  --set 'app.targetNamespaces={angband-agents,angband-egress}'      # OrbStack
```
Check: `kubectl -n cert-manager get deploy trust-manager -o jsonpath='{.spec.template.spec.containers[0].args}'` lists both namespaces.

**2. The store's TLS**

```sh
kubectl create namespace openbao
kubectl apply -f deploy/secret-store/store-tls.yaml
kubectl -n openbao wait certificate openbao-tls --for=condition=Ready
```
Check: `kubectl -n cert-manager get certificate angband-store-ca` and `kubectl -n openbao get certificate openbao-tls` are `Ready`.

**3. OpenBao**

```sh
helm repo add openbao https://openbao.github.io/openbao-helm
helm install openbao openbao/openbao --version 0.30.8 \
  --namespace openbao -f deploy/secret-store/openbao.values.yaml
kubectl -n openbao get pod openbao-0 -w        # Running, 0/1: it waits to be initialised
```
The pod stays `0/1` (not ready) while the store is sealed: that's expected.

**4. Initialise and unseal**

```sh
scripts/store.sh init
```
It writes the unseal key and the root token to files, then unseals. Check: `scripts/store.sh status` says `initialized true, sealed false`, and `openbao-0` is `1/1`.

**5. The engine, the auth method, ESO's role**

```sh
scripts/store.sh setup --env orbstack --egress-namespace angband-egress     # OrbStack
```
It can run again safely. Check: it prints the policies and the role, and writes a writer token.

**6. External Secrets**

```sh
helm repo add external-secrets https://charts.external-secrets.io
helm install external-secrets external-secrets/external-secrets --version 2.15.0 \
  --namespace external-secrets --create-namespace \
  -f deploy/secret-store/external-secrets.values.yaml \
  --set scopedNamespace=angband-egress                                       # OrbStack
kubectl -n external-secrets rollout status deploy/external-secrets-webhook
```
Check: `kubectl -n external-secrets get deploy` shows `external-secrets` and `external-secrets-webhook`, `1/1`. There is no cert-controller: cert-manager makes the webhook's certificate.

**7. The values**

From the files you keep them in, one key at a time:

```sh
scripts/store.sh put --env orbstack GITHUB_TOKEN          ~/.config/angband-spike/github-token
scripts/store.sh put --env orbstack ANTHROPIC_API_KEY     ~/.config/angband-spike/anthropic-api-key
scripts/store.sh import-app-key --env orbstack ~/.config/angband-spike/github-app.pem    # into Transit
```
Each prints the key and its new version; the import also prints the App key's fingerprint. Check: `scripts/store.sh status --env orbstack` lists the two key names. Then delete the `.pem` once angband-authz has minted an App token with it ([below](#the-github-apps-key-in-transit): the chart's `secretStore.transit`, the catalog's `signer`).

(The older way, the App key as a value in KV and a file in angband-authz's Secret: `put … GITHUB_APP_PRIVATE_KEY`, the key in `secretStore.keys`, `privateKey:` in the catalog.)

**8. Check everything**

```sh
scripts/check-prereqs.sh --egress-namespace angband-egress --agents-namespaces angband-agents   # OrbStack
```
Every line must start with `OK`.

## The users' personal secrets

Only with `secretStore.personalKeys` in the values ([page 14](../../docs/guide/14-users.md#personal-secrets)). They live apart, in `angband-user-secrets`, where no pod runs and angband-authz may read every Secret. One External Secrets release has rights in **one** namespace, so this one gets its own, with a store role that reads `angband/<env>/users/` and nothing else. After the steps above:

```sh
kubectl create namespace angband-user-secrets          # the chart adopts it (its labels included)
helm upgrade trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 \
  --namespace cert-manager -f deploy/cert-manager/trust-manager.values.yaml \
  --set 'app.targetNamespaces={angband-agents,angband-egress,angband-user-secrets}'      # OrbStack
scripts/store.sh setup --env orbstack --egress-namespace angband-egress                  # again: the role angband-<env>-users
helm install external-secrets-users external-secrets/external-secrets --version 2.15.0 \
  --namespace external-secrets -f deploy/secret-store/external-secrets-users.values.yaml
```
Check: `scripts/check-prereqs.sh` shows `external-secrets-users` scoped to `angband-user-secrets`; after the sync, `kubectl -n angband-user-secrets get externalsecrets` says `SecretSynced` for each user who stored a value. Upgrade both releases together: the CRDs and the webhook are the first one's.

**With angband-api (`api.enabled`),** users store their own values through it (phase 8, step 6b). It needs three things, each safe to run again, and nothing restarts:

1. **The store lets it in:** the NetworkPolicy of `openbao.values.yaml` admits it from this version on.
   ```sh
   helm upgrade openbao openbao/openbao --version 0.30.8 -n openbao -f deploy/secret-store/openbao.values.yaml
   ```
2. **Its role,** `angband-<env>-api`: `scripts/store.sh setup --env orbstack --egress-namespace angband-egress`.
3. **The store CA in its namespace:** `angband-api` added to trust-manager's, which must exist.
   ```sh
   helm upgrade trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 \
     --namespace cert-manager -f deploy/cert-manager/trust-manager.values.yaml \
     --set 'app.targetNamespaces={angband-agents,angband-egress,angband-user-secrets,angband-api}'      # OrbStack
   ```

Check: `scripts/check-prereqs.sh` says `OpenBao lets angband-api in` and `trust-manager may write the store CA in angband-api`; once the chart is synced, `angband secrets` lists the names. Until all three are done, the API runs and only `/v1/me/secrets` answers 503.

**Coming from before phase 8's step 5b,** the users' ExternalSecrets were in the egress namespace. From `setup` on, the first ESO may no longer read the users' values: those ExternalSecrets show an error and their Secrets keep the last value, until the new chart is synced. Then remove them: `kubectl -n angband-egress delete externalsecrets -l app.kubernetes.io/managed-by=angband-users`.

## The web UI's database password

Only with `web.enabled` ([page 16](../../docs/guide/16-web.md)). The web UI and its PostgreSQL share one password, in their namespace
`angband-web`. Again its own External Secrets, with a store role that reads `angband/<env>/web/` and nothing else. After
the steps above, and before the chart turns the web UI on:

```sh
kubectl create namespace angband-web                   # the chart adopts it (its labels included)
helm upgrade trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 \
  --namespace cert-manager -f deploy/cert-manager/trust-manager.values.yaml \
  --set 'app.targetNamespaces={angband-agents,angband-egress,angband-user-secrets,angband-api,angband-web}'      # OrbStack
scripts/store.sh setup --env orbstack --egress-namespace angband-egress                  # again: the role angband-<env>-web
helm install external-secrets-web external-secrets/external-secrets --version 2.15.0 \
  --namespace external-secrets -f deploy/secret-store/external-secrets-web.values.yaml
openssl rand -hex 24 | scripts/store.sh put --env orbstack --web DATABASE_PASSWORD -     # nobody needs to know it
```
Check: `scripts/check-prereqs.sh` shows `external-secrets-web` scoped to `angband-web`; after the sync, `kubectl -n angband-web get
externalsecret angband-web-db` says `SecretSynced`. Upgrade the three releases together.

## The GitHub App's key in Transit

The App's private key can leave the KV engine for OpenBao's **Transit** engine. There it is **not exportable**: OpenBao signs the App's JWTs, and angband-authz sends only the text to sign. The key is then in no Kubernetes Secret, no file in angband-authz's pod and, once you delete the `.pem`, nowhere else.

**What `setup` makes for it** (from this phase on; run it again on an existing store):
- the Transit engine at `transit/`;
- the policy `angband-<env>-sign`: sign with `transit/keys/github-app-<env>` (SHA-256 only) and read its public half. Not export, not import, no other key, nothing in the KV engine;
- the role `angband-<env>-authz`: angband-authz's ServiceAccount in the egress namespace, audience `openbao`, tokens of 10 min;
- the writer token may also import into `github-app-<env>` (and read its public half).

**Switching an environment over:**

1. **Let angband-authz reach the store.** The store's NetworkPolicy admits it from this version of `openbao.values.yaml` on:
   ```sh
   helm upgrade openbao openbao/openbao --version 0.30.8 -n openbao -f deploy/secret-store/openbao.values.yaml
   ```
   Only the NetworkPolicy changes: the pod isn't restarted. If it is, unseal it.
2. **Setup again**, for the Transit engine and the role: `scripts/store.sh setup --env orbstack --egress-namespace angband-egress`.
3. **Import the key:**
   ```sh
   scripts/store.sh import-app-key --env orbstack ~/.config/angband-spike/github-app.pem
   ```
   It wraps the key on your machine for the store only (RSA-OAEP and AES key wrap: [`cmd/angband-transit-wrap`](../../cmd/angband-transit-wrap/main.go)) and prints the version and the key's fingerprint. Check: the fingerprint equals the `key` that angband-authz logs today with `github app token minted`.
4. **Turn it on in the chart**: `secretStore.transit.enabled: true` in the environment's values. angband-authz gets the store's address, its role and the store CA, and logs `secret store: Transit signing` at start-up.
5. **Change the catalog**: in the App's source, `privateKey: GITHUB_APP_PRIVATE_KEY` becomes `signer: {transit: {key: github-app-orbstack}}`. angband-authz reloads it. Check: the next `github app token minted` has the same `key` fingerprint.
6. **Remove the old copies**: `GITHUB_APP_PRIVATE_KEY` out of `secretStore.keys` (ESO then drops it from the Secret), `scripts/store.sh delete --env orbstack GITHUB_APP_PRIVATE_KEY`, and delete the `.pem`.

There is no backup of a key that can't be exported. If the store is lost, generate a new key on GitHub and import it: the App and its installations don't change.

**Rotating the key:**
1. Generate a second key on the App's GitHub page (two can be active).
2. `scripts/store.sh import-app-key --env <env> <new.pem>`: a new version; Transit signs with it from then on.
3. Wait for `github app token minted` with the new fingerprint, then delete the old key on GitHub, and the new `.pem`.

**Other organizations' keys** are `github-app-<env>_<owner>` (the owner lower-cased): `import-app-key --owner <Owner>`
by hand, or angband-api when an admin onboards one (`api.organizations.enabled`, step 14e). For that, `setup` gives
angband-api's policy `transit/wrapping_key` and `transit/keys/github-app-<env>_*`, to import and delete: **never the first key,
`github-app-<env>`, nor another environment's**, and it can't read a key, sign, or make one exportable ([learning 125](../../docs/learnings.md)).
A key the API makes signs nothing until a `GitHubInstallation` names it, and the chart's admission policy holds the API to its own name there.

**Deleting one** (an organization removed): an admin does it on the web UI, as they remove it or later ([page 16](../../docs/guide/16-web.md)). Or here, with the root token, once its
`GitHubInstallation` is gone:
```sh
scripts/store.sh delete-app-key --env <env> --owner <Owner>
```

## Day to day

| Task | How |
|---|---|
| **Change a value** | `scripts/store.sh put --env <env> <KEY> <file>`. ESO copies it within a minute, the kubelet updates angband-authz's files within about 2 more, and angband-authz reloads it: no restart |
| **After the store's pod restarts** (a node or laptop restart, an upgrade) | `scripts/store.sh unseal`. Meanwhile agents keep working on the last copied values; the `ExternalSecret` reports errors until it's unsealed |
| **Know it's working** | `scripts/check-prereqs.sh`: the ExternalSecret must have refreshed within 5 minutes. Don't rely on the `SecretStore`'s `Ready` (its check doesn't log in: it stayed `Ready` with the store sealed), nor on the `ExternalSecret`'s alone (it stays `Ready` when the controller is stopped, since nobody updates it) |
| Back up the data | `scripts/store.sh` has no backup command yet; a Raft snapshot (`bao operator raft snapshot save`, with the root token) is the way. Keep `~/.config/angband-store/` backed up in any case |
| The listener certificate was renewed (every year; 30 days before expiry) | OpenBao reads it at start-up and on SIGHUP: `kubectl -n openbao exec openbao-0 -- kill -HUP 1` |
| The writer token expired (31 days without a `put`) | `scripts/store.sh setup …` again makes a new one |
| Revoke the root token | possible once setup is done; a new one can be made later from the unseal key (`bao operator generate-root`) |

## Upgrades

Read the release notes first, then `helm upgrade` with the same arguments and the new `--version`. Upgrading OpenBao restarts its pod: unseal it afterwards.

## Not ArgoCD

Like cert-manager, these are cluster infrastructure with their own life cycle, and the store holds data that a re-sync must never touch. ArgoCD managing them is later platform work.
