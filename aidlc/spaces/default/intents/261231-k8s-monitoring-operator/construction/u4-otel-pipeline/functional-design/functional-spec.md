# Functional Design — Functional Specification (u4-otel-pipeline)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U4 OTelPipeline)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US3.1–US3.6)
- [stories] User Stories — stories.md (US3.1–US3.6, AC3.1.1–AC3.6.3)
- [requirements] Requirements Analysis — requirements.md (FR4, NFR6.4, NFR5.2, NFR5.3, NFR1)
- [components] Domain Design — components.md (OTelPipeline)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Stories implemented by this Unit
- **US3.1** Manage OTel Collector, OTLP ingestion, sampling, trace correlation (AC3.1.1–AC3.1.3)
- **US3.2** Auto-instrument Java, Python, Go, Rust workloads (AC3.2.1–AC3.2.3)
- **US3.3** Query tenant-attributed telemetry (AC3.3.1–AC3.3.3)
- **US3.4** Stream telemetry through pluggable adapters (AC3.4.1–AC3.4.4)
- **US3.5** Run batch analytics on pluggable OSS data backends (AC3.5.1–AC3.5.3)
- **US3.6** Control high-cardinality time series (AC3.6.1–AC3.6.3)
- **US2.5** (U4 ingestion boundary with U13, story map row US2.5 U4) Ingest CNI/CSI adapter signals via Contract 23 with cluster/namespace attribution, isolate adapter failures, report unsupported vendors without erroring stack (AC2.5.1–AC2.5.3)

## Derived entity-relationship diagram

```mermaid
erDiagram
    OTelCollector ||--|| SamplingPolicy : samples
    OTelCollector ||--|| CardinalityPolicy : limits
    OTelCollector ||--|| StreamingConfig : streams_via
    OTelCollector ||--|| BatchConfig : batches
    OTelCollector ||--o{ RelabelRule : relabels
    OTelCollector ||--o{ DownsamplingRule : downsamples
    OTelCollector ||--o{ RetentionTier : retains
    StreamingConfig ||--|| StreamingAdapter : adapts
    BatchConfig ||--|| BatchBackendRef : backend
    BatchBackendRef ||--o{ BatchJob : runs
    Instrumentation ||--o{ InstrumentedWorkload : instruments
    OTelCollector ||--o{ TelemetryRecord : ingests
    OTelCollector ||--|| OTelPipelineStatus : reports
    OTelPipelineStatus ||--o{ CollectorStatus : collectors
```

## Derived rules summary

| Rule group | Focus | Source ACs |
|---|---|---|
| BR1.1–BR1.3 | Collector OTLP deployment, sampling/correlation, invalid config preservation | AC3.1.1–AC3.1.3 |
| BR2.1–BR2.3 | Auto-instrumentation supported/absent/unsupported workloads | AC3.2.1–AC3.2.3 |
| BR3.1–BR3.3 | Telemetry identity attributes, tenant isolation, missing-tenant attribution | AC3.3.1–AC3.3.3 |
| BR4.1–BR4.4 | Streaming adapters Kafka/offline/Kinesis compatibility, API stability, failure buffering | AC3.4.1–AC3.4.4 |
| BR5.1–BR5.3 | Pluggable batch backend default OSS profile, backpressure/retry, backend swap | AC3.5.1–AC3.5.3 |
| BR6.1–BR6.3 | Per-tenant cardinality limits, relabel/downsample/retention tiers, baseline load targets | AC3.6.1–AC3.6.3 |
| BR7.1–BR7.3 | CNI/CSI adapter signal ingestion/attribution, adapter failure isolation, unsupported vendor status | AC2.5.1–AC2.5.3 |

## Workflows

