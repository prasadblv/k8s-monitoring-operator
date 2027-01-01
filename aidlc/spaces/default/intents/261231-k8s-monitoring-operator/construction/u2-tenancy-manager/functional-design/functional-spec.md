# Functional Design — Functional Specification (u2-tenancy-manager)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U2 TenancyManager)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US4.1–US4.7, US5.5)
- [stories] User Stories — stories.md (AC4.1.1–AC4.7.3, AC5.5.1–AC5.5.3)
- [requirements] Requirements Analysis — requirements.md (FR5, FR6, FR7.6, NFR3.2, NFR5.2, NFR9)
- [components] Domain Design — components.md (TenancyManager)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Stories implemented by this Unit
- **US4.1** Create/manage Tenant CR with isolation (AC4.1.1–AC4.1.3)
- **US4.2** Map existing namespaces to tenants (AC4.2.1–AC4.2.3)
- **US4.3** Suspend/delete tenant with defined data behaviour (AC4.3.1–AC4.3.3)
- **US4.4** Enforce per-tenant quotas and rate limits (AC4.4.1–AC4.4.3)
- **US4.5** Enforce tenant isolation in every query path (AC4.5.1–AC4.5.3)
- **US4.6** Operate with least-privilege RBAC (AC4.6.1–AC4.6.3, cross-cutting with U1)
- **US4.7** Access data through Kubernetes RBAC-mapped roles (AC4.7.1–AC4.7.3)
- **US5.5** Run eBPF agent as isolated minimal component (AC5.5.1–AC5.5.3; U2 owns policy/isolation validation expectations, U11 owns DaemonSet implementation)
- **US10.3** (cross-cutting with U14) Per-tenant retention, deletion, data residency (U2 supplies per-tenant retention policy config, deletion request capture/audit handoff; U14 owns erasure execution/residency/redaction; traceability marks AC10.3.1–AC10.3.4 handed to u14-compliance-mapper)

## Derived entity-relationship diagram

```mermaid
erDiagram
    Tenant ||--o{ NamespaceMapping : owns_or_maps
    Tenant ||--o{ RBACRoleBinding : binds
    Tenant ||--|| Quota : limits
    Tenant ||--|| RateLimitPolicy : throttles
    Tenant ||--|| RetentionPolicy : retains
    Tenant ||--o{ EbpfAgentPolicy : scopes
    IsolationTestResult }o--o{ Tenant : validates
```

## Derived rules summary

| Rule group | Focus | Source ACs |
|---|---|---|
| BR1.1–BR1.3 | Tenant creation validation, independent quotas/RBAC | AC4.1.1–AC4.1.3 |
| BR2.1–BR2.3 | Namespace mapping, conflict rejection, precedence | AC4.2.1–AC4.2.3 |
| BR3.1–BR3.3 | Suspend/delete retention, audited explicit deletion | AC4.3.1–AC4.3.3 |
| BR4.1–BR4.3 | Quota/rate limit enforcement, noisy-neighbour isolation, updates | AC4.4.1–AC4.4.3 |
| BR5.1–BR5.3 | Tenant isolation on every query path + CI suite | AC4.5.1–AC4.5.3 |
| BR6.1–BR6.3 | Least-privilege RBAC matrix and error handling | AC4.6.1–AC4.6.3 |
| BR7.1–BR7.3 | Kubernetes RBAC-mapped viewer/operator/admin authorization | AC4.7.1–AC4.7.3 |
| BR8.1–BR8.3 | Isolated eBPF agent privileges/hardening | AC5.5.1–AC5.5.3 |

## Workflows

