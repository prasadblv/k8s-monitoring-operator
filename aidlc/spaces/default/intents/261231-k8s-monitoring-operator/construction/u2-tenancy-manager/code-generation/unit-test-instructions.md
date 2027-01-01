# Unit Test Instructions — u2-tenancy-manager

## Prerequisites
- Go toolchain on PATH (module `monitoring.platform.io/operator-core` under `platform/operator`).
- `controller-gen` available for `make generate manifests verify-manifests` (installed through `make setup` if absent).
- Optional external tools for deeper gates: envtest assets (`make setup-envtest`), kind/Docker for e2e, `golangci-lint`, `govulncheck`; the verification command below does not require them.

## Commands (repository root or `platform/operator` as configured)
1. Generate/verify manifests and deepcopy:
   - `make -C platform/operator generate manifests verify-manifests`
2. Unit/BDD tests (race-enabled, coverage profile):
   - `make -C platform/operator test` → `go test ./... -count=1 -race -covermode=atomic -coverprofile=coverage.out`
3. Coverage floor:
   - `make -C platform/operator coverage-check` → ≥80% line coverage excluding generated code (`zz_generated.*`, generated manifests).
4. Architecture/contract checks:
   - `make -C platform/operator test-architecture` (port/adapter import boundaries)
   - `make -C platform/operator test-contracts` (CRD schema vs Contracts 1–4/6 + U2 CRDs, RBAC matrix drift)
5. Approved Construction Verification Command (single command):
   - `make -C platform/operator test test-architecture test-contracts verify-manifests coverage-check`
6. Optional deeper gates when available:
   - `make -C platform/operator test-integration` (envtest; requires setup-envtest assets)
   - `make -C platform/operator test-e2e` (kind/k3d; requires Docker + kind)
   - `make -C platform/operator lint` (requires golangci-lint; runs `golangci-lint run`, `go vet`, gofmt check)
   - `make -C platform/operator security` (requires govulncheck; secret scan + manifest policy check)

## Test expectations
- BDD scenarios in `platform/operator/internal/tenancy/bdd_tenancy_test.go` encode US4.1–US4.7, US5.5, US10.3 (U2 portion) user-facing and security-gate behaviours before implementation.
- Unit tests are table-driven, co-located `*_test.go`, deterministic (fake clients/clocks, no shared mutable fixtures), and each asserts a concrete behaviour or error path (happy path + at least two edge/error cases per component).
- Controller tests use controller-runtime fake client with the new CRDs registered and verify conditions/events/status, default-delete retention vs explicit audited deletion, namespace conflict precedence, quota/rate limit statuses, Forbidden terminal handling, eBPF policy validation; envtest/kind integration extend the same fixtures when assets are available.
- Security tests verify fail-closed admission invalid Tenant/no partial state, mandatory audit path via U1 admission Handler, explicit deletion without immutable AuditDecisionRecord refused, viewer write/admin denied, unscoped/cross-tenant queries denied, no cluster-admin/wildcards in U2 RBAC, no secrets in errors/status/logs.
- No vacuous tests; every test must fail if the asserted behaviour regresses. Coverage/race/gofmt/vet clean before completion; JUnit/coverage artifacts retained in CI when available.
