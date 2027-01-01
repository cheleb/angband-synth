#!/usr/bin/env bash
# The secret store (OpenBao) for Angband's real values: deploy/secret-store/README.md.
#
#   scripts/store.sh init                    once: initialise and unseal; the unseal key and root token go to files
#   scripts/store.sh unseal                  after the store's pod restarted
#   scripts/store.sh setup --env E --egress-namespace NS [--user-secrets-namespace NS] [--api-namespace NS] [--web-namespace NS]
#                                            once per environment, idempotent: the KV engine, Kubernetes auth,
#                                            ESO's read-only roles (the environment's values, in the egress
#                                            namespace; the users', in angband-user-secrets by default),
#                                            angband-api's role (from the namespace angband-api by default), which
#                                            writes the users' values and reads only its own, under E/api/, the web
#                                            UI's (ESO again, in angband-web by default), which reads E/web/ only,
#                                            and a writer token for `put`
#   scripts/store.sh setup-user --env E --user ID
#                                            once per user, idempotent: a policy writing only angband/E/users/ID/*
#                                            and its token, a file to hand to the user (plans/phase-7g-users.md, 9)
#   scripts/store.sh put --env E KEY FILE    store FILE's content as KEY (GITHUB_TOKEN, ANTHROPIC_API_KEY, ...)
#                                            FILE "-": from a prompt that doesn't echo (a terminal), or from stdin
#   scripts/store.sh put --env E --user ID KEY FILE
#                                            a user's personal value (the catalog's scope: user, e.g. CLAUDE_OAUTH),
#                                            with the user's token if it is here, else the environment's writer
#   scripts/store.sh put --env E --api KEY FILE
#                                            angband-api's own value, which nothing else in the cluster reads (the
#                                            OAuth app's client secret: GITHUB_OAUTH_CLIENT_SECRET)
#   scripts/store.sh put --env E --web KEY FILE
#                                            the web UI's: its database's password (DATABASE_PASSWORD)
#   scripts/store.sh delete --env E [--user ID | --api | --web] KEY
#                                            remove KEY and all its versions (a value no longer used)
#   scripts/store.sh import-app-key --env E [--owner O] FILE
#                                            the GitHub App's private key (PEM) into Transit as github-app-E: a new
#                                            key, or a new version of it (a rotation). Not exportable; only signs.
#                                            With --owner, another organization's App (a GitHubInstallation's):
#                                            github-app-E_O, O lower-cased (plans/several-organizations.md, decision 9).
#   scripts/store.sh delete-app-key --env E --owner O
#                                            with the root token: delete github-app-E_O, another organization's App key,
#                                            once its GitHubInstallation is gone (Angband never deletes a key)
#   scripts/store.sh status [--env E [--user ID | --api | --web]]
#                                            sealed or not, and the key names stored (never the values)
#
# The store is reached through `kubectl port-forward`, over TLS verified against the store CA (read from its
# CertificateRequest: the CA's Secret, which holds its key, is never read). Secrets never appear on a command line
# or in the output: keys and tokens go to files under ~/.config/angband-store/<kube context>/ (mode 600), values go
# from your file to the store through a pipe.
set -euo pipefail
umask 077

NS=${STORE_NAMESPACE:-openbao}
SVC=${STORE_SERVICE:-openbao}
MOUNT=angband
ROLE_SA=angband-secrets           # the ServiceAccount the chart's SecretStore uses
AUTHZ_SA=angband-authz            # angband-authz's ServiceAccount: signs with the App key (Transit)
API_SA=angband-api                # angband-api's: writes the users' values, never reads them (phase 8, step 6b); reads its own
TRANSIT=transit                   # the Transit engine's mount
AUDIENCE=openbao                  # ESO asks for tokens with this audience only

