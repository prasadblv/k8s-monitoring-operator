# TenancyManager (U2) — Tenancy, RBAC, Quotas and eBPF Agent Policy

U2 TenancyManager runs inside the shared OperatorCore manager process
(`platform/operator`) and owns:

- `Tenant` lifecycle reconciliation (owned namespaces, RBAC bindings, quotas,
  rate limits, suspend/resume, delete/retention, explicit audited deletion);
- `NamespaceMapping` reconciliation (owned vs mapped namespaces, precedence,
  first-mapping-wins, conflict reporting);
- `EbpfAgentPolicy` validation (US5.5 policy/hardening expectations; U11 owns
  the DaemonSet implementation);
- tenant admission validation for the three CRDs through U1's fail-closed
  admission Handler (which keeps mandatory `AuditDecisionRecord` writes);
- the read-only Contract 8/22/26 tenant-scope HTTP API on a dedicated TLS
  listener;
- per-tenant quota/rate-limit enforcement state with noisy-neighbour isolation.

## CRD surface and contract amendments

| CRD | Scope | Purpose |
|---|---|---|
| `Tenant` (Contract 1) | Cluster | Tenant namespaces, quotas, rate limits, RBAC bindings, retention and deletion fields |
| `NamespaceMapping` | Cluster | Owned/mapped namespace association with status `Pending`/`Active`/`Conflict` |
| `EbpfAgentPolicy` | Cluster | eBPF agent enablement (default `false`), dedicated ServiceAccount, minimal privileges, isolation, hardening evidence |

`Tenant` extensions applied in U2:

- **CR-1** `spec.rateLimits.cardinalityLimit`, `spec.rateLimits.queryConcurrencyLimit`
  (non-negative integers; owned exclusively by RateLimitPolicy alongside
  `requestsPerMinute`/`ingestBytesPerDay`).
- **CR-2** `spec.retention.{metricsDays,logsDays,tracesDays}` (minimum 1 day,
  defaults 90/30/30), `spec.dataClassification[]`, `spec.deletionRequested`,
  `spec.deletionDecisionRef`; `status.{quotaEnforcementStatus,
  rateLimitEnforcementStatus,deletionStatus,deletionDecisionId}`.
- **CR-4 (proposed)** `spec.suspended` (operational suspend/resume field;
  requires Contract 1 owner ratification).
- **CR-3** cluster-scoped `EbpfAgentPolicy` CRD requires Contract 1 /
  U11-consumer ratification before cross-unit use.

Quota exclusively owns CPU/memory/pods/storage; rate limits exclusively own
requests per minute, ingest bytes per day, cardinality limit and query
concurrency limit.

## Namespace ownership and mapping precedence

The concurrency-safe index (`internal/tenancy/index.go`) and admission
evaluator enforce:

1. **Owned membership beats mapped membership**: a namespace owned by a
   Tenant (`spec.namespaces`) or by an `owned` NamespaceMapping resolves to the
   owning tenant even if a mapped claim exists (same or other tenant).
2. **First mapping wins** between two mapped claims; later claims are rejected
   at admission and marked `Conflict` with a `NamespaceMappingConflict` Event
   and `Ready=False` condition by the reconciler. Ownership is never
   overwritten.
3. A namespace owned by Tenant A cannot be claimed by Tenant B (`Tenant` or
   `NamespaceMapping`); admission denies it and the reconciler reports the
   conflict without partial state.
4. Mapping an existing namespace (`mappingType=mapped`, `ownedByTenant=false`)
   only updates tenancy scope; workloads and namespaces are never recreated or
   restarted.
5. A namespace with no mapping/ownership is denied fail-closed for tenant
   scoped queries (`ErrTenantScopeRequired`).

Tenant reconciliation creates deterministic `owned-<namespace>`
NamespaceMapping records (`mappingType=owned`, `ownedByTenant=true`) for every
`Tenant.spec.namespaces` entry.

## Suspend, delete, retention and explicit deletion

- **Suspend** (`spec.suspended=true`): Tenant `status.phase=Suspended`,
  `Ready=False` (reason `Suspended`) and `Suspended=True`; the enforcer denies
  tenant access and ingestion (`ErrTenantSuspended`); existing data is
  retained. Setting `spec.suspended=false` resumes the tenant and restores
  `phase=Active`.
