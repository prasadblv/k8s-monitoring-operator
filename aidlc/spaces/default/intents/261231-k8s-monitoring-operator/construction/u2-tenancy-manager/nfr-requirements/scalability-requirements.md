# NFR Requirements — Scalability (u2-tenancy-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u2-tenancy-manager workflows WF-1..WF-7, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR8.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Requirements
| ID | Requirement | Target / scaling approach | Verification | Source |
|---|---|---|---|---|
| NFR5.1 | Horizontal scalability of tenancy management | Tenant/RBAC/quota controllers scale with operator manager replicas (leader-elected single active writer; stateless failover); namespace/tenant indexes sharded per namespace/resource kind; no cross-cluster state | Multi-replica envtest/kind failover test; scale fixture timing | NFR5.1 |
| NFR5.2 | Per-tenant cardinality/isolation configuration | Tenant rate limits include cardinalityLimit/queryConcurrencyLimit (Contract 1 amendment CR-1) enforced per tenant; noisy-neighbour isolation test proves tenant B unaffected by tenant A overload | Load fixture tests with two tenants; limit breach statuses Throttled/Exceeded | NFR5.2, BR4.1/BR4.2 |

## Notes
- U2 owns tenant scope/limits configuration; enforcement of telemetry/cardinality at ingestion/query boundaries is implemented by U4/U7 consuming Contract 1/8/11/12 fields.
- No external database or cache service; state in Kubernetes API/etcd.
