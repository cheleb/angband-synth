# 11. The artifact cache

Agents build Scala and Java repositories, and their tools download from Maven Central. **angband-cache** downloads
each artifact **once for the cluster**, not once per agent, without changing how the build tools are configured, and
without a path from one agent to another. Plan: [`plans/phase-7f-artifact-cache.md`](../../plans/phase-7f-artifact-cache.md).

## How it works

```
agent ── https://repo1.maven.org/maven2/… ──▶ gateway :443  (TLS ends, angband-authz checks the grant)
                                               └─ http ──▶ angband-cache :8080  (hit: served from disk)
                                                              └─ miss ──▶ gateway :8444 (pass-through, SNI) ──▶ repo1.maven.org
person ── kubectl get --raw …/services/angband-cache:admin/proxy/… ──▶ API server (RBAC) ──▶ angband-cache :8081
```

- **A provider with `cache: true`** is routed by the gateway to angband-cache instead of the internet. Its
  VirtualService points at the cache's Service. It has no DestinationRule, since the gateway doesn't open TLS for it,
  and its ServiceEntry has only port 443, for the pass-through listener.
- **The build tools change nothing.** coursier, sbt, scala-cli, Maven and Gradle keep `https://repo1.maven.org/maven2`
  and trust the gateway's CA, as for any host.
- **Grants still decide.** An agent reaches a cached host only if its grant lists it, and angband-authz logs it.
  The default profile `repo-rw` lists the three cached hosts.
- **The gateway stays the only exit.** angband-cache has no internet access (NetworkPolicy): its misses go to the
  gateway's pass-through listener on 8444, as angband-authz's token calls do, and only to the hosts it serves. It
  verifies the real host's certificate against the public CAs.

The cached hosts, by default:

| Host | For |
|------|-----|
| `repo1.maven.org` | Maven Central, as coursier, sbt and scala-cli name it |
| `repo.maven.apache.org` | Maven Central, as Maven and Gradle name it |
| `repo.scala-sbt.org` | sbt plugins (Ivy layout) |

Another repository is one more provider line, `{host: …, cache: true}`, and a host in the profiles that need it.

## Why not a shared volume

A volume of `~/.m2` or coursier caches shared by every agent lets any agent replace a jar that the others then run:
neither Maven nor coursier re-checks a file already in its local cache. Here, **agents only read**. Only the cache
writes, and only what it downloaded. A volume shared between pods would also need shared-filesystem storage (NFS,
CephFS, EFS), which not every cluster has.

## What it keeps

| Response | Kept |
|----------|------|
| 200 | for good, except the paths below |
| `maven-metadata*.xml` and its checksums, paths under a `-SNAPSHOT` version, directory listings (`…/`) | 10 minutes, then revalidated with the stored ETag or Last-Modified (a 304 costs no download) |
| 404 (or 410) | `cache.notFoundTTL`, 10 minutes: build tools probe several paths per artifact |
| Anything else (3xx, 5xx, …) | never. A redirect is passed back to the agent, whose own grant decides about the new host |

- **Concurrent misses become one download.** Every request for the same path waits for that one fetch.
- **When upstream fails,** an expired copy is served (`stale` in the metrics), and a missing one is a 502.
- **Space:** `cache.maxGi` (16 GiB by default, on a 20Gi volume). Beyond it, the least recently used entries go
  first. One artifact is at most `cache.maxObjectMi` (1 GiB); a larger one is refused.
- **A restart keeps everything:** the index is rebuilt from the volume.

**Refused** (logged, and counted with the reason): `Authorization` or a cookie (403: the cache serves public content
only, so one agent's credentials can't fill it with what another then reads), methods other than GET and HEAD, an
unknown host, a query string, and dot segments in the path. No header the agent sends is forwarded upstream.

## Browsing and wiping

The admin API listens on its own port, 8081, which the gateway never routes. People reach it through the **API
server's service proxy**, so Kubernetes RBAC decides who may: the Role **`angband-cache-admin`** (egress namespace;
`services/proxy` on `angband-cache:admin`, `get` to browse, `delete` to wipe). The chart binds it to nobody.

