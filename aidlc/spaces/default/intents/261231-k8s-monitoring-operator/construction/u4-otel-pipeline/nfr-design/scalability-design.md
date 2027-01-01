# NFR Design — Scalability (u4-otel-pipeline)

Requirement trace: NFR5.1, NFR5.2, NFR5.3, NFR5.4, NFR6.4.

## Sources
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-7a, WF-6a, WF-7, SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3)
- [performance-requirements] NFR Requirements — performance-requirements.md
- [security-requirements] NFR Requirements — security-requirements.md
- [scalability-requirements] NFR Requirements — scalability-requirements.md
- [reliability-requirements] NFR Requirements — reliability-requirements.md
- [observability-requirements] NFR Requirements — observability-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Design decisions
### SCD-1 — Collector topology and horizontal scale
- `mode=daemonset` runs agent collector on every node (tolerations for control-plane optional via nodePlacement), `mode=deployment` gateway collector replicas >=2 with PDB/anti-affinity and HPA (CPU/memory or custom metrics) bounded by resourceLimits, `mode=sidecar` per selected workload (workloadSelector C3-A2 or Instrumentation C3-A1). U4 controllers run in leader-elected shared manager stateless replicas; workqueues shard per CR/namespace; no cross-cluster state.
- Standard topology: agent DaemonSet -> gateway Deployment (>=2) -> Kafka/broker/backends; OTLP receiver endpoints stable across topology/adapters.
### SCD-2 — Baseline supply and broker partitioning
- Baseline 500 nodes/15k pods/50k samples/s: agent collectors sized per PD-3; gateway collectors scale replicas (3 replicas baseline) with resourceLimits; in-cluster Kafka broker `monitoring-kafka` 50Gi PVC, 3 partitions per contract topic baseline (increase via config), one consumer per pipeline worker; batch backend worker pool per backend configurable maxConcurrentQueries=2.
- Resource budgets/requests/limits documented in docs/otel-capacity.md; Helm/values test asserts defaults.
### SCD-3 — Cardinality/relabel/downsampling/retention scale
- Per-tenant maxSeriesPerTenant/maxLabelCardinality estimated with bounded sketches/LRU per tenant; overflowAction applied per datapoint; relabel/downsample rules <=100 per collector indexed by signal; retention tiers evaluated at export/batch; high-cardinality fixture test at baseline verifies ingest/query NFR1 limits and noisy-tenant isolation.
- Sampler head/tail percentage bounded; dropped/sampled metrics bounded labels; no per-tenant raw labels in Prometheus metrics (aggregate buckets/conditions/logs instead).
### SCD-4 — Batch backend and adapter scalability
- BatchBackend interface supports profiling backends; jobs queued through bounded worker pool with backpressure maxConcurrentQueries/rateLimit, retries/DLQ, idempotent jobId/runId; backend swap config-only without API/CRD breaking change; default oss-default profile uses horizontal backend components (Mimir/Prometheus/ClickHouse/MinIO per profile) from offline bundle.
- Streaming adapters Kafka/Kinesis-compatible scale via partitions/consumer groups/config; adapter failure isolated with buffer/backpressure; CNI/CSI adapter feed isolation per adapter source; unsupported vendor recorded AdapterStatus without affecting pipeline capacity.
### SCD-5 — Contract 10 status API scale
- Status handler serves from cached status snapshot (no backend query on request) up to 200 OTelCollectors/collectors; >200 returns 503 TooManyPipelines error + metric/alert (same bound pattern as U3); sorted deterministic response; token reviews per request no stale auth cache.
## Verification
- Baseline synthetic load/soak at 50k samples/s; multi-partition broker test; noisy-tenant cardinality test; HPA/scale fixture; status API bound/concurrency test; batch backpressure test.
