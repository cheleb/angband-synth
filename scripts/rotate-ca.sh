#!/usr/bin/env bash
# The CA that agents trust: angband-rotate-ca init|status (deploy/cert-manager/README.md).
# For cron, build the binary instead (the README's crontab instructions).
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/angband-rotate-ca "$@"
