#!/usr/bin/env bash
# A stand-in for angband-api and for GitHub's page, on http://localhost:${FAKE_API_PORT:-8888}, to work on the pages
# without a cluster. FAKE_API_PORT changes its port, and the dev server's ANGBAND_API_URL follows it (build.sbt).
# Its accounts: alice (admin), bob (user), carol (suspended), dan and erin (nobody yet). It forgets all when it stops.
# FAKE_SCENARIO chooses its data: empty, default or busy; POST /fake/reset?scenario=<name> changes it, live.
set -euo pipefail
cd "$(dirname "$0")/.."
exec sbt "fakeApi/runMain dev.cheleb.angband.web.fake.FakeAngbandApiMain"
