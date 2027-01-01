# NFR Requirements — Scalability (u3-monitoring-stack-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u3-monitoring-stack-manager workflows WF-1..WF-5, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR4.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, 3/4/7/8/10/22/26 cross-unit boundaries)

## Requirements
| ID | Requirement | Target / scaling approach | Verification | Source |
|---|---|---|---|---|
| NFR1.1 | Baseline cluster capacity for managed stack and own watch caches | Managed default stack deployed/sized by U3 MUST support baseline **500 nodes / 15,000 pods / 50,000 samples-per-second** ingestion: Prometheus/Mimir, Loki, Tempo, Grafana and Alertmanager rendered with HA replicas ≥2 each, documented CPU/memory requests+limits in Helm values, retention bounded by spec.retentionDays, and horizontal scaling via HPA/anti-affinity. U3 controller watch-cache assumptions: metadata-only transforms for Pods (no full pod specs), field selectors where supported, caches bounded to baseline 500 nodes + 15,000 pods + namespaces/workloads; cache memory within NFR10.2 budget and cache sync <30s at baseline | Kind/synthetic fixture with 500 nodes / 15,000 pods / 50k samples/s ingestion load; verify stack capacity/query success, component requests/limits, cache sync time, controller memory | NFR1.1 |
| NFR5.1 | Horizontal scalability of stack management | U3 controllers run under leader-elected operator manager replicas (stateless failover); workqueues shard per MonitoringStack/namespace; dashboard catalog reconciliation scales with stacks/dashboards; no cross-cluster state | Multi-replica/leader failover test; fixture with multiple stacks/dashboards | NFR5.1 |
| NFR5.2 | Multi-tenant stack/dashboard/rule isolation at scale | Per-tenant alerting rule files/routes/dashboard scoping scale independently; tenant A noisy/drift-heavy provisioning does not block tenant B reconciles; bounded workqueue concurrency | Multi-tenant fixture load test; per-tenant reconcile timing | NFR5.2, BR2.3/BR3.3/BR4.3 |
| NFR5.3 | Pluggable backends (U4 owned) | N/A — streaming/batch backend pluggability owned by U4 OTelPipeline; U3 provides endpoints | Cross-unit check | NFR5.3 |
| NFR1.6 | RAG/batch scaling | N/A — owned by U10 AI/RAG and U4 OTelPipeline | Cross-unit check | NFR1.6 |
| NFR5.4 | Starter-dashboard provisioning via U3 own informers | Starter dashboards MUST provision only after `WaitForCacheSync` for U3's controller-runtime informers (Nodes, Namespaces, Deployments/StatefulSets/DaemonSets, Pods) and stack Ready; ≤60s after stack Ready + cache sync for the starter set (≤20 dashboards) at baseline 500 nodes/15k pods; if informer watches or RBAC reads fail, controller reports `DiscoveryUnavailable`/Degraded condition (no false Ready, no starter dashboards claimed provisioned), retries with backoff; if Grafana API unavailable, reports Degraded with actionable condition and retries | Fake informer/cache sync gating tests, failure/RBAC-denied tests, stub Grafana provisioning timing test | NFR5.4, BR3.1 |

## Notes
- Starter dashboards/catalog documents are rendered into Grafana in batches; large catalogs reconciled incrementally with drift status per item.
- Component deployments (Prometheus/Mimir/Loki/Tempo/Grafana/Alertmanager) render HA replicas ≥2 and documented requests/limits from Helm values; scale-out follows HPA/anti-affinity; U3 controller itself remains stateless with metadata-only watch caches bounded to the baseline above.
