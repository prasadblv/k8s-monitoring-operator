# NFR Requirements — Scalability (u4-otel-pipeline)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u4-otel-pipeline workflows WF-1..WF-7a, WF-6a, WF-7, state machines SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12, FR4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Requirements
| ID | Requirement | Target / scaling approach | Verification | Source |
|---|---|---|---|---|
| NFR5.1 | Horizontal scaling of pipeline | OTelCollector mode daemonset scales per node; deployment/gateway collector scales via replicas/HPA; collectors stateless with buffering; U4 controllers in leader-elected shared manager stateless; batch workers bounded/concurrent; no cross-cluster state | Multi-replica/kind scale test; controller failover test | NFR5.1 |
| NFR5.2 | Per-tenant cardinality/isolation | `cardinalityLimits.maxSeriesPerTenant`/`maxLabelCardinality` enforced per tenant independently with overflowAction sample/drop/aggregate and metrics; tenant A overload/cardinality breach must not degrade tenant B ingest/query; high-cardinality load test at baseline; per-tenant alert/ingest limits honored | Noisy-neighbour high-cardinality load test two tenants; per-tenant limit metrics | NFR5.2, BR6.1/BR6.3 |
| NFR5.3 | Pluggable streaming/batch backends scale | Kafka/Kinesis-compatible adapters and batch backends scale independently via partitioning/consumer groups/config; swap does not break APIs; offline default in-cluster broker scales with partitions | Adapter/backend swap integration test; multi-partition load test | NFR5.3, BR4.1/BR4.2/BR5.1/BR5.3 |
| NFR5.4 | Starter/adaptive sampling scale | Trace sampling head/tail and downsampling scale at baseline sample rate; sampling does not drop trace/metric/log correlation; sampling/drop metrics bounded labels | Sampling load test at baseline; correlation test | NFR5.4 |
| NFR6.4 | OTel Collector compatibility | Collector config/CRD conventions compatible with stable OpenTelemetry Collector/Operator (otlp receivers grpc/http, batch/memory_limiter/tail_sampling processors, otlp/otlphttp/prometheus exporters); no deprecated removed components; version pinned U15 | Config schema/kind e2e with OTLP test clients | NFR6.4 |

## Notes
- Baseline 500 nodes / 15k pods / 50k samples/s scales horizontally through per-node DaemonSets and horizontally scaled gateway Deployment; Kafka channels partitioned per signal (metrics/logs/traces/profiles/cost/summaries).
- Collector buffer policy bounded (memory_limiter + persistent queue/file_storage where enabled) sized for transient adapter/backend outages; backpressure to OTLP clients rather than unbounded memory.
- Batch backends scale per backend (Mimir/ClickHouse/MinIO) with U4 job limits; adapters swap via configuration without altering OTLP APIs.
