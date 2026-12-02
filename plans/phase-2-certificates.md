# Phase 2: certificates

**Status: done (2026-12-02).** Part of [`PLAN.md`](../PLAN.md).

## Goal

The gateway's certificate and the CA that agents trust come from **cert-manager** and **trust-manager**, not from `openssl` on a laptop:
- the CA's private key is generated in the cluster and never leaves it;
- the gateway certificate's names are generated from the chart's provider list, so adding a host is one change in git;
- the CA certificate reaches each agents' namespace through a trust-manager `Bundle`, replacing `load-ca.sh`;
- renewing the gateway certificate causes **no failed requests**;
- **the CA's key is replaced on a schedule**, by a cron job, also with no failed requests.

## What exists today (checked 2026-12-02)

- **Neither cert-manager nor trust-manager is installed** on OrbStack. Newest charts: cert-manager **v1.21.3**, trust-manager **v0.26.0** (`oci://quay.io/jetstack/charts/*`).
- trust-manager 0.26 serves `Bundle` (`trust.cert-manager.io/v1alpha1`, **cluster-scoped**). It reads its sources from one **trust namespace** (`cert-manager` by default), and can be limited to a list of target namespaces (`app.targetNamespaces`).
- `spike/secret-injection/ca/make-ca.sh` makes:
  - the CA `CN=Angband Spike CA` (ECDSA P-256, expires 2027-02-27; the key is on the laptop);
  - the gateway certificate for the five spike hosts, with the chain (leaf + CA).
- `load-ca.sh` loads them into:
  - the Secret `angband-mitm` in the egress namespace (the chart's `gateway.tlsSecret`, used by the Gateway's `credentialName`);
  - the ConfigMap `angband-ca` (key `ca.crt`) in the agents' namespace.
- Agent pods mount `angband-ca` as a directory (`/etc/angband`, **not** `subPath`), so the kubelet updates the file in place when the ConfigMap changes. Tools read it through `SSL_CERT_FILE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` and `NODE_OPTIONS=--use-openssl-ca`.
- The gateway's service account may read every Secret in the egress namespace (istiod's SDS needs `list`/`watch`, so this can't be narrowed by name).
- The suite checks the CA's name: T1b expects the issuer `CN=Angband Spike CA`.

## Decisions

| # | Question | Decision |
|---|----------|----------|
| 1 | **Who installs cert-manager and trust-manager** | **Decided: you, with `helm`, outside ArgoCD, from the instructions in `deploy/cert-manager/README.md`.** Both are cluster infrastructure (CRDs, webhooks, cluster-wide RBAC), like Istio. ArgoCD managing them is the same later platform work. |
| 2 | **Where the CA's key lives** | **Decided: a Secret in the `cert-manager` namespace, behind the `ClusterIssuer` `angband-ca`.** Only cert-manager and cluster admins can read it. Rejected: a namespaced `Issuer` in the egress namespace, where the gateway's service account could read the key. Possible later: **Vault's PKI engine** (if phase 3 brings Vault), an offline root with an in-cluster intermediate, or a hardware-backed CA. The chart names only the issuer, so each would change the issuer behind `angband-ca`, not Angband. |
| 3 | **The CA's name** | **Decided: `CN=Angband CA`.** T1b checks the old name, so the frozen suite runs through the test copy (which already renames the gateway Deployment) with that string changed too. |
| 4 | **Lifetimes and the key replacement** | **Decided.** Gateway certificate: **30 days, renewed 10 days before expiry, a new key each time** (cert-manager). CA: **a new key every 180 days**, replaced by a **cron job** with an overlap (step 5). Each CA certificate is valid 1 year, so it never expires while the cron job works. If the cron job stops, cert-manager renews it 3 months before expiry **with the same key**, which changes nothing for agents, and the prerequisite check reports the overdue rotation. |
| 5 | **trust-manager's reach** | **Decided: limited to the agents' namespaces** (`app.targetNamespaces`). Adding an agents' namespace means a `helm upgrade`. |

