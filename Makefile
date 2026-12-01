# Tools are pinned in tools/go.mod (a separate module, so they never change the product's dependencies).
TOOL := go tool -modfile=tools/go.mod
IMAGE ?= ghcr.io/cheleb/angband-authz
TAG ?= dev

.PHONY: all generate test lint vuln verify image

all: generate lint test

generate:
	$(TOOL) controller-gen object paths=./api/... 
	$(TOOL) controller-gen crd paths=./api/... output:crd:artifacts:config=deploy/crds

test:
	go test -race ./...

lint:
	go vet ./...
	$(TOOL) staticcheck ./...

vuln:
	$(TOOL) govulncheck ./...

# Fails if generated files or go.mod/go.sum are out of date.
verify: generate
	git diff --exit-code -- api deploy/crds
	go mod tidy -diff
	go -C tools mod tidy -diff

image:
	docker build -f images/angband-authz/Dockerfile -t $(IMAGE):$(TAG) .
