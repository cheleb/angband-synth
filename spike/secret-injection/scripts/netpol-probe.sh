#!/usr/bin/env bash
# Checks whether the cluster enforces NetworkPolicy. Run it once per cluster.
# It creates a probe pod in angband-spike, tests egress with and without a deny-all policy, then removes both.
set -uo pipefail
NS="angband-spike"
DIR="$(cd "$(dirname "$0")/.." && pwd)"
MANIFEST="$DIR/manifests/netpol-probe.yaml"

p() { kubectl exec -n "$NS" netpol-probe -- "$@"; }
t() { local code; code=$(p curl -s -o /dev/null -w '%{http_code}' -m 10 -k "$2" 2>/dev/null); local rc=$?; printf '    %-12s http=%s curl_exit=%s\n' "$1" "$code" "$rc"; return $rc; }

kubectl apply -f "$DIR/manifests/00-agent-namespace.yaml" >/dev/null
kubectl apply -f "$MANIFEST" >/dev/null
kubectl delete networkpolicy probe-deny-all-egress -n "$NS" --ignore-not-found >/dev/null
kubectl wait --for=condition=Ready pod/netpol-probe -n "$NS" --timeout=120s >/dev/null

echo "No policy (both must succeed):"
t example.com https://example.com; b1=$?
t 1.1.1.1     https://1.1.1.1;     b2=$?

kubectl apply -f "$MANIFEST" >/dev/null; sleep 5
echo "Deny-all egress (both must fail):"
t example.com https://example.com; d1=$?
t 1.1.1.1     https://1.1.1.1;     d2=$?

kubectl delete -f "$MANIFEST" --wait=false >/dev/null

if [ $b1 -eq 0 ] && [ $b2 -eq 0 ] && [ $d1 -ne 0 ] && [ $d2 -ne 0 ]; then
  echo "RESULT: NetworkPolicy is enforced."
else
  echo "RESULT: NetworkPolicy NOT enforced (or no baseline connectivity). Do not trust T3/T4 on this cluster."; exit 1
fi
