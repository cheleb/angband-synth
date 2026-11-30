#!/usr/bin/env bash
# Re-uploads the cluster's public signing keys to the Anthropic federation issuer (inline JWKS).
# Inline JWKS never refresh by themselves: run this after the cluster's ServiceAccount signing key rotates
# (symptom: every exchange fails with an opaque 401; the Console's authentication history says unknown kid).
#
#   scripts/wif-rotate-jwks.sh           Print the current keys (paste them into the issuer in the Console)
#   scripts/wif-rotate-jwks.sh --apply   Update the issuer via the Admin API
#                                        (ANTHROPIC_AUTH_TOKEN = org:admin token; WIF_ISSUER_ID from wif.env)
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
[[ -f "$DIR/wif.env" ]] && source "$DIR/wif.env"
KEYS=$(kubectl get --raw /openid/v1/jwks | python3 -c 'import sys,json; print(json.dumps(json.load(sys.stdin)["keys"]))')

if [[ "${1:-}" != "--apply" ]]; then
  echo "Current cluster keys (kid): $(python3 -c 'import sys,json; print([k["kid"] for k in json.loads(sys.argv[1])])' "$KEYS")"
  echo "$KEYS"
  exit 0
fi
: "${ANTHROPIC_AUTH_TOKEN:?set ANTHROPIC_AUTH_TOKEN to an org:admin OAuth token}"
: "${WIF_ISSUER_ID:?WIF_ISSUER_ID missing (wif.env)}"
HDR=$(mktemp); chmod 600 "$HDR"; trap 'rm -f "$HDR"' EXIT
printf 'authorization: Bearer %s\nanthropic-version: 2026-10-21\ncontent-type: application/json\n' "$ANTHROPIC_AUTH_TOKEN" > "$HDR"
curl --fail-with-body -sS -H @"$HDR" "https://api.anthropic.com/v1/organizations/federation_issuers/$WIF_ISSUER_ID" \
  -d "$(python3 -c 'import sys,json; print(json.dumps({"jwks":{"type":"inline","keys":json.loads(sys.argv[1])}}))' "$KEYS")" >/dev/null
echo "issuer $WIF_ISSUER_ID updated with the current cluster keys"
