# Organizations without the catalog's

**Status: proposed (2026-12-22).** Follows [anthropic-organizations.md](anthropic-organizations.md) (step 16) and
settles its two open questions (decision 3, the catalog's own as an object; decision 6, the objects through the
API). Asked after 16c: the configuration's Anthropic organization, and the configuration's GitHub organization with
it, are the only special cases left.

## Goal

**Every GitHub organization, `AngbandSpikeOrg` included, is a `GitHubInstallation`; every Anthropic organization is
an `AnthropicOrganization`,** on its own, that an admin links at will to GitHub organizations (0 or 1 each, only to
one `Valid`), and in the end adds from the web UI too. The catalog keeps only what installations ask for (the
`github-app` secrets' permissions and hosts) and an `anthropic-wif` secret with no IDs: no private value, and no
"the configuration's" anywhere (angband-authz, angband-api, the CLI, the web UI).

**Progressive and safe**, as steps 14 and 16: each pull request works alone, an old catalog keeps working until it is
re-rendered by hand, and that is rolled back by re-applying the old one.

Not in scope: the whole catalog in the chart (possible once nothing private is left: a step of its own); other
providers' organizations (the Antigravity and OpenCode harnesses come next, and generalize what they need).

## What exists (checked 2026-12-22)

- **The catalog's inline installation** (`scripts/render-grants.sh`, from `github-app.env`: client ID, installation
  ID, Transit signer, owner `AngbandSpikeOrg`) is the first GitHub organization, never written by the API (step 14,
  decision 2). A `GitHubInstallation` with its owner isn't accepted (`Duplicate`); `angband organizations remove`
  refuses it.
- **The catalog's `github-app` secret is the family:** angband-authz serves every `GitHubInstallation` through it
  (`internal/authz/policy.go`, `GitHubAppFamily`). Without a valid inline installation the secret is unavailable,
  and the objects with it.
- **The catalog's `anthropic-wif` secret** holds the configuration's Anthropic organization's IDs (`wif.env`) and
  the token endpoint and audience every `AnthropicOrganization` is checked and used with (`NoCatalog` without it).
  angband-authz falls back to it for an owner with no installation when the catalog names no owner, and for a grant
  naming no repository.
- **The shared namespace `angband-agents`** holds the controller and its grant (`GITHUB_APP_TRIGGERS`, no Claude),
  the templates angband-users copies, and spike-era leftovers from 2026-12-07 (`spike-1`, `spike-3`..`spike-6`, pod
  `agent-nolabel`); only `spike-4` holds `ANTHROPIC_FEDERATED`. Every real agent and run is in its user's namespace.
- **On OrbStack,** `AnthropicOrganization` `cheleb` has the catalog's IDs (`Valid`); `WorldOfScala` links it.

## Decisions

| # | Question | Decision |
|---|----------|----------|
| 1 | **The catalog's `github-app` secret** | **It may have no installation:** it is the family's template (permissions, API URL, hosts), and every `GitHubInstallation` is served through it. With an inline installation, today's behaviour stays (the rollback). |
| 2 | **The token endpoint and audience** | **They stay on the catalog's `anthropic-wif` secret, without IDs:** the provider's defaults, one source type per provider (the next harnesses add theirs). An `AnthropicOrganization` may override them (optional `audience`, `tokenUrl`, checked against the token hosts): Google's federation, for one, has an audience per pool. No generic "provider organization" object yet: generalized when a second provider needs it. |
| 3 | **Fallbacks** | **None:** an owner with no accepted installation, or one unlinked, gets no federated token, whatever the catalog says. |
| 4 | **The shared namespace** | **No agents there:** it keeps the controller, its grant and the templates. The spike leftovers are deleted by hand. A grant naming no repository gets no federated token (`NoRepository`). The API's read path for the organization's runs there (`runsOf`) is checked for leftovers. |
| 5 | **Repository names** | **Always full (`owner/repo`)** once the catalog names no owner: a short name is refused, in words. |
| 6 | **`AngbandSpikeOrg`'s key** | **Kept:** its `GitHubInstallation` names the catalog's Transit key (`GH_APP_SIGNER`) as its `signer`. Same App, same installation: nothing on GitHub changes. |
| 7 | **Anthropic organizations from the web UI** | **Last (17e):** an admin adds one (name and IDs) and removes one no GitHub organization links. The federation rule in the Anthropic Console stays that organization's admin's: it is the boundary, so an API taken over can only add organizations that already trust this cluster. |

