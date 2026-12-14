# angband-web: the web UI's server and its pages. Built from what `make web` assembles, jars and static files, the same
# on every architecture (nothing to compile or to run here):
#   make web && docker build -f images/angband-web/Dockerfile web/target/image
# The base image is pinned by digest (Renovate can update it): a JRE, no shell, no package manager.
FROM gcr.io/distroless/java25-debian13:nonroot@sha256:1824306a43ade0e23658a606e8b6bd4422778a5e5d437cfc7c4035dce32396ca
ARG REVISION=unknown
LABEL org.opencontainers.image.source="https://github.com/cheleb/angband-synth" \
      org.opencontainers.image.revision="$REVISION" \
      org.opencontainers.image.title="angband-web" \
      org.opencontainers.image.description="Angband's web UI: its pages, and the server they call" \
      org.opencontainers.image.licenses="Apache-2.0"
# The libraries change less often than our code: two layers.
COPY lib/ /app/lib/
COPY app/ /app/app/
COPY static/ /app/static/
USER 65532:65532
EXPOSE 8080
# Netty loads native code: a later Java refuses it without the flag (it warns today).
ENTRYPOINT ["java", "-XX:MaxRAMPercentage=75", "--enable-native-access=ALL-UNNAMED", "-cp", "/app/app/*:/app/lib/*:/app/static", "dev.cheleb.angband.web.HttpServer"]
