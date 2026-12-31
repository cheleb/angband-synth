#!/usr/bin/env bash
# The end-to-end tests' cluster, stage 1 (phase 5): a kind cluster with everything Angband needs, installed the
# documented way (deploy/*/README.md), every provider faked (cmd/angband-fake-upstream). The same script runs in CI
# and on a laptop, and can run again: it carries on where it stopped.
#
#   test/e2e/setup.sh            create (or complete) the cluster angband-e2e
#   test/e2e/setup.sh delete     delete it
#
# It only ever talks to the kind cluster it created: KUBECONFIG is its own file, and every step checks the context.
# Nothing here is a real credential: the PAT, the API key and the App key are made up per cluster (E2E_DIR/creds,
# mode 600), and the fake accepts exactly them.
set -euo pipefail
cd "$(dirname "$0")/../.."
ROOT=$PWD
CLUSTER=${E2E_CLUSTER:-angband-e2e}
E2E_DIR=${E2E_DIR:-$ROOT/.scratch/e2e}
export KUBECONFIG=$E2E_DIR/kubeconfig
CREDS=$E2E_DIR/creds
NS=angband-agents EGRESS=angband-egress FAKE_NS=angband-e2e-upstream API_NS=angband-api PERSONAL_NS=angband-user-secrets WEB_NS=angband-web
# The users' ids and namespaces (phase 7g): angband-users makes the namespaces (phase 8, step 5a).
USER_IDS=()
while IFS= read -r id; do [ -n "$id" ] && USER_IDS+=("$id"); done < <(yq '.users[].id' deploy/values/e2e.yaml)
DAN_ID=da400000-0000-4000-8000-000000000004   # = danID in the tests
# Pinned like the READMEs.
CERT_MANAGER=v1.21.3 TRUST_MANAGER=v0.26.0 OPENBAO=0.30.8 ESO=2.15.0

step() { printf '\n== %s\n' "$*"; }
mkdir -p "$E2E_DIR"; chmod 700 "$E2E_DIR"

if [[ ${1:-} == delete ]]; then
  kind delete cluster --name "$CLUSTER"
  rm -rf "$E2E_DIR"
  exit 0
fi

step "kind cluster $CLUSTER"
kind get clusters 2>/dev/null | grep -qx "$CLUSTER" || kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" --config test/e2e/kind.yaml --wait 120s
[[ $(kubectl config current-context) == "kind-$CLUSTER" ]] || { echo "not the e2e cluster: refusing" >&2; exit 1; }
API_IP=$(kubectl get endpointslice -n default -l kubernetes.io/service-name=kubernetes -o jsonpath='{.items[0].endpoints[0].addresses[0]}')
ISSUER=$(kubectl get --raw /.well-known/openid-configuration | jq -r .issuer)

step "images"
TAG=e2e
BROKEN="angband-e2e-agent-broken-contract:$TAG angband-e2e-agent-broken-version:$TAG angband-e2e-agent-broken-trust:$TAG"
HARNESSES="angband-e2e-agent-harness-antigravity:$TAG angband-e2e-agent-harness-both:$TAG angband-e2e-agent-version-1:$TAG"   # T166
if [[ ${E2E_PREBUILT:-} == 1 ]]; then
  # CI builds the images before this script, with a build cache kept between runs (.github/workflows/ci.yml).
  docker image inspect angband-authz:$TAG angband-cache:$TAG angband-controller:$TAG angband-users:$TAG angband-api:$TAG angband-web:$TAG angband-fake-upstream:$TAG angband-e2e-agent:$TAG $BROKEN $HARNESSES >/dev/null
