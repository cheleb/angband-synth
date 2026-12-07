#!/usr/bin/env bash
# Checks everything Angband needs from the cluster but doesn't install: Istio, cert-manager, trust-manager, the CA.
# Changes nothing. Example (OrbStack): scripts/check-prereqs.sh --egress-namespace angband-egress --agents-namespaces angband-agents
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/angband-check-prereqs "$@"
