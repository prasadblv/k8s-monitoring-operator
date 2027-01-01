# Unit Test Instructions — u1-operator-core

## Prerequisites
- Go latest stable supported toolchain on PATH.
- `controller-gen`, `envtest` binaries installed via `make setup` (uses controller-runtime setup-envtest; air-gap mirror supported via `KUBEBUILDER_ASSETS`).
- Docker + kind (or k3d) for E2E tests only.

## Commands (run from repository root / `platform/operator` as configured by Makefile)
1. Generate/verify manifests and mocks:
   - `make manifests generate verify-manifests`
2. Unit tests (table-driven, race-enabled for controller/concurrency packages, coverage profile):
   - `make test` → `go test ./... -count=1 -race -covermode=atomic -coverprofile=coverage.out`
3. Integration tests (envtest):
   - `make test-integration` → `KUBEBUILDER_ASSETS=$(setup-envtest use -p path) go test ./internal/... -tags=integration -count=1 -race`
4. E2E tests (kind/k3d):
   - `make test-e2e` → builds image, loads into kind, installs CRDs/RBAC/webhook/manifests, runs `test/e2e` Go/shell scenarios including air-gapped network-blocked install and fail-closed admission cases
5. Lint/security gates:
   - `make lint` → `golangci-lint run ./...` (includes gosec, govet, staticcheck, errcheck, ineffassign, unused, revive, gocritic, misspell, bodyclose) + `go vet` + `gofmt`/`goimports` check
   - `make security` → `govulncheck ./...`, secret scan, manifest/image policy checks (hardened pod security context)
6. Coverage floor:
   - `make coverage-check` verifies per-module line coverage ≥80% excluding `zz_generated.*` and generated manifests; `go tool cover -func=coverage.out` summary retained.
7. Architecture/contract checks:
   - `make test-architecture` (no concrete adapter/cloud SDK imports in core) and `make test-contracts` (CRD schema vs Contracts 1–4/6, RBAC matrix drift check).

## Test expectations
- Every test must fail if the asserted behaviour regresses (no vacuous asserts, no `assert True`).
- Each component/file covers happy path and at least two error/edge cases; security-gate BDD scenarios (fail-closed admission + audited reason, explicit deletion audit, tenant/RBAC isolation) are authored before/alongside implementation.
- Tests own their fixtures; no shared mutable state; deterministic clocks/fakes where needed.
- JUnit XML (if `gotestsum` available) and coverage reports retained as CI artifacts; flaky tests quarantined/fixed within one sprint.
