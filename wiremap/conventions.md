# Wiremap conventions

- The topology is deploy/charts/angband with deploy/values/orbstack.yaml, and deploy/crds.
- Agents created by the CLI (internal/agent) are one service, angband-agent.
- The egress gateway is a service (it calls angband-authz through ext_authz), not a via.
- angband-authz's token minting is product behaviour, not platform plumbing.
- The Kubernetes API server is not a node.
- Runs (Jobs built by internal/agent, started by angband-controller) are one job, angband-run; long-lived agents stay angband-agent.
- Each user's namespace (angband-u-<id>, from the topology's users) is a group holding angband-agent and angband-run: both start in whatever namespace the caller's context names.
