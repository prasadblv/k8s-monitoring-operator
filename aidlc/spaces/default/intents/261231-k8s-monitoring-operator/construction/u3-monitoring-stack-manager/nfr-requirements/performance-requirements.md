# NFR Requirements — Performance (u3-monitoring-stack-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u3-monitoring-stack-manager workflows WF-1..WF-5, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR4.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, 3/4/7/8/10/22/26 cross-unit boundaries)

## Requirements
| ID | Requirement | Target | Verification | Source |
|---|---|---|---|---|
| NFR1.5 | MonitoringStack Kubernetes-object reconcile latency | P95 <=1s for spec validation, status/observedGeneration/conditions/endpoint-status reconcilation and Kubernetes child object reconciliation, measured on fixture 500 nodes / 15,000 pods / 200 MonitoringStacks / 2,000 dashboards / 100 rule sets. External Grafana/attach HTTP I/O is queued bounded background work and excluded from this P95: attach validation end-to-end <=10s total (four endpoints probed in parallel with <=5s each), Grafana provisioning batch <=5s per batch of <=100 dashboards/datasources | envtest/controller benchmark timing with fake client + stub Grafana/attach endpoints; separate attach/provisioning latency tests | NFR1.5 |
| NFR10.2 | Stack controller resource budget (idle, steady, peak) | Idle (no reconcile, warm caches) <=100m CPU / <=192Mi memory; steady-state at baseline 500 nodes / 15,000 pods / 200 MonitoringStacks with warm metadata-only informer caches (PartialObjectMetadata/metadata transform, field selectors where applicable) and component status polling <=250m CPU / <=512Mi memory; peak during pod churn (1,000 pod events/min for 5m) <=500m CPU / <=768Mi memory. Documented component overhead for each shipped managed component (Grafana, Prometheus/Mimir, Loki, Tempo, Alertmanager) with explicit requests/limits; operator manager Deployment resources raised to requests 250m/512Mi limits 500m/768Mi (via U1/U15 chart) for peak | pprof/heap profile + container CPU/memory metrics over 30-min soak fixture (500 nodes / 15k pods synthetic, 1,000 pod churn/min); Helm values/requests-limits review | NFR10.2 |
| NFR1.3 | U3 status API query latency (Contract 9); dashboard/AggregationAPI latency owned by U7/U8 | `/api/v1/monitoring/status` P95 <=200ms, P99 <=500ms under 50 concurrent requests at baseline 200 stacks; U7/U8 dashboard query latency separately owned by those units | HTTP benchmark with kube fake/stub provider + concurrency fixture | NFR1.3 |
| NFR1.2 | Alert evaluation latency | N/A — alert evaluation window is Prometheus runtime; U3 validates/applies rules so alerts fire within configured evaluation window (see reliability) | Rule apply + evaluation test | NFR1.2 |

## Notes
- External Grafana/attach I/O runs as bounded queued work with its own latency targets (attach validation <=10s total, provisioning batch <=5s per 100 documents) and a 10s configurable HTTP client timeout; it never blocks the main Kubernetes-object reconcile queue beyond enqueueing.
- Attach-mode endpoint probes use parallel bounded timeouts (<=5s each) with overall controller budget so other stacks reconcile unaffected; queued work retries transient failures with backoff jitter cap 5m.
- Resource measurement fixture is synthetic/kind at baseline 500 nodes / 15,000 pods; cache bounding uses controller-runtime metadata-only cache transforms for Pods (no full pod specs) and field selectors where supported.
