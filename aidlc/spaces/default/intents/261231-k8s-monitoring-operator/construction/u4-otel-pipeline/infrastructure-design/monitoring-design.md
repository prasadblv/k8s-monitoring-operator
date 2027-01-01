# Infrastructure Design — Monitoring Design (u4-otel-pipeline)

## Sources
- [performance-design] NFR Design — performance-design.md (PD-1..PD-5)
- [security-design] NFR Design — security-design.md (SD-1..SD-5)
- [scalability-design] NFR Design — scalability-design.md (SCD-1..SCD-5)
- [reliability-design] NFR Design — reliability-design.md (RD-1..RD-6)
- [observability-design] NFR Design — observability-design.md (OD-1..OD-4)
- [logical-components] NFR Design — logical-components.md
- [components] Domain Design — components.md (OTelPipeline)
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-7a, WF-6a, WF-7)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Metrics & KPIs

| Metric | Source | Threshold | Why it matters |
|---|---|---|---|
| `otel_pipeline_reconcile_duration_seconds` P95 | U4 controllers | >1s warning | Kubernetes-object reconcile SLO |
| `otel_pipeline_reconcile_total{result}` error ratio | U4 controllers | >5%/10m | Controller health |
| `otel_collector_ready{mode,component}` | Collector controller | 0 for >5m Critical | Collector readiness |
| `otel_ingest_events_per_second{signal}` | Collectors/ingest | <80% baseline target 10m Warning | Throughput health |
| `otel_ingest_bytes_per_second{signal}` | Collectors/ingest | tracked/alert threshold 80% capacity | Capacity/broker health |
| `otel_spans_sampled_total{strategy}`, `otel_spans_dropped_total{reason}` | Sampling processor | dropped >5% 10m Warning/Critical unexpected | Sampling/correlation |
| `otel_series_dropped_total{reason}`, `otel_cni_series_ingested_total{adapter}` | Cardinality/relabel/CNI ingress | series dropped >5% 10m; adapter ingestion drop >0 | High-cardinality/CNI health |
| `otel_streaming_adapter_healthy{adapterType}`, `otel_adapter_failures_total{adapterType,source}` | Adapter registry | healthy=0 for >5m Warning; failures >0/5m | Streaming adapter health |
| `otel_dlq_messages_total{source}` | DLQ | >10 msgs 5m Warning | Poison/malformed messages |
| `otel_batch_jobs_total{state}`, `otel_batch_job_duration_seconds{backend}` | Batch controller | failure rate >10%/15m Warning | Batch analytics health |
| `otel_status_api_requests_total{code}`, `otel_status_api_request_duration_seconds` | Contract 10 API | error ratio >0.1%/5m or >=3 5xx/401/403 5m; P95 >200ms/P99 >500ms 5m | Status API SLO |
| `otel_status_api_too_many_pipelines_total` | Contract 10 API | >0 in 5m Warning | >200 pipelines bound |
| `otel_instrumentation_total{language,supported}` | Instrumentation controller | unsupported >0/10m Warning | Instrumentation health |
| `otel_cni_adapter_status{adapter,status}` | CNI/CSI ingress/discovery | any Failed>0 5m Warning; Unsupported>0 informational/Warning 10m | CNI/CSI adapter status visibility supplementing OD-1 metrics for AC2.5.2/AC2.5.3 |
| `otel_buffer_usage_ratio{queue}`, `otel_queue_depth{queue}` | Collectors/broker | >80% for 5m Warning; >95% 2m Critical | Buffering/backpressure |
| `otel_cert_expiry_seconds{kind,component}` | U1 StackCertManager/U4 cert reporter | <7d Warning; expired Critical | Cert expiry bounded labels |

## Alerts

