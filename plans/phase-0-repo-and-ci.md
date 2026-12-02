# Phase 0: repo and CI

**Status: done (2026-12-01).** Implemented in PR #2 of the recreated repo. Part of [`PLAN.md`](../PLAN.md).

## Goal

The real repo layout, with angband-authz copied out of the frozen spike, typed `AgentGrant` API types, a generated CRD, and CI that tests the code and publishes an image.

**No change in behaviour.** Phase 0 moves and retypes code; it adds no feature. The proof is that the new image passes the spike's own suite.

## What exists today

- `spike/secret-injection/angband-authz/`: one `package main`, about 2,800 lines in 9 source files and 9 test files, in its own module (`…/spike/secret-injection/angband-authz`, Go 1.27.4).
  - `main.go` holds the gRPC server, the `Check` handler and all the wiring: informers, sources, status writer, health.
  - Two tests read the spike's files: `grants_file_test.go` runs `../scripts/render-grants.sh` (which needs the local `github-app.env`) and reads `../manifests/44-agentgrants.yaml`.
- The CRD is hand-written: `spike/…/manifests/05-agentgrant-crd.yaml` (schema, CEL rules, printer columns, status subresource).
- `AgentGrant` objects are read through a dynamic informer and a JSON round trip into the internal `AgentGrantSpec`. Status is written as unstructured data.
- The image is built locally (`angband-spike/authz:dev`, `imagePullPolicy: Never`). Its Dockerfile runs the tests during the build.
- No CI. The GitHub repo is **public** (recreated on 2026-12-01 with the leaked file removed from its history).

## Target layout

```
go.mod                         module github.com/cheleb/angband-synth (go 1.27.4, tool directives)
Makefile                       generate, test, lint, image, verify
api/v1alpha1/
  agentgrant_types.go          AgentGrant, AgentGrantSpec, Scope, AgentGrantStatus + kubebuilder markers
  groupversion_info.go
  zz_generated.deepcopy.go     generated
cmd/angband-authz/main.go      flags and env → authz.Config → authz.Run
internal/authz/                the spike's code: identity, subst, policy, sources (file, WIF, GitHub App),
                               grants, grant watch + status, egress dialer, Check handler, server
internal/authz/testdata/       catalog and grant fixtures (copied, no local secrets needed)
deploy/crds/angband.io_agentgrants.yaml   generated, committed
images/angband-authz/Dockerfile
.github/workflows/ci.yml
```

`spike/` keeps its own `go.mod`, so the root module doesn't include it, and `go test ./...` at the root skips it.

## Steps

Each step is a commit.

### 1. Root module and tool pins

- `go.mod` at the root, with the spike's dependency versions.
- Pin the tools with `tool` directives so CI and laptops use the same versions: `controller-gen`, `staticcheck`, `govulncheck`, `setup-envtest`.
- A `Makefile` that only calls `go tool …`, so no tool needs a separate install.

### 2. Copy angband-authz into `internal/authz` + `cmd/angband-authz`

- Copy the files, change `package main` to `package authz`, and export what `main` needs.
- Move the wiring out of `main.go` into `internal/authz/server.go` as `Run(ctx, Config)`. `cmd/angband-authz/main.go` only reads the environment into `Config`. It keeps the same variable names, including the old alias `ANGBAND_WIF_MAX_CACHE`.
- Replace the spike-file dependencies in `grants_file_test.go` with fixtures in `testdata/`: a rendered catalog with placeholder IDs, and the grants file. These tests then run in CI without any local secret.
- **Check:** every spike unit test passes unchanged, apart from package and path edits. Compare test counts: `go test -v` lists the same test names before and after.

### 3. Typed `AgentGrant` API

- `api/v1alpha1` types with kubebuilder markers reproducing the spike's CRD:
  - the name rule (DNS label, at most 63 characters), as a type-level `XValidation`;
  - `secrets` (a set, at most 32, the pattern `^[A-Z][A-Z0-9_]*$`);
  - `hosts` (a set, 1–32, the host pattern);
  - `expiresAt` (`metav1.Time`);
  - `scopes` (a map with at most 32 entries; `repositories` is a set of 1–32);
  - the CEL rule "every scope names a granted secret";
  - the printer columns;
  - the status subresource.
- Status: `conditions []metav1.Condition`, the standard type. It's stricter than the spike's schema: `reason`, `message` and `lastTransitionTime` are required, and `reason` has a pattern. Check that the status writer always sets all of them. Our reasons (`Valid`, `UnknownSecret`, `ScopeNotAllowed`, `Invalid`, `NoCatalog`) already match the pattern.
- angband-authz decodes informer objects into the typed `v1alpha1.AgentGrant` (still from the dynamic informer, through `runtime.DefaultUnstructuredConverter`), then maps them to the internal grant. The JSON round trip goes away. The status writer keeps writing only when something changes.
- Generate the CRD into `deploy/crds/` with `make generate`.

### 4. Prove the generated CRD behaves like the spike's

