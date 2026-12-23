import besom.*
import besom.api.scaleway

// A small Kapsule cluster to try Angband's installation guide on (plans/phase-7e-scaleway-test.md): what is under
// Kubernetes, and nothing above it. It's made to be destroyed: deleting the cluster also deletes the disks and the load
// balancer that Kubernetes asked for.
@main def main = Pulumi.run {
  val name   = "angband-test"
  val region = "fr-par"
  val zone   = "fr-par-1" // the load balancer's address, and the nodes: Kapsule puts the load balancer there by default
  val labels = List("angband-test")

  // Cilium is Kapsule's default; calico if the plan's third check fails (it can't be changed on a living cluster).
  val cni      = config.getString("cni").getOrElse("cilium")
  val nodeType = config.getString("nodeType").getOrElse("PLAY2-MICRO")

  val network = scaleway.network.PrivateNetwork(
    name,
    scaleway.network.PrivateNetworkArgs(name = name, region = region, tags = labels)
  )

  // Reserved before the load balancer exists, so that the DNS records can be made before the installation.
  val address = scaleway.loadbalancers.Ip(name, scaleway.loadbalancers.IpArgs(zone = zone, tags = labels))

  val cluster = scaleway.kubernetes.Cluster(
    name,
    scaleway.kubernetes.ClusterArgs(
      name = name,
      region = region,
      tags = labels,
      cni = cni,
      version = "1.36", // the minor version alone needs autoUpgrade, which then picks the patch
      autoUpgrade = scaleway.kubernetes.inputs.ClusterAutoUpgradeArgs(
        enable = true,
        maintenanceWindowDay = "sunday",
        maintenanceWindowStartHour = 3
      ),
      privateNetworkId = network.id,
      deleteAdditionalResources = true
    ),
    // So destroyed before the address, which its load balancer holds.
    opts(dependsOn = address)
  )

  val pool = scaleway.kubernetes.Pool(
    name,
    scaleway.kubernetes.PoolArgs(
      name = name,
      clusterId = cluster.id,
      region = region,
      zone = zone,
      tags = labels,
      nodeType = nodeType,
      size = 2,
      autoscaling = false,
      autohealing = false, // a node that breaks is something to look at, here
      waitForPoolReady = true
    )
  )

  // The cluster's admin: an encrypted secret in the state, never shown by `pulumi up`. After the pool: without a node,
  // it opens an empty cluster.
  val kubeconfig = pool.flatMap(_ => cluster.kubeconfigs).map(_.head.configFile).flatMap(_.getOrElse("")).asSecret

  Stack(network, cluster, pool, address).exports(
    kubeconfig = kubeconfig,
    address = address.ipAddress,
    addressId = address.id.map(_.split('/').last) // without its zone: what the load balancer's annotation takes
  )
}
