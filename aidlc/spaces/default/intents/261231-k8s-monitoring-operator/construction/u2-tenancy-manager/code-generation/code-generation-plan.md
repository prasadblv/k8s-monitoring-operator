# Code Generation Plan — u2-tenancy-manager

## Summary
Implements Unit **U2 TenancyManager** in Go on the shared operator module (`platform/operator`), using controller-runtime/Open Operator SDK, CRD API types, validation, namespace-ownership/index logic, RBAC permission sets and reconciliation, quota/rate-limit enforcement state, tenant-scope read APIs (Contracts 8/22/26), tenant/admission validation integrated through U1's mandatory-audit admission evaluator port, eBPF agent policy validation (US5.5 policy portion), tests at comprehensive depth, and generated manifests. Work stays inside `platform/operator/`, `config/`, `docs/`, and `aidlc/` records.

## Traceability to stories/rules
- US4.1 / AC4.1.1–AC4.1.3 / BR1.1–BR1.3: Tenant validation, reconciliation of owned namespaces/RBAC/quotas/rate limits/retention, independent tenant enforcement, fail-closed invalid Tenant admission with no partial state.
- US4.2 / AC4.2.1–AC4.2.3 / BR2.1–BR2.3: NamespaceMapping CRD for existing namespaces, owned precedence over mapped, first-mapping-wins, conflict rejection/reporting, no workload recreation.
- US4.3 / AC4.3.1–AC4.3.3 / BR3.1–BR3.3: suspend/resume phase, default delete retains namespaces/workloads/telemetry, explicit deletion requires immutable AuditDecisionRecord ref validated at admission/reconcile, deletes only U2-owned objects, Status DeletionStatus lifecycle and U14 erasure handoff port.
- US4.4 / AC4.4.1–AC4.4.3 / BR4.1–BR4.3: Quota → ResourceQuota/LimitRange reconciliation; RateLimitPolicy semantics/status; per-tenant enforcer with Throttled/Exceeded statuses and noisy-neighbour isolation; change events.
- US4.5 / AC4.5.1–AC4.5.3 / BR5.1–BR5.3: tenant scope resolution/rejection of unscoped queries; tenant-isolation checks across reusable query-path guard; test fixtures with two tenants.
- US4.6–US4.7 / AC4.6.1–AC4.7.3 / BR6.1–BR6.3, BR7.1–BR7.3: least-privilege RBAC matrix/manifests with drift tests, Forbidden/Unauthorized terminal classification, viewer/operator/admin permission sets, RBAC mapping audit hook, role updates effective next request.
- US5.5 / AC5.5.1–AC5.5.3 / BR8.1–BR8.3: EbpfAgentPolicy CRD and validator (separate ServiceAccount, minimal privileges, isolated from operator RBAC, disabled by default, hardening/security-test evidence required when enabled); U11 owns DaemonSet deployment.
- US10.3 (U2 portion) / AC10.3.1–AC10.3.4 / BR3.3: Tenant retention/deletion fields and Contract 26 scope response; execution/residency/redaction handed to U14.

## Implementation steps

### API types and manifests
- [x] **Step 1 — Extend Tenant CRD (Contract 1 amendments CR-1/CR-2 + suspend field):** in `api/v1alpha1/tenant_types.go` add `TenantRateLimits.CardinalityLimit`, `TenantRateLimits.QueryConcurrencyLimit` (CR-1); `TenantRetentionPolicy`/`TenantSpec.Retention` (metricsDays/logsDays/tracesDays min 1), `TenantSpec.DataClassification []string`, `DeletionRequested bool`, `DeletionDecisionRef string` (CR-2); `TenantSpec.Suspended bool` (CR-4 operational suspend/resume field, documented as an amendment request to U1 Contract 1 in code summary); `TenantStatus` adds `QuotaEnforcementStatus` (`Pending/Enforced/Exceeded`), `RateLimitEnforcementStatus` (`Pending/Enforced/Throttled`), `DeletionStatus` (`NotRequested/Requested/InProgress/Completed/Failed`), `DeletionDecisionId`. Preserve all existing Contract 1 fields/markers.
- [x] **Step 2 — New CRDs (CR-3 for EbpfAgentPolicy):** add `api/v1alpha1/namespacemapping_types.go` (cluster-scoped NamespaceMapping: tenantId, namespace, mappingType enum owned/mapped, ownedByTenant bool, status enum Pending/Active/Conflict, message, observedGeneration, conditions) and `api/v1alpha1/ebpfagentpolicy_types.go` (cluster-scoped EbpfAgentPolicy: enabled default false, serviceAccountName, minimalPrivileges []string, isolatedFromOperatorRBAC default true, imageHardeningValidated default false, securityTestRef, status validated/conditions/observedGeneration); register both in `SchemeBuilder`; generate deepcopy and CRD YAML via `make generate manifests`.
- [x] **Step 3 — RBAC/Service manifests and docs updates:** update `docs/rbac-matrix.md`, `config/rbac/role.yaml`, `config/olm/csv.yaml`, `config/helm/operator-core/values.yaml` for U2 least-privilege rules (Tenant update/patch + status, NamespaceMapping/EbpfAgentPolicy, RoleBindings/ResourceQuota/LimitRange reconcile including cleanup delete limited to U2-owned child kinds; no cluster-admin, no wildcards, no delete on user data); add `docs/tenancy.md` documenting ownership precedence, suspension/delete/retention, RBAC role matrix, eBPF policy validation, and Contract 8/22/26 endpoints.

