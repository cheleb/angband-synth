#!/usr/bin/env bash
#
# One-time (and idempotent) setup: generates scripts-managed/ and installs
# the client's node modules.
#
set -e

if [ ! -e "./scripts-managed/setup.sc" ]; then
  echo "✨ Setting up fullstack environment..."
  sbt fullstackInit
fi

./scripts-managed/setup.sc
