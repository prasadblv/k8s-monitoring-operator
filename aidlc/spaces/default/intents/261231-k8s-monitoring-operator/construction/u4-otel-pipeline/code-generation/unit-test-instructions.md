# Unit Test Instructions — u4-otel-pipeline

## Prerequisites
- Go toolchain on PATH (module `monitoring.platform.io/operator-core` under `platform/operator`).
- `controller-gen` for `make generate manifests verify-manifests` (via `make setup` if absent).
- Optional deeper tools/assets: envtest (`make setup-envtest`), kind/Docker for e2e, `golangci-lint`, `govulncheck`, `helm`, `kubectl`.

## Commands (repository root or `platform/operator`)
1. Generate/verify manifests and deepcopy:
   - `make -C platform/operator generate manifests verify-manifests`
2. Unit/BDD tests (race-enabled, coverage profile):
   - `make -C platform/operator test` → `go test ./... -count=1 -race -covermode=atomic -coverprofile=coverage.out`
3. Coverage floor:
   - `make -C platform/operator coverage-check` → ≥80% line coverage excluding generated code.
4. Architecture/contract checks:
   - `make -C platform/operator test-architecture` (port/adapter + boundary tests)
   - `make -C platform/operator test-contracts` (CRD schemas + RBAC drift)
5. Approved Construction Verification Command:
   - `make -C platform/operator test test-architecture test-contracts verify-manifests coverage-check`
6. Optional deeper gates when available:
   - `make -C platform/operator test-integration` (envtest; setup-envtest assets)
   - `make -C platform/operator test-e2e` (kind/k3d; Docker+kind)
   - `make -C platform/operator lint` (golangci-lint + vet + gofmt)
   - `make -C platform/operator security` (govulncheck + secret scan + manifest policy)
   - `helm template`/`helm lint` and `kubectl kustomize config/default`.

## Test expectations
- BDD scenarios in `platform/operator/internal/otel/bdd_otel_test.go` encode US3.1–US3.6, US2.5 and Contract 10 behaviours before implementation: collector valid/invalid config preserves previous pipeline; OTLP gRPC+HTTP receivers/sampling/correlation; auto-instrumentation allowlist / no mutation unmatched / unsupported; tenant attribution/quarantine/isolation; streaming adapters switch/no-cloud/buffer/DLQ; batch SM-4/OSS default/backpressure; cardinality overflow/noisy-neighbour; relabel/downsample/retention; CNI/CSI adapter isolation/unsupported vendor AdapterStatus; Contract 10 401/403/503/TLS/TooManyPipelines.
- Table-driven unit tests co-located `*_test.go`, deterministic fake clients/stub HTTP/Kafka/backends/clock; happy path + ≥2 edge/error paths each component; non-vacuous.
- Reconciler tests use controller-runtime fake client with new CRDs/events and verify status/conditions/observedGeneration/owned children/owner-label guard/Forbidden terminal/invalid preserve/no Secret watch/watch RBAC; envtest/kind extend when assets available.
- Security tests verify least-privilege RBAC matrix/no Secret list-watch, secret-free errors/logs/status, TLS/CA/mTLS config/SAN/reload, tenant isolation, pinned image allowlist, no cloud SDK default.
- No vacuous tests; every test must fail if asserted behaviour regresses. Coverage/race/gofmt/vet clean before completion; JUnit/coverage artifacts retained in CI when available.