die() { echo "store: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null || die "needs $1"; }
need kubectl; need curl; need jq

ctx=$(kubectl config current-context) || die "no current kube context"
DIR=${STORE_DIR:-$HOME/.config/angband-store/$ctx}
UNSEAL=$DIR/unseal-key
ROOT=$DIR/root-token.header       # a curl header file: "X-Vault-Token: …"
work=$(mktemp -d); pf=
cleanup() { [[ -n $pf ]] && kill "$pf" 2>/dev/null; rm -rf "$work"; }
trap cleanup EXIT

writer() { echo "$DIR/writer-$1.header"; }
user_writer() { echo "$DIR/writer-$1-user-$2.header"; }

# The path under the mount and the token for put, delete and status: the environment's, or a user's (their own
# token if it is here: the file an admin handed to them; else the environment's writer, an admin's).
target() {
  PREFIX=$ENV W=$(writer "$ENV")
  [[ -z $OWN ]] || PREFIX=$ENV/$OWN
  if [[ -n $USER_ID ]]; then
    PREFIX=$ENV/users/$USER_ID
    [[ -s $(user_writer "$ENV" "$USER_ID") ]] && W=$(user_writer "$ENV" "$USER_ID")
  fi
  [[ -s $W ]] || die "no writer token for $ENV${USER_ID:+ or user $USER_ID}: run setup${USER_ID:+ (or setup-user)}"
}

# The store CA, from the newest CertificateRequest of the Certificate angband-store-ca.
store_ca() {
  kubectl get certificaterequests -n cert-manager -o json | jq -r '
    [.items[] | select(.metadata.annotations["cert-manager.io/certificate-name"] == "angband-store-ca")
     | {rev: (.metadata.annotations["cert-manager.io/certificate-revision"] | tonumber), crt: .status.certificate}
     | select(.crt != null)] | max_by(.rev) | .crt // empty' | base64 -d > "$work/ca.crt"
  [[ -s $work/ca.crt ]] || die "no store CA yet: apply deploy/secret-store/store-tls.yaml (README.md)"
}

# A port-forward to the store; sets URL.
connect() {
  store_ca
  # The log exists before the background job opens it: the loop below may read it first (set -e: a missing file ends
  # the script; it did, once, in CI).
  : > "$work/pf.log"
  kubectl -n "$NS" port-forward "svc/$SVC" 0:8200 > "$work/pf.log" 2>&1 & pf=$!
  local port=
  for _ in $(seq 1 50); do
    port=$(sed -n 's/^Forwarding from 127.0.0.1:\([0-9]*\).*/\1/p' "$work/pf.log" | head -1)
    [[ -n $port ]] && break; sleep 0.1
  done
  [[ -n $port ]] || die "port-forward to $NS/$SVC failed: $(cat "$work/pf.log")"
  URL=https://127.0.0.1:$port
}

# api METHOD PATH [HEADER-FILE]: the body (if any) on stdin; the response on stdout. Fails on HTTP errors.
api() {
  local args=(-sS --fail-with-body --cacert "$work/ca.crt" -X "$1" "$URL/v1/$2")
  [[ -n ${3:-} ]] && args+=(-H "@$3")
  [[ $1 == GET || $1 == LIST || $1 == DELETE ]] || args+=(-H 'Content-Type: application/json' --data-binary @-)
  curl "${args[@]}"
}

health() { curl -sS --cacert "$work/ca.crt" "$URL/v1/sys/health?sealedcode=200&uninitcode=200"; }

env_args() {
  ENV= EGRESS= USER_ID= OWN= OWNER= USERS_NS=angband-user-secrets API_NS=angband-api WEB_NS=angband-web
  while (($#)); do
    case $1 in
      --env) ENV=$2; shift 2 ;;
      --user) USER_ID=$2; shift 2 ;;
      --owner) OWNER=$2; shift 2 ;;
      --api|--web) [[ -z $OWN || $OWN == "${1#--}" ]] || die "--api or --web, not both"
        OWN=${1#--}; shift ;;
      --egress-namespace) EGRESS=$2; shift 2 ;;
      --user-secrets-namespace) USERS_NS=$2; shift 2 ;;
      --api-namespace) API_NS=$2; shift 2 ;;
      --web-namespace) WEB_NS=$2; shift 2 ;;
      *) REST+=("$1"); shift ;;
    esac
  done
}

cmd=${1:-}; shift || true
REST=()
env_args "$@"
set -- "${REST[@]+"${REST[@]}"}"
# A user's id (a lowercase UUID, as in the chart's users list): it is a path segment in the store.
[[ -z $USER_ID || $USER_ID =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] \
  || die "--user: a lowercase UUID (the id in the chart's users list)"
[[ -z $USER_ID || -z $OWN ]] || die "--user or --$OWN, not both"

case $cmd in
init)
  connect
  [[ $(health | jq -r .initialized) == false ]] || die "already initialised (keys in $DIR?)"
  [[ ! -e $UNSEAL ]] || die "$UNSEAL exists: refusing to overwrite it"
  mkdir -p "$DIR"
  echo '{"secret_shares":1,"secret_threshold":1}' | api PUT sys/init > "$work/init.json"
  jq -j '.keys_base64[0]' "$work/init.json" > "$UNSEAL"
  printf 'X-Vault-Token: %s\n' "$(jq -r .root_token "$work/init.json")" > "$ROOT"
  rm -f "$work/init.json"
  echo "initialised; unseal key: $UNSEAL, root token: $ROOT (mode 600, not printed). Back them up."
  "$0" unseal
  ;;