### WF-1 — Collector pipeline deployment and validation (US3.1)
1. User creates ways `OTelCollector` (Contract 3) with `mode` (daemonset/deployment/sidecar), `receivers` (must include OTLP gRPC + HTTP), `exporters` (U3 managed backend endpoints or configured OTLP), optional `processors`, `nodePlacement`, `resourceLimits`, `traceSampling`, `cardinalityLimits`, `streaming`, `batch`, `tenancy`.
2. Validator rejects malformed/unknown components or invalid ranges with a terminal condition naming the error; controller keeps the previously rendered healthy collector config/pipeline running unchanged, sets phase Failed/Degraded and does not retry terminal errors until spec/generation changes (BR1.3).
3. Valid spec renders/apply collector workload(s) in the configured mode with OTLP gRPC/HTTP receiver endpoints, exporter/processor pipeline, resource limits and scheduling; updates `status.phase`, `observedGeneration`, `readyCollectors`, `collectorEndpoints`, `conditions`; emits events and metrics (BR1.1).
4. Contract 10 status API serves `/api/v1/otel/status` read-only with `pipelineStatus`, `collectors` (name/mode/ready), `ingestionMetrics` (eventsPerSecond/bytesPerSecond/droppedSpans), optional `adapters` (C10-A1) and conditions; authentication/authorization fail closed (secret-free).
5. Edge cases: partial collector subset ready → Degraded with readyCollectors count; collector crash/restart re-reconciles; invalid update never deletes old DaemonSet/Deployment config; sidecar mode applies to workloads selected by `spec.workloadSelector` (C3-A2) or matching Instrumentation declarations (C3-A1) in the collector namespace; workloads not selected receive no sidecar.

### WF-2 — Trace sampling and correlation (US3.1)
1. When `traceSampling.strategy` is head or tail with percentage 0–100, render appropriate collector sampling processor (head probability/tail policies) and preserve traceId/spanId/resource attributes through exporters (BR1.2).
2. Metrics and logs carry matching resource attributes (+ trace exemplars where supported) so U7/UI can correlate traces↔metrics↔logs by trace/resource identity; drop/sample counters exported.
3. Edge cases: always_on/always_off honored; percentage 0/100 boundaries; missing traceId logs still correlated by resource attributes; sampling config change applies with healthy pipeline preservation.

### WF-3 — Auto-instrumentation declarations (US3.2)
1. A namespace user creates `Instrumentation` (new CRD required via Contract 3 amendment **C3-A1**, owner U1 CRD framework, consumer U4) with selector, supported language (java/python/go/rust), optional image/collectorEndpoint.
2. Controller matches selected workloads in tenant namespace; for supported languages injects declarative auto-instrumentation hook (per-language init container/sidecar/env/OTel operator Instrumentation equivalent) pointing at OTLP collector endpoint and resource attributes; records InstrumentedWorkload Injected and emits condition; telemetry flows without manual code changes (BR2.1).
3. Workloads with no matching declaration receive no injection/mutation and remain unaffected (BR2.2).
4. Unsupported language or unsupported image declaration leaves workload unchanged/running, marks Instrumentation status Unsupported with clear condition/Event naming language/image and next action (BR2.3); no secret content. Supported instrumentation images are the pinned per-language images listed by U15 in the offline bundle manifest `instrumentation.supportedImages` (ConfigMap/values) for java/python/go/rust; an image not matching that list is Unsupported.
5. Edge cases: multiple Instrumentations matching same workload conflict → reject/terminal newest with clear condition, keep previous; workload deleted → remove instrumentation hooks/record; instrumented workload owned by another controller not mutated.

### WF-4 — Tenant attribution and isolation (US3.3)
1. Every ingested metric/log/trace/profile record (including Contract 20 eBPF profile records carrying `language`/`profileData`) is enriched with `clusterId`, `namespace`, `tenantId`, `workload`, `pod` (plus traceId/spanId for traces) using U2 Contract 22/26 namespace/tenant mapping and workload/pod owner metadata; existing resource attributes preserved (BR3.1). `workload` and `pod` keys are always present; node-scoped/host telemetry (e.g., CNI/CSI node metrics) uses explicit `unknown` or `node/<name>` sentinel. When `spec.tenancy.enrichTenantId=false`, U4 does not synthesize tenantId: incoming telemetry must carry a valid tenantId matching the namespace mapping or is quarantined (BR3.1, BR3.3).
2. Missing tenant identity: when enrichTenantId=true resolve from trusted namespace→tenant mapping; if namespace unmapped/ambiguous, assign a documented quarantine/internal tenant scope not readable by any tenant, record attribution method metric; when enrichTenantId=false missing/mismatched incoming tenantId goes to quarantine; never expose unattributed points cross-tenant (BR3.3).
3. Tenant isolation enforcement: tenant A queries never return tenant B points; pipeline enrichment/export boundary plus U7 query scope enforce `tenantId` filter; unscoped queries rejected; CI tenant-isolation security suite covers metrics/logs/traces/profiles query paths with two tenants and fails on any leak (BR3.2).
4. Edge cases: spoofed incoming tenantId label conflicting with namespace mapping → namespace mapping wins and conflict metric/condition; missing namespace/pod metadata still attributed per documented rule or quarantined; stale mapping refresh within bounded resync.

