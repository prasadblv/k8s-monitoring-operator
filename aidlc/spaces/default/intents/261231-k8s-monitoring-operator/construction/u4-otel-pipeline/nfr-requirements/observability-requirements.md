# NFR Requirements — Observability (u4-otel-pipeline)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u4-otel-pipeline workflows WF-1..WF-7a, WF-6a, WF-7, state machines SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12, FR4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Requirements
| ID | Requirement | Target / metric / alert | Verification | Source |
|---|---|---|---|---|
| NFR4.1 | Pipeline self-observability | Metrics: otel_collector_ready{mode,component}, otel_pipeline_reconcile_total{controller,result}, otel_pipeline_reconcile_duration_seconds, otel_ingest_events_per_second{signal}, otel_ingest_bytes_per_second{signal}, otel_spans_sampled_total/otel_spans_dropped_total, otel_cardinality_series_dropped_total{tenantBucket? bounded}, otel_streaming_adapter_healthy{adapterType}, otel_adapter_failures_total, otel_batch_jobs_total{state}, otel_dlq_messages_total{source}, otel_status_api_requests_total{code}, otel_status_api_request_duration_seconds, otel_instrumentation_total{supported,language}, otel_cni_adapter_status; bounded labels only (no raw tenant/stack high-cardinality labels in Prometheus; use aggregate labels/conditions/logs for per-tenant detail); structured JSON logs one line/reconcile with redaction; OTel traces for reconcile/batch/proxy; Events PascalCase reasons incl CollectorReady, CollectorDegraded, CollectorInvalid, InstrumentationApplied, InstrumentationUnsupported, AdapterFailed, StreamBufferDegraded, BatchJobFailed, BatchJobSucceeded, AdapterUnsupported (no secrets). | Metric/event/log tests; bounded label checks | NFR4.1 |
| NFR4.2 | Alerts/SLIs/SLOs | SLIs: collector readiness ratio, ingest event/byte throughput vs target, ingest-to-queryable window <=60s, dropped spans/series policy compliance, adapter health, batch job success rate, DLQ rate, Contract 10 status API availability >=99.9% / error ratio <=0.1% / P95 <=200ms / P99 <=500ms, validation failure rate; alerts with explicit thresholds/windows: collector not ready >0 for 5m; ingest error/drop >5%/10m or droppedSpans > threshold sustained; adapter unhealthy >0 for 5m; broker unavailable >0 for 2m; DLQ growth >10 msgs/5m; batch job failure rate >10%/15m; status API error ratio >0.1%/5m or >=3 5xx/401/403 in 5m; status API P95 >200ms/P99 >500ms 5m; cardinality drops sustained >5m; malformed message rate >1%/5m; instrumentation unsupported >0/10m (warn) | PrometheusRule tests/evaluation; SLI fixture | NFR4.2, NFR2.1 |
| NFR4.3 | Audit queryability | Configuration changes/adapter failures batch results events/conditions queryable via Kubernetes API and U1/U14 immutable audit store references; no secret content | Event/audit query tests | NFR4.3 |
| NFR2.5 | Health/error metrics | U4 controller health/error metric and collector readiness exposed and readiness-aware | Metric/readiness tests | NFR2.5 |

## Logs/Tracing/Dashboards
- JSON logr fields component=otel, controller, collector, namespace, mode, signal, adapter, backend, outcome, errorKind, durationMs; no secrets/tokens/tenant raw payload.
- OTel spans for collector reconcile, instrumentation match/apply, batch job, adapter send, status API request; OTLP export if configured.
- Dashboards: collectors ready by mode, ingest throughput/errors, sampling/drop/cardinality, adapter health/failures, broker/DLQ, batch jobs, Contract 10 status API latency/errors, instrumentation applied/unsupported, CNI/CSI adapter statuses.
