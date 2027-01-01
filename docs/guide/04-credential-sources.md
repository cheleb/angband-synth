# 4. Credential sources

Each catalog secret declares where its value comes from. **Both a static and a minted source exist for each provider, and stay available side by side**: each agent is granted one or the other (T35, T46).

| Source | Value | Stored in the cluster | Lifetime | Used for |
|--------|-------|-----------------------|----------|----------|
| `file` | a Kubernetes Secret key | the value itself | until rotated | GitHub PAT, Anthropic API key, a Claude subscription's token ([page 12](12-claude-subscription.md)) |
| `anthropic-wif` | an Anthropic access token (`sk-ant-oat01-…`) | **nothing** | 600 s | Anthropic API |
| `github-app` | a GitHub installation token (`ghs_…`) | the App's private key | 1 h | GitHub API and git |

**Minted sources share one cache:**
- one exchange at a time (concurrent callers share the result);
- renewal at **80%** of the lifetime, at least 30 s before expiry;
- a cache per (secret, settings, scope), kept across catalog reloads;
- errors are errors: never a stale or empty token, and the request is denied.

The cache is in memory, so after a restart the first request waits for one exchange. `ANGBAND_MAX_TOKEN_CACHE` caps the cache for tests.

## `file`: static secrets

- The value is read when the catalog loads, and again whenever the mounted files change: angband-authz checks every 10 s, and parses the catalog again with the new values (no restart; unchanged token sources keep their caches). Whitespace and a UTF-8 BOM are stripped, a common cause of 401s.
- **Where values live (since phase 3):** in OpenBao, at `angband/<env>/<KEY>`. External Secrets copies them into `angband-real-secrets` every minute ([`deploy/secret-store/README.md`](../../deploy/secret-store/README.md)).
- **Loading and rotating:** `scripts/store.sh put --env <env> <KEY> <file>`. The value goes from your file to the store through a pipe: never on a command line, never printed. Measured: a new value reaches requests in 40–110 s (External Secrets' refresh, the kubelet's file update, angband-authz's check), with no failed request.
- **A person's Claude subscription** is a `file` secret too (`CLAUDE_OAUTH`): its token comes from `claude setup-token` on their machine, through `scripts/store.sh put --env <env> CLAUDE_OAUTH -`. Agents get it as `CLAUDE_CODE_OAUTH_TOKEN` ([page 12](12-claude-subscription.md)).
- **A personal secret** (`scope: user` in the catalog, phase 7g) has a value per user, at `angband/<env>/users/<id>/<KEY>` (`scripts/store.sh put --user <id>`). angband-authz takes the value of the agent's namespace's user, and refuses a grant whose user has none. Only a `file` secret can be personal: a minted token is the organization's.
- If the store or External Secrets is down, the Secret keeps its last values and agents keep working; `scripts/check-prereqs.sh` reports it.
- The spike's `scripts/load-secrets.sh` (local files straight into the Secret) is retired: External Secrets would overwrite its changes within a minute.

## `anthropic-wif`: workload identity federation

angband-authz proves its identity with **its own Kubernetes ServiceAccount token**, and Anthropic returns a short-lived access token. **No Anthropic secret is stored anywhere** (T37b: with the static key removed from the cluster, federated agents still work).

**The exchange:**
```
POST https://api.anthropic.com/v1/oauth/token
{ "grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer",
  "assertion": "<a fresh ServiceAccount JWT, audience https://api.anthropic.com>",
  "federation_rule_id": "fdrl_…", "organization_id": "…", "workspace_id": "wrkspc_…" }
→ { "access_token": "sk-ant-oat01-…", "token_type": "Bearer", "expires_in": 600 }
```
The agent's placeholder is sent as `Authorization: Bearer` (`ANTHROPIC_AUTH_TOKEN` in Claude Code), and the swapped token needs **no beta header**.

**Fresh tokens:**
- **A JWT carrying a `jti` can be exchanged only once.** Kubernetes ServiceAccount tokens carry one, so **request a new token through the TokenRequest API for every exchange**. Re-reading the mounted token file doesn't work, because the kubelet only rotates it occasionally.
- RBAC: `serviceaccounts/token: create`, with `resourceNames` limited to angband-authz's own ServiceAccount.
- **Measured:** with the cache capped at 60 s, 3 exchanges in about 140 s and **0 failed requests** (T34).

**A private cluster works:**
- Anthropic never connects to the cluster. Upload the cluster's **public keys** once (`jwks: {type: inline}`). The issuer URL is only compared, as text, with the token's `iss`.
  - The keys are at `kubectl get --raw /openid/v1/jwks`.
  - The issuer is at `kubectl get --raw /.well-known/openid-configuration` (OrbStack's is `https://kubernetes.default.svc.cluster.local`).
- Inline keys never refresh by themselves. **Re-upload them after the cluster's signing key rotates**, to every
  Anthropic organization that trusts the cluster: [the runbook](09-operations.md#the-clusters-signing-key-rotated).
- The only network need is **outbound** access to `api.anthropic.com`, through the gateway's pass-through listener ([page 2](02-istio-egress-gateway.md)).

**Account and setup requirements (found the hard way):**
- **A Team (or larger) organization is required.** On an *individual* account, the federation endpoints return `404 not_found_error` even with a valid admin token. Converting the organization to a Team fixed it.
- **The Console's "Connect workload" wizard only accepts publicly reachable issuers.** It won't submit unless you confirm the discovery document and JWKS are reachable from the internet. For a private cluster, **use the Admin API** (`scripts/wif-setup.sh --apply`), which accepts inline keys.
- **Admin API access:**
  1. install the `ant` CLI (`brew install anthropics/tap/ant`);
  2. log in with `ant auth login --profile admin --scope "org:admin"`;
  3. get the token with `ant auth print-credentials --profile admin --access-token`.

  The federation endpoints accept **OAuth tokens only**, not Admin API keys. Pass the token to curl in a header file (`-H @file`, mode 600), never on the command line.
- **The rule we use:**

  | Field | Value |
  |---|---|
  | `match.subject_prefix` | `system:serviceaccount:<egress-ns>:angband-authz` (exact, no `*`) |
  | `match.audience` | `https://api.anthropic.com` |
  | `oauth_scope` | `workspace:inference` (Messages, token counting and Models only) |
  | `token_lifetime_seconds` | `600` |
  | `workspace_id` | set; the target service account must be a member of that workspace |

**Errors:**
- **Refusals are an opaque `401 Authentication failed`.** The reason (an unknown `kid`, a mismatched subject, a missing workspace…) is only shown in the Console's **authentication history**. Keep the `request_id`.
- **IDs are validated more strictly than their prefix.** An invented `fdrl_…` is refused as **malformed** (`400`) before authentication. To test a real refusal, use a **wrong organization ID**: it's well-formed and gets the `401` (T36).
- The `400` messages are explicit (for example "federation_rule_id is not a well-formed fdrl_ tagged ID"). Use them to catch configuration mistakes.

### More Anthropic organizations

The catalog's `anthropic-wif` secret names one organization. **Another one is an `AnthropicOrganization` object**
(cluster-scoped, `kubectl get anthorg`; [plans/anthropic-organizations.md](../../plans/anthropic-organizations.md),
step 16): its organization, federation rule, and optionally its workspace and service account. IDs only: the exchange
needs no secret, and the token endpoint and audience are the catalog's, unless the object sets its own (`audience`,
`tokenUrl`, step 17a: a federation rule that asks for another audience; the endpoint only on a host angband-authz may
call, or the object is `Refused`).

```yaml
apiVersion: angband.io/v1alpha1
kind: AnthropicOrganization
metadata: {name: acme}                  # a DNS label: GitHub organizations name it
spec:
  organizationId: 3f2a9c1e-…
  federationRuleId: fdrl_…              # its rule, trusting this cluster's angband-authz (the rule above)
  workspaceId: wrkspc_…                 # where the usage shows
```

- **Its organization sets it up first,** as above: a Team organization, a federation rule for this cluster's issuer
  and keys, and the subject `system:serviceaccount:<egress-ns>:angband-authz`. Then the object.
- **angband-authz checks it** within seconds, and every 10 minutes: one exchange with its IDs, the token dropped.
  `kubectl get anthorg` shows `Accepted`: `Valid`; `Refused`, with Anthropic's answer (an unknown rule, an
  organization that doesn't trust this cluster: read its authentication history); `Unreachable`, tried again; or
  `NoCatalog`, with no `anthropic-wif` secret in the catalog to take the endpoint from, or one whose endpoint
  angband-authz may not call (saying which). An accepted one that
  Anthropic can't be asked about later stays accepted: an outage doesn't cut its agents off, and a changed spec is
  checked anew.
- **A GitHub organization names one** in its `GitHubInstallation`, `spec.anthropic: acme`, and its repositories'
  federated tokens come from it (step 16b). For each grant with an `anthropic-wif` secret, angband-authz takes the
  organization from the grant's repository (`angband.io/repo`):

  | The repository's owner | Its federated tokens |
  |---|---|
  | one whose accepted `GitHubInstallation` links an accepted `AnthropicOrganization` | that organization's IDs, at the catalog secret's token endpoint and audience (or the organization's own, `tokenUrl`, `audience`) |
  | the catalog's own installation's, on a catalog with IDs of its own (before step 17, or rolled back) | the catalog's settings, as before |
  | another, unlinked, or linked to one that isn't accepted, or with no accepted installation | none: the grant isn't accepted (`NoAnthropicOrganization`), saying which and what to do |

  On a catalog with IDs of its own, a grant naming no repository spends the catalog's, and so does any owner when the
  catalog names no `owner` and Angband has no installation on it (one organization, as before).
- **A catalog with no Anthropic organization of its own,** the default since step 17
  ([below](#a-catalog-with-no-organization-of-its-own)):
  an `anthropic-wif` secret with no IDs (`source: {type: anthropic-wif}`, an endpoint and audience at most) is the
  defaults only. Every federated token is then a linked organization's, with no fallback: the catalog's own
  organization gets none (`NoAnthropicOrganization`, until it is a `GitHubInstallation` like the others), nor a grant
  naming no repository (`NoRepository`, the shared namespace's). angband-authz logs `anthropic-wif secret: linked
  organizations only` (T157).
- **An admin adds it,** or an operator (step 17e, [plans/catalog-free-organizations.md](../../plans/catalog-free-organizations.md),
  decision 7), once its admins have set up the rule: `angband organizations anthropic add acme --organization-id
  3f2a9c1e-… --federation-rule fdrl_… [--workspace wrkspc_…] [--service-account svac_…]`, or the web UI's
  *Organizations*, *Add an Anthropic organization*. angband-api writes the object as that admin, labelled
  `angband.io/created-by: angband-api`; the CLI and the page wait for the check. Its IDs are never shown again, and an
  endpoint of its own (`tokenUrl`, `audience`) stays an operator's: the admission policy refuses an admin's object
  with one, any change to one, and the removal of one an operator applied. Adding gives nothing the organization
  didn't already give: without its rule trusting this cluster, it's only `Refused`. **Removing** one added this way
  (`angband organizations anthropic remove acme`, or the page) needs no organization linked to it: angband-api names
  those to unlink first. Its rule stays in its Anthropic Console, for its admins to delete.
- **An admin links it** (16c): `angband organizations anthropic <org> acme` (or `none`), or the web UI's
  *Organizations*; `angband organizations anthropic` lists the objects: names, states, who added them and which
  organizations link each, never their IDs. Only to one that is
  `Valid`. An operator still can by hand: `kubectl patch ghi <name> --type merge -p '{"spec":{"anthropic":"acme"}}'`.
  Unlinked, angband-api refuses the organization's access there in words: a user's grant of it, and `up`/`extend`
  with `federated`. The grant isn't touched: same secret, same placeholder; angband-authz picks the
  token, and caches one per organization.
- **The cluster's keys** go to each organization's rule: after a rotation of the signing key, upload them to every
  one of them ([the runbook](09-operations.md#the-clusters-signing-key-rotated)). Each has its own admin, so its own
  admin token.

## Google Cloud projects

An organization's Gemini access is a Google Cloud project whose **workload identity pool trusts this cluster**. angband-authz exchanges its
ServiceAccount token for a Google access token, as it does with Anthropic, and there is no key to store. Agents and runs ask for
it with the choice `gemini=federated` ([page 17](17-antigravity.md#on-your-organizations-gemini)). Plan: [plans/antigravity-harness.md](../../plans/antigravity-harness.md), step 18d.

```yaml
apiVersion: angband.io/v1alpha1
kind: GoogleCloudProject
metadata: {name: acme}                  # a DNS label: GitHub organizations name it (spec.google)
spec:
  projectId: acme-gemini
  projectNumber: "100000000001"
  pool: angband                         # its workload identity pool
  provider: orbstack                    # the pool's provider with this cluster's issuer and public keys
  location: global                      # where Vertex AI answers (the default)
```

- **Its organization sets it up first:** a project with billing; a pool, and an OIDC provider with this cluster's issuer, its public keys (uploaded:
  Google can't reach the cluster) and the default audience; then, for the subject `system:serviceaccount:<egress-ns>:angband-authz`,
  the roles `roles/aiplatform.user` and `roles/serviceusage.serviceUsageConsumer`. No Google service account is needed.
- **An admin adds it** (18e): `angband organizations google add acme --project-id … --project-number … --pool … --provider …`. The CLI waits for
  the check; the IDs are written to the cluster and never listed. `angband organizations google` lists the projects, and `remove acme` takes away one
  added there, once no organization is linked to it. An admin can't change one, nor choose another `location`: those are an operator's.
- **Or an operator applies the object:** `scripts/render-google-cloud-project.sh acme | kubectl apply -f -`, from the IDs in
  `~/.config/angband-catalog/<kube context>/gcp_acme.env`. They aren't secret, but they are private: never in git.
- **angband-authz checks it** within seconds, and every 10 minutes: one exchange, the token dropped. `kubectl get gcproj` shows `Accepted`:
  `Valid`; `Refused`, with Google's answer (an unknown pool or provider, or one that doesn't trust this cluster); or `Unreachable`, tried again.
  An accepted one stays accepted while Google can't be reached. **`Valid` doesn't say the roles are there:** a missing one only shows at the first
  call to Vertex AI.
- **An admin links it** to a GitHub organization (18e): `angband organizations google <org> acme` (or `none`). **Everyone already granted the
  organization's access there may use the project at once,** at its expense: the CLI names them, and asks first (`--yes` doesn't); the web UI's page of
  the organization names them too, and its *AI providers* tab adds and removes projects. An operator can
  still use `kubectl patch ghi <name> --type merge -p '{"spec":{"google":"acme"}}'`.
- **The link protects the project: no link, no Google access, whoever holds a grant.** In the catalog, `GOOGLE_FEDERATED` has the source
  `{type: google-wif}`, with no setting and no fallback. angband-authz takes the project from the grant's repository (`angband.io/repo`), and
  a grant whose organization isn't linked to an accepted project isn't accepted at all (`NoGoogleCloudProject`; `NoRepository` when it names
  none). Someone's grant of the organization's access, for agents or runs, is needed too: it is the same one as Claude's.
- **An agent's own token request is answered by angband-authz.** `agy` asks `oauth2.googleapis.com/token` for a token before it calls Vertex AI.
  For a grant that holds the secret, angband-authz answers with the placeholder (`answer` in its log), and swaps it on
  `aiplatform.googleapis.com`; anything else there gets a 403. The provider is marked `answered: true`: the gateway has no route to Google for it.
- **Google's token endpoint is fixed,** `https://sts.googleapis.com/v1/token`: no object can send angband-authz's identity elsewhere. The chart's
  `tokenHosts` passes it through the gateway for angband-authz alone; no profile may name it.
- **The cluster's keys** go to each project's provider again after a rotation ([the runbook](09-operations.md#the-clusters-signing-key-rotated)).

## `github-app`: installation tokens

As far as we know, GitHub doesn't accept tokens from another identity provider. A **GitHub App** is the way to short-lived GitHub credentials. Its private key is the one stored secret, never granted to an agent, and in one of two places:

| Catalog | Where the key is | Who signs |
|---|---|---|
| `privateKey: GITHUB_APP_PRIVATE_KEY` | a file in angband-authz's Secret | angband-authz |
| `signer: {transit: {key: github-app-<env>}}` | the secret store's Transit engine, not exportable | the store: angband-authz sends the JWT's header and claims, gets the signature back |

With Transit, angband-authz logs in to the store with a short ServiceAccount token (audience `openbao`, role `angband-<env>-authz`) and keeps the store token until shortly before it expires. If the store is unreachable or sealed, no new App token can be minted: cached ones keep working until they expire, then App requests are denied (`credential_unavailable`), and `AngbandMintFailures` fires. The `key` in `github app token minted` is the same fingerprint either way, so a switch or a rotation shows in the log. How to switch: [deploy/secret-store/README.md](../../deploy/secret-store/README.md#the-github-apps-key-in-transit).

**The exchange:**
1. **An App JWT**, signed RS256 (by angband-authz or by Transit):
   - `iss` = the client ID;
   - `iat` backdated 60 s for clock skew;
   - `exp` at most 10 min later;
   - a new one for each exchange.
2. `POST https://api.github.com/app/installations/{id}/access_tokens`, with `Accept: application/vnd.github+json` and `X-GitHub-Api-Version: 2022-11-28`, and a body that narrows the token:
   ```json
   {"repositories": ["angband-spike"], "permissions": {"contents": "read"}}
   ```
3. `201` with `token` (`ghs_…`), `expires_at` (1 h), and the effective `permissions` and `repositories`.

**Narrowing:**
- One App and one key serve every scope: each request says which repositories and permissions it wants.
- GitHub **adds `metadata:read`** on its own.
- A token can never exceed the App's own permissions (T44: `Resource not accessible by integration`).
- The App's installation is the limit; the catalog may add a `repositories` **ceiling**, optional and unused since decision 33. An agent's grant narrows to its own repository ([page 5](05-grants.md)). Agents with the same scope share one token; different scopes get different tokens (T65).

**What a refusal looks like:**

| Case | GitHub's answer |
|------|-----------------|
| A repo outside the token | `404`, not `403` (T42) |
| A push with `contents:read` | `403` (T43) |
| An unknown installation | `404` at minting time (T47) |

**Other organizations** ([plans/several-organizations.md](../../plans/several-organizations.md), step 14a; T145):
- The catalog's `github-app` secrets say **what** a token may do (permissions, `installation: true`); their
  `clientId`, `installationId` and key are **one** installation, the first. `owner` names its account (optional: with
  it, `owner/repo` of that account means this installation).
- **Or none,** the default since step 17 ([below](#a-catalog-with-no-organization-of-its-own)): a
  `github-app` secret with no `clientId`, `installationId`, key or `owner` only says what the organizations'
  installations ask for. Every organization is then a `GitHubInstallation`; a scope names `owner/repo`
  (`OwnerRequired` otherwise), and an unscoped secret (`installation: true`) is used through each owner's placeholder,
  its plain one meaning none. It needs the secret store (Transit), which signs for every App.
- Another organization is a cluster object, a **`GitHubInstallation`** named after its owner (lower-cased): its App's
  `clientId`, its `installationId`, and its key in Transit (`github-app-<env>_<owner>`). The catalog's secrets apply to
  it, with their own permissions. **Adding one by hand** (step 14d): its key with `scripts/store.sh import-app-key
  --owner`, its object from `scripts/render-installation.sh <env> <owner>`
  ([another organization](../onboard-organization.md#another-organization)). **Or through angband-api** (step 14e,
  `angband organizations add <owner>`): GitHub makes the App from Angband's manifest, the API imports its key and
  writes the object, labelled `angband.io/created-by: angband-api`
  ([through angband-api](../onboard-organization.md#through-angband-api), [page 15](15-api.md#organizations-onboarded-by-an-admin-step-14e)).
- **angband-authz checks it:** it asks GitHub, as that App (a JWT signed with the object's key), `GET
  /app/installations/{id}`, and accepts it only if the installation's account is the owner. Its
  `status.conditions[Accepted]` says why not:

  | Reason | Meaning |
  |--------|---------|
  | `Valid` | GitHub says the installation is the owner's |
  | `WrongAccount` | it's another account's |
  | `NotFound` | the App has no such installation |
  | `Unauthorized` | GitHub refused the JWT: the key isn't that App's |
  | `Duplicate` | the owner is the catalog's own installation |
  | `AwaitingApp` | no App yet (`clientId`, `signer`): an admin accepted its `onboarder`, who makes it ([plan](../../plans/organization-requests.md); nothing writes one yet) |
  | `NotInstalled` | no `installationId` yet |
  | `NoSigner`, `NoCatalog`, `Unreachable` | no store to sign with, no `github-app` secret to say where GitHub is, GitHub not reached (tried again within 20 seconds; every object every 10 minutes) |
- **The grant's scope picks the installation**, never the request: `owner/repo` is that owner's; a short name is the
  catalog's own installation, when it has one (`OwnerRequired` otherwise). Each owner's repositories get their own token, from their own installation.
- **Angband's writers name a repository in full when an installation names its owner** (step 14b, T146): angband-api in
  the users' grants (`up`, and `extend`, which rewrites a short name from before), angband-users in the controller's,
  the controller's runs as its watched list does. They read the catalog's `owner`s and the `GitHubInstallation`
  objects. Once the catalog names its own, a repository of an owner nothing names is refused rather than written
  short: a short name would be the catalog's organization's repository of that name. A catalog with no installation of
  its own (step 17) is the same: every name full, an owner no object names refused. Only a catalog whose installation
  names no `owner` (before step 14) keeps short names.
- **angband-api and the controller ask GitHub through the right installation** (step 14c, T147): angband-api with an
  accepted organization's own `GITHUB_APP_CHECK` placeholder (refusing, with `409`, an organization with no accepted
  installation), the controller with each watched organization's `GITHUB_APP_TRIGGERS` placeholder. On a catalog with an installation of its own, **add
  its `owner` before a second organization**: without it, the catalog's own repositories have no owner
  placeholder, and the controller's grant, spanning two installations, has no plain one.
- **A placeholder per owner:** `ANGBAND_PH_<NAME>__<OWNER>` (the owner upper-cased, `-` as `_`). The plain placeholder
  means the scope's only owner; with several owners it's denied (`ambiguous_installation`). An owner outside the
  scope is denied (`owner_not_in_scope`). Unscoped, an `installation: true` secret's plain placeholder is the first
  installation, and each accepted organization's placeholder its whole installation.

**Clients:**
- `git` takes the token as the password, with username `x-access-token`;
- `gh api` works;
- **`gh auth status` works too**, showing `<app>[bot]`. We had expected it to fail on `/user`.

**Setting up the App:**
- The form requires a Homepage URL, even though it's unused.
- Turn the webhook **off** (untick "Active"), or the form also asks for a webhook URL.
- Grant only what agents need (we used Contents: Read and write, plus Metadata: Read).
- Install it on chosen repositories.
- The **installation ID** is the number at the end of the installation's settings URL. The **client ID** is on the App's page. Both are identifiers, not secrets.
- Save the private key with `chmod 600`, and load it with `--from-file`.

## A catalog with no organization of its own

Since step 17 ([plans/catalog-free-organizations.md](../../plans/catalog-free-organizations.md)) the catalog holds no
private ID. It says what a token may do and where it's asked for; the organizations are cluster objects:

| What | Where |
|------|-------|
| Each GitHub organization | a `GitHubInstallation`, the first one included (`scripts/render-installation.sh --first <env> <Owner>` from `github-app.env`, with the catalog's Transit key; the others from `github-app_<owner>.env`, or onboarded through angband-api) |
| Each Anthropic organization | an `AnthropicOrganization` (`scripts/render-anthropic-organization.sh <name>`, from `wif_<name>.env`) |
| Which Anthropic organization a GitHub organization spends | its `GitHubInstallation`'s `spec.anthropic` (`--anthropic <name>` when rendering it, or an admin's link) |
| The catalog | `scripts/render-grants.sh <env>`: every `github-app` secret a template (permissions, hosts), the `anthropic-wif` secret its endpoint and audience only. No file needed |

- **No fallback:** an owner with no accepted installation gets no GitHub token, and one unlinked no federated token,
  whatever the catalog says. A grant naming no repository gets no federated token (`NoRepository`): the shared
  namespace holds the controller and its grant, no agents.
- **Names are always full** (`owner/repo`): angband-api, angband-users and the controller write them so, and angband-authz
  refuses a short one in a grant written by hand (`OwnerRequired`).
- **angband-authz logs** `anthropic-wif secret: linked organizations only` and `github-app secret: organizations'
  installations only` at start. The organizations' own placeholders are the only way to an unscoped secret.
- **An older catalog still reads as before** (an installation or IDs of its own): `scripts/render-grants.sh --with-ids
  <env>` renders one, the rollback. angband-api then lists its organization first, with no link and a `detail`
  saying what it is (an admin can't link it: an operator makes it an object first).
- **Moving an environment** is one apply: the catalog re-rendered and the first organization's object together
  ([docs/installation.md, part AA](../installation.md#aa-organizations-without-the-catalogs-on-orbstack)).

## Choosing between them

| | Static (`file`) | Minted (`anthropic-wif`, `github-app`) |
|--|--|--|
| Stored secret | the credential itself | nothing (federation), or one App key (GitHub) |
| If it leaked from the cluster | valid until revoked | valid at most 10 min / 1 h |
| Narrowing | fixed at creation | per agent (GitHub repositories) |
| Setup | trivial | an organization setting or a GitHub App |
| Attribution upstream | the key's owner | one service account (Anthropic) or the App's bot (GitHub). Per-agent attribution stays in our logs. |
