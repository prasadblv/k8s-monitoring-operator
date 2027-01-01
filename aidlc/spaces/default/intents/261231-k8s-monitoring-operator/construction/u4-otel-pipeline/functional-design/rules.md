# Functional Design — Business Rules (u4-otel-pipeline)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U4 OTelPipeline)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US3.1–US3.6)
- [stories] User Stories — stories.md (AC3.1.1–AC3.6.3)
- [requirements] Requirements Analysis — requirements.md (FR4, NFR6.4, NFR5.2, NFR5.3)
- [components] Domain Design — components.md (OTelPipeline)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Source of truth

```yaml
rules:
  - id: BR1.1
    statement: Reconcile OTelCollector into DaemonSet/Deployment/sidecar collectors that accept OTLP over gRPC and HTTP using stable OTel conventions.
    category: calculation
    applies_to: [OTelCollector, CollectorStatus, OTelPipelineStatus]
    trigger: "valid OTelCollector created/updated"
    logic: "IF OTelCollector spec valid (mode daemonset/deployment/sidecar; receivers non-empty including otlp gRPC/HTTP; exporters non-empty; processors/sampling/streaming/batch valid) THEN render/apply collector workload(s) with OTLP receivers bindings and exporters/processors; update status.phase/observedGeneration/readyCollectors/collectorEndpoints/conditions; expose Contract 10 status read-only."
    violation: "Collector not deployed, OTLP gRPC/HTTP unavailable, or status endpoints/ready counts missing; tests/kind OTLP clients fail."
    source: "AC3.1.1, FR4.1, NFR6.4"

  - id: BR1.2
    statement: Configured head or tail trace sampling is applied and traces remain correlated with metrics and logs by trace/resource identity.
    category: calculation
    applies_to: [OTelCollector, SamplingPolicy, TelemetryRecord]
    trigger: "traces arrive with traceSampling configured"
    logic: "IF traceSampling.strategy/percentage configured THEN apply head or tail sampling processor accordingly, preserve traceId/spanId and resource identity attributes (clusterId, namespace, tenantId, workload, pod) on sampled spans and correlate logs/metrics via exemplars/resource attributes; expose sampled/dropped metrics."
    violation: "Sampling percentage/strategy not honored or trace/metric/log correlation keys missing; sampling tests fail."
    source: "AC3.1.2, FR4.7"

  - id: BR1.3
    statement: Invalid collector configuration produces a terminal condition naming the error and leaves the previous healthy pipeline running.
    category: validation
    applies_to: [OTelCollector]
    trigger: "invalid OTelCollector/collector config applied"
    logic: "IF rendered collector config or spec validation fails (unknown receiver/exporter/processor, malformed config, invalid limits/sampling percentage) THEN set terminal condition/Event naming the error without secret content, phase=Failed/Degraded, keep previously applied healthy collector config running unchanged and do not retry indefinitely until spec changes."
    violation: "Invalid config replaces healthy pipeline or error unnamed; test fails."
    source: "AC3.1.3, FR4.1"

  - id: BR2.1
    statement: A workload in a tenant namespace with a supported-language instrumentation declaration emits traces and metrics through the pipeline.
    category: calculation
    applies_to: [Instrumentation, InstrumentedWorkload, TelemetryRecord]
    trigger: "Instrumentation declaration matches workload in tenant namespace for Java/Python/Go/Rust"
    logic: "IF Instrumentation selector matches workload and language is supported and image (when specified) is in U15 pinned offline bundle manifest `instrumentation.supportedImages` for that language THEN inject/attach declarative auto-instrumentation hook (init container/sidecar/env/operator instrumentation CR per language) configured with OTLP collector endpoint and tenant/resource attributes; record InstrumentedWorkload Injected; telemetry appears in pipeline and is queryable within tenant scope."
    violation: "Supported workload emits no traces/metrics or workload not matched; kind sample test fails."
    source: "AC3.2.1, FR4.2"

  - id: BR2.2
    statement: A workload without an instrumentation declaration receives no injection and remains unaffected.
    category: constraint
    applies_to: [Instrumentation, InstrumentedWorkload]
    trigger: "workload runs without matching instrumentation declaration"
    logic: "IF no matching Instrumentation declaration THEN inject no init container/sidecar/env instrumentation and do not modify/restart workload; InstrumentedWorkload remains NotInjected."
    violation: "Unannotated workload mutated/instrumented; test fails."
    source: "AC3.2.2, FR4.2"

  - id: BR2.3
    statement: An unsupported language or image declaration does not break the workload and reports a clear condition/event.
    category: validation
    applies_to: [Instrumentation, InstrumentedWorkload]
    trigger: "Instrumentation applied for unsupported language/image"
    logic: "IF Instrumentation language/image unsupported THEN leave workload unchanged/running, set Instrumentation.status=Unsupported with condition/Event naming the unsupported language/image and next action (no secret content), do not inject or alter workload."
    violation: "Workload fails/restarts due to unsupported instrumentation or no clear condition; test fails."
    source: "AC3.2.3, FR4.2"

  - id: BR3.1
    statement: Every ingested telemetry point carries cluster, namespace, tenant, workload, and pod identity attributes.
    category: calculation
    applies_to: [TelemetryRecord, OTelCollector]
    trigger: "telemetry ingested for a workload"
    logic: "IF telemetry arrives THEN enrich resource attributes with clusterId, namespace, tenantId (via U2 Contract 22/26 mapping when tenancy.enrichTenantId=true; when false require valid incoming tenantId matching namespace mapping or quarantine), workload, pod (always present as attribute keys; node-scoped/host telemetry uses explicit `unknown` or `node/<name>` sentinel); preserve existing trace/resource attributes and expose enrichment status/metrics; all signals (metrics/logs/traces/profiles, including Contract 20 eBPF profile records) carry identity."
    violation: "Point lacking required identity attributes or enrichment overriding/corrupting resource attrs; attribution tests fail."
    source: "AC3.3.1, FR4.3"

  - id: BR3.2
    statement: Tenant A never sees tenant B's telemetry points; tenant scoping is enforced and verified by isolation tests.
    category: authorization
    applies_to: [TelemetryRecord, OTelCollector]
    trigger: "two tenants query/ingest telemetry"
    logic: "IF tenant A queries telemetry THEN results contain only points with tenantId=tenantA; points lacking/ambiguous tenant scope are excluded/denied; enforcement at pipeline enrichment/export and U7 query scope; CI tenant-isolation security suite exercises all query paths and fails on any cross-tenant leak."
    violation: "Cross-tenant point visible or unscoped query returns global data; isolation test blocks merge."
    source: "AC3.3.2, FR4.3, FR5.5"

  - id: BR3.3
    statement: Missing tenant identity is attributed per documented rules and never exposed cross-tenant.
    category: policy
    applies_to: [TelemetryRecord, OTelCollector]
    trigger: "incoming telemetry lacks tenant identity"
    logic: "IF telemetry lacks tenantId THEN when tenancy.enrichTenantId=true resolve tenant from trusted namespace→tenant mapping (U2 Contract 22/26), pod/workload owner namespace, or documented default quarantine tenant; when tenancy.enrichTenantId=false do not synthesize tenantId: if incoming tenantId missing or conflicts with namespace mapping quarantine the point; never expose unattributed telemetry cross-tenant; record attribution method/reason metric; unresolved/ambiguous goes to quarantine/internal scope with no tenant read access."
    violation: "Unattributed telemetry shown to all tenants or dropped silently without metric; documented attribution tests fail."
    source: "AC3.3.3, FR4.3"

  - id: BR4.1
    statement: Streaming ingestion uses a pluggable adapter interface with at least Kafka and an offline/on-prem default profile selectable per installation.
    category: calculation
    applies_to: [StreamingConfig, StreamingAdapter]
    trigger: "streaming.backend configured per installation"
    logic: "IF streaming.backend=none (default) THEN use offline/on-prem default profile with in-cluster/in-memory durable buffer and no external cloud dependency; IF kafka THEN instantiate Kafka adapter against configured endpoint; adapter selected per installation and registered via pluggable interface."
    violation: "No adapter interface/offline default or Kafka backend unselectable; adapter tests fail."
    source: "AC3.4.1, FR4.4"

  - id: BR4.2
    statement: A Kinesis-compatible adapter exists for compatible endpoints and performs no required cloud call in the default profile.
    category: calculation
    applies_to: [StreamingConfig, StreamingAdapter]
    trigger: "streaming.backend=kinesis with compatible endpoint"
    logic: "IF streaming.backend=kinesis AND compatible endpoint configured THEN instantiate Kinesis-compatible adapter using configured endpoint/credentials from Secret; never require AWS/cloud call; when backend=none/default no cloud client/credential needed."
    violation: "Kinesis profile requires AWS cloud or default profile makes external cloud call; tests fail."
    source: "AC3.4.2, FR4.4"

  - id: BR4.3
    statement: Switching streaming adapters does not change application-facing telemetry APIs.
    category: constraint
    applies_to: [OTelCollector, StreamingConfig, StreamingAdapter]
    trigger: "streaming.backend switched between none/kafka/kinesis"
    logic: "IF adapter configuration changes THEN OTLP receiver endpoints/paths/ports on collectors remain unchanged and application workloads keep sending to same OTLP APIs; only internal exporter/adapter pipeline changes without requiring workload changes."
    violation: "OTLP endpoint or application API changes on adapter switch; test comparing endpoints/API contract fails."
    source: "AC3.4.3, FR4.4"

  - id: BR4.4
    statement: Adapter failures surface as metrics and conditions and do not drop buffered data or break the collector pipeline.
    category: reliability
    applies_to: [StreamingAdapter, OTelCollector]
    trigger: "streaming adapter unavailable/error"
    logic: "IF adapter send fails/unavailable THEN buffer data within bounded durable buffer (retry with backoff, DLQ after exhaustion), surface adapter failure metric and condition/Event, keep collector accepting/processing other data without pipeline crash; no silent loss of buffered data."
    violation: "Adapter outage drops buffered data or collector pipeline stops; failure-injection test fails."
    source: "AC3.4.4, FR4.4"

  - id: BR5.1
    statement: A pluggable batch analytics/storage backend interface exists with a default OSS profile usable in an air-gapped environment.
    category: calculation
    applies_to: [BatchBackendRef, BatchConfig]
    trigger: "batch analytics configured or default OSS profile used"
    logic: "IF batch backend selected THEN use pluggable BatchBackend interface; default profile oss-default uses in-cluster OSS components (Mimir/Prometheus, ClickHouse, S3-compatible MinIO per deployment) with all images/config from air-gap bundle and no cloud-managed service required."
    violation: "Default profile requires cloud service or no backend interface; air-gap test fails."
    source: "AC3.5.1, FR4.5, NFR5.3"

  - id: BR5.2
    statement: Batch jobs read telemetry from the default profile and write derived results with documented backpressure and retry behavior.
    category: calculation
    applies_to: [BatchJob, BatchBackendRef]
    trigger: "batch job scheduled/triggered"
    logic: "IF BatchJob CRD (C3-A4) scheduled/triggered THEN read query from configured backend through interface, apply documented backpressure limits (max concurrent queries/rate limit), retry transient failures with bounded backoff and DLQ on exhaustion, write derived results to output backend/ref, update job status/metrics; duplicate execution idempotent via jobId/runId; U4 also publishes derived TelemetrySummary to U10 on Contract 19 and computes/publishes CostMetrics (cpuHours/memGbHours from container CPU/memory usage metrics integrated over period) to U12 on Contract 21; U4 ingests Contract 20 EbpfProfileRecord fields language/profileData and attributes/stores them with profile signal."
    violation: "Job exceeds backpressure bounds, retries indefinitely, or loses derived output; batch test fails."
    source: "AC3.5.2, FR4.5"

  - id: BR5.3
    statement: Batch backends can be swapped through configuration without changing shared APIs or application-facing interfaces.
    category: constraint
    applies_to: [BatchConfig, BatchBackendRef, BatchJob]
    trigger: "batch backend profile/endpoints changed"
    logic: "IF backend configuration switches profile (oss-default/clickhouse/s3-compatible/mimir) THEN existing Job/API/data contracts unchanged, no application-facing telemetry APIs change, no CRD/Contract breaking change; only backend adapter instantiation/config changes."
    violation: "Switching backend requires changing shared API/application-facing interfaces; swap test fails."
    source: "AC3.5.3, FR4.5, NFR5.3"

  - id: BR6.1
    statement: When a tenant exceeds its cardinality limit, excess series are handled per declared policy with metrics and other tenants are unaffected.
    category: constraint
    applies_to: [CardinalityPolicy, OTelCollector]
    trigger: "tenant exceeds maxSeriesPerTenant/maxLabelCardinality"
    logic: "IF tenant series/label count exceeds cardinalityLimits THEN apply overflowAction (sample/drop/aggregate) only to exceeding tenant, increment dropped/high-cardinality metric with tenant scope, set condition/Event; other tenants continue within limits with unaffected ingest/query performance."
    violation: "Over-limit data accepted unbounded or other tenant impacted; noisy-neighbour test fails."
    source: "AC3.6.1, FR4.6, NFR5.2"

  - id: BR6.2
    statement: Relabeling, downsampling, and retention-tier configuration applies so data is stored and aged out per tiers and remains queryable in the active tier.
    category: calculation
    applies_to: [RelabelRule, DownsamplingRule, RetentionTier, OTelCollector]
    trigger: "relabelingRules/downsampling/retentionTiers applied"
    logic: "IF rules/tiers configured THEN validate rules and apply relabeling before storage, downsample data as age passes afterSeconds thresholds per aggregation, retain per retentionTier days and age out expired tiers/backends while keeping active/hot tier queryable; invalid rule rejected terminal preserving prior config; rules honor tenant scope/retention."
    violation: "Rules not applied, active tier unqueryable, or aged data not expired; tier/relabel test fails."
    source: "AC3.6.2, FR4.6"

  - id: BR6.3
    statement: At baseline high-cardinality load, query and ingest targets remain within NFR1 limits and limits are enforced for each tenant.
    category: calculation
    applies_to: [CardinalityPolicy, OTelCollector, TelemetryRecord]
    trigger: "baseline high-cardinality load test"
    logic: "IF baseline-scale high-cardinality telemetry load runs (500 nodes/15k pods/50k samples/s class baseline) THEN ingest/query latency/throughput remain within NFR1 limits, per-tenant series/label limits enforced independently, metrics report dropped/sampled series and latency/throughput; CI performance test asserts pass thresholds and no tenant starvation."
    violation: "Latency/throughput regression beyond limits or limits not per-tenant; performance test fails."
    source: "AC3.6.3, FR4.6, NFR1, NFR5.2"

  - id: BR7.1
    statement: CNI/CSI adapter signals ingested via Contract 23 are attributed to cluster and namespace and appear as metrics/logs/traces in the pipeline.
    category: calculation
    applies_to: [OTelCollector, TelemetryRecord, StreamingAdapter]
    trigger: "CNI/CSI adapter (Cilium/Tetragon, Calico, Rook/Ceph) enabled and U13 publishes cni.csi.metrics on Contract 23"
    logic: "IF U13 publishes CNI/CSI adapter signal on Contract 23 channel THEN U4 validates/ingests message, enriches with clusterId/namespace/tenantId/workload/pod per BR3.1, and exports as metrics/logs/traces into pipeline storage; signals are queryable with cluster+namespace attribution."
    violation: "Adapter signal not ingested, missing cluster/namespace attribution, or invalid message silently drops pipeline; ingestion test fails."
    source: "AC2.5.1, FR3.6, Contract 23"

  - id: BR7.2
    statement: When multiple CNI/CSI adapters are enabled and one is unavailable, the others and core monitoring continue while the failed adapter reports status.
    category: reliability
    applies_to: [StreamingAdapter, OTelCollector, TelemetryRecord]
    trigger: "one CNI/CSI adapter unavailable/failing"
    logic: "IF one adapter feed/channel is unavailable or malformed THEN isolate that adapter source (per-source validation/buffer/failure metric+condition), continue ingesting other adapters and core telemetry without failure, and report failed adapter name/status (AdapterStatus kind=cni-csi/streaming status=Failed) in conditions, metrics, DLQ and Contract 10 amendment C10-A1 adapters field; no cross-adapter corruption."
    violation: "One adapter failure stalls entire pipeline or suppresses other adapters/core monitoring; failure-injection test fails."
    source: "AC2.5.2, FR3.6, Contract 23"

  - id: BR7.3
    statement: A vendor CNI/CSI without an adapter is reported as unsupported/unknown without erroring the stack.
    category: policy
    applies_to: [OTelCollector, TelemetryRecord, AdapterStatus]
    trigger: "U4 own read-only cluster discovery detects CNI/CSI vendor signature (DaemonSet/Pod/StorageClass/CRD labels/names for Cilium/Tetragon, Calico, Rook/Ceph, Portworx or other) with no matching adapter/Contract 23 feed"
    logic: "IF detected CNI/CSI vendor has no adapter/Contract 23 feed THEN record AdapterStatus kind=cni-csi supported=false status=Unsupported/Unknown with detection source and expose in conditions/metrics and Contract 10 C10-A1 adapters field; continue all supported ingestion/pipeline health unaffected; never error or fail the stack."
    violation: "Unsupported vendor triggers pipeline/stack failure or disappears silently without status; test fails."
    source: "AC2.5.3, FR3.6, Contract 23"
```

