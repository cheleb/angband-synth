#!/usr/bin/env bash
# Prints manifests/43-grants.yaml with the __WIF_*__ values filled in from wif.env and the __GH_APP_*__ values
# from github-app.env (each if present).
# Usage: scripts/render-grants.sh | kubectl apply -f -
# wif.env (written by scripts/wif-setup.sh, ignored by git):
#   WIF_ORG_ID=<organization uuid>  WIF_RULE_ID=fdrl_...  WIF_WORKSPACE_ID=wrkspc_...  [WIF_ISSUER_ID=fdis_...]
# github-app.env (written by you, ignored by git):  GH_APP_CLIENT_ID=Iv23...  GH_APP_INSTALLATION_ID=12345678
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
WIF_ORG_ID=__WIF_ORG_ID__; WIF_RULE_ID=__WIF_RULE_ID__; WIF_WORKSPACE_ID=__WIF_WORKSPACE_ID__
GH_APP_CLIENT_ID=__GH_APP_CLIENT_ID__; GH_APP_INSTALLATION_ID=__GH_APP_INSTALLATION_ID__
[[ -f "$DIR/wif.env" ]] && source "$DIR/wif.env"
[[ -f "$DIR/github-app.env" ]] && source "$DIR/github-app.env"
# Overrides for tests (T36 uses a wrong organization ID: well-formed, so Anthropic must evaluate and refuse it).
WIF_RULE_ID=${OVERRIDE_WIF_RULE_ID:-$WIF_RULE_ID}
WIF_ORG_ID=${OVERRIDE_WIF_ORG_ID:-$WIF_ORG_ID}
GH_APP_INSTALLATION_ID=${OVERRIDE_GH_APP_INSTALLATION_ID:-$GH_APP_INSTALLATION_ID}   # T47: an installation the App doesn't have
sed -e "s/__GH_APP_CLIENT_ID__/$GH_APP_CLIENT_ID/" -e "s/__GH_APP_INSTALLATION_ID__/$GH_APP_INSTALLATION_ID/" \
  -e "s/__WIF_ORG_ID__/$WIF_ORG_ID/" -e "s/__WIF_RULE_ID__/$WIF_RULE_ID/" -e "s/__WIF_WORKSPACE_ID__/$WIF_WORKSPACE_ID/" \
  "$DIR/manifests/43-grants.yaml"