unseal)
  [[ -s $UNSEAL ]] || die "no unseal key at $UNSEAL"
  connect
  [[ $(health | jq -r .sealed) == true ]] || { echo "already unsealed"; exit 0; }
  jq -n --rawfile k "$UNSEAL" '{key: $k}' | api PUT sys/unseal | jq -r 'if .sealed then "still sealed" else "unsealed" end'
  ;;
setup)
  [[ -n $ENV && -n $EGRESS ]] || die "usage: setup --env E --egress-namespace NS"
  [[ $ENV =~ ^[a-z0-9-]+$ ]] || die "--env: lowercase letters, digits and dashes only"
  [[ -s $ROOT ]] || die "no root token at $ROOT"
  connect
  mounts=$(api GET sys/mounts "$ROOT")
  if [[ $(jq -r --arg m "$MOUNT/" '.data[$m] // empty | .type' <<<"$mounts") == "" ]]; then
    echo '{"type":"kv","options":{"version":"2"}}' | api POST "sys/mounts/$MOUNT" "$ROOT" >/dev/null
    echo "enabled the KV engine at $MOUNT/"
  fi
  if [[ $(api GET sys/auth "$ROOT" | jq -r '.data["kubernetes/"] // empty | .type') == "" ]]; then
    echo '{"type":"kubernetes"}' | api POST sys/auth/kubernetes "$ROOT" >/dev/null
    echo "enabled the Kubernetes auth method"
  fi
  if [[ $(jq -r --arg m "$TRANSIT/" '.data[$m] // empty | .type' <<<"$mounts") == "" ]]; then
    echo '{"type":"transit"}' | api POST "sys/mounts/$TRANSIT" "$ROOT" >/dev/null
    echo "enabled the Transit engine at $TRANSIT/"
  fi
  # In the cluster, the store checks tokens with its own ServiceAccount and CA (server.authDelegator).
  echo '{"kubernetes_host":"https://kubernetes.default.svc"}' | api POST auth/kubernetes/config "$ROOT" >/dev/null
  # The environment's values, one level down (+: a single path segment): not the users' (E/users/ID/KEY).
  jq -n --arg p "path \"$MOUNT/data/$ENV/+\" { capabilities = [\"read\"] }" '{policy: $p}' \
    | api PUT "sys/policies/acl/angband-$ENV-read" "$ROOT" >/dev/null
  # The users' personal values, read in their own namespace (phase 8, step 5b), and nothing else.
  jq -n --arg p "path \"$MOUNT/data/$ENV/users/*\" { capabilities = [\"read\"] }" '{policy: $p}' \
    | api PUT "sys/policies/acl/angband-$ENV-read-users" "$ROOT" >/dev/null
  jq -n --arg sa "$ROLE_SA" --arg ns "$USERS_NS" --arg pol "angband-$ENV-read-users" --arg aud "$AUDIENCE" \
    '{bound_service_account_names: [$sa], bound_service_account_namespaces: [$ns], audience: $aud,
      token_policies: [$pol], token_ttl: "10m", token_max_ttl: "10m"}' \
    | api POST "auth/kubernetes/role/angband-$ENV-users" "$ROOT" >/dev/null
  # angband-api writes and deletes the users' values, and reads when they were written (the metadata), not what they
  # are. +: one path segment each, the user's id and the key: not the environment's values, nor a list of the users.
  # It reads its own values, under E/api/, which no other role reads.
  # And it imports an onboarded organization's App key (step 14e of plans/several-organizations.md), and deletes it once
  # the organization is removed. Only github-app-<env>_*: not the environment's first key, nor another environment's.
  # It never reads a key nor signs, and the parameters keep a key from becoming exportable. A rule on a prefix can't
  # leave out import_version (+ is a whole segment, * only ends a path); who may delete and import could do as much.
  jq -n --arg p "path \"$MOUNT/data/$ENV/users/+/+\" { capabilities = [\"create\", \"update\"] }
