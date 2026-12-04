# The end-to-end tests' agent (phase 5, stage 1): the spike agent's tools without the claude CLI (stage 2 runs it).
# Trust comes from the mounted Angband CA (SSL_CERT_FILE etc., set in the pod), not from the system bundle.
FROM alpine:3.22
RUN apk add --no-cache curl git github-cli bind-tools openssh-client netcat-openbsd openssl jq \
 && adduser -D -u 10001 -h /home/agent agent
USER 10001
WORKDIR /home/agent
CMD ["sleep", "infinity"]
