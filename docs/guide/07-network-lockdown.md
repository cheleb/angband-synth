# 7. Network lockdown

The gateway's checks only matter if nothing can go around them. Standard Kubernetes **NetworkPolicy** closes the paths in **both** namespaces: the agents' and the one holding the secrets.

## Facts first

- **Check that your cluster enforces NetworkPolicy.** OrbStack does, even though no network-plugin pods are visible. `scripts/netpol-probe.sh` proves it: without a policy, 200/301; with deny-all, DNS fails (curl exit 6) and connections fail (exit 7).
- **Policies are checked after a Service address is translated to the pod**, or to the endpoint:
  - allow the gateway's **pod port 8443**, not the Service port 443;
  - allow the API server's **endpoint** (`192.168.139.2:26443` on OrbStack, from the `kubernetes` EndpointSlice), not `kubernetes.default:443`.
- **Kubelet health checks get through a default-deny ingress policy on OrbStack** (they come from the node). Network plugins differ: recheck on the target cluster, and if they're blocked, allow the node's IP on the probe ports only.

## The agents' namespace

```yaml
# default deny, ingress and egress
- podSelector: {}
  policyTypes: [Ingress, Egress]
# egress: the gateway pods on 8443, and kube-dns
- to: [{namespaceSelector: {…egress ns}, podSelector: {matchLabels: {istio: angband-egress}}}]
  ports: [{protocol: TCP, port: 8443}]
- to: [{namespaceSelector: {…kube-system}, podSelector: {matchLabels: {k8s-app: kube-dns}}}]
  ports: [{protocol: UDP, port: 53}, {protocol: TCP, port: 53}]
```

What it blocks (T3, T4): an unknown host by its real IP, a direct IP, ssh to GitHub, DNS to an outside resolver, other gateway ports, and angband-authz itself (T50b).

## The egress namespace

**Lock down the namespace that holds the secrets, not just the agents.** Before this, any pod in the cluster could call angband-authz and get decisions, and angband-authz and the gateway could connect anywhere.

| Pod | Ingress | Egress |
|-----|---------|--------|
| Gateway | agents on **8443**; angband-authz on **8444** | kube-dns; `istiod:15012`; angband-authz `:9000`; **public 443** |
| angband-authz | the gateway on **9000** | kube-dns; the API server endpoint; the gateway on **8444**. **No internet.** |
| anything else | nothing | nothing |

A plain pod planted in the namespace reaches nothing (T50). Each pod keeps exactly what it needs (T51, T53), and loses everything else (T52, T54). The policy template is `manifests/31-egress-netpol.tmpl.yaml`, rendered by `scripts/render-egress-netpol.sh`, which fills in the API server's endpoint.

## Hostnames vs IP addresses

**NetworkPolicy has no hostnames.** It works on IP addresses and ports. Allowlisting the IPs of `api.github.com` doesn't help:
- they change;
- CDNs share them across many customers;
- the list goes stale with DNS.

"HTTPS to the internet" is written as `0.0.0.0/0` minus the private, shared and link-local ranges:

```yaml
- ipBlock: {cidr: 0.0.0.0/0, except: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, 169.254.0.0/16]}
  ports: [{protocol: TCP, port: 443}]
```

That also keeps the pod away from other cluster services, the node and cloud metadata endpoints. Where the hostname check really happens:

| Traffic | Checked by name? |
|---------|------------------|
| Agent → internet | **Yes, after decryption**, at the gateway. A request with SNI `github.com` but `Host: evil.com` finds no route, so a shared-CDN name (domain fronting) doesn't help. |
| angband-authz → token endpoints | **Yes, by SNI**, at the gateway's pass-through listener. An unknown name is closed. |
| Gateway → internet | **By configuration:** Envoy only connects to hosts that have a ServiceEntry and a route, and resolves them itself. The NetworkPolicy backstop is IP-level. |

## One exit to the internet

Only the **gateway pods** can reach the internet, and only to hosts named in the Istio configuration. angband-authz's token traffic goes through the gateway's pass-through listener ([page 2](02-istio-egress-gateway.md)), using a dialer in its HTTP client:
- connections go to `angband-egress-internal:8444`;
- TLS still uses, and verifies, the real host name.

**Why bother when angband-authz already has a code allowlist?** Because the network must hold even if the code doesn't. With the allowlist bypassed on purpose (`ANGBAND_EXTRA_TOKEN_HOSTS=example.com` and a token URL there):
- the control run, without these rules, reached `example.com` (HTTP 405);
- with them, the connection was **reset at the gateway** (T70).

**Options for going further:**

| Option | OrbStack | Production | Notes |
|--------|----------|------------|-------|
| **One exit through the gateway (done)** | ✅ | ✅ | stable Istio only; identical everywhere |
| Sidecar with `outboundTrafficPolicy: REGISTRY_ONLY` on angband-authz | ✅ | ✅ | also name-level, but adds a sidecar on the component that decides every request |
| Network-plugin rules with domain names (Cilium `toFQDNs`, Calico or Antrea DNS policies) | ❌ (the plugin can't be swapped) | ✅ where available | watches DNS answers, not SNI; a good outer layer |
| Perimeter firewall with domain rules (cloud NAT + AWS Network Firewall, Azure Firewall, GCP) | ❌ | ✅ | outside the cluster: still holds if a node is compromised |
| `AdminNetworkPolicy` with `domainNames` (sig-network) | ❌ | alpha | the future standard, not yet usable |

**For production:** the one exit everywhere, plus a perimeter firewall or network-plugin domain rules as an independent outer layer. That layer mainly covers a compromised gateway pod or node.

## Testing a policy

- Each "blocked" result needs a **before** run where the same target was reachable. A target with no listener is "blocked" with no policy at all (T4d, and T50's first version).
- **Probe from inside the real pod's network,** not from a look-alike pod with another IP and labels. For a distroless pod, attach an ephemeral container: `kubectl debug <pod> -c netprobe --image=<tools image> --profile=general -- sleep 86400`. It shares the pod's network namespace, so the pod's policies apply. It stays in the pod's spec until the pod restarts.
- Use exit codes that mean "blocked": curl 7 (refused) or 28 (timeout), with `-k` so certificate errors don't pass for blocks; `nc -z` for plain TCP.
