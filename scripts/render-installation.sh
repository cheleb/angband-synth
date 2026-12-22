#!/usr/bin/env bash
# Prints an organization's GitHubInstallation (plans/several-organizations.md, step 14d), to apply by hand:
#   scripts/render-installation.sh [--anthropic <name>] orbstack <Owner> | kubectl apply -f -
#   scripts/render-installation.sh --first [--anthropic <name>] orbstack <Owner> | kubectl apply -f -
# <Owner>: the organization's login, as GitHub spells it. Its App's IDs come from a file in
# ~/.config/angband-catalog/<current kube context>/ (mode 600, never in git), the owner lower-cased:
#   github-app_<owner>.env: GH_APP_CLIENT_ID=Iv23...  GH_APP_INSTALLATION_ID=12345678
# The key that signs is github-app-<env>_<owner> in the store's Transit engine:
#   scripts/store.sh import-app-key --env <env> --owner <Owner> <the App's .pem>
#
# --first: the first organization, once the catalog's own installation (plans/catalog-free-organizations.md, step 17):
# its IDs from github-app.env, as scripts/render-grants.sh --with-ids read them, and the catalog's Transit key
# (GH_APP_SIGNER=transit:<key>, decision 6). Same App, same installation: nothing changes on GitHub.
# --anthropic <name>: linked to that AnthropicOrganization (spec.anthropic), as an operator may.
set -euo pipefail
cd "$(dirname "$0")/.."
usage="usage: $0 [--first] [--anthropic <name>] <env> <owner>"
first=; anthropic=
while [[ ${1:-} == --* ]]; do
  case $1 in
    --first) first=1; shift ;;
    --anthropic) anthropic=${2:?$usage}; shift 2 ;;
    *) echo "$1: $usage" >&2; exit 1 ;;
  esac
done
ENV=${1:?$usage}
OWNER=${2:?$usage}
[[ $ENV =~ ^[a-z0-9-]+$ ]] || { echo "$ENV: not an environment name ([a-z0-9-])" >&2; exit 1; }
[[ -f deploy/values/$ENV.yaml ]] || { echo "no deploy/values/$ENV.yaml" >&2; exit 1; }
[[ ${#OWNER} -le 39 && $OWNER =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$ ]] || { echo "$OWNER: not a GitHub login" >&2; exit 1; }
[[ -z $anthropic || (${#anthropic} -le 63 && $anthropic =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$) ]] || { echo "--anthropic $anthropic: not a DNS label" >&2; exit 1; }
owner=$(tr '[:upper:]' '[:lower:]' <<<"$OWNER")
CONF=${ANGBAND_CATALOG_DIR:-$HOME/.config/angband-catalog/$(kubectl config current-context)}
file=$CONF/github-app_$owner.env
[[ -n $first ]] && file=$CONF/github-app.env
[[ -f $file ]] || { echo "no $file: GH_APP_CLIENT_ID and GH_APP_INSTALLATION_ID of $OWNER's App" >&2; exit 1; }
GH_APP_CLIENT_ID=; GH_APP_INSTALLATION_ID=; GH_APP_SIGNER=; GH_APP_OWNER=
# shellcheck source=/dev/null
source "$file"
[[ $GH_APP_CLIENT_ID =~ ^[A-Za-z0-9._-]+$ ]] || { echo "$file: GH_APP_CLIENT_ID missing or malformed" >&2; exit 1; }
[[ -z $GH_APP_INSTALLATION_ID || $GH_APP_INSTALLATION_ID =~ ^[0-9]+$ ]] || { echo "$file: GH_APP_INSTALLATION_ID is a number" >&2; exit 1; }
key=github-app-${ENV}_$owner
if [[ -n $first ]]; then
  [[ $GH_APP_SIGNER == transit:* ]] || { echo "$file: GH_APP_SIGNER=transit:<key> needed (the App's key in the store: scripts/store.sh import-app-key --env $ENV)" >&2; exit 1; }
  key=${GH_APP_SIGNER#transit:}
  [[ $key =~ ^[a-z0-9_-]+$ ]] || { echo "$file: GH_APP_SIGNER: bad key name" >&2; exit 1; }
  [[ -z $GH_APP_OWNER || $(tr '[:upper:]' '[:lower:]' <<<"$GH_APP_OWNER") == "$owner" ]] || { echo "$file: GH_APP_OWNER is $GH_APP_OWNER, not $OWNER" >&2; exit 1; }
  [[ -n $GH_APP_INSTALLATION_ID ]] || { echo "$file: GH_APP_INSTALLATION_ID missing" >&2; exit 1; }
fi
cat <<EOF
apiVersion: angband.io/v1alpha1
kind: GitHubInstallation
metadata:
  name: $owner
spec:
  owner: $OWNER
  clientId: $GH_APP_CLIENT_ID
EOF
[[ -n $GH_APP_INSTALLATION_ID ]] && echo "  installationId: \"$GH_APP_INSTALLATION_ID\""
cat <<EOF
  signer:
    transit:
      key: $key
EOF
[[ -n $anthropic ]] && echo "  anthropic: $anthropic"
exit 0
