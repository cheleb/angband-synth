# Claude through a subscription, behind a placeholder

**Status: done (2026-12-07).** Decided the same day, every proposal accepted. Steps 2–4: #66; step 5: #67, stage 2 run by you; step 6: the docs. Asked for after the MVP: "let the user jump in the container and `/login` to the
Anthropic subscription". This plan does the same job without the container's `/login`, so the agent still holds only
placeholders.

## Goal

An agent's `claude` can use **a person's Claude subscription** instead of the organization's API access through
workload identity federation (`ANTHROPIC_FEDERATED`). The pod still holds **no real credential**: the subscription's
token lives in the secret store, and angband-authz puts it in place at the gateway, like every other secret.

Both ways of reaching Anthropic stay available. Each agent gets one or the other through its profile.

## Why not `/login` in the container

- `/login` writes a real, long-lived token (including its refresh token) to `~/.claude/.credentials.json` in the pod's
  workspace.
- angband-authz only catches placeholders sent where they may not go. Requests without a placeholder go out unchanged
  (`internal/authz/subst.go`). So an agent led astray by a prompt could push that token to GitHub, which its grant
  allows, and nothing would see it.
- It also needs extra plumbing: the profile's `ANTHROPIC_AUTH_TOKEN` would override the login, and the OAuth hosts
  would have to be allowed.

Every other Angband secret is a placeholder in the pod, with the real value only in angband-authz. The subscription
should work the same way.

## What exists (checked 2026-12-07)

- **The catalog** (`deploy/catalog/grants.yaml`) has `ANTHROPIC_API_KEY` (a `file` secret, `x-api-key`) and
  `ANTHROPIC_FEDERATED` (`anthropic-wif`, `authorization`). A `file` secret's value comes from the store: OpenBao KV at
  `angband/<env>/<KEY>`, synced by External Secrets (`secretStore.keys`) into angband-authz's Secret. A changed value
  reaches angband-authz without a restart (phase 3).
- **Substitution works on a header's value.** In `Authorization: Bearer ANGBAND_PH_…`, only the placeholder is replaced,
  which is how `GITHUB_TOKEN` and `ANTHROPIC_FEDERATED` already work.
- **Profiles** (`agents.profiles` in the chart and the values files) map environment variables to placeholders only.
  The CLI refuses a value that doesn't *start* with `ANGBAND_PH_` (`internal/agent/config.go`). `repo-rw` and `orca` set
  `ANTHROPIC_AUTH_TOKEN: ANGBAND_PH_ANTHROPIC_FEDERATED`.
- **`scripts/store.sh put --env E KEY FILE`** stores a file's content as a key and never prints values.
- **The fake upstream** accepts `x-api-key` with the static key, or a Bearer token it minted itself (a federation
  exchange). It knows no static OAuth token.
- **Claude Code's subscription login has a non-interactive form:** `claude setup-token`, run where a browser is,
  prints a long-lived (about a year) token for `CLAUDE_CODE_OAUTH_TOKEN`.

## Decisions