path \"$MOUNT/metadata/$ENV/users/+/+\" { capabilities = [\"read\", \"delete\"] }
path \"$MOUNT/data/$ENV/api/+\" { capabilities = [\"read\"] }
path \"$TRANSIT/wrapping_key\" { capabilities = [\"read\"] }
path \"$TRANSIT/keys/github-app-${ENV}_*\" {
  capabilities = [\"update\", \"delete\"]
  allowed_parameters = {
    \"ciphertext\" = [], \"type\" = [], \"hash_function\" = [],
    \"exportable\" = [false], \"allow_plaintext_backup\" = [false], \"deletion_allowed\" = [true]
  }
}" '{policy: $p}' \
    | api PUT "sys/policies/acl/angband-$ENV-api" "$ROOT" >/dev/null
  jq -n --arg sa "$API_SA" --arg ns "$API_NS" --arg pol "angband-$ENV-api" --arg aud "$AUDIENCE" \
    '{bound_service_account_names: [$sa], bound_service_account_namespaces: [$ns], audience: $aud,
      token_policies: [$pol], token_ttl: "10m", token_max_ttl: "10m"}' \
    | api POST "auth/kubernetes/role/angband-$ENV-api" "$ROOT" >/dev/null
  # The web UI's own (its database's password), read in its namespace, and nothing else (phase 8, step 8d).
  jq -n --arg p "path \"$MOUNT/data/$ENV/web/+\" { capabilities = [\"read\"] }" '{policy: $p}' \
    | api PUT "sys/policies/acl/angband-$ENV-read-web" "$ROOT" >/dev/null
  jq -n --arg sa "$ROLE_SA" --arg ns "$WEB_NS" --arg pol "angband-$ENV-read-web" --arg aud "$AUDIENCE" \
    '{bound_service_account_names: [$sa], bound_service_account_namespaces: [$ns], audience: $aud,
      token_policies: [$pol], token_ttl: "10m", token_max_ttl: "10m"}' \
    | api POST "auth/kubernetes/role/angband-$ENV-web" "$ROOT" >/dev/null
  jq -n --arg p "path \"$MOUNT/data/$ENV/*\" { capabilities = [\"create\", \"update\"] }
path \"$MOUNT/metadata/$ENV/*\" { capabilities = [\"list\", \"delete\"] }
path \"$MOUNT/metadata/$ENV\" { capabilities = [\"list\"] }
path \"$TRANSIT/wrapping_key\" { capabilities = [\"read\"] }
path \"$TRANSIT/keys/github-app-$ENV\" { capabilities = [\"read\"] }
path \"$TRANSIT/keys/github-app-$ENV/import\" { capabilities = [\"update\"] }
path \"$TRANSIT/keys/github-app-$ENV/import_version\" { capabilities = [\"update\"] }
path \"$TRANSIT/keys/github-app-${ENV}_*\" { capabilities = [\"read\", \"update\"] }" '{policy: $p}' \
    | api PUT "sys/policies/acl/angband-$ENV-write" "$ROOT" >/dev/null
  # angband-authz signs with the App keys and reads their public halves (the fingerprint it logs); nothing else. The
  # other organizations' keys are github-app-<env>_<owner>: no environment's name holds _, so the glob reaches no
  # other environment's key (decision 9).
  jq -n --arg p "path \"$TRANSIT/sign/github-app-$ENV/sha2-256\" { capabilities = [\"update\"] }
