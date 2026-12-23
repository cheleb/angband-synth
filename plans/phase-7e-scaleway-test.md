# Phase 7e, step 1: the installation guide on Scaleway Kapsule

**Status:** accepted, then **postponed, on 2026-12-16**. Nothing was created at Scaleway. Read the prices and versions again before resuming.

**The question:** does [`install-guides/helm`](../install-guides/helm/README.md) work, as written, on a managed cluster that we didn't build
ourselves? The cluster lives for a day or two, then everything is deleted.

**Not in this step:** a cluster that stays, a perimeter firewall, unsealing the store automatically, a managed database, ARM nodes. They're the rest of
[7e](phase-7-next.md#7e-the-production-cluster).

## Decisions

| # | Decision | Accepted 2026-12-16 |
|---|----------|----------|
| 1 | **Who runs what at Scaleway** | You create the account's parts and run `pulumi up` and `pulumi destroy`: they cost money and use your key. I prepare the commands, and run `kubectl` and `helm` on that one cluster |
| 2 | **The names** | **A `.dev` domain of yours, at Cloudflare**, with a public certificate: `angband-synth.<domain>`, for the web UI only (written that way here: this repository is public). **The API isn't on the internet** (`api.internal`). See "The names and the certificate" |
| 3 | **The agents' image** | Public, **without `claude`** (the `base` target: git, gh, curl). See "The registry", below |
| 4 | **The accounts** | New ones for the test, deleted after: a GitHub App on `angband-spike` only, an OAuth app, and an Anthropic key with a low spending limit |
| 5 | **The network plugin** | Cilium, Kapsule's default, since it's what people will have. Calico if check 2 fails |

## What we expect to learn

**1. How many addresses the API server has there.** Scaleway's documentation doesn't say. `cluster.apiServer.ips` takes several, or a range.

**2. Whether Cilium obeys our rule to the API server.** The biggest risk. Angband's services may reach the API server through a NetworkPolicy naming
its address (`ipBlock`). By default, Cilium doesn't apply such rules to addresses that belong to the cluster, its nodes included
([Cilium's page](https://docs.cilium.io/en/latest/network/kubernetes/policy/)). Kapsule's API server runs outside the nodes, so it may work; we
found nothing that says so. If it doesn't, Angband's services can't start.

**3. The registry.** You decided to leave the pull secret out until this test. **Scaleway's documentation already answers for its own registry:** a
private one [needs an image pull secret](https://www.scaleway.com/en/docs/kubernetes/setup-lifecycle/deploy-image-from-container-registry/). So we'll
need that feature for a private agents' image there. We confirm it with one pod, and the test itself uses a public image. `claude` stays out of it:
publishing it would be redistributing someone else's program.

**4. The load balancer's annotations** (#167): we give it an address reserved beforehand, so that the names are known before the installation.

**5. Several nodes:** `angband-authz`'s two replicas on different nodes, volumes that follow their pod, the store sealed again after its node is drained.

## The names and the certificate

**A public certificate is a must, not an extra.** Browsers only open `.dev` sites with a certificate they trust, and don't offer to continue without one
([the list they share](https://hstspreload.org/)). Angband's own CA can't serve the web UI there. So this test also covers what
[the guide](../install-guides/helm/production.md#the-certificate) says is untested: `api.ingress.issuer` with Let's Encrypt.

- **How:** cert-manager proves that we control the domain by writing a temporary DNS record at Cloudflare (DNS-01). Let's Encrypt's **test service
  first**, the real one once that works: the real one limits how often one may ask.
- **Cloudflare's token can change every record of the domain,** not only ours: Cloudflare limits a token to a domain, no further. So it's made for
  this test: *Zone, DNS, Edit* on that one domain, with an end date two days later, and deleted at the end. It's a Secret in the namespace `cert-manager`.
- **The record is made by you,** after `pulumi up` gives the address: type `A`, **"DNS only" (the grey cloud)**. Through Cloudflare's proxy, the
  certificate people see would be Cloudflare's, and it would read everything that passes, sign-ins included.
- **The name becomes public for good:** every certificate is listed in public logs.

**The API stays inside** ([how](../docs/guide/15-api.md#keeping-it-inside-the-cluster)). The browser never calls it: the web UI's server does, in the
cluster. For the test, the CLI goes through `kubectl port-forward`, so nothing more is opened.

**Later, if wanted: a place to work inside the cluster,** reached by SSH or as a Rex server, with the CLI in it. It's what people without a kubeconfig would
need. It's a new component, with its own way in and its own rights, so it gets its own plan; this test doesn't need it.

## The cluster

| What | Choice | Price, before tax |
|------|--------|-------------------|
| Control plane | Kapsule, shared, Kubernetes 1.36 (the version of OrbStack; Istio 1.32 supports 1.33 to 1.37) | free |
| Nodes | 2 × PLAY2-MICRO (4 vCPUs, 8 GB, amd64) | 2 × €0.055 an hour |
| Load balancer | LB-S, with a reserved address | €0.023 + €0.005 an hour |
| Disks and the nodes' addresses | about 65 GB, 2 addresses | about €0.02 an hour |
| **Total** | | **about €0.16 an hour: under €4 a day, about €8 for two days** |

Prices read on Scaleway's pages on 2026-12-16 ([instances](https://www.scaleway.com/en/pricing/virtual-instances/),
[network](https://www.scaleway.com/en/pricing/network/), [storage](https://www.scaleway.com/en/pricing/storage/)). The disks' size is an estimate.
Anthropic's calls come on top: a few cents. **Forgotten, it would cost about €115 a month:** hence a billing alert at €10, and the last step.

Angband and its platform asked for 2 CPUs and 4 GB on kind. If PLAY2-MICRO isn't offered for Kapsule, PRO2-XS is the next one (about €6.50 a day in all).

## The Besom program

In `install-guides/besom/scaleway/`, about 60 lines of Scala, for what is under Kubernetes **and nothing above it**:

- a private network, the cluster (`deleteAdditionalResources`, so that its disks and load balancer go with it), a pool of two nodes;
- the load balancer's reserved address;
- outputs: the kubeconfig (a secret) and the address.

**Its state** is a local file outside the repository, encrypted with a passphrase: it holds the kubeconfig. **Versions:** Besom 0.5.2 and
`besom-scaleway` 1.34.0, built in September 2025, so older than today's provider. If it can't make this cluster in an hour of trying, we write down why, and
use Scaleway's CLI: Besom is on trial, the guide isn't.

## The steps

| # | Step | Who | Done when |
|---|------|-----|-----------|
| 0 | A Scaleway **Project for this test only**, an API key limited to it, a billing alert. The three accounts of decision 4, and Cloudflare's token | you | the key works, and is in no file of the repository |
| 1 | The Besom program, checked with `pulumi preview` | me, then you | the preview lists only what's in the table |
| 2 | `pulumi up`, then the DNS record | you | two nodes `Ready`; the name answers with the address |
| 3 | **The risky checks first**, with one pod each: is NetworkPolicy enforced; the API server's addresses; is a rule naming them obeyed; can a node pull from a private registry | me | four answers, written down. **If the third is no, we stop and choose:** Calico, or a change to the chart |
| 4 | The guide, pages 1 to 3, **as written** | me | every check passes, with a certificate from Let's Encrypt, and the API doesn't answer on the public address; each difference becomes a correction of the guide |
| 5 | Page 4, for real: sign in with the browser and the CLI, an agent that clones and pushes a branch, a call to Anthropic with `curl` | you sign in, me | `angband logs` shows them allowed, and `example.com` is blocked |
| 6 | Drain the node that holds the store | me | what breaks, for how long, and that `scripts/store.sh unseal` repairs it |
| 7 | **Delete everything:** Angband's load balancer and disks, then `pulumi destroy`, then a look at the console. The GitHub apps, the Anthropic key, Cloudflare's token and the DNS record too | you, with my list | the Project is empty, and no cost appears the next day |
| 8 | The guide corrected, a page on Scaleway, the lessons | me | a pull request |

**We stop early** if the cost passes €10, or if step 3 says no and neither choice works within the day: the answer is then the result.

## What stays safe

- **OrbStack isn't touched.** This cluster has its own kubeconfig file, and every script checks the context first.
- **No secret in git, nor in what I print:** Scaleway's key stays in your terminal's environment, the kubeconfig in a file of mode 600.
- **The repository is public:** no project ID, no address, no domain, no account number in what we write down.
