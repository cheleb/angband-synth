# Production: what to decide, and what isn't ready

Angband runs every day on one developer's machine. **It hasn't run on a cloud provider's cluster yet.** This page says what we know will
need a decision, and what we expect but haven't checked. [Back to the steps](README.md)

## Limits

Things the chart can't do today. Each is a change to Angband, not a setting.

| Limit | What it means for you |
|-------|----------------------|
| **No registry password for agents' pods** | The nodes must be able to pull the agents' image by themselves: a registry your cloud provider connects to its clusters, or one that needs no password. People's namespaces are made as they join, and what makes them has, on purpose, no right on Secrets |
| **No quota per person** | Nothing limits how many agents someone starts. Watch the cluster's size |

## The store

The store is one server, and it **starts sealed**. Each time its pod moves or restarts (a node upgrade is enough), someone runs
`scripts/store.sh unseal`. Meanwhile:

- values already copied keep working;
- no new GitHub token can be signed, so agents lose GitHub within the hour;
- nobody can sign in with a browser or store a personal secret.

**To decide:** who unseals, and how they're told. OpenBao can unseal itself with a cloud provider's key service, and run as three servers:
that is the way for production, and we haven't tested it.

**Back up** the unseal key, and the data (a Raft snapshot, [by hand for now](../../deploy/secret-store/README.md#day-to-day)).

## The certificate

By default, the API's and the web UI's certificates come from Angband's own CA: browsers warn, and the CLI needs `--ca`. For a public
one, make a `ClusterIssuer` in cert-manager and name it in `api.ingress.issuer`.

**Use the DNS-01 check, not HTTP-01:** Angband's gateway only listens on 443, and HTTP-01 comes in on 80. Not tested yet.

This changes nothing for agents: they keep trusting Angband's own CA, and only that one.

## The network

- **A second barrier, outside the cluster.** Only Angband's gateway may reach the internet, by rules inside the cluster. A firewall at the
  cloud's edge, allowing only GitHub, Anthropic and your registries, still holds if a node is taken over.
- **The API server's addresses.** Angband's services may only reach those in your values (`cluster.apiServer`). If your provider changes them,
  the services lose the API server until you update the list. Ask your provider for the range they stay in, and give that range, as small as
  possible: Angband's services can reach every address in it, on the API server's port.
- **The API needn't be on the internet.** The web UI calls it inside the cluster; only the CLI uses its public name. `api.internal: true` takes it off
  the public address, and the CLI then goes through a port-forward, or runs inside
  ([how](../../docs/guide/15-api.md#keeping-it-inside-the-cluster)).
- **The load balancer** is public by default. For a static address or a private one, put your provider's settings in `api.ingress.annotations`.
- **DNS on each node** (NodeLocal DNSCache): the rules allow DNS to the pods of `cluster.dns`, so a resolver on the node's own address would
  probably be blocked. If names don't resolve in Angband's pods, look there.
- **Check again on your network plugin,** once installed: from an agent, `curl -m 10 https://example.com` must fail, and
  `angband check` must pass.

## The database

The chart's PostgreSQL is one pod with no backup. It holds who asked to join, the answers, and the repositories and profiles that wait to be
applied, never who may do what: losing it stops nothing that is up. What is up isn't in it either: that takes the objects' backup, below.

**Back it up** before each upgrade, and on a schedule of your own:

```sh
kubectl -n angband-web exec deploy/angband-web-db -- \
  pg_dump -U angband_web --clean --if-exists angband_web > "angband-web-$(date +%F).sql"
tail -n 5 "angband-web-$(date +%F).sql"      # "PostgreSQL database dump complete": it's whole
```

Keep the file private, and out of git: it has people's GitHub names and what they wrote. No password and no token is in it.

**Restore it,** once the web UI has started at least once. It replaces what is there, or changes nothing if it fails:

```sh
kubectl -n angband-web exec -i deploy/angband-web-db -- \
  psql -U angband_web -d angband_web -v ON_ERROR_STOP=1 --single-transaction -q < angband-web-<date>.sql
```

**Back up Angband's objects too,** at the same times: the users who joined, what they and the admins declared, the organizations. The database
doesn't have them all, and git only has what is in your values. From this repository, on your cluster's kube context:

```sh
scripts/objects.sh export "angband-objects-$(date +%F).json"
```

On a rebuilt cluster, install Angband, restore the database, then `scripts/objects.sh restore <file>` shows what it would do, and
`restore --apply <file>` does it ([page 16](../../docs/guide/16-web.md#the-objects-backup)). As private as the other file.

For more, use a managed PostgreSQL, with its provider's backups: [`web.database.external`](../../docs/guide/16-web.md#setting-it-up). Not tested against
a real one.

## Angband's CA

Its key is a Secret in the namespace `cert-manager`. Whoever can read it can pass for GitHub or Anthropic to your agents, so limit who reads
Secrets there. The key is replaced every 180 days **if** you set up [the rotation job](../../deploy/cert-manager/README.md#set-it-up-once).

## What has one copy

The web UI (people sign in again after a restart), the artifact cache, the store, the gateways (`gateway.replicas`, `api.ingress.replicas`
can be raised) and Prometheus, which keeps two days of data and loses them on restart. `angband-authz`, which decides on each request, has two.

## Upgrades

1. Read the changes between your commit and the new one, the values file and `deploy/` first. [Back up the database and the objects](#the-database).
2. Upgrade the platform if a version changed there, with the same files as on pages 1 and 2. OpenBao's upgrade restarts it: unseal it.
3. Make `images.yaml` again (page 3, step 2) from the new commit.
4. **CRDs, then the chart:** change the commit in **both** Applications, or run page 3's `helm` commands again.

There are no numbered releases yet: a version is a commit.