```sh
P=/api/v1/namespaces/angband-egress/services/angband-cache:admin/proxy
kubectl get --raw "$P/stats"
kubectl get --raw "$P/entries?prefix=repo1.maven.org/maven2/org/scala-lang/&limit=50"
kubectl delete --raw "$P/entries?prefix=repo1.maven.org/maven2/org/example/lib/1.0/"
kubectl delete --raw "$P/entries?all=true"      # everything: an empty prefix alone is refused
```

Keys are `<host><path>`, such as `repo1.maven.org/maven2/org/…/x.jar`. A wipe takes effect at once: the next
request downloads again. `angband cache ls | rm | stats` will wrap these (phase 7f, step 3).

**RBAC sees the port in the name.** The proxy's resource name is `angband-cache:admin` (or `http:angband-cache:admin`),
not `angband-cache`. The Role lists only the admin port's names, so it doesn't open the proxy port to anyone.

## Running it

- **One replica, one ReadWriteOnce volume** (`cache.size`), which works on any vendor. The Deployment uses
  `Recreate`, so the old pod releases the volume before the new one mounts it. The volume is kept on uninstall
  (`helm.sh/resource-policy: keep`, and `Delete=false` for ArgoCD).
- **If the pod is down,** the cached hosts fail for agents (503). It's a build dependency, not a security control:
  nothing gets through without it. The alert `AngbandCacheDown` fires ([operations](09-operations.md#alerts)).
- **Metrics** (OTLP, like angband-authz's): `angband.cache.requests` by `result` (hit, miss, revalidated, stale,
  passed, refused, error) and `reason`, `angband.cache.upstream.bytes` and `.duration`, `angband.cache.evictions`, and
  the gauges `angband.cache.bytes`, `.max_bytes`, `.entries` and `.up`. No host or path appears in any label: they're
  in the logs.
- **No alert on the fill level:** the LRU keeps the cache near `maxGi` by design.

## Making it bigger

Change two values in the environment's values file, in git; ArgoCD applies them:

```yaml
cache:
  size: 40Gi    # the volume
  maxGi: 32     # the cache's own bound: keep it below the volume's size
```

- **`maxGi`** can always be raised. The configuration changes, so the pod restarts (its checksum annotation), and
  what's cached stays on the volume.
- **`size`** depends on the storage class (`kubectl get storageclass`, column `ALLOWVOLUMEEXPANSION`):
  - **Expansion allowed** (`allowVolumeExpansion: true`, as on most cloud classes): the volume grows in place and keeps
    its contents. Some drivers finish the filesystem resize only when the pod restarts, which raising `maxGi` does.
  - **Not allowed:** the API server refuses the new size and ArgoCD reports a sync error. Recreate the volume; the
    cache starts empty and refills from upstream. The chart keeps the volume on uninstall and ArgoCD never deletes it,
    so the deletion is by hand (see below).
- **A volume can't shrink.** To make it smaller, recreate it the same way.

**Recreating the volume** (the size already changed in git):

```sh
kubectl -n angband-egress scale deploy/angband-cache --replicas=0
kubectl -n angband-egress delete pvc angband-cache
argocd app sync angband          # or wait for auto-sync: a new volume, then the pod again
```

**On OrbStack,** the default class, `local-path`, doesn't allow expansion, so a new `size` fails as above. But it
doesn't enforce the size either: the volume is a directory on the VM's disk. There, raising `maxGi` alone is enough,
up to the VM's free space.

## NetworkPolicy

| Pod | In | Out |
|-----|----|-----|
| angband-cache | the gateway on 8080; the API server on 8081 | DNS; the gateway's 8444; the metrics receiver |
| the gateway | adds angband-cache on 8444 | adds angband-cache on 8080 |

Agents reach neither of the cache's ports (tested: both time out from an agent).
