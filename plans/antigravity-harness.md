# Antigravity, a second harness

**Status: accepted; 18a, the spike (2026-12-28: go), the image, and 18c, personal keys (2026-12-29, live on OrbStack: [installation.md](../docs/installation.md), part AI), Orca on `agy` (the same day), 18d, an organization's Google Cloud project (2026-12-30, live on OrbStack: parts AJ to AL), and 18e, the admin's side (the same day, parts AM and AN), done; 18f, Google sign-in, dropped (2026-12-30).** Step 18. It replaces 7c ([phase-7-next.md](phase-7-next.md), Gemini CLI, postponed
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
- **Vertex AI** (*settled below, for 18d*)**:** a route exists through Application Default Credentials (`AGY_ADC_AUTH`, or `enableAdc` in the settings), and so does workload identity federation. Whether they work headless is unconfirmed.
- **Terms** (*settled 2026-12-30, [below](#why-18f-is-dropped-2026-12-30)*)**:** whether calling `agy` from another tool is acceptable is an open question on Google's forum. Like `allowPersonal`, the chart keeps it off until the operator has read them.

## What 18a found (2026-12-28, `agy` 1.6.4)

Two setups, no product code. **The recorder:** `agy` in the agent image, on a network with no way out, where every name
led to a server of ours that wrote down each request. **The gateway:** the e2e kind cluster, with one more provider and
one more catalog secret, that host routed to the real Google.

| Question | Answer |
|----------|--------|
| **How the key travels** | A header, `X-Goog-Api-Key`, on `generativelanguage.googleapis.com`. angband-authz swaps it with **catalog data only**: `surfaces: [x-goog-api-key]` |
| **Through the gateway** | The placeholder swapped (`allow`, `secrets: [GEMINI_API_KEY]`); Google refused the made-up key we stored. An agent whose grant has no such secret is refused, and `agy` prints angband-authz's words |
| **With a valid key** | Yes: with Gemini 3.6 Flash, `agy -p` fixed a bug in a file, ran a command and gave its output (93 s for 5 calls, nearly all of it waiting for Google). The key was nowhere in the agent: its variable held the placeholder, and no file in HOME or `/tmp` had a key |
| **The free tier** | It allows **no request at all** to `agy`'s default model, Gemini 4 Neon (429, `limit: 0`), and its Flash models were overloaded: 3.6 answered in 2 to 42 s, with some 503s; 3.7 and 3.8 not once with an answer. The gateway's log shows the wait was Google's |
| **Its CA** | `SSL_CERT_FILE` is enough; without it, `agy` refuses the gateway's certificate and exits with 3 |
| **No terminal** | `agy -p … --output-format json </dev/null` works: 0 with an answer, 1 without a key |
| **The setting it needs** | `{"modelProvider": "gemini"}` in `~/.gemini/antigravity-cli/settings.json`. Without it, `-p` waits 60 s for a Google sign-in, even with a key |
| **First interactive start** | A setup that begins with a colour scheme; no sign-in with that setting. What marks it done: `cache/onboarding.json`, next to the settings. Its second page is Google's terms and a consent to data collection, so the image doesn't mark it done (step 7 of [agent-images.md](agent-images.md)) |
| **The other hosts** | `play.googleapis.com/log` (telemetry, every run) and `www.gstatic.com` (the plugin marketplaces, interactive only). It works without either |
| **Telemetry** | No switch: `enableTelemetry` is kept with a Google account, not read from the file. Blocked, it makes **every run end 5 s late**. With `play.googleapis.com` at `127.0.0.1` in the pod's `hostAliases`, no wait |
| **Updates** | `AGY_CLI_DISABLE_AUTO_UPDATE` is in the binary, not in the documentation. No update call was seen in 28 s, with or without it |
| **The image** | GitHub releases for Linux arm64 and x64, with a sha256 each: 122 to 133 MB packed, 355 MB unpacked (arm64). glibc only |
| **A Google sign-in** (decision 6) | It refreshes at `oauth2.googleapis.com/token`, with the refresh token in the request's **body**, then calls `*-pa.googleapis.com`. angband-authz swaps headers only, and we found no long-lived token like `claude setup-token`'s |

**So:**
- **18b and 18c: go.**
- **18c's guide says it:** a key from a project with billing, or a Flash model chosen (`--model`, or `model` in the settings). The free
  tier's refusal is long, and doesn't say that another model would work.
- **18b** also needs the settings file in the wrapper, and the telemetry host's alias in agents' pods.
- **18f doesn't fit as it stands.** angband-authz would have to hold the refresh token and refresh it itself, as it mints the App's
  tokens. Not worth planning before 18c, and the terms question comes first. *Dropped since:* the next section.

## Why 18f is dropped (2026-12-30)

Read again after 18d, with Google's [terms](https://antigravity.google/terms), [FAQ](https://antigravity.google/docs/faq) and
[sign-in page](https://antigravity.google/docs/install/?tab=cli) as they were that day (none shows a date).

| Way | Why not |
|-----|---------|
| **angband-authz holds the sign-in's refresh token,** as it answers `agy`'s token request since 18d2 | It looks feasible now, but section 6(a) of the terms forbids using Antigravity's OAuth tokens "directly within third-party software, tools, or services outside the official Antigravity runtime". We read angband-authz as such a service; Google hasn't said so. The user's access could be suspended |
| **The user signs in inside the agent,** with `agy login --no-browser` | The real token would sit in the agent, which Angband exists to avoid. A labelled run starts in a fresh pod, so it would have no sign-in |
| **A long-lived token, made once,** as `claude setup-token` does | Google documents none. [Asked for in October](https://github.com/google-antigravity/antigravity-cli/issues/1194), with no written answer from Google |

**Instead:** a personal key (18c), or the organization's project (18d). **What would reopen it:** a long-lived token that Google's terms let us store and swap.

**The other terms question has its answer:** the FAQ permits running the unmodified CLI headless (`agy -p`), and the terms permit calling it from
another harness. Not permitted: `agy` as a raw model proxy, or one person's access shared among several.

## What was checked for 18d (2026-12-29)

**The real Google, on OrbStack's identity,** with a new project: angband-authz's ServiceAccount token, exchanged at `sts.googleapis.com`, then
`gemini-4-hydrogen` on Vertex AI answered.

**`agy` 1.6.4 on its Vertex AI route,** on a network with no way out, a local server in Google's place.

| Question | Answer |
|----------|--------|
| **The cluster's issuer** | `https://kubernetes.default.svc.cluster.local` is accepted, with the cluster's public keys uploaded. Google never calls the cluster |
| **A service account in between** | Not needed: the pool's principal has the roles itself (`aiplatform.user`, and `serviceUsageConsumer` for the `x-goog-user-project` header `agy` sends) |
| **How `agy` is told** | `AGY_ADC_AUTH=true`, `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_LOCATION`, and Google's usual credentials (a file, or a machine's metadata server) |
| **What it sends** | `Authorization: Bearer <what its token request got>`, to `aiplatform.googleapis.com/v1/projects/<project>/locations/global/publishers/google/models/…`. With a placeholder as that token, it answered |
| **Its other calls** | `www.googleapis.com` (who am I) and `businessaicode.googleapis.com` (the list of models). It works with a 404 from the first, and a 403 from the second: it uses its built-in list. **A 404 from the second stops it** (*model … not recognized*) |
| **Claude on Vertex AI** | It asks at each start whether the project has Claude models. A project that turned them on offers them in `agy`, on the organization's bill |
| **The location `eu`** | Not settled: it needs another host, which the test didn't have. `global` first |
| **The cost** | Google's trial credit doesn't cover Gemini (sign-ups since 2026-11-16). A budget only alerts; a **spend cap** pauses the service |

## Decisions

| # | Topic | Proposal |
|---|-------|----------|
| 1 | **The personal credential** | The user's own Gemini API key, a personal secret like `CLAUDE_OAUTH` (scope user, `angband secrets set GEMINI_API_KEY`). The agent's `GEMINI_API_KEY` holds a placeholder, and angband-authz swaps it on `generativelanguage.googleapis.com`. 18a checks how `agy` sends the key: a header (`x-goog-api-key`) is swapped as today; a query parameter (`?key=`) needs a new surface. A free key comes from Google AI Studio with any Google account, but it can't use the default model (18a). |
| 2 | **The organization's access** | Vertex AI through Google Cloud workload identity federation: angband-authz trades its service account token at `sts.googleapis.com` for a Google access token, as it does with Anthropic, and caches one per organization. On the organization's side: a Google Cloud project with billing, and a workload identity pool provider that trusts the cluster's issuer and subject. |
| 3 | **Its object** | A new cluster-scoped kind, `GoogleCloudProject`: its project, location, pool and provider, IDs only, checked by angband-authz like an `AnthropicOrganization`. `GitHubInstallation.spec` gains `google:`, linked by an admin like `anthropic:`. One provider-typed kind for both waits for OpenCode. |
| 4 | **The image** | *Amended 2026-12-28 ([agent-images.md](agent-images.md)):* **an image of its own,** `angband-agent-antigravity`, in the repository `angband-harnesses`, with a wrapper that writes its settings (`modelProvider`) before the first run. *(It was to go in the same image as `claude`.)* |
| 5 | **The choice per agent and run** | A `gemini` provider in the profiles' boundary, with choices `personal` and `federated`; `--credential gemini=…` on `up`, with no new flag. The web UI's start form already lists providers. A run follows step 15: its labeller's key by default, the organization's access if granted. |
| 6 | **Google account sign-in** | *Dropped 2026-12-30 ([why](#why-18f-is-dropped-2026-12-30)).* Wanted, later (18f), as a second personal choice beside the key, like `claude` on a Pro/Max subscription. 18a looks at what `agy` caches after a sign-in, whether it refreshes against `oauth2.googleapis.com`, and whether a long-lived token can be made once on the user's machine (as `claude setup-token` does), then stored and swapped. 18f is dropped if the answer is no, or if the terms forbid it. |
| 7 | **Orca** | Runs too. Here, the credentials and the profile choice; in `angband-harnesses` (`angband-orca` until its rename), `agy -p` as a stage, and the image `angband-agent-antigravity-orca`. Checked after 18c: a labelled issue starts an Orca run whose stages use `agy` on a personal key. |

### For 18d (2026-12-29)

| # | Topic | Proposal |
|---|-------|----------|
| 7 | **What a `GoogleCloudProject` holds** | `projectId`, `projectNumber`, `pool`, `provider`, and `location` (`global` by default). IDs only. The audience of angband-authz's token follows from them. No service account: Vertex AI takes the federated identity directly. |
| 8 | **`agy` fetches a token itself** | It reads a Google credentials file and asks `oauth2.googleapis.com/token`. angband-authz **answers that request itself, with the placeholder**, only for a grant holding the federated secret; nothing goes to Google. `agy` then sends `Authorization: Bearer <placeholder>`, swapped as for `claude`. |
| 9 | **The project's ID in the agent** | `agy` puts it in each URL, so the agent has it (`GOOGLE_CLOUD_PROJECT`), written at its start from the repository's organization's link. It isn't a secret. An agent that changes it gains nothing: the token is its organization's, which Google accepts only where that organization's pool has a role. |
| 10 | **The image** | The credentials file is made when the image is built, with a throwaway key Google has never seen. The wrapper uses it when `AGY_ADC_AUTH` is set, and takes `modelProvider: gemini` out of the settings: left there, `agy` calls the Gemini API instead. |
| 11 | **The admin's grant** | **The same one as Claude's:** per user and per GitHub organization, for agents, runs or both. It covers what the organization is linked to. So linking a Google project to an organization opens it to everyone already granted there: the link's page and command say so, with their names. *Accepted 2026-12-29, because the link protects the access:* **no link, no Google access, whoever holds a grant**, and angband-authz enforces it (18d2: such a grant isn't accepted), not only the pages. |
| 12 | **The link** | `GitHubInstallation.spec.google`, 0 or 1, next to `anthropic`. None: no federation for Gemini there. |
| 13 | **Hosts** | `aiplatform.googleapis.com` and `oauth2.googleapis.com` in the grant. `sts.googleapis.com` is angband-authz's alone, never an agent's. |

## Steps

18. **Antigravity.** Readers before writers, the personal path before the federated one.

    - **18a, a spike in kind** (no product code, findings in this plan and a learning):
      - `agy` in a pod behind the gateway, with a key from the user;
      - every host it calls, from angband-authz's deny log;
      - how it sends the key, and what it writes at its first run;
      - `-p` with no terminal;
      - what a sign-in caches (decision 6).
      - **Go/no-go** for 18b.
    - **18b, the image:** replaced by [agent-images.md](agent-images.md): one image per harness, in `angband-harnesses`. `agy` is its step 7.
    - **18c, personal** (*done 2026-12-29: [page 17](../docs/guide/17-antigravity.md)*; the switch is the harness itself, which the chart doesn't have; e2e asks the fake Gemini with curl, as CI has no image with `agy`, which was run there by hand):
      - the `gemini` provider and its `personal` choice;
      - the `GEMINI_API_KEY` personal secret;
      - angband-authz's swap for its hosts;
      - the chart's switch, off by default.
      - **e2e:** the fake upstream answers like Gemini; an agent's `agy -p` works on a placeholder with no deny, and without the switch it is refused in words.
      - Orca's side follows in `angband-harnesses` (*done 2026-12-29, #12: Orca 0.2.3 has its own backend for `agy`, so its image only names it as Orca's agent*).
    - **18d, federated:** each its own pull request, readers before writers, as steps 16 and 17 did for Anthropic. Decisions 7 to 13 below.
      - **18d1, the object, checked** (`api/v1alpha1`, `internal/authz`, the chart): `GoogleCloudProject` and its CRD;
        `GitHubInstallation.spec.google`; angband-authz exchanges a token with each object's IDs and writes
        its `Accepted` condition. Nothing uses a link yet. A script prints an object from private IDs, as for Anthropic. **Wiremap:** `sts.googleapis.com`.
        - **e2e:** with a fake STS, an object with the right IDs is `Valid`, one with an unknown provider `Refused`, with Google's answer.
        - *As built:* Google's token endpoint is a constant in angband-authz, not a setting; the chart's new `tokenHosts` lets it through the
          gateway for angband-authz alone, with no listener for agents. The check needs no catalog secret. The source `google-wif` moves to 18d2:
          angband-authz refuses a whole catalog with a source type it doesn't know, so the program comes before the catalog that uses it.
      - **18d2, tokens from the repository's organization** (`internal/authz`): the catalog's source `google-wif`; the swap at `aiplatform.googleapis.com`, and the answer to `agy`'s own token
        request (decision 8). **Wiremap:** `aiplatform.googleapis.com`.
        - **e2e:** the fake Vertex AI says which project's token it got; an unlinked organization's grant isn't accepted; an agent without the
          secret gets no answer at `oauth2.googleapis.com`.
        - *As built:* `oauth2.googleapis.com` is a provider marked `answered`: agents reach the gateway there, which has no route to Google. Any
          request but `POST /token`, or from a grant without the secret, is refused.
      - **18d3, agents and runs** (*done 2026-12-30*; `internal/agent`, `internal/api`, `internal/controller`, `angband-harnesses`): the choice `federated` of `gemini`, the
        project in the agent's environment (decision 9), refusals in words before angband-authz's; `agy`'s wrapper on this route (decision 10).
        - **e2e:** Alice, granted, starts one; Bob isn't, and is told what to ask for. By hand, the real `agy` in kind against the fakes.
        - **On OrbStack:** an agent, then a labelled Orca run, on the organization's project.
        - *As built:* `agy` takes the project from its credentials file, not from `GOOGLE_CLOUD_PROJECT`, so the wrapper writes the agent's own file. The wrapper goes
          this way when it sees a project and no key: `AGY_ADC_AUTH` stays the image's business. Two more hosts are refused in the pod at once: `agy` waited a
          minute for them at each start. A grant of the organization's access now also needs only one of the two links.
    - **18e, the admin's side** (`internal/api`, `cmd/angband`, the web UI): add a `GoogleCloudProject` and link it, as 16c and 17e; guide pages;
      `docs/installation.md`. Two pull requests:
      - **18e1, the API and the CLI:** `/google-cloud-projects`, `/organizations/{owner}/google`, `angband organizations google`; the admission
        policies. Linking names who is already granted the organization's access, and asks (decision 11). **e2e:** T165.
      - **18e2, the web UI:** the same on the *Organizations* page and one for the projects.
    - **18f, Google sign-in: dropped** (2026-12-30, [why](#why-18f-is-dropped-2026-12-30)). It was to be a `gemini=subscription` choice.

**Wiremap:** 18c adds calls to `generativelanguage.googleapis.com`, 18d1 to `sts.googleapis.com`, 18d2 to `aiplatform.googleapis.com`:
new outside nodes and edges, each in its step.

## Safety, step by step

| After | On OrbStack | What could go wrong, and what stops it |
|-------|-------------|----------------------------------------|
| 18a | Nothing | A spike in kind, with the user's key only in a kind secret |
| 18b | New images' names, `claude` as before | See [agent-images.md](agent-images.md): the current images stay usable until `angband-synth` switches |
| 18c | Nothing until the switch is on and a user stores a key | A key leaking to the agent: placeholders only, as for `CLAUDE_OAUTH`; e2e checks the agent never holds it |
| 18d1 | Nothing: no link is read | A project that doesn't trust the cluster: refused by the check, as for Anthropic |
| 18d2 | Nothing until an organization is linked | A token from another organization's project: the project comes from the grant's repository only. The answer to a token request: a placeholder, worth nothing outside the gateway |
| 18d3 | Nothing until an admin links a project; then everyone already granted there may spend it (decision 11) | An unexpected bill: the grant, the link, and the spend cap on Google's side |

## Next

OpenCode (step 19). Then, with three cases, whether `AnthropicOrganization` and `GoogleCloudProject` become one
provider-typed kind.

## Sources

[antigravity-cli issue #632](https://github.com/google-antigravity/antigravity-cli/issues/632),
[Antigravity CLI install and auth](https://antigravity.google/docs/cli/install),
[API-key auth in 1.1.13](https://mindpattern.ai/s/2026-08-16-antigravity-cli-1-1-13-added-direct-gemini-api-key-auth-and-fixed-trajectory-truncati),
[headless `-p`](https://dev.to/hippo0913/google-antigravity-agy-cli-commands-fork-headless-p-5d99),
[Vertex AI workbench guide](https://docs.cloud.google.com/vertex-ai/docs/workbench/instances/gemini-cli),
[Workload Identity Federation with Kubernetes](https://docs.cloud.google.com/iam/docs/workload-identity-federation-with-kubernetes),
[spend caps](https://docs.cloud.google.com/billing/docs/how-to/budgets-spend-caps),
[the trial credit's limits](https://docs.cloud.google.com/free/docs/free-cloud-features),
[the terms question](https://discuss.ai.google.dev/t/is-invoking-the-official-antigravity-cli-agy-print-from-a-third-party-developer-tool-an-acceptable-use/175462),
[Antigravity's terms](https://antigravity.google/terms),
[its FAQ](https://antigravity.google/docs/faq).