Comparing the YAML text isn't enough: descriptions, field order and the condition schema differ legitimately. Check behaviour instead:
- **An envtest test** (a real `kube-apiserver` and `etcd`, through `setup-envtest`) installs the generated CRD and submits a table of objects. Each must be accepted or rejected as the spike's CRD does:
  - a valid grant;
  - a bad name;
  - a lower-case secret;
  - an empty `hosts`;
  - a host with a scheme or port;
  - 33 secrets;
  - a scope naming an ungranted secret;
  - a bad repo name;
  - a bad `expiresAt`.
- **Control:** run the same table against the spike's hand-written CRD in the same test. It must give the same answers. That proves the table discriminates and that both CRDs agree.
- A short schema diff of the two CRDs in the PR description, with every difference explained.

### 5. Image

- `images/angband-authz/Dockerfile`:
  - multi-stage, built from the root module (`go build ./cmd/angband-authz`);
  - `CGO_ENABLED=0`, `-trimpath`;
  - distroless `static:nonroot`, pinned by digest;
  - user 65532.
- Tests no longer run inside the image build; CI runs them once.
- Multi-arch: `linux/amd64` and `linux/arm64` (OrbStack on Apple silicon is arm64).
- Labels: `org.opencontainers.image.source` and `revision`.

### 6. CI (`.github/workflows/ci.yml`)

| Job | When | What |
|-----|------|------|
| `test` | every PR and push | `go vet ./...`, `go test -race ./...` (including envtest), `staticcheck ./...` |
| `verify` | every PR and push | `make generate`, then `git diff --exit-code` (the CRD and deepcopy are committed and current); `go mod tidy -diff` |
| `vuln` | every PR and push, plus weekly | `govulncheck ./...` |
| `secrets` | every PR and push | `gitleaks` over the commits being pushed (the repo is public) |
| `image` | PRs: build only. `master`: build and push | `ghcr.io/cheleb/angband-authz`, tagged with the commit SHA and `master` |

- Actions pinned by commit SHA, and minimal `permissions:`: `contents: read`, plus `packages: write` only for the push on `master`.
- Go version read from `go.mod`, with the module cache enabled.

### 7. Prove no behaviour changed, on the cluster

- Build the new image locally, swap it into the spike's angband-authz Deployment, and run the **full spike suite** (`./tests.sh`, phases 1–9 and 8b, expecting 109/109). This changes the running Deployment only, not the spike's files.
- That needs the **generated** CRD in place of the spike's. Applying it is a cluster-scoped change, so **you apply it**: `kubectl apply -f deploy/crds/angband.io_agentgrants.yaml`.
- Afterwards, restore the spike's image and CRD, or keep the new ones; both work, which is the point.
- Record the run in the PR.

## Done when

- [x] `go test ./...` at the root passes, with the same unit tests as the spike plus the envtest CRD table.
- [x] Both CRDs give the same answers to the envtest table.
- [x] CI is green on the PR: test, verify, vuln, image build.
- [x] After the merge, CI pushes `ghcr.io/cheleb/angband-authz:<sha>` for both architectures (8bee0d8: amd64 + arm64, public, linked to the repo).
- [x] The spike suite passes 109/109 with the new image and the generated CRD.
- [x] Lessons added to `docs/learnings.md`.

## Result (2026-12-01)

| Check | Result |
|---|---|
| Unit tests in the new layout | 55/55, the same names and results as the spike (then +1 decoding test, −1 unused helper) |
| envtest: 26 grants, generated CRD vs the spike's (control) | the expected answer for each, and the two agree; 2 rules removed → exactly 2 failures |
| Status writes under `metav1.Condition` | accepted; dropping `lastTransitionTime` → rejected |
| Product dependencies | unchanged (k8s.io 0.37.3, grpc 1.85.0, go-control-plane 1.40.0) |
| CI on the PR | test, verify, vuln, secrets, image (amd64 + arm64): all green |
| **The spike suite with the new image and the generated CRD** | **109/109 in one run** (856 s; T48 opt-in, skipped as always) |

Small, intentional differences from the spike:
- `Run` stops gracefully on SIGTERM;
- status uses `metav1.Condition`;
- `ANGBAND_LISTEN` (default `:9000`).

## Not in phase 0

Helm chart, ArgoCD and namespaces (phase 1); certificates (phase 2); the secret store (phase 3); replicas, leader election and metrics (phase 4); end-to-end tests in Go (phase 5); the CLI (phase 6). Phase 0 changes no angband-authz behaviour, even small fixes. Anything found goes into a list for phase 4.

## Decisions for you

| # | Question | Proposed |
|---|----------|----------|
| 1 | The image's visibility | **Decided: public**, like the repo (recreated public on 2026-12-01). No pull secret needed. |
| 2 | Where phase plans live | `plans/phase-N-*.md`, linked from `PLAN.md` |
| 3 | Image name | `ghcr.io/cheleb/angband-authz` |

## Risks

- **`controller-gen` can't express a rule exactly.** For example, the root-level name rule on `metadata.name`, or the set semantics on map values. Fallback: a small post-generation patch (kustomize) applied in `make generate`, with the envtest table proving the result.
- **Switching to `metav1.Condition` rejects status writes** that leave a field empty. The envtest table covers a status update too.
- **envtest binaries for Kubernetes 1.36 might not be published yet.** Fallback: the newest available version, noted in the PR.
