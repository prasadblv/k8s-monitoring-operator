# NFR Design — Logical Components (u2-tenancy-manager)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md
- [security-requirements] NFR Requirements — security-requirements.md
- [scalability-requirements] NFR Requirements — scalability-requirements.md
- [reliability-requirements] NFR Requirements — reliability-requirements.md
- [observability-requirements] NFR Requirements — observability-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-7, SM-1..SM-3)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Logical component inventory
| Component | Responsibility | Interfaces / boundaries | Scaling / failure domain | Blast radius & isolation |
|---|---|---|---|---|
| Tenant Controller | Reconcile Tenant CRUD/lifecycle, namespaces/RBAC/quotas/rate limits/retention, status/conditions | Kubernetes API CRDs/status/events; emits RBAC/ResourceQuota/LimitRange; U1 framework admission/CRDs | Leader-elected controller under U1 manager; failure pauses tenancy reconcile but not existing workloads; rebuild index from informers | Failure affects tenancy management only; existing tenant RBAC/quotas/namespaces persist; reports degraded conditions |
| Namespace Mapping Controller | Map existing namespaces/owned namespaces, precedence/conflict detection, scope index | Kubernetes API Namespace/Tenant/NamespaceMapping; telemetry scope hint for U4/U7 | Same manager leader; bounded informer index | Conflict failure rejects claim/reports condition; no ownership overwrite; workloads untouched |
| RBAC Binder | Reconcile viewer/operator/admin RoleBindings from Tenant rbacBindings; enforce least privilege | Kubernetes RBAC API; docs/rbac-matrix.md permission sets; identity via kubeconfig/OIDC | Leader-elected; no cluster-admin | Failure leaves existing bindings; denied operations fail explicit; no privilege escalation |
| Quota & RateLimit Controller | Reconcile ResourceQuota/LimitRange + RateLimitPolicy status; breach metrics/conditions | Kubernetes quota APIs; RateLimitPolicy/Tenant CRD fields; admission/query boundary enforcement hooks (U1/U7/U4) | Leader-elected; per-tenant statuses | Breach isolates tenant (Exceeded/Throttled); other tenants unaffected; fail closed if enforcement backend unavailable |
| Retention & Deletion Controller | Serve Contract 26 scope data, handle deletion request/audit ref validation, erasure handoff | Tenant spec retention/deletion fields (Contract 1 amendment CR-2); U14 Contract 26 erasure workflow; audit decision record reference | Leader-elected; synchronous on explicit deletion validation | Destructive deletion requires immutable audited ref; failure preserves data; default delete retains telemetry/namespaces |
| Tenant Scope API (Contract 26) | Read-only tenant scope lookup for U7/U12/U14 | GET /api/v1/tenancy/tenants/{tenantId}/scope | Served by U2 operator service; cache-backed | Failure returns error; no cross-tenant data; read-only |
| Authz Isolation Guard / CI Suite | Enforce/verify tenant isolation across Grafana/API/CLI/chatbot; unscoped queries rejected | Query path instrumentation/tests; CI security suite | Build/CI + runtime guard | Cross-tenant access fails closed and CI blocks merge |
| eBPF Agent Policy Validator | Validate EbpfAgentPolicy expectations (separate SA, minimal caps, disabled by default, hardening test) | Policies object; U11 DaemonSet implementation consumed outward | Validation/controller logic; no privileged runtime component in U2 | Failure blocks eBPF enablement only; operator/monitoring unaffected |
## Shared resources and isolation
- Shared U1 operator manager/CRD framework/admission webhook; U2 adds controllers and CRD extensions via Contract 1 amendments CR-1/CR-2.
- Shared namespace ownership index guarded by controller; single writer leader election; no cross-cluster state.
- Shared RBAC matrix docs/rbac-matrix.md; drift fails CI; no cluster-admin.
- Shared audit stores U1/U14; U2 references immutable decision IDs; no direct telemetry/audit deletion.
- Cross-unit: U7 consumes tenant scope/authz; U4/U7 enforce telemetry/cardinality limits; U14 owns erasure execution (Contract 26); U11 owns eBPF DaemonSet.
