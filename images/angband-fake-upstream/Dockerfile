# angband-fake-upstream: the end-to-end tests' fake GitHub, Anthropic and echo host (phase 5, stage 1). A test
# fixture: built in CI and loaded into kind, never published. Build from the repo root:
#   docker build -f images/angband-fake-upstream/Dockerfile .
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/angband-fake-upstream/ cmd/angband-fake-upstream/
COPY internal/fakeupstream/ internal/fakeupstream/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags='-s -w' -o /out/angband-fake-upstream ./cmd/angband-fake-upstream

# git, for its smart-HTTP backend (clone and push).
FROM alpine:3.25
RUN apk add --no-cache git git-daemon && adduser -D -u 10001 fake
COPY --from=build /out/angband-fake-upstream /angband-fake-upstream
USER 10001
EXPOSE 8443
ENTRYPOINT ["/angband-fake-upstream"]
