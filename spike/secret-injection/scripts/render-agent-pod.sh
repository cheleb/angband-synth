#!/usr/bin/env bash
# Usage: scripts/render-agent-pod.sh [name] [agent] [key|wif] [pat|app-ro|app-rw]   (defaults: agent-spike-1 spike-1 key pat)
#   key: claude gets ANTHROPIC_API_KEY=placeholder (x-api-key, static key at the gateway)
#   wif: claude gets ANTHROPIC_AUTH_TOKEN=placeholder (Authorization: Bearer, federated token at the gateway)
#   pat|app-ro|app-rw: which placeholder GITHUB_TOKEN/GH_TOKEN (and so git) hold: the PAT, or a GitHub App token
# Renders the agent pod with the gateway's ClusterIP in hostAliases, then (re)creates it.
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
NAME="${1:-agent-spike-1}"
AGENT="${2-spike-1}"   # the AgentGrant name; pass "" for a pod without an agent label
MODE="${3:-key}"
case "$MODE" in
  key) ANTH='s/__ANTHROPIC_PLACEHOLDER_ENV__/{name: ANTHROPIC_API_KEY, value: ANGBAND_PH_ANTHROPIC_API_KEY}/' ;;
  wif) ANTH='s/__ANTHROPIC_PLACEHOLDER_ENV__/{name: ANTHROPIC_AUTH_TOKEN, value: ANGBAND_PH_ANTHROPIC_FEDERATED}/' ;;
  *) echo "mode must be key or wif" >&2; exit 2 ;;
esac
case "${4:-pat}" in
  pat)    GH_PH=ANGBAND_PH_GITHUB_TOKEN ;;
  app-ro) GH_PH=ANGBAND_PH_GITHUB_APP_RO ;;
  app-rw) GH_PH=ANGBAND_PH_GITHUB_APP_RW ;;
  *) echo "github mode must be pat, app-ro or app-rw" >&2; exit 2 ;;
esac

GW_IP=$(kubectl get svc angband-egress -n angband-spike-egress -o jsonpath='{.spec.clusterIP}')
[[ -n "$GW_IP" ]] || { echo "egress gateway service not found" >&2; exit 1; }

render() {
  sed -e "s/__GATEWAY_IP__/$GW_IP/" -e "s/__NAME__/$NAME/" -e "s/__AGENT__/$AGENT/" -e "$ANTH" \
    -e "s/value: ANGBAND_PH_GITHUB_TOKEN}/value: $GH_PH}/" "$DIR/manifests/20-agent-pod.tmpl.yaml"
}
# PRINT=1: only print the pod (scripts/agent.sh wraps it into a StatefulSet: one definition of the agent pod).
if [[ "${PRINT:-0}" == 1 ]]; then render; exit 0; fi
kubectl delete pod "$NAME" -n angband-spike --ignore-not-found --wait=true >/dev/null
render | kubectl apply -f -
kubectl wait --for=condition=Ready "pod/$NAME" -n angband-spike --timeout=120s
