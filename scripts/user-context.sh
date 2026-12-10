#!/usr/bin/env bash
# A user's own Kubernetes identity and kubeconfig (plans/phase-7g-users.md, step 6; docs/guide/14-users.md): a
# ServiceAccount in angband-users, and a kubeconfig whose context is the user's namespace, with a token of that
# ServiceAccount. The values' users entry names it: kube: {user: "system:serviceaccount:angband-users:<name>"}.
#
#   scripts/user-context.sh <name> <id> [--duration 720h] [--out <file>]
#
# Run it as a cluster admin, in the cluster's admin context. Run it again to renew the token (it expires: --duration,
# within what the API server allows). The kubeconfig holds the token only: no admin credential. Default file:
# ~/.kube/angband-<name>.
#
# Why angband-users: no one but an admin creates pods there. In an agents' namespace, anyone allowed to create pods or
# Jobs there (angband-controller, in the shared one and the users') could run a pod as this ServiceAccount, and act as
# the user.
set -euo pipefail

die() { echo "user-context: $*" >&2; exit 1; }
[[ $# -ge 2 ]] || die "usage: $0 <name> <id> [--duration 720h] [--out <file>]"
name=$1 id=$2; shift 2
duration=720h out=$HOME/.kube/angband-$name
while [[ $# -gt 0 ]]; do
  case $1 in
    --duration) duration=${2:?}; shift 2 ;;
    --out) out=${2:?}; shift 2 ;;
    *) die "unknown argument $1" ;;
  esac
done
[[ $name =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || die "$name: not a ServiceAccount name (lowercase, digits, -)"
[[ $id =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] || die "$id: not a user id (a lowercase UUID)"

sa_ns=angband-users
ns=angband-u-$id
# The user's namespace is the chart's (the values' users), with their id on it: else this context leads nowhere.
owner=$(kubectl get namespace "$ns" -o jsonpath='{.metadata.labels.angband\.io/user}' 2>/dev/null) ||
  die "no namespace $ns: add the user to the values' users and sync first"
[[ $owner == "$id" ]] || die "namespace $ns is labelled for user '$owner', not $id"

kubectl get namespace $sa_ns >/dev/null 2>&1 || kubectl create namespace $sa_ns >/dev/null
kubectl -n $sa_ns get serviceaccount "$name" >/dev/null 2>&1 || kubectl -n $sa_ns create serviceaccount "$name" >/dev/null
token=$(kubectl -n $sa_ns create token "$name" --duration "$duration")

# The cluster as the admin context sees it: its server and CA, nothing of the admin's own credentials.
server=$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')
ca=$(kubectl config view --raw --minify -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')
[[ -n $server && -n $ca ]] || die "the current context has no server or embedded CA (certificate-authority-data)"

mkdir -p "$(dirname "$out")"
(umask 077; cat > "$out" <<EOF
apiVersion: v1
kind: Config
clusters:
- name: angband
  cluster: {server: $server, certificate-authority-data: $ca}
users:
- name: $name
  user: {token: $token}
contexts:
- name: angband-$name
  context: {cluster: angband, user: $name, namespace: $ns}
current-context: angband-$name
EOF
)
echo "wrote $out (context angband-$name, namespace $ns, ServiceAccount $sa_ns/$name, token for $duration)"
echo "use it:   export KUBECONFIG=$out"
echo "check it: KUBECONFIG=$out kubectl auth whoami; KUBECONFIG=$out kubectl auth can-i list pods"
