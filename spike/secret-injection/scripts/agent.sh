#!/usr/bin/env bash
# RETIRED (2026-12-05): replaced by the angband CLI (cmd/angband; docs/guide/06-agents.md). Kept as the spike's
# record, not run or maintained.
# One long-lived agent per GitHub repo (phase 9): a StatefulSet (1 replica, workspace volume) and its AgentGrant.
#
#   scripts/agent.sh up <repo> [--ttl 8h]        grant → Accepted → StatefulSet → grant owned by it → clone
#   scripts/agent.sh exec <repo> -- <cmd...>     run a command in the agent (cwd: the clone)
#   scripts/agent.sh extend <repo> [--ttl 8h]    push expiresAt forward
#   scripts/agent.sh status <repo>
#   scripts/agent.sh down <repo> [--keep-workspace]
#
# <repo> is a repo of $OWNER (default AngbandSpike). The agent is the repo name in lowercase: its pods carry
# angband.io/agent=<agent>, and its grant is AgentGrant <agent>, with GITHUB_APP_RW scoped to that repo and
# federated Anthropic credentials. Commands go through `kubectl exec` (the API server): agents accept no connections.
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
NS=angband-spike
OWNER=${OWNER:-AngbandSpike}

usage() { sed -n '2,12p' "$0" >&2; exit 2; }
[[ $# -ge 2 ]] || usage
CMD=$1 REPO=$2; shift 2
AGENT=$(tr '[:upper:]' '[:lower:]' <<<"$REPO")
[[ $AGENT =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ && ${#AGENT} -le 50 ]] || { echo "repo name $REPO doesn't make a valid agent name" >&2; exit 2; }
STS=agent-$AGENT POD=agent-$AGENT-0
TTL=8h
ttl_arg() { [[ "${1:-}" == --ttl ]] && TTL=$2; true; }
expires_at() { python3 -c 'import sys,re,datetime as d
m=re.fullmatch(r"(\d+)([smhd])",sys.argv[1]) or sys.exit("ttl like 30m, 8h, 2d")
s=int(m[1])*{"s":1,"m":60,"h":3600,"d":86400}[m[2]]
print((d.datetime.now(d.timezone.utc)+d.timedelta(seconds=s)).strftime("%Y-%m-%dT%H:%M:%SZ"))' "$TTL"; }

grant_json() {   # the AgentGrant for this repo's agent
  python3 - "$AGENT" "$NS" "$REPO" "$(expires_at)" <<'PY'
import sys, json
agent, ns, repo, exp = sys.argv[1:]
print(json.dumps({"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
  "metadata": {"name": agent, "namespace": ns, "labels": {"app": "angband-agent", "angband.io/agent": agent}},
  "spec": {"secrets": ["GITHUB_APP_RW", "ANTHROPIC_FEDERATED"],
           "hosts": ["github.com", "api.github.com", "api.anthropic.com"],
           "expiresAt": exp,
           "scopes": {"GITHUB_APP_RW": {"repositories": [repo]}}}}))
PY
}

sts_json() {     # the StatefulSet: the test agent pod (scripts/render-agent-pod.sh), wrapped, with a workspace volume
  PRINT=1 "$DIR/scripts/render-agent-pod.sh" "$POD" "$AGENT" wif app-rw | kubectl create --dry-run=client -o json -f - |
  python3 -c '
import sys, json
pod, sts, agent = json.load(sys.stdin), sys.argv[1], sys.argv[2]
spec = pod["spec"]
c = spec["containers"][0]
# The workspace volume holds the clone and HOME (git config, Claude sessions): both survive pod restarts.
c["env"] = [e for e in c["env"] if e["name"] != "HOME"] + [{"name": "HOME", "value": "/workspace/home"}]
c["volumeMounts"] = [m for m in c["volumeMounts"] if m["name"] != "home"] + [{"name": "workspace", "mountPath": "/workspace"}]
spec["volumes"] = [v for v in spec["volumes"] if v["name"] != "home"]
# Exit at once on SIGTERM (sleep as PID 1 would ignore it and hold the pod for the grace period).
# (Separate statements: in "a && trap && sleep & wait", the & backgrounds the whole chain, trap included.)
c["command"] = ["sh", "-c", "mkdir -p /workspace/home; trap \"exit 0\" TERM; sleep infinity & wait"]
labels = pod["metadata"]["labels"]
print(json.dumps({"apiVersion": "apps/v1", "kind": "StatefulSet",
  "metadata": {"name": sts, "namespace": pod["metadata"]["namespace"], "labels": labels},
  "spec": {"replicas": 1, "serviceName": "angband-agents", "selector": {"matchLabels": {"angband.io/agent": agent}},
    "persistentVolumeClaimRetentionPolicy": {"whenDeleted": "Delete", "whenScaled": "Retain"},
    "template": {"metadata": {"labels": labels}, "spec": spec},
    "volumeClaimTemplates": [{"metadata": {"name": "workspace", "labels": labels},
      "spec": {"accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "1Gi"}}}}]}}))' "$STS" "$AGENT"
}

in_agent() { kubectl exec -n "$NS" "$POD" -c agent -- "$@"; }

case "$CMD" in
up)
  ttl_arg "$@"
  # 1-2. The grant first, and wait until angband-authz accepts it: the agent never sees a 403 at start.
  grant_json | kubectl apply -f - >/dev/null
  kubectl wait -n "$NS" agentgrant/"$AGENT" --for=jsonpath='{.status.conditions[?(@.type=="Accepted")].status}'=True --timeout=30s >/dev/null \
    || { echo "grant not accepted: $(kubectl get agentgrant -n "$NS" "$AGENT" -o jsonpath='{.status.conditions[0].reason}: {.status.conditions[0].message}')" >&2; exit 1; }
  # 3. The agent.
  sts_json | kubectl apply -f - >/dev/null
  # 4. The StatefulSet owns the grant: deleting the agent deletes its grant (garbage collection).
  uid=$(kubectl get sts -n "$NS" "$STS" -o jsonpath='{.metadata.uid}')
  kubectl patch agentgrant -n "$NS" "$AGENT" --type=merge \
    -p "{\"metadata\":{\"ownerReferences\":[{\"apiVersion\":\"apps/v1\",\"kind\":\"StatefulSet\",\"name\":\"$STS\",\"uid\":\"$uid\"}]}}" >/dev/null
  kubectl rollout status sts -n "$NS" "$STS" --timeout=180s >/dev/null
  # The clone, once (the workspace persists).
  in_agent sh -c "cd /workspace && { [ -d '$REPO/.git' ] || git clone -q 'https://github.com/$OWNER/$REPO' '$REPO'; } && git -C '$REPO' log --oneline -1"
  echo "agent $AGENT up (pod $POD, grant expires $(kubectl get agentgrant -n "$NS" "$AGENT" -o jsonpath='{.spec.expiresAt}'))"
  ;;
exec)
  [[ "${1:-}" == -- ]] && shift
  [[ $# -gt 0 ]] || usage
  kubectl exec -i -n "$NS" "$POD" -c agent -- sh -c 'cd "/workspace/$0" 2>/dev/null || cd /workspace; exec "$@"' "$REPO" "$@"
  ;;
extend)
  ttl_arg "$@"
  kubectl patch agentgrant -n "$NS" "$AGENT" --type=merge -p "{\"spec\":{\"expiresAt\":\"$(expires_at)\"}}" >/dev/null
  echo "agent $AGENT: grant expires $(kubectl get agentgrant -n "$NS" "$AGENT" -o jsonpath='{.spec.expiresAt}')"
  ;;
status)
  kubectl get agentgrant,sts,pod,pvc -n "$NS" -l angband.io/agent="$AGENT"
  ;;
down)
  if [[ "${1:-}" == --keep-workspace ]]; then
    kubectl patch sts -n "$NS" "$STS" --type=merge -p '{"spec":{"persistentVolumeClaimRetentionPolicy":{"whenDeleted":"Retain"}}}' >/dev/null
  fi
  kubectl delete sts -n "$NS" "$STS" --wait=true >/dev/null   # cascades: pod, grant (owner), volume (retention policy)
  echo "agent $AGENT down"
  ;;
*) usage ;;
esac
