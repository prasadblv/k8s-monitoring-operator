# NFR Design — Scalability (u2-tenancy-manager)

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
### SCD-1 — Scaling model
- U2 controllers run under U1 operator manager replicas >=2 leader-elected; stateless, failover only; tenant/namespace indexes rebuilt from informers on leader change; no cross-cluster tenancy state.
- Work sharded per object key (tenant/namespace) in workqueues; bounded concurrency; namespace index scales to baseline 15,000 pods across namespaces using map lookups O(1).
### SCD-2 — Limits and noisy-neighbour isolation
- Tenant limits: Quota owns cpu/memory/pods/storage; RateLimitPolicy owns requestsPerMinute/ingestBytesPerDay (Contract 1) + cardinalityLimit/queryConcurrencyLimit (Contract 1 amendment CR-1). Per-tenant token-bucket/config enforced at admission/query boundary; tenant A breach sets Exceeded/Throttled and must not degrade tenant B; isolation load test with two tenants.
- No external cache/DB; no tenant data cached beyond bounded informer/index; tenant scope query cache per request bounded.
### SCD-3 — Scaling verification
- Envtest/kind scale fixture with synthetic namespaces/pods (15,000 pods baseline), two-tenant noisy-neighbour load test, reconcile latency P95 measurement; scaling triggers documented for operator replicas (U1) and tenant index limits.