### WF-1 — Tenant creation and reconciliation (US4.1)
1. Tenant CR submitted with tenantId/name, owned namespaces, quotas, rateLimits, rbacBindings, monitoringScope, retentionPolicy; admission validates required fields, unique/non-empty namespaces, non-negative quotas/rateLimits, and no namespace already owned by another Tenant (BR1.1, BR1.2).
2. Valid Tenant reconciles: creates/links owned namespace(s) (or records ownership), creates tenant-scoped RoleBindings/RBAC objects for viewer/operator/admin, reconciles Quota/RateLimitPolicy enforcement objects, sets retention/data scoping, sets status.observedGeneration, phase=Active, Ready=True condition (BR1.1, BR2.1).
3. Two tenants processed independently: quota/RBAC/limits applied per tenant namespace and identity; cross-tenant influence denied (BR1.3).
4. **Edge cases:** duplicate/invalid quota → admission rejection with clear reason and no partial RBAC/quota/namespace created (BR1.2); reconcile failure records condition/Event and does not report Ready.

### WF-2 — Existing namespace mapping and conflict precedence (US4.2)
0. Tenant reconciliation creates `NamespaceMapping` records with `mappingType=owned`, `ownedByTenant=true`, status=Pending→Active for namespaces owned by the Tenant (per Contract 1 amendment CR-2/Tenant spec.namespaces); these owned records drive BR2.2/BR2.3 precedence (BR1.1, BR2.3).
1. NamespaceMapping (or mapping entry) requests existing namespace → tenant with mappingType=mapped, ownedByTenant=false; workloads continue running; namespace telemetry scope updated to tenant (BR2.1).
2. Ownership check: if namespace is already owned by Tenant A, any claim/mapping by Tenant B is rejected with clear validation error/condition and ownership unchanged (BR2.2).
3. Precedence: owned membership authoritative; if namespace is both owned and mapped (same or other tenant) owned wins; between two mapped claims first mapping wins and later conflict rejected/reported via condition/Event (BR2.3).
4. **Edge cases:** mapping to nonexistent namespace → condition Failed/Pending or clear error; unknown tenant → reject; retries do not change winner.

### WF-3 — Suspend, delete, retention, erasure (US4.3, US10.3 U2 portion)
1. **Configuration input surface (requires Contract 1 amendment CR-2 from U1 before implementation):** tenant admin supplies per-tenant retention and deletion fields in Tenant CRD `spec`: `retention.metricsDays`, `retention.logsDays`, `retention.tracesDays` (per-signal telemetry retention minimum 1 day; no 90-day telemetry floor — the 90-day audit-trail minimum is retained by U14/U1 audit store), `dataClassification[]`, `deletionRequested` (default false), `deletionDecisionRef`. Contract 26 GET `/api/v1/tenancy/tenants/{tenantId}/scope` response fields (`retention.metricsDays/logsDays/tracesDays`, `deletion.requested`, `deletion.status`, `dataClassification[]`) are served from these Tenant/RetentionPolicy attributes.
2. Tenant suspend sets phase=Suspended; tenant access and ingestion stop (requests denied/throttled), data retained per RetentionPolicy and condition states suspended (BR3.1).
3. Tenant delete with `deletionRequested=false` (default): removal proceeds for Tenant management objects but namespaces, workloads, and telemetry are retained by default; documentation explains reclamation (BR3.2).
4. Explicit deletion flow: admin requests explicit deletion by creating an immutable audit decision record first (record id), then setting `spec.deletionRequested=true` with `spec.deletionDecisionRef=<record id>`; admission validates the referenced record exists/locked; U2 applies per-tenant retention policy, sets deletion.status Requested→InProgress→Completed/Failed, hands erasure scope to U14 ComplianceMapper (Contract 26/tenant scope API and US10.3), and U2 deletes only Tenant-owned Kubernetes objects (BR3.3). Setting deletionRequested without valid ref is rejected; default delete (flag false) never deletes telemetry.
4. **Edge cases:** explicit deletion without audit record refused; suspend→Active resumes normally; deletion failure records condition/Event without silent data loss.

