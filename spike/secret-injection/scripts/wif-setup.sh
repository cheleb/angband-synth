#!/usr/bin/env bash
# Sets up Anthropic workload identity federation for angband-authz (phase 6b).
#
#   scripts/wif-setup.sh            Print what to enter in the Claude Console "Connect workload" wizard
#                                   (Settings → Workload identity), then how to write wif.env.
#   scripts/wif-setup.sh --apply    Create the issuer, service account and rule through the Admin API.
#                                   Needs: ANTHROPIC_AUTH_TOKEN = an org:admin OAuth token
#                                          (ant auth login --profile admin --scope "org:admin").
#                                   Optional: WIF_ORG_ID (looked up with GET /v1/organizations/me if unset),
#                                             WIF_WORKSPACE_ID (if unset, your workspaces are listed and the
#                                             script stops so you can pick one).
#                                   Writes wif.env. Safe to re-run: existing resources (same name) are reused.
#
# Only PUBLIC material is printed: the cluster's issuer URL and its public signing keys (JWKS).
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
API=https://api.anthropic.com/v1/organizations
VERSION="anthropic-version: 2026-10-21"

ISSUER_NAME=angband-spike-orbstack
SA_NAME=angband-spike-authz
RULE_NAME=angband-spike-authz
SUBJECT="system:serviceaccount:angband-spike-egress:angband-authz"
AUDIENCE="https://api.anthropic.com"
SCOPE="workspace:inference"
LIFETIME=600

ISSUER_URL=$(kubectl get --raw /.well-known/openid-configuration | python3 -c 'import sys,json; print(json.load(sys.stdin)["issuer"])')
KEYS=$(kubectl get --raw /openid/v1/jwks | python3 -c 'import sys,json; print(json.dumps(json.load(sys.stdin)["keys"]))')

if [[ "${1:-}" != "--apply" ]]; then
  cat <<EOF
== Claude Console → Settings → Workload identity → Connect workload ==

