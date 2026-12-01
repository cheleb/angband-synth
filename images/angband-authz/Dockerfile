# angband-authz. Build from the repo root:  docker build -f images/angband-authz/Dockerfile .
# Base images are pinned by digest (Renovate can update them). Tests run in CI, not here.

# The build stage runs on the builder's platform and cross-compiles (no emulation for arm64/amd64).
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# Only what the binary needs: no tests data, no spike, no local files.
COPY api/ api/
COPY cmd/angband-authz/ cmd/angband-authz/
COPY internal/ internal/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags='-s -w' -o /out/angband-authz ./cmd/angband-authz

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG REVISION=unknown
LABEL org.opencontainers.image.source="https://github.com/cheleb/angband-synth" \
      org.opencontainers.image.revision="$REVISION" \
      org.opencontainers.image.title="angband-authz" \
      org.opencontainers.image.description="Envoy ext_authz service: per-agent grants and placeholder substitution" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/angband-authz /angband-authz
USER 65532:65532
EXPOSE 9000
ENTRYPOINT ["/angband-authz"]
