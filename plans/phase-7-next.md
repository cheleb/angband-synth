# Phase 7: agent images, short-lived runs, harnesses, triggers, production

**Status: decided (2026-12-05): every proposal accepted.** Orca moves to its own repository, `angband-orca`. The
production target is Scaleway Kapsule to test on, with every vendor supported (decisions 10, 11). The MVP's harness is
`claude` only (decision 8). Part of [`PLAN.md`](../PLAN.md).

## Goal

`PLAN.md` lists phase 7 as four topics, "not planned in detail yet": Orca, forge triggers, the other harnesses, and the
production cluster. Each is as big as an earlier phase. This plan **splits phase 7 into sub-phases, orders them, and
settles the questions they share**. Each sub-phase then gets its own plan PR and work PR, as before.

**The main change: Angband stays generic, and Orca is an agent image.** To Angband, Orca is a program in the agent's
pod, like `claude`. If Orca is fetched when the image is built and runs offline, it needs no new host, no secret and
no change to angband-authz. So:
- **this repository** defines what any agent image must provide (the *contract*), and runs agents and short-lived
  runs without knowing what's inside them;
- **`cheleb/angband-orca`** (a separate repository, created by you) builds an agent image with Orca that follows the
  contract, and tests it from the outside, through the released `angband` CLI.

| Sub-phase | What | Where | Depends on |
|---|---|---|---|
| **7a** | The agent image contract: written down, tested, and the image moved out of `spike/` | angband-synth | — |
| **7b** | Short-lived runs: a `Job` per run with its own `AgentGrant`. **Postponed (2026-12-05):** folded into 7d if triggers are wanted ([plan](phase-7b-runs.md)) | angband-synth | 7a |
| **Orca** | An agent image with Orca, following the contract; its runs through `angband exec` and `angband run` | angband-orca | 7a (7b for runs) |
| **7c** | Gemini, the second harness (the MVP is `claude` only): credentials, hosts and profile here; the program in an image | both | the MVP |
| **7d** | Forge triggers: a control-plane service starts runs from GitHub events | angband-synth | 7b |
| **7f** | A shared artifact cache (Maven Central first) behind the gateway, with an API to browse and wipe it ([plan](phase-7f-artifact-cache.md)). **As soon as possible:** before Orca builds real Scala repositories. **Done (2026-12-07)** | angband-synth | 7a |
| **7e** | The production cluster (Scaleway Kapsule), with a perimeter firewall as the outer layer | angband-synth | 7d |

## What exists today (checked 2026-12-05)

- **The long-lived agent** (phase 6): a StatefulSet per repository, with a workspace volume and a grant from a profile
  (`repo-rw`: a GitHub App token scoped to the repo, and federated Anthropic).
- **The agent image** is still the spike's (`spike/secret-injection/images/agent`): Alpine with `claude`, `gh` and
  `git`, built locally on OrbStack. The CI image (`images/angband-e2e-agent`) is the same without `claude`. None is
  published (phase 6, decision 9).
- **What the pod asks of the image today** (`internal/agent/objects.go`). It isn't written down anywhere:
  - It runs as UID and GID 10001, non-root, with a read-only root filesystem.
  - Its command is set by the pod (`sh -c 'mkdir …; trap "exit 0" TERM; sleep infinity & wait'`), so the image needs
    `sh`, `mkdir` and `sleep`, and its own entrypoint is ignored.
  - Its writable places are `/workspace` (the volume: the clone, and `HOME=/workspace/home`) and `/tmp`.
  - The CA is mounted at `/etc/angband/ca.crt` and named by `SSL_CERT_FILE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` and
    `NODE_OPTIONS=--use-openssl-ca`.
  - `git` is needed: `up` clones through `sh -c 'git clone …'`. Git's credentials come from an environment-only
    credential helper. Git's identity is set through the environment as well.
- **The grant model already fits Jobs:** an agent is identified by pod IP and its grant by the label `angband.io/agent`.
  Nothing in angband-authz assumes a StatefulSet. This has not been tried yet.
- **What Orca's docs say** (read 2026-12-05; for `angband-orca`):
  - It is Scala 3 on JVM 21, run with `scala-cli`. It is under Apache-2.0, at version 0.2.1 in the docs.
  - It spawns the harness programs, owns git (it commits each stage and opens the PR with `gh`), and auto-approves
    every tool.
  - It runs headless: `orca run <flow> "<prompt>"`.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **The order** | **Accepted:** 7a → 7b → 7d, with 7c (Gemini) after the MVP, and 7e last (on Kapsule, decision 10). Orca's work in `angband-orca` can start as soon as 7a defines the contract. |
