#!/usr/bin/env bash
# The e2e cluster's state and every Angband pod's logs, into a directory (CI uploads it when a run fails).
# Made-up credentials only on this cluster; the logs are still checked by the leak tests, not trusted blindly.
set -uo pipefail
cd "$(dirname "$0")/../.."
OUT=${1:-.scratch/e2e/logs}
export KUBECONFIG=${KUBECONFIG:-$PWD/.scratch/e2e/kubeconfig}
[[ $(kubectl config current-context) == kind-angband-e2e ]] || { echo "not the e2e cluster: refusing" >&2; exit 1; }
mkdir -p "$OUT"
for ns in angband-agents angband-egress angband-api angband-ingress angband-web angband-e2e-upstream openbao external-secrets istio-system; do
  kubectl get all,networkpolicies,events -n "$ns" -o wide > "$OUT/$ns.txt" 2>&1
  for p in $(kubectl get pods -n "$ns" -o name 2>/dev/null); do
    kubectl logs -n "$ns" "$p" --all-containers --prefix --tail=-1 > "$OUT/$ns.${p#pod/}.log" 2>&1
  done
done
kubectl get agentgrants -n angband-agents -o yaml > "$OUT/agentgrants.yaml" 2>&1
echo "logs in $OUT"
