# Functional Design — Questions (u2-tenancy-manager)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U2 TenancyManager, walking-skeleton foundation with U1)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US4.1–US4.7, US5.5; cross-cutting US4.5/US4.6/US4.7/US5.5/US10.3)
- [stories] User Stories — stories.md (acceptance criteria for US4.1–US4.7, US5.5, US10.3)
- [requirements] Requirements Analysis — requirements.md (FR5, FR6, FR9.2, NFR3/NFR5/NFR9)
- [components] Domain Design — components.md (TenancyManager: Tenant, NamespaceMapping, RBACRole)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26, 28/29)

## Confirmed context
- Walking skeleton ON; U2 forms foundation with U1 (U1 already implements CRD framework, admission webhook, OperatorConfig/ManagedCluster, read-only status Contract 7).
- Tenant CRD schema per Contract 1: `monitoring.platform.io/v1alpha1`, namespaces, quotas, rateLimits, rbacBindings (viewer/operator/admin), monitoringScope.
- Tenant isolation enforced on every query path (FR5.5); no cluster-admin binding for normal operation (FR6.1).
- U2 owns Tenant, NamespaceMapping, RBACRole entities; U14 owns compliance AuditRecord; U7 enforces tenant-scoped queries via AggregationAPI; U1 admission path fail-closed.

---

## Q1. Tenant-to-namespace ownership and mapping model

- **A. Explicit ownership + mapping resources:** Tenant CR lists owned namespaces and owns them via controller-managed association; existing namespaces map via a `NamespaceMapping` resource (or Tenant mapping entries) with `mappingType` (owned/mapped) and `ownedByTenant`; mapping never takes ownership away from a namespace owned by another tenant; conflict detection rejects collisions with a terminal validation condition (FR5.2/FR5.3).
- **B. Tenant CR owns namespaces directly via Kubernetes ownerReferences only:** no mapping resource; existing namespaces cannot be mapped without recreation.
- **C. Label-only mapping:** namespaces carry a tenant label; conflicts resolved last-writer-wins with no explicit mapping resource.
- **X.** Other (please specify)

[Answer]: 1

## Q2. RBAC role mapping and binding model

- **A. Kubernetes RBAC-native roles via tenant RoleBindings:** viewer/operator/admin map to documented Kubernetes ClusterRole/Role permission sets; U2 creates role bindings scoped to tenant namespaces and namespace resources (no cluster-admin binding); user identity via kubeconfig/OIDC; U7/API authorization consumes role bindings/impersonation; role changes take effect on next request.
- **B. Custom operator-only RBAC stored in Tenant CR:** access enforced by operator API only; no Kubernetes RBAC objects created.
- **C. Per-user ServiceAccounts with token secrets stored by U2:** operator manages tokens; no Kubernetes RoleBindings.
- **X.** Other (please specify)

[Answer]: 1

## Q3. Quota and rate-limit enforcement model

- **A. Kubernetes-native ResourceQuota/LimitRange + Tenant status enforcement:** U2 reconciles tenant quotas into Kubernetes ResourceQuota/LimitRange in scoped namespaces and enforces rate limits at operator/admission layer (tenant token-bucket/admission check or documented metric), reporting usage/conditions in Tenant status; violations surface as admission deny or condition/Event; per-tenant limits configurable.
- **B. Tenant CR stores quotas only; no Kubernetes ResourceQuota objects; U2 only reports over-quota in status.**
- **C. Custom quota engine with separate database for usage accounting.**
- **X.** Other (please specify)

[Answer]: 1

## Q4. Suspend/delete lifecycle and data retention

- **A. Explicit lifecycle state machine:** Tenant status phase Active/Suspended/Deleting/Failed; suspend pauses reconciliation/access for the tenant while preserving tenant data, RBAC/quota objects and CRs; delete triggers defined retention behavior (tenant data retained unless explicit deletion flag/audit record per U1 OperatorConfig/policy; erasure forwarded to U14/retention policy); explicit auditable decision record for destructive deletion; docs explain reclamation.
- **B. Delete immediately removes all tenant resources and data; no suspend state.**
- **C. Suspend deletes workloads and data; delete only removes CR.**
- **X.** Other (please specify)

[Answer]: 1

## Q5. Namespace ownership vs mapping conflict precedence

- **A. Owned membership is authoritative; mapped entries conflict-rejected:** if a namespace is owned by Tenant A, a mapping request from Tenant B is rejected; if a namespace is mapped to A and B, first mapping wins and the other is rejected with clear condition/event; precedence documented (owned > mapped; first mapping wins for mapped). If namespace is both owned and mapped by same tenant, owned takes precedence; conflicts reported via condition/Event.
- **B. Most recent mapping/ownership claim wins (last-writer-wins).**
- **C. Allow shared namespaces across tenants with quota partitioning.**
- **X.** Other (please specify)

[Answer]: 1

## Q6. Tenant deletion data erasure integration

- **A. U2 delegates data erasure to retention/erasure owners:** U2 removes Tenant-owned Kubernetes objects (RoleBindings/Quota/NamespaceMapping/Tenant CR), preserves audit/telemetry retention then hands tenant deletion scope to U14 ComplianceMapper for data-erasure workflow per Contract 26 (tenant scope for retention/deletion); U2 records an auditable deletion decision/records; no direct telemetry/audit deletion by U2.
- **B. U2 deletes all tenant telemetry/audit data directly.**
- **C. Deletion leaves all data indefinitely with no erasure handoff.**
- **X.** Other (please specify)

[Answer]: 1
