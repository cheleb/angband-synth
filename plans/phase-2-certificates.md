# Phase 2: certificates

**Status: proposed (2026-12-02).** Part of [`PLAN.md`](../PLAN.md).

## Goal

The gateway's certificate and the CA that agents trust come from **cert-manager** and **trust-manager**, not from `openssl` on a laptop:
- the CA's private key is generated in the cluster and never leaves it;
- the gateway certificate's names are generated from the chart's provider list, so adding a host is one change in git;
- the CA certificate reaches each agents' namespace through a trust-manager `Bundle`, replacing `load-ca.sh`;
- renewing the gateway certificate, and replacing the CA's key, cause **no failed requests**.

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

| # | Question | Proposed |
|---|----------|----------|
| 1 | **Who installs cert-manager and trust-manager** | **The cluster admin, with `helm`, outside ArgoCD**: the same reasoning as Istio. Both are cluster infrastructure (CRDs, webhooks, cluster-wide RBAC) that other workloads may share, or that a production cluster already has. Their values files and pinned versions live in `deploy/cert-manager/`, with a prerequisite check. ArgoCD managing them is the same later platform work as for Istio. |
| 2 | **Where the CA's key lives** | **In the `cert-manager` namespace, behind a `ClusterIssuer`**, not a namespaced `Issuer` in the egress namespace. A namespaced CA `Issuer` must keep its key in the egress namespace, where the gateway's service account can read it: a compromised gateway could then sign for any host. The CA objects (a self-signed bootstrap issuer, the CA `Certificate`, the `ClusterIssuer`) belong to the platform install (`deploy/cert-manager/pki.yaml`). In production, the `ClusterIssuer` could instead be a company CA or Vault, and Angband wouldn't change. |
| 3 | **The CA's name** | `CN=Angband CA`. T1b checks the old name, so the frozen suite runs through the copy that already renames the gateway Deployment, with that one string changed too. |
| 4 | **Lifetimes** | Gateway certificate: **30 days, renewed 10 days before expiry**, with a new key on every renewal. CA: **1 year, renewed 3 months before expiry with the same key** (`rotationPolicy: Never`). Renewing the CA certificate with its old key doesn't change what agents must trust. Replacing the CA's key is a manual procedure with an overlap (step 5), tested in this phase. |
| 5 | **trust-manager's reach** | `app.targetNamespaces` set to the agents' namespaces, so trust-manager can only write ConfigMaps there. Adding an agents' namespace then means a `helm upgrade`; that's acceptable while there is one. |

## What is where

| Piece | Owner | Where it's defined |
|---|---|---|
| cert-manager, trust-manager | **you, with `helm`** | `deploy/cert-manager/{cert-manager,trust-manager}.values.yaml`, versions in `deploy/cert-manager/README.md` |
| The CA: self-signed bootstrap `ClusterIssuer`, CA `Certificate` and Secret (in `cert-manager`), the CA `ClusterIssuer` `angband-ca` | **you**, once per cluster | `deploy/cert-manager/pki.yaml` |
| The gateway `Certificate` (names from `providers`), its Secret `angband-mitm` | ArgoCD (the Secret: cert-manager) | Angband chart, `templates/certificate.yaml` |
| The `Bundle` `angband-ca` → ConfigMap `angband-ca` in the agents' namespaces | ArgoCD (the ConfigMaps: trust-manager) | Angband chart, `templates/bundle.yaml` |
| The real-values Secret | manual | phase 3 |

The AppProject `angband` gains two kinds:
- `cert-manager.io/Certificate`, namespaced;
- `trust.cert-manager.io/Bundle`, cluster-scoped.

It doesn't gain `ClusterIssuer`. The chart refers to the issuer by name (`pki.issuer`), it doesn't create one.

## Steps

Each step is a commit.

### 1. The cert-manager prerequisite

- `deploy/cert-manager/`:
  - the two values files:
    - cert-manager: `crds.enabled: true`;
    - trust-manager: `app.trust.namespace: cert-manager`, `app.targetNamespaces`, `secretTargets.enabled: false`;
  - `pki.yaml`: the bootstrap and CA issuers, and the CA `Certificate`:
    - ECDSA P-256;
    - `isCA: true`;
    - `CN=Angband CA`;
    - 1 year, renewed 3 months before expiry;
    - `rotationPolicy: Never`;
  - `README.md`: install, upgrade, and why it isn't managed by ArgoCD.
- **The prerequisite check** grows into `cmd/angband-check-prereqs` (`scripts/check-prereqs.sh`), with `check-istio.sh` kept as a wrapper of its Istio part. The new checks:
  - cert-manager's and trust-manager's Deployments are ready, and their versions;
  - the `ClusterIssuer` named in the values is `Ready`;
  - trust-manager's target namespaces include the chart's agents' namespace.
- **Check:** passes on OrbStack after the install; fails, naming the cause, with the issuer missing.

### 2. The chart: the gateway certificate and the bundle

- `templates/certificate.yaml`: a `Certificate` in the egress namespace:
  - `secretName: {{ gateway.tlsSecret }}`;
  - `dnsNames` from `providers` (the same list that generates the gateway servers);
  - `issuerRef` from `pki.issuer`;
  - ECDSA P-256, 30 days, renewed 10 days before expiry, `rotationPolicy: Always`.