### WF-5 — Streaming ingestion adapters (US3.4)
1. Installation/collector config selects `streaming.backend`: `none` (default offline/on-prem profile with in-cluster bounded durable buffer, no external cloud dependency), `kafka` (pluggable Kafka adapter with endpoint), or `kinesis` (Kinesis-compatible adapter with compatible endpoint and optional `credentialSecretRef` from C3-A2; no required cloud call in default profile) (BR4.1, BR4.2).
   **Default-profile transport for inter-unit async contracts:** the offline default profile includes an in-cluster Kafka-compatible broker (`monitoring-kafka` in `monitoring-system`, Advertised as `kafka.svc.cluster.local:9092`, single-node KRaft with persistent PVC, image pinned by digest from the U15 offline bundle) so Contracts 19 (`telemetry.summaries`), 20 (`ebpf.profiles`), 21 (`cost.metrics`) and 23 (`cni.csi.metrics`) retain their declared `kafka://kafka.svc.cluster.local:9092` transport without any external cloud/network call. `streaming.backend=none` means collectors do not enable an external post-collector streaming sink adapter; the in-cluster broker is deployed/configured by the offline default profile/U15+U4 and is not an external endpoint. `streaming.backend=kafka` may point at this broker or an operator-provided Kafka endpoint; `kinesis` uses compatible endpoint.
2. Adapter registry/interface allows per-installation selection and swapping; OTLP receiver endpoints/API stay identical across adapter switches so applications are unaffected (BR4.3).
3. Adapter send failure/unavailability buffers data durably within bounded buffer, retries with backoff/DLQ, surfaces metric/condition/Event, and keeps collector pipeline healthy without dropping buffered data (BR4.4).
4. Edge cases: adapter endpoint unreachable at startup → Degraded with condition, buffer grows until bound then applies backpressure (no unbounded memory), collector continues accepting within limits; adapter recovery flushes buffer idempotently; switching backend drains/flushes prior buffer before switch documented.

### WF-6 — Batch analytics backends (US3.5)
1. Batch pipeline uses `batch` contract fields plus Contract 3 amendment **C3-A3** (`spec.batch.backendProfile` single path adding BatchBackendRef and credentialSecretRef) selecting pluggable `BatchBackend`: default `oss-default` profile (OSS components such as Mimir/Prometheus, ClickHouse, S3-compatible MinIO) usable fully air-gapped; no cloud-managed service requirement (BR5.1).
2. Batch jobs are declared as namespaced **`BatchJob` CRD** (`monitoring.platform.io/v1alpha1`, Contract 3 amendment **C3-A4**, owner U1 CRD framework, consumer U4) with spec `backend`/`query`/`schedule`/`backpressurePolicy`, and run via backend interface reading telemetry, running query, writing derived results to output backend/ref; documented backpressure limits (max concurrent queries, rate limit) and retry with bounded backoff + DLQ on exhaustion; status transitions Pending→Running→Succeeded/Failed/Retrying via SM-4 (BR5.2).
3. Backend swap changes only configuration/adapter selection; shared APIs/application-facing telemetry interfaces unchanged; existing jobs continue or are migrated without CRD/API breaking change (BR5.3).
4. Edge cases: backend endpoint unavailable → Degraded/Retrying with metric, no tight loop; invalid query rejected terminal; duplicate job run idempotent via jobId/runId; derived output write failure retried/DLQ.

