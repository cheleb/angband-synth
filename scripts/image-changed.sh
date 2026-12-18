#!/usr/bin/env bash
# Whether one of our images must be built: reads changed files (paths from the repository root, one per line) on
# stdin, prints true or false. An image's inputs are go.mod, go.sum, its images/angband-<image>/ folder, and the
# directories of the module's own packages its command is built from (go list -deps, at the checked-out commit):
# a change to a package it doesn't import builds nothing. In a package's directory, test files and Markdown don't
# count; any other file does, a deleted one too (it was part of the package). None of these packages embed files
# (go:embed): one that did would need its embedded paths added here.
# The web UI's image (web) isn't Go's: its inputs are web/, but its tests and Markdown, and images/angband-web/.
#
#   printf '%s\n' internal/agent/ops.go | scripts/image-changed.sh controller    # true
set -euo pipefail
image=${1:?usage: image-changed.sh authz|cache|controller|users|api|web < changed-files}
cd "$(git rev-parse --show-toplevel)"
root=$PWD
if [ "$image" = web ]; then
  while IFS= read -r f; do
    case "$f" in
      *.md|web/*/src/test/*) continue ;;
      web/*|images/angband-web/*) echo true; exit 0 ;;
    esac
  done
  echo false; exit 0
fi
dirs=$(go list -deps -f '{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}' "./cmd/angband-$image" | sed "s|^$root/||")
while IFS= read -r f; do
  [ -n "$f" ] || continue
  case "$f" in
    go.mod|go.sum|images/angband-"$image"/*) echo true; exit 0 ;;
    *_test.go|*.md) continue ;;
  esac
  # A here-string, not a pipe: under pipefail, grep -q leaving at its first match can fail printf, and the match
  # would read as none.
  if grep -qxF -- "$(dirname "$f")" <<<"$dirs"; then echo true; exit 0; fi
done
echo false
