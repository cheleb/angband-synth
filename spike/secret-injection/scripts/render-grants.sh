#!/usr/bin/env bash
# Prints manifests/43-grants.yaml with the __WIF_*__ values filled in from wif.env (if present).
# Usage: scripts/render-grants.sh | kubectl apply -f -
# wif.env (written by scripts/wif-setup.sh, ignored by git):
#   WIF_ORG_ID=<organization uuid>  WIF_RULE_ID=fdrl_...  WIF_WORKSPACE_ID=wrkspc_...  [WIF_ISSUER_ID=fdis_...]
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
WIF_ORG_ID=__WIF_ORG_ID__; WIF_RULE_ID=__WIF_RULE_ID__; WIF_WORKSPACE_ID=__WIF_WORKSPACE_ID__
[[ -f "$DIR/wif.env" ]] && source "$DIR/wif.env"
# Overrides for tests (T36 uses a wrong organization ID: well-formed, so Anthropic must evaluate and refuse it).
WIF_RULE_ID=${OVERRIDE_WIF_RULE_ID:-$WIF_RULE_ID}
WIF_ORG_ID=${OVERRIDE_WIF_ORG_ID:-$WIF_ORG_ID}
sed -e "s/__WIF_ORG_ID__/$WIF_ORG_ID/" -e "s/__WIF_RULE_ID__/$WIF_RULE_ID/" -e "s/__WIF_WORKSPACE_ID__/$WIF_WORKSPACE_ID/" \
  "$DIR/manifests/43-grants.yaml"
