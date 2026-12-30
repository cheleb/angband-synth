# TEST ONLY: the end-to-end tests' agents, on angband-harnesses' published base (docs/guide/10-agent-images.md).
#   e2e       the base + the tests' network probes: nc, dig, nslookup, openssl.
#   broken-*  e2e with one contract rule broken: the negative controls of `angband check` (T88, stage 1).
#   harness-* e2e on version 2 of the contract, with one made-up harness or two (T166, stage 1).
# Stage 2 puts the same probes on the claude image instead: make e2e-real gives BASE.
ARG BASE=ghcr.io/cheleb/angband-agent-base:main@sha256:1746033e91fcc6f1b47c00af83f7990cbabbbe2f2dde6db3baccc7b96e4af549

FROM ${BASE} AS e2e
USER root
RUN set -eu; \
    apt-get update; \
    apt-get install -y --no-install-recommends netcat-openbsd dnsutils openssl; \
    test ! -e /etc/ssl/certs/ca-certificates.crt; \
    rm -rf /var/lib/apt/lists/*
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

# Version 2 of the contract (T166): an image names its harnesses, one entry each, linked to its program. The programs are
# made up, and not named as their harness. harness-both is a second one on top of the first, as two recipes stack.
FROM e2e AS harness-antigravity
USER root
RUN set -eu; \
    echo 2 > /usr/share/angband/contract; \
    mkdir -p /usr/share/angband/harnesses; \
    printf '#!/bin/sh\necho "e2e-agy in $PWD"\n' > /usr/local/bin/e2e-agy; \
    chmod 755 /usr/local/bin/e2e-agy; \
    ln -s /usr/local/bin/e2e-agy /usr/share/angband/harnesses/antigravity
USER 10001

FROM harness-antigravity AS harness-both
USER root
RUN set -eu; \
    printf '#!/bin/sh\necho "e2e-claude in $PWD"\n' > /usr/local/bin/e2e-claude; \
    chmod 755 /usr/local/bin/e2e-claude; \
    ln -s /usr/local/bin/e2e-claude /usr/share/angband/harnesses/claude
USER 10001
