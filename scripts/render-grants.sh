#!/usr/bin/env bash
# Prints the secret catalog (deploy/catalog/grants.yaml) for one environment, to apply by hand:
#   scripts/render-grants.sh orbstack | kubectl apply -f -
# The egress namespace comes from deploy/values/<env>.yaml (default: the chart's).
#
# Since step 17 (plans/catalog-free-organizations.md) the catalog holds no private ID: its github-app secrets have no
# installation of their own (each organization is a GitHubInstallation: scripts/render-installation.sh), and its
# anthropic-wif secret no Anthropic organization of its own (each is an AnthropicOrganization, linked:
# scripts/render-anthropic-organization.sh).
#
# --with-ids: the catalog as before step 17, for the rollback. The private IDs come from two files in
# ~/.config/angband-catalog/<current kube context>/ (mode 600, never in git):
#   wif.env:        WIF_ORG_ID=<organization uuid>  WIF_RULE_ID=fdrl_...  WIF_WORKSPACE_ID=wrkspc_...
#   github-app.env: GH_APP_CLIENT_ID=Iv23...  GH_APP_INSTALLATION_ID=12345678  [GH_APP_SIGNER=transit:github-app-<env>]
#                   [GH_APP_OWNER=<organization>]
# GH_APP_SIGNER: the App key is in the store's Transit engine, not a file.
# GH_APP_OWNER: the installation's account, as GitHub spells it (the github-app secrets' owner): needed before a second
# organization (docs/onboard-organization.md#another-organization); with it, Angband writes full names (owner/repo).
set -euo pipefail
cd "$(dirname "$0")/.."
usage="usage: $0 [--with-ids] <env>"
ids=
if [[ ${1:-} == --with-ids ]]; then ids=1; shift; fi
ENV=${1:?$usage}
VALUES=deploy/values/$ENV.yaml
[[ -f $VALUES ]] || { echo "no $VALUES" >&2; exit 1; }
EGRESS=$(sed -n '/^namespaces:/,/^[^ ]/s/^  egress: *\([a-z0-9-]*\).*/\1/p' "$VALUES")
EGRESS=${EGRESS:-$(sed -n '/^namespaces:/,/^[^ ]/s/^  egress: *\([a-z0-9-]*\).*/\1/p' deploy/charts/angband/values.yaml)}
if [[ -z $ids ]]; then
  # No installation, no Anthropic organization of its own: the lines that would hold them go.
  sed -e "s/__EGRESS_NS__/$EGRESS/" \
    -e '/__GH_APP_CLIENT_ID__/d' -e '/__GH_APP_INSTALLATION_ID__/d' -e '/^ *privateKey: GITHUB_APP_PRIVATE_KEY/d' \
    -e '/__WIF_ORG_ID__/d' -e '/__WIF_RULE_ID__/d' -e '/__WIF_WORKSPACE_ID__/d' \
    deploy/catalog/grants.yaml
  exit 0
fi
CONF=${ANGBAND_CATALOG_DIR:-$HOME/.config/angband-catalog/$(kubectl config current-context)}
WIF_ORG_ID=__WIF_ORG_ID__; WIF_RULE_ID=__WIF_RULE_ID__; WIF_WORKSPACE_ID=__WIF_WORKSPACE_ID__
GH_APP_CLIENT_ID=__GH_APP_CLIENT_ID__; GH_APP_INSTALLATION_ID=__GH_APP_INSTALLATION_ID__; GH_APP_SIGNER=; GH_APP_OWNER=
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
owner=()
if [[ -n $GH_APP_OWNER ]]; then
  [[ ${#GH_APP_OWNER} -le 39 && $GH_APP_OWNER =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$ ]] || { echo "GH_APP_OWNER: not a GitHub login" >&2; exit 1; }
  owner=(-e "s/^\( *\)type: github-app\$/&\n\1owner: $GH_APP_OWNER/")
fi
sed "${signer[@]+"${signer[@]}"}" "${owner[@]+"${owner[@]}"}" -e "s/__EGRESS_NS__/$EGRESS/" \
  -e "s/__GH_APP_CLIENT_ID__/$GH_APP_CLIENT_ID/" -e "s/__GH_APP_INSTALLATION_ID__/$GH_APP_INSTALLATION_ID/" \
  -e "s/__WIF_ORG_ID__/$WIF_ORG_ID/" -e "s/__WIF_RULE_ID__/$WIF_RULE_ID/" -e "s/__WIF_WORKSPACE_ID__/$WIF_WORKSPACE_ID/" \
  deploy/catalog/grants.yaml