### Core tenancy logic
- [x] **Step 4 — Validation (`internal/tenancy/validation.go`):** `ValidateTenantSpec` (non-empty unique namespaces, non-negative/valid quantity quotas, non-negative rate limits, retention minimum 1 when set, deletionRequested requires deletionDecisionRef, subject/role validity), `ValidateNamespaceMappingSpec`, `ValidateEbpfAgentPolicySpec`; defaults helpers; secret-free actionable errors.
- [x] **Step 5 — Namespace ownership index (`internal/tenancy/index.go`):** concurrency-safe index resolving owned > mapped, first-mapping-wins conflict detection, namespaces/tenant lookup, explicit `ErrNamespaceOwned`, `ErrNamespaceAlreadyMapped`, `ErrTenantScopeRequired`; deterministic rebuild/unregister.
- [x] **Step 6 — RBAC model (`internal/tenancy/rbac.go`):** documented action permission sets for viewer (read-only), operator (operational writes), admin (tenant/RBAC/policy/quota management); `Authorize(role, action)`; `RoleBindingForTenant` builds namespace-scoped RoleBindings against built-in Kubernetes `view`/`edit`/`admin` ClusterRoles (never cluster-admin/ClusterRoleBinding); subject resolution; audit hook interface for authorization decisions.
- [x] **Step 7 — Limits/enforcer (`internal/tenancy/limits.go`):** per-tenant quota status and rate-limit enforcer (token bucket per tenant for requests/bytes, cardinality and concurrency checks); per-tenant isolation (tenant A breach never affects tenant B); errors `ErrQuotaExceeded` / `ErrRateLimited` with clear tenant messages; `SetQuota`, `SetRateLimits`, status getters, breach callbacks for metrics/status.
- [x] **Step 8 — Tenant admission evaluator (`internal/tenancy/admission.go`):** implements `ports.DecisionEvaluator` as a resource-aware evaluator wrapping the next evaluator; validates Tenant create/update (including namespace conflict against existing Tenants/NamespaceMappings and AuditDecisionRecord existence/immutability for explicit deletion, fail-closed on lookup errors), validates NamespaceMapping/EbpfAgentPolicy create/update; delegates all other resources to the next evaluator (default `ports.DenyAllEvaluator{}`); returns secret-free reasons; relies on U1 admission Handler for mandatory AuditDecisionRecord before response.
- [x] **Step 9 — Contract 8/22/26 Scope API (`internal/tenancy/scope_api.go`):** HTTP handlers for GET `/api/v1/tenancy/status`, GET `/api/v1/tenancy/namespaces/{namespace}/ownership`, GET `/api/v1/tenancy/tenants/{tenantId}/scope`; provider interface + Kubernetes-backed provider; fail-closed authorizer interface (default denies; Kubernetes TokenReview/SubjectAccessReview authorizer implementation optional wiring with fail-closed errors); per-client token-bucket rate limiter default 100 req/s burst 200 configurable via `TENANCY_API_RATE_LIMIT_RPS`; JSON error schema `{code,message,requestId,details}`, secret redaction; metrics.
- [x] **Step 10 — Metrics/observability (`internal/tenancy/metrics.go`):** Prometheus collectors matching infrastructure monitoring design: `tenancy_reconcile_total`, `tenancy_reconcile_duration_seconds`, `tenancy_tenant_total{phase}`, `tenancy_namespace_mappings_total{type,status}`, `tenancy_conflicts_total{kind}`, `tenancy_rbac_sync_total{result}`, `tenancy_quota_status_total{status}`, `tenancy_rate_limit_status_total{status}`, `tenancy_deletion_requests_total{status}`, `tenancy_index_size`, `tenancy_scope_api_requests_total{result}`, `tenancy_scope_api_request_duration_seconds`, `tenancy_scope_api_rate_limited_total`, `tenancy_ebpf_policy_validation_failures_total`; no-op/metrics recorder interface for tests.
- [x] **Step 11 — Reconcilers (`internal/tenancy/reconciler.go`):**
  - `TenantReconciler`: validate; ensure finalizer; reconcile owned NamespaceMapping records; create/update namespace-scoped RoleBindings from `spec.rbacBindings` via built-in view/edit/admin role refs; reconcile ResourceQuota/LimitRange for owned namespaces; set phase Active/Suspended, enforcement statuses, security conditions Ready/Ready reasons, observedGeneration; audit/event on changes; fail-closed validation condition/event; Forbidden/Unauthorized terminal condition no endless retry; default delete retains namespaces/workloads/telemetry and removes only U2-owned objects; explicit deletion validates AuditDecisionRecord, sets DeletionStatus transitions, calls erasure handoff interface, deletes only U2-owned objects, records condition/event.
  - `NamespaceMappingReconciler`: validate tenant/namespace; resolve owned/mapped precedence via index; Active or Conflict status + condition/Event; no workload mutation.
  - `EbpfAgentPolicyReconciler`: validate policy; set status.Validated/conditions, failure increases metric; disabled policy validates as inactive without affecting platform.
