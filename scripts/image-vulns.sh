#!/usr/bin/env bash
# Known vulnerabilities in a container image, its system packages and jars, read by osv-scanner (it sends their names and
# versions to osv.dev). Fails on those a newer version fixes: a new base image, or a dependency to raise. Those nobody
# has fixed yet are counted, not failed on: there is nothing to do here but wait.
# The Java runtime isn't covered: no advisory names its package. Renovate follows the base image.
#
#   scripts/image-vulns.sh ghcr.io/cheleb/angband-web:dev
set -euo pipefail
image=${1:?usage: image-vulns.sh IMAGE}
command -v osv-scanner >/dev/null || { echo "image-vulns: needs osv-scanner" >&2; exit 2; }
out=$(mktemp -d); trap 'rm -rf "$out"' EXIT
code=0
osv-scanner scan image --format json --all-packages "$image" > "$out/osv.json" 2> "$out/log" || code=$?
# 1: vulnerabilities found. Anything else isn't an answer.
[[ $code -le 1 ]] || { cat "$out/log" >&2; echo "image-vulns: osv-scanner failed ($code)" >&2; exit 2; }
# One line per package and vulnerability: fixed or not, for this package in this distribution.
jq -r '[.results[].packages[]] | if length == 0 then error("no package read in the image") else .[] end
  | .package as $p | (.vulnerabilities // [])[]
  | ([.affected[] | select(.package.name == $p.name and .package.ecosystem == $p.ecosystem)
      | .ranges[]?.events[]?.fixed // empty] | unique | join(" ")) as $fixed
  | [if $fixed == "" then "waiting" else "fixable" end, .id, $p.name, $p.version, $fixed] | @tsv' "$out/osv.json" | sort -u > "$out/list"
waiting=$(grep -c '^waiting' "$out/list" || true)
echo "$image: $(jq '[.results[].packages[]] | length' "$out/osv.json") packages; $waiting vulnerabilities without a fix yet"
if grep '^fixable' "$out/list" | awk -F'\t' '{printf "  %s  %s %s, fixed in %s\n", $2, $3, $4, $5}' | grep .; then
  echo "image-vulns: a newer version fixes these" >&2; exit 1
fi
