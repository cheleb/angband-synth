# Angband Synth

An AI software factory that runs as a set of Kubernetes services.

## General architecture

Kubernetes is the platform, and Istio is the service mesh. The factory control plane is a set of services that run in the cluster. They create short-lived workloads (Kubernetes `Job`s) to run either simple tasks or complex workflows like Orca.

Orca is the deterministic workflow engine. It runs Scala 3 scripts that orchestrate AI coding agents.

Pod running tasks or workflows run are hardened images with the agent harnesses, they are disposable. They are created on demand, and Orcas ones checkpoint their progress in git. If a run is restarted, it resumes from the last checkpoint.

Pod security is enforced with `restricted` policies, and egress is controlled by Istio. Secrets are injected at the egress gateway, so the agents never see real values.

Secret injection is the hardest part of the swap from Sandcat to Istio. It needs its own design spike.

## Open questions

1. Runtime per run: one `Job` per Orca run, or a long-lived worker pool? *Partly decided (2026-11-30): a long-lived agent per repo (StatefulSet + workspace), driven by a CLI. Short-lived Jobs for autonomous tasks would use the same `AgentGrant`.*
2. Istio data plane: sidecar or ambient? *For agents: neither. They stay outside the mesh, identified by pod IP at the egress gateway. Still open for the factory's own services.*
3. Secret injection → **answered by the spike (closed 2026-12-01, 109/109)**: Sandcat's placeholder model built natively in Istio. The egress gateway decrypts HTTPS using an internal CA, `ext_authz` swaps placeholders in headers per agent (`AgentGrant`), credentials are static or minted on demand (Anthropic federation, GitHub App), and the gateway is the only exit to the internet. Stable features only. Report: [spike/secret-injection/REPORT.md](spike/secret-injection/REPORT.md). Spec: [specs/secret-injection.md](specs/secret-injection.md)
4. Where flows live: a git repo of `.sc` flows, synced by ArgoCD as ConfigMaps or baked into images?
5. Forge integration (GitHub/GitLab) and how runs are triggered (API, issue label, webhook).

## Plan

The next step, turning the spike into the real platform: [PLAN.md](PLAN.md).

## Installing it

On a Kubernetes cluster of your own: [install-guides/](install-guides/README.md). Read its [production page](install-guides/helm/production.md) first: it says what isn't ready.

## Tests

`make test` runs the unit and CRD tests. The end-to-end tests (`test/e2e`, in Go) run in two stages: `make e2e-cluster && make e2e` on a kind cluster with the providers faked, as CI does on every pull request, and `make e2e-real` against the real GitHub and Anthropic on OrbStack. How, and the rules the helpers enforce: [docs/guide/08-testing.md](docs/guide/08-testing.md).

## What we learned

- **The guide**, one page per topic: [docs/guide/](docs/guide/README.md). It covers the architecture, the Istio egress gateway, angband-authz, credential sources, grants, agents and harnesses, network lockdown, testing method, and operations and production.
- **The cheatsheet**, the everyday commands by topic (ArgoCD, tests, secrets, CA, agents, Istio, observability): [docs/cheatsheet.md](docs/cheatsheet.md).
- **A GitHub organization, then its repositories:** [docs/onboard-organization.md](docs/onboard-organization.md) (its GitHub App, step by step), then [docs/onboard-new-repo.md](docs/onboard-new-repo.md).
- **The raw log** of every lesson, with evidence: [docs/learnings.md](docs/learnings.md).

## License

Apache License 2.0: see [LICENSE](LICENSE).
