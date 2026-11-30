#!/usr/bin/env bash
# (Re)creates the Secret angband-real-secrets from the local files that exist, then restarts angband-authz.
#   scripts/load-secrets.sh                      every key whose file exists
#   scripts/load-secrets.sh --without KEY [...]  leave keys out (T37/T48: prove a source needs no stored value)
# Only key names are printed. Values go straight from the files to kubectl (--from-file), never on a command line.
set -euo pipefail
SECRETS_DIR=${SECRETS_DIR:-$HOME/.config/angband-spike}
NS=angband-spike-egress
# Secret key → local file.
FILES=(GITHUB_TOKEN:github-token ANTHROPIC_API_KEY:anthropic-api-key GITHUB_APP_PRIVATE_KEY:github-app.pem)

without=" "
if [[ "${1:-}" == --without ]]; then shift; without=" $* "; fi
args=() loaded=()
for e in "${FILES[@]}"; do
  key=${e%%:*}; f="$SECRETS_DIR/${e#*:}"
  [[ $without == *" $key "* ]] && continue
  [[ -s "$f" ]] || continue
  args+=(--from-file="$key=$f"); loaded+=("$key")
done
((${#args[@]})) || { echo "no secret files found in $SECRETS_DIR" >&2; exit 1; }
kubectl create secret generic angband-real-secrets -n "$NS" "${args[@]}" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl rollout restart deploy/angband-authz -n "$NS" >/dev/null   # values are read when the grants load
kubectl rollout status deploy/angband-authz -n "$NS" --timeout=120s >/dev/null
echo "angband-real-secrets: ${loaded[*]}"