## Steps

17. **Organizations without the catalog's.** Readers before writers, the hand before the API.

    - **17a, angband-authz** (`internal/authz`). Decisions 1 to 4: a catalog `github-app` secret with no
      installation serves the objects; `anthropic-wif` with no IDs is the defaults; `audience` and `tokenUrl` on
      `AnthropicOrganization` (CRD, optional); no fallback; `NoRepository`. An old catalog works as today.
      - **e2e, T157:** a kind catalog with no inline installation and no IDs: `e2e-org` as an object, linked, and
        a federated agent works; unlinked, refused; a grant naming no repository gets no federated token.
      - *17a done 2026-12-22, as planned, but:* T157 takes the IDs out of the e2e catalog's `anthropic-wif` secret
        for a while, on the cluster as set up: `org-b`'s linked agent keeps its tokens, the catalog's own
        organization's agent is `NoAnthropicOrganization`, the shared namespace's `spike-4` is `NoRepository`, and
        with the IDs back, as before. The `github-app` side (no installation of its own) is unit-tested; e2e covers
        it once 17c renders its catalog that way. A catalog `github-app` secret with no installation needs the
        store, and a scope naming a short name is `OwnerRequired`. An organization's own `tokenUrl` is checked
        against the token hosts by the check (`Refused`) and again at each use. Wiremap unchanged.
    - **17b, angband-api, the controller, the CLI, the web UI.** Decision 5. `Installations.Catalog` empty is the
      normal case; the `configuration` link state goes, with its wording (#282); `angband organizations remove`
      treats every organization alike. An old catalog still reads as today, for one release.
      - *17b done 2026-12-22, as planned, but:* angband-api and angband-controller read the catalog as angband-authz
        does (`agent.ReadCatalog`: its owners, `Template`, `LinkedOnly`). With `Template`, every name is full and an
        owner no object names is `NotInstalled`; with `LinkedOnly`, the catalog's own installation has no Anthropic
        organization, refused in words before an agent is made. An old catalog's own organization is still listed,
        with no `anthropic` and a `detail` saying what it is; linking it is `409` (made an object first). Decision 5
        needed no new refusal: every repository angband-api and the controller take is `owner/repo` already, and a
        grant written by hand with a short name is angband-authz's `OwnerRequired` (17a). `runsOf` unchanged: it
        reads the shared namespace for admins, and finds nothing there once part AA's step 0 is done.
    - **17c, scripts and chart.** `render-grants.sh` without `GH_APP_*` and `WIF_*` IDs (with them still, for the
      rollback); `render-installation.sh` renders the first organization from `github-app.env`; e2e's setup renders
      its catalog the new way.
      - *17c done 2026-12-22, as planned, but:* `render-grants.sh` renders no ID by default and needs no file;
        `--with-ids` is the rollback. `render-installation.sh --first` renders the first organization from
        `github-app.env` with the catalog's Transit key (`GH_APP_SIGNER`), and `--anthropic <name>` links any
        organization. The e2e catalog (in the chart's values) has no installation or IDs; `setup.sh` renders
        `angband-e2e`'s `GitHubInstallation` and the `AnthropicOrganization` `e2e` with the two scripts. The shared
        namespace's grants name the test repository in full, and `spike-4` its repository (`angband.io/repo`), so
        its tokens are its organization's. T36 and T47 change the organization's objects, not the catalog; T146b
        expects `OwnerRequired` for a short name; T157 is now the first organization as an object, a grant naming no
        repository, and the rollback. angband-authz says a disallowed token endpoint before missing IDs (T55), and an
        `AnthropicOrganization`'s check names it. An installation or Anthropic organization angband-authz couldn't
        ask about (`Unreachable`, at a start before the egress is up) is checked again within 20 seconds, not 10
        minutes: CI's setup found it, and it would be `AngbandSpikeOrg`'s after part AA.
    - **17d, the docs.** Guides 4, 5, 14, 15, 16, `onboard-organization.md`, the cheatsheet, `docs/installation.md`
      part AA, a learning.
      - *17d done 2026-12-23, as planned, but:* guides 14 to 16 were mostly done with 17b; guide 4 has a section
        of its own (*A catalog with no organization of its own*), and guides 5, 9 and 13, `onboard-new-repo.md` and
        the cheatsheet follow; learning 99. Part AA's step 4 differs: `wif.env` becomes `wif_cheleb.env` (the key
        rotation then goes by name, `--apply cheleb`), and `github-app.env` stays (`--first` renders
        `AngbandSpikeOrg`'s object from it). Not changed: `install-guides/helm`'s example catalog still has its
        installation inline, which keeps working (the rollback's path); moved with the guides' next run.
    - **17e, Anthropic organizations from the web UI** (decision 7). `POST` and `DELETE
      /v1/anthropic-organizations` (IDs shown to admins only); `angband organizations anthropic add|remove`; the
      Organizations page adds one, shows its check (`Valid`, or `Refused` with Anthropic's answer), removes one
      unlinked. angband-api may create and delete `AnthropicOrganization`s; an admission policy holds it to those
      fields. **Wiremap:** angband-api writes a new kind of object, no new call.
      - **e2e, T158:** Alice adds the fake's second organization, `Valid`; links it; can't remove it while linked;
        Bob can't add one.
      - *17e done 2026-12-23, as planned, but:* the IDs are never shown, to admins either (16c's rule: names only;
        Anthropic's answer says what's wrong); the list says who added each one (`managed`) and which organizations
        link it (`linkedBy`); an object isn't changed through the API, only added and removed; T158 also checks the
        admission policy (no `tokenUrl` from an admin, no removal of an operator's). The web UI's paths are
        `/api/anthropic-organizations`, not under `/api/organizations` (learning 100).

    **On OrbStack, by hand** (recorded in `docs/installation.md`, part AA):
    0. Any time: delete the shared namespace's spike leftovers (`kubectl -n angband-agents delete agentgrant
       spike-1 spike-3 spike-4 spike-5 spike-6`, `kubectl -n angband-agents delete pod agent-nolabel`).
    1. After 17a to 17c are synced: nothing changes (the catalog still has its installation and IDs).
    2. In one `kubectl apply`: the catalog re-rendered without installation and IDs, and `AngbandSpikeOrg`'s
       `GitHubInstallation` (same App, same installation, the catalog's Transit key, `anthropic: cheleb`).
    3. Check: the object `Valid`; `angband-spike` and `lopoe` keep GitHub; a federated agent on each organization
       works; `angband organizations` shows no *Angband's own*.
    4. After a week: the IDs out of `wif.env`, and `github-app.env` out of `~/.config/angband-catalog/orbstack/`.

    **Rolling back:** re-apply the old catalog (`render-grants.sh` with the old env files) and delete
    `AngbandSpikeOrg`'s object: today's state. 17e: objects added stay; delete them by hand.

## Safety, step by step

| After | On OrbStack | What could go wrong, and what stops it |
|-------|-------------|----------------------------------------|
| 17a–17c | Nothing changes until the catalog is re-rendered | An old catalog read the new way: kept as today while it has an inline installation and IDs (tests for both) |
| Part AA step 2 | `AngbandSpikeOrg` an object like `WorldOfScala` | A gap between the catalog and the object: one `kubectl apply`; agents keep their cached tokens meanwhile. A mistake: re-apply the old catalog |
| 17e | Nothing changes until an admin adds one | An API taken over: it may add an Anthropic organization, which is useless unless its federation rule already trusts this cluster |

## Next

- **The Antigravity and OpenCode harnesses:** check first how each sends its credentials (header, variable), then
  what each provider's source needs (decision 2's defaults and overrides).
- **The whole catalog in the chart,** once nothing private is left in it.
