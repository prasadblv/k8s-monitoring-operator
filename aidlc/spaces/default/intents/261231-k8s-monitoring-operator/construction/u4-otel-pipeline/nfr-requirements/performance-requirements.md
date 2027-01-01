# NFR Requirements — Performance (u4-otel-pipeline)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u4-otel-pipeline workflows WF-1..WF-7a, WF-6a, WF-7, state machines SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12, FR4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Requirements
| ID | Requirement | Target | Verification | Source |
|---|---|---|---|---|
| NFR1.1 | Baseline ingestion capacity | Pipeline ingests telemetry for baseline **500 nodes / 15,000 pods / 50,000 samples-per-second** (plus traces/logs/profiles within baseline load) with per-tenant cardinality enforcement; collector DaemonSet/Deployment sizing documented in values/docs (CPU/memory requests/limits per collector mode; default daemonset resources 200m/256Mi req–1/1Gi limit per collector pod; deployment 500m/512Mi req–2/2Gi limit) and HPA where applicable; in-cluster Kafka broker sized for baseline channels with 3 partitions per topic (or configured) and 1Gi buffer storage | Kind/synthetic load generator at 50k samples/s baseline; ingest + query latency/throughput within NFR1 limits; capacity fixture documented in docs/otel-capacity.md | NFR1.1 |
| NFR1.5 | Collector/pipeline reconcile latency | P95 <=1s for OTelCollector/BatchJob spec/status/child reconcile (Kubernetes-only; collector config rendering/apply and external endpoints measured separately); status/observedGeneration updated promptly | Controller benchmark fixture (fake client/stub collectors) | NFR1.5 |
| NFR1.6 | High-cardinality/batch analytics scaling | Batch analytics/query pipeline scales to baseline cardinality; downsampling/retention tiers reduce active series; batch jobs bounded by maxConcurrentQueries/rateLimit; no O(N^2) query/ingest regressions | Load test with high-cardinality fixture; batch backpressure benchmark | NFR1.6 |
| NFR10.2 | Pipeline resource budget | U4 controllers within shared operator manager per-pod budget (idle <=100m/<=192Mi, steady baseline <=250m/<=512Mi, peak churn <=500m/<=768Mi) using metadata-only Pod cache transform if U4 discovery uses pods; collector/backend workloads use documented requests/limits; per-component overhead table (otel-collector, kafka broker, batch worker) in docs/otel-capacity.md | Resource measurement/pprof differential U4 disabled vs enabled on 500-node/15k-pod fixture; Helm/values review | NFR10.2 |
| NFR1.3 | Telemetry query latency support | Pipeline attributes/enriches within ingest path so U7 query latency not increased; Contract 10 status API P95 <=200ms/P99 <=500ms at 50 concurrent requests; telemetry ingest-to-queryable window <=60s at baseline (with collector batch timeout <=5s and export interval <=10s) | Synthetic OTLP load + query/status timing tests | NFR1.3 |
| NFR1.4 | Admission/evaluation latency | N/A — admission evaluation latency owned by U1/U5/U6; U4 validation is controller/admission API validation within standard webhook budget | Cross-unit check | NFR1.4 |

## Notes
- Collector modes: daemonset collector per node (agent), deployment collector per cluster (gateway), sidecar per selected workload; baseline deployment includes agent + gateway pipeline (DaemonSet + Deployment) with documented resource budgets.
- Default offline broker `monitoring-kafka` uses single-node KRaft broker with persistent 50Gi PVC for baseline buffer; no external Kafka dependency; broker resource requests/limits documented (500m/1Gi req, 2/4Gi limit).
- Collector batch defaults: batch.enabled=true, timeoutMs default 5000, batchSize default 8192 (within Contract 3 min 1); trace sampling configured per spec.
