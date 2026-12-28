# 12. Claude on a subscription

An agent's `claude` can use **a person's Claude subscription** instead of the organization's API access (workload
identity federation, [page 4](04-credential-sources.md)). The pod still holds **only a placeholder**: the
subscription's token lives in the secret store, and angband-authz puts it in place at the gateway, like every other
secret. Plan: [`plans/claude-subscription.md`](../../plans/claude-subscription.md).

## How it works

```
your machine:  claude setup-token ──▶ scripts/store.sh put --env E CLAUDE_OAUTH - ──▶ OpenBao (angband/E/CLAUDE_OAUTH)
                                                        External Secrets, every minute ──▶ angband-authz's Secret
agent:  claude  (CLAUDE_CODE_OAUTH_TOKEN=ANGBAND_PH_CLAUDE_OAUTH)
          └─ Authorization: Bearer ANGBAND_PH_CLAUDE_OAUTH ──▶ gateway ──▶ angband-authz swaps in the real token ──▶ api.anthropic.com
```

- **The catalog secret `CLAUDE_OAUTH`** is a `file` secret, allowed only on `api.anthropic.com`, only in
  `authorization`. Sent anywhere else, its placeholder is denied and counted as a leak, like any other.
- **The credential `anthropic: personal`** (chart value `agents.credentials`, phase 7g) adds `CLAUDE_OAUTH` and
  `CLAUDE_CODE_OAUTH_TOKEN` to the agent's grant and environment, in place of `federated`'s `ANTHROPIC_FEDERATED`
  and `ANTHROPIC_AUTH_TOKEN`. It's chosen apart from the profile: any profile, either credential. **It is the
  default since step 15d** ([plan](../../plans/several-organizations.md)), for agents and runs; the organization's
  access (`federated`) is an admin's grant per user and organization ([page 14](14-users.md#the-organizations-claude-access-by-grant)),
  and spends the Anthropic organization that GitHub organization is linked to (step 16, [page 4](04-credential-sources.md#more-anthropic-organizations));
  a subscription is the user's, whatever the organization.
- **What Claude Code does with it** (Claude Code 2.1.332, checked on OrbStack, then by T99 in stage 2):
  - it accepts the placeholder as is: there's no local check of the token's format;
  - it sends it only to `api.anthropic.com`, as `Authorization: Bearer`, on `/api/claude_code/settings`,
    `/api/claude_code/policy_limits` and `/v1/messages`;
  - with a valid token it makes no refresh, no profile call, and contacts no other host.

## Each user's own (phase 7g)

With users ([page 6](06-agents.md)), `CLAUDE_OAUTH` can be **personal**: the catalog marks it `scope: user`, and
each user's value lives at `angband/<env>/users/<id>/CLAUDE_OAUTH`. An agent gets **its namespace's user's**
value, never another's, whatever its grant says: one catalog entry, one `--anthropic personal`, for everyone.

- **The environment:** `scope: user` on the catalog's `CLAUDE_OAUTH`, and `secretStore.personalKeys: [CLAUDE_OAUTH]`
  in its values, in place of `secretStore.keys`. angband-users writes one ExternalSecret per user, into a
  Secret `angband-user-<id>-claude-oauth` in `angband-user-secrets` (never the user's namespace), which angband-authz
  watches: adding a user restarts nothing. That namespace needs its own External Secrets
  ([`deploy/secret-store/README.md`](../../deploy/secret-store/README.md#the-users-personal-secrets)).
- **A user's value:** they run `claude setup-token`, then `angband secrets set CLAUDE_OAUTH` and paste it
  ([page 14](14-users.md#personal-secrets)). Without angband-api, an admin stores it with `scripts/store.sh put --env E
  --user <id> CLAUDE_OAUTH -`, or hands the user a store token that writes their values and nothing else
  (`scripts/store.sh setup-user`).
- **Refused, with what to do:** `personal` (asked for, or the default) in a namespace with no user (the shared
  `angband-agents`: there, ask for `--anthropic federated`), or for a user with no value: angband-authz doesn't
  accept the grant, and `up` stops with its message. There's no fallback to anyone else's subscription.
- **Unlike the environment's keys,** a missing personal value stops nothing else: each user's key has its own
  ExternalSecret.

A triggered run is always its labeller's since step 15d, and may use their subscription only if the cluster allows it
(`controller.allowPersonal: true`, off in the chart: **whether the subscription's terms allow unattended runs is
yours to check**, decision 7 of [the plan](../../plans/claude-subscription.md)): [page 13](13-triggers.md#whose-run-it-is).
Users overall: [page 14](14-users.md).

**On OrbStack, `CLAUDE_OAUTH` is personal** since 7g step 6 (#108): `secretStore.personalKeys`, and `scope: user` in
`deploy/catalog/grants.yaml`. Its value is yours, at `angband/orbstack/users/<your id>/CLAUDE_OAUTH`, and only agents
in your namespace get it. "Setting it up" below is the environment-wide way, for a cluster without users.

## Why not `/login` in the container

`/login` would write a real, long-lived token, with its refresh token, into the agent's workspace.
angband-authz only catches *placeholders* sent where they may not go, and lets requests without one through
unchanged. So an agent led astray by a prompt could push that token to GitHub, which its grant allows, and nothing
would notice. The login happens on your machine instead, and the token goes straight into the store.

**Nor `claude`'s first-run setup.** Started interactively with a fresh HOME, `claude` runs it even with
`CLAUDE_CODE_OAUTH_TOKEN` set, and its login step calls `platform.claude.com`, which no agent may reach: the session
ended with `Failed to connect to platform.claude.com`, on the subscription all the same (angband-authz had let its
calls to `api.anthropic.com` through). The agent image's `claude` is a wrapper
([`harnesses/claude/wrapper.sh`](https://github.com/cheleb/angband-harnesses/blob/main/harnesses/claude/wrapper.sh)) that sets `hasCompletedOnboarding: true`
in `~/.claude.json`, keeping the rest, before it runs the real one. `claude -p` never had the problem. In an agent
started from an older image: `angband exec <agent> -- sh -c 'jq ".hasCompletedOnboarding = true" ~/.claude.json >
/tmp/c && cat /tmp/c > ~/.claude.json'`.

## Setting it up

Once per environment, by the person whose subscription it is:

1. **The token**, on your machine (it opens a browser):
   ```sh
   claude setup-token
   ```
2. **Into the store.** Paste the token at the prompt. It isn't shown, and never goes to a file, a command line or
   your shell's history:
   ```sh
   scripts/store.sh put --env orbstack CLAUDE_OAUTH -
   ```
3. **The environment opts in** (OrbStack does already). In `deploy/values/<env>.yaml`:
   - add `CLAUDE_OAUTH` to `secretStore.keys`;
   - nothing else: the chart's `agents.credentials` has the `personal` choice.

   The catalog (`deploy/catalog/grants.yaml`) has the secret for every environment; it's "unavailable" until the
   value is there. **Order matters:** the value in the store first, then the key in the values. A key listed before
   its value is in the store stops External Secrets' refresh of **every** key.

Then:
```sh
angband up <owner/repo> --anthropic personal        # any profile: --profile orca --anthropic personal
```

## Renewing

The token lasts about a year, and the pod can't refresh it. When it expires, Claude gets `401`s, and `angband logs`
shows them as allowed requests that failed upstream. Run steps 1 and 2 again. External Secrets brings the new value
within a minute, and angband-authz picks it up with no restart: wait for `secret values changed` in its log.

## Rules

- **The environment's value is one subscription for the environment.** Anyone who may create an AgentGrant in the
  shared namespace could use it. That's why the chart's defaults don't include it and an environment opts in. A
  subscription per person is a personal secret, above: only its owner's agents get it.
- **An agent never holds both `CLAUDE_CODE_OAUTH_TOKEN` and an API credential** (`ANTHROPIC_AUTH_TOKEN` or
  `ANTHROPIC_API_KEY`). Given both, Claude Code uses both, each for some of its calls, and every call succeeds,
  so only the log would show it. Since 7g an agent gets exactly one Anthropic credential, and a profile naming a
  credential's secret or variable is refused (T101).
- **Interactive agents only, for now.** A subscription is a person's, for their own use. Whether unattended runs
  (phase 7d) may use it depends on the subscription's terms; 7d's plan must decide it explicitly.

## Tests

| Test | What it shows |
|------|---------------|
| T99a | The agent's environment holds the placeholder, and no API credential |
| T99b | A call succeeds, logged as allowed with `CLAUDE_OAUTH` and no deny: `curl` against the fake (stage 1), `claude -p` against the real API (stage 2) |
| T99c | No real value in the pod's environment or files |
| T100 | The placeholder sent to `api.github.com` is denied as a leak |
| T101 | The CLI refuses a profile naming a credential's secret or variable (unit test) |

Stage 2 skips T99 and T100 in an environment without `CLAUDE_OAUTH`. The tests' leak detector learns most values
from local files. A subscription's token has none, so it reads that one from the cluster's Secret.
