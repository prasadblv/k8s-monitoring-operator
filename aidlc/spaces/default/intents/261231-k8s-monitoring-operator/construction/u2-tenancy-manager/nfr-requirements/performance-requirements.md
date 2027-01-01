# NFR Requirements — Performance (u2-tenancy-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u2-tenancy-manager workflows WF-1..WF-7, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR8.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Requirements
| ID | Requirement | Target | Verification | Source |
|---|---|---|---|---|
| NFR1.1 | Tenant/namespace mapping scale capacity | Support baseline mapping of 15,000 pods across namespaces/tenants within per-cluster informer/tenant index budgets; namespace mapping lookup bounded in memory | Scale fixture envtest with synthetic namespaces/workloads; memory/latency measurement | NFR1.1 |
| NFR1.5 | Tenant/RBAC/quota/namespace reconcile latency | P95 ≤1s for single-object Tenant/NamespaceMapping/RBAC/quota changes | envtest timing + controller benchmark | NFR1.5 |
| NFR10.2 | Tenancy controller resource budget | U2 controllers operate within operator shared budget ≤250m CPU/≤512Mi memory idle; no unbounded caches | Resource measurement + pprof on baseline fixtures | NFR10.2 |

## Notes
- Admission validation for Tenant CR (quota/rate limit/RBAC/namespace conflict checks) runs within webhook timeout budget defined by U1 (handler deadline below timeoutSeconds).
- Tenant scope lookup used by U7 must be cache/informer-backed; no per-query full list of all namespaces.