### WF-6a — Outbound telemetry summaries/cost metrics and inbound eBPF profiles (Contracts 19, 20, 21)
1. After each batch/aggregation window, U4 publishes bounded `TelemetrySummary` records to U10 on Contract 19 channel `telemetry.summaries` via the in-cluster Kafka broker (or configured streaming adapter); summary contains tenantId/clusterId/namespace/window/summary counts/top series, no raw secrets/PII; retries with DLQ/idempotent summaryId (BR5.2, BR3.1).
2. U4's usage aggregator integrates OTel container/node CPU and memory metrics over a period to compute `cpuHours`/`memGbHours` (and optional storage GB-hours) and publishes `CostMetrics` to U12 on Contract 21 channel `cost.metrics` scoped by tenant/cluster/namespace/workload; contract price/cost model computation belongs to U12; zero/unknown usage flagged explicitly; failures retried/DLQ (BR3.1, BR5.2).
3. U4 consumes Contract 20 `ebpf.profiles` channel records (`profileData`, `language`, service/pod/namespace/cluster/tenant); validates payload, enriches per BR3.1, stores/exports profiles as `profiles` signal in pipeline; malformed messages quarantined/DLQ without failing collector pipeline (BR3.1, BR7.1).
4. Edge cases: broker unavailable → buffered/retry with condition/metric; unknown message version → DLQ and metric; cost metric missing usage → explicit zero/unknown row; eBPF profile with unsupported language still stored/attributed or quarantined per attribution rule.

### SM-4 — BatchJob lifecycle
| Current | Event / guard | Next | Action |
|---|---|---|---|
| (none) | BatchJob CRD created valid | Pending | validate query/backend/backpressure; enqueue |
| Pending | worker slot under backpressure limit | Running | execute query through BatchBackend; write output |
| Running | query succeeds & output written | Succeeded | set outputRef/completion metric/Event |
| Running | transient backend/query failure | Retrying | retry with bounded backoff; attempt count metric |
| Retrying | retry succeeds | Succeeded | write output; clear retry condition |
| Retrying | retries/DLQ exhausted | Failed | terminal condition/Event; DLQ if configured |
| Pending/Running/Any | invalid query/config terminal | Failed | terminal condition naming error; no retry until spec changes |
| Any | schedule next run | Pending | new runId idempotent per schedule; prior output retained |

### WF-7a — CNI/CSI adapter ingestion boundary (US2.5 with U13, Contract 23)
1. U13 adapters (Cilium/Tetragon, Calico, Rook/Ceph) publish `cni.csi.metrics` messages on Contract 23 channel; U4 validates message schema, ingests and enriches with clusterId/namespace/tenantId/workload/pod per BR3.1, exports metrics/logs/traces into pipeline storage (BR7.1).
2. If one adapter feed is unavailable or sends malformed messages, U4 isolates that adapter source (per-source validation/buffer/failure metrics/condition/DLQ) while other adapters and core monitoring continue unaffected; failed adapter name/status is reported (BR7.2).
3. If a CNI/CSI vendor (e.g., Portworx) has no adapter/feed, U4 records unsupported/unknown status in pipeline/adapter metadata without erroring the stack; supported ingestion and pipeline health continue (BR7.3).
4. Edge cases: unknown adapter topic ignored with metric; duplicate messages idempotent by message/resource id; unsupported message version quarantined/DLQ without crashing collector.

