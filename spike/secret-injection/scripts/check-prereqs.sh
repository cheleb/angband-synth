#!/usr/bin/env bash
# Checks that the local environment matches the secret-injection spike prerequisites.
# Read-only: it changes nothing, and it never prints secret values.
set -uo pipefail

ISTIO_VERSION="1.32.0"
CONTEXT="orbstack"
AGENT_NS="angband-spike"
EGRESS_NS="angband-spike-egress"

fails=0
ok()   { printf '  \033[32mPASS\033[0m %s\n' "$1"; }
ko()   { printf '  \033[31mFAIL\033[0m %s\n' "$1"; fails=$((fails+1)); }
warn() { printf '  \033[33mTODO\033[0m %s\n' "$1"; }
check() { if eval "$2" >/dev/null 2>&1; then ok "$1"; else ko "$1"; fi; }

echo "Tools"
for t in kubectl istioctl openssl go gh; do check "$t installed" "command -v $t"; done
check "istioctl client is $ISTIO_VERSION" "istioctl version --remote=false 2>/dev/null | grep -q '$ISTIO_VERSION'"

echo "Cluster"
check "kubectl context is '$CONTEXT'" "[ \"\$(kubectl config current-context)\" = '$CONTEXT' ]"
check "istiod runs $ISTIO_VERSION" "kubectl get deploy istiod -n istio-system -o jsonpath='{.spec.template.spec.containers[0].image}' | grep -q ':$ISTIO_VERSION'"

echo "Mesh config"
MESH="$(kubectl get cm istio -n istio-system -o jsonpath='{.data.mesh}' 2>/dev/null)"
check "accessLogFile is /dev/stdout"      "grep -q 'accessLogFile: /dev/stdout' <<<\"\$MESH\""
check "extensionProvider angband-authz"   "grep -q 'name: angband-authz' <<<\"\$MESH\""
check "provider points to angband-authz.$EGRESS_NS:9000" \
      "grep -q 'service: angband-authz.$EGRESS_NS.svc.cluster.local' <<<\"\$MESH\" && grep -q 'port: 9000' <<<\"\$MESH\""

echo "Egress namespace ($EGRESS_NS)"
check "namespace exists" "kubectl get ns $EGRESS_NS"
check "gateway pod Ready (label istio=angband-egress)" \
      "kubectl wait --for=condition=Ready pod -l istio=angband-egress -n $EGRESS_NS --timeout=5s"
check "gateway Service is ClusterIP with port 443" \
      "kubectl get svc angband-egress -n $EGRESS_NS -o jsonpath='{.spec.type} {.spec.ports[*].port}' | grep -Eq '^ClusterIP .*\b443\b'"

echo "Agent namespace ($AGENT_NS)"
check "namespace exists" "kubectl get ns $AGENT_NS"
check "PSA enforce=restricted" "[ \"\$(kubectl get ns $AGENT_NS -o jsonpath='{.metadata.labels.pod-security\.kubernetes\.io/enforce}')\" = restricted ]"
check "sidecar injection disabled" "[ \"\$(kubectl get ns $AGENT_NS -o jsonpath='{.metadata.labels.istio-injection}')\" = disabled ]"

echo "Real secrets (values never shown)"
for key in GITHUB_TOKEN:3 ANTHROPIC_API_KEY:6a GITHUB_APP_PRIVATE_KEY:7; do
  name=${key%%:*}; phase=${key##*:}
  if [ "$(kubectl get secret angband-real-secrets -n "$EGRESS_NS" -o go-template="{{if index .data \"$name\"}}present{{end}}" 2>/dev/null)" = present ]; then
    ok "angband-real-secrets has key $name"
  else
    warn "angband-real-secrets/$name not loaded yet (needed from phase $phase, README.md step 5)"
  fi
done

echo
if [ "$fails" -eq 0 ]; then echo "All prerequisites OK."; else echo "$fails check(s) failed."; exit 1; fi
