# Agent test image: the tools the spike exercises (curl, git, gh) plus network probes (dig/nslookup, ssh).
# Trust comes from the mounted angband CA (SSL_CERT_FILE etc., set in the pod), not from the system bundle.
FROM alpine:3.22
RUN apk add --no-cache curl git github-cli bind-tools openssh-client \
 && adduser -D -u 10001 -h /home/agent agent
USER 10001
WORKDIR /home/agent
CMD ["sleep", "infinity"]