## What is where

| Piece | Owner | Where it's defined |
|---|---|---|
| cert-manager, trust-manager | **you, with `helm`** | `deploy/cert-manager/{cert-manager,trust-manager}.values.yaml`; versions and commands in `deploy/cert-manager/README.md` |
| The bootstrap self-signed `ClusterIssuer`, and the `ClusterIssuer` `angband-ca` | **you**, once per cluster: `angband-rotate-ca init` | created by the command, never in git |
| The CA `Certificate`s and their Secrets (`angband-ca-<date>`, in `cert-manager`). Each Secret carries the label `angband.io/trusted-ca`: one CA normally, two during a rotation | **the rotation job** (the first one: `angband-rotate-ca init`) | created by the job, never in git |
| The gateway `Certificate` (names from `providers`), its Secret `angband-mitm` | ArgoCD (the Secret: cert-manager) | Angband chart, `templates/certificate.yaml` |
| The `Bundle` `angband-ca`: every Secret and ConfigMap labelled `angband.io/trusted-ca` in `cert-manager` → ConfigMap `angband-ca` in the agents' namespaces | ArgoCD (the ConfigMaps: trust-manager) | Angband chart, `templates/bundle.yaml` |
| The real-values Secret | manual | phase 3 |

**Why the rotation touches no git file:** the chart names only the `ClusterIssuer` `angband-ca` and the label `angband.io/trusted-ca`. A rotation creates and deletes labelled CAs, and repoints the issuer. You own those, so the cron job and ArgoCD never edit the same thing.

**Why the rotation reads no Secret** (changed during step 1, from a trust ConfigMap the job would fill): trust-manager 0.26 selects its sources by label, so a new CA joins the bundle when it's created, and leaves it when its `Certificate` is deleted (cert-manager's `enableCertificateOwnerRef` deletes the Secret with it). The job learns a CA's certificate from its CertificateRequest, and its key's age from its Certificate. Its token therefore needs no right on Secrets, and can't leak the CA's key.

The AppProject `angband` gains two kinds:
- `cert-manager.io/Certificate`, namespaced;
- `trust.cert-manager.io/Bundle`, cluster-scoped.

It doesn't gain `ClusterIssuer`.

## Steps

Each step is a commit.

### 1. The cert-manager prerequisite, and your install instructions

- `deploy/cert-manager/`:
  - `cert-manager.values.yaml`: `crds.enabled: true`, `crds.keep: true`, `enableCertificateOwnerRef: true`;
  - `trust-manager.values.yaml`: `app.trust.namespace: cert-manager`, `app.targetNamespaces: [<agents' namespaces>]`, `secretTargets.enabled: false`, `defaultPackage.enabled: false`;
  - **`README.md`: your instructions.** The exact commands, in order, each followed by what to check:
    1. `helm install cert-manager oci://quay.io/jetstack/charts/cert-manager --version v1.21.3 -n cert-manager --create-namespace -f deploy/cert-manager/cert-manager.values.yaml`;
    2. `helm install trust-manager oci://quay.io/jetstack/charts/trust-manager --version v0.26.0 -n cert-manager -f deploy/cert-manager/trust-manager.values.yaml`;
    3. `angband-rotate-ca init`: the bootstrap issuer, the first CA, the issuer `angband-ca`;
    4. `scripts/check-prereqs.sh`.

    It also covers upgrades (`helm upgrade`, after reading the release notes) and adding an agents' namespace.
- **The prerequisite check** grows into `cmd/angband-check-prereqs` (`scripts/check-prereqs.sh`). `check-istio.sh` stays, as a wrapper of its Istio part. The new checks:
  - cert-manager's and trust-manager's Deployments are ready, and their versions;
  - the `ClusterIssuer` `angband-ca` is `Ready`;
  - the issuer's CA `Certificate` is `Ready`;
  - trust-manager's target namespaces include the chart's agents' namespace;
  - **the current CA key is younger than 200 days**, i.e. the rotation job is running.
