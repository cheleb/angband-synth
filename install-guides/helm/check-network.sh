#!/usr/bin/env bash
# Does this cluster enforce NetworkPolicy? Angband depends on it, and some clusters accept the objects and ignore them.
# Makes a namespace with one pod, calls the internet without then with a deny-all policy, and deletes the namespace.
set -euo pipefail
NS=angband-netpol-check
if kubectl get namespace $NS >/dev/null 2>&1; then echo "the namespace $NS exists already: delete it first" >&2; exit 1; fi
echo "context: $(kubectl config current-context)"
trap 'kubectl delete namespace $NS --wait=false >/dev/null' EXIT
kubectl create namespace $NS >/dev/null
kubectl -n $NS run probe --image=docker.io/curlimages/curl:8.16.0 --restart=Never --command -- sleep 600 >/dev/null
kubectl -n $NS wait --for=condition=Ready pod/probe --timeout=180s >/dev/null
probe() { kubectl -n $NS exec probe -- curl -sk -o /dev/null -m 10 https://1.1.1.1; }
probe || { echo "FAIL: no internet even without a policy: nothing to compare with"; exit 1; }
kubectl -n $NS apply -f - >/dev/null <<'YAML'
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: deny-all}
spec: {podSelector: {}, policyTypes: [Ingress, Egress]}
YAML
for _ in 1 2 3 4 5 6; do
  sleep 5
  probe 2>/dev/null || { echo "OK: NetworkPolicy is enforced"; exit 0; }
done
echo "FAIL: the policy was accepted and ignored: install a network plugin that enforces it (Calico, Cilium…)"; exit 1
