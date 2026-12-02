#!/usr/bin/env bash
# Writes the kubeconfig the CA rotation cron job runs with (deploy/cert-manager/README.md): the current context's
# cluster, and the token of the ServiceAccount angband-rotate-ca (deploy/cert-manager/rotate-ca-rbac.yaml).
# Run it with your admin kubeconfig. The token goes straight into the file (mode 600): never on a command line,
# never printed. Usage: scripts/rotate-ca-kubeconfig.sh [output file, default ~/.kube/angband-rotate-ca]
set -euo pipefail
out=${1:-$HOME/.kube/angband-rotate-ca}
ctx=$(kubectl config current-context)
cluster=$(kubectl config view --minify -o jsonpath='{.contexts[0].context.cluster}')
server=$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')
ca=$(kubectl config view --minify --raw -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')
if [[ -z $ca ]]; then
  caf=$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.certificate-authority}')
  [[ -n $caf ]] || { echo "the current cluster has no CA data or file" >&2; exit 1; }
  ca=$(base64 < "$caf" | tr -d '\n')
fi
token=$(kubectl -n cert-manager get secret angband-rotate-ca-token -o jsonpath='{.data.token}' | base64 -d)
[[ -n $token ]] || { echo "no token yet in cert-manager/angband-rotate-ca-token (apply rotate-ca-rbac.yaml first)" >&2; exit 1; }
mkdir -p "$(dirname "$out")"
umask 077
cat > "$out" <<KUBECONFIG
apiVersion: v1
kind: Config
clusters:
- name: $cluster
  cluster: {server: "$server", certificate-authority-data: "$ca"}
users:
- name: angband-rotate-ca
  user: {token: "$token"}
contexts:
- name: angband-rotate-ca@$ctx
  context: {cluster: $cluster, user: angband-rotate-ca}
current-context: angband-rotate-ca@$ctx
KUBECONFIG
chmod 600 "$out"
echo "wrote $out (context angband-rotate-ca@$ctx, server $server)"
echo "check: KUBECONFIG=$out kubectl auth can-i get secrets -n cert-manager   # must say no"
