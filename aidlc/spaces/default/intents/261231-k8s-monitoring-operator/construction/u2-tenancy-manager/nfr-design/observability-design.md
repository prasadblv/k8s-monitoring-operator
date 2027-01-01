# NFR Design — Observability (u2-tenancy-manager)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md
- [security-requirements] NFR Requirements — security-requirements.md
- [scalability-requirements] NFR Requirements — scalability-requirements.md
- [reliability-requirements] NFR Requirements — reliability-requirements.md
- [observability-requirements] NFR Requirements — observability-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-7, SM-1..SM-3)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Design decisions
### OD-1 — Metrics
- Tenancy metrics: tenancy_tenant_total{phase}, tenancy_reconcile_total{controller,result}, tenancy_reconcile_duration_seconds, tenancy_namespace_mappings_total{type,status}, tenancy_conflicts_total{kind}, tenancy_rbac_sync_total{result}, tenancy_quota_status_total{status}, tenancy_rate_limit_status_total{status}, tenancy_deletion_requests_total{status}, tenancy_index_size.
- Bounded labels; no secrets/tenant names on high-cardinality counters where avoidable; per-namespace details via logs/events.
### OD-2 — Logging/tracing/events
- Structured logr JSON fields component=tenancy, controller, tenantId, namespace, mappingType, outcome, errorKind; one line per reconcile outcome; no secrets.
- OTel spans for Tenant reconcile, namespace mapping/conflict checks, RBAC sync, quota/rate limit updates, deletion workflow; OTLP export to collector if configured; correlation requestId/reconcileId.
- Events with PascalCase reasons: TenantReady/TenantSuspended/TenantDeleted, NamespaceMappingConflict, QuotaExceeded, RateLimitThrottled, RBACBindingFailed, DeletionRecorded, DeletionFailed; actionable secret-free messages.
### OD-3 — Alerts, SLIs/SLOs, dashboards
- SLIs: tenant reconcile success rate, reconcile P95 <=1s, namespace conflict rate, quota/rate breach visibility, RBAC sync success, deletion workflow success.
- Alerts: TenancyReconcileErrorRateHigh >5% 10m; TenancyReconcileLatencyHigh P95 >1s 10m; NamespaceMappingConflictSpike; Quota/ThrottleBreachVisible; RBACSyncFailure; DeletionFailed; TenantSuspended/DeletionRequested events; audit failure alerts via U1/U14.
- Dashboard panels: tenants by phase, namespace mappings/conflicts, quota/rate limit status, RBAC sync, deletion status, reconcile latency/errors.
### OD-4 — Audit queryability
- Deletion/RBAC decisions published via U1/U14 immutable audit stores; U2 status/events reference immutable decision IDs; exportable/queryable per NFR4.3.
