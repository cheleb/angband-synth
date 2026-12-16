# Installation guides

How to install Angband on a Kubernetes cluster you already have. One directory per tool; what gets installed is the same.

| Guide | State |
|-------|-------|
| [`helm/`](helm/README.md): Helm charts, then ArgoCD or `helm` to run Angband | written, and run on an empty cluster |
| Kustomize | not written. Angband is a Helm chart with many computed objects; Kustomize can patch what it renders |
| Besom | not written. It would make what's under Kubernetes: the cluster, its network, DNS, a database |

What was done on our own machines, step by step, is in [`docs/installation.md`](../docs/installation.md). How Angband works is in
[the guide](../docs/guide/README.md).
