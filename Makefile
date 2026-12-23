# Tools are pinned in tools/go.mod (a separate module, so they never change the product's dependencies).
TOOL := go tool -modfile=tools/go.mod
IMAGE ?= ghcr.io/cheleb/angband-authz
TAG ?= dev

.PHONY: all generate test lint vuln secrets verify image cache-image agent-image web web-content web-vuln web-db web-image web-fake-image web-image-vuln chart rules e2e-cluster e2e e2e-real

all: generate lint test

generate:
	$(TOOL) controller-gen object paths=./api/...
	$(TOOL) controller-gen crd paths=./api/... output:crd:artifacts:config=deploy/crds
	$(TOOL) oapi-codegen -config internal/api/gen/oapi-codegen.yaml api/openapi.yaml

# envtest: a real kube-apiserver + etcd for the CRD tests (same minor version as the clusters).
ENVTEST_K8S_VERSION ?= 1.36.x
ENVTEST_ASSETS = $(shell $(TOOL) setup-envtest use -p path $(ENVTEST_K8S_VERSION))

test:
	KUBEBUILDER_ASSETS="$(ENVTEST_ASSETS)" go test -race ./...

lint:
	@out="$$(git ls-files '*.go' | grep -v '^spike/' | xargs gofmt -l)"; \
	  if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	$(TOOL) staticcheck ./...
	go vet -tags e2e ./test/e2e/
	$(TOOL) staticcheck -tags e2e ./test/e2e/

vuln:
	$(TOOL) govulncheck ./...

# The whole git history, with .gitleaks.toml (default rules; Angband placeholders aren't secrets).
secrets:
	$(TOOL) gitleaks git --no-banner --redact --config .gitleaks.toml .

# Fails if generated files or go.mod/go.sum are out of date.
verify: generate
	git diff --exit-code -- api deploy/crds internal/api/gen
	go mod tidy -diff
	go -C tools mod tidy -diff

# The Angband chart: lint and render with every values file, then validate against the Kubernetes and Istio
# schemas (Istio's from the CRDs catalog). Strict: unknown fields fail. AgentGrant is our own CRD, in no catalog:
# skipped here (User and Repository too), and decoded strictly into its Go type by test/chart (TestControllerOn, TestUsersParity).
CHART := deploy/charts/angband
KUBE_VERSION ?= 1.36.0
KUBECONFORM := $(TOOL) kubeconform -strict -summary -kubernetes-version $(KUBE_VERSION) \
	-skip AgentGrant,User,Repository,Profile -schema-location default \
	-schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json'

chart:
	@set -e; for v in deploy/values/*.yaml; do \
	  echo "== $$v"; \
	  helm lint --quiet $(CHART) -f $$v; \
	  helm template angband $(CHART) -f $$v | $(KUBECONFORM) -; \
	done
	@out="$$(gofmt -l test/chart)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./test/chart/
	$(TOOL) staticcheck ./test/chart/
	CHART_TEST=1 go test ./test/chart/
	$(MAKE) rules
# (The CRD itself is checked by a real API server in the envtest tests.)

image:
	docker build -f images/angband-authz/Dockerfile -t $(IMAGE):$(TAG) .

# angband-cache, the shared artifact cache (plans/phase-7f-artifact-cache.md).
cache-image:
	docker build -f images/angband-cache/Dockerfile -t ghcr.io/cheleb/angband-cache:$(TAG) .

# The web UI (web/, plans/phase-8-api-and-web.md): format, compile, tests (its Tapir client against api/openapi.yaml
# too), then what its image holds, in web/target/image. Needs a JDK, sbt and bun; the registrations' tests run when
# TEST_DATABASE_URL names a PostgreSQL (`make web-db` starts one). web-content is the last part alone, untested: what
# the e2e tests and the published image need.
WEB_IMAGE := web/target/image
WEB_SBT = server/stage
web: WEB_SBT = scalafmtCheckAll; compile; Test/compile; test; server/stage
web web-content:
	cd web && sbt -batch "$(WEB_SBT)"
	cd web/modules/client && bun install --frozen-lockfile && MOD=ESModule bun run build
	rm -rf $(WEB_IMAGE) && mkdir -p $(WEB_IMAGE)/app $(WEB_IMAGE)/static
	cp -R web/modules/backend/server/target/universal/stage/lib $(WEB_IMAGE)/lib
	mv $(WEB_IMAGE)/lib/dev.cheleb.*-SNAPSHOT.jar $(WEB_IMAGE)/app/
	cp -R web/modules/client/dist $(WEB_IMAGE)/static/public
	find $(WEB_IMAGE)/static -name '*.map' -delete

# Known vulnerabilities in the web UI's Java, Scala and npm packages (make vuln reads Go only). Needs osv-scanner; an
# exception goes in web/osv-scanner.toml, with its reason and an end date. It sends package names and versions to osv.dev.
web-vuln:
	cd web && sbt -batch server/writeLockfile
	osv-scanner scan source --config web/osv-scanner.toml --lockfile web/modules/backend/server/target/gradle.lockfile \
	  --lockfile web/modules/client/bun.lock

web-db:
	docker compose -f web/docker-compose.yml up -d --wait db
	@echo "export TEST_DATABASE_URL=jdbc:postgresql://localhost:5432/angband_web"

web-image:
	docker build -f images/angband-web/Dockerfile -t ghcr.io/cheleb/angband-web:$(TAG) $(WEB_IMAGE)

# The stand-in for angband-api and GitHub's page (web/modules/backend/fake-api), as web/docker-compose.yml runs it: for
# working on the web UI with no cluster (plans/web-standalone.md). Built for this machine, never published.
web-fake-image:
	cd web && sbt -batch fakeApi/stage
	docker build -f web/modules/backend/fake-api/Dockerfile -t angband/web-fake:dev web/modules/backend/fake-api/target/universal/stage

# The same for the image itself, its base's packages too: fails on what a newer version fixes.
web-image-vuln:
	scripts/image-vulns.sh ghcr.io/cheleb/angband-web:$(TAG)

# The agent image (images/agent, target claude) for this machine's architecture, as OrbStack's values name it.
agent-image:
	docker build --target claude -t angband/agent:dev images/agent

# The chart's alerts: extracted from the rendered PrometheusRule, checked, and unit-tested with promtool against
# sample series (test/rules/angband-authz.test.yaml).
rules:
	helm template angband $(CHART) -f deploy/values/orbstack.yaml | $(TOOL) yq 'select(.kind == "PrometheusRule") | .spec' > test/rules/rendered.rules.yaml
	$(TOOL) promtool check rules test/rules/rendered.rules.yaml
	$(TOOL) promtool test rules test/rules/angband-authz.test.yaml test/rules/angband-cache.test.yaml

# End-to-end tests (plans/phase-5-e2e.md, docs/guide/08-testing.md).
# Stage 1: a kind cluster with every provider faked (made-up credentials only), as CI runs it.
E2E_KUBECONFIG ?= $(CURDIR)/.scratch/e2e/kubeconfig
e2e-cluster:
	test/e2e/setup.sh
e2e:
	KUBECONFIG=$(E2E_KUBECONFIG) go test -tags e2e -count=1 -timeout 40m -v ./test/e2e/ $(E2E_ARGS)
# Stage 2: the same tests and the claude CLI's, against the real GitHub and Anthropic, on OrbStack (your
# credentials in ~/.config/angband-spike; ArgoCD's auto-sync paused first, as for the spike's suite).
e2e-real:
	go test -tags e2e -count=1 -timeout 60m -v ./test/e2e/ -args -real $(E2E_ARGS)
