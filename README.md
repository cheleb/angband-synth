# Angband Synth

An AI software factory that runs as a set of Kubernetes services.

## General architecture

Kubernetes is the platform, and Istio is the service mesh. The factory control plane is a set of services that run in the cluster. They create short-lived workloads (Kubernetes `Job`s) to run either simple tasks or complex workflows like Orca.

Orca is the deterministic workflow engine. It runs Scala 3 scripts that orchestrate AI coding agents.

Pod running tasks or workflows run are hardened images with the agent harnesses, they are disposable. They are created on demand, and Orcas ones checkpoint their progress in git. If a run is restarted, it resumes from the last checkpoint.

Pod security is enforced with `restricted` policies, and egress is controlled by Istio. Secrets are injected at the egress gateway, so the agents never see real values.

Secret injection is the hardest part of the swap from Sandcat to Istio. It needs its own design spike.

## Open questions

1. Runtime per run: one `Job` per Orca run, or a long-lived worker pool?
2. Istio data plane: sidecar or ambient?
3. Secret injection → **validated by the spike (45/45, 2026-11-29)**: Sandcat's placeholder model built natively in Istio (gateway decrypts HTTPS using an internal CA + `ext_authz` header substitution, stable features only). Spike: [specs/secret-injection.md](specs/secret-injection.md)
4. Where flows live: a git repo of `.sc` flows, synced by ArgoCD as ConfigMaps or baked into images?
5. Forge integration (GitHub/GitLab) and how runs are triggered (API, issue label, webhook).

## What we learned

Every lesson from the spikes so far (Istio, Kubernetes/OrbStack, clients and harnesses, secret handling, workload identity federation, testing method) is logged in [docs/learnings.md](docs/learnings.md). It is the raw material for the final guide.
