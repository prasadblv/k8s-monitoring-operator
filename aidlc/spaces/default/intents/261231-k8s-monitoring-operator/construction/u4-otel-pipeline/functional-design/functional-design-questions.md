# Functional Design — Questions (u4-otel-pipeline)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U4 OTelPipeline)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US3.1–US3.6)
- [stories] User Stories — stories.md (AC3.1.1–AC3.6.3)
- [requirements] Requirements Analysis — requirements.md (FR4, NFR6.4, NFR5.2, NFR5.3)
- [components] Domain Design — components.md (OTelPipeline)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Confirmed context
- US3.1–US3.6 map to U4 OTelPipeline; U11 owns eBPF Profiling (sends profiles Contract 20), U13 owns CNI/CSI adapters (Contract 23), U12 consumes cost metrics (Contract 21), U10 consumes telemetry summaries (Contract 19), U7 consumes Contract 10 status API and queries telemetry.
- OTelCollector CRD schema per Contract 3 (`monitoring.platform.io/v1alpha1`, namespaced, required spec.mode daemonset/deployment/sidecar; receivers/exporters/processors, nodePlacement, resourceLimits, cardinalityLimits, traceSampling, streaming, batch, tenancy; status phase Pending/Ready/Degraded/Failed, endpoints, readyCollectors, conditions).
- Offline/on-prem streaming default `none`; Kafka/Kinesis-compatible pluggable adapters; no cloud dependency requirement in default profile.
- High-cardinality controls per tenant and baseline scale from NFR1/NFR5.2; all images pinned by digest from U15 offline bundle.

---

## Q1. Collector deployment and pipeline management model

- **A. Reconcile OTelCollector into separate collector workloads per mode (DaemonSet/Deployment/sidecar using OTel Collector stable config), OTLP gRPC+HTTP receivers, exporters/processors; invalid config rejected terminal leaving previous healthy pipeline running; status endpoints/readyCollectors/conditions + Contract 10 read-only status API.**
- **B. Single hardcoded collector deployment per cluster with no CRD reconciliation or validation.**
- **C. Deploy collector only as sidecar in operator process.**
- **X.** Other (please specify)

[Answer]: 1


## Q2. Auto-instrumentation declaration model

- **A. New namespaced `Instrumentation` CRD (Contract 3 amendment C3-A1) with label selector, supported language java/python/go/rust, optional image/collectorEndpoint; U4 injects declarative language-specific instrumentation hook for matched workloads, leaves unannotated workloads untouched, and reports Unsupported condition/event for unsupported language/image without breaking the workload.**
- **B. Require developers to manually add instrumentation libraries to every workload.**
- **C. Mutate every pod in the cluster automatically regardless of declaration.**
- **X.** Other (please specify)

[Answer]: 1


## Q3. Tenant attribution and isolation model

- **A. Enrich every telemetry record with clusterId/namespace/tenantId/workload/pod from U2 Contract 22/26 namespace mapping; missing/ambiguous identity resolves per documented rules to quarantine/internal tenant scope (never tenant-visible); tenant A queries never see tenant B points, verified by CI tenant-isolation suite across all query paths.**
- **B. Trust only incoming tenantId label from client and never verify against namespace mapping.**
- **C. Default unattributed telemetry to all tenants/global scope.**
- **X.** Other (please specify)

[Answer]: 1


## Q4. Streaming and batch pluggable backend model

- **A. Pluggable StreamingAdapter interface with offline/on-prem default (`streaming.backend=none` in-cluster durable buffer, no cloud calls), Kafka adapter, Kinesis-compatible adapter for compatible endpoints; adapter switch keeps OTLP application APIs unchanged; failures buffer durably with metrics/conditions and no data loss. Pluggable BatchBackend interface with air-gap-capable OSS default profile (Mimir/Prometheus, ClickHouse, S3-compatible MinIO), backpressure/retry/DLQ documented, backends swappable via config/Contract 3 amendment C3-A3 without shared API changes.**
- **B. Hardcode Kafka and AWS Kinesis cloud SDK as required dependencies and no offline default.**
- **C. Single non-pluggable in-process analytics implementation with no backend abstraction.**
- **X.** Other (please specify)

[Answer]: 1


## Q5. High-cardinality and tiered retention model

- **A. Enforce per-tenant maxSeriesPerTenant/maxLabelCardinality with overflow policy sample/drop/aggregate and metrics, other tenants unaffected; Contract 3 amendment C3-A2 adds relabelingRules/downsampling/retentionTiers applied in order before storage, tiered aging while active tier queryable; invalid rules rejected terminal preserving prior config; baseline high-cardinality load test verifies NFR1 limits and per-tenant enforcement.**
- **B. No cardinality limits; rely on backend capacity and drop arbitrarily.**
- **C. Global cluster-wide cardinality limits with no tenant isolation or relabel/downsampling/retention tiers.**
- **X.** Other (please specify)

[Answer]: 1

## Q6. CNI/CSI adapter ingestion boundary (US2.5 with U13)

- **A. U4 ingests U13 CNI/CSI adapter signals via Contract 23 with cluster/namespace/tenant attribution; one failed adapter is isolated and other adapters/core pipeline continue; unsupported vendor CNI/CSI is reported unsupported/unknown without erroring pipeline/stack.**
- **B. U4 ignores CNI/CSI signals entirely and lets U13 implement its own pipeline.**
- **C. A single adapter failure fails the whole OTel pipeline.**
- **X.** Other (please specify)

[Answer]: 1

