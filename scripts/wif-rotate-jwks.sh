#!/usr/bin/env bash
# After the cluster's ServiceAccount signing key rotates: re-uploads the cluster's public keys (inline JWKS) to the
# federation issuer of every Anthropic organization that trusts this cluster (plans/anthropic-organizations.md,
# decision 9). Inline keys never refresh by themselves; the symptom is every exchange failing with an opaque 401
# (the Console's authentication history says unknown kid), and the AnthropicOrganizations going Refused.
#
#   scripts/wif-rotate-jwks.sh                    The cluster's key IDs, and each organization to upload them to
#   scripts/wif-rotate-jwks.sh --keys             The keys, as JSON, to paste in an issuer in the Console
#   scripts/wif-rotate-jwks.sh --apply --catalog  Upload them to the catalog's issuer (WIF_ISSUER_ID in wif.env)
#   scripts/wif-rotate-jwks.sh --apply <name>     Upload them to the AnthropicOrganization <name>'s issuer
#                                                 (WIF_ISSUER_ID in wif_<name>.env)
#
# --apply takes ANTHROPIC_AUTH_TOKEN, an org:admin token of that Anthropic organization: each one has its own admin.
# The private files are in ~/.config/angband-catalog/<current kube context>/ (never in git), as
# scripts/render-anthropic-organization.sh reads them. Nothing here prints an ID.
set -euo pipefail
usage="usage: $0 [--keys | --apply --catalog | --apply <name>]"
CONF=${ANGBAND_CATALOG_DIR:-$HOME/.config/angband-catalog/$(kubectl config current-context)}
KEYS=$(kubectl get --raw /openid/v1/jwks | python3 -c 'import sys,json; print(json.dumps(json.load(sys.stdin)["keys"]))')
kids() { python3 -c 'import sys,json; print(" ".join(k["kid"] for k in json.loads(sys.argv[1])))' "$KEYS"; }

orgOf() { # the WIF_ORG_ID of an env file, or nothing
  [[ -f $1 ]] || return 0
  (WIF_ORG_ID=; source "$1"; echo "$WIF_ORG_ID")
}

case ${1:-} in
"")
  echo "The cluster's keys (kid): $(kids)"
  echo "Upload them to each issuer below (--apply, with that organization's admin token):"
  catalogOrg=$(orgOf "$CONF/wif.env")
  [[ -n $catalogOrg ]] && echo "  --catalog            the catalog's"
  while read -r name org reason; do
    [[ -z $name ]] && continue
    if [[ -n $catalogOrg && $org == "$catalogOrg" ]]; then
      echo "  $name$(printf '%*s' $((20 - ${#name})) '') the catalog's organization: done with --catalog ($reason)"
    elif [[ -f $CONF/wif_$name.env ]]; then
      echo "  $name$(printf '%*s' $((20 - ${#name})) '') ($reason)"
    else
      echo "  $name$(printf '%*s' $((20 - ${#name})) '') no wif_$name.env: its admin uploads them (--keys) ($reason)"
    fi
  done < <(kubectl get anthropicorganizations -o \
    'jsonpath={range .items[*]}{.metadata.name} {.spec.organizationId} {.status.conditions[?(@.type=="Accepted")].reason}{"\n"}{end}')
  exit 0 ;;
--keys)
  echo "$KEYS"
  exit 0 ;;
--apply)
  shift
  case ${1:-} in
  --catalog) file=$CONF/wif.env; what="the catalog's" ;;
  "") echo "$usage" >&2; exit 2 ;;
  *) [[ $1 =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || { echo "$1: not a DNS label" >&2; exit 2; }
     file=$CONF/wif_$1.env; what="$1's" ;;
  esac ;;
*) echo "$usage" >&2; exit 2 ;;
esac

[[ -f $file ]] || { echo "no $file" >&2; exit 1; }
WIF_ISSUER_ID=
# shellcheck source=/dev/null
source "$file"
[[ $WIF_ISSUER_ID =~ ^[A-Za-z0-9_-]+$ ]] || { echo "$file: WIF_ISSUER_ID missing (the issuer this cluster's rule trusts)" >&2; exit 1; }
: "${ANTHROPIC_AUTH_TOKEN:?set ANTHROPIC_AUTH_TOKEN to an org:admin token of that organization}"
HDR=$(mktemp); chmod 600 "$HDR"; trap 'rm -f "$HDR"' EXIT
printf 'authorization: Bearer %s\nanthropic-version: 2026-10-21\ncontent-type: application/json\n' "$ANTHROPIC_AUTH_TOKEN" > "$HDR"
curl --fail-with-body -sS -H @"$HDR" "https://api.anthropic.com/v1/organizations/federation_issuers/$WIF_ISSUER_ID" \
  -d "$(python3 -c 'import sys,json; print(json.dumps({"jwks":{"type":"inline","keys":json.loads(sys.argv[1])}}))' "$KEYS")" >/dev/null
echo "$what issuer updated with the cluster's keys ($(kids)); its AnthropicOrganization is checked again within 10 minutes"