## Rules summary

| Rule | Category | Statement | Source |
|---|---|---|---|
| BR1.1 | calculation | Reconcile collectors accepting OTLP gRPC/HTTP per stable conventions | AC3.1.1 |
| BR1.2 | calculation | Head/tail sampling applied with trace/resource correlation | AC3.1.2 |
| BR1.3 | validation | Invalid collector config terminal error, previous pipeline continues | AC3.1.3 |
| BR2.1 | calculation | Supported-language instrumentation declaration emits traces/metrics | AC3.2.1 |
| BR2.2 | constraint | Unannotated workload unaffected/no injection | AC3.2.2 |
| BR2.3 | validation | Unsupported language/image workload preserved, clear condition/event | AC3.2.3 |
| BR3.1 | calculation | Telemetry carries cluster/namespace/tenant/workload/pod identity | AC3.3.1 |
| BR3.2 | authorization | Tenant A never sees tenant B telemetry; isolation tests | AC3.3.2 |
| BR3.3 | policy | Missing tenant attributed per documented rules, never cross-tenant | AC3.3.3 |
| BR4.1 | calculation | Pluggable streaming adapter Kafka + offline default selectable | AC3.4.1 |
| BR4.2 | calculation | Kinesis-compatible adapter no required cloud call in default profile | AC3.4.2 |
| BR4.3 | constraint | Adapter switch doesn't change application-facing telemetry APIs | AC3.4.3 |
| BR4.4 | reliability | Adapter failures metric/condition, buffered data preserved, pipeline keeps running | AC3.4.4 |
| BR5.1 | calculation | Pluggable batch backend interface default OSS profile air-gap usable | AC3.5.1 |
| BR5.2 | calculation | Batch jobs read/write with documented backpressure/retry | AC3.5.2 |
| BR5.3 | constraint | Batch backends swappable via config without API changes | AC3.5.3 |
| BR6.1 | constraint | Tenant exceeding cardinality limit sampled/dropped with metrics, others unaffected | AC3.6.1 |
| BR6.2 | calculation | Relabel/downsample/retention tiers applied; active tier queryable | AC3.6.2 |
| BR6.3 | calculation | Baseline high-cardinality load within NFR1, per-tenant limits enforced | AC3.6.3 |
| BR7.1 | calculation | CNI/CSI adapter signals ingested via Contract 23 with cluster/namespace attribution | AC2.5.1 |
| BR7.2 | reliability | One adapter unavailable does not stop other adapters/core; failed adapter status reported | AC2.5.2 |
| BR7.3 | policy | Unsupported vendor CNI/CSI reported unsupported/unknown without stack error | AC2.5.3 |
