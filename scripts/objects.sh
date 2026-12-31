#!/usr/bin/env bash
# A backup of Angband's own objects (plans/drafts-only.md, step A; docs/guide/16-web.md, "The objects' backup"): what
# people and admins declared through angband-api, the web UI or the CLI, or by hand, which neither git nor the web UI's
# database has: User, Profile, AgentImage, Repository, GitHubInstallation, AnthropicOrganization, GoogleCloudProject. As a cluster admin, on the current
# kube context.
#
#   scripts/objects.sh export FILE                          writes them to FILE (new, mode 600)
#   scripts/objects.sh restore FILE                         shows what a restore would do; writes nothing
#   scripts/objects.sh restore --apply [--overwrite] FILE   creates what is missing. What is there and differs is kept,
#                                                           unless --overwrite
#
# What the chart renders isn't exported: git has it. Except, on a User it renders, what an admin decided since: the state,
# and the organization's Claude access. So on a rebuilt cluster, install the chart first, then restore.
#
# FILE has people's GitHub names and what their triggers run: private, never in git. No secret value is in it, nor the GitHub
# Apps' keys, which only the secret store has. Agents, runs and their grants aren't in it: they are started again.
set -euo pipefail
umask 077

usage="usage: $0 export FILE | restore [--apply [--overwrite]] FILE"
die() { echo "objects: $*" >&2; exit 1; }
for c in kubectl jq; do command -v "$c" >/dev/null || die "needs $c"; done

# In the order they're made: an installation names an Anthropic organization and a Google Cloud project; a repository, a profile and a user.
KINDS='["AnthropicOrganization","GoogleCloudProject","GitHubInstallation","User","AgentImage","Profile","Repository"]'
RESOURCES=anthropicorganizations.angband.io,googlecloudprojects.angband.io,githubinstallations.angband.io,users.angband.io,agentimages.angband.io,profiles.angband.io,repositories.angband.io