- **Check:** passes on OrbStack after the install; fails for each missing piece, naming it.

### 2. The chart: the gateway certificate and the bundle

- `templates/certificate.yaml`: a `Certificate` in the egress namespace:
  - `secretName: {{ gateway.tlsSecret }}`;
  - `dnsNames` from `providers` (the same list that generates the gateway servers);
  - `issuerRef: {kind: ClusterIssuer, name: {{ pki.issuer }}}`;
  - ECDSA P-256, 30 days, renewed 10 days before expiry, `rotationPolicy: Always`.
- `templates/bundle.yaml`: the `Bundle` `angband-ca`:
  - sources, in the trust namespace: Secrets labelled `angband.io/trusted-ca` (key `tls.crt`), and ConfigMaps with the same label (key `ca.crt`, for a CA from outside, such as the spike's during the takeover);
  - target: ConfigMap key `ca.crt`, in namespaces labelled `angband.io/agents: "true"` (the chart adds the label to the agents' namespace).
- `pki.enabled` (default `true`). `false` keeps phase 1's manual Secret and ConfigMap, for a cluster without cert-manager.
- **Check:**
  - CI renders both values files;
  - `kubeconform` validates the two new kinds against the CRDs catalog;
  - **a unit check:** each name in `providers` appears in `dnsNames`.

### 3. Takeover on OrbStack, with no outage

Running agents trust only the spike CA. The new CA must reach them **before** the gateway serves a certificate signed by it. The order:

1. **You** follow `deploy/cert-manager/README.md` (step 1), and run the check.
2. **You** load the spike CA's **certificate** (public, no key) as a ConfigMap labelled `angband.io/trusted-ca` in `cert-manager`.
3. Merge, and let ArgoCD sync. The `Bundle` takes over the ConfigMap `angband-ca`, which now holds **both** CAs. The `Certificate` replaces the Secret `angband-mitm` with a leaf signed by the new CA, and istiod pushes it to the gateway, with no restart.
4. Check from an agent pod:
   - the new chain is served (issuer `CN=Angband CA`);
   - requests succeed;
   - a loop of requests running through steps 3–5 sees no failure.
5. **You** delete that ConfigMap. The bundle now holds only the new CA.

**Checks:**
- the spike suite **109/109** (through the copy: the Deployment name, and T1b's CA name);
- `load-ca.sh` isn't run, and the laptop's CA key is no longer used;
- adding a host to `providers` adds it to the served certificate (`openssl s_client` from an agent pod).

### 4. Renewal under load

- A request loop from two agent pods (about 5 requests per second, through the GitHub and Anthropic routes, the latter by API key) while forcing a renewal with `cmctl renew`. The renewal must take cert-manager's normal path; deleting the Secret wouldn't test it.
- **Checks:**
  - **zero failed requests**;
  - the served certificate's serial number changes;
  - the gateway pod wasn't restarted.
- Then a short-lived run: the certificate's `duration` set to 1 hour and `renewBefore` to 50 minutes through a test values override. cert-manager then renews it on its own every ~10 minutes; watch 3 renewals under the loop. Revert the override afterwards.

### 5. The CA key rotation, by cron

**`cmd/angband-rotate-ca`** (Go, like the checks; `scripts/rotate-ca.sh` wraps it). Each run looks at the current state and **advances at most one stage**, so it's safe to run often, and to run again after a failure:

| Stage | When | What the run does |
|---|---|---|
| **steady** → **overlap** | the current CA key is older than `--max-age` (180 days) | creates a new CA `Certificate` `angband-ca-<date>` (a new key). Its Secret is labelled, so the bundle now carries both |
| **overlap** → **switched** | the new CA is in **every** agents' namespace's `angband-ca` ConfigMap, and `--overlap` (2 days) has passed | points the `ClusterIssuer` `angband-ca` at the new CA's Secret, and renews the gateway `Certificate` (the same call as `cmctl renew`). The gateway serves a leaf from the new CA |
| **switched** → **steady** | the served leaf is signed by the new CA, and `--hold` (1 day) has passed | deletes the old CA `Certificate` (and so its Secret): the bundle drops it |

- The stage and its start time are annotations on the `ClusterIssuer` `angband-ca`. `angband-rotate-ca status` prints them; `--dry-run` says what the next run would do.
- **The overlap and hold periods are for long-running processes.** The kubelet refreshes mounted files within about a minute, but a process that read its CA file at start-up keeps the old list. With two days of overlap, an agent session started before the rotation keeps working through it, unless it runs longer than that.
- **It runs with its own narrow rights,** not your admin kubeconfig:
  - `Certificate`s (create, delete) and `CertificateRequest`s (read) in `cert-manager`, `ConfigMap`s `angband-ca` (read) in the agents' namespaces, **no Secret**;
  - the `ClusterIssuer` `angband-ca`;
  - the gateway `Certificate`'s status.

  The README sets up a ServiceAccount bound to that role, and a kubeconfig with its token, for the cron job.
- **Unit tests:** the stage machine (each transition, each "not yet" condition, a run after a partial failure), against a fake client.

**Your crontab instructions** (in `deploy/cert-manager/README.md`):
```
go build -o ~/bin/angband-rotate-ca ./cmd/angband-rotate-ca     # once, and after each update
crontab -e
# every day at 03:17: advance the CA rotation by at most one stage
17 3 * * * KUBECONFIG=$HOME/.kube/angband-rotate-ca ~/bin/angband-rotate-ca run >> $HOME/.angband/rotate-ca.log 2>&1
```
The README also covers:
- how to read the log;
- how to check that it runs (`angband-rotate-ca status`, and the prerequisite check's age test);
- how to force a rotation now (`--max-age 0`).

**Checks**, with short periods (`--max-age 0 --overlap 2m --hold 2m`) and the request loop running:
- a complete rotation in three runs: **zero failed requests**; the gateway's leaf issued by the new CA; one labelled CA left at the end;
- **a run that comes too early does nothing** (before the overlap is over, before the new CA has reached every namespace);
- **a run interrupted** (killed) after creating the new CA is completed by the next run;
- afterwards, a certificate signed by the old CA is refused by an agent (`curl` against a test listener, exit 60);
- **long-running processes:** a `claude` session started before the rotation, still running after it. Does it need a restart? The result goes in the README;
- the cron line itself, run once by `cron` on the laptop (with the short periods).

### 6. A fresh cluster

- kind, as in phase 1:
  - the prerequisites: Istio, then cert-manager and trust-manager by the README;
  - ArgoCD and `render-argocd.sh kind`;
  - **only the real-values Secret loaded by hand**.
- **Checks:**
  - Synced/Healthy;
  - the suite without 6b, with the test agents created first (phase 1 lesson): every test passes except those needing federation.

## Done when

- [x] `deploy/cert-manager/README.md`: you installed from it, on OrbStack and kind, without other help.
- [x] The prerequisite check passes, and names each missing piece, including an overdue rotation.
- [x] CI renders and validates both values files with the new kinds; every provider host is in the certificate.
- [x] OrbStack: taken over with no failed request; the suite 109/109; no `load-ca.sh`.
- [x] A forced renewal and three automatic short-lived renewals: zero failed requests, no gateway restart.
- [x] The CA rotation:
  - a complete rotation with zero failed requests, and the old CA refused afterwards;
  - early runs do nothing, and an interrupted run is recovered;
  - the long-running process result recorded;
  - the cron line runs.
- [x] kind: from git plus the prerequisites and the real-values Secret only; the suite passes except federation.
- [x] Docs:
  - `docs/guide/02-istio-egress-gateway.md` (the gateway certificate) and `06-agents.md` (the CA bundle) updated for cert-manager and trust-manager;
  - `09-operations.md` setup order and routine tasks (renewal, the rotation job, adding a host);
  - lessons in `docs/learnings.md`.

## Results (2026-12-02)

| Check | Result |
|---|---|
| Install from the README | cert-manager v1.21.3 and trust-manager v0.26.0 by helm, then `rotate-ca init`, on OrbStack and kind; `check-prereqs` all OK on both |
| CI render and validation | `make chart`: 48 resources valid per values file, 0 skipped; the chart test checks the certificate's names equal the HTTPS gateway hosts |
| OrbStack takeover | three commits (bundle with both CAs, the Certificate, the spike CA removed); 5,926 requests, 0 TLS failures; suite **109/109** |
| Forced renewal | served within seconds; 1,016 requests, 0 failures; no gateway restart |
| Three automatic renewals (1 h certificate, every 10 min) | revisions 4–6, each served within 10 s; 11,758 requests, 0 failures; no gateway restart |
| A host added in git | in the served certificate after about 4 min; removed the same way after the revert |
| The job's rights | no Secrets anywhere; issuer `angband-ca` only; the gateway Certificate only |
| Two CA rotations under load, as the job | 5,558 curl requests and 430 from a Node client, 0 failures; every pod held only the new CA about a minute after each |
| Early runs, interrupted runs | early runs only wait; a run killed right after creating its CA was adopted by the next run, twice |
| The old CA afterwards | a client trusting only an old CA gets curl exit 60 |
| Long-running process | a Node client (as `claude`) kept working through both rotations: it reads the CA file per connection |
| The kubelet's file refresh | 57 s to over 2 min: `--overlap` under 5 min is now refused |
| cron | the crontab line ran on schedule with the job's kubeconfig and logged `steady:`; no Full Disk Access needed |
| kind, fresh | from git plus the prerequisites and the real-values Secret only; suite **92/99**, the same 7 federation tests as phase 1 |

## Not in phase 2

- The secret store and the real-values Secret (phase 3);
- `approver-policy`, to stop other namespaces requesting certificates from the `ClusterIssuer` (see risks); revisit with multi-tenancy;
- certificates for the agents themselves (they're identified by pod IP);
- the rotation as an in-cluster `CronJob` rather than your crontab: possible later, but it gives a pod the right to repoint the issuer;
- cert-manager and trust-manager managed by ArgoCD (later platform work, with Istio).

## Risks

- **Istio and cert-manager's `ca.crt`.** cert-manager adds `ca.crt` to the Secret, and Istio reads `ca.crt` in a `credentialName` Secret as the client CA for **mutual** TLS. In `SIMPLE` mode it should ignore it. Step 3 checks that agents aren't asked for a client certificate. If Istio does use it, the chart's `Certificate` writes to a Secret without `ca.crt` (through `secretTemplate` and a separate name).
- **The served chain changes.** The spike served leaf + CA. cert-manager's CA issuer may leave a self-signed root out of `tls.crt`. The agents trust the root directly either way. T69, which reads the leaf's issuer, is the check.
- **trust-manager takes over the existing ConfigMap `angband-ca`.** If it refuses an object it didn't create, delete the manual one just before the sync. Mounted files keep their last content while the ConfigMap is briefly missing; pods starting in that window wait.
- **A `ClusterIssuer` signs for any namespace** whose users can create `Certificate`s. Only Angband's agents trust this CA, and they can only reach the gateway, so a stray certificate is of little use. `approver-policy` closes this later.
- **The cron job stops** (the laptop is off, or its token expired). Nothing breaks: cert-manager renews the CA certificate with the same key, and the prerequisite check reports the overdue rotation. Rotations just stop happening.
- **Renewal while a connection is open.** Envoy keeps existing TLS connections on the old certificate and uses the new one for new connections. Long downloads (T21b streaming) during a renewal are the check.
