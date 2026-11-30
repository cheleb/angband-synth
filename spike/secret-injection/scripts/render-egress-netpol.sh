#!/usr/bin/env bash
# Applies the egress namespace lockdown (phase 8), filling in the API server's endpoint.
#   scripts/render-egress-netpol.sh            apply
#   scripts/render-egress-netpol.sh --print    print only
#   scripts/render-egress-netpol.sh --delete   remove it (the "before" runs of phase 8's tests)
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
if [[ "${1:-}" == --delete ]]; then
  kubectl delete networkpolicy -n angband-spike-egress default-deny-all gateway angband-authz --ignore-not-found >/dev/null
  echo "egress namespace policies removed"; exit 0
fi
EP=$(kubectl get endpointslice -n default -l kubernetes.io/service-name=kubernetes -o jsonpath='{.items[0].endpoints[0].addresses[0]} {.items[0].ports[0].port}')
read -r IP PORT <<<"$EP"
[[ $IP =~ ^[0-9.]+$ && $PORT =~ ^[0-9]+$ ]] || { echo "API server endpoint not found ($EP)" >&2; exit 1; }
out=$(sed -e "s/__API_SERVER_IP__/$IP/" -e "s/__API_SERVER_PORT__/$PORT/" "$DIR/manifests/31-egress-netpol.tmpl.yaml")
if [[ "${1:-}" == --print ]]; then echo "$out"; exit 0; fi
kubectl apply -f - <<<"$out" >/dev/null
echo "egress namespace policies applied (API server $IP:$PORT)"