### WF-4 — Quota and rate-limit enforcement (US4.4)
1. Reconcile Tenant `spec.quotas` (cpu/memory/pods/storage per Contract 1) into Kubernetes ResourceQuota/LimitRange and `spec.rateLimits` (Contract 1 `requestsPerMinute`, `ingestBytesPerDay` plus Contract 1 amendment CR-1 `cardinalityLimit`, `queryConcurrencyLimit`) into RateLimitPolicy enforcement at admission/query boundary (BR4.1). Quota exclusively owns cpu/memory/pods/storage; RateLimitPolicy exclusively owns ingestion/cardinality/query concurrency (no duplicate ownership).
2. On resource-quota breach set Quota.enforcementStatus=Exceeded; on rate-limit breach set RateLimitPolicy.enforcementStatus=Throttled; throttle/reject with clear tenant error and emit metric/condition; other tenants remain unaffected (noisy-neighbour isolation) (BR4.1, BR4.2). When within limits status returns Enforced.
3. Quota/rate-limit updates from Tenant spec are reconciled to new limits and emit Event recording change; observedGeneration updated (BR4.3).
4. **Edge cases:** invalid/negative limits rejected at admission; enforcement backend temporary failure fails closed/records condition rather than over-admitting unlimited; tenant B load test under tenant A overload verifies isolation.

### WF-5 — Tenant isolation on every query path (US4.5)
1. Every query path (Grafana dashboards, AggregationAPI, CLI, chatbot) requires tenant scope; scope resolves from authenticated tenant/RBAC mapping and namespace mapping (BR5.1, BR5.2).
2. Query without tenant scope is rejected with clear error — never defaults to all tenants (BR5.2).
3. Tenant A credentials see only Tenant A metrics/logs/traces/profiles; Tenant B data is denied/absent across all paths (BR5.1).
4. CI tenant-isolation security suite exercises every query path (Grafana/API/CLI/chatbot) with multi-tenant fixtures and fails CI on any cross-tenant access or missing path coverage (BR5.3).
5. **Edge cases:** missing tenant mapping on namespace → telemetry not exposed cross-tenant; stale role binding cache must not allow old tenant access.

### WF-6 — RBAC authorization and least privilege (US4.6, US4.7)
1. U2 generates/uses least-privilege ServiceAccounts/RoleBindings; no cluster-admin binding; documented component×resource×verb matrix checked in CI and drift fails PR (BR6.1, BR6.2).
2. Dashboard/CLI requests authenticate via kubeconfig/OIDC identity and resolve viewer/operator/admin role binding; every request authorized against Kubernetes RBAC and audited (BR7.1).
3. Viewer write/administrative action denied with clear authorization error; role change applies on next request; forbidden controller actions log authorization error and stop indefinite retry (BR7.2, BR7.3, BR6.3).
4. **Edge cases:** role binding references nonexistent subject → no permissions granted + condition; rapid role updates reflected next request; Kubernetes RBAC unavailable → fail closed deny/error.

### WF-7 — eBPF agent isolation and hardening (US5.5)
1. eBPF agent, when explicitly enabled, deploys as a separate DaemonSet with dedicated ServiceAccount and minimal capabilities/privileges isolated from operator RBAC; no cluster-admin/operator SA reuse (BR8.1).
2. Disabled/default state: agent not deployed; disabling removes/stops it without affecting operator, monitoring, or admission (BR8.2).
3. Privileges and image hardening (minimal image, non-root where possible, minimal capabilities, read-only filesystem, seccomp/AppArmor) documented and validated by security test; missing docs/failing test blocks eBPF release (BR8.3).
4. **Edge cases:** enable on unsupported node/kernel degrades gracefully (U11 boundary); RBAC attempt by agent outside its scope fails explicitly (BR6.3).

## State machines

