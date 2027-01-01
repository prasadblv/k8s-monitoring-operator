# NFR Requirements — Technology Stack Decisions (u2-tenancy-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u2-tenancy-manager workflows WF-1..WF-7, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR8.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Decisions
| Area | Decision | Rationale | Alternatives rejected |
|---|---|---|---|
| Language/framework | Go + controller-runtime/Open Operator SDK; U2 controllers in `internal/tenancy` with CRD API types in `api/v1alpha1` | Shared with U1 operator framework; efficient, strongly typed; team strength | Rust/Java/Python controllers |
| API/RBAC | Tenant CRD (`monitoring.platform.io/v1alpha1`), NamespaceMapping/RBACRoleBinding/Kubernetes RoleBindings/ResourceQuota/LimitRange via standard K8s APIs | Native GitOps/RBAC interoperability; no custom auth store | Custom auth DB; external IAM |
| Candidate contract amendments | CR-1: add `rateLimits.cardinalityLimit`, `rateLimits.queryConcurrencyLimit` to Tenant CRD schema; CR-2: add `retention.metricsDays/logsDays/tracesDays`, `dataClassification[]`, `deletionRequested`, `deletionDecisionRef` to Tenant CRD spec; retention/metrics/logs/traces/status mapping per Contract 26 | Required by functional design and Contract 26; must be agreed with U1 (Contract 1 owner) before implementation | Unmodeled annotations/private fields |
| Persistence | Kubernetes API/etcd only; no external database | Air-gap friendly, HA, no new datastore | Redis/PostgreSQL for tenancy state |
| Toolchain/testing | Go table-driven tests, envtest integration, kind/k3d e2e; golangci-lint/gosec/govulncheck config from U1; 80% coverage | Team practices and shared toolchain | Manual-only testing |

## Compatibility and toolchain requirements
| ID | Requirement | Target | Verification | Source |
|---|---|---|---|---|
| NFR6.1 | Kubernetes support | Kubernetes 1.27+; standard RBAC/ResourceQuota/LimitRange APIs | envtest/kind version matrix | NFR6.1 |
| NFR6.3 | Architecture support | amd64 and arm64 via U1/U15 multi-arch images | Multi-arch image build/test | NFR6.3 |
| NFR6.5 | Installation | U2 packaged in operator Helm/manifests/OLM via U15 | Helm template/kubeconform tests | NFR6.5 |
| NFR6.6 | Air-gapped operation | No external network/service; works with offline OCI bundle | Air-gapped kind test | NFR6.6 |
| NFR7.3 | Tenant CRD/API documentation | CRD/API docs with examples versioned with releases; docs lint/link check | Docs check in CI | NFR7.3 |
| NFR8.1 | Coverage floor | 80% line coverage per module excluding generated code | CI coverage gate | NFR8.1 |
| NFR8.2 | Test ladder | BDD for tenant/security behaviours + unit/envtest/kind e2e + tenant-isolation suite; go test -race for controllers | CI test matrix | NFR8.2 |
| NFR8.3 | Toolchain/linters | gofmt/goimports, golangci-lint/gosec/govulncheck, YAML/Helm kubeconform/kube-linter/hadolint/actionlint; Critical/High block | CI lint job | NFR8.3 |
| NFR8.4 | Port/adapter boundary | Tenancy core uses defined interfaces; no concrete adapter/cloud SDK imports | Architecture import test | NFR8.4 |
| NFR8.5 | Regression/flake discipline | Reproducing regression per defect; flake tracking; JUnit/coverage artifacts | CI artifact retention; review checklist | NFR8.5 |
| NFR8.6 | API/CRD compatibility | Versioning/deprecation/upgrade tests from previous minor for Tenant CRD | Upgrade fixture CI | NFR8.6 |
