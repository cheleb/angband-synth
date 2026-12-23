# Antigravity, a second harness

**Status: proposed (2026-12-23).** Step 18. It replaces 7c ([phase-7-next.md](phase-7-next.md), Gemini CLI, postponed
on 2026-12-10): the Antigravity CLI (`agy`) is Google's successor to the Gemini CLI. OpenCode comes after it, and the
two together say what to generalize.

## Goal

**An agent, or a run, can use `agy` next to `claude`, with step 15's rules:**
- a person's own credential by default;
- the organization's access only when an admin grants it, per user and per GitHub organization.

As with `claude`, the program holds placeholders only, and angband-authz swaps them at the gateway. Orca runs too: Angband gives the credentials and the profile choice, and angband-orca learns to run `agy`.

**Progressive and safe:**
- each pull request works alone;
- nothing changes for `claude`;
- the Google side is off until an environment turns it on.

Not in scope: OpenCode (step 19); a provider-neutral organization object (after OpenCode, with three cases to compare).

## What is known (2026-12-23, to confirm in 18a)

Sources are secondary blogs and Google's install page, which is why 18a comes first.
- **Headless runs:** `agy -p` (`--print`) runs headless with `--output-format`, and exits non-zero when no answer comes.
- **API key:** since CLI 1.1.13, `GEMINI_API_KEY` works headless, with `"modelProvider": "gemini"` in its settings.
  - Without a key, or without that setting, `agy` falls back to the Google sign-in, which an agent can't do. This is `claude`'s first-run problem again (#261): a wrapper, or settings written at the first run.
  - A key in `GOOGLE_API_KEY` or a `.env` file is ignored.
- **Vertex AI:** a route exists through Application Default Credentials (`AGY_ADC_AUTH`, or `enableAdc` in the settings), and so does workload identity federation. Whether they work headless is unconfirmed.
- **Terms:** whether calling `agy` from another tool is acceptable is an open question on Google's forum. Like `allowPersonal`, the chart keeps it off until the operator has read them.

## Decisions

| # | Topic | Proposal |
|---|-------|----------|
| 1 | **The personal credential** | The user's own Gemini API key, a personal secret like `CLAUDE_OAUTH` (scope user, `angband secrets set GEMINI_API_KEY`). The agent's `GEMINI_API_KEY` holds a placeholder, and angband-authz swaps it on `generativelanguage.googleapis.com`. 18a checks how `agy` sends the key: a header (`x-goog-api-key`) is swapped as today; a query parameter (`?key=`) needs a new surface. A free key comes from Google AI Studio with any Google account. |
| 2 | **The organization's access** | Vertex AI through Google Cloud workload identity federation: angband-authz trades its service account token at `sts.googleapis.com` for a Google access token, as it does with Anthropic, and caches one per organization. On the organization's side: a Google Cloud project with billing, and a workload identity pool provider that trusts the cluster's issuer and subject. |
| 3 | **Its object** | A new cluster-scoped kind, `GoogleCloudProject`: its project, location, pool and provider, IDs only, checked by angband-authz like an `AnthropicOrganization`. `GitHubInstallation.spec` gains `google:`, linked by an admin like `anthropic:`. One provider-typed kind for both waits for OpenCode. |
| 4 | **The image** | `agy` in the same agent image, with a second wrapper that writes its settings (`modelProvider`) before the first run. The image contract test covers both programs. On OrbStack, `make agent-image` after the change. |
| 5 | **The choice per agent and run** | A `gemini` provider in the profiles' boundary, with choices `personal` and `federated` (later `subscription`, decision 6); `--credential gemini=…` on `up`, with no new flag. The web UI's start form already lists providers. A run follows step 15: its labeller's key by default, the organization's access if granted. |
| 6 | **Google account sign-in** | Wanted, later (18f), as a second personal choice beside the key, like `claude` on a Pro/Max subscription. 18a looks at what `agy` caches after a sign-in, whether it refreshes against `oauth2.googleapis.com`, and whether a long-lived token can be made once on the user's machine (as `claude setup-token` does), then stored and swapped. 18f is dropped if the answer is no, or if the terms forbid it. |
| 7 | **Orca** | Runs too. Here, the credentials and the profile choice; in angband-orca, `agy -p` as a stage, and `agy` with the same wrapper in its image. Checked after 18c: a labelled issue starts an Orca run whose stages use `agy` on a personal key. |

## Steps

18. **Antigravity.** Readers before writers, the personal path before the federated one.

    - **18a, a spike in kind** (no product code, findings in this plan and a learning):
      - `agy` in a pod behind the gateway, with a key from the user;
      - every host it calls, from angband-authz's deny log;
      - how it sends the key, and what it writes at its first run;
      - `-p` with no terminal;
      - what a sign-in caches (decision 6).
      - **Go/no-go** for 18b.
    - **18b, the image:** `agy`, its wrapper and settings in `images/agent`; the image contract test; Renovate follows its version.
    - **18c, personal:**
      - the `gemini` provider and its `personal` choice;
      - the `GEMINI_API_KEY` personal secret;
      - angband-authz's swap for its hosts;
      - the chart's switch, off by default.
      - **e2e:** the fake upstream answers like Gemini; an agent's `agy -p` works on a placeholder with no deny, and without the switch it is refused in words.
      - Orca's side follows in angband-orca.
    - **18d, federated** (needs a Google Cloud project; without one, it waits, as 7e did):
      - `GoogleCloudProject`;
      - the STS exchange and its cache in angband-authz;
      - the link from `GitHubInstallation`;
      - the admin's grant per user per organization.
      - **e2e:** a fake STS.
    - **18e, the API, the CLI, the web UI, the docs:**
      - the object added and linked by an admin, as in 16c and 17e;
      - guide pages;
      - `docs/installation.md` part AC on OrbStack.
    - **18f, Google sign-in, later:** a `gemini=subscription` choice, if 18a allows it.

**Wiremap:** 18c adds calls to `generativelanguage.googleapis.com`, and 18d calls to `sts.googleapis.com` and
Vertex AI: new outside nodes and edges, each in its step.

## Safety, step by step

| After | On OrbStack | What could go wrong, and what stops it |
|-------|-------------|----------------------------------------|
| 18a | Nothing | A spike in kind, with the user's key only in a kind secret |
| 18b | A larger image, after `make agent-image` | `claude` broken by the image: the contract test runs both programs |
| 18c | Nothing until the switch is on and a user stores a key | A key leaking to the agent: placeholders only, as for `CLAUDE_OAUTH`; e2e checks the agent never holds it |
| 18d | Nothing until an operator adds a project | A project that doesn't trust the cluster: refused by the check, as for Anthropic |

## Next

OpenCode (step 19). Then, with three cases, whether `AnthropicOrganization` and `GoogleCloudProject` become one
provider-typed kind.

## Sources

[antigravity-cli issue #632](https://github.com/google-antigravity/antigravity-cli/issues/632),
[Antigravity CLI install and auth](https://antigravity.google/docs/cli/install),
[API-key auth in 1.1.13](https://mindpattern.ai/s/2026-08-16-antigravity-cli-1-1-13-added-direct-gemini-api-key-auth-and-fixed-trajectory-truncati),
[headless `-p`](https://dev.to/hippo0913/google-antigravity-agy-cli-commands-fork-headless-p-5d99),
[Vertex AI workbench guide](https://docs.cloud.google.com/vertex-ai/docs/workbench/instances/gemini-cli),
[the terms question](https://discuss.ai.google.dev/t/is-invoking-the-official-antigravity-cli-agy-print-from-a-third-party-developer-tool-an-acceptable-use/175462).
