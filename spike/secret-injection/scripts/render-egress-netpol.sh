#!/usr/bin/env bash
# Applies the egress namespace lockdown (phase 8), filling in the API server's endpoint.
#   scripts/render-egress-netpol.sh            apply
#   scripts/render-egress-netpol.sh --print    print only
#   scripts/render-egress-netpol.sh --delete   remove it (the "before" runs of phase 8's tests)
# --delete saves the live policies first, and the next apply restores exactly those: when the chart deployed them,
# they hold more than this template (angband-authz's egress to the secret store and the metrics collector).
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
NAMES=(default-deny-all gateway angband-authz)
SAVED=${TMPDIR:-/tmp}/angband-spike-egress-netpol.json
if [[ "${1:-}" == --delete ]]; then
  if [[ ! -s $SAVED ]] && kubectl get networkpolicy -n angband-spike-egress "${NAMES[@]}" >/dev/null 2>&1; then
    kubectl get networkpolicy -n angband-spike-egress "${NAMES[@]}" -o json \
      | jq '.items |= map(del(.metadata.uid, .metadata.resourceVersion, .metadata.creationTimestamp, .metadata.generation,
                               .metadata.managedFields, .status))' > "$SAVED.tmp" && mv "$SAVED.tmp" "$SAVED"
  fi
  kubectl delete networkpolicy -n angband-spike-egress "${NAMES[@]}" --ignore-not-found >/dev/null
  echo "egress namespace policies removed"; exit 0
fi
if [[ "${1:-}" != --print && -s $SAVED ]]; then
  kubectl apply -f "$SAVED" >/dev/null && rm -f "$SAVED"
  echo "egress namespace policies restored (as they were before --delete)"; exit 0
fi
EP=$(kubectl get endpointslice -n default -l kubernetes.io/service-name=kubernetes -o jsonpath='{.items[0].endpoints[0].addresses[0]} {.items[0].ports[0].port}')
read -r IP PORT <<<"$EP"
[[ $IP =~ ^[0-9.]+$ && $PORT =~ ^[0-9]+$ ]] || { echo "API server endpoint not found ($EP)" >&2; exit 1; }
out=$(sed -e "s/__API_SERVER_IP__/$IP/" -e "s/__API_SERVER_PORT__/$PORT/" "$DIR/manifests/31-egress-netpol.tmpl.yaml")
if [[ "${1:-}" == --print ]]; then echo "$out"; exit 0; fi
kubectl apply -f - <<<"$out" >/dev/null
echo "egress namespace policies applied (API server $IP:$PORT)"