### WF-7 — High-cardinality controls, relabel/downsample/retention (US3.6)
1. Enforce `cardinalityLimits.maxSeriesPerTenant`/`maxLabelCardinality` per tenant at ingestion pipeline; overflow per `overflowAction` (sample/drop/aggregate), increment metric with tenant scope and condition/Event; other tenants unaffected (BR6.1).
2. Contract 3 amendment **C3-A2** adds `relabelingRules`, `downsampling`, `retentionTiers`, `cardinalityLimits.overflowAction`/`tenantIsolation`, `traceSampling.correlationKeys`, `streaming.adapterId`/`credentialSecretRef`, and `workloadSelector` to `OTelCollector` spec; valid rules applied in order before storage; downsampling per age/resolution/aggregation; retention tiers age out data per tier days while active tier remains queryable; invalid rule rejected terminal preserving prior config (BR6.2). **Retention aging ownership:** U4 owns pipeline relabeling/downsampling and tier routing metadata; storage aging for managed backends (Prometheus/Mimir/Loki/Tempo) is enforced by U3 via storage backend native retention/TTL configuration. Because no existing contract carries U4 `retentionTiers` to U3, this is a recorded open contract item (owner U1/U3): Contract 2 amendment **C2-A3** adding optional `MonitoringStack.spec.retentionTiers`/`spec.storagePolicy` consumed by U3 and populated through the stack/operator configuration; until ratified, U4 enforces pipeline export routing and backend adapter retention parameters directly, and managed backends use U3 default retention honoring U2/U14 tenant retention/deletion scope.
3. Baseline high-cardinality load test (500 nodes/15k pods/50k samples/s class baseline) verifies ingest/query within NFR1 limits and per-tenant limits enforced with no tenant starvation (BR6.3).
4. Edge cases: label cardinality explosion via relabeling prevented by limit check; tier retention change applies forward without deleting active data incorrectly; persistence/object storage failure surfaces condition and stops aging safely.

## State machines

### SM-1 — OTelCollector pipeline lifecycle
| Current | Event / guard | Next | Action |
|---|---|---|---|
| (none) | valid OTelCollector created | Pending | validate spec, render collector workloads/config (BR1.1) |
| Pending | all collectors ready | Ready | set collectorEndpoints/readyCollectors; Ready condition; Contract 10 status updated |
| Pending/Ready | invalid config update | Failed/Degraded (old pipeline kept) | terminal condition/Event naming error; do not replace healthy config; stop retry until spec changes (BR1.3) |
| Ready | collector unhealthy/partial | Degraded | report readyCollectors/condition/Event; reconcile/restart transiently |
| Failed/Degraded | spec corrected/new generation | Pending | clear terminal condition, apply new valid config (BR1.3) |
| Any | delete OTelCollector | Removing | clean owned collector workloads; preserve no unhealthy leftovers |

### SM-2 — Instrumentation lifecycle
| Current | Event / guard | Next | Action |
|---|---|---|---|
| (none) | Instrumentation created matches workload supported language | Pending | render/inject hook (BR2.1) |
| Pending | injection verified/workload healthy | Applied | record InstrumentedWorkload Injected; emit condition |
| Pending | unsupported language/image | Unsupported | workload untouched; condition/Event with reason (BR2.3) |
| Any | no matching workload | Unchanged/NotInjected | no injection; workload unaffected (BR2.2) |
| Applied | workload removed/selector changes | Pending/NotInjected | remove old hook idempotently; observe new targets |

### SM-3 — Streaming/batch adapter reliability
| Current | Event / guard | Next | Action |
|---|---|---|---|
| Ready | adapter send fails/unavailable | Degraded/Buffering | preserve buffered data, retry backoff, metric/condition (BR4.4) |
| Buffering/Degraded | adapter recovers | Ready | flush buffered data idempotently; clear condition |
| Any | backend swap config change | Pending | instantiate new adapter/backend, preserve APIs (BR4.3, BR5.3) |
| Pending | backend unavailable | Degraded/Retrying | bounded backoff/DLQ, no tight loop (BR5.2) |

