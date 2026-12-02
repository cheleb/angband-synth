#!/usr/bin/env bash
# Checks the Istio prerequisite (deploy/istio/README.md) against the current kubectl context. Changes nothing.
# Usage: scripts/check-istio.sh [--egress-namespace NS] [--mesh-config FILE] [...]   (--help for all flags)
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/angband-check-istio "$@"
