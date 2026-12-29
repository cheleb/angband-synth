#!/usr/bin/env bash
# Prints a GoogleCloudProject (plans/antigravity-harness.md, step 18d1), to apply by hand:
#   scripts/render-google-cloud-project.sh <name> | kubectl apply -f -
# <name>: Angband's name for it, a DNS label, which GitHubInstallations name (spec.google). Its IDs come from a file in
# ~/.config/angband-catalog/<current kube context>/ (mode 600, never in git):
#   gcp_<name>.env: GCP_PROJECT_ID=<id>  GCP_PROJECT_NUMBER=<number>  GCP_POOL=<pool>  GCP_PROVIDER=<provider>
#                   [GCP_LOCATION=<location>, global by default]
set -euo pipefail
NAME=${1:?"usage: $0 <name>"}
[[ ${#NAME} -le 63 && $NAME =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || { echo "$NAME: not a DNS label ([a-z0-9-], 63 at most)" >&2; exit 1; }
CONF=${ANGBAND_CATALOG_DIR:-$HOME/.config/angband-catalog/$(kubectl config current-context)}
file=$CONF/gcp_$NAME.env
[[ -f $file ]] || { echo "no $file: GCP_PROJECT_ID, GCP_PROJECT_NUMBER, GCP_POOL and GCP_PROVIDER of the project" >&2; exit 1; }
GCP_PROJECT_ID=; GCP_PROJECT_NUMBER=; GCP_POOL=; GCP_PROVIDER=; GCP_LOCATION=
# shellcheck source=/dev/null
source "$file"
[[ $GCP_PROJECT_ID =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]] || { echo "$file: GCP_PROJECT_ID missing, or not a project's ID" >&2; exit 1; }
[[ $GCP_PROJECT_NUMBER =~ ^[0-9]{6,20}$ ]] || { echo "$file: GCP_PROJECT_NUMBER missing, or not a number" >&2; exit 1; }
[[ $GCP_POOL =~ ^[a-z0-9-]{4,32}$ ]] || { echo "$file: GCP_POOL missing, or not a pool's ID" >&2; exit 1; }
[[ $GCP_PROVIDER =~ ^[a-z0-9-]{4,32}$ ]] || { echo "$file: GCP_PROVIDER missing, or not a provider's ID" >&2; exit 1; }
[[ -z $GCP_LOCATION || $GCP_LOCATION =~ ^[a-z][a-z0-9-]{1,30}$ ]] || { echo "$file: GCP_LOCATION is not a location" >&2; exit 1; }
# The number is a string in the object.
cat <<EOF
apiVersion: angband.io/v1alpha1
kind: GoogleCloudProject
metadata:
  name: $NAME
spec:
  projectId: $GCP_PROJECT_ID
  projectNumber: "$GCP_PROJECT_NUMBER"
  pool: "$GCP_POOL"
  provider: "$GCP_PROVIDER"
  location: ${GCP_LOCATION:-global}
EOF