## Cross-unit boundaries
- **U1 OperatorCore:** owns OTelCollector CRD Contract 3 + admission/CRD framework + OperatorCondition shape/status server patterns; U4 consumes Contract 3 and requires amendments to be ratified by U1 contract owner before Code Generation: **C3-A1** new namespaced `Instrumentation` CRD; **C3-A2** optional `OTelCollector.spec` fields `relabelingRules`, `downsampling`, `retentionTiers`, `cardinalityLimits.overflowAction`, `cardinalityLimits.tenantIsolation`, `traceSampling.correlationKeys`, `streaming.adapterId`, `streaming.credentialSecretRef`, `workloadSelector`; **C3-A3** `spec.batch.backendProfile` (BatchBackendRef incl. `credentialSecretRef`); **C3-A4** new namespaced `BatchJob` CRD. U4 also exposes Contract 10 status API via dedicated TLS listener `otel-pipeline.svc.cluster.local:8443` with Service port mapping documented in NFR/Infra Design; U4 owns Contract 10 and records additive amendment **C10-A1** optional `adapters[]` array (AdapterStatus) for failed/unsupported adapter/vendor reporting.
- **U2 TenancyManager:** supplies tenant/namespace scope via Contracts 22/26 for attribution and tenant isolation; U4 enriches telemetry with tenantId from this mapping, never bypasses U2 scope.
- **U3 MonitoringStackManager:** supplies managed backend endpoints/CA/retention configuration and receives retention tiers/datasink config; U4 renders exporters targeting U3 endpoint TLS certs and sends telemetry to managed backends; U3 rules/Alerting rely on U4 ingestion.
- **U4 to U10 AiRagPipeline (Contract 19):** U4 publishes TelemetrySummary payloads (Workflow WF-6a) asynchronously on `telemetry.summaries` into the in-cluster/default Kafka broker (Contract 19 transport) or configured adapter; no direct AI coupling in collector core.
- **U11 EbpfProfiling (Contract 20), U13 CniCsiAdapters (Contract 23), U12 FinOpsAllocator (Contract 21):** U4 ingests `EbpfProfileRecord` eBPF profiles (Contract 20) and CNI/CSI adapter signals (Contract 23) with attribution/validation/AdapterStatus reporting, and computes/publishes `CostMetrics` (cpuHours/memGbHours) to U12 (Contract 21) via the in-cluster Kafka broker/default adapter; malformed messages quarantine to DLQ; one CNI/CSI adapter failure isolated; detected vendor without adapter reported Unsupported without failing stack.
- **U4 to U7 AggregationAPI (Contract 10):** read-only status/ingestion metrics; U7 queries ingest backends via U3 datasources/tenant scope.
- **U14 ComplianceMapper (Contract 26/27):** tenant retention/deletion scope from U2; U14 erasure/retention execution covers storage backends; U4 honors retention tiers and tenant scope.
- **U15 DistributionPackager:** packages U4 CRDs/RBAC/collector images/charts/offline OCI bundle; all collector/analytics images pinned by digest; no cloud-provider SDK in core (port/adapter boundary).

## Assumptions and open questions
- Contract 3 amendments C3-A1/A2/A3/A4 are required; if not ratified, auto-instrumentation, relabel/downsampling/retention tiers/overflow/tenantIsolation/correlation/adapter fields/workloadSelector, batch backend selector, and BatchJob CRD cannot be represented in CRDs — must be agreed before Code Generation. Open item **C2-A3** (owner U1/U3) for retention-tier handoff to U3 storage; U4 owns pipeline tier routing until then.
- Offline default profile includes the in-cluster Kafka-compatible broker (`monitoring-kafka`/`kafka.svc.cluster.local:9092`, PVC, offline image) so Contracts 19/20/21/23 transport works air-gapped with no external endpoint.
- Supported auto-instrumentation images are the U15 pinned offline bundle manifest list (`instrumentation.supportedImages` per language); unsupported images yield Unsupported status without workload mutation.
- OTelCollector deployment uses OTel Collector/Operator conventions (OpenTelemetry Collector stable config YAML, receivers otlp grpc/http, processors batch/memory_limiter/tail_sampling, exporters otlp/otlphttp/prometheus). Actual collector image versions pinned by U15 offline bundle.
- Streaming Kafka/Kinesis adapters run in-cluster; Kinesis-compatible adapter targets configured compatible endpoint without cloud SDK default; offline default `none` uses durable local buffer (PVC/WAL) and no external endpoint.
- Batch backend default OSS profile components (MinIO/ClickHouse/Mimir) are deployed by U3/U15/Helm profiles or operator config; U4 provides pluggable backend adapter and configurations, not cloud-managed services.
- Contract 10 status service port mapping to dedicated pod listener port follows U2/U3 precedent (U1 8443/8444, U2 8445, U3 8446, U4 8447) documented in NFR/Infrastructure Design; Service `otel-pipeline` stays port 8443.
- Auto-instrumentation supports Java/Python/Go/Rust only via declarative hooks; full eBPF/continuous profiler owned by U11.