- `templates/bundle.yaml`: the `Bundle` `angband-ca`:
  - source: the CA Secret's `tls.crt` in the trust namespace;
  - target: ConfigMap key `ca.crt`, in namespaces labelled `angband.io/agents: "true"` (the chart adds the label to the agents' namespace).
- `pki.enabled` (default `true`). `false` keeps phase 1's manual Secret and ConfigMap, for a cluster without cert-manager.
- The CA bundle's extra sources (`pki.extraTrust`, a list of ConfigMaps) exist for the key replacement in step 5.
- **Check:**
  - CI renders both values files;
  - `kubeconform` validates the two new kinds against the CRDs catalog;
  - **a unit check:** each name in `providers` appears in `dnsNames`.

### 3. Takeover on OrbStack, with no outage

Running agents trust only the spike CA. The new CA must reach them **before** the gateway serves a certificate signed by it. The order:

1. **You** install cert-manager, trust-manager and `pki.yaml` (step 1), and run the check.
2. **You** load the spike CA's **certificate** (public, no key) as the ConfigMap `angband-ca-spike` in the trust namespace. `orbstack.yaml` lists it in `pki.extraTrust`.
3. Merge, and let ArgoCD sync. The `Bundle` takes over the ConfigMap `angband-ca`, which now holds **both** CAs. The `Certificate` replaces the Secret `angband-mitm` with a leaf signed by the new CA, and istiod pushes it to the gateway, with no restart.
4. Check both from an agent pod:
   - the new chain is served (issuer `CN=Angband CA`);
   - requests succeed;
   - a loop of requests running during steps 3–4 saw no failure.
5. Remove `angband-ca-spike` from `pki.extraTrust` through git. The bundle now holds only the new CA.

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
- Then a short-lived run: the certificate's `duration` set to 1 hour and `renewBefore` to 50 minutes through a test values override. cert-manager then renews it on its own every ~10 minutes; watch 3 renewals under the loop. The override is reverted.

### 5. Replacing the CA's key

This is the procedure for a suspected key compromise, or a planned replacement. It's documented in `deploy/cert-manager/README.md` and tested:
1. Create a second CA (`angband-ca-2`, a new key) next to the first.
2. Add its certificate to the bundle (`pki.extraTrust`). Wait until every agents' namespace's ConfigMap holds both: the kubelet refreshes mounted files within about a minute.
3. Point the gateway `Certificate`'s issuer at `angband-ca-2`. It's reissued at once.
4. Remove the old CA from the bundle, then delete it.

**Checks:**
- the request loop sees **zero failures** across all four steps;
- after step 4, a certificate signed by the old CA is refused by an agent (`curl` against a test listener, exit 60);
- **long-running processes:** Node (`claude`) reads its CA file at start-up. A session started before step 2 and still running after step 4 shows whether it needs a restart. The result goes in the procedure.

### 6. A fresh cluster

- kind, as in phase 1:
  - the prerequisites, Istio, cert-manager and trust-manager;
  - ArgoCD and `render-argocd.sh kind`;
  - **only the real-values Secret loaded by hand**.
- **Checks:**
  - Synced/Healthy;
  - the suite without 6b, with the test agents created first (phase 1 lesson): every test passes except those needing federation.

## Done when

- [ ] The prerequisite check passes with cert-manager, trust-manager and the CA `ClusterIssuer`, and names a missing piece.
- [ ] CI renders and validates both values files with the new kinds; every provider host is in the certificate.
- [ ] OrbStack: taken over with no failed request; the suite 109/109; no `load-ca.sh`.
- [ ] A forced renewal and three automatic short-lived renewals: zero failed requests, no gateway restart.
- [ ] CA key replacement with overlap: zero failed requests; the old CA refused afterwards; the long-running process result recorded.
- [ ] kind: from git plus the prerequisites and the real-values Secret only; the suite passes except federation.
- [ ] Docs:
  - `docs/guide/02-istio-egress-gateway.md` (the gateway certificate) and `06-agents.md` (the CA bundle) updated for cert-manager and trust-manager;
  - `09-operations.md` setup order and routine tasks (renewal, key replacement, adding a host);
  - lessons in `docs/learnings.md`.

## Not in phase 2

- The secret store and the real-values Secret (phase 3);
- `approver-policy`, to stop other namespaces requesting certificates from the Angband `ClusterIssuer` (see risks); revisit with multi-tenancy;
- certificates for the agents themselves (they're identified by pod IP);
- cert-manager and trust-manager managed by ArgoCD (later platform work, with Istio).

## Risks

- **Istio and cert-manager's `ca.crt`.** cert-manager adds `ca.crt` to the Secret. Istio reads `ca.crt` in a `credentialName` Secret as the client CA for **mutual** TLS. In `SIMPLE` mode it should ignore it. Step 3 checks that agents aren't asked for a client certificate. If Istio does use it, set the Certificate's `secretTemplate` and use a separate Secret without `ca.crt`, through a small copy, or Istio's `-cacert` naming convention.
- **The served chain changes.** The spike served leaf + CA. cert-manager's CA issuer puts leaf + CA in `tls.crt` too, but a self-signed root may be left out. The agents trust the root directly either way. T69, which reads the leaf's issuer, is the check.
- **trust-manager takes over the existing ConfigMap `angband-ca`.** If it refuses an object it didn't create, delete the manual one just before the sync. Mounted files keep their last content while the ConfigMap is briefly missing; pods starting in that window wait.
- **A `ClusterIssuer` signs for any namespace** whose users can create `Certificate`s. Only Angband's agents trust this CA, and they can only reach the gateway, so a stray certificate is of little use. `approver-policy` closes it later.
- **Renewal while a connection is open.** Envoy keeps existing TLS connections on the old certificate and uses the new one for new connections. Long downloads (T21b streaming) during a renewal are the check.
