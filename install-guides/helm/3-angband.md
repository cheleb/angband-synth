# 3. Angband

[Back to the steps](README.md)

## 1. The agents' image

Agents run in an image that you build and keep, because it holds the tools you choose. Ours has `claude`, `git` and `gh`, and is built from
[angband-harnesses](https://github.com/cheleb/angband-harnesses). `*.platform` is your nodes' platform:

```sh
git clone https://github.com/cheleb/angband-harnesses && cd angband-harnesses
docker buildx bake --set '*.platform=linux/amd64' --set claude.tags=registry.example.com/angband-agent-claude:1 --push claude
```

**The nodes must be able to pull it by themselves:** the agents' pods carry no registry password. To use another image:
[the rules it follows](../../docs/guide/10-agent-images.md). Agents run listed images only (`agents.images` in your values): this one is, as your values
name it, and `angband images` shows it `ready` once Angband has looked inside it.

## 2. Your values

In `$CONFIG/values.yaml`, change every line marked `CHANGE`. The address of the API server:

```sh
kubectl get endpointslice kubernetes -n default -o jsonpath='{.endpoints[*].addresses[*]}:{.ports[0].port}{"\n"}'
```

**If it prints several addresses**, list them all: `apiServer: {ips: [192.0.2.10, 192.0.2.11], port: 443}`. If your provider changes them over time,
[give their range](production.md#the-network).

Then pin Angband's own images to the versions this commit was run with. Without this, they follow a tag that moves:

```sh
yq '{"authz": {"image": {"digest": .authz.image.digest}}, "reconciler": {"image": {"digest": .reconciler.image.digest}},
     "cache": {"image": {"digest": .cache.image.digest}}, "controller": {"image": {"digest": .controller.image.digest}},
     "api": {"image": {"digest": .api.image.digest}}, "web": {"image": {"digest": .web.image.digest}}}' \
  deploy/values/orbstack.yaml > $CONFIG/images.yaml
```

**Check:** the chart accepts them. It refuses most mistakes, and says which.

```sh
helm template angband deploy/charts/angband -f $CONFIG/values.yaml -f $CONFIG/images.yaml > /dev/null && echo OK
```

Commit `$CONFIG` to your private repository.

## 3. Install

With `helm` first: an error shows at once, in your terminal.

```sh
kubectl apply --server-side -f deploy/crds/
helm upgrade --install angband deploy/charts/angband --namespace angband-egress --take-ownership \
  -f $CONFIG/values.yaml -f $CONFIG/images.yaml
```

`--take-ownership` lets the chart adopt the namespaces made on page 1.

**Check:**

```sh
kubectl get pods -A | grep '^angband'            # all ready
kubectl get users.angband.io                     # each person READY True
kubectl get certificate,externalsecret -A        # all READY True
scripts/check-prereqs.sh --egress-namespace angband-egress --agents-namespaces angband-agents --keys ANTHROPIC_API_KEY   # only OK
```

- **`angband-web` restarts a few times** while its database starts. That's expected.
- **Pods in `ContainerCreating` for minutes** are downloading. By default, a node downloads one image at a time.
- **`SecretDeleted`** on a person's `claude-oauth`: they haven't stored a subscription. Nothing is wrong.

## 4. The names

```sh
kubectl -n angband-ingress get service angband-ingress     # EXTERNAL-IP
```

Point both names, `api.host` and `web.host`, at that address in your DNS. With `api.internal`, only `web.host`, and the API's check goes through
[a port-forward](../../docs/guide/15-api.md#keeping-it-inside-the-cluster).

**Check:**

```sh
kubectl -n angband-agents get configmap angband-ca -o jsonpath='{.data.ca\.crt}' > angband-ca.crt
curl --cacert angband-ca.crt https://<api.host>/v1/info
curl --cacert angband-ca.crt https://<web.host>/api/health     # OK
```

With a [public certificate](production.md#the-certificate), leave `--cacert` out. `EXTERNAL-IP` stuck on `<pending>` means that nothing in the
cluster provides load balancers.

## 5. Hand over to ArgoCD

Optional, and recommended: from then on, a change is a commit in your repository, and what someone edits by hand is put back.

You have ArgoCD already? Skip the first command. We use 3.6.3.

```sh
kubectl create namespace argocd && kubectl apply -n argocd --server-side \
  -f https://raw.githubusercontent.com/argoproj/argo-cd/v3.6.3/manifests/install.yaml
```

Then give it access to your private repository ([ArgoCD's page](https://argo-cd.readthedocs.io/en/stable/user-guide/private-repositories/)),
and make the two files it needs:

```sh
export CONFIG_REPO=https://git.example.com/platform/angband-config.git     # yours
yq '.spec.sourceRepos += [strenv(CONFIG_REPO)]' deploy/argocd/project.yaml > $CONFIG/project.yaml
sed -e "s|__ANGBAND_COMMIT__|$(git rev-parse HEAD)|" \
    -e "s|https://git.example.com/platform/angband-config.git|$CONFIG_REPO|" \
  install-guides/helm/applications.example.yaml > $CONFIG/applications.yaml

kubectl apply -f $CONFIG/project.yaml -f $CONFIG/applications.yaml
```

**Check:** `kubectl -n argocd get applications` says `Synced` and `Healthy` for both. No pod restarts.

Then delete Helm's record of the release, so that nobody upgrades or uninstalls Angband from under ArgoCD:

```sh
kubectl -n angband-egress delete secret -l owner=helm,name=angband
```

- **Never `helm uninstall angband`** after the handover: it deletes what ArgoCD now manages.
- **`Progressing` for ever:** the load balancer has no address (step 4).
- **`ComparisonError … DeadlineExceeded`:** ArgoCD couldn't fetch a repository in time. On a slow link, keep a mirror of this one near
  the cluster, and use its address in both files.

Next: [first use](4-first-use.md)
