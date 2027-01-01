# Code Summary — u2-tenancy-manager

## Overview

Implemented Unit **U2 TenancyManager** on the shared operator module
(`platform/operator`, `monitoring.platform.io/operator-core`, Go 1.26 /
controller-runtime v0.25.3) together with the matching CRD/RBAC/Helm/OLM
manifests and documentation. Work is limited to `platform/operator/`,
`config/`, `docs/` and `aidlc/` record files.

## Files created / modified

### API types and generated manifests
- `platform/operator/api/v1alpha1/tenant_types.go` — Contract 1 extensions:
  CR-1 `rateLimits.cardinalityLimit`/`queryConcurrencyLimit`; CR-2
  `retention.{metricsDays,logsDays,tracesDays}`, `dataClassification[]`,
  `deletionRequested`, `deletionDecisionRef`; CR-4 proposed `suspended`;
  status `quotaEnforcementStatus`, `rateLimitEnforcementStatus`,
  `deletionStatus`, `deletionDecisionId`; phase/status constants.
- `platform/operator/api/v1alpha1/namespacemapping_types.go` — new
  cluster-scoped `NamespaceMapping` CRD (`tenantId`, `namespace`,
  `mappingType` owned/mapped, `ownedByTenant`; status Pending/Active/Conflict,
  message, observedGeneration, conditions).
- `platform/operator/api/v1alpha1/ebpfagentpolicy_types.go` — new
  cluster-scoped `EbpfAgentPolicy` CRD (CR-3: enabled default false,
  serviceAccountName default `ebpf-agent`, minimalPrivileges,
  isolatedFromOperatorRBAC default true, imageHardeningValidated default false,
  securityTestRef; status validated/observedGeneration/conditions).
- `platform/operator/api/v1alpha1/zz_generated.deepcopy.go` and
  `config/crd/bases/monitoring.platform.io_{tenants,namespacemappings,ebpfagentpolicies}.yaml`
  regenerated with `make generate manifests`.
- `platform/operator/api/v1alpha1/tenancy_types_test.go`.

### Core tenancy logic (`platform/operator/internal/tenancy/`)
- `validation.go` — `ValidateTenantSpec`, `ValidateNamespaceMappingSpec`,
  `ValidateEbpfAgentPolicySpec`, `ValidateDeletionDecision`,
  `RetentionOrDefault` (defaults 90/30/30; minimum 1 when set), secret-free
  actionable errors.
- `index.go` — concurrency-safe namespace ownership/mapping `Index`
  (owned > mapped, first-mapping-wins, deterministic rebuild/unregister,
  `ErrNamespaceOwned`, `ErrNamespaceAlreadyMapped`, `ErrTenantScopeRequired`,
  `ErrCrossTenantAccess`, `CheckQueryScope`).
- `rbac.go` — viewer/operator/admin permission sets, `AuthorizeRole`,
  `Authorizer` with fail-closed resolution and per-decision audit hook,
  `StaticRoleResolver`/`KubeRoleResolver` (live read, role changes effective
  next request), `RoleBindingForTenant`/`RoleBindingsForTenant` using
  namespace-scoped RoleBindings against built-in `view`/`edit`/`admin`
  ClusterRoles (never `cluster-admin` or `ClusterRoleBinding`).
- `limits.go` — per-tenant `Enforcer`: quota status/check
  (`ErrQuotaExceeded`), requests-per-minute token bucket, daily ingest budget,
  cardinality and query concurrency limits (`ErrRateLimited`), suspension
  (`ErrTenantSuspended`), breach callbacks, noisy-neighbour isolation.
- `admission.go` — `ResourceAdmissionEvaluator` implementing
  `ports.DecisionEvaluator`; validates Tenant, NamespaceMapping and
  EbpfAgentPolicy create/update, checks namespace ownership conflicts and
  immutable `AuditDecisionRecord` existence for explicit deletion (fail-closed
  on lookup errors), delegates all other resources to the next evaluator
  (default `ports.DenyAllEvaluator`); integrates with U1's admission Handler
  which keeps mandatory `AuditDecisionRecord` writes and the fail-closed budget.