1. Issuer
   name:        $ISSUER_NAME
   issuer URL:  $ISSUER_URL
   JWKS:        inline (the cluster isn't reachable from the internet). Paste this keys array:
$KEYS

2. Service account
   name: $SA_NAME     organization role: developer
   (it must be a member of the workspace you use for the spike)

3. Federation rule
   name:            $RULE_NAME
   subject:         $SUBJECT        (exact match, no trailing *)
   audience:        $AUDIENCE
   OAuth scope:     $SCOPE
   token lifetime:  $LIFETIME seconds
   workspace:       the spike workspace

Then write $DIR/wif.env (ignored by git):
   WIF_ORG_ID=<organization uuid>
   WIF_RULE_ID=fdrl_...
   WIF_WORKSPACE_ID=wrkspc_...
   WIF_ISSUER_ID=fdis_...        # used by scripts/wif-rotate-jwks.sh
and apply the grants:  scripts/render-grants.sh | kubectl apply -f -
EOF
  exit 0
fi

: "${ANTHROPIC_AUTH_TOKEN:?set ANTHROPIC_AUTH_TOKEN to an org:admin OAuth token}"

# The admin token goes in a header file (mode 600), not on curl's command line.
HDR=$(mktemp); chmod 600 "$HDR"; trap 'rm -f "$HDR"' EXIT
printf 'authorization: Bearer %s\n%s\ncontent-type: application/json\n' "$ANTHROPIC_AUTH_TOKEN" "$VERSION" > "$HDR"
# api ARGS...: the response body on 2xx; otherwise print the method, URL, status and the API's error message, then stop.
api() {
  local out code; out=$(mktemp)
  code=$(curl -sS -o "$out" -w '%{http_code}' -H @"$HDR" "$@") || { rm -f "$out"; echo "curl failed: $*" >&2; exit 1; }
  if [[ $code != 2* ]]; then
    echo "Admin API error: HTTP $code on ${*: -1}" >&2
    python3 -c 'import sys,json
try:
    d=json.load(open(sys.argv[1])); e=d.get("error",d); print("  type:", e.get("type")); print("  message:", e.get("message")); print("  request_id:", d.get("request_id"))
except Exception: print("  body:", open(sys.argv[1]).read()[:300])' "$out" >&2
    rm -f "$out"; exit 1
  fi
  cat "$out"; rm -f "$out"
}
# find_id LIST_URL NAME: the id of the live resource with that name, or empty.
find_id() {
  local body; body=$(api "$1?limit=100") || exit 1   # api already printed the error
  python3 -c 'import sys,json; n=sys.argv[1]; print(next((r["id"] for r in json.loads(sys.argv[2])["data"] if r["name"]==n), ""))' "$2" "$body"
}
id_of() { python3 -c 'import sys,json; print(json.load(sys.stdin)["id"])'; }

# Organization: every Console account has one (an individual account gets its own, with you as admin).
if [[ -z "${WIF_ORG_ID:-}" ]]; then
  ME=$(api "$API/me")
  WIF_ORG_ID=$(python3 -c 'import sys,json; print(json.loads(sys.argv[1])["id"])' "$ME")
  echo "organization: $(python3 -c 'import sys,json; d=json.loads(sys.argv[1]); print(d.get("name","?"))' "$ME") ($WIF_ORG_ID)"
fi
# Workspace: the rule is enabled in one workspace; use the one with the spike's spending limit.
if [[ -z "${WIF_WORKSPACE_ID:-}" ]]; then
  echo "Pick the workspace for the spike (the one with the spending limit), then re-run with WIF_WORKSPACE_ID=wrkspc_...:"
  api "$API/workspaces?limit=100" | python3 -c 'import sys,json
for w in json.load(sys.stdin).get("data",[]): print("  ", w["id"], " ", w.get("name",""))'
  echo "   (if your only workspace is the Default one and it isn't listed, create a workspace for the spike in the Console:"
  echo "    Settings → Workspaces, ideally with a spending limit, and re-run.)"
  exit 1
fi

ISSUER_ID=$(find_id "$API/federation_issuers" "$ISSUER_NAME")
if [[ -z "$ISSUER_ID" ]]; then
  ISSUER_ID=$(api "$API/federation_issuers" -d "$(python3 -c 'import sys,json; print(json.dumps({"name":sys.argv[1],"issuer_url":sys.argv[2],"jwks":{"type":"inline","keys":json.loads(sys.argv[3])}}))' "$ISSUER_NAME" "$ISSUER_URL" "$KEYS")" | id_of)
  echo "created issuer $ISSUER_ID"
else echo "reusing issuer $ISSUER_ID"; fi

SA_ID=$(find_id "$API/service_accounts" "$SA_NAME")
if [[ -z "$SA_ID" ]]; then
  SA_ID=$(api "$API/service_accounts" -d "{\"name\":\"$SA_NAME\",\"organization_role\":\"developer\"}" | id_of)
  echo "created service account $SA_ID"
else echo "reusing service account $SA_ID"; fi

# Every service account is implicitly in the default workspace; add it to the spike workspace explicitly.
if api "$API/service_accounts/$SA_ID/workspaces" -d "{\"workspace_id\":\"$WIF_WORKSPACE_ID\"}" >/dev/null 2>&1; then
  echo "service account is a member of $WIF_WORKSPACE_ID"
else
  echo "note: could not add the service account to $WIF_WORKSPACE_ID through the API (already a member, the default"
  echo "      workspace, or another request shape). Check its workspaces in the Console if the exchange fails."
fi

RULE_ID=$(find_id "$API/federation_rules" "$RULE_NAME")
if [[ -z "$RULE_ID" ]]; then
  RULE_ID=$(api "$API/federation_rules" -d "$(python3 - "$RULE_NAME" "$ISSUER_ID" "$SUBJECT" "$AUDIENCE" "$SA_ID" "$WIF_WORKSPACE_ID" "$SCOPE" "$LIFETIME" <<'PY'
import sys, json
name, issuer, sub, aud, sa, ws, scope, life = sys.argv[1:]
print(json.dumps({"name": name, "issuer_id": issuer,
                  "match": {"subject_prefix": sub, "audience": aud},
                  "target": {"type": "service_account", "service_account_id": sa},
                  "workspace_id": ws, "oauth_scope": scope, "token_lifetime_seconds": int(life)}))
PY
)" | id_of)
  echo "created rule $RULE_ID"
else echo "reusing rule $RULE_ID"; fi

cat > "$DIR/wif.env" <<EOF
WIF_ORG_ID=$WIF_ORG_ID
WIF_RULE_ID=$RULE_ID
WIF_WORKSPACE_ID=$WIF_WORKSPACE_ID
WIF_ISSUER_ID=$ISSUER_ID
WIF_SERVICE_ACCOUNT_ID=$SA_ID
EOF
echo "wrote $DIR/wif.env. Next: scripts/render-grants.sh | kubectl apply -f -"
