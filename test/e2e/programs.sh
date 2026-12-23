#!/usr/bin/env bash
# The Go images' programs, compiled once for the e2e tests (CI): six Dockerfiles each compiling every dependency,
# side by side on four CPUs, took 7 minutes; one go build shares the work. Each program is built by its Dockerfile's
# own go build line, read from it, so the flags (CGO_ENABLED=0, -trimpath, -ldflags) can't drift from the release's:
# only the output moves, from /out/ to $1/out/. test/e2e/docker-bake.hcl then puts that directory in place of the
# Dockerfiles' build stage (PROGRAMS): the images' final stage is the release's.
#   test/e2e/programs.sh .scratch/e2e-programs
set -euo pipefail
dir=${1:?usage: $0 <directory>}
mkdir -p "$dir/out"
dir=$(cd "$dir" && pwd)
TARGETOS=linux
TARGETARCH=$(go env GOARCH)
for name in api authz cache controller fake-upstream users; do
  f=images/angband-$name/Dockerfile
  line=$(sed -n 's/^RUN \(CGO_ENABLED=0 .* go build .* -o \/out\/angband-'"$name"' .*\)$/\1/p' "$f")
  [[ $(grep -c . <<<"$line") == 1 ]] || { echo "$f: no single 'RUN CGO_ENABLED=0 … go build … -o /out/angband-$name' line" >&2; exit 1; }
  grep -q '^FROM .* AS build$' "$f" || { echo "$f: its build stage isn't named build" >&2; exit 1; }
  REVISION=$(sed -n '/ AS build$/,/^FROM /s/^ARG REVISION=//p' "$f")   # angband-api's version: its build stage's default
  REVISION=${REVISION:-dev}
  line=${line//\/out\//$dir/out/}
  echo "angband-$name: $line"
  TARGETOS=$TARGETOS TARGETARCH=$TARGETARCH REVISION=$REVISION bash -c "$line"
done