path \"$TRANSIT/keys/github-app-$ENV\" { capabilities = [\"read\"] }
path \"$TRANSIT/sign/github-app-${ENV}_*\" { capabilities = [\"update\"] }
path \"$TRANSIT/keys/github-app-${ENV}_*\" { capabilities = [\"read\"] }" '{policy: $p}' \
    | api PUT "sys/policies/acl/angband-$ENV-sign" "$ROOT" >/dev/null
  jq -n --arg sa "$AUTHZ_SA" --arg ns "$EGRESS" --arg pol "angband-$ENV-sign" --arg aud "$AUDIENCE" \
    '{bound_service_account_names: [$sa], bound_service_account_namespaces: [$ns], audience: $aud,
      token_policies: [$pol], token_ttl: "10m", token_max_ttl: "10m"}' \
    | api POST "auth/kubernetes/role/angband-$ENV-authz" "$ROOT" >/dev/null
  jq -n --arg sa "$ROLE_SA" --arg ns "$EGRESS" --arg pol "angband-$ENV-read" --arg aud "$AUDIENCE" \
    '{bound_service_account_names: [$sa], bound_service_account_namespaces: [$ns], audience: $aud,
      token_policies: [$pol], token_ttl: "10m", token_max_ttl: "10m"}' \
    | api POST "auth/kubernetes/role/angband-$ENV" "$ROOT" >/dev/null
  echo "policies angband-$ENV-read, -read-users, -read-web, -api, -write and -sign; role angband-$ENV: $EGRESS/$ROLE_SA, read-only;" \
    "role angband-$ENV-users: $USERS_NS/$ROLE_SA, reads $MOUNT/$ENV/users/ only;" \
    "role angband-$ENV-api: $API_NS/$API_SA, writes $MOUNT/$ENV/users/, reads $MOUNT/$ENV/api/ only, imports and deletes $TRANSIT/keys/github-app-${ENV}_*;" \
    "role angband-$ENV-web: $WEB_NS/$ROLE_SA, reads $MOUNT/$ENV/web/ only;" \
    "role angband-$ENV-authz: $EGRESS/$AUTHZ_SA, signs with $TRANSIT/keys/github-app-$ENV and github-app-${ENV}_*; audience $AUDIENCE"
  # A writer token for `put` (renewed by each use; 31 days without use and it expires: run setup again).
  w=$(writer "$ENV")
  if [[ ! -s $w ]] || ! api GET auth/token/lookup-self "$w" >/dev/null 2>&1; then
    jq -n --arg pol "angband-$ENV-write" '{policies: [$pol], period: "744h", no_parent: true, display_name: "angband-writer"}' \
      | api POST auth/token/create-orphan "$ROOT" | jq -r '"X-Vault-Token: " + .auth.client_token' > "$w"
    echo "writer token: $w (mode 600, not printed)"
  fi
  ;;
setup-user)
  [[ -n $ENV && -n $USER_ID ]] || die "usage: setup-user --env E --user ID"
  [[ -s $ROOT ]] || die "no root token at $ROOT"
  connect
  # Only this user's values: write, list and delete under angband/E/users/ID/, nothing else (not even reading them
  # back: a value goes in, never out).
  pol=angband-$ENV-user-$USER_ID
  jq -n --arg p "path \"$MOUNT/data/$ENV/users/$USER_ID/*\" { capabilities = [\"create\", \"update\"] }
path \"$MOUNT/metadata/$ENV/users/$USER_ID/*\" { capabilities = [\"list\", \"delete\"] }
path \"$MOUNT/metadata/$ENV/users/$USER_ID\" { capabilities = [\"list\"] }" '{policy: $p}' \
    | api PUT "sys/policies/acl/$pol" "$ROOT" >/dev/null
  echo "policy $pol: writes $MOUNT/$ENV/users/$USER_ID/* only"
  w=$(user_writer "$ENV" "$USER_ID")
  if [[ ! -s $w ]] || ! api GET auth/token/lookup-self "$w" >/dev/null 2>&1; then
    jq -n --arg pol "$pol" '{policies: [$pol], period: "744h", no_parent: true, display_name: "angband-user"}' \
      | api POST auth/token/create-orphan "$ROOT" | jq -r '"X-Vault-Token: " + .auth.client_token' > "$w"
    echo "the user's token: $w (mode 600, not printed). Hand it to them, to the same path on their machine; they then"
    echo "  scripts/store.sh put --env $ENV --user $USER_ID KEY -"
  fi
  ;;
