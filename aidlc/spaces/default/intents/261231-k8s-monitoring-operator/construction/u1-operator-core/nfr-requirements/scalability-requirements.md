# NFR Requirements — Scalability (u1-operator-core)

## Sources
- [functional-spec] Functional Design — functional-spec.md (WF-2 discovery, WF-4 upgrade, WF-6 U1 fleet boundary, SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR7.3, BR2.2, BR4.3, BR6.1)
- [requirements] Requirements Analysis — requirements.md (NFR5, NFR1.1)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28)

## Requirements

| ID | Requirement | Target / scaling approach | Verification | Source |
|---|---|---|---|---|
| NFR5.1 | Control-plane horizontal scalability with documented scaling behaviour | Operator runs multiple replicas with leader election for controllers (minimum 2 for availability); admission webhook runs ≥2 replicas and all replicas serve admission requests, scaling horizontally; discovery/reconciliation work is sharded per resource kind/watch queue with bounded concurrency; scaling triggers documented (CPU/reconcile queue depth, HPA for deployment-based components, replica count for webhook) | Multi-replica k3d test; failover test during leader change; load test at per-operator cluster scale; documented scaling runbook | NFR5.1, NFR2.4, FR2.4, AC1.4.3 |
| NFR1.5 | Per-operator baseline scale capacity derived from the installation baseline | Installation baseline is 10 clusters, 500 nodes, and 15,000 pods total across 10 independent operators (one operator per cluster, no cross-cluster watch). Per-operator representative fixture is a cluster share of 50 nodes, 1,500 pods, 150 namespaces, 750 services; single-cluster upper-bound fixture is 500 nodes, 15,000 pods if one cluster carries the full baseline. The operator handles its own cluster's watch/informer caches and discovery snapshot without unbounded memory growth; the fleet fixture runs 10 independent operators totaling 500 nodes and 15,000 pods | Scale fixture test in k3d/envtest: 10 independent operator instances totaling 500 nodes/15,000 pods, plus single-cluster upper-bound fixture; measure reconcile latency/memory/queue depth; pprof retained | NFR1.1, NFR1.5 |
| NFR1.6 | Resource efficiency at scale | Operator replicas stay within documented idle budget (≤250m CPU / ≤512Mi memory) and scaling preserves documented per-replica overhead; no O(N^2) watch/snapshot rebuilds | Benchmark at per-operator cluster fixture and upper-bound fixture; memory profile; budget assertion in CI perf job | NFR10.2 |

## Capacity planning
- **Projected load:** installation baseline is 10 clusters, 500 nodes, and 15,000 pods total across 10 independent operators (one operator per cluster; no cross-cluster control-plane or watch access). Per-operator representative cluster share: 50 nodes, 1,500 pods, 150 namespaces, 750 services; single-cluster upper bound: 500 nodes, 15,000 pods. Operator core watches nodes, namespaces, workloads, Services, StorageClasses, CNI/CSI components within its own cluster only.
- **Discovery/refresh scaling:** discovery is watch-driven with 10-minute configurable full resync (`fullResyncIntervalSeconds` default 600s); resync work is incremental over informer caches to avoid full API list storms.
- **Admission scaling:** webhook replicas ≤ per-replica resource budget; requests are stateless aside from bounded caches (digest-keyed image/scan decision cache with TTL); a slow or unavailable evaluator fails closed within timeout and never accumulates unbounded in-flight work.
- **Scaling triggers:** HPA on CPU and/or custom metrics (admission request rate/latency, reconcile queue depth) for deployment-based components; documented replica guidance for leader-elected controller and webhook; minimum 2 admission replicas maintained during rollout.

## Explicitly out of scope for U1
- Telemetry ingestion throughput (50,000 samples/s), high-cardinality per-tenant limits (NFR5.2) and pluggable streaming/batch backend scaling (NFR5.3) are owned by U4 OTelPipeline and its consumers; U1 only exposes read-only status through Contract 7.
- Multi-cluster central aggregation scaling is owned by U7 AggregationAPI (Contract 29) and U8 DashboardUI; U1 exposes one-cluster identity/version/status only (BR6.1).
