# A test cluster at Scaleway, with Besom

Makes what [the Helm guide](../../helm/README.md) asks for and doesn't make itself: a Kubernetes cluster. **For a test, then deleted:** one kind of node,
no backup, no firewall at the edge. Why, what it costs (about €4 a day) and the steps around it:
[the plan](../../../plans/phase-7e-scaleway-test.md).

[`Main.scala`](Main.scala) makes a private network, a Kapsule cluster (Kubernetes 1.36, Cilium), two nodes (PLAY2-MICRO) and an address for the load
balancer. [Besom](https://github.com/VirtusLab/besom) is Pulumi for Scala: you need `pulumi`, `scala-cli` and `kubectl`.

**State of this:** previewed with made-up keys on 2026-12-16. No cluster made with it yet.

## At Scaleway, in the console

1. A **Project** for this test only.
2. An **IAM application**, with a policy limited to that Project: full access to Kubernetes, Private Networks, VPC, Load Balancers, Instances and
   Block Storage.
3. An **API key** for that application, with an end date two days away.
4. A **billing alert** at €10.

## Once

```sh
pulumi plugin install language scala 0.5.2 --server github://api.github.com/VirtusLab/besom
pulumi plugin install resource scaleway 1.34.0 --server github://api.github.com/pulumiverse
```

## Create

In your own terminal. `read -s` doesn't show what you paste, nor keep it in the shell's history.

```sh
cd install-guides/besom/scaleway
umask 077; mkdir -p ~/.config/angband-scaleway

export PULUMI_BACKEND_URL=file://$HOME/.config/angband-scaleway       # the state: here, not in Pulumi's cloud
read -s PULUMI_CONFIG_PASSPHRASE && export PULUMI_CONFIG_PASSPHRASE   # choose one and keep it: the state is unreadable without it
read -s SCW_ACCESS_KEY && export SCW_ACCESS_KEY
read -s SCW_SECRET_KEY && export SCW_SECRET_KEY
export SCW_DEFAULT_PROJECT_ID=<the test Project's ID>

pulumi stack init test
pulumi preview                  # 4 resources, and the stack
pulumi up                       # allow ten minutes or so

pulumi stack output kubeconfig --show-secrets > ~/.config/angband-scaleway/kubeconfig
pulumi stack output address     # for the two DNS records
pulumi stack output addressId   # for the load balancer's annotation
```

**Check:** `KUBECONFIG=~/.config/angband-scaleway/kubeconfig kubectl get nodes` shows two nodes, `Ready`.

The kubeconfig stays in a file of its own: it isn't merged into yours, so no other command can hit this cluster by mistake.

**The load balancer takes the reserved address** with this, in Angband's values:

```yaml
api:
  ingress:
    annotations: {service.beta.kubernetes.io/scw-loadbalancer-ip-ids: "<addressId>"}
```

**To change the network plugin:** `pulumi config set cni calico`, then `pulumi up`. It makes a **new** cluster: everything on the first is lost.

## Delete

Same terminal, or the same `export` lines again.

```sh
pulumi destroy
```

It also deletes the disks and the load balancer that Kubernetes asked for. **Then look at the Project in the console**: Kubernetes, Instances, Load
Balancers and their IPs, Block Storage, Private Networks must all be empty. What's left there costs money. Once it's empty, delete the API key and the
Project, then `rm -r ~/.config/angband-scaleway`.