- `scope_api.go` — Contract 8/22/26 HTTP API: `GET /api/v1/tenancy/status`,
  `GET /api/v1/tenancy/namespaces/{namespace}/ownership`,
  `GET /api/v1/tenancy/tenants/{tenantId}/scope`, `KubeScopeProvider`,
  `ScopeAuthorizer`/`DenyAllAuthorizer`/`KubeAuthorizer`
  (TokenReview+SubjectAccessReview, fail-closed), per-client token-bucket rate
  limiter (100 req/s burst 200, `TENANCY_API_RATE_LIMIT_RPS`), error schema
  `{code,message,requestId,details}`, secret redaction, tenant filtering.
- `metrics.go` — all 14 required `tenancy_*` Prometheus collectors,
  nil-safe helpers.
- `reconciler.go` — `TenantReconciler` (finalizer, validation, ownership
  conflict checks, owned NamespaceMapping reconciliation, namespace-scoped
  RoleBindings, ResourceQuota/LimitRange reconciliation, quota/rate status and
  change events, suspend/resume, default delete retention, explicit audited
  deletion with `ErasureHandoff` and DeletionStatus lifecycle, Forbidden
  terminal condition/Event with no retry), `NamespaceMappingReconciler`
  (owned/mapped precedence, first-mapping-wins conflicts, no workload
  mutation), `EbpfAgentPolicyReconciler` (disabled inactive validation,
  enabled hardening/isolation validation, failure metric), `SetupWithManager`
  for each.
- `bdd_tenancy_test.go` — BDD scenarios written before the user-facing/security
  implementation covering US4.1–US4.7, US5.5 and US10.3 U2 portion.
- Unit tests: `validation_test.go`, `index_test.go`, `rbac_test.go`,
  `limits_test.go`, `admission_test.go`, `scope_api_test.go`, `metrics_test.go`,
  `reconciler_test.go` (table-driven, fake clients/clocks, happy path + edge
  and error paths per component).

### Wiring, manifests, docs
- `platform/operator/cmd/manager/main.go` — registers new scheme types
  (automatic via `v1alpha1`), wires tenancy metrics/index/enforcer and the three
  reconcilers, wraps the admission evaluator with
  `tenancy.NewResourceAdmissionEvaluator(ports.DenyAllEvaluator{}, cl)`, adds
  the dedicated tenancy API TLS listener on `--tenancy-api-bind-address`
  (default `:8445`) using the shared certificate (with `tenancy-manager`
  DNS SANs added).
- `config/rbac/role.yaml`, `config/olm/csv.yaml`,
  `config/helm/operator-core/values.yaml`, `docs/rbac-matrix.md` — least
  privilege U2 rules; delete allowed only on U2-owned child kinds
  (`namespacemappings`, `rolebindings`, `resourcequotas`, `limitranges`);
  `authentication.k8s.io/tokenreviews` create and
  `authorization.k8s.io/subjectaccessreviews` create for the scope API;
  `rbac.authorization.k8s.io/clusterroles` `bind` scoped by resourceNames to
  `view`, `edit`, `admin` so tenant namespace RoleBindings pass escalation
  prevention without `escalate` or privileged administrator binding.
- `config/crd/kustomization.yaml` — includes `namespacemappings` and
  `ebpfagentpolicies` CRD bases so the default kustomize install ships all 14
  CRDs; `platform/operator/test/e2e/run.sh` CRD wait list updated to match.
- `config/webhook/webhook.yaml` — adds a `monitoring.platform.io` `v1alpha1`
  webhook rule for `tenants`, `namespacemappings` and `ebpfagentpolicies`
  (`CREATE`, `UPDATE`, `DELETE`) so tenancy admission validation runs in-cluster.
- `platform/operator/internal/tenancy/admission.go`,
  `internal/ports/evaluator.go`, `internal/admission/handler.go` — tenancy
  admission evaluator implements `ports.CacheBypassEvaluator` and the U1
  admission Handler skips decision-cache read/write for tenancy resources so
  ownership/decision state changes cannot leave a stale cached allow/deny.
- `config/tenancy/{service.yaml,networkpolicy.yaml,kustomization.yaml}`,
  `config/manager/manager.yaml` (containerPort 8445),
  `config/helm/operator-core/templates/{deployment.yaml,service.yaml,NOTES.txt}`,
  `config/default/kustomization.yaml` — Service `tenancy-manager` port 8443 →
  targetPort 8445, explicit ingress NetworkPolicy for 8445; Helm chart notes
  file renamed to uppercase `NOTES.txt` so `helm template`/`helm install`
  render cleanly.
