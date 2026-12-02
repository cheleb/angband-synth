#!/usr/bin/env bash
# Prints Angband's AppProject and Applications for one environment, to apply as a cluster admin:
#   scripts/render-argocd.sh orbstack | kubectl apply -f -
#   scripts/render-argocd.sh orbstack my-branch | kubectl apply -f -   # follow a branch (testing a PR)
# The environment is a values file: deploy/values/<env>.yaml.
set -euo pipefail
cd "$(dirname "$0")/.."
ENV=${1:?usage: $0 <env> [git revision]}
REV=${2:-master}
VALUES=deploy/values/$ENV.yaml
[[ -f $VALUES ]] || { echo "no $VALUES" >&2; exit 1; }
# The egress namespace from the values file (default: the chart's).
EGRESS=$(sed -n '/^namespaces:/,/^[^ ]/s/^  egress: *\([a-z0-9-]*\).*/\1/p' "$VALUES")
EGRESS=${EGRESS:-$(sed -n '/^namespaces:/,/^[^ ]/s/^  egress: *\([a-z0-9-]*\).*/\1/p' deploy/charts/angband/values.yaml)}
cat deploy/argocd/project.yaml
echo "---"
sed -e "s|__ENV__|$ENV|g" -e "s|__REVISION__|$REV|g" -e "s|__EGRESS_NS__|$EGRESS|g" deploy/argocd/applications.yaml