### SM-1 — Tenant lifecycle
| Current | Event / guard | Next | Action |
|---|---|---|---|
| (none) | valid Tenant created | Active | reconcile namespace/RBAC/quota/rate limit; set Ready (BR1.1) |
| (none) | invalid Tenant | (none) | reject admission; no partial state (BR1.2) |
| Active | suspend requested | Suspended | stop access/ingestion; retain data; set Suspended condition (BR3.1) |
| Suspended | resume requested | Active | resume access/ingestion; reconcile; clear Suspended condition |
| Active/Suspended | delete without explicit data deletion | Deleting (retain) | remove Tenant management objects; retain namespaces/workloads/telemetry (BR3.2) |
| Active/Suspended | explicit deletion requested without audited record | unchanged | reject deletion; record condition/Event (BR3.3) |
| Active/Suspended | explicit deletion with immutable audit record | Deleting (erasure handoff) | apply retention policy; handoff to U14 Contract 26; delete only U2-owned objects (BR3.3) |
| any | reconcile error | Failed (condition) | record condition/Event; requeue transient with backoff; terminal stops retry (BR6.3) |
| Failed | spec corrected/generation changes | Active | reconcile; update observedGeneration/conditions |

### SM-2 — NamespaceMapping lifecycle
NamespaceMapping.status enum is `[Pending, Active, Conflict]`; removal is modeled as deleting the NamespaceMapping object (no Removed enum state).
| Current | Event / guard | Next | Action |
|---|---|---|---|
| (none) | Tenant owned namespace reconciled (mappingType=owned, ownedByTenant=true) | Pending → Active | create owned NamespaceMapping record; establish ownership authority for precedence (BR1.1, BR2.3) |
| (none) | map existing namespace (mappingType=mapped, ownedByTenant=false) | Pending | validate tenant/namespace; no workload recreation (BR2.1) |
| Pending | ownership/mapping conflict detected | Conflict | reject claim; report condition/Event; ownership unchanged (BR2.2/BR2.3) |
| Pending | validation passes, namespace free | Active | apply mapping/telemetry scope; status Active (BR2.1) |
| Active | competing claim | Active (unchanged) | reject competing request + condition/Event (BR2.2) |
| Active | namespace unmapped or tenant deleted | (object deleted) | delete NamespaceMapping object; retain workload/telemetry per policy (BR3.2) |

### SM-3 — Quota/RateLimit enforcement
Quota.enforcementStatus enum `[Pending, Enforced, Exceeded]`; RateLimitPolicy.enforcementStatus enum `[Pending, Enforced, Throttled]`.
| Current | Event / guard | Next | Action |
|---|---|---|---|
| Pending | Tenant active, quota/rate limits reconciled | Enforced (both) | create/update enforcement objects; limits active (BR4.1) |
| Enforced | request exceeds resource quota (cpu/memory/pods/storage) | Enforced → Quota=Exceeded; RateLimitPolicy unchanged | reject/throttle resource request + clear error + metric (BR4.1) |
| Enforced | request exceeds ingestion/cardinality/query concurrency | Enforced → RateLimitPolicy=Throttled; Quota unchanged | throttle/reject request + clear error + metric; other tenants unaffected (BR4.1/BR4.2) |
| Exceeded / Throttled | usage returns within limits | Enforced | restore status; clear breach condition |
| Enforced/Exceeded/Throttled | quota/rate-limit update applied | Enforced after reconcile | reconcile new limits; emit change Event; observedGeneration updated (BR4.3) |
| Any | invalid limit update | unchanged | reject admission with validation error (BR1.2/BR4.3) |

## Cross-unit boundaries
- Tenant/RBAC/NamespaceMapping/quota/retention entities owned by U2; U1 supplies CRD framework/admission/webhook/OperatorConfig, U7 consumes tenant scope for API authorization, U14 owns erasure/compliance audit trail (Contract 26), U4/U7 enforce telemetry/query limits for tenant scope, U11 owns eBPF daemon specifics while U2 enforces isolation/least-privilege policy expectations from US5.5.
- Data scoping uses Contract 1/8/11/12 schemas; U2 never binds cluster-admin; U14 retains audit records (immutable) while U2 references decision IDs.