| # | Question | Proposed |
|---|----------|----------|
| 1 | **Where the login happens** | **On your machine, not in the pod:** `claude setup-token`. Its token goes into the store. The pod never runs a login and never holds the token. |
| 2 | **The catalog secret** | **`CLAUDE_OAUTH`**: placeholder `ANGBAND_PH_CLAUDE_OAUTH`, hosts `[api.anthropic.com]`, surfaces `[authorization]`, `source: {type: file}`. It's a new store key (`secretStore.keys` in every values file that uses it). No new source type and no code in angband-authz, if step 1 confirms decision 4. |
| 3 | **How the token gets into the store** | **`scripts/store.sh put --env E CLAUDE_OAUTH -`**: a new `-` for FILE reads the value from a no-echo prompt when stdin is a terminal, or from stdin otherwise. You paste the token from `claude setup-token`; it never goes to a file, a command line or the shell's history. **Not an `angband login` command:** the CLI has no rights on the store and should keep it that way (only `store.sh` holds the writer token). A CLI command can come later if it's wanted, as a wrapper around the same thing. |
| 4 | **What Claude Code must accept (checked in step 1, before anything is built)** | (a) A placeholder in `CLAUDE_CODE_OAUTH_TOKEN`, with no local check of its format. (b) Subscription calls go only to `api.anthropic.com`, with the token in `Authorization: Bearer`. (c) No refresh or token exchange elsewhere. angband-authz's leak denials show it directly: any other host or header that gets the placeholder is denied and logged with the secret's name. **If (a) fails** because Claude Code wants the `sk-ant-oat01-` prefix: the placeholder becomes `sk-ant-oat01-ANGBAND_PH_CLAUDE_OAUTH`. angband-authz already finds a placeholder inside a value. Only the CLI's rule changes, from "starts with" to "contains `ANGBAND_PH_`", and the fake value stays a placeholder. **If (b) or (c) fails:** we stop and come back with what was seen. |
| 5 | **Choosing it for an agent** | **A profile**, like everything an agent holds. OrbStack's values get **`repo-rw-sub`** and **`orca-sub`**: the same grants as `repo-rw` and `orca`, with `CLAUDE_OAUTH` instead of `ANTHROPIC_FEDERATED` and `CLAUDE_CODE_OAUTH_TOKEN: ANGBAND_PH_CLAUDE_OAUTH` instead of `ANTHROPIC_AUTH_TOKEN`. **A profile never sets both:** Claude Code would pick the API one, silently (step 1 checks the order). The CLI refuses a profile that sets `CLAUDE_CODE_OAUTH_TOKEN` together with `ANTHROPIC_AUTH_TOKEN` or `ANTHROPIC_API_KEY`. No new flag on `angband up`: `--profile repo-rw-sub` is the choice. |
| 6 | **Whose subscription** | **One per environment**, the person who runs it. That fits OrbStack and kind, where you're the only user. In a shared cluster, anyone who may create an AgentGrant could use the subscription, so **the chart's default values don't include it**: an environment opts in by adding the key and the profiles. Subscriptions per person belong with 7e (several users) and aren't designed here. |
| 7 | **Unattended runs** | **Interactive agents only, for now.** A subscription is a person's, for their own use. Whether 7d's unattended runs may use it depends on the subscription's terms, which you check before 7d's plan relies on it. Until then, the guide page says so and 7d's plan must decide it explicitly. |
| 8 | **Expiry and rotation** | The token lasts about a year and the pod can't refresh it. When it expires, Claude gets 401s and `angband logs` shows them as allowed calls with an upstream 401. To renew: run `claude setup-token` and `store.sh put` again; External Secrets brings the new value within `refreshInterval` (1 min), with no restart. The guide page gives both commands. No expiry alert in this plan: the token's expiry isn't known to us (it's opaque). |
| 9 | **Tests** | **Stage 1 (kind, fakes):** the fake upstream accepts a static OAuth token (`FAKE_OAUTH_TOKEN`) as Bearer. e2e puts it in the store as `CLAUDE_OAUTH`, and the e2e values get a `repo-rw-sub` profile. New tests: **T99**, an agent on `repo-rw-sub` gets a message from `/v1/messages` and its environment holds only the placeholder; **T100**, that placeholder sent to `api.github.com` is denied as a leak of `CLAUDE_OAUTH`; **T101**, the CLI refuses a profile that sets both variables (unit test, not e2e). **Stage 2 (OrbStack, `make e2e-real`):** T99 against the real `api.anthropic.com`, skipped unless the environment has `CLAUDE_OAUTH`. Plus one by-hand check: `claude` in an agent on `repo-rw-sub` answers, and the subscription's usage moves while the federation's doesn't. |

## Steps