put)
  [[ -n $ENV && $# == 2 ]] || die "usage: put --env E [--user ID | --api | --web] KEY FILE"
  key=$1 file=$2
  [[ $key =~ ^[A-Z][A-Z0-9_]*$ ]] || die "KEY: upper case, digits and _ only"
  if [[ $file == - ]]; then
    # Pasted or piped, the value only ever goes to a file in our own temporary directory (mode 600, removed on exit):
    # never a command line, the shell's history or the terminal.
    if [[ -t 0 ]]; then
      IFS= read -rs -p "$key (not shown): " value; echo >&2
    else
      value=$(cat)
    fi
    printf %s "$value" > "$work/value"; unset value; file=$work/value
  fi
  [[ -s $file ]] || die "$file is empty or missing"
  target
  connect
  v=$(jq -n --rawfile v "$file" '{data: {value: $v}}' | api POST "$MOUNT/data/$PREFIX/$key" "$W" | jq -r .data.version)
  echo '{}' | api POST auth/token/renew-self "$W" >/dev/null
  echo "$PREFIX/$key: version $v"
  ;;
delete)
  [[ -n $ENV && $# == 1 ]] || die "usage: delete --env E [--user ID | --api | --web] KEY"
  key=$1
  [[ $key =~ ^[A-Z][A-Z0-9_]*$ ]] || die "KEY: upper case, digits and _ only"
  target
  connect
  api LIST "$MOUNT/metadata/$PREFIX" "$W" 2>/dev/null | jq -e --arg k "$key" '.data.keys | index($k)' >/dev/null \
    || die "$PREFIX/$key: not found"
  api DELETE "$MOUNT/metadata/$PREFIX/$key" "$W" >/dev/null
  echo '{}' | api POST auth/token/renew-self "$W" >/dev/null
  echo "$PREFIX/$key: deleted, with all its versions"
  ;;
delete-app-key)
  [[ -n $ENV && -n $OWNER && $# == 0 ]] || die "usage: delete-app-key --env E --owner O"
  [[ $OWNER =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$ ]] || die "--owner $OWNER: not a GitHub login"
  [[ -s $ROOT ]] || die "no root token in $DIR"
  key=github-app-${ENV}_$(tr '[:upper:]' '[:lower:]' <<<"$OWNER")
  name=$(tr '[:upper:]' '[:lower:]' <<<"$OWNER")
  if kubectl get githubinstallation "$name" >/dev/null 2>&1; then die "the GitHubInstallation $name still names it: delete it first"; fi
  connect
  api GET "$TRANSIT/keys/$key" "$ROOT" >/dev/null 2>&1 || die "$TRANSIT/keys/$key: not found"
  echo '{"deletion_allowed": true}' | api POST "$TRANSIT/keys/$key/config" "$ROOT" >/dev/null
  api DELETE "$TRANSIT/keys/$key" "$ROOT" >/dev/null
  echo "$TRANSIT/keys/$key: deleted, with all its versions"
  ;;
import-app-key)
  [[ -n $ENV && $# == 1 ]] || die "usage: import-app-key --env E [--owner O] FILE"
  file=$1
  [[ -s $file ]] || die "$file is empty or missing"
  need go
  w=$(writer "$ENV"); [[ -s $w ]] || die "no writer token for $ENV: run setup"
  key=github-app-$ENV
  if [[ -n $OWNER ]]; then
    [[ $OWNER =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$ ]] || die "--owner $OWNER: not a GitHub login"
    key=github-app-${ENV}_$(tr '[:upper:]' '[:lower:]' <<<"$OWNER")
  fi
  connect
  api GET "$TRANSIT/wrapping_key" "$w" | jq -r .data.public_key > "$work/wrapping.pem"
  # The key is wrapped here, in memory, for the store only: the ciphertext goes to the store through a pipe.
  abs=$(realpath "$file")
  (cd "$(dirname "$0")/.." && go run ./cmd/angband-transit-wrap "$work/wrapping.pem" "$abs") \
    > "$work/ct" 2> "$work/info" || die "wrapping failed: $(cat "$work/info")"
  read -r type fp < "$work/info"
  if existing=$(api GET "$TRANSIT/keys/$key" "$w" 2>/dev/null); then
    [[ $(jq -r .data.type <<<"$existing") == "$type" ]] || die "$key is $(jq -r .data.type <<<"$existing"), this key is $type"
    jq -n --rawfile c "$work/ct" '{ciphertext: $c}' | api POST "$TRANSIT/keys/$key/import_version" "$w" >/dev/null
    what="a new version"
  else
    jq -n --rawfile c "$work/ct" --arg t "$type" \
      '{ciphertext: $c, type: $t, hash_function: "SHA256", exportable: false, allow_plaintext_backup: false}' \
      | api POST "$TRANSIT/keys/$key/import" "$w" >/dev/null
    what="a new key"
  fi
  rm -f "$work/ct"
  v=$(api GET "$TRANSIT/keys/$key" "$w" | jq -r .data.latest_version)
  echo '{}' | api POST auth/token/renew-self "$w" >/dev/null
  echo "$TRANSIT/keys/$key: $what, version $v ($type, fingerprint $fp: angband-authz logs it as \"key\" with each App token)"
  ;;
status)
  connect
  health | jq -r '"initialized \(.initialized), sealed \(.sealed), version \(.version)"'
  if [[ -n $ENV ]]; then
    target
    echo "keys in $MOUNT/$PREFIX/: $(api LIST "$MOUNT/metadata/$PREFIX" "$W" 2>/dev/null | jq -r '.data.keys | join(" ")' || echo none)"
  fi
  ;;
*) sed -n '2,38p' "$0" >&2; exit 2 ;;
esac
