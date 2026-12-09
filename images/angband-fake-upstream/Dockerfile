# angband-fake-upstream: the end-to-end tests' fake GitHub, Anthropic and echo host (phase 5, stage 1). A test
# fixture: built in CI and loaded into kind, never published. Build from the repo root:
#   docker build -f images/angband-fake-upstream/Dockerfile .
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS build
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