1. **Check decision 4 on OrbStack**, by hand, with no code change:
   - add `CLAUDE_OAUTH` to the catalog and the store (pasted by hand, with today's `store.sh put` and a temporary file
     that's deleted after);
   - start an agent on a hand-written profile with only `CLAUDE_CODE_OAUTH_TOKEN`;
   - run `claude -p "hello"`, then read `angband logs`: every request carrying the placeholder, its host and header,
     and any leak denial;
   - also run with `ANTHROPIC_AUTH_TOKEN` set too, to see which one wins.

   Write down what was seen, here and in `docs/learnings.md`. Take decision 4's fallback if needed, or stop.
2. **The store and the catalog:** `store.sh put … -`; `CLAUDE_OAUTH` in the catalog; `secretStore.keys` in OrbStack's
   values. *Done in the steps 2–4 PR.* e2e's values move to step 5: their store gets the value in `setup.sh`, and a key
   listed before its value is in the store stops External Secrets' refresh of every key (step 1).
3. **The CLI:** refuse a profile that sets `CLAUDE_CODE_OAUTH_TOKEN` with an API credential (T101). Step 1 didn't need
   "contains" instead of "starts with". *Done in the steps 2–4 PR.*
4. **The profiles:** `repo-rw-sub` and `orca-sub` in OrbStack's values (*done in the steps 2–4 PR*); `repo-rw-sub` in
   e2e's goes with step 5.
5. **The tests:** e2e's store key and `repo-rw-sub` profile, the fake's static OAuth token, T99 and T100 in stage 1, T99 in stage 2. Stage 1 green in CI; you run
   stage 2 on OrbStack (auto-sync paused). *As built:* the fake reads its token from its credentials files
   (`claude-oauth`, made up by `setup.sh`) like its other values, not from `FAKE_OAUTH_TOKEN`; `setup.sh` stores it
   through `store.sh put … -`. T99 has three parts: the environment (a), a call allowed with `CLAUDE_OAUTH` (b:
   `curl` against the fake, `claude -p` in stage 2), nothing real in the pod (c). **Not foreseen:** the tests' leak
   detector learns values from local files, and a person's token has none (decision 3). Once OrbStack's Secret held
   `CLAUDE_OAUTH`, stage 2's leak control (T15-) would have failed, and the redactor wouldn't have hidden that
   token. The detector now takes store-only values without a local file from the cluster's Secret.
6. **The docs:** a guide page `12-claude-subscription.md` (what it is, the two commands to set it up and to renew, the
   one-person-per-environment rule, unattended use not decided), a line in `04-credential-sources.md` and the
   cheatsheet, and the lessons in `docs/learnings.md`.

One PR for steps 2–4, one for 5, one for 6, or steps 2–5 together if they stay small.

## Step 1, results

**1a, no token (2026-12-07, OrbStack, Claude Code 2.1.332).** An agent on `repo-rw`, `claude -p` run with
`CLAUDE_CODE_OAUTH_TOKEN=ANGBAND_PH_CLAUDE_OAUTH` while that placeholder isn't in the catalog: angband-authz denies and
logs every request carrying it.
- **4(a) holds:** no local check of the token's format; the placeholder went out as is. The fallback isn't needed, and
  the CLI's "starts with `ANGBAND_PH_`" rule stays.
- **4(b), so far:** always `Authorization: Bearer`, always `api.anthropic.com`: `GET /api/claude_code/settings`,
  `GET /api/claude_code/policy_limits`, `POST /v1/messages`. No other host was tried.
- **Both variables set:** split, not chosen. `/v1/messages` used `ANTHROPIC_AUTH_TOKEN` (federation, allowed); one
  `/api/claude_code/settings` used the subscription's placeholder. Decision 5's refusal is needed.
- **Not seen yet:** what a *valid* token makes Claude Code do next (a profile call, a refresh elsewhere: 4(c)). Every
  call failed at the first 403, so that needs the real token: 1b.

**1b, the real token (2026-12-07, OrbStack).** Your `claude setup-token` token in the store as `CLAUDE_OAUTH`
(by hand: a temporary file, auto-sync paused, the ExternalSecret patched, the catalog applied with the secret, the
probe's grant patched). `claude -p` with only `CLAUDE_CODE_OAUTH_TOKEN=ANGBAND_PH_CLAUDE_OAUTH`:
- **It works:** an answer, and a run that used a tool. Every Anthropic request was allowed with `CLAUDE_OAUTH`
  substituted: the same three paths as in 1a, on `api.anthropic.com` only.
- **4(c) holds:** with a valid token, no refresh, no profile call, no other host (no deny in the log).
- **Nothing real in the pod:** no `sk-ant-` in its environment, `HOME` or workspace.
- **The leak check works:** the placeholder sent to `api.github.com` was denied, logged as a leak of `CLAUDE_OAUTH`.
- **A new value reached angband-authz with no restart**, about 50 s after the catalog: both replicas logged
  `secret values changed`.

Put back afterwards: the probe agent deleted, auto-sync on, the ExternalSecret reverted by ArgoCD (and External
Secrets dropped the key from the Secret). Left on purpose: the value in the store (step 2 lists it) and the catalog
entry (unavailable until then, harmless).

**Step 1 is done. Decision 4 holds without its fallback.**

## Done when

- An agent on `repo-rw-sub` runs `claude` on your subscription, on OrbStack, and its pod (environment and workspace)
  holds no real Anthropic credential.
- That placeholder sent anywhere but `api.anthropic.com` is denied as a leak, and stage 1 tests it.
- Renewing the token is two commands and needs no restart.
- Federation (`repo-rw`, `orca`) works as before: stage 1 and stage 2 unchanged otherwise.

## Not in this plan

- `/login` inside the container (see above), and any real credential in a pod.
- An `angband login` command (decision 3).
- Subscriptions per person in a shared cluster (decision 6, with 7e).
- Unattended runs on a subscription (decision 7, with 7d).
