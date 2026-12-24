# The web UI's database keeps only what isn't live

**Status: accepted (2026-12-24); all steps done; C to go live on OrbStack.** Amends decisions 23 and 32 of [phase-8-api-and-web.md](phase-8-api-and-web.md)
(repositories and profiles: saved in the web UI's database first, then put up or applied).

## Goal

**A saved row means "changes waiting", and disappears once they are applied.** What is live is the cluster's alone.
"Save now, apply later" stays, on something live too. And **Angband's own objects get a backup:** today the database is an
accidental one for repositories and profiles saved in the web UI, and the others have none.

| Row | Object | Meaning |
|-----|--------|---------|
| yes | no | prepared, not live |
| no | yes | live, nothing waiting |
| yes | yes | live, with changes to apply |

Not in scope: registrations (decision 29 stands: no stranger writes to the cluster); scheduled backups; drafts in the
CLI; the PostgreSQL 19 upgrade (#317).

## Steps

Each is its own pull request, in this order.

- **A, a backup of Angband's objects** (useful alone). `scripts/objects.sh export|restore`, for `User`, `Repository`,
  `Profile`, `GitHubInstallation` and `AnthropicOrganization`.
  - **Export** drops the status and the fields the cluster generates, and skips what the chart renders. The file is private:
    it has GitHub names, though no secret value. **Found on the way:** a `User` the chart renders also holds what an admin
    decided (`state`, `federated`), which git doesn't have: exported alone, and restored on the chart's object.
  - **Restore** goes in dependency order, only shows what it would do without `--apply`, and overwrites an existing object only with
    `--overwrite`. Everything is checked by the API server before anything is written.
  - **Checked:** the policies tying `declaredBy` to the caller are about calls made through angband-api, so a cluster admin
    restores. Those for everyone hold (a profile's hosts and secrets).
  - **Tests:** `test/backup` (a real API server, case by case), and T159 on kind (the policies and the controllers).
  - **Docs:** beside `pg_dump`, in [guide page 16](../docs/guide/16-web.md) and
    [production.md](../install-guides/helm/production.md).
- **B, angband-api says which of a profile's settings are defaults.** Its answer fills in the cluster's image and
  workspace size, so copying a live profile into a draft would freeze them. An optional field, `clusterDefaults`, names what the
  profile leaves to the cluster: `api/openapi.yaml`, the Tapir client, the fake angband-api. Empty: it sets both. Absent: an
  angband-api too old to say, so a copy can't be trusted to leave the defaults out.
- **C, a row goes once it's applied.**
  - **Apply, Up:** write the object, then delete the row, only if nobody edited it meanwhile (`changed_at`). A crash
    between the two leaves a row that matches the object: harmless.
  - **Remove, Down:** save the live settings as a row, then delete the object. A draft that exists wins. The row is its
    declarer's, also when an admin does it. **Found on the way:** a page reading the list between the two writes sees a
    row identical to the live object, and drops it, as for the rows of today: the settings were lost. So the row is written
    again at the end, a row is deleted only as it was read, and a list reads the rows before what is live.
  - **Edit** something live makes a row from the object; **Discard changes** deletes it.
  - **A stale draft:** a new column keeps the settings it started from. If the live ones differ since, the page shows both and
    asks before applying. *Apply* then says what was seen, and is refused if that changed again.
  - **By name:** actions on what is live can't use a row's id, as there may be none.
  - *Not saved here* goes away. Someone else's live repository leaves your own draft of it alone.
  - **The rows of today:** one identical to its live object is dropped when its owner, or an admin, next opens the page. No SQL cleanup:
    only angband-api, asked as them, knows what is live.
  - **Tests:** each transition, a crash between the two writes, two tabs editing, an admin putting down someone else's.
  - **Before it goes live on OrbStack:** step A's export and a `pg_dump`, recorded in
    [installation.md](../docs/installation.md).

## What it costs

- **The database's backup alone no longer brings back what was live:** step A's export is needed too. Hence the order.
- **Removing something with the CLI loses its declaration,** unless a draft of it exists.

## Rejected

- **Drafts as Kubernetes objects,** or in a field of the live ones: still two versions to compare, with more to build (schemas,
  endpoints, rights), and the database stays for the registrations. To look at again if the CLI needs drafts.
- **A `suspended` flag instead of drafts:** a change to something live would take effect at once.
