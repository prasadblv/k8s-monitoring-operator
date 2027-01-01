# NFR Design — Performance (u4-otel-pipeline)

Requirement trace: NFR1.1, NFR1.3, NFR1.5, NFR1.6, NFR10.2.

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
### PD-1 — Collector/pipeline reconcile off the hot path
- OTelCollector/BatchJob controllers use controller-runtime workqueue keyed by object; P95 <=1s for Kubernetes-object spec/status/child reconciliation (validating spec, rendering ConfigMaps/Deployment/DaemonSet, updating status/observedGeneration/conditions) measured with fake-client benchmark at baseline 500 nodes/15k pods/100 collectors/50 BatchJobs. Collector config apply/rollout and external calls are not in hot reconcile blocking; status updates use requeue/resync 5m.
- Collector render path deterministic/idempotent; unchanged config produces no API writes (hash comparison).
### PD-2 — Ingest/query latency and processing budget
- Ingest-to-queryable <=30s at baseline (leaves >=30s of 1-minute alert evaluation budget): collector batch timeout default 5s (max 10s), export batch/queue flush <=10s, backend visibility/index lag <=15s. Targets verified with synthetic OTLP load and timestamp of first queryable point.
- Contract 10 `/api/v1/otel/status` served from cache/status snapshot; P95 <=200ms/P99 <=500ms at 50 concurrent requests; auth TokenReview/SAR <=2s client timeout per request.
### PD-3 — Buffer/broker sizing and pipeline resources
- Default offline KV broker `monitoring-kafka` single-node KRaft: 50Gi persistent PVC (`storageClassName` operator setting default), resource requests 500m CPU/1Gi memory, limits 2 CPU/4Gi memory; 3 partitions per contract topic (telemetry.summaries, ebpf.profiles, cost.metrics, cni.csi.metrics) at baseline. Collector persistent queue file_storage/buffer sizing: 10Gi PVC per gateway replica, 1Gi per daemonset pod; memory_limiter 80% of container limit. Collector defaults: daemonset agent req 200m/256Mi limit 1/1Gi; gateway deployment 2+ replicas req 500m/512Mi limit 2/2Gi; sidecar 100m/128Mi req 500m/512Mi limit; broker 50Gi PVC.
- U4 controller share within shared operator manager pod per-pod budget: idle <=100m/<=192Mi, steady <=250m/<=512Mi, peak churn <=500m/<=768Mi; U4 controller itself (no Pod informer unless discovery needs it) uses read-only cluster discovery informers with metadata-only transforms retaining only fields needed for CNI/CSI detection (metadata/labels/owner) and Pods metadata+spec.nodeName+status.phase; measured by differential U4 disabled vs enabled pprof/container metrics on 500-node/15k-pod fixture; documented overhead table in docs/otel-capacity.md.
### PD-4 — Streaming/batch throughput and backpressure
- Kafka/Kinesis-compatible adapters batch messages (default batch 500 events or 1s flush), bounded in-flight requests, retry backoff jitter base 1s cap 5m, DLQ after N attempts/config; offline default broker no external call.
- BatchJob backpressure defaults maxConcurrentQueries=2 (configurable), rateLimit queries/min, query timeout 5m, retry max 3 with backoff; worker pool size 2 per backend; oversized result streamed/paged to output ref.
### PD-5 — Cardinality/relabel/downsampling performance
- Streaming cardinality estimator for maxSeriesPerTenant/maxLabelCardinality with per-tenant bounded LRU/hash sketch; overflowAction sample/drop/aggregate applied in O(1) per datapoint; relabel/downsample rules bounded to <=100 rules/collector and indexed by signal; retention tier evaluation on export/batch not per-datapoint.
## Verification
- Benchmarks/timing tests; synthetic OTLP baseline load (50k samples/s) asserting <=30s queryable and latency targets; resource soak/differential pprof; backpressure/DLQ tests; bounded-memory/cardinality tests.
