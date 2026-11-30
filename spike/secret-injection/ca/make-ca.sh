#!/usr/bin/env bash
# Creates the spike CA and the certificate the egress gateway uses to decrypt agent HTTPS.
# Outputs (ignored by git): angband-ca.{key,crt}, angband-mitm.{key,crt}, angband-mitm-chain.crt
# Idempotent: it keeps the existing CA unless you pass --force.
set -euo pipefail
cd "$(dirname "$0")"

HOSTS=(github.com api.github.com httpbin.org expired.badssl.com api.anthropic.com)
DAYS=90

if [[ "${1:-}" == "--force" ]]; then rm -f angband-ca.* angband-mitm.* angband-mitm-chain.crt; fi

if [[ ! -f angband-ca.key ]]; then
  openssl ecparam -name prime256v1 -genkey -noout -out angband-ca.key
  openssl req -x509 -new -key angband-ca.key -sha256 -days "$DAYS" \
    -subj "/CN=Angband Spike CA" \
    -addext "basicConstraints=critical,CA:TRUE,pathlen:0" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" \
    -out angband-ca.crt
  echo "created CA angband-ca.crt"
fi

SAN=$(printf 'DNS:%s,' "${HOSTS[@]}"); SAN=${SAN%,}
openssl ecparam -name prime256v1 -genkey -noout -out angband-mitm.key
openssl req -new -key angband-mitm.key -subj "/CN=angband-egress" -out angband-mitm.csr
openssl x509 -req -in angband-mitm.csr -CA angband-ca.crt -CAkey angband-ca.key -CAcreateserial \
  -days "$DAYS" -sha256 -out angband-mitm.crt \
  -extfile <(printf 'basicConstraints=CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\nsubjectAltName=%s\n' "$SAN")
rm -f angband-mitm.csr
cat angband-mitm.crt angband-ca.crt > angband-mitm-chain.crt
chmod 600 angband-ca.key angband-mitm.key

openssl verify -CAfile angband-ca.crt angband-mitm.crt
openssl x509 -in angband-mitm.crt -noout -ext subjectAltName
