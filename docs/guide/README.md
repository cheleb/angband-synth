# Guide: secret injection for AI agents with Istio

How to let AI coding agents use GitHub and LLM APIs **without ever holding a real credential**, using only standard, stable Istio and Kubernetes features. Everything here was built and tested in the secret-injection spike (`spike/secret-injection/`, 2026-11-28 → 2026-12-01). Its final report is [`spike/secret-injection/REPORT.md`](../../spike/secret-injection/REPORT.md).

This guide is organized by topic. The chronological log it was built from is [`docs/learnings.md`](../learnings.md). Test IDs (`T5`, `T63` …) refer to [`spike/secret-injection/PLAN.md`](../../spike/secret-injection/PLAN.md), where each one has its evidence.

## Pages

| # | Page | Read it for |
|---|------|-------------|
| 1 | [Architecture](01-architecture.md) | The goal, the threat model, the design and why it beat the alternatives |
| 2 | [The Istio egress gateway](02-istio-egress-gateway.md) | Installing it, decrypting and re-encrypting, the pass-through listener, ext_authz |
| 3 | [angband-authz](03-angband-authz.md) | The ext_authz service: caller identity, placeholders, leak detection, failure behaviour |
| 4 | [Credential sources](04-credential-sources.md) | Static secrets, Anthropic workload identity federation, GitHub App tokens |
| 5 | [Grants: the AgentGrant CRD](05-grants.md) | Who gets which credential, validation, status, lifecycle, per-agent scope |
| 6 | [Agents and harnesses](06-agents.md) | Agent pods, CA trust per client, git/gh/claude, long-lived agents per repo |
| 7 | [Network lockdown](07-network-lockdown.md) | NetworkPolicy for both namespaces, hostnames vs IPs, one exit to the internet |
| 8 | [Testing method](08-testing.md) | How to test a security control so a pass means something |
| 9 | [Operations and production](09-operations.md) | Setup order, rotation, troubleshooting, limitations, what changes for production |
| 10 | [Agent images](10-agent-images.md) | The agent image contract, `angband check`, choosing images per cluster, our image |
| 11 | [The artifact cache](11-artifact-cache.md) | angband-cache: Maven Central downloaded once for the cluster, browsing and wiping it |
| 12 | [Claude on a subscription](12-claude-subscription.md) | A person's Claude subscription instead of federation, still behind a placeholder |
| 13 | [Triggers: issues that start runs](13-triggers.md) | angband-controller: a labelled issue starts a run, who may, what comes back, its rights |
| 14 | [Users](14-users.md) | A namespace per user, their own credentials and secrets, their own decisions, runs as the labeller |
| 15 | [The API](15-api.md) | angband-api: GitHub login, its own tokens, every call made in Kubernetes as the user |
| 16 | [The web UI](16-web.md) | angband-web: signing in and asking to join in a browser, and why it holds no right of its own |
| 17 | [Antigravity](17-antigravity.md) | `agy` instead of `claude`, on each person's own Gemini key |

**Reading order:** 1 first. Then 2, 3 and 7 for the platform, and 4, 5, 6 and 10 for credentials and agents, 11 for builds, 12 to run `claude` on a subscription, 13 for unattended runs, 14 for several people on one cluster, 15 for clients without a kubeconfig, 16 for a browser, and 17 for `agy`. Read 8 before writing any test.

## Tested with

| Component | Version |
|-----------|---------|
| Kubernetes | OrbStack, 1.36.5, single node, arm64 |
| Istio | 1.32.0, installed with `istioctl` |
| Claude Code | 2.1.332 |
| GitHub | a dedicated account, a fine-grained PAT, and a GitHub App |
| Anthropic API | a Team organization (needed for federation) |

## Glossary

| Term | Meaning |
|------|---------|
| **Agent** | A pod running an AI harness (`claude`, `git`, `gh` …). It holds placeholders only. |
| **Placeholder** | A string like `ANGBAND_PH_GITHUB_TOKEN` that stands for a secret. The agent uses it exactly like the real value. |
| **Egress gateway** | The Istio Envoy proxy that all agent traffic goes through. It decrypts, asks angband-authz, and re-encrypts. |
| **angband-authz** | The ext_authz gRPC service that identifies the caller, checks its grant and swaps placeholders for real values. |
| **Catalog** | The list of secrets (placeholder, allowed hosts and headers, where the value comes from). It lives in the egress namespace. |
| **AgentGrant** | A Kubernetes object, one per agent: which catalog secrets and which hosts that agent may use. |
| **Source** | Where a secret's value comes from: `file` (a Kubernetes Secret), `anthropic-wif` (federation), or `github-app` (installation tokens). |
| **Leak** | A placeholder sent where its secret isn't allowed (wrong host, wrong header, not granted). It gets a 403 and is logged as a leak. |