- [x] **Step 12 — Manager wiring (`cmd/manager/main.go`):** register new scheme types; construct tenancy metrics/index/enforcer; wire Tenant/NamespaceMapping/EbpfAgentPolicy reconcilers; wrap admission evaluator with `tenancy.NewResourceAdmissionEvaluator(ports.DenyAllEvaluator{}, ...)` so Tenant/NamespaceMapping/EbpfAgentPolicy admission validation runs through U1's audited Handler; add `tenancy-manager` separate TLS listener on dedicated pod port 8445 (Service `tenancy-manager:8443`→targetPort 8445; documented deviation because U1 internal metrics/health already uses 8444) serving Contract 8/22/26 handlers with fail-closed authorizer; keep U1 admission/status port 8443 untouched. Add Service/NetworkPolicy manifests under `config/tenancy/`.

### Tests (Comprehensive strategy)
- [x] **Step 13 — BDD scenarios before user-facing/security-gate implementation:** Go BDD-style tests in `internal/tenancy/bdd_tenancy_test.go` covering Tenant create/validation denial + audit path, namespace conflict precedence, suspend/delete retention, explicit deletion refusal without immutable record and success with it, viewer denied write, operator/admin permissions, unscoped/tenant-B isolation rejection, eBPF disabled/enabled hardening validation.
- [x] **Step 14 — Unit tests (table-driven per component):**
  - `api/v1alpha1/tenancy_types_test.go`: Tenant extension validation/defaults, NamespaceMapping/EbpfAgentPolicy schema helpers and enum/marker checks.
  - `internal/tenancy/validation_test.go`: valid/invalid quotas/rate limits/retention/deletion, non-empty unique namespaces, quantities/bytes parsing.
  - `internal/tenancy/index_test.go`: owned > mapped, first mapping wins, conflict errors, tenant scope resolution, concurrent access.
  - `internal/tenancy/rbac_test.go`: viewer/operator/admin actions, RoleBinding builder built-in ClusterRole refs, no cluster-admin/ClusterRoleBinding, audit hook calls, role update immediate.
  - `internal/tenancy/limits_test.go`: token bucket/throttle/recovery, quota exceeded/enforced, noisy-neighbour isolation, status getters, update limits.
  - `internal/tenancy/admission_test.go`: Tenant valid/invalid/conflict/deletion ref missing/lookup error fail-closed, other resources delegated to DenyAll, NamespaceMapping/EbpfAgentPolicy validation, secret-free reasons.
  - `internal/tenancy/scope_api_test.go`: all three endpoints 200/400/401/403/404, fail-closed authorizer, rate limiting 429, tenant isolation (tenant A cannot read tenant B), error schema/redaction, metrics.
  - `internal/tenancy/metrics_test.go`: collector registration/exposition and metric label values.
  - `internal/tenancy/reconciler_test.go`: fake-client reconcile happy/error paths for Tenant (owned mapping creation, RBAC/quota reconcile, suspend/resume, changing quotas events, present/absent finalizer, default delete retention, explicit deletion with valid/invalid audit record + handoff, Forbidden terminal condition), NamespaceMapping (active/conflict/owned precedence), EbpfAgentPolicy (disabled/enabled valid/invalid).
  - `internal/tenancy/bdd_test` already counted above.
