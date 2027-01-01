# NFR Design — Performance (u2-tenancy-manager)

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
### PD-1 — Informer-backed tenant/namespace index and fast lookups
- Maintain controller-runtime shared informer caches for Tenant, NamespaceMapping, RoleBindings, ResourceQuota; maintain in-memory tenant index keyed by namespace -> tenantId/ownedByTenant/mappingType and tenantId -> namespaces/RBAC/quota refs; updated on watch events; no per-request API list.
- Tenant/RBAC/quota reconciliation uses workqueue dedup per object key; steady-state single-object changes meet P95 <=1s (NFR1.5).
- Index updates O(1) per namespace/Tenant event; full rebuild only on resync (default 10m) from cache.
### PD-2 — Admission validation latency
- Tenant validation webhook checks in-memory namespace ownership index + Tenant spec schema; validation P99 within U1 webhook handler deadline (below timeoutSeconds); namespace conflict checks reject before any write; cached quota/rate values from Tenant CRD.
### PD-3 — Resource budgets and bounded caches
- U2 controllers run in operator manager sharing budget <=250m CPU/<=512Mi idle; namespace index size bounded by cluster namespaces/pods baseline 15,000 pods; no unbounded caches; metrics for index size/reconcile latency.
- Tenant scope lookup for U7 served from Contract 26 API backed by caches; no full-cluster scan per query.
## Verification
- envtest timing benchmark for Tenant create/update/RBAC sync; namespace mapping conflict check benchmark; memory/profile capture on 15,000-pod fixture; latency regression >10% blocks merge.
