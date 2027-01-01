# NFR Requirements — Reliability (u2-tenancy-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u2-tenancy-manager workflows WF-1..WF-7, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR8.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Requirements
| ID | Requirement | Target / behaviour | Verification | Source |
|---|---|---|---|---|
| NFR2.1 | Tenancy management availability | ≥99.9% monthly availability as part of operator control plane (HA replicas/leader election via U1 manager; PDBs) | Multi-replica failover test; readiness checks | NFR2.1 |
| NFR2.3 | Graceful degradation and data preservation | Controller failure/restart preserves Kubernetes CRDs/status/RBAC/quotas; suspend retains data; delete default retains telemetry; explicit deletion requires audited flow; errors degrade gracefully | Chaos/restart tests; suspend/delete/retention envtest | NFR2.3, BR3.1–BR3.3 |
| NFR2.4 | Leader election/stateless controllers | U2 controllers run with operator manager leader election; no single point of failure; admission validation fails closed | Leader failover tests; webhook negative tests | NFR2.4 |
| NFR12.1 | Upgrade preserves tenancy state | Upgrading operator preserves Tenant/NamespaceMapping/RBAC/quota/retention resources and audit references with no manual migration | ulimit upgrade fixture from previous minor; preserved objects check | NFR12.1 |
| NFR12.2 | CRD versioning/conversion | Tenant CRD versioning/conversion/deprecation follows U1 contract policy; old versions served until deprecation schedule | Conversion round-trip tests; served-version tests | NFR12.2 |

## Recovery
- Durable state in Kubernetes API/etcd; stateless controllers rebuild informer caches on failover; U2 documents recovery/rollback and retention/reclaim behavior.
