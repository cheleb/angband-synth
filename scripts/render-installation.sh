#!/usr/bin/env bash
# Prints another organization's GitHubInstallation (plans/several-organizations.md, step 14d), to apply by hand:
#   scripts/render-installation.sh orbstack <Owner> | kubectl apply -f -
# <Owner>: the organization's login, as GitHub spells it. Its App's IDs come from a file in
# ~/.config/angband-catalog/<current kube context>/ (mode 600, never in git), the owner lower-cased:
#   github-app_<owner>.env: GH_APP_CLIENT_ID=Iv23...  GH_APP_INSTALLATION_ID=12345678
# The key that signs is github-app-<env>_<owner> in the store's Transit engine:
#   scripts/store.sh import-app-key --env <env> --owner <Owner> <the App's .pem>
# The first organization stays the catalog's (deploy/catalog/grants.yaml, scripts/render-grants.sh).
set -euo pipefail
cd "$(dirname "$0")/.."
ENV=${1:?usage: $0 <env> <owner>}
OWNER=${2:?usage: $0 <env> <owner>}
[[ $ENV =~ ^[a-z0-9-]+$ ]] || { echo "$ENV: not an environment name ([a-z0-9-])" >&2; exit 1; }
[[ -f deploy/values/$ENV.yaml ]] || { echo "no deploy/values/$ENV.yaml" >&2; exit 1; }
[[ ${#OWNER} -le 39 && $OWNER =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$ ]] || { echo "$OWNER: not a GitHub login" >&2; exit 1; }
owner=$(tr '[:upper:]' '[:lower:]' <<<"$OWNER")
CONF=${ANGBAND_CATALOG_DIR:-$HOME/.config/angband-catalog/$(kubectl config current-context)}
file=$CONF/github-app_$owner.env
[[ -f $file ]] || { echo "no $file: GH_APP_CLIENT_ID and GH_APP_INSTALLATION_ID of $OWNER's App" >&2; exit 1; }
GH_APP_CLIENT_ID=; GH_APP_INSTALLATION_ID=
# shellcheck source=/dev/null
source "$file"
[[ $GH_APP_CLIENT_ID =~ ^[A-Za-z0-9._-]+$ ]] || { echo "$file: GH_APP_CLIENT_ID missing or malformed" >&2; exit 1; }
[[ -z $GH_APP_INSTALLATION_ID || $GH_APP_INSTALLATION_ID =~ ^[0-9]+$ ]] || { echo "$file: GH_APP_INSTALLATION_ID is a number" >&2; exit 1; }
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
      key: github-app-${ENV}_$owner
EOF
