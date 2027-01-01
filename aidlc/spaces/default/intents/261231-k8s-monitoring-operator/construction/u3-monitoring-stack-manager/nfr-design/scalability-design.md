# NFR Design — Scalability (u3-monitoring-stack-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-5, SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR4.3)
- [performance-requirements] NFR Requirements — performance-requirements.md
- [security-requirements] NFR Requirements — security-requirements.md
- [scalability-requirements] NFR Requirements — scalability-requirements.md
- [reliability-requirements] NFR Requirements — reliability-requirements.md
- [observability-requirements] NFR Requirements — observability-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, cross-unit)

## Design decisions
### SCD-1 — Controller scaling and work partitioning
- U3 controllers run in shared U1 operator manager with >=2 replicas leader election; stateless failover; reconcile workqueue shards per MonitoringStack/namespace with bounded concurrency (default 5). External I/O uses the single shared bounded job queue (capacity 1024, 4 workers, dedup key `<namespace>/<stackName>/<jobType>`, per-key serialization, round-robin per tenant namespace with max 2 in-flight jobs/tenant, backoff jitter cap 5m) defined in performance-design PD-1/PD-2; one stack/tenant cannot starve others.
- Dashboard catalog reconciliation scales incrementally (hash/diff per dashboard/datasource); only changed items uploaded; batching <=100 docs/request.
### SCD-2 — Baseline managed stack capacity
- Managed component rendering supports baseline 500 nodes / 15,000 pods / 50,000 samples/s: HA replicas >=2 for Prometheus/Mimir, Loki, Tempo, Grafana, Alertmanager; documented requests/limits and anti-affinity/PDB; HPA hooks where metrics-server/Adapter available; retention bounded by spec.prometheus.retentionDays; Prometheus/Mimir backend selection via C2-A2.
- Sizing documented in `docs/stack-capacity.md` with component overhead table; Helm values carry requests/limits; validation fixture uses synthetic 500 nodes/15k pods/50k samples/s load (stub or kind where resources allow).
### SCD-3 — Own informers cache bounding
- controller-runtime cache uses the performance-design PD-3 decided transform: Pods retain only metadata + `spec.nodeName` + `status.phase`; Nodes/Namespaces/Deployments/StatefulSets/DaemonSets retain metadata + replica/readyReplica counts only; read-only cluster-scoped. Caches scale to baseline 500 nodes/15k pods and sync <30s; cache memory within NFR10.2 per-shared-manager-pod budget; metrics expose cache sizes. Pod-to-node and phase for starter dashboards come from retained fields; all quantitative metrics come from Prometheus.
### SCD-4 — Starter dashboards discovery path
- Starter dashboard generation gated on WaitForCacheSync + stack Ready; <=60s after Ready+cache sync for <=20 dashboards at baseline; informer watch/RBAC failure => DiscoveryUnavailable/Degraded condition (no false Ready); Grafana API failure => Degraded + backoff retry; starter dashboards only match observed resources.
### SCD-5 — Multi-tenant isolation at scale
- Tenant-scoped alerting rules/routes/dashboards derived per tenant with tenant labels and separate resource names; noisy tenant provisioning queue bounded/serialized per stack key; tenant A overload does not delay tenant B reconciles.
## Verification
- Multi-stack load fixture (200 stacks/2,000 dashboards/100 rule sets), cache sync timing, memory profiling at baseline, tenant noisy-neighbour test, starter-dashboard timing/failure tests.
