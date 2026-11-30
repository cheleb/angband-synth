#!/usr/bin/env bash
# Usage: scripts/render-agent-pod.sh [name] [run] [key|wif]   (defaults: agent-spike-1 spike-1 key)
#   key: claude gets ANTHROPIC_API_KEY=placeholder (x-api-key, static key at the gateway)
#   wif: claude gets ANTHROPIC_AUTH_TOKEN=placeholder (Authorization: Bearer, federated token at the gateway)
# Renders the agent pod with the gateway's ClusterIP in hostAliases, then (re)creates it.
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
NAME="${1:-agent-spike-1}"
RUN="${2-spike-1}"   # pass "" for a pod without a run
MODE="${3:-key}"
case "$MODE" in
  key) ANTH='s/__ANTHROPIC_PLACEHOLDER_ENV__/{name: ANTHROPIC_API_KEY, value: ANGBAND_PH_ANTHROPIC_API_KEY}/' ;;
  wif) ANTH='s/__ANTHROPIC_PLACEHOLDER_ENV__/{name: ANTHROPIC_AUTH_TOKEN, value: ANGBAND_PH_ANTHROPIC_FEDERATED}/' ;;
  *) echo "mode must be key or wif" >&2; exit 2 ;;
esac

GW_IP=$(kubectl get svc angband-egress -n angband-spike-egress -o jsonpath='{.spec.clusterIP}')
[[ -n "$GW_IP" ]] || { echo "egress gateway service not found" >&2; exit 1; }

kubectl delete pod "$NAME" -n angband-spike --ignore-not-found --wait=true >/dev/null
sed -e "s/__GATEWAY_IP__/$GW_IP/" -e "s/__NAME__/$NAME/" -e "s/__RUN__/$RUN/" -e "$ANTH" \
  "$DIR/manifests/20-agent-pod.tmpl.yaml" | kubectl apply -f -
kubectl wait --for=condition=Ready "pod/$NAME" -n angband-spike --timeout=120s