- [x] **Step 15 — Coverage/quality:** keep module-wide line coverage ≥80% excluding generated code; `go test -race` clean; `gofmt`/`go vet` clean; run approved Construction Verification Command.

### Documentation and record
- [x] **Step 16 — Docs/traceability/summary:** `docs/tenancy.md`, `docs/rbac-matrix.md` update, `code-summary.md`, `traceability.json` mapping AC4.1.1–AC5.5.3/AC10.3.1–4 to files/tests, source manifest, `code-generation-questions.md` if needed.

## Verification
Run the approved Construction Verification Command: `make -C platform/operator test test-architecture test-contracts verify-manifests coverage-check`; record exact results and note unavailable external envtest/kind/lint binaries honestly in code summary.

## Assumptions
- **Assumption — CR-1/CR-2/CR-4 Tenant fields:** implemented as optional CRD fields on `Tenant` (`rateLimits.cardinalityLimit`, `rateLimits.queryConcurrencyLimit`; `retention.metricsDays/logsDays/tracesDays`, `dataClassification`, `deletionRequested`, `deletionDecisionRef`; `suspended`) so validation, deletion flow, and validators can function; CR-1/CR-2 require U1 contract-owner ratification recorded in code summary, and `suspended` is an additional proposed Contract 1 amendment CR-4.
- **Assumption — CR-3 EbpfAgentPolicy:** implemented as a cluster-scoped CRD with the schema documented in Infrastructure Design; requires U1 CRD-framework owner and U11 consumer ratification before cross-unit use.
- **Assumption — dedicated tenancy API port:** U1's internal metrics/health server already binds pod port 8444, so U2's dedicated tenancy API listener binds pod port 8445 while Kubernetes Service `tenancy-manager` keeps contracted port 8443 (targetPort 8445); no U1 port changes.
- **Assumption — admission integration:** U2 validation is wired as a resource-aware `ports.DecisionEvaluator` wrapper so U1's existing fail-closed Handler and mandatory AuditDecisionRecord path remain unchanged; non-tenancy resources still delegate to `DenyAllEvaluator` until U5/U6 adapters exist.

## Testing Contract

