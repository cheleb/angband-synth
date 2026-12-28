#!/usr/bin/env bash
# The end-to-end tests in two halves, each on a cluster of its own (CI runs them side by side): prints go test's
# arguments for one half. The second runs what the first doesn't, so every test runs once, and a new one lands in the
# second. The first holds the longest tests, about half the time (#189's run: 12 minutes of 25). TestUnits is in
# neither: the test job runs it. "web" is the web UI's tests alone, for a change to the web UI only.
# Both halves run TestNetworkPolicyProbe, first: the lockdown tests refuse to run unless it passed on their cluster.
# The patterns have no $: make would take it for one of its variables.
#   make e2e E2E_ARGS="$(test/e2e/shard.sh 1)"
set -euo pipefail
first='TestPhase8b|TestSecretsThroughTheAPI|TestWebRepositories|TestController|TestRenewal|TestHarnesses|TestPhase7f'
case ${1:-} in
  1) echo "-run '^(TestNetworkPolicyProbe|$first)'" ;;
  2) echo "-skip '^(TestUnits|$first)'" ;;
  web) echo "-run TestWeb" ;;
  *) echo "usage: $0 1|2|web" >&2; exit 1 ;;
esac
