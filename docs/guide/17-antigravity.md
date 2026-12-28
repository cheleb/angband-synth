# 17. Antigravity, on your own Gemini key

An agent or a run can use Google's Antigravity CLI, `agy`, instead of `claude`. It works with **your own Gemini API key**, which the
agent never holds: like a Claude subscription ([page 12](12-claude-subscription.md)), it sits in the secret store, and angband-authz puts it in on
the way out. Plan: [`plans/antigravity-harness.md`](../../plans/antigravity-harness.md).

```
you:    angband secrets set GEMINI_API_KEY ──▶ OpenBao (angband/E/users/<your id>/GEMINI_API_KEY)
agent:  agy  (GEMINI_API_KEY=ANGBAND_PH_GEMINI_API_KEY)
          └─ X-Goog-Api-Key: ANGBAND_PH_GEMINI_API_KEY ──▶ gateway ──▶ angband-authz swaps in the real key ──▶ generativelanguage.googleapis.com
```

**The profile decides.** A profile on the harness `antigravity` gives a Gemini credential and no Claude one, and `claude`'s profiles are the
reverse ([page 6](06-agents.md)). Someone who only uses `claude` needs no Gemini key.

## Turning it on

It's off in the chart. **Read Google's terms first:** whether another program may start `agy`, as a triggered run does, is an
[open question on Google's forum](https://discuss.ai.google.dev/t/is-invoking-the-official-antigravity-cli-agy-print-from-a-third-party-developer-tool-an-acceptable-use/175462).
`controller.allowPersonal` doesn't cover it: that switch is about Claude subscriptions.

In the environment's values:

```yaml
providers:
- {host: generativelanguage.googleapis.com}
secretStore:
  personalKeys: [CLAUDE_OAUTH, GEMINI_API_KEY]
agents:
  credentials:
    gemini:
      default: personal
      choices:
        personal: {secret: GEMINI_API_KEY, env: {GEMINI_API_KEY: ANGBAND_PH_GEMINI_API_KEY}, hosts: [generativelanguage.googleapis.com]}
  harnesses:
    antigravity: {image: "angband-agent-antigravity:dev", credentials: [gemini]}
```

In the catalog (`catalog.secrets`, or `deploy/catalog/grants.yaml` where it's applied by hand):

```yaml
GEMINI_API_KEY: {placeholder: ANGBAND_PH_GEMINI_API_KEY, hosts: [generativelanguage.googleapis.com], surfaces: [x-goog-api-key], source: {type: file}, scope: user}
```

**The image** is built where it's used, from [angband-harnesses](https://github.com/cheleb/angband-harnesses): `make images`. Then an admin declares a
profile on the harness `antigravity`, on the web UI (*Admin*, *Profiles*) or in `agents.profiles`.

## Using it

```sh
angband secrets set GEMINI_API_KEY       # paste it: it isn't shown. A key: https://aistudio.google.com/apikey
angband up <owner/repo> --profile antigravity
angband exec <agent> -- agy              # or: agy -p "<the task>"
```

- **The first interactive start** shows Google's terms, and asks whether Google may use your interactions (unticked). The answer is
  yours, once per agent. `agy -p` doesn't ask.
- **The model** is *Gemini 3.6 Flash (Low)* in a new agent. A free key gets no answer at all from `agy`'s own default, Gemini 4 Neon
  (429, `limit: 0`). With a key from a project with billing, choose another: `/model`, or `--model`; `agy models` lists them.
- **Without a key,** `up` is refused and says what to store. A wrong key shows in `agy` as Google's own answer: *API key not valid*.
- **`agy -p` asks for nothing,** so a tool it isn't allowed to use is refused. In an agent, `--dangerously-skip-permissions`
  lets it work alone: what holds it is Angband's grant and network, not `agy`.

## What isn't there yet

- **An organization's access** (Vertex AI, step 18d) and a Google account's sign-in (18f).
- **Orca on `agy`:** the image `angband-agent-antigravity-orca` exists, but Orca's flows still run `claude`.
