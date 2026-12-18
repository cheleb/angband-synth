# Installation guides

How to install Angband on a Kubernetes cluster you already have. One directory per tool; what gets installed is the same.

| Guide | State |
|-------|-------|
| [`helm/`](helm/README.md): Helm charts, then ArgoCD or `helm` to run Angband | written, and run on an empty cluster |
| Kustomize | not written. Angband is a Helm chart with many computed objects; Kustomize can patch what it renders |
| [`besom/scaleway`](besom/scaleway/README.md): a test cluster at Scaleway, for the Helm guide to run on | written, not run: postponed. It makes what's under Kubernetes, not Angband |

## On which cluster

Any cluster that meets [the guide's list](helm/README.md#what-you-need), **managed ones included**: the provider runs Kubernetes, you install Angband on it.
The guide is the same everywhere; only a few values change. A provider is *supported* once the guide has run there.

| Provider | State |
|----------|-------|
| Scaleway Kapsule | not tested, postponed: [the plan](../plans/phase-7e-scaleway-test.md) |
| Clever Cloud (CKE), AWS (EKS), Google (GKE) | not tested. [What we know to check](../plans/phase-7-next.md#the-four-vendors) |

**On AWS, switch NetworkPolicy on first.** Without it, agents can go around the gateway, and page 1's check fails.

What was done on our own machines, step by step, is in [`docs/installation.md`](../docs/installation.md). How Angband works is in
[the guide](../docs/guide/README.md).
