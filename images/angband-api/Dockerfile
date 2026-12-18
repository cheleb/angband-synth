# angband-api. Build from the repo root:  docker build -f images/angband-api/Dockerfile .
# Base images are pinned by digest (Renovate can update them). Tests run in CI, not here.

# The build stage runs on the builder's platform and cross-compiles (no emulation for arm64/amd64).
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
ARG TARGETOS TARGETARCH
ARG REVISION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# Only what the binary needs: no tests data, no spike, no local files.
COPY cmd/angband-api/ cmd/angband-api/
COPY api/v1alpha1/ api/v1alpha1/
COPY internal/ internal/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=$REVISION" -o /out/angband-api ./cmd/angband-api

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG REVISION=unknown
LABEL org.opencontainers.image.source="https://github.com/cheleb/angband-synth" \
      org.opencontainers.image.revision="$REVISION" \
      org.opencontainers.image.title="angband-api" \
      org.opencontainers.image.description="Angband's HTTP API: GitHub login, its own tokens, every call made as the user" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/angband-api /angband-api
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/angband-api"]