- **Default delete** (object deleted with `spec.deletionRequested=false`):
  U2 removes only U2-owned management objects (owned NamespaceMappings,
  namespace-scoped tenant RoleBindings, U2 `ResourceQuota`/`LimitRange`
  objects) and removes its finalizer. **Namespaces, workloads and telemetry
  are retained**; reclamation is a separate explicit decision.
- **Explicit deletion** requires `spec.deletionRequested=true` and
  `spec.deletionDecisionRef` pointing at a pre-existing, immutable
  `AuditDecisionRecord` (looked up by metadata.name or `spec.decisionId`).
  - Admission refuses requests with a missing or non-immutable record (fail
    closed on lookup errors).
  - Reconcile refuses without a valid record, sets
    `status.deletionStatus=Failed`, `Ready=False` (reason `DeletionRejected`)
    and emits `DeletionRejected`/`DeletionFailed` Events while preserving data
    and the finalizer.
  - With a valid record the reconciler transitions
    `Requested -> InProgress -> Completed` (or `Failed`), records
    `status.deletionDecisionId`, hands the erasure scope (tenant id,
    namespaces, retention, data classification, decision ref) to the U14
    ComplianceMapper `ErasureHandoff` port, and deletes only U2-owned
    Kubernetes objects. U2 never deletes namespaces, workloads, telemetry or
    audit records — U14 owns erasure execution.
- **Retention**: per-signal metrics/logs/traces days (minimum 1 day, no
  90-day telemetry floor; the 90-day floor applies only to the audit trail),
  served by Contract 26 with defaults 90/30/30 when unset.

## RBAC and authorization

### Operator service RBAC (least privilege)

The drift-checked matrix in `docs/rbac-matrix.md` covers U1 and the U2
additions. U2 grants the manager reconcile access to `tenants`,
`namespacemappings`, `ebpfagentpolicies` (and status), tenant namespace-scoped
`rolebindings`, `resourcequotas` and `limitranges`. `delete` is allowed only
for the U2-owned child kinds (`namespacemappings`, `rolebindings`,
`resourcequotas`, `limitranges`). There is no `cluster-admin`, no wildcard
resource/verb, no `deletecollection`, and no delete on namespaces, workloads,
user data or audit records. The webhook role only gains read access to
`namespacemappings` and `ebpfagentpolicies` for admission validation.
`Forbidden`/`Unauthorized` API errors are terminal: recorded as condition/Event
(`AuthorizationFailed`) and not retried indefinitely.

### Tenant roles (viewer / operator / admin)

Defined in `internal/tenancy/rbac.go` and enforced by the `Authorizer` with an
audit hook on every decision:

| Role | Permissions |
|---|---|
| `viewer` | read-only telemetry/metrics/logs/traces/profiles, gate decisions, waivers, dashboards, status |
| `operator` | viewer + operational writes: waivers, dashboards, alerts, AI action approvals |
| `admin` | operator + tenant RBAC, policies, quotas, RBAC bindings and tenant CR management |

Kubernetes RBAC mapping uses namespace-scoped `RoleBinding`s referencing the
built-in `view`/`edit`/`admin` ClusterRoles — never `cluster-admin` and never a
`ClusterRoleBinding`. Role bindings are re-read on every authorization request
so role updates take effect on the next request, and denials return a clear
`authorization denied` error.

Tenant scope guard: `CheckQueryScope` rejects unscoped queries
(`ErrTenantScopeRequired`) and cross-tenant queries (`ErrCrossTenantAccess`);
never defaults to all tenants.

## Quotas and rate limits

- `Tenant.spec.quotas` reconciles to a per-namespace `ResourceQuota`
  (`tenant-quota`) and a `LimitRange` (`tenant-limits` for container CPU/memory
  maxima).
- `Tenant.spec.rateLimits` drives the per-tenant `Enforcer`: a
  requests-per-minute token bucket, daily ingest byte budget, cardinality
  check and query concurrency slots. State is per tenant, so a breach by
  tenant A never affects tenant B.
- Breaches set `QuotaEnforcementStatus=Exceeded` or
  `RateLimitEnforcementStatus=Throttled`, return clear tenant errors
  (`ErrQuotaExceeded`, `ErrRateLimited`) and invoke the breach callback for
  metrics/conditions; returning within limits restores `Enforced`.
