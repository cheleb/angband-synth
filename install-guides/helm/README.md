# Installing Angband with Helm

For a cluster admin, on any Kubernetes cluster that meets the list below. At the end, people sign in with GitHub, in a browser
or with the CLI, and start agents that work on your repositories without ever holding a credential.

## The steps

| # | Page | What you have at the end |
|---|------|--------------------------|
| 1 | [The platform](1-platform.md) | Istio, cert-manager, trust-manager, Angband's CA, the monitoring |
| 2 | [The secrets](2-secrets.md) | GitHub's two apps, OpenBao, External Secrets, and the real values in the store |
| 3 | [Angband](3-angband.md) | the agents' image, your values, the chart running, its names in DNS |
| 4 | [First use](4-first-use.md) | a person signed in, an agent working |
| – | [Production](production.md) | what to decide before real use, and what isn't ready. **Read it first** |

Keep the order. Angband comes last, so everything it looks for is already there when it starts.

**How long:** with the images already downloaded, pages 1 and 2 took five minutes of machine time. Downloads come on top, between 1.5 and 2 GB
in all: on a slow link, they are most of the wait. GitHub's forms and DNS are the part done by people.

## What you need

**A cluster:**

- Kubernetes 1.30 or later, and a version your Istio supports. Tested on 1.36 (OrbStack) and 1.37 (kind).
- **One address for its API server**: some managed clusters publish several, and Angband can't handle that yet ([limits](production.md#limits)).
- About 4 GB of memory and 2 CPUs free for Angband and its platform, then what your agents need.
- A network plugin that **enforces NetworkPolicy**: page 1 checks it. Without it, agents can go around the gateway.
- A default StorageClass (`ReadWriteOnce`), for about 25 GB: the artifact cache (20), the store, the web UI's database, and 1 GB per agent.
- `LoadBalancer` Services, and two names in DNS: one for the API, one for the web UI.
- The nodes reach the internet on port 443. Their images come from `docker.io`, `ghcr.io`, `quay.io` and `registry.k8s.io`.
- `cluster-admin` for you.

**On your machine:** `kubectl`, `helm` (3.17 or later), `istioctl` 1.32, `go`, `jq`, `yq` (mikefarah's), `openssl`, `git`, and `docker` to
build the agents' image.

**Accounts:** a GitHub organization or account where you can create apps, a registry for the agents' image, and an Anthropic API
key (other ways to pay for the model: [credential sources](../../docs/guide/04-credential-sources.md)).

## Two repositories

- **This one,** cloned at a commit you choose and keep. Every command runs from its root.
- **Yours, private:** your values and nothing secret. You don't need to fork this one.

```sh
git clone https://github.com/cheleb/angband-synth.git && cd angband-synth
git rev-parse HEAD                     # write it down: the version you install

export CONFIG=~/angband-config         # your private repository
export ENV=production                  # the environment's name, the same everywhere
mkdir -p $CONFIG
cp install-guides/helm/values.example.yaml $CONFIG/values.yaml
cp install-guides/helm/trust-manager.example.yaml $CONFIG/trust-manager.yaml

kubectl config current-context         # the cluster you mean: every command below uses it
```

The pages use `$CONFIG` and `$ENV`: set them again in a new terminal.

## What was tested

On 2026-12-16, on an empty kind cluster (one node, Kubernetes 1.37, arm64), with made-up accounts:

- **Pages 1 to 3**, in order: Helm, then the handover to ArgoCD. Every check passed.
- **Page 4, as far as made-up accounts go:** an agent started; its request reached Anthropic with the key from the store in place of the
  placeholder, and GitHub with a signature made by the store. Both refused the fake accounts, as they should. `example.com` was blocked.

**Done differently there:** most images were copied from the machine instead of downloaded; ArgoCD read both repositories from a git server in the
cluster; the entrance was reached through a port-forward, since kind has no load balancer.

**Not tested from this guide:** a real sign-in and a real agent (they work on OrbStack, installed step by step over time), and building the agents'
image for another platform. **Not tested anywhere yet:** a cloud provider's cluster, several nodes, a public certificate, a managed database.
