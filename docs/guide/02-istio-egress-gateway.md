# 2. The Istio egress gateway

The gateway is the system's single path to the internet. It has two listeners:

| Port (pod) | For | TLS | Checked by angband-authz |
|------------|-----|-----|--------------------------|
| **8443** (Service 443) | agents | **terminated** with our CA's certificate, then re-encrypted upstream | yes (ext_authz on every request) |
| **8444** | angband-authz's own token traffic | **passed through**, routed by SNI | no (that would loop) |

Defined in `deploy/istio/overlay.yaml` (the mesh settings) and the Angband chart, `deploy/charts/angband/templates/gateway.yaml` and `routing.yaml`. The spike's originals are `spike/secret-injection/istio/mesh-overlay.yaml` and `manifests/10`–`13`, `41`.

## Installing

- **The gateway is a plain Deployment in the Angband chart, using Istio's gateway injection.** The pod template has the annotation `inject.istio.io/templates: gateway`, the label `sidecar.istio.io/inject: "true"` and `image: auto`. istiod fills in the proxy at its own version, so the gateway follows istiod with no chart change; restart it after an Istio upgrade. ArgoCD owns it; `istioctl` installs only istiod (the `minimal` profile).
  - The spike installed it as an `istioctl` component (`components.egressGateways`) because the `istio/gateway` Helm chart lagged behind `istiod` (1.30.8 against 1.32.0). Injection avoids both.
