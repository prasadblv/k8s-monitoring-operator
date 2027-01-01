# Infrastructure Design — CI/CD Pipeline (u2-tenancy-manager)

## Sources
- [security-design] NFR Design — security-design.md
- [performance-design] NFR Design — performance-design.md
- [scalability-design] NFR Design — scalability-design.md
- [reliability-design] NFR Design — reliability-design.md
- [observability-design] NFR Design — observability-design.md
- [logical-components] NFR Design — logical-components.md
- [components] Domain Design — components.md
- [functional-spec] Functional Design — functional-spec.md
- [contract-summary] Contract Design — contract-summary.md

## Pipeline stages (U2 contributions to operator/root CI)
| Stage | Checks / tools | Gate |
|---|---|---|
| 0. BDD scenario gate & coverage/race | BDD scenarios authored before implementation for user-facing and security-gate behaviour (Tenant isolation, audited deletion, namespace conflict, viewer denial); `go test ./... -count=1 -race -covermode=atomic` with ≥80% line coverage floor excluding generated code and no coverage decrease vs base; `go test -race` for controllers/concurrency; JUnit XML/coverage artifacts retained | BDD missing/failing, test/race failure, coverage <80% or decrease blocks PR |
| 1. Tenant/CRD validation tests | Go table-driven unit tests for Tenant/NamespaceMapping/RBAC/quota/retention/EbpfAgentPolicy entities; admission validation invalid Tenant/quota/rateLimits/namespace conflict/deletion ref; eBPF policy validation (separate ServiceAccount, minimal capabilities, disabled by default, hardening); no partial state | Failing test blocks PR |
| 2. RBAC matrix drift | Compare TenantManager RBAC manifests (Role/ClusterRole/RoleBindings) with docs/rbac-matrix.md; reject cluster-admin/wildcards; no new verb/resource without matrix update; viewer/operator/admin permission set checks | Drift/privilege block PR |
| 3. Tenant isolation security suite | CI test matrix exercises Grafana/AggregationAPI/CLI/chatbot query paths with two tenants; unscoped query rejected; fails on any cross-tenant access or missing path | Any cross-tenant leak blocks PR (security gate) |
| 4. envtest integration | Tenant lifecycle create/invalid/no partial state; namespace mapping/conflicts/owned precedence; suspend/delete retention; explicit deletion audited record requirement; quota/rate statuses Exceeded/Throttled; RBAC RoleBindings no cluster-admin; Contract 26 scope response fields | Failure blocks PR |
| 5. Contract/compatibility | CRD schema vs Contract 1 amendments CR-1/CR-2 (fields cardinalityLimit/queryConcurrencyLimit/retention/deletion fields) and proposed CR-3 `EbpfAgentPolicy` schema diff check; Tenant CRD conversion round-trip tests (v1alpha1 ↔ any added version) and served-version/deprecation policy tests; Contract 8/22/26 response schema tests; Contract 1/CRD-framework change-control check that CR-1/CR-2 (U1) and CR-3 (U1 owner, U11 consumer) are ratified before merge; contract docs updated before merge | Contract drift/unratified amendment blocks PR |
| 6. Kind/e2e | Deploy operator from Helm/manifests; create Tenant CR/RBAC/quotas; map existing namespace without workload restart; conflict rejection; tenant-isolation e2e; upgrade fixture preserves Tenant CR/RBAC/quota/retention; air-gapped bundle test | Failure blocks PR/release |
| 7. Performance/noisy neighbour | Reconcile P95 ≤1s fixture; two-tenant noisy-neighbour load test (tenant A breach does not degrade B); index memory budget check | Regression >10% blocks merge |
| 8. Lint/security | gofmt/golangci-lint/gosec/govulncheck; secret scan; manifest/Helm/kubeconform/kube-linter; docs lint/SECURITY.md (shared U15); Critical/High block. Shared supply-chain gates inherited from the U1/U15 pipeline (not duplicated in U2): SBOM generation (CycloneDX), image signing/provenance attestation, license compatibility/AGPL gate, dependency SCA and container image vulnerability scan | Failure/Critical or High finding blocks PR |
| 9. Release/deploy | Merge to master via PR; GitOps/Helm rolling deployment with U1/U15 chart preserving admission/tenancy controllers; OLM bundle/CSV validation + scorecard inherited from the shared U1/U15 release pipeline (U2 CRD/RBAC additions included in the bundle, validated before release); post-deploy smoke check; rollback previous signed chart/digest; no U2-specific separate release | Per team practices single environment; OLM bundle/CSV validation failure blocks release |

## Secrets and promotion
- No long-lived static credentials; CI uses OIDC/short-lived tokens; Kubernetes Secrets/Vault/KMS at runtime for any credentials; Tenant CRDs/status never store secrets.
- Single environment, trunk-based squash merge to master; no separate staging/prod gate; exceptions require recorded owner+expiry; all tenant isolation/RBAC/quota evidence retained as CI artifacts.
