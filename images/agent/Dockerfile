# The agent image (plans/phase-7a-image-contract.md), following the agent image contract, version 1
# (docs/guide/10-agent-images.md). One Dockerfile, layered targets:
#   base    the contract: user 10001, sh, git, gh, curl, the contract file and label. Other images copy this part.
#   e2e     base + the tests' network probes (nc, dig, nslookup, jq, openssl): stage 1 of the end-to-end tests.
#   claude  e2e + the claude CLI (a native binary) and ripgrep: the image agents run (OrbStack, stage 2).
#   broken-*  e2e with one contract rule broken: the negative controls of `angband check` (stage 1).
# No system CA bundle in any target: clients trust only the CA the pod mounts (SSL_CERT_FILE and the rest), so a
# client that ignores those variables fails instead of trusting the public CAs.

ARG DEBIAN=debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979
# Only to install claude with npm (it needs Node 22 or later; Debian trixie has 20). Same Debian release.
ARG NODE=node:26-trixie-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e

FROM ${DEBIAN} AS base
# renovate: datasource=github-releases depName=cli/cli extractVersion=^v(?<version>.+)$
ARG GH_VERSION=2.108.0
# gh from GitHub's apt repository (Debian's is two years old). Its signing key is kept in the repo
# (fingerprint 7F38BBB59D064DBCB3D84D725612B36462313325), so the build downloads no key.
COPY github-cli.asc /etc/apt/keyrings/github-cli.asc
RUN set -eu; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates curl git; \
    echo "deb [signed-by=/etc/apt/keyrings/github-cli.asc] https://cli.github.com/packages stable main" \
      > /etc/apt/sources.list.d/github-cli.list; \
    apt-get update; \
    apt-get install -y --no-install-recommends "gh=${GH_VERSION}"; \
    rm /etc/apt/sources.list.d/github-cli.list; \
    dpkg --purge ca-certificates; \
    test ! -e /etc/ssl/certs/ca-certificates.crt; \
    rm -rf /var/lib/apt/lists/*; \
    groupadd -g 10001 agent; \
    useradd -u 10001 -g 10001 -m -d /home/agent -s /bin/sh agent; \
    mkdir -p /usr/share/angband; \
    echo 1 > /usr/share/angband/contract
LABEL io.angband.contract="1"
USER 10001
WORKDIR /home/agent
CMD ["sleep", "infinity"]

FROM base AS e2e
USER root
RUN set -eu; \
    apt-get update; \
    apt-get install -y --no-install-recommends netcat-openbsd dnsutils jq openssl; \
    rm -rf /var/lib/apt/lists/*
USER 10001

# npm installs claude's native binary for the target platform (an optional dependency per platform). The image gets
# only that binary: no Node, no npm.
FROM ${NODE} AS claude-build
# renovate: datasource=npm depName=@anthropic-ai/claude-code
ARG CLAUDE_CODE_VERSION=2.1.341
RUN npm install -g --no-fund --no-audit "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}"

FROM e2e AS claude
USER root
RUN set -eu; \
    apt-get update; \
    apt-get install -y --no-install-recommends ripgrep; \
    rm -rf /var/lib/apt/lists/*
COPY --from=claude-build /usr/local/lib/node_modules/@anthropic-ai/claude-code/bin/claude.exe /usr/local/lib/angband/claude
# claude on the PATH is a wrapper: it marks claude's first-run setup done, whose login step would call a host agents
# can't reach (claude-wrapper.sh).
COPY --chmod=755 claude-wrapper.sh /usr/local/bin/claude
RUN /usr/local/lib/angband/claude --version && sh -n /usr/local/bin/claude && test ! -e /etc/ssl/certs/ca-certificates.crt
# claude's settings that don't depend on the cluster: no update checks or telemetry, the system ripgrep.
ENV CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 DISABLE_AUTOUPDATER=1 USE_BUILTIN_RIPGREP=0
USER 10001

# Broken on purpose, one contract rule each: the negative controls of angband check (stage 1 only, never deployed).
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