- **The pod only listens on 8443 if a Service selects it.** With gateway injection, istiod maps the Service's port 443 to the pod's 8443 (non-root pods can't bind below 1024). A pod that no Service selects listens on 443 itself, and connections to the Service's target port 8443 are refused. Keep the Service's selector (`istio: angband-egress`) matching the pod's labels.
- **`istioctl install -f overlay.yaml` replaces the whole configuration.** The overlay must carry every option you use, or anything left out is dropped.
- Two mesh settings are needed:
  ```yaml
  meshConfig:
    accessLogFile: /dev/stdout            # decisions are read in the gateway log
    extensionProviders:
    - name: angband-authz                 # may point at a service that doesn't exist yet
      envoyExtAuthzGrpc:
        service: angband-authz.angband-spike-egress.svc.cluster.local
        port: 9000
  ```
- The gateway pod listens on **8080 and 8443**; its Service exposes 80 and 443. `Gateway` resources use the **Service** port (443). NetworkPolicies use the **pod** port (8443) ([page 7](07-network-lockdown.md)).

## Decrypting agent traffic (port 8443)

1. **Terminate:** a `Gateway` server with `protocol: HTTPS`, `tls.mode: SIMPLE`, `credentialName: angband-mitm`.
   - The TLS Secret must be **in the gateway's namespace**. Since phase 2 it is a cert-manager `Certificate` from the chart: its names are the provider hosts, valid 30 days, renewed 10 days before expiry with a new key. istiod pushes a renewed Secret to the gateway without a restart.
   - cert-manager also writes `ca.crt` in the Secret. In `SIMPLE` mode Istio ignores it: no client certificate is requested (checked).
   - One certificate with several names (SANs) covers several hosts.
   - **An unknown SNI has no listener**, so the handshake fails (curl exit 35, T3b). Unknown hosts fail closed for free.
2. **Route and re-encrypt** (Istio's TLS-origination pattern), per host:
   ```yaml
   # ServiceEntry: the host, port 80 (HTTP) → targetPort 443, resolution DNS, exportTo "."
   ports: [{number: 80, name: http, protocol: HTTP, targetPort: 443}]
   # VirtualService bound to the gateway: route to <host>:80
   # DestinationRule: open TLS on port 80 toward the real host
   trafficPolicy:
     portLevelSettings:
     - port: {number: 80}
       tls: {mode: SIMPLE, sni: github.com}
   ```
   `exportTo: ["."]` keeps these entries private to the gateway's namespace.
3. **The upstream certificate is verified by default** in Istio 1.32, against the system roots: an expired certificate gives `CERTIFICATE_VERIFY_FAILED … certificate_has_expired` (T2). `istioctl analyze` still warns `IST0129` ("no caCertificates"). **That warning is misleading here.**

**Behaviour you can rely on (measured):**
- HTTP routes have **no timeout by default** in Istio: a 32 s stream completes (T22).
- Streamed responses (SSE) aren't held back: first byte at 0.5 s of 1.5 s (T21b).
- Clients talk HTTP/2 to the gateway with no configuration.
- A 700 KB request body passes (T23): ext_authz doesn't read bodies unless asked to.

## External authorization

```yaml
apiVersion: security.istio.io/v1
kind: AuthorizationPolicy
metadata: {name: angband-authz, namespace: angband-spike-egress}
spec:
  selector: {matchLabels: {istio: angband-egress}}
  action: CUSTOM
  provider: {name: angband-authz}
  rules:
  - to: [{operation: {ports: ["8443"]}}]   # agents only; 8444 is angband-authz's own traffic
```

- **Maturity:** External Authorization is **Beta**, according to the 1.32 feature-stages page. `EnvoyFilter` and WebAssembly are Alpha.
- **The gRPC provider can overwrite request headers upstream:** return `OkHttpResponse.headers` with `AppendAction: OVERWRITE_IF_EXISTS_OR_ADD` (T5). Istio's documentation doesn't say so; Envoy's behaviour does. The HTTP-provider fallback wasn't needed.
- **ext_authz can change headers only,** not the URL or the body. That's what we want ([page 1](01-architecture.md)).
- **The check request carries the caller's address** (`attributes.source.address`). That's the real pod IP when there's no source NAT (T1c, on OrbStack).
- **If the service is down, requests are denied** (403, T14). It fails closed by default.
- **Scope the policy by port** when the gateway also carries traffic that must not be checked. Limited to 8443, it still checks every agent request (T72) and leaves 8444 alone (T68).

## The pass-through listener (port 8444)

angband-authz mints tokens at `api.anthropic.com` and `api.github.com`. Routing that through the gateway too leaves **one exit** for the whole system ([page 7](07-network-lockdown.md)):

```yaml
# Gateway server: TLS passed through, the token hosts only
- port: {number: 8444, name: tls-tokens, protocol: TLS}
  hosts: [api.anthropic.com, api.github.com]
  tls: {mode: PASSTHROUGH}
# VirtualService: tls routes by SNI
tls:
- match: [{port: 8444, sniHosts: [api.anthropic.com]}]
  route: [{destination: {host: api.anthropic.com, port: {number: 443}}}]
# ServiceEntry of each host: an extra port
- {number: 443, name: tls, protocol: TLS}
```

- **`istiod` opens a Gateway port that the istioctl-managed Service doesn't expose.** Give it an address with a plain Service of your own (`angband-egress-internal`, 8444 → 8444). The mesh installation is unchanged.
- **Pass-through keeps the upstream's own certificate** (T69: GitHub's Sectigo chain). The client doesn't need to trust our CA, and its credentials aren't decrypted again.
- **With `resolution: DNS`, Envoy resolves the name itself** and ignores the address the client asked for. An unknown SNI finds no filter chain and is closed (`NR filter_chain_not_found`).
- **The cost:** +16 ms per federated mint (median 176.5 → 192.5 ms, T73).

## Reading the gateway log

The default access-log format already has what you need: the downstream address (the pod IP), the response flags, the upstream cluster and the SNI.

| You see | It means |
|---------|----------|
| `403 UAEX` with no upstream host | ext_authz denied it; the upstream was never contacted (T11) |
| `503 … CERTIFICATE_VERIFY_FAILED … certificate_has_expired` | the upstream's certificate was refused (T2) |
| `503 URX,UF … Broken_pipe` | the upstream reset the connection during the handshake; nothing to do with certificates |
| `NR filter_chain_not_found … <sni>` | no listener for that name (unknown host on 8443 or 8444) |
| `outbound|443||api.github.com … api.github.com` on `:8444` | a pass-through connection from angband-authz |

**After a failed upstream connection, Envoy retries, and the 503 body no longer carries the TLS reason.** Read the log, not the response body (T2's first false failure).
