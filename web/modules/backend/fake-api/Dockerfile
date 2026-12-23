# The stand-in for angband-api and GitHub's page, for working on the web UI with no cluster (plans/web-standalone.md).
# A development tool, built here and never published:
#   make web-fake-image    (from the repository's root; docker-compose.yml runs it)
# Its content is what `sbt fakeApi/stage` writes. Same base as images/angband-web: a JRE, no shell, pinned by digest.
FROM gcr.io/distroless/java25-debian13:nonroot@sha256:1824306a43ade0e23658a606e8b6bd4422778a5e5d437cfc7c4035dce32396ca
COPY lib/ /app/lib/
USER 65532:65532
# Inside the container it listens on every address; docker-compose.yml publishes it on 127.0.0.1 only.
ENV FAKE_API_BIND=0.0.0.0 FAKE_API_PORT=8888
EXPOSE 8888
ENTRYPOINT ["java", "-XX:MaxRAMPercentage=75", "--enable-native-access=ALL-UNNAMED", "-cp", "/app/lib/*", "dev.cheleb.angband.web.fake.FakeAngbandApiMain"]
