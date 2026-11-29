#!/usr/bin/env bash
# Loads the spike certificates into the cluster:
#  - angband-spike-egress/angband-mitm : TLS Secret (key + chain) used by the egress Gateway
#  - angband-spike/angband-ca          : ConfigMap with the CA *certificate* only (trusted by agent pods)
# The CA private key never leaves the laptop.
set -euo pipefail
CA="$(cd "$(dirname "$0")/../ca" && pwd)"

kubectl create secret tls angband-mitm -n angband-spike-egress \
  --cert="$CA/angband-mitm-chain.crt" --key="$CA/angband-mitm.key" \
  --dry-run=client -o yaml | kubectl apply -f -

kubectl create configmap angband-ca -n angband-spike \
  --from-file=ca.crt="$CA/angband-ca.crt" \
  --dry-run=client -o yaml | kubectl apply -f -