else
  # The web UI is compiled here, not in its image: a JDK, sbt and bun (web/README.md).
  make web-content
  docker build -q -f images/angband-web/Dockerfile -t angband-web:$TAG web/target/image >/dev/null
  # In parallel (the CI time budget: decision 10); each build's failure still stops the script.
  docker build -q -f images/angband-authz/Dockerfile -t angband-authz:$TAG . >/dev/null & b1=$!
  docker build -q -f images/angband-fake-upstream/Dockerfile -t angband-fake-upstream:$TAG . >/dev/null & b2=$!
  docker build -q -f images/angband-cache/Dockerfile -t angband-cache:$TAG . >/dev/null & b4=$!
  docker build -q -f images/angband-controller/Dockerfile -t angband-controller:$TAG . >/dev/null & b5=$!
  docker build -q -f images/angband-api/Dockerfile -t angband-api:$TAG . >/dev/null & b7=$!
  docker build -q -f images/angband-users/Dockerfile -t angband-users:$TAG . >/dev/null & b8=$!
  docker build -q --target e2e -t angband-e2e-agent:$TAG images/angband-e2e-agent >/dev/null & b3=$!
  wait $b1 && wait $b2 && wait $b3 && wait $b4 && wait $b5 && wait $b7 && wait $b8
  # The broken agents (angband check's negative controls): small layers on the e2e target, built after it.
  for b in contract version trust; do docker build -q --target "broken-$b" -t "angband-e2e-agent-broken-$b:$TAG" images/angband-e2e-agent >/dev/null; done
  for h in harness-antigravity harness-both version-1; do docker build -q --target "$h" -t "angband-e2e-agent-$h:$TAG" images/angband-e2e-agent >/dev/null; done
fi
# A JDK (TestJavaTrust: Java's trust of the gateway), pinned by its multi-arch digest; Renovate bumps it.
JDK=eclipse-temurin:21-jdk@sha256:c861c938f5ca89b5f2c22ac53d1dc270a1b029bace4fbccb6aa7966d569656d0
# Built FROM it, not tagged: a pulled multi-arch image keeps its index, and kind load then looks for every platform's
# layers ("content digest … not found", CI's Docker); a build holds this machine's platform only.
docker image inspect angband-e2e-jdk:$TAG >/dev/null 2>&1 || echo "FROM $JDK" | docker build -q -t angband-e2e-jdk:$TAG - >/dev/null
docker tag angband-e2e-agent-harness-antigravity:$TAG angband-e2e-agent-antigravity:$TAG   # the harness antigravity's (T161)
docker tag angband-e2e-agent-harness-both:$TAG angband-e2e-agent-added:$TAG   # an image no values name, which T168 adds
kind load docker-image --name "$CLUSTER" angband-authz:$TAG angband-cache:$TAG angband-controller:$TAG angband-users:$TAG angband-api:$TAG angband-web:$TAG angband-fake-upstream:$TAG angband-e2e-agent:$TAG angband-e2e-agent-antigravity:$TAG angband-e2e-agent-added:$TAG $BROKEN $HARNESSES angband-e2e-jdk:$TAG

step "made-up credentials ($CREDS)"
mkdir -p "$CREDS"; chmod 700 "$CREDS"
rnd() { LC_ALL=C tr -dc 'A-Za-z0-9' < /dev/urandom 2>/dev/null | head -c "$1"; }
[[ -s $CREDS/github-token ]] || { umask 077; printf 'ghp_%s' "$(rnd 36)" > "$CREDS/github-token"; }
[[ -s $CREDS/anthropic-api-key ]] || { umask 077; printf 'sk-ant-api03-%s' "$(rnd 64)" > "$CREDS/anthropic-api-key"; }
for who in alice bob; do   # each user's own subscription (personal secrets: plans/phase-7g-users.md, decision 5)
  [[ -s $CREDS/claude-oauth-$who ]] || { umask 077; printf 'sk-ant-oat01-%s' "$(rnd 64)" > "$CREDS/claude-oauth-$who"; }