| Alert | Condition | Window | Severity | Routes to |
|---|---|---|---|---|
| CollectorNotReady | `otel_collector_ready{mode,component}=0` | 5m | Critical | Platform + on-call |
| IngestErrorRateHigh | ingest error ratio >5% | 10m | Warning | Platform team |
| IngestThroughputLow | throughput <80% baseline target | 10m | Warning | Platform team |
| QueryableLagHigh | ingest-to-queryable P95 >30s | 5m | Warning | Platform + tenant admin |
| SpansDroppedHigh | dropped spans >5% of total | 10m | Warning | Platform/SRE |
| SeriesDroppedHigh | series dropped >5% | 10m | Warning | Platform + tenant admin |
| StreamingAdapterUnhealthy | `otel_streaming_adapter_healthy=0` | 5m | Warning | Platform team |
| BrokerUnavailable | broker unavailable error metric >0 | 2m | Critical | Platform on-call |
| DLQGrowth | DLQ messages increase >10 msgs | 5m | Warning | Platform team |
| BatchJobFailureRate | batch failure rate >10% | 15m | Warning | Data platform |
| StatusAPIErrorRateHigh | error ratio >0.1% or >=3 5xx/401/403 | 5m | Warning | Platform + consumers |
| StatusAPILatencyHigh | P95 >200ms or P99 >500ms | 5m | Warning | Platform team |
| StatusAPIAvailabilityBurn | availability below 99.9% SLO burn rate | 30d SLO 5m-1h | Critical | Platform/SRE |
| TooManyPipelines | `otel_status_api_too_many_pipelines_total` increase >0 | 5m | Warning | Platform team |
| MalformedMessageRate | malformed messages >1% | 5m | Warning | Platform team |
| InstrumentationUnsupported | unsupported instrumentation count >0 | 10m | Warning | Platform/dev teams |
| CNIAdapterFailed | `otel_cni_adapter_status{status="Failed"}` >0 | 5m | Warning | Platform + Security |
| CNIAdapterUnsupported | `otel_cni_adapter_status{status="Unsupported"}` >0 | 10m | Info/Warning | Platform/tenant admin |
| BufferUsageHigh | buffer usage >80% | 5m | Warning | Platform team |
| CertExpiring/Expired | cert expiry <7d / <=0 | 15m | Warning/Critical | Platform team |

## SLIs / SLOs

| SLI | SLO target | Measurement window |
|---|---|---|
| Collector readiness | >=99% collector-ready ratio | 30-day rolling |
| Ingest-to-queryable latency | P95 <=30s at baseline 50k samples/s | 30-day rolling |
| Baseline ingest throughput | Sustains 500 nodes/15k pods/50k samples/s within latency targets | Baseline perf test per release |
| Data durability | No accepted buffered data silently lost; DLQ rate <0.1% | 30-day rolling |
| Adapter health | >=99% adapter healthy ratio; failures reported | 30-day rolling |
| Batch job success | >=99% successful/completed jobs; failures terminal/DLQ visible | 30-day rolling |
| Contract 10 status API | >=99.9% availability; error ratio <=0.1%; P95 <=200ms/P99 <=500ms | 30-day rolling |
| Tenant isolation | Zero cross-tenant metrics/logs/traces/profiles access; missing identity quarantined 100% | Continuous/CI suite |
| Instrumentation success | 100% supported declarations emitted traces/metrics; unsupported language/image reported 100% without mutation | Per declaration/CI |
| CNI/CSI adapter status | Failed/Unsupported status reported 100%; one adapter failure isolated from others | Per adapter/event |
| Certificate availability | Valid TLS certs >=99.99%; no expiry <7d | Continuous |

## Logs & Tracing
- Structured JSON logs (observability.Redact): component=otel, controller, collector, namespace, mode, signal, adapter, backend, outcome, errorKind, durationMs; one line/reconcile outcome; no secrets/payload values; audit hook refs.
- OpenTelemetry traces for collector reconcile, instrumentation matching, streaming adapter send, batch job execution, contract status API; export via configured OTLP endpoint with loop-prevention rule (U4 own traces exported to a configured separate collector endpoint or sampled/disabled when only one collector; never recursively feed into itself without loop guard).
- Events PascalCase: CollectorReady, CollectorDegraded, CollectorInvalid, InstrumentationApplied, InstrumentationUnsupported, AdapterFailed, AdapterUnsupported, StreamBufferDegraded, BatchJobSucceeded, BatchJobFailed, StatusAPITooManyPipelines, CertUnavailable, BufferSaturated.
- Dashboards panels: collectors ready by mode, ingest events/bytes per signal, sampling/drop/cardinality, adapter health/failures, CNI/CSI adapter status, broker/DLQ/queue, batch jobs/backpressure, status API latency/errors, instrumentation supported/unsupported, buffer/cert expiry.
