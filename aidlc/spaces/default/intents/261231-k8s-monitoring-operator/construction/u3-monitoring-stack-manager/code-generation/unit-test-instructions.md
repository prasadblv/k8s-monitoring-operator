# Unit Test Instructions — u3-monitoring-stack-manager

## Prerequisites
- Go toolchain on PATH (module `monitoring.platform.io/operator-core` under `platform/operator`).
- `controller-gen` available for `make generate manifests verify-manifests` (via `make setup` if absent).
- Optional deeper tools/assets: envtest (`make setup-envtest`), kind/Docker for e2e, `golangci-lint`, `govulncheck`, `helm`, `kubectl` (kustomize render checks).

## Commands (repository root or `platform/operator`)
1. Generate/verify manifests and deepcopy:
   - `make -C platform/operator generate manifests verify-manifests`
2. Unit/BDD tests (race-enabled, coverage profile):
   - `make -C platform/operator test` → `go test ./... -count=1 -race -covermode=atomic -coverprofile=coverage.out`
3. Coverage floor:
   - `make -C platform/operator coverage-check` → ≥80% line coverage excluding generated code (`zz_generated.*`, generated manifests).
4. Architecture/contract checks:
   - `make -C platform/operator test-architecture` (port/adapter + boundary tests)
   - `make -C platform/operator test-contracts` (CRD schema vs Contracts 1–4/6 + MonitoringStack Contract 2 extensions + RBAC matrix drift).
5. Approved Construction Verification Command (single command):
   - `make -C platform/operator test test-architecture test-contracts verify-manifests coverage-check`
6. Optional deeper gates when available:
   - `make -C platform/operator test-integration` (envtest; requires setup-envtest assets)
   - `make -C platform/operator test-e2e` (kind/k3d; requires Docker + kind)
   - `make -C platform/operator lint` (requires golangci-lint; golangci-lint + go vet + gofmt)
   - `make -C platform/operator security` (requires govulncheck; secret scan + manifest policy check)
   - `helm template`/`helm lint` and `kubectl kustomize config/default` render checks (if binaries available).

## Test expectations
- BDD scenarios in `platform/operator/internal/monitoring/bdd_monitoring_test.go` encode US2.1–US2.4 user-facing/security-gate behaviours before implementation: managed separate workloads/Grafana AGPL boundary, attach validation/no fallback, starter dashboards + tenant dashboard isolation + drift, valid/invalid tenant alert rules + routing matcher, status API 401/403/TLS/TooManyStacks, TenantQueryProxy forged/cross-tenant rejection, cache transform retained/dropped fields, cert/secret rotation/no-leak.
- Unit tests are table-driven, co-located `*_test.go`, deterministic (fake Kubernetes client, stubbed Grafana/Prometheus/Alertmanager HTTP servers, fake clock), each asserting concrete behaviour or error path (happy path + ≥2 edge/error cases per component).
- Reconciler tests use controller-runtime fake client with MonitoringStack CRDs/events and verify status/conditions/observedGeneration/owned children/owner-label guard/Forbidden terminal/ExternalQueueSaturated/attach no fallback/rule ConfigMap preservation/AlertmanagerConfig preservation/Mimir prerequisite/proxy ingress condition; envtest/kind extend when assets available.
- Security tests verify AGPL import/binary boundary, least-privilege RBAC/secret exception/controller guard, secret-free errors/logs/status, tenant isolation across dashboards/rules/AlertmanagerConfig/proxy, status API TLS/auth, cert SAN/rotation/reload, no secrets in fixtures/logs.
- No vacuous tests; every test must fail if asserted behaviour regresses. Coverage/race/gofmt/vet clean before completion; JUnit/coverage artifacts retained in CI when available.
