#!/usr/bin/env bash
# The digest PR (plans/image-digests.md): after CI publishes new images on master, write their digests into the
# values files that pin them, and open (or update) one PR on the branch bot/image-digests.
#
#   scripts/image-digests.sh [--dry-run|--files-only] authz=sha256:… controller=sha256:… cache=sha256:… users=sha256:… api=sha256:… web=sha256:…
#
# Only the images given (those CI just built), and in each values file only the images it already pins (a non-empty
# <image>.image.digest): an image or an environment left on its tag is never touched. The old digest is replaced
# in place, so the file's layout and comments stay as they are (yq reads, never writes: it would reformat the file).
# Run it on the latest master, with its history. An open PR's digests that master doesn't have yet are kept: the branch
# is rebuilt from master, and CI won't build those images again. An image built from an older commit than the one
# pinned (an old run, run again) is left out.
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

# Whether digest $2 of image $1 was built from an older commit than digest $3. Unknown commits: no.
older() {
  local a b
  a=$(revision "$1" "$2") b=$(revision "$1" "$3")
  [[ -n $a && -n $b && $a != "$b" ]] && git merge-base --is-ancestor "$a" "$b" 2>/dev/null
}

# The digest of values key $1 in a values file read from stdin.
pin() { yq ".$1.image.digest // \"\""; }

# The open PR, whose digests are kept. A list that can't be read stops here, rather than lose them.
pr='' base=''
if ! $files_only; then
  pr=$(gh pr list --head "$branch" --state open --json number --jq '.[0].number // empty') || die "could not list the PRs"
  if [[ -n $pr ]]; then
    git fetch -q origin "+refs/heads/$branch:refs/remotes/origin/$branch"
    base=$(git merge-base HEAD "origin/$branch") || die "$branch has no commit in common with master"
  fi
fi

# What the open PR pins for values key $2 in file $1, if it changed it and master ($3) hasn't since.
waiting() {
  local was now
  [[ -n $base ]] || return 0
  was=$(git show "$base:$1" 2>/dev/null | pin "$2") || return 0
  now=$(git show "origin/$branch:$1" 2>/dev/null | pin "$2") || return 0
  if [[ $now != "$was" && $3 == "$was" ]]; then echo "$now"; fi
}

body="CI published new images on \`master\`; these values files pin them by digest (\`plans/image-digests.md\`).
Merging this rolls them out through ArgoCD.
"
changed=()
for f in deploy/values/*.yaml; do
  for k in authz cache controller users api web; do
    old=$(pin "${key[$k]:-$k}" <"$f")
    [[ -n $old ]] || continue   # not pinned here
    to=$(waiting "$f" "${key[$k]:-$k}" "$old")
    to=${to:-$old}
    if [[ -n ${new[$k]:-} && ${new[$k]} != "$to" ]]; then
      if older "$k" "${new[$k]}" "$to"; then
        echo "$f, $k: ${new[$k]} was built from an older commit than $to: left out" >&2
      else
        to=${new[$k]}
      fi
    fi
    [[ $to != "$old" ]] || continue   # already this one
    $dry || OLD=$old NEW=$to perl -pi -e 's/\Q$ENV{OLD}\E/$ENV{NEW}/g' "$f"
    changed+=("$f")
    line="- \`$f\`, **${image[$k]}**: \`${old:7:12}\` → \`${to:7:12}\`"
    if from=$(revision "$k" "$old") && tip=$(revision "$k" "$to") && [[ -n $from && -n $tip ]]; then
      line+=" ([changes](https://github.com/$repo/compare/$from...$tip))"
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

# One PR at most: the branch is rebuilt from master each time, with the digests it held that master doesn't have.
git config user.name "github-actions[bot]"
git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
git switch -C "$branch"
git add deploy/values/
git commit -q -m "images: pin the digests CI published" -m "$body"
git push -q -f origin "$branch"
if [[ -n $pr ]]; then
  gh pr edit "$pr" --body "$body" >/dev/null
  echo "updated PR #$pr"
else
  gh pr create --base master --head "$branch" --title "images: pin the digests CI published" --body "$body"
fi
# A PR opened with GITHUB_TOKEN starts no workflow; a dispatch does: its checks attach to the PR's commit.
gh workflow run ci.yml --ref "$branch"
