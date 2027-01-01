# Infrastructure Design — Monitoring Design (u2-tenancy-manager)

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

## Metrics & KPIs

| Metric | Source | Threshold | Why it matters |
|---|---|---|---|
| `tenancy_reconcile_duration_seconds` P95 | U2 controllers | >1s warning (target ≤1s) | Tenant/RBAC/quota reconcile SLO |
| `tenancy_reconcile_total{result}` error ratio | U2 controllers | >5% over 10m | Tenancy controller health |
| `tenancy_tenant_total{phase}` | U2 controller | phase=Failed >0 alert | Tenant lifecycle health |
| `tenancy_namespace_mappings_total{type,status}` conflict count | U2 mapping controller | conflict spike >0 alert | Namespace ownership conflicts |
| `tenancy_conflicts_total{kind}` | U2 mapping/tenant controller | any increase >0 in 5m warning | Counts namespace/mapping/ownership conflict rejections (backs NamespaceMappingConflictSpike alert) |
| `tenancy_rbac_sync_total{result}` | RBAC binder | failures >0 for 5m | Least-privilege binding sync |
| `tenancy_quota_status_total{status="Exceeded"}` | Quota controller | >0 sustained warning | Quota breaches per tenant |
| `tenancy_rate_limit_status_total{status="Throttled"}` | RateLimit controller | >0 sustained warning | Noisy-neighbour isolation/throttle |
| `tenancy_deletion_requests_total{status}` | Retention/deletion controller | Failed >0 or request >0 alert | Audited deletion workflow status |
| `tenancy_index_size` | mapping index | near capacity threshold warning | Tenant/namespace index bound |
| `tenancy_scope_api_requests_total{result}` | Contract 8/22/26 Tenant Scope API | error ratio >2% 5m / >5% 10m warning; rate-limit rejections visible | API availability/error health |
| `tenancy_scope_api_request_duration_seconds` P99 | Contract 8/22/26 Tenant Scope API | P99 >500ms warning | API latency SLO |
| `tenancy_scope_api_rate_limited_total` | Tenant Scope API | >0 sustained warning | Rate-limit enforcement (100 req/s per client tenant burst 200 configurable) |
| `tenancy_ebpf_policy_validation_failures_total` | eBPF Agent Policy Validator | >0 critical | US5.5 policy validation (separate SA/minimal caps/disabled default/hardening) |

## Alerts

| Alert | Condition | Severity | Routes to |
|---|---|---|---|
| TenancyReconcileErrorRateHigh | reconcile error ratio >5% for 10m | Warning | Platform/tenancy maintainers |
| TenancyReconcileLatencyHigh | reconcile P95 >1s for 10m | Warning | Platform team |
| NamespaceMappingConflictSpike | `tenancy_conflicts_total{kind}` increase >0 in 5m or spike above baseline | Warning | Tenant admin + platform |
| QuotaExceeded | tenant quota status Exceeded sustained | Warning | Tenant admin + platform |
| RateLimitThrottleBreach | tenant rate limit Throttled sustained | Warning | Tenant admin + platform |
| RBACSyncFailure | RBAC binding sync failure >0 in 5m | Warning | Security Lead/platform |
| DeletionRequested/Failed | deletion request status Requested/Failed observed | Warning/Critical | Security Lead + platform |
| TenantIsolationViolation | CI/tenant-isolation or runtime cross-tenant attempt detected | Critical | Security Lead |
| TenantScopeApiHighErrorRate | scope API error ratio >2% for 5m or P99 >500ms for 10m | Warning/ticket | Platform + U7 API consumers |
| TenantScopeApiRateLimited | scope API rate-limit rejections sustained >5m | Warning | Platform + consumer team |
| EbpfPolicyValidationFailure | EbpfAgentPolicy validation failure >0 | Critical | Security Lead + platform |

## SLIs / SLOs

| SLI | SLO target | Measurement window |
|---|---|---|
| Tenancy controller reconcile success rate (internal controller SLI) | ≥99.5% success, P95 latency ≤1s | 30-day rolling |
| Tenancy management availability (NFR2.1 requirement) | ≥99.9% availability per 30-day rolling window, measured separately on the `tenancy-manager` Contract 8/22/26 API success rate/availability and operator control-plane readiness (distinct from the 99.5% internal reconcile-success SLI, which tolerates transient requeues that do not fail API availability) | 30-day rolling |
| Tenant isolation (cross-tenant query leakage) | Zero cross-tenant accesses; unscoped queries rejected 100% | Continuous/CI suite per merge |
| Namespace mapping conflict handling | 100% conflicting claims rejected with condition/Event; no ownership overwrite | Per event |
| Quota/rate-limit enforcement | 100% breaches reported with clear error/metric/status; noisy-neighbour isolation test pass | Per enforcement test/release |
| Audited deletion flow | 100% explicit deletions have immutable audited decision ref; default delete retains telemetry | Continuous |
| Contract 8/22/26 Tenant Scope API availability/latency (dedicated pod port 8444 via `tenancy-manager:8443`) | 99.9% successful requests; P99 ≤500ms; rate-limit rejections reported with 429/clear error | 30-day rolling |
| eBPF policy validation | 100% enabled policies validate isolation/hardening; disabled policies never deploy agent | Per policy/CI run |

## Logs & Tracing
- Structured logr JSON fields: component=tenancy, controller, tenantId, namespace, mappingType, outcome, errorKind, durationMs; no secrets; per reconcile outcome line.
- OpenTelemetry spans for Tenant reconcile, namespace mapping/conflict, RBAC binding sync, quota/rate updates, deletion workflow; OTLP export to configured collector; no outbound in air-gapped local collector off.
- Events PascalCase reasons: TenantReady/TenantSuspended/TenantDeleted, NamespaceMappingConflict, QuotaExceeded, RateLimitThrottled, RBACBindingFailed, DeletionRecorded, DeletionFailed.
- Dashboards: tenants by phase, namespace mappings/conflicts, quota/rate status counts, RBAC sync failures, deletion status, reconcile latency/errors.