```json
{
  "version": 1,
  "methodology": "custom",
  "source": "team",
  "ordering": "Write BDD scenarios before implementing user-facing and security-gate behaviour, and write unit tests after implementing each testable layer.",
  "scope": "enterprise",
  "test_strategy": "comprehensive",
  "project_type": "greenfield",
  "applicable_notes": [
    {
      "layer": "org",
      "text": "We treat tests as a first-class deliverable in every Bolt. The specific\nmethodology (TDD, BDD, ATDD, or classic test-after) is affirmed at\npractices-discovery and recorded in `team.md` under this heading with explicit\n`Methodology` and `Ordering` fields; Code Generation resolves those fields\nindependently from coverage, tooling, and scope notes.\n\nWhen no posture has been affirmed, our default per scope is:\n- **Methodology**: test-after\n- **Ordering**: implement each applicable testable layer, then write and run\n  that layer's tests.\n- `mvp`, `enterprise`, `feature`, `infra` add an 80% line-coverage\n  floor and CI execution before merge.\n- `bugfix`, `security-patch` add a targeted regression for the specific\n  bug/vulnerability and require the existing suite to remain green.\n- `express` uses the Minimal strategy: requirement-driven unit tests (one per\n  requirement, with a happy-path floor per component); existing tests remain\n  green.\n- `poc`, `refactor`, `workshop`, `classic` add no extra new-test floor and require the\n  existing suite to remain green.\n\nThe active `Test Strategy` still applies in every scope and determines test\nvolume/types. Scope floors are additive; they never reduce or replace the\nselected strategy.\n\nBuild and Test verifies defined coverage floors and affirmed quality targets;\nthey may not be weakened to make a step pass.\n\nAffirm a stricter posture in `team.md` if the team commits to one."
    },
    {
      "layer": "team",
      "text": "We treat tests as a first-class deliverable in every Bolt.\n\n- **Methodology**: custom\n- **Methodology evidence**: confirmed at the team interview — behavioral (BDD) scenarios are authored before implementation for user-facing and security-gate behaviour, while unit tests are written after implementation for each layer.\n- **Ordering**: Write BDD scenarios before implementing user-facing and security-gate behaviour, and write unit tests after implementing each testable layer.\n- **Coverage floor**: 80% line-coverage floor with CI execution before merge; coverage must not decrease on a PR. Measured with Go native coverage (`go test -covermode=atomic -coverprofile`, applied per module); generated code (`zz_generated.*`, generated CRD/RBAC/webhook manifests) is excluded from the denominator and lint; `go test -race` runs in CI for controller/concurrency code.\n- **Test strategy**: the active `Comprehensive` Test Strategy governs test volume and types; the 80% floor is additive and is never weakened to make a step pass.\n- **Operator test ladder**: Go table-driven unit tests (`t.Run` subtests, mocked Kubernetes clients); envtest controller/webhook integration tests (reconcile loops, finalizers, CRD schema/conversion, RBAC matrix, tenant isolation, admission negative paths); CRD/API contract tests (version conversion round-trip, OLM bundle/CSV validation, dashboard/CLI shared API, OTel collector compatibility); kind/k3d end-to-end tests covering the MVP exit criteria and the upgrade path from the previous minor CRD version; tenant-isolation security tests; performance/NFR tests (reconcile latency, admission webhook P99, ingestion throughput, soak) traced to the intent's success metrics.\n- **Test practice**: co-located `*_test.go` files, table-driven cases with names describing the behaviour asserted; CR-spec builders/factories and golden manifests plus upgrade fixtures from the previous minor version; each test owns its data; no vacuous tests; every defect gets a reproducing regression test before its fix; flaky tests are tracked and quarantined or fixed within one sprint; JUnit XML and coverage reports are retained as CI artifacts.\n- **CI quality gates**: PR gate (blocking) — unit + envtest integration green, linter clean, `go test -race`, coverage floor met and not decreased, `govulncheck`, security scans no Critical/High. Post-merge to `master` — integration + contract tests pass, performance baseline not regressed beyond 10%. Release readiness — e2e on Kind/staging including the MVP exit criteria and upgrade-path test, OLM bundle validation + scorecard, no open P0/P1 defects, air-gapped install verified."
    }
  ],
  "obligations": {
    "strategy": "comprehensive",
    "strategy_volume": [
      "Ten to fifteen tests per component.",
      "Unit, integration, and E2E tests.",
      "Add performance and security tests when NFRs demand them."
    ],
    "scope_floor": [
      "Meet an 80% line-coverage floor.",
      "Run the selected tests in CI before merge."
    ],
    "combination_rule": "Apply every selected-strategy obligation and every scope-floor obligation; neither replaces the other, and a targeted scope regression may add the narrowest necessary test type beyond the strategy default."
  },
  "plan_profile": {
    "methodology": "custom",
    "runner_step": "Bootstrap the minimal test runner/configuration and record the exact unit-scoped command.",
    "runner_ready_before_first_test": true,
    "testable_layers": [
      "Data model / database behavior",
      "Repository / data access",
      "Business logic",
      "API / endpoint",
      "Frontend behavior"
    ],
    "steps": [
      "Project structure and production configuration skeleton.",
      "Bootstrap the minimal test runner/configuration and record the exact unit-scoped command.",
      "Custom ordering - Write BDD scenarios before implementing user-facing and security-gate behaviour, and write unit tests after implementing each testable layer.",
      "Implementation and tests - preserve that exact ordering; do not convert it to layer-local TDD.",
      "Environment/build configuration.",
      "Documentation and traceability."
    ]
  },
  "input_sha256": "sha256:36f2cc41e14fc0fc4842d87f8e23201433db969a511e9bae3791da5deafbbb48",
  "contract_sha256": "sha256:a26171a2022da1168af6edda983c0593408dcd73a1068460cd2f613c21c4c62a"
}
```
