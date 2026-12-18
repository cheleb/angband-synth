#!/usr/bin/env bash
# A stand-in for angband-api and for GitHub's page, on http://localhost:8081, to work on the pages without a cluster.
# Its accounts: alice (admin), bob (user), carol (suspended), dan and erin (nobody yet). It forgets all when it stops.
set -euo pipefail
cd "$(dirname "$0")/.."
exec sbt "server/Test/runMain dev.cheleb.angband.web.fake.FakeAngbandApiMain"
