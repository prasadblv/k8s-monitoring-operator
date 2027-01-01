# NFR Design — Observability (u4-otel-pipeline)

Requirement trace: NFR4.1, NFR4.2, NFR4.3, NFR2.5.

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
### OD-1 — Metrics (bounded labels only)
- Prometheus collectors: `otel_pipeline_reconcile_total{controller,result}`, `otel_pipeline_reconcile_duration_seconds{controller}`, `otel_collector_ready{mode,component}`, `otel_ingest_events_per_second{signal}`, `otel_ingest_bytes_per_second{signal}`, `otel_spans_sampled_total{strategy}`, `otel_spans_dropped_total{reason}`, `otel_series_dropped_total{reason}` (aggregate; per-tenant detail in logs/conditions not labels), `otel_cni_series_ingested_total{adapter}` (bounded adapter values), `otel_streaming_adapter_healthy{adapterType}`, `otel_adapter_failures_total{adapterType,source}`, `otel_cni_adapter_status{adapter,status}` (bounded adapter names cilium/calico/rook-ceph/other and status values Healthy/Degraded/Failed/Unsupported/Unknown), `otel_dlq_messages_total{source}`, `otel_batch_jobs_total{state}`, `otel_batch_job_duration_seconds{backend}`, `otel_status_api_requests_total{code}`, `otel_status_api_request_duration_seconds`, `otel_status_api_too_many_pipelines_total`, `otel_instrumentation_total{language,supported}`, `otel_cert_expiry_seconds{kind,component}`, `otel_buffer_usage_ratio{queue}`. No stack/tenant IDs as label values; cert expiry `kind` in status|collector|broker, `component` bounded.
### OD-2 — Logs, traces, events
- Structured logr JSON fields: component=otel, controller, collector, namespace, mode, signal, adapter, backend, outcome, errorKind, durationMs; one line per reconcile outcome; redaction; no payload/secret values.
- OTel spans for collector reconcile, instrumentation match/apply, streaming send, batch job run, status API; self-observability spans are exported to a fixed configured OTLP endpoint `OTEL_EXPORTER_OTLP_ENDPOINT` (default disabled unless set); if it points at U4's own collector gateway, exporter requests carry header `x-otel-self-trace: 1` which the collector's batch/export pipeline drops for self-trace spans by resource attribute `service.name=otel-pipeline` (loop-prevention guard) so they are never re-ingested recursively; simplest documented default is self-tracing disabled with spans exported to an external/separate collector endpoint configured by operator.
- Events PascalCase reasons: CollectorReady, CollectorDegraded, CollectorInvalid, InstrumentationApplied, InstrumentationUnsupported, AdapterFailed, AdapterUnsupported, StreamBufferDegraded, BatchJobSucceeded, BatchJobFailed, StatusAPITooManyPipelines, CertUnavailable, BufferSaturated.
### OD-3 — SLIs/SLOs and alerts (explicit thresholds/windows)
- SLIs/SLOs: collector readiness ratio >=99%; ingest-to-queryable <=30s P95; ingest throughput target 50k samples/s baseline; dropped spans/series only per declared policy; adapter healthy ratio >=99%; batch job success rate >=99%; DLQ rate <0.1%; Contract 10 status API availability >=99.9%, error ratio <=0.1%, P95 <=200ms/P99 <=500ms.
- Alerts: CollectorNotReady `otel_collector_ready{mode,component}=0` for >5m Critical; IngestErrorRateHigh >5% errors over 10m Warning; IngestThroughputLow <80% baseline target for 10m Warning; QueryableLagHigh P95 >30s for 5m Warning; SpansDroppedHigh >5% of spans dropped over 10m Warning (sample) / Critical if unexpected; SeriesDroppedHigh >5% over 10m Warning; StreamingAdapterUnhealthy healthy=0 for >5m Warning; CNIAdapterFailed `otel_cni_adapter_status{status="Failed"}` >0 for >5m Warning; CNIAdapterUnsupported `{status="Unsupported"}` >0 for >10m Warning/Info; BrokerUnavailable >0 for >2m Critical; DLQGrowth >10 msgs in 5m Warning; BatchJobFailureRate >10% over 15m Warning; StatusAPIErrorRateHigh error ratio >0.1% over 5m or >=3 5xx/401/403 in 5m Warning; StatusAPILatencyHigh P95 >200ms or P99 >500ms for 5m Warning; StatusAPIAvailabilityBurn below 99.9% 30-day SLO multi-window burn Critical; TooManyPipelines >0 in 5m Warning; MalformedMessageRate >1% over 5m Warning; InstrumentationUnsupported >0 over 10m Warning; CertExpiring <7d Warning/expired Critical; BufferUsageHigh >80% for 5m Warning.
- Contract 10 status API includes `adapters[]` C10-A1 statuses; conditions expose failed/unsupported adapter/vendor.
### OD-4 — Audit/queryability and dashboards
- Config/instrumentation/adapter/batch changes emit Events/conditions + audit hook refs to U1/U14 immutable audit store; U4 stores no audit DB; logs/conditions redact secrets.
- Dashboards: collector readiness by mode, ingest events/bytes per signal, sampling/drop/cardinality, adapter health/failures, broker/DLQ, batch jobs/backpressure, Contract 10 status API latency/errors, instrumentation applied/unsupported, CNI/CSI adapter statuses, buffer/cert status.
## Verification
- Metric registration/label bounded tests; log redaction; event assertions; PrometheusRule unit/evaluation tests; status API benchmark/latency tests; alert rule threshold tests.
