# A profile names its harness

**Status: done (2026-12-28)**, live on OrbStack ([installation.md](../docs/installation.md), part AH). Step 6 of [agent-images.md](agent-images.md).

**Goal:** an agent or a run gets the credentials of its harness, and no others. Today everyone gets one credential from every provider. With only Anthropic that works, but adding Gemini would give each `claude` agent a Gemini key, and could refuse users who have none.

**Decisions**
- A profile gains `harness`, optional. None means `claude`, so existing profiles, agents and repositories don't change.
- The harnesses are the cluster's, in the chart: `agents.harnesses.claude.credentials: [anthropic]`. The code reads this list, with no provider written into it, as today.
- A harness may also name its image. A profile's own image comes first, then its harness's. `agents.image` stays `claude`'s, and another harness with no image anywhere is refused in words, never started on `claude`'s.
- Asking for a credential of another harness (`--credential gemini=…` with a `claude` profile) is refused, and the message says which ones fit. A saved preference for another harness is simply not used.
- A profile still can't name a credential's secret itself: that rule stays, for every provider.
- An unknown harness is refused when the profile is saved, by the API and by the admission policy, so for `kubectl` too.
- Running agents keep their grant and image. A profile's new harness applies from the next `up`.

**Steps, each its own pull request**
1. **Plan:** this file as `plans/profile-harness.md`, linked from `plans/agent-images.md`.
2. **6a, readers:** the `harness` field in the CRD, and one function that gives a profile's credentials. The CLI, API and controller all use it, for the choice, the organization's access check and the subscription check. They accept the new configuration format (6), but the chart still writes 5: nothing changes on OrbStack.
3. **Digests:** the usual pull request deploys 6a's images. The user also updates their `angband` CLI, as an older one refuses format 6. *Done 2026-12-28 (#388, #389).*
4. **6b, the chart:** it writes `harnesses` and format 6, with the admission rule. End-to-end tests with a made-up second harness and provider (T161). *Done 2026-12-28 (#390).*
5. **6c, the API and web UI:** `harness` in a profile's declaration and in the lists; a choice on the *Profiles* form; the start form shows only the profile's credentials. Guide pages 6, 10 and 16, and the OrbStack record. *Done 2026-12-28 (#392).*

**Checks**
- In kind, with a second harness `other` and its provider: a `claude` agent has no secret, variable or host of `other`, and the reverse. The same for a labelled run.
- A user with no key for `other` still starts a `claude` agent.
- Before and after 6b, the grant and pod of a `claude` agent are identical.
- On OrbStack: `orca` unchanged, an agent and a labelled run work.

**Risks**
- **Order matters:** ArgoCD applies the chart at the merge, but the images only with their digests. If 6b came first, the API and controller would refuse the format. So 6b waits for step 3.
- **Rolling back:** 6b alone can be reverted, as 6a reads both formats.
- **A profile can name the wrong image for its harness.** `angband check` doesn't see it: that would need a contract version 2. Not now: the harness doesn't start or has no key, and nothing leaks.
- The web UI's saved profiles are JSON, so no database migration is expected.

**Not in this step:** the `gemini` provider and `agy` (step 7), and a harness that can use one of several providers, such as OpenCode (step 19).

**Confirmed:** the web UI's admin page *Harness*, which lists the Anthropic organizations, becomes *Anthropic* in 6c, so that the word has one meaning.