| 2 | **Angband knows no harness or workflow engine** | No mention of Orca in the chart, the CLI or `internal/agent`. An image is chosen through `agents.image`, or a profile's image (decision 4). A run is a command. Orca's flows, retries and settings belong to `angband-orca`. |
| 3 | **The agent image contract** | A guide page (`docs/guide/10-agent-images.md`) lists what an image must provide: the list above, plus "every client trusts only the mounted CA" and "credentials are placeholders, sent in headers". The **e2e tests check the contract** against the CI image: an image that breaks it (root user, no `git`, a tool ignoring `SSL_CERT_FILE`) fails there, with a negative control for each check. The contract has a **version**, published in the `angband-agents` ConfigMap. An image declares the version it follows in a label (`io.angband.contract`), and `up` refuses an image whose version it doesn't support. **The contract is now a promise between repositories:** a change to it is a breaking change, announced in the guide. |
| 4 | **Several images per cluster** | Profiles may name an image: `repo-rw` keeps the default, and a profile `orca` names `angband-orca`'s image. `--image` is not added: like the secrets, the images an agent may run are the cluster's choice, not the user's. |
| 5 | **The reference image** | `images/agent/`, copied from the spike's image and moved to **Debian slim**. JVM tools and `scala-cli` target glibc, and Alpine's musl would make every later image's life harder. It stays the image the chart uses by default and the base for the e2e tests. It is not published, until the `claude` redistribution question is answered (phase 6, decision 9). `angband-orca` copies it rather than building on it: no image dependency between repositories until a third image exists. |
| 6 | **A run (7b)** | `angband run <owner/repo> [--profile P] [--deadline 2h] -- <command…>`: a `Job` built by `internal/agent`, with an `emptyDir` workspace, a fresh clone, then the command. **Its `AgentGrant` is owned by the Job**, so it goes when the Job goes (`ttlSecondsAfterFinished`), and its `expiresAt` is the Job's `activeDeadlineSeconds` plus a margin. `angband runs` lists them, and `angband logs` works for a run as for an agent. Whether a retried pod resumes its work is the command's business: Orca's checkpoints are pushed commits, which `angband-orca` checks. |
| 7 | **ArgoCD and runs** | Runs are created by the CLI or the control plane, never by ArgoCD (`specs/blocks.md`). **An Application owns only what carries its tracking marker** (ArgoCD 3.x: the annotation `argocd.argoproj.io/tracking-id`; 2.x: the label `app.kubernetes.io/instance`). An untracked object is not drift, never pruned, never self-healed, and a run's Job has no owner, so it isn't in the UI's tree either. **The danger is a copied marker:** with `prune: true`, ArgoCD would delete a running Job, and its grant with it, at the next sync. This could come from a helper copying the chart's labels, or from `angband-controller` copying its own metadata onto Jobs (7d). **A test checks that no object built by `internal/agent` carries ArgoCD's annotation or label.** The safeguards already in place stay: the namespaces' `Delete=false`, `prune: false` on `angband-crds` (deleting the CRD would delete every AgentGrant), and no resources finalizer on the Applications. **Rejected:** `resource.exclusions` in `argocd-cm` (global to the ArgoCD install, and it would hide a copied marker instead of catching it), and runs as objects in git (a commit per run). |
| 8 | **Which harnesses, and their credentials (7c)** | **Decided (2026-12-05): `claude` only for the MVP**, which already works through the gateway (spike T24, T25). **`gemini` follows.** `codex`, `opencode` and `pi` are out of scope until someone asks. For each new harness, here: a catalog secret, the hosts and a profile for each harness, after checking which header carries the key, that the harness accepts a placeholder, which hosts it calls (from its debug log, as was done for `claude`), and how it trusts a CA. A harness whose key can't travel in a header is **out**, since placeholders go in headers only. API keys only: subscription logins keep their tokens in `HOME`. The harness programs go in an image: `angband-orca`'s, since Orca drives them. |
| 9 | **What starts a run (7d)** | **A control-plane service, `angband-controller`** (the "later" service from phase 6). It receives a **GitHub App webhook**, signed with HMAC, which it checks. It maps an event to a profile and a command from a table in the chart. For example, the label `angband:implement` on an issue runs `orca run implement.sc "<issue>"` with the profile `orca`. It creates the run through 7b. It is the first thing in Angband to accept traffic from outside: its own plan settles how webhooks reach it (an ingress gateway, or a relay where the cluster has no public address, such as OrbStack). |
| 10 | **The production cluster (7e)** | **Decided (2026-12-05): Scaleway Kapsule to test on, and every vendor supported** (`PLAN.md`, decision 7). Kapsule is the cluster the tests run on first; the others follow (decision 12). |
| 11 | **What "every vendor" means** | **The core uses only Kubernetes and stable Istio APIs**, which every conformant cluster has: no cloud SDK in angband-authz or the CLI, and no cloud product required. What differs between vendors lives in **values files and a guide page per vendor**, never in code: the load balancer's annotations, the storage class, the registry, the outer firewall, how the service-account issuer is published. **The GitHub App key stays in OpenBao Transit everywhere**: a cloud key service (Scaleway Key Manager, AWS KMS, …) would mean a signer per vendor, added only if someone needs it. **Images are built for amd64 and arm64**, since some vendors' cheaper machines are ARM (Scaleway's COPARM1, AWS Graviton). Stage 1 on kind remains the vendor-neutral proof; Kapsule is the real one. |
| 12 | **Which vendors, and when one is "supported"** | **Decided (2026-12-16): four named targets, in this order: Scaleway Kapsule, Clever Cloud (CKE), AWS (EKS), Google (GKE).** A vendor is **supported once the installation guide has run on a real cluster there**; until then its page says "not tested". Details [below](#the-four-vendors). |

## The sub-phases in brief

Each gets its own plan, which can change these outlines.

### 7a: the agent image contract
- `images/agent/` on Debian slim, built for amd64 and arm64 (decision 11), replacing the spike's image in OrbStack's
  values. The guide page, and the contract
  version in the ConfigMap and in the image's label.
- Contract checks in the e2e tests, against the CI image, each with a negative control.
- `up` refuses an image whose contract version it doesn't support.
- **Done when:** phase 9 passes in both stages with `images/agent/`, the contract is written down, and an image that
  breaks it is caught by a test.

### 7b: short-lived runs
- `internal/agent` builds a Job and its grant (decision 6). New commands: `angband run`, `angband runs`, and `angband logs`
  for runs.
- **Done when:** a run's command sees its clone and its credentials work, its grant goes with the Job, and its pod's IP
  gets no access once the run is over (the IP may be reused). Tested in both stages.

### angband-orca (its own repository)
- An image with a JDK 21, `scala-cli`, and Orca pinned and resolved at build time. It runs offline, so no Maven Central
  is needed at the gateway. It follows contract version 1.
- Checks with the released `angband` CLI against OrbStack: `orca run implement.sc "<small task>"` through `angband exec`,
  then through `angband run`. Expected: a PR opened, 0 denies, nothing from the JVM in the logs, and a retried pod
  resuming from the pushed branch.
- Anything it needs from Angband comes back here as a change to the contract or the CLI, not as Orca-specific code.

### 7c: Gemini

*Replaced on 2026-12-23 by step 18, the Antigravity CLI ([antigravity-harness.md](antigravity-harness.md)).*
- After the MVP (`claude` only), checked as decision 8 says: which header carries the key (`x-goog-api-key` is
  expected), the hosts it calls (from its debug log), and how it trusts a CA (it is a Node program, like `claude`). A
  catalog secret, the hosts and a profile. Its API account is yours to provide.
- **Done when:** a `gemini` call through the gateway works with a placeholder, with 0 denies and no host outside its
  profile. Running it under Orca is `angband-orca`'s test.

### 7d: forge triggers
- `angband-controller`: webhook in, run out (7b), status back to GitHub (a comment on the issue, and the run's PR).
- Inbound path designed for Kapsule and portable: an Istio ingress gateway behind a `Service` of type `LoadBalancer`,
  the vendor's annotations in values. OrbStack, with no public address, gets a relay or a tunnel for development only.
- **Done when:** a labelled issue on a test repository leads to a PR with no person involved, the controller's rights
  are tested as narrowly as the CLI's, and an unsigned or replayed webhook starts nothing.

### 7e: the production cluster
**Postponed (2026-12-16), all four vendors.** Nothing was created at any of them. Ready for when it resumes: the Scaleway plan, its Besom program
(previewed only), and `api.internal`. Prices, versions and Clever Cloud's beta are to be read again then.

- **First step, proposed 2026-12-16:** the installation guide run on a Kapsule cluster that lives a day or two ([`phase-7e-scaleway-test.md`](phase-7e-scaleway-test.md)).
- On Kapsule: `deploy/values/scaleway.yaml`, published images, and stage 2 of the tests run there.
- **Unknowns to check first** (not found in Scaleway's docs, 2026-12-05):
  - **Anthropic federation** needs the cluster's service-account issuer and its keys (JWKS) reachable by Anthropic. Does
    Kapsule publish them? If not, we publish the JWKS ourselves, which works on any vendor and goes in the vendor-neutral
    guide.
  - **The outer firewall:** Kapsule's default network plugin is Cilium. Can its domain rules (`toFQDNs`) be used there?
    If not, the outer layer is IP-level (security groups) and the gateway stays the only domain-level control.
  - **ARM nodes in Kapsule pools** (COPARM1): a pool of each architecture would test the amd64 and arm64 images.
- A guide page per vendor follows the Scaleway one; a vendor is documented, not supported, until the guide has run there (decision 12).

#### The four vendors

**All four are managed Kubernetes:** the vendor runs the control plane, we install Angband on it. A managed cluster that exists already does too, if it
meets [the guide's list](../install-guides/helm/README.md#what-you-need).

**Shared by all:** the chart, the platform (Istio, cert-manager, OpenBao, ArgoCD), the installation guide and its checks. **Per vendor:** one page, with
its values (`cluster.apiServer`, `cluster.dns`, the load balancer's annotations, the storage class), and how to make and delete a cluster. No common
program makes the four clusters: their networks, accounts and rights have too little in common, so each has a short one of its own.

| Order | Vendor | Why then | To check first (read in their documentation on 2026-12-16, not tried) |
|-------|--------|----------|------------------------|
| 1 | **Scaleway Kapsule** | [planned](phase-7e-scaleway-test.md) | Cilium by default: does it obey a rule naming the API server's address? |
| 2 | **Clever Cloud, CKE** | a cluster is one command, so it shows best whether the guide is really shared | **Public beta.** Cilium; with the topology `ALL_IN_ONE`, the control plane is on the nodes, where that same rule is the likeliest to fail. The load balancer's address can't be chosen, and an organization has two public addresses by default, the number one load balancer takes. Storage is an option to switch on. No Besom library found: its command line, or its Terraform provider |
| 3 | **AWS, EKS** | the most different: its own network plugin | **NetworkPolicy has to be switched on** (`enableNetworkPolicy`): without it, agents can go around the gateway. The API server has 2 to 4 network interfaces, replaced at each Kubernetes upgrade: `cluster.apiServer.ips` probably needs their subnets' ranges |
| 4 | **Google, GKE** | based on Cilium too | NetworkPolicy is always on with Dataplane V2. **Standard mode first:** Autopilot refuses `NET_ADMIN`, which Istio uses, unless the cluster allows it |

Sources: [CKE](https://github.com/CleverCloud/documentation/blob/main/content/doc/deploy/kubernetes/_index.md) and
[its load balancers](https://github.com/CleverCloud/documentation/blob/main/content/doc/deploy/kubernetes/load-balancer.md); EKS's
[network](https://docs.aws.amazon.com/eks/latest/userguide/network-reqs.html) and
[policies](https://docs.aws.amazon.com/eks/latest/userguide/cni-network-policy-configure.html); GKE's
[Dataplane V2](https://docs.cloud.google.com/kubernetes-engine/docs/concepts/dataplane-v2) and
[Autopilot](https://docs.cloud.google.com/kubernetes-engine/docs/concepts/autopilot-security). Prices: compared before each test.

## Done when

- [x] 7a: the agent image contract is written down and tested; the image is out of `spike/` (2026-12-05).
- [x] 7b: commands run as Jobs, each with its own grant. (Built inside 7d: no `angband run` from the CLI yet.)
- [ ] angband-orca: Orca runs through the gateway, as an agent and as a run.
- [ ] 7c: `gemini` works with placeholders.
- [x] 7d: a GitHub event starts a run, with no person involved (2026-12-08: [`plans/phase-7d-triggers.md`](phase-7d-triggers.md); webhooks with 7e).
- [ ] 7e: the platform runs on Scaleway Kapsule, with a guide page per vendor. The other three vendors come after, one at a time (decision 12).