- `docs/tenancy.md` — ownership precedence, suspend/delete/retention, RBAC role
  matrix, eBPF policy validation, Contract 8/22/26 endpoints and deviations;
  `docs/network-policy.md` — documents the 8445 tenancy-manager ingress policy,
  source selectors, Service port mapping and per-install patch guidance.
- Test-harness updates required by the new rules: `internal/rbac/rbac_test.go`
  and `internal/manifest/manifest_test.go` allow `delete` only on U2-owned child
  kinds while keeping no-wildcard/no-cluster-admin/no-deletecollection/no-delete
  on user data/audit/namespaces, assert the scoped `clusterroles` bind /
  tokenreviews / subjectaccessreviews permissions, assert every generated CRD
  base is in `config/crd/kustomization.yaml`, and assert the webhook rules cover
  tenancy kinds and CREATE/UPDATE/DELETE; `internal/architecture/architecture_test.go`
  exempts `internal/tenancy/admission.go` (resource-aware tenancy CRD validation
  wrapper, not a concrete U5/U6 policy/vulnerability adapter).

## Deviations and assumptions

- **Assumption — CR-1/CR-2/CR-4 Tenant fields:** implemented as optional fields
  on the `Tenant` CRD so validation, retention/deletion, suspend and validators
  function. CR-1 and CR-2 require U1 contract-owner ratification; `suspended`
  is an additional proposed Contract 1 amendment **CR-4**.
- **Assumption — CR-3 EbpfAgentPolicy:** implemented as a cluster-scoped CRD
  with the Infrastructure Design schema; requires U1 CRD-framework owner and
  U11-consumer ratification before cross-unit use. U11 owns the DaemonSet.
- **Assumption — dedicated tenancy API port:** U1's internal metrics/health
  server already binds pod port 8444, so the tenancy API listener binds pod
  port **8445** while Kubernetes Service `tenancy-manager` keeps contracted
  port **8443** → targetPort 8445. No U1 port was changed; serving certificate
  gains `tenancy-manager.<namespace>.svc[.cluster.local]` SANs.
- **Assumption — admission integration:** U2 validation is a resource-aware
  `ports.DecisionEvaluator` wrapper; U1's Handler keeps mandatory audit and
  fail-closed budget. Non-tenancy resources still delegate to
  `DenyAllEvaluator` until U5/U6 adapters exist.
- **Test suite updates:** the two RBAC tests and the architecture test were
  adjusted minimally as described above to permit the U2-owned child cleanup
  delete verbs and the tenancy admission validation wrapper; all other
  least-privilege and boundary invariants are unchanged.

## Verification

Approved Construction Verification Command executed:

```
make -C platform/operator test test-architecture test-contracts verify-manifests coverage-check
```

Results:
- `go test ./... -count=1 -race -covermode=atomic -coverprofile=coverage.out` — all packages PASS (including `internal/tenancy` at **87.4%** statement coverage; `-race` clean).
- `test-architecture` — all 5 architecture tests PASS.
- `test-contracts` — all contract tests (`internal/contracts`) and RBAC matrix/CSV/Helm/invariant tests (`internal/rbac`) PASS.
- `verify-manifests` — CRD manifests and deepcopy are up to date (no drift).
- `coverage-check` — **84.73% (4554/5375)** statement coverage excluding generated code, floor 80.00% — PASS.
- `gofmt -l cmd api internal test` clean; `go vet ./...` clean.
- `helm template operator-core config/helm/operator-core` renders cleanly (exit 0); `helm lint config/helm/operator-core` passes; `kubectl kustomize config/default` renders all 14 CRDs including `namespacemappings` and `ebpfagentpolicies`.
- Tenancy admission cache-bypass regression test `TestResourceAdmissionEvaluatorBypassesDecisionCacheOnStateChange` passes (conflicting Tenant appearing after cached allow denies the next identical request; both decisions audited).

Optional deeper gates not executed in this environment (unavailable external
tooling):
- `make -C platform/operator test-integration` — envtest assets not provisioned (`setup-envtest`).
- `make -C platform/operator test-e2e` — kind/Docker cluster not used.
- `make -C platform/operator lint` — `golangci-lint` not installed.
- `make -C platform/operator security` — `govulncheck` not installed.
