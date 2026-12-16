# Installation guides

How to install Angband on a Kubernetes cluster you already have. One directory per tool; what gets installed is the same.

| Guide | State |
|-------|-------|
| [`helm/`](helm/README.md): Helm charts, then ArgoCD or `helm` to run Angband | written, and run on an empty cluster |
| Kustomize | not written. Angband is a Helm chart with many computed objects; Kustomize can patch what it renders |
| [`besom/scaleway`](besom/scaleway/README.md): a test cluster at Scaleway, for the Helm guide to run on | written, not run yet. It makes what's under Kubernetes, not Angband |

What was done on our own machines, step by step, is in [`docs/installation.md`](../docs/installation.md). How Angband works is in
[the guide](../docs/guide/README.md).
