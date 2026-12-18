#!/usr/bin/env bash
# The digest PR (plans/image-digests.md): after CI publishes new images on master, write their digests into the
# values files that pin them, and open (or update) one PR on the branch bot/image-digests.
#
#   scripts/image-digests.sh [--dry-run|--files-only] authz=sha256:… controller=sha256:… cache=sha256:… users=sha256:… api=sha256:… web=sha256:…
#
# Only the images given (those CI just built), and in each values file only the images it already pins (a non-empty
# <image>.image.digest): an image or an environment left on its tag is never touched. The old digest is replaced
# in place, so the file's layout and comments stay as they are (yq reads, never writes: it would reformat the file).
# With --dry-run it prints the changes and the PR's body, and touches nothing; with --files-only it writes the files,
# and makes no branch and no PR (a test). Needs yq (mikefarah), git, and for a
# real run gh with GH_TOKEN, and docker buildx (the old image's commit, for the PR's compare link).
set -euo pipefail

dry=false files_only=false
case ${1:-} in --dry-run) dry=true; shift ;; --files-only) files_only=true; shift ;; esac
repo=${GITHUB_REPOSITORY:-cheleb/angband-synth}
owner=${repo%%/*}
branch=bot/image-digests
declare -A image=([authz]=angband-authz [cache]=angband-cache [controller]=angband-controller [users]=angband-users [api]=angband-api [web]=angband-web)
# The values key of an image, where it isn't the image's short name.
declare -A key=([users]=reconciler)

die() { echo "image-digests: $*" >&2; exit 1; }
command -v yq >/dev/null || die "needs yq"

declare -A new
for a in "$@"; do
  k=${a%%=*} d=${a#*=}
  [[ -n ${image[$k]:-} ]] || die "$k: not one of ${!image[*]}"
  [[ $d =~ ^sha256:[0-9a-f]{64}$ ]] || die "$k: $d is not a digest"
  new[$k]=$d
done
[[ ${#new[@]} -gt 0 ]] || { echo "no image built: nothing to pin"; exit 0; }

# The commit an image was built from: its revision label (CI sets it), for the compare link.
revision() {
  docker buildx imagetools inspect "ghcr.io/$owner/${image[$1]}@$2" --format '{{ index .Image "linux/amd64" | json }}' 2>/dev/null |
    jq -r '.config.Labels["org.opencontainers.image.revision"] // empty' 2>/dev/null || true
}

body="CI published new images on \`master\`; these values files pin them by digest (\`plans/image-digests.md\`).
Merging this rolls them out through ArgoCD.
"
changed=()
for f in deploy/values/*.yaml; do
  for k in "${!new[@]}"; do
    old=$(yq ".${key[$k]:-$k}.image.digest // \"\"" "$f")
    [[ -n $old && $old != "${new[$k]}" ]] || continue   # not pinned here, or already this one
    $dry || OLD=$old NEW=${new[$k]} perl -pi -e 's/\Q$ENV{OLD}\E/$ENV{NEW}/g' "$f"
    changed+=("$f")
    line="- \`$f\`, **${image[$k]}**: \`${old:7:12}\` → \`${new[$k]:7:12}\`"
    if [[ -n ${GITHUB_SHA:-} ]] && from=$(revision "$k" "$old") && [[ -n $from ]]; then
      line+=" ([changes](https://github.com/$repo/compare/$from...$GITHUB_SHA))"
    fi
    body+="$line"$'\n'
  done
done
[[ ${#changed[@]} -gt 0 ]] || { echo "no values file pins a changed image: no PR"; exit 0; }
[[ -n ${GITHUB_RUN_ID:-} ]] && body+=$'\n'"Built by https://github.com/$repo/actions/runs/$GITHUB_RUN_ID"$'\n'

if $files_only; then printf '%s\n' "${changed[@]}" | sort -u; exit 0; fi
if $dry; then
  printf 'would change: %s\n\n%s' "$(printf '%s\n' "${changed[@]}" | sort -u | tr '\n' ' ')" "$body"
  exit 0
fi

# One PR at most: the branch is rebuilt from master each time, so it always holds the latest digests.
git config user.name "github-actions[bot]"
git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
git switch -C "$branch"
git add deploy/values/
git commit -q -m "images: pin the digests CI published" -m "$body"
git push -q -f origin "$branch"
if n=$(gh pr list --head "$branch" --state open --json number --jq '.[0].number // empty') && [[ -n $n ]]; then
  gh pr edit "$n" --body "$body" >/dev/null
  echo "updated PR #$n"
else
  gh pr create --base master --head "$branch" --title "images: pin the digests CI published" --body "$body"
fi
# A PR opened with GITHUB_TOKEN starts no workflow; a dispatch does: its checks attach to the PR's commit.
gh workflow run ci.yml --ref "$branch"
