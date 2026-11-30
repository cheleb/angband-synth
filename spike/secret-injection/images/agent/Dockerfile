# Agent test image: the tools the spike exercises (curl, git, gh, claude) plus network probes (dig/nslookup, nc).
# Trust comes from the mounted angband CA (SSL_CERT_FILE etc., set in the pod), not from the system bundle.
FROM alpine:3.22
ARG CLAUDE_CODE_VERSION=2.1.332
RUN apk add --no-cache curl git github-cli bind-tools openssh-client nodejs npm ripgrep \
 && npm install -g --no-fund --no-audit "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
 && npm cache clean --force \
 && adduser -D -u 10001 -h /home/agent agent
USER 10001
WORKDIR /home/agent
CMD ["sleep", "infinity"]
