ARG GO_VERSION=1.27
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN go test ./... && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /angband-authz .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /angband-authz /angband-authz
USER 65532:65532
EXPOSE 9000
ENTRYPOINT ["/angband-authz"]
