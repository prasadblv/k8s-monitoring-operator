# Functional Design — Entities (u2-tenancy-manager)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U2 TenancyManager)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US4.1–US4.7, US5.5)
- [stories] User Stories — stories.md (AC4.1.1–AC4.7.3, AC5.5.1–AC5.5.3)
- [requirements] Requirements Analysis — requirements.md (FR5, FR6, FR7.6, NFR3.2/NFR5.2/NFR9)
- [components] Domain Design — components.md (TenancyManager)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26, 28/29)

## Source of truth

```yaml
entities:
  - name: Tenant
    description: First-class tenant definition owning namespaces, RBAC bindings, quotas, rate limits, data scoping, and retention policy.
    attributes:
      - name: tenantId
        type: string
        required: true
        unique: true
        constraints: "metadata.name / status.tenantId; immutable after creation"
      - name: namespaces
        type: list[string]
        required: true
        constraints: "non-empty, unique names; owned namespaces cannot be owned by another Tenant"
      - name: quotas
        type: object
        required: true
        constraints: "Contract 1 fields: cpu, memory, pods, storage; values non-negative; invalid quota rejected at admission"
      - name: rateLimits
        type: object
        required: true
        constraints: "Contract 1 fields requestsPerMinute (integer), ingestBytesPerDay (string); tenant admin fields cardinalityLimit and queryConcurrencyLimit require Contract 1 amendment CR-1 (U1 adds to Tenant CRD spec.rateLimits) before implementation; non-negative"
      - name: rbacBindings
        type: list[RBACRoleBinding]
        required: true
        constraints: "roles viewer/operator/admin mapped to Kubernetes RBAC permission sets in docs/rbac-matrix.md"
      - name: monitoringScope
        type: enum[tenant, cluster]
        required: true
        default: tenant
      - name: retentionPolicy
        type: object
        required: true
        constraints: "Contract 1 amendment CR-2 fields in Tenant spec.retention: metricsDays, logsDays, tracesDays (per-signal retention, minimum 1, no 90-day telemetry floor), dataClassification[], deletionRequested, deletionDecisionRef; Contract 26 response serves these values and deletion status/deletion.requested from Tenant status/spec"
      - name: phase
        type: enum[Active, Suspended, Deleting, Failed]
        required: true
        default: Active
      - name: observedGeneration
        type: integer
        required: true
        min: 0
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "creating a valid Tenant reconciles/links namespaces, RBAC bindings, quotas, rate limits, and data scoping and reports Ready (AC4.1.1)"
      - "invalid Tenant (duplicate/invalid quota/empty namespaces) is rejected without partial state (AC4.1.2)"
      - "separate tenants have independent quotas and RBAC (AC4.1.3)"
      - "delete retains namespaces/workloads/telemetry by default; explicit deletion required for data removal (AC4.3.2)"
    relationships:
      - target: NamespaceMapping
        cardinality: one-to-many
        direction: Tenant has many NamespaceMapping entries (owned or mapped)
      - target: RBACRoleBinding
        cardinality: one-to-many
        direction: Tenant owns many RBACRoleBinding entries
      - target: Quota
        cardinality: one-to-one
        direction: Tenant has one Quota set
      - target: RateLimitPolicy
        cardinality: one-to-one
        direction: Tenant has one RateLimitPolicy
      - target: RetentionPolicy
        cardinality: one-to-one
        direction: Tenant has one RetentionPolicy

  - name: NamespaceMapping
    description: Association between a Kubernetes namespace and a tenant, recording whether the namespace is owned or mapped without recreating existing workloads.
    attributes:
      - name: mappingId
        type: string
        required: true
        unique: true
      - name: namespace
        type: string
        required: true
        unique: true
        constraints: "one active owner/mapping per namespace; conflict requests rejected (AC4.2.2)"
      - name: tenantId
        type: string
        required: true
        references: Tenant.tenantId
      - name: mappingType
        type: enum[owned, mapped]
        required: true
      - name: ownedByTenant
        type: boolean
        required: true
        constraints: "true when mappingType=owned; namespaces mapped later keep workload ownership untouched (AC4.2.1)"
      - name: status
        type: enum[Active, Conflict, Pending]
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "mapping an existing namespace scopes telemetry to tenant without deleting/restarting workloads (AC4.2.1)"
      - "conflict resolution precedence: owned membership authoritatively wins over mapped; for mapped-vs-mapped first mapping wins; conflicts reported via condition/Event (AC4.2.2/AC4.2.3)"
    relationships:
      - target: Tenant
        cardinality: many-to-one
        direction: NamespaceMapping belongs to one Tenant

  - name: RBACRoleBinding
    description: Mapping of a Kubernetes identity/subject to a tenant role (viewer/operator/admin) with tenant/namespace-scoped Kubernetes RBAC objects.
    attributes:
      - name: bindingId
        type: string
        required: true
        unique: true
      - name: tenantId
        type: string
        required: true
        references: Tenant.tenantId
      - name: role
        type: enum[viewer, operator, admin]
        required: true
      - name: subjects
        type: list[Subject]
        required: true
        constraints: "subject kind User/Group/ServiceAccount with name"
      - name: scopeNamespaces
        type: list[string]
        required: true
      - name: status
        type: enum[Active, Pending, Failed]
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "no cluster-admin binding for normal operation; least-privilege Kubernetes RoleBindings only (AC4.6.1/AC4.7.1)"
      - "permission sets defined in docs/rbac-matrix.md: viewer = read-only GET/list/watch telemetry, gate decisions, waivers, dashboards/status; operator = viewer + operational writes (waivers, dashboards/alerts, AI action approvals); admin = operator + tenant RBAC/policy/quota/RBAC bindings/tenant CR management; no cluster-admin"
      - "viewer cannot perform write/administrative actions; denied with clear authorization error (AC4.7.2)"
      - "role binding changes take effect on next request (AC4.7.3)"
    relationships:
      - target: Tenant
        cardinality: many-to-one
        direction: RBACRoleBinding belongs to one Tenant

  - name: Quota
    description: Per-tenant resource and telemetry quota limits reconciled to Kubernetes policy objects and reported in status.
    attributes:
      - name: quotaId
        type: string
        required: true
        unique: true
      - name: tenantId
        type: string
        required: true
        references: Tenant.tenantId
      - name: limits
        type: object
        required: true
        constraints: "Contract 1 Quota fields only: cpu, memory, pods, storage; non-negative; ingestion volume/cardinality/query concurrency live exclusively in RateLimitPolicy"
      - name: enforcementStatus
        type: enum[Pending, Enforced, Exceeded]
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "resource quota enforcement: exceeding limits throttles/rejects with clear error and metric; enforcementStatus=Exceeded on breach, Enforced when within limits (AC4.4.1)"
      - "one tenant exceeding limits does not degrade other tenants (AC4.4.2)"
      - "quota updates take effect and emit events recording change (AC4.4.3)"
    relationships:
      - target: Tenant
        cardinality: one-to-one
        direction: Quota belongs to one Tenant

  - name: RateLimitPolicy
    description: Per-tenant rate limits (Contract 1 fields requestsPerMinute/ingestBytesPerDay plus cardinalityLimit/queryConcurrencyLimit requiring Contract 1 amendment CR-1) enforced at admission/query boundaries.
    attributes:
      - name: rateLimitId
        type: string
        required: true
        unique: true
      - name: tenantId
        type: string
        required: true
        references: Tenant.tenantId
      - name: requestsPerMinute
        type: integer
        required: true
        min: 0
        constraints: "Contract 1 Tenant.spec.rateLimits.requestsPerMinute"
      - name: ingestBytesPerDay
        type: string
        required: true
        constraints: "Contract 1 Tenant.spec.rateLimits.ingestBytesPerDay (byte-size string)"
      - name: cardinalityLimit
        type: integer
        required: true
        min: 0
        constraints: "requires Contract 1 amendment CR-1 adding cardinalityLimit to Tenant CRD spec.rateLimits"
      - name: queryConcurrencyLimit
        type: integer
        required: true
        min: 0
        constraints: "requires Contract 1 amendment CR-1 adding queryConcurrencyLimit to Tenant CRD spec.rateLimits"
      - name: enforcementStatus
        type: enum[Pending, Enforced, Throttled]
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "limit ownership: RateLimitPolicy exclusively owns ingestion volume (requestsPerMinute/ingestBytesPerDay), cardinalityLimit, queryConcurrencyLimit; Quota owns cpu/memory/pods/storage"
      - "limits enforced per tenant with throttling/rejection and clear error/metric; enforcementStatus=Throttled on breach, Enforced within limits (AC4.4.1)"
      - "noisy-neighbour isolation: other tenants' performance unaffected when one exceeds limits (AC4.4.2)"
    relationships:
      - target: Tenant
        cardinality: one-to-one
        direction: RateLimitPolicy belongs to one Tenant

  - name: RetentionPolicy
    description: Per-tenant per-signal telemetry retention, data classification, deletion request/status, and erasure handoff (serves Contract 26 response).
    attributes:
      - name: tenantId
        type: string
        required: true
        references: Tenant.tenantId
      - name: metricsDays
        type: integer
        required: true
        min: 1
        default: 90
        constraints: "Contract 26 retention.metricsDays; telemetry retention has no 90-day floor (audit-trail 90-day minimum is owned by U14/U1)"
      - name: logsDays
        type: integer
        required: true
        min: 1
        default: 30
        constraints: "Contract 26 retention.logsDays"
      - name: tracesDays
        type: integer
        required: true
        min: 1
        default: 30
        constraints: "Contract 26 retention.tracesDays"
      - name: dataClassification
        type: list[string]
        required: true
        constraints: "Contract 26 dataClassification[]; documented data classes for minimization/redaction"
      - name: deletionRequested
        type: boolean
        required: true
        default: false
      - name: deletionStatus
        type: enum[NotRequested, Requested, InProgress, Completed, Failed]
        required: true
        default: NotRequested
        constraints: "Contract 26 deletion.status"
      - name: deletionDecisionRef
        type: string
        required: false
        constraints: "immutable decision record id required when deletionRequested=true (AC4.3.3); supplied via Contract 1 amendment CR-2 Tenant.spec.deletionDecisionRef"
      - name: erasureHandoff
        type: object
        required: true
        constraints: "handoff reference to U14 ComplianceMapper erasure workflow (Contract 26/tenant scope API); U2 removes only Tenant-owned K8s objects"
    constraints:
      - "Contract 26 response fields retention.metricsDays/logsDays/tracesDays, deletion.requested, deletion.status, dataClassification[] are served from these attributes and Tenant status"
      - "delete of Tenant retains namespaces/workloads/telemetry unless explicit deletion requested and audited (AC4.3.2/AC4.3.3)"
      - "explicit data deletion audited with immutable record and applies per-tenant retention policy (AC4.3.3)"
    relationships:
      - target: Tenant
        cardinality: one-to-one
        direction: RetentionPolicy belongs to one Tenant

  - name: EbpfAgentPolicy
    description: U2-owned policy/validation expectation for the separately scoped eBPF agent (US5.5); actual DaemonSet implementation is owned by U11, U2 governs enablement/Privilege/isolation assertions.
    attributes:
      - name: agentId
        type: string
        required: true
        unique: true
      - name: enabled
        type: boolean
        required: true
        default: false
      - name: serviceAccountName
        type: string
        required: true
        constraints: "dedicated ServiceAccount separate from operator RBAC; no cluster-admin"
      - name: minimalPrivileges
        type: object
        required: true
        constraints: "capabilities/privileges list limited to minimal required eBPF agent surface"
      - name: isolatedFromOperatorRBAC
        type: boolean
        required: true
        default: true
      - name: imageHardeningValidated
        type: boolean
        required: true
        default: false
      - name: securityTestRef
        type: string
        required: false
        constraints: "reference to passing security test evidence for privileges/image hardening"
    constraints:
      - "separate DaemonSet with own ServiceAccount and minimal capabilities isolated from operator RBAC; never reuses operator cluster-admin (AC5.5.1)"
      - "runs only where explicitly enabled; disabling leaves platform unaffected (AC5.5.2)"
      - "privileges and image hardening documented and validated by security test (AC5.5.3)"
    relationships:
      - target: Tenant
        cardinality: many-to-many
        direction: EbpfAgentPolicy expectations apply per cluster/tenant scope as configured

  - name: IsolationTestResult
    description: Recorded result of tenant-isolation query-path test suite used for CI security gate evidence.
    attributes:
      - name: testRunId
        type: string
        required: true
      - name: queryPaths
        type: list[string]
        required: true
        constraints: "Grafana, AggregationAPI, CLI, chatbot, plus all API query endpoints"
      - name: crossTenantAccesses
        type: integer
        required: true
        min: 0
      - name: passed
        type: boolean
        required: true
        constraints: "true only when every query path rejects cross-tenant access (AC4.5.1–AC4.5.3)"
    constraints:
      - "queries without tenant scoping rejected rather than defaulting to all tenants (AC4.5.2)"
      - "CI fails if any cross-tenant access succeeds (AC4.5.3)"
    relationships:
      - target: Tenant
        cardinality: many-to-many
        direction: IsolationTestResult validates tenant isolation for all tenants
```

## Entity summary

| Entity | Owner | Purpose |
|---|---|---|
| Tenant | U2 TenancyManager | Tenant definition, lifecycle phase, quotas, RBAC, scoping, retention |
| NamespaceMapping | U2 TenancyManager | Owned/mapped namespace association and conflict precedence |
| RBACRoleBinding | U2 TenancyManager | viewer/operator/admin role binding per tenant subject/namespace |
| Quota | U2 TenancyManager | Resource quotas (cpu/memory/pods/storage per Contract 1) and enforcement status Pending/Enforced/Exceeded |
| RateLimitPolicy | U2 TenancyManager | Rate limits (requestsPerMinute/ingestBytesPerDay per Contract 1 + Contract 1 amendment CR-1 cardinality/query concurrency) and status Pending/Enforced/Throttled |
| RetentionPolicy | U2 TenancyManager | Per-signal metrics/logs/traces retention, dataClassification, deletion request/status, erasure handoff to U14 (Contract 26 shape) |
| EbpfAgentPolicy | U2 TenancyManager | Policy/validation expectations for isolated minimal eBPF agent (US5.5; U11 owns DaemonSet) |
| IsolationTestResult | U2 TenancyManager | CI tenant-isolation test evidence across query paths |