- Quota/rate-limit changes reconcile to new limits and emit `QuotaUpdated` /
  `RateLimitUpdated` Events and update `status.observedGeneration`.

## eBPF agent policy (US5.5 policy portion)

`EbpfAgentPolicy` is disabled by default (`enabled: false`) and a disabled
policy validates as inactive without affecting the platform. When enabled,
validation requires:

- a dedicated `serviceAccountName` that is not an operator ServiceAccount
  (`operator-core-*`, `default`);
- `isolatedFromOperatorRBAC: true` (default true);
- a non-empty `minimalPrivileges` list with no wildcard/`ALL`/`cluster-admin`;
- `imageHardeningValidated: true` and a non-empty `securityTestRef`.

Validation failures set `status.validated=false`, `Ready=False`
(`ValidationFailed`), emit a warning Event and increment
`tenancy_ebpf_policy_validation_failures_total`. U2 does not run a privileged
component; U11 owns the DaemonSet, ServiceAccount and security test execution.

## Contract 8/22/26 tenant-scope API

Served over TLS by the manager on a dedicated pod listener (`--tenancy-api-bind-address`,
default `:8445`). The Kubernetes Service `tenancy-manager` keeps the contracted
port **8443** and targets pod port **8445**, because U1's internal
metrics/health server already binds pod port 8444. The shared serving
certificate includes `tenancy-manager.<namespace>.svc[.cluster.local]`.

| Endpoint | Contract | Response |
|---|---|---|
| `GET /api/v1/tenancy/status` | 8 | `tenantStatus`, `tenants[{name,namespaces}]`, `namespaceMappings[{namespace,tenantId}]`, `conditions[]`; filtered to the caller's permitted tenants |
| `GET /api/v1/tenancy/namespaces/{namespace}/ownership` | 22 | `namespace`, `tenantId`, `owned`, `quotas`, `labels` |
| `GET /api/v1/tenancy/tenants/{tenantId}/scope` | 26 | `tenantId`, `namespaces`, `retention{metricsDays,logsDays,tracesDays}`, `deletion{requested,status}`, `dataClassification[]` |

Security and reliability:

- **Fail-closed authorization**: the default authorizer denies every request.
  The Kubernetes authorizer uses `TokenReview` + `SubjectAccessReview` and
  maps any backend error to `503` (never allow). Missing credentials are
  `401`, authorization/tenant-isolation violations are `403`; a tenant caller
  can only read its own tenants/mappings and cannot read another tenant's scope
  or ownership.
- **Validation**: invalid namespace/tenant path parameters return `400`;
  missing tenants/namespaces return `404`; provider/backend failures return
  `503` with redacted messages.
- **Error schema**: `{"code","message","requestId","details"}` with
  `X-Request-Id` response header; all messages pass secret redaction.
- **Rate limiting**: per-client token bucket, default 100 req/s burst 200,
  configurable through `TENANCY_API_RATE_LIMIT_RPS`; excess returns `429` with
  `Retry-After` and increments `tenancy_scope_api_rate_limited_total`.

## Observability

Metrics (`internal/tenancy/metrics.go`, exposed on the internal metrics
endpoint): `tenancy_reconcile_total{result}`,
`tenancy_reconcile_duration_seconds{controller}`, `tenancy_tenant_total{phase}`,
`tenancy_namespace_mappings_total{type,status}`,
`tenancy_conflicts_total{kind}`, `tenancy_rbac_sync_total{result}`,
`tenancy_quota_status_total{status}`,
`tenancy_rate_limit_status_total{status}`,
`tenancy_deletion_requests_total{status}`, `tenancy_index_size`,
`tenancy_scope_api_requests_total{result}`,
`tenancy_scope_api_request_duration_seconds{path}`,
`tenancy_scope_api_rate_limited_total`,
`tenancy_ebpf_policy_validation_failures_total`.

Events use PascalCase reasons: `TenantReady`, `TenantSuspended`,
`TenantDeleted`, `TenantValidationFailed`, `NamespaceMappingConflict`,
`QuotaExceeded`, `QuotaUpdated`, `RateLimitThrottled`, `RateLimitUpdated`,
`RBACBindingFailed`, `RBACBindingUpdated`, `DeletionRecorded`,
`DeletionFailed`, `DeletionRejected`, `ValidationFailed`,
`AuthorizationFailed`.
