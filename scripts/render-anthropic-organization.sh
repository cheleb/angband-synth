#!/usr/bin/env bash
# Prints an AnthropicOrganization (plans/anthropic-organizations.md, step 16a), to apply by hand:
#   scripts/render-anthropic-organization.sh <name> | kubectl apply -f -
#   scripts/render-anthropic-organization.sh --catalog <name> | kubectl apply -f -
# <name>: Angband's name for it, a DNS label, which GitHubInstallations name (spec.anthropic). Its IDs come from a file
# in ~/.config/angband-catalog/<current kube context>/ (mode 600, never in git):
#   wif_<name>.env: WIF_ORG_ID=<organization uuid>  WIF_RULE_ID=fdrl_...  [WIF_WORKSPACE_ID=wrkspc_...]
#                   [WIF_SERVICE_ACCOUNT_ID=svac_...]
# --catalog: the catalog's own (wif.env, as scripts/render-grants.sh reads it), for another organization to share it.
set -euo pipefail
usage="usage: $0 [--catalog] <name>"
catalog=
if [[ ${1:-} == --catalog ]]; then catalog=1; shift; fi
NAME=${1:?$usage}
[[ ${#NAME} -le 63 && $NAME =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || { echo "$NAME: not a DNS label ([a-z0-9-], 63 at most)" >&2; exit 1; }
CONF=${ANGBAND_CATALOG_DIR:-$HOME/.config/angband-catalog/$(kubectl config current-context)}
file=$CONF/wif_$NAME.env
[[ -n $catalog ]] && file=$CONF/wif.env
[[ -f $file ]] || { echo "no $file: WIF_ORG_ID and WIF_RULE_ID of the organization" >&2; exit 1; }
WIF_ORG_ID=; WIF_RULE_ID=; WIF_WORKSPACE_ID=; WIF_SERVICE_ACCOUNT_ID=
# shellcheck source=/dev/null
source "$file"
[[ $WIF_ORG_ID =~ ^[A-Za-z0-9-]+$ ]] || { echo "$file: WIF_ORG_ID missing or malformed" >&2; exit 1; }
[[ $WIF_RULE_ID =~ ^fdrl_[A-Za-z0-9]{8,}$ ]] || { echo "$file: WIF_RULE_ID missing, or not a fdrl_ ID" >&2; exit 1; }
[[ -z $WIF_WORKSPACE_ID || $WIF_WORKSPACE_ID =~ ^wrkspc_[A-Za-z0-9]{8,}$ ]] || { echo "$file: WIF_WORKSPACE_ID is not a wrkspc_ ID" >&2; exit 1; }
[[ -z $WIF_SERVICE_ACCOUNT_ID || $WIF_SERVICE_ACCOUNT_ID =~ ^svac_[A-Za-z0-9]{8,}$ ]] || { echo "$file: WIF_SERVICE_ACCOUNT_ID is not a svac_ ID" >&2; exit 1; }
cat <<EOF
apiVersion: angband.io/v1alpha1
kind: AnthropicOrganization
metadata:
  name: $NAME
spec:
  organizationId: $WIF_ORG_ID
  federationRuleId: $WIF_RULE_ID
EOF
[[ -n $WIF_WORKSPACE_ID ]] && echo "  workspaceId: $WIF_WORKSPACE_ID"
[[ -n $WIF_SERVICE_ACCOUNT_ID ]] && echo "  serviceAccountId: $WIF_SERVICE_ACCOUNT_ID"
exit 0
