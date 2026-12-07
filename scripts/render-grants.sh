#!/usr/bin/env bash
# Prints the secret catalog (deploy/catalog/grants.yaml) for one environment, to apply by hand:
#   scripts/render-grants.sh orbstack | kubectl apply -f -
# The egress namespace comes from deploy/values/<env>.yaml (default: the chart's). The private IDs come from two files
# in ~/.config/angband-catalog/<current kube context>/ (mode 600, never in git):
#   wif.env:        WIF_ORG_ID=<organization uuid>  WIF_RULE_ID=fdrl_...  WIF_WORKSPACE_ID=wrkspc_...
#   github-app.env: GH_APP_CLIENT_ID=Iv23...  GH_APP_INSTALLATION_ID=12345678  [GH_APP_SIGNER=transit:github-app-<env>]
# GH_APP_SIGNER: the App key is in the store's Transit engine, not a file.
set -euo pipefail
cd "$(dirname "$0")/.."
ENV=${1:?usage: $0 <env>}
VALUES=deploy/values/$ENV.yaml
[[ -f $VALUES ]] || { echo "no $VALUES" >&2; exit 1; }
EGRESS=$(sed -n '/^namespaces:/,/^[^ ]/s/^  egress: *\([a-z0-9-]*\).*/\1/p' "$VALUES")
EGRESS=${EGRESS:-$(sed -n '/^namespaces:/,/^[^ ]/s/^  egress: *\([a-z0-9-]*\).*/\1/p' deploy/charts/angband/values.yaml)}
CONF=${ANGBAND_CATALOG_DIR:-$HOME/.config/angband-catalog/$(kubectl config current-context)}
WIF_ORG_ID=__WIF_ORG_ID__; WIF_RULE_ID=__WIF_RULE_ID__; WIF_WORKSPACE_ID=__WIF_WORKSPACE_ID__
GH_APP_CLIENT_ID=__GH_APP_CLIENT_ID__; GH_APP_INSTALLATION_ID=__GH_APP_INSTALLATION_ID__; GH_APP_SIGNER=
[[ -f $CONF/wif.env ]] && source "$CONF/wif.env"
[[ -f $CONF/github-app.env ]] && source "$CONF/github-app.env"
[[ -f $CONF/wif.env || -f $CONF/github-app.env ]] || echo "no private IDs in $CONF: federation and the App stay unavailable" >&2
signer=()
case $GH_APP_SIGNER in
  "") ;;
  transit:*) k=${GH_APP_SIGNER#transit:}; [[ $k =~ ^[a-z0-9-]+$ ]] || { echo "GH_APP_SIGNER: bad key name" >&2; exit 1; }
             signer=(-e "s/privateKey: GITHUB_APP_PRIVATE_KEY/signer: {transit: {key: $k}}/") ;;
  *) echo "GH_APP_SIGNER: transit:<key> or empty" >&2; exit 1 ;;
esac
sed "${signer[@]+"${signer[@]}"}" -e "s/__EGRESS_NS__/$EGRESS/" \
  -e "s/__GH_APP_CLIENT_ID__/$GH_APP_CLIENT_ID/" -e "s/__GH_APP_INSTALLATION_ID__/$GH_APP_INSTALLATION_ID/" \
  -e "s/__WIF_ORG_ID__/$WIF_ORG_ID/" -e "s/__WIF_RULE_ID__/$WIF_RULE_ID/" -e "s/__WIF_WORKSPACE_ID__/$WIF_WORKSPACE_ID/" \
  deploy/catalog/grants.yaml
