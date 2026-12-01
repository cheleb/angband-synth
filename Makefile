# Tools are pinned in tools/go.mod (a separate module, so they never change the product's dependencies).
TOOL := go tool -modfile=tools/go.mod
IMAGE ?= ghcr.io/cheleb/angband-authz
TAG ?= dev

.PHONY: all generate test lint vuln secrets verify image

all: generate lint test

generate:
	$(TOOL) controller-gen object paths=./api/...
	$(TOOL) controller-gen crd paths=./api/... output:crd:artifacts:config=deploy/crds

# envtest: a real kube-apiserver + etcd for the CRD tests (same minor version as the clusters).
ENVTEST_K8S_VERSION ?= 1.36.x
ENVTEST_ASSETS = $(shell $(TOOL) setup-envtest use -p path $(ENVTEST_K8S_VERSION))

test:
	KUBEBUILDER_ASSETS="$(ENVTEST_ASSETS)" go test -race ./...

lint:
	go vet ./...
	$(TOOL) staticcheck ./...

vuln:
	$(TOOL) govulncheck ./...

# The whole git history, with .gitleaks.toml (default rules; Angband placeholders aren't secrets).
secrets:
	$(TOOL) gitleaks git --no-banner --redact --config .gitleaks.toml .

# Fails if generated files or go.mod/go.sum are out of date.
verify: generate
	git diff --exit-code -- api deploy/crds
	go mod tidy -diff
	go -C tools mod tidy -diff

image:
	docker build -f images/angband-authz/Dockerfile -t $(IMAGE):$(TAG) .
