# TEST ONLY: the end-to-end tests' agents, on angband-harnesses' published base (docs/guide/10-agent-images.md).
#   e2e       the base + the tests' network probes: nc, dig, nslookup, openssl, and a made-up claude.
#   broken-*  e2e with one contract rule broken: the negative controls of `angband check` (T88, stage 1).
#   harness-* e2e with another made-up harness, alone or beside claude (T161, T166, stage 1).
#   version-1 e2e on the contract's first version, which names no harness (T166, stage 1).
# Stage 2 puts the same probes on the claude image instead: make e2e-real gives BASE.
ARG BASE=ghcr.io/cheleb/angband-agent-base:main@sha256:c76eb3cd1a1d5b20106bff8889d141b3ac5dcd5e952cd9aebe6b573f9d91a8ec

FROM ${BASE} AS e2e
USER root
RUN set -eu; \
    apt-get update; \
    apt-get install -y --no-install-recommends netcat-openbsd dnsutils openssl; \
    test ! -e /etc/ssl/certs/ca-certificates.crt; \
    rm -rf /var/lib/apt/lists/*
# Version 2 of the contract, and a made-up claude, which its profiles want: the base has no harness. The claude image
# (stage 2) keeps its own.
RUN set -eu; \
    echo 2 > /usr/share/angband/contract; \
    mkdir -p /usr/share/angband/harnesses; \
    if [ ! -e /usr/share/angband/harnesses/claude ]; then \
      printf '#!/bin/sh\necho "e2e-claude in $PWD"\n' > /usr/local/bin/e2e-claude; \
      chmod 755 /usr/local/bin/e2e-claude; \
      ln -s /usr/local/bin/e2e-claude /usr/share/angband/harnesses/claude; \
    fi
USER 10001

FROM e2e AS broken-contract
USER root
RUN rm /usr/share/angband/contract
USER 10001

FROM e2e AS broken-version
USER root
RUN echo 99 > /usr/share/angband/contract
USER 10001

# A curl that ignores the environment and trusts a CA of its own, which the gateway's certificates don't chain to.
FROM e2e AS broken-trust
USER root
RUN set -eu; \
    mkdir -p /usr/share/broken; \
    openssl req -x509 -newkey rsa:2048 -nodes -keyout /dev/null -out /usr/share/broken/ca.crt -subj "/CN=unrelated CA" -days 3650; \
    printf '#!/bin/sh\nexec /usr/bin/curl --cacert /usr/share/broken/ca.crt "$@"\n' > /usr/local/bin/curl; \
    chmod 755 /usr/local/bin/curl
USER 10001

# The harnesses an image names (T166), one entry each, linked to its program. harness-both adds a second one, as recipes
# stack; harness-antigravity has that one alone (it's the harness antigravity's image too, T161); version-1 names none, on
# the contract's first version.
FROM e2e AS harness-both
USER root
RUN set -eu; \
    printf '#!/bin/sh\necho "e2e-agy in $PWD"\n' > /usr/local/bin/e2e-agy; \
    chmod 755 /usr/local/bin/e2e-agy; \
    ln -s /usr/local/bin/e2e-agy /usr/share/angband/harnesses/antigravity
USER 10001

FROM harness-both AS harness-antigravity
USER root
RUN rm /usr/share/angband/harnesses/claude
USER 10001

FROM e2e AS version-1
USER root
RUN echo 1 > /usr/share/angband/contract && rm -r /usr/share/angband/harnesses
USER 10001