# What export and restore share. The chart's objects have its labels (templates/_helpers.tpl).
# shellcheck disable=SC2016
LIB='
def chart: .metadata.labels // {} | .["app.kubernetes.io/managed-by"] == "Helm" and .["app.kubernetes.io/part-of"] == "angband";
def ours: with_entries(select(.key | startswith("angband.io/")));
def decided: {state: (.spec.state // "active"), federated: (.spec.federated // {}), organizations: (.spec.organizations // [] | sort)};
def undecided: {state: "active", federated: {}, organizations: []};
def id: "\(.kind)/\(.metadata.name)";
'

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

ctx=$(kubectl config current-context) || die "no current kube context"
live() { kubectl get "$RESOURCES" -o json > "$work/live.json" || die "can't read Angband's objects on $ctx"; }

export_objects() {
  local file=$1
  [[ ! -e $file ]] || die "$file exists already: name another file"
  live
  jq --argjson kinds "$KINDS" "$LIB"'
    {apiVersion: "v1", kind: "List", items: [
      .items | sort_by(.kind as $k | ($kinds | index($k)), .metadata.name) | .[]
      | if chart then
          select(.kind == "User" and decided != undecided)
          | {apiVersion, kind, metadata: {name: .metadata.name, annotations: {"angband.io/backup": "decided"}}, spec: decided}
        else
          {apiVersion, kind, spec,
           metadata: ({name: .metadata.name, labels: (.metadata.labels // {} | ours), annotations: (.metadata.annotations // {} | ours)}
                      | with_entries(select(.value != {})))}
        end]}' "$work/live.json" > "$work/export.json"
  # -n: never over a file made meanwhile.
  mv -n "$work/export.json" "$file" || true   # some fail when it exists, some say nothing: the next line does
  [[ ! -e $work/export.json ]] || die "$file exists already: name another file"
  echo "$ctx: $(jq '.items | length' "$file") objects in $file. It has people's names: keep it private." >&2
  jq -r "$LIB"'.items[] | "  \(id)" + (if .metadata.annotations["angband.io/backup"] then " (the chart'"'"'s: what an admin decided)" else "" end)' "$file" >&2
}

# Each object of the file, with what to do about it: {id, do: create|replace|same|keep|missing, why, object}.
plan() {
  jq -e --argjson kinds "$KINDS" '
    .kind == "List" and (.items | type == "array") and
    all(.items[]; .apiVersion == "angband.io/v1alpha1" and (.kind as $k | $kinds | index($k) != null) and
      (.metadata.name | type == "string") and (.spec | type == "object")) and
    ([.items[] | [.kind, .metadata.name]] | length == (unique | length))' "$1" >/dev/null 2>&1 ||
    die "$1: not a file that $0 export wrote"
  live
  jq -c --slurpfile live "$work/live.json" --argjson kinds "$KINDS" --argjson overwrite "$2" "$LIB"'
    (reduce $live[0].items[] as $o ({}; .[$o | id] = $o)) as $there
    | .items | sort_by(.kind as $k | ($kinds | index($k)), .metadata.name) | .[]
    | . as $o | $there[id] as $now | (.metadata.annotations["angband.io/backup"] == "decided") as $decided
    | def differs(new): if $overwrite then {do: "replace", object: new} else {do: "keep", why: "it differs: --overwrite replaces it"} end;
      {id: id} +
      if $decided then
        ($now | if . then .spec.state = $o.spec.state | if $o.spec.federated == {} then del(.spec.federated) else .spec.federated = $o.spec.federated end
          | if ($o.spec.organizations // []) == [] then del(.spec.organizations) else .spec.organizations = $o.spec.organizations end else . end) as $new
        | if $now == null then {do: "missing", why: "the chart makes it: install the chart first"}
          elif ($now | decided) == ($o | decided) then {do: "same"}
          # As the chart makes it: no decision is lost.
          elif ($now | decided) == undecided then {do: "replace", object: $new}
          else differs($new) end
      elif $now == null then {do: "create", object: $o}
      elif ($now | chart) then {do: "keep", why: "the chart makes it now"}
      elif $now.spec == $o.spec and ($now.metadata.labels // {} | ours) == ($o.metadata.labels // {}) and
           ($now.metadata.annotations // {} | ours) == ($o.metadata.annotations // {}) then {do: "same"}
      elif ($now.status.running // []) != [] then {do: "keep", why: "it differs, and has a run going: try again once it is over"}
      # Over what was read (its resourceVersion): a change made meanwhile is a conflict, not lost.
      else differs($now | .spec = $o.spec
        | .metadata.labels = ((.metadata.labels // {} | with_entries(select(.key | startswith("angband.io/") | not))) + ($o.metadata.labels // {}))
        | .metadata.annotations = ((.metadata.annotations // {} | with_entries(select(.key | startswith("angband.io/") | not))) + ($o.metadata.annotations // {})))
      end' "$1" > "$work/plan"
}

# One line of the plan, written to the cluster, or only checked by it (--dry-run=server: the schemas and the policies).
write() {
  local line=$1; shift
  jq .object <<<"$line" | kubectl "$(jq -r .do <<<"$line")" "$@" -f - 2>&1 >/dev/null
}

restore_objects() {
  local file=$1 apply=$2 overwrite=$3 line id does refused=0 missing=0 todo=0 out
  [[ -r $file ]] || die "can't read $file"
  plan "$file" "$overwrite"
  echo "$ctx:" >&2
  while IFS= read -r line; do
    id=$(jq -r .id <<<"$line"); does=$(jq -r .do <<<"$line")
    case $does in
      same) echo "  same     $id" ;;
      keep) echo "  kept     $id: $(jq -r .why <<<"$line")" ;;
      missing) echo "  missing  $id: $(jq -r .why <<<"$line")"; missing=1 ;;
      *)
        if out=$(write "$line" --dry-run=server); then
          echo "  $(printf %-8s "$does") $id"; todo=$((todo + 1))
        else
          echo "  REFUSED  $id: $out"; refused=1
        fi ;;
    esac
  done < "$work/plan"
  [[ $refused == 0 && $missing == 0 ]] || die "nothing written: see above"
  if [[ $apply == 0 ]]; then
    [[ $todo == 0 ]] || echo "Nothing written: --apply does it." >&2
    return
  fi
  while IFS= read -r line; do
    case $(jq -r .do <<<"$line") in create|replace) ;; *) continue ;; esac
    out=$(write "$line") || die "$(jq -r .id <<<"$line"): $out. What comes before it is restored: run it again"
  done < "$work/plan"
  echo "$todo written." >&2
}

cmd=${1:-}; [[ $# == 0 ]] || shift
apply=0; overwrite=0
json_bool() { [[ $1 == 1 ]] && echo true || echo false; }
case $cmd in
  export)
    [[ $# == 1 && $1 != -* ]] || die "$usage"
    export_objects "$1" ;;
  restore)
    while [[ ${1:-} == --* ]]; do
      case $1 in --apply) apply=1 ;; --overwrite) overwrite=1 ;; *) die "$usage" ;; esac
      shift
    done
    [[ $# == 1 ]] || die "$usage"
    restore_objects "$1" "$apply" "$(json_bool $overwrite)" ;;
  *) die "$usage" ;;
esac