done
rm -f "$CREDS/claude-oauth"   # the environment's own, before 7g step 3
[[ -s $CREDS/triage-token ]] || { umask 077; printf 'ghp_%s' "$(rnd 36)" > "$CREDS/triage-token"; }   # a triager (T109)
for who in e2e-alice e2e-bob e2e-carol e2e-dan; do   # writers: users, and someone who isn't one (T118, T119, T121)
  [[ -s $CREDS/writer-token-$who ]] || { umask 077; printf 'ghp_%s' "$(rnd 36)" > "$CREDS/writer-token-$who"; }
done
[[ -s $CREDS/mirror-read ]] || { umask 077; printf 'e2e-reader:%s' "$(rnd 32)" > "$CREDS/mirror-read"; }   # the fake manager's account
[[ -s $CREDS/gemini-key ]] || { umask 077; printf 'AIzaE2E%s' "$(rnd 32)" > "$CREDS/gemini-key"; }   # Alice's, for the harness antigravity (T161)
[[ -s $CREDS/oauth-client-secret ]] || { umask 077; printf %s "$(rnd 40)" > "$CREDS/oauth-client-secret"; }   # the OAuth app's (T128)
[[ -s $CREDS/web-db-password ]] || { umask 077; printf %s "$(rnd 40)" > "$CREDS/web-db-password"; }   # the web UI's database's
if [[ ! -s $CREDS/github-app.pem ]]; then
  (umask 077; openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$CREDS/github-app.pem" 2>/dev/null)
fi
openssl pkey -in "$CREDS/github-app.pem" -pubout -out "$CREDS/github-app.pub.pem" 2>/dev/null
# Another organization's App, its own key (step 14a, T145): the fake's org-b installation.
if [[ ! -s $CREDS/github-app-org-b.pem ]]; then
  (umask 077; openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$CREDS/github-app-org-b.pem" 2>/dev/null)
fi
openssl pkey -in "$CREDS/github-app-org-b.pem" -pubout -out "$CREDS/github-app-org-b.pub.pem" 2>/dev/null
# A week's CA: made again when it has less than a day left (the fake's certificates, the gateway's and the API's
# trust of it, all restarted below).
if [[ ! -s $CREDS/test-ca.key ]] || ! openssl x509 -checkend 86400 -noout -in "$CREDS/test-ca.crt" >/dev/null 2>&1; then
  (umask 077; openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 7 \
    -keyout "$CREDS/test-ca.key" -out "$CREDS/test-ca.crt" -subj "/CN=Angband e2e test CA" 2>/dev/null)
fi

step "namespaces"
for n in $NS $EGRESS $API_NS $PERSONAL_NS $WEB_NS $FAKE_NS openbao; do kubectl get ns $n >/dev/null 2>&1 || kubectl create namespace $n; done

step "Istio (deploy/istio/README.md)"
istioctl install -y -f deploy/istio/overlay.yaml

step "cert-manager and trust-manager (deploy/cert-manager/README.md)"
helm upgrade --install cert-manager oci://quay.io/jetstack/charts/cert-manager --version $CERT_MANAGER \
  --namespace cert-manager --create-namespace -f deploy/cert-manager/cert-manager.values.yaml --wait
helm upgrade --install trust-manager oci://quay.io/jetstack/charts/trust-manager --version $TRUST_MANAGER \
  --namespace cert-manager -f deploy/cert-manager/trust-manager.values.yaml --set "app.targetNamespaces={$NS,$EGRESS,$PERSONAL_NS,$API_NS,$WEB_NS}" --wait
kubectl get clusterissuer angband-ca >/dev/null 2>&1 || scripts/rotate-ca.sh init

step "the fake upstream"
kubectl -n $FAKE_NS create secret tls angband-fake-upstream-ca --cert="$CREDS/test-ca.crt" --key="$CREDS/test-ca.key" \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl -n $FAKE_NS create secret generic angband-fake-upstream-creds --from-file=pat="$CREDS/github-token" \
  --from-file=api-key="$CREDS/anthropic-api-key" --from-file=claude-oauth-alice="$CREDS/claude-oauth-alice" --from-file=claude-oauth-bob="$CREDS/claude-oauth-bob" --from-file=gemini-key="$CREDS/gemini-key" --from-file=app-public-key.pem="$CREDS/github-app.pub.pem" \
  --from-file=app-public-key-org-b.pem="$CREDS/github-app-org-b.pub.pem" \
  --from-file=oauth-client-secret="$CREDS/oauth-client-secret" --from-file=mirror-read="$CREDS/mirror-read" --from-file=triage-token="$CREDS/triage-token" \
  --from-file=writer-token-e2e-alice="$CREDS/writer-token-e2e-alice" --from-file=writer-token-e2e-bob="$CREDS/writer-token-e2e-bob" \
  --from-file=writer-token-e2e-carol="$CREDS/writer-token-e2e-carol" --from-file=writer-token-e2e-dan="$CREDS/writer-token-e2e-dan" \
  --dry-run=client -o yaml | kubectl apply -f -
sed "s|__ISSUER__|$ISSUER|" test/e2e/manifests/fake-upstream.yaml | kubectl apply -f -
# Its CA, for the gateway (a Secret: DestinationRule credentialName), angband-authz and angband-api (ConfigMaps).
kubectl -n $EGRESS create secret generic angband-e2e-upstream-ca --from-file=ca.crt="$CREDS/test-ca.crt" --dry-run=client -o yaml | kubectl apply -f -
for n in $EGRESS $API_NS; do
  kubectl -n $n create configmap angband-e2e-upstream-ca --from-file=ca.crt="$CREDS/test-ca.crt" --dry-run=client -o yaml | kubectl apply -f -
done
# The images keep their tag (e2e, pullPolicy Never): an unchanged manifest restarts nothing, so a rebuilt image would
# never run (lesson 20). Restart what this script just built.
kubectl -n $FAKE_NS rollout restart deploy/angband-fake-upstream >/dev/null
# A restarted fake starts its issues again at #1; the controller's runs of a previous fake would name the new issues.
kubectl -n $NS delete jobs,agentgrants -l angband.io/created-by=angband-controller --ignore-not-found >/dev/null 2>&1 || true
kubectl -n $FAKE_NS rollout status deploy/angband-fake-upstream --timeout=120s

step "the secret store (deploy/secret-store/README.md)"
helm repo add openbao https://openbao.github.io/openbao-helm >/dev/null 2>&1 || true
helm repo add external-secrets https://charts.external-secrets.io >/dev/null 2>&1 || true
helm repo update openbao external-secrets >/dev/null
kubectl apply -f deploy/secret-store/store-tls.yaml
kubectl -n openbao wait certificate openbao-tls --for=condition=Ready --timeout=120s
helm upgrade --install openbao openbao/openbao --version $OPENBAO --namespace openbao -f deploy/secret-store/openbao.values.yaml
until [[ $(kubectl -n openbao get pod openbao-0 -o jsonpath='{.status.phase}' 2>/dev/null) == Running ]]; do sleep 2; done
sleep 3
if [[ -s ~/.config/angband-store/kind-$CLUSTER/unseal-key ]]; then scripts/store.sh unseal; else scripts/store.sh init; fi
scripts/store.sh setup --env e2e --egress-namespace $EGRESS
helm upgrade --install external-secrets external-secrets/external-secrets --version $ESO \
  --namespace external-secrets --create-namespace -f deploy/secret-store/external-secrets.values.yaml \
  --set scopedNamespace=$EGRESS --wait
helm upgrade --install external-secrets-users external-secrets/external-secrets --version $ESO \
  --namespace external-secrets -f deploy/secret-store/external-secrets-users.values.yaml --wait
helm upgrade --install external-secrets-web external-secrets/external-secrets --version $ESO \
  --namespace external-secrets -f deploy/secret-store/external-secrets-web.values.yaml --wait
scripts/store.sh put --env e2e GITHUB_TOKEN "$CREDS/github-token"
scripts/store.sh put --env e2e ANTHROPIC_API_KEY "$CREDS/anthropic-api-key"
scripts/store.sh delete --env e2e CLAUDE_OAUTH 2>/dev/null || true   # the environment's own, before 7g step 3
# Personal values: Alice stores hers with her own token (setup-user), Bob's goes in with the environment's writer (an
# admin's); Carol has none. Through stdin, as a person's token goes.
scripts/store.sh setup-user --env e2e --user a11ce000-0000-4000-8000-000000000001
scripts/store.sh put --env e2e --user a11ce000-0000-4000-8000-000000000001 CLAUDE_OAUTH - < "$CREDS/claude-oauth-alice"
scripts/store.sh put --env e2e --user b0b00000-0000-4000-8000-000000000002 CLAUDE_OAUTH - < "$CREDS/claude-oauth-bob"
scripts/store.sh put --env e2e --user a11ce000-0000-4000-8000-000000000001 GEMINI_API_KEY - < "$CREDS/gemini-key"   # nobody else has one
# Dan isn't a user (yet): the tests make him one while everything runs (T123), and his value is here already.
scripts/store.sh put --env e2e --user "$DAN_ID" CLAUDE_OAUTH - < "$CREDS/claude-oauth-bob"
scripts/store.sh put --env e2e E2E_MIRROR_READ "$CREDS/mirror-read"
scripts/store.sh put --env e2e --api GITHUB_OAUTH_CLIENT_SECRET "$CREDS/oauth-client-secret"
scripts/store.sh put --env e2e --web DATABASE_PASSWORD "$CREDS/web-db-password"
scripts/store.sh import-app-key --env e2e "$CREDS/github-app.pem"
scripts/store.sh import-app-key --env e2e --owner org-b "$CREDS/github-app-org-b.pem"   # github-app-e2e_org-b

step "Angband (the chart, with helm: deploy/values/e2e.yaml)"
kubectl apply --server-side -f deploy/crds/
# The first organization (step 17): no longer the catalog's own, but objects, as an operator renders them on OrbStack
# (docs/installation.md, part AA): its GitHubInstallation, with the catalog's Transit key, linked to the
# AnthropicOrganization e2e, with the fake's made-up IDs.
CATALOG_DIR=$E2E_DIR/catalog
mkdir -p "$CATALOG_DIR" && chmod 700 "$CATALOG_DIR"
printf 'GH_APP_CLIENT_ID=Iv1.e2etest\nGH_APP_INSTALLATION_ID=4242\nGH_APP_SIGNER=transit:github-app-e2e\nGH_APP_OWNER=angband-e2e\n' > "$CATALOG_DIR/github-app.env"
printf 'WIF_ORG_ID=e2e-org-0001\nWIF_RULE_ID=fdrl_e2etest0001\nWIF_WORKSPACE_ID=wrkspc_e2etest01\n' > "$CATALOG_DIR/wif_e2e.env"
ANGBAND_CATALOG_DIR=$CATALOG_DIR scripts/render-anthropic-organization.sh e2e | kubectl apply -f - >/dev/null
ANGBAND_CATALOG_DIR=$CATALOG_DIR scripts/render-installation.sh --first --anthropic e2e e2e angband-e2e | kubectl apply -f - >/dev/null
# The chart owns its namespaces (labels included): the shared agents' one, the egress one, the API's. They exist
# already (the store and trust-manager needed them), so mark them for helm to adopt, as ArgoCD does.
for n in $NS $EGRESS $API_NS $PERSONAL_NS $WEB_NS; do
  kubectl label ns $n app.kubernetes.io/managed-by=Helm --overwrite >/dev/null
  kubectl annotate ns $n meta.helm.sh/release-name=angband meta.helm.sh/release-namespace=default --overwrite >/dev/null
done
# The users' namespaces are angband-users' since step 5a; on a cluster set up before, they're still the chart's
# release's: keep, or the upgrade that stops rendering them deletes them (and the workspaces in them).
for id in "${USER_IDS[@]}"; do
  kubectl get ns "angband-u-$id" >/dev/null 2>&1 && kubectl annotate ns "angband-u-$id" helm.sh/resource-policy=keep --overwrite >/dev/null
done
# --force-conflicts: the tests edit the catalog's ConfigMap (their own field manager); the chart takes it back here.
# Two addresses for the API server, the real one last: as on a managed cluster that publishes several (192.0.2.1 is nobody's).
helm upgrade --install angband deploy/charts/angband --namespace default -f deploy/values/e2e.yaml --set cluster.apiServer.ip= --set "cluster.apiServer.ips={192.0.2.1,$API_IP}" --force-conflicts
kubectl -n $EGRESS rollout restart deploy/angband-authz deploy/angband-cache deploy/angband-users >/dev/null
kubectl -n $API_NS rollout restart deploy/angband-api >/dev/null
kubectl -n $WEB_NS rollout restart deploy/angband-web >/dev/null
kubectl -n $NS rollout restart deploy/angband-controller >/dev/null
kubectl -n $EGRESS rollout status deploy/angband-authz --timeout=180s
kubectl -n $EGRESS rollout status deploy/angband-egress-gateway --timeout=180s
kubectl -n $EGRESS rollout status deploy/angband-cache --timeout=180s
kubectl -n $EGRESS rollout status deploy/angband-users --timeout=180s
# Each user's namespace and bindings, then the personal values stored above (Carol has none: not Ready, by design).
kubectl wait users --all --for=condition=Ready --timeout=120s
# The repository the controller watches: its access to it (angband-users, then angband-authz's answer).
kubectl wait repositories.angband.io --all --for=condition=Ready --timeout=120s
# From before step 5b, in the egress namespace: no one reads them any more.
kubectl -n $EGRESS delete externalsecrets -l app.kubernetes.io/managed-by=angband-users --ignore-not-found
kubectl -n $PERSONAL_NS wait externalsecret angband-user-${USER_IDS[0]}-claude-oauth angband-user-${USER_IDS[1]}-claude-oauth --for=condition=Ready --timeout=120s
kubectl -n $NS rollout status deploy/angband-controller --timeout=180s
kubectl -n $API_NS rollout status deploy/angband-api --timeout=180s
kubectl -n angband-ingress rollout status deploy/angband-ingress --timeout=180s
kubectl -n $WEB_NS rollout status deploy/angband-web-db --timeout=180s
kubectl -n $WEB_NS rollout status deploy/angband-web --timeout=300s   # restarted until its database answers
# The users' personal values reach angband-authz as their Secrets appear (a watch): wait until every replica has as many
# as there are Secrets, or the first `up --anthropic personal` is refused.
want=$(kubectl -n $PERSONAL_NS get secrets -o name | grep -c '^secret/angband-user-' || true)
for _ in $(seq 1 60); do
  # A pod of the old rollout may go between the list and its logs: look again.
  pods=$(kubectl -n $EGRESS get pods -l app=angband-authz -o name) || pods=
  ok=${pods:+1}
  for p in $pods; do
    got=$(kubectl -n $EGRESS logs "$p" | jq -nR 'reduce (inputs | fromjson? | select(.msg == "personal secret")) as $l ({}; .[$l.secret] = $l.users) | add // 0') || got=gone   # a line per key
    [[ ${got:-0} == "$want" ]] || ok=
  done
  [[ -n $ok ]] && break; sleep 5
done
[[ -n $ok ]] || { echo "angband-authz hasn't loaded the $want users' personal values" >&2; exit 1; }

step "ready: KUBECONFIG=$KUBECONFIG"
