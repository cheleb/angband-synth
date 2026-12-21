#!/bin/sh
# claude, as agents run it: the real binary, after marking claude's first-run setup done.
#
# An agent's claude gets its credential from the environment (CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_AUTH_TOKEN, a
# placeholder angband-authz swaps). Started interactively with a fresh HOME, claude still runs its first-run setup,
# whose login step calls platform.claude.com, a host no agent may reach: "Failed to connect to platform.claude.com".
# There is no login to choose in an agent, so the setup is marked done in ~/.claude.json, keeping the rest of it.
# A file claude's JSON parser would refuse is left as it is.
set -u
real=${ANGBAND_CLAUDE_BIN:-/usr/local/lib/angband/claude}
f=${CLAUDE_CONFIG_DIR:-$HOME}/.claude.json
if ! jq -e '.hasCompletedOnboarding == true' "$f" >/dev/null 2>&1; then
  umask 077
  tmp=$(mktemp "${TMPDIR:-/tmp}/claude-json.XXXXXX") && {
    if [ ! -s "$f" ]; then
      echo '{"hasCompletedOnboarding": true}' >"$tmp" && cat "$tmp" >"$f"
    elif jq '.hasCompletedOnboarding = true' "$f" >"$tmp" 2>/dev/null; then
      cat "$tmp" >"$f"
    fi
    rm -f "$tmp"
  }
fi
exec "$real" "$@"
