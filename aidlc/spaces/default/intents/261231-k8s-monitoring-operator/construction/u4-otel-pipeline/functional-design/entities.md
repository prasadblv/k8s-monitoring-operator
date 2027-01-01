# Functional Design — Entities (u4-otel-pipeline)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U4 OTelPipeline)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US3.1–US3.6)
- [stories] User Stories — stories.md (AC3.1.1–AC3.6.3)
- [requirements] Requirements Analysis — requirements.md (FR4, NFR6.4, NFR5.2, NFR5.3)
- [components] Domain Design — components.md (OTelPipeline)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Entity model (source of truth)

```yaml
entities:
  - name: OTelCollector
    description: Namespaced OTel Collector configuration/deployment (Contract 3) managed by U4; mode daemonset/deployment/sidecar, receivers/exporters/processors, sampling, cardinality, streaming, batch and tenancy settings.
    attributes:
      - name: collectorId
        type: string
        required: true
        constraints: "metadata.name namespace-scoped"
      - name: namespace
        type: string
        required: true
      - name: mode
        type: enum[daemonset, deployment, sidecar]
        required: true
        constraints: "Contract 3 required spec.mode"
      - name: receivers
        type: list[string]
        required: true
        constraints: "Contract 3 minItems 1; must include otlp gRPC and HTTP receiver declarations to accept OTLP"
      - name: exporters
        type: list[string]
        required: true
        constraints: "Contract 3 minItems 1; destinations for metrics/logs/traces including managed backends from U3 or configured OTLP export"
      - name: processors
        type: list[string]
        required: false
        constraints: "sampling/batch/resource/cardinality processors wired into rendered collector config"
      - name: nodePlacement
        type: object
        required: false
        constraints: "Contract 3 scheduling/tolerations/affinity object"
      - name: resourceLimits
        type: object
        required: false
        constraints: "cpu/memory strings for collector containers"
      - name: cardinalityLimits
        type: CardinalityPolicy
        required: false
        constraints: "maxSeriesPerTenant >=1, maxLabelCardinality >=1; overflowAction and tenantIsolation require Contract 3 amendment C3-A2; per-tenant enforced"
      - name: traceSampling
        type: SamplingPolicy
        required: false
        constraints: "correlationKeys requires Contract 3 amendment C3-A2"
      - name: streaming
        type: StreamingConfig
        required: false
        constraints: "backend enum kafka|kinesis|none default none (offline/on-prem default); adapterId/credentialSecretRef require Contract 3 amendment C3-A2"
      - name: batch
        type: BatchConfig
        required: false
        constraints: "enabled default true, timeoutMs>=1, batchSize>=1; backendProfile requires Contract 3 amendment C3-A3 adding spec.batch.backendProfile (single representation; no top-level batchBackend field)"
      - name: tenancy
        type: TenancyConfig
        required: false
        constraints: "enrichTenantId default true; false means U4 does not synthesize tenantId and requires valid incoming tenantId matching namespace mapping or quarantines the point"
      - name: relabelingRules
        type: list[RelabelRule]
        required: false
        constraints: "requires Contract 3 amendment C3-A2 adding spec.relabelingRules"
      - name: downsampling
        type: list[DownsamplingRule]
        required: false
        constraints: "requires Contract 3 amendment C3-A2 adding spec.downsampling"
      - name: retentionTiers
        type: list[RetentionTier]
        required: false
        constraints: "requires Contract 3 amendment C3-A2 adding spec.retentionTiers"
      - name: workloadSelector
        type: object
        required: false
        constraints: "labelSelector for mode=sidecar target workloads (plus Instrumentation declarations); requires Contract 3 amendment C3-A2 adding spec.workloadSelector"
      - name: phase
        type: enum[Pending, Ready, Degraded, Failed]
        required: true
        constraints: "Contract 3 status.phase"
      - name: observedGeneration
        type: integer
        required: true
      - name: collectorEndpoints
        type: list[string]
        required: true
        constraints: "status.collectorEndpoints; OTLP gRPC/HTTP endpoints per ready collector"
      - name: readyCollectors
        type: integer
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "valid collector config reconciles separate DaemonSet/Deployment/sidecar per mode and accepts OTLP gRPC + HTTP compatible with stable OTel Collector/Operator conventions (AC3.1.1)"
      - "invalid collector config yields terminal condition naming error and leaves previous healthy pipeline running unchanged (AC3.1.3)"
      - "cardinalityLimits enforced per tenant at ingestion pipeline with excess series handled by declared policy and metrics (AC3.6.1)"

  - name: SamplingPolicy
    description: Trace sampling policy applied to incoming spans; head or tail strategy with percentage and correlation identity.
    attributes:
      - name: strategy
        type: enum[head, tail, always_on, always_off]
        required: true
      - name: percentage
        type: number
        required: true
        minimum: 0
        maximum: 100
      - name: correlationKeys
        type: list[string]
        required: false
        default: "[traceId, spanId, resource.clusterId, resource.namespace, resource.tenantId, resource.workload, resource.pod]"
    constraints:
      - "sampling applied as declared; sampled/dropped counts surfaced; trace/metrics/log correlation retained via traceId/spanId/resource identity (AC3.1.2)"

  - name: CardinalityPolicy
    description: Per-tenant high-cardinality controls (series/label limits, relabel/drop/downsample/retention tiers) enforced at pipeline boundary.
    attributes:
      - name: maxSeriesPerTenant
        type: integer
        required: true
        minimum: 1
      - name: maxLabelCardinality
        type: integer
        required: true
        minimum: 1
      - name: overflowAction
        type: enum[sample, drop, aggregate]
        required: false
        default: drop
      - name: tenantIsolation
        type: boolean
        required: true
        default: true
    constraints:
      - "per-tenant series/label limit enforced independently; tenant exceeding limit has excess series sampled/dropped per declared policy with metrics; other tenants unaffected (AC3.6.1)"
      - "load test at baseline scale verifies query/ingest targets within NFR1 limits and per-tenant limits enforced (AC3.6.3)"

  - name: RelabelRule
    description: Declarative metric/log/trace label relabeling or drop rule applied before storage.
    attributes:
      - name: ruleId
        type: string
        required: true
      - name: signal
        type: enum[metrics, logs, traces]
        required: true
      - name: action
        type: enum[keep, drop, replace, hash_mod, label_drop, label_keep]
        required: true
      - name: sourceLabels
        type: list[string]
        required: false
      - name: targetLabel
        type: string
        required: false
      - name: regex
        type: string
        required: false
      - name: order
        type: integer
        required: true
    constraints:
      - "rules applied deterministically in order before storage; dropped labels/series counted by metric; invalid rule rejected terminal (AC3.6.2)"

  - name: DownsamplingRule
    description: Downsampling policy for high-resolution series over age tiers.
    attributes:
      - name: ruleId
        type: string
        required: true
      - name: resolution
        type: string
        required: true
        constraints: "e.g., 1m, 5m, 1h"
      - name: afterSeconds
        type: integer
        required: true
        minimum: 1
      - name: appliesTo
        type: list[string]
        required: false
      - name: aggregation
        type: enum[avg, sum, min, max, last]
        required: true
    constraints:
      - "downsampling applied according to age tier; raw/active tier remains queryable (AC3.6.2)"

  - name: RetentionTier
    description: Tiered retention config (e.g., raw hot, 5m warm, 1h cold) passed to storage backends and honored per tenant scope.
    attributes:
      - name: tierId
        type: string
        required: true
      - name: resolution
        type: string
        required: true
      - name: retentionDays
        type: integer
        required: true
        minimum: 1
      - name: storageClassOrBackend
        type: string
        required: false
    constraints:
      - "data stored and aged out per tiers; active tier queryable; retention respects tenant deletion/retention scope from U2/U14 (AC3.6.2)"

  - name: StreamingConfig
    description: Streaming ingestion adapter configuration for high-volume telemetry.
    attributes:
      - name: backend
        type: enum[kafka, kinesis, none]
        required: true
        default: none
        constraints: "none = offline/on-prem default profile; kafka and kinesis are pluggable adapters"
      - name: endpoint
        type: string
        required: false
        constraints: "cluster-internal or configured endpoint; no required cloud call in default profile"
      - name: adapterId
        type: string
        required: false
        constraints: "requires Contract 3 amendment C3-A2 adding spec.streaming.adapterId"
      - name: credentialSecretRef
        type: SecretReference
        required: false
        constraints: "optional credentials for Kafka/Kinesis-compatible adapter; requires Contract 3 amendment C3-A2 adding spec.streaming.credentialSecretRef"
    constraints:
      - "pluggable adapter interface supports Kafka and offline/on-prem default profile selectable per installation (AC3.4.1)"
      - "Kinesis-compatible adapter works with compatible endpoints and performs no required cloud call in default profile (AC3.4.2)"
      - "switching adapters does not change application-facing telemetry APIs (OTLP receiver endpoints stay stable) (AC3.4.3)"
      - "adapter failures surface as metrics/conditions and preserve buffered data/collector pipeline (AC3.4.4)"

  - name: StreamingAdapter
    description: Pluggable streaming sink/buffer adapter interface implementation (kafka, kinesis-compatible, offline none).
    attributes:
      - name: adapterType
        type: enum[kafka, kinesis-compatible, in-memory-none]
        required: true
      - name: endpoint
        type: string
        required: false
      - name: bufferPolicy
        type: object
        required: true
        constraints: "bounded persistent/durable buffer (WAL/queue) with retry/backoff; no drop on transient failure"
      - name: healthy
        type: boolean
        required: true
    constraints:
      - "adapter interaction isolated behind interface; failures raise condition/metric and buffered data is not dropped (AC3.4.4)"

  - name: BatchConfig
    description: Batch processor and pluggable batch analytics backend configuration.
    attributes:
      - name: enabled
        type: boolean
        required: true
        default: true
      - name: timeoutMs
        type: integer
        required: false
        minimum: 1
      - name: batchSize
        type: integer
        required: false
        minimum: 1
      - name: backendProfile
        type: BatchBackendRef
        required: false
        constraints: "requires Contract 3 amendment C3-A3 adding spec.batch.backendProfile/credentialSecretRef; default OSS profile air-gapped usable; this is the only batch backend field path (no top-level batchBackend)"
    constraints:
      - "batch jobs read telemetry from default OSS backend profile and write derived results with documented backpressure/retry (AC3.5.2)"

  - name: BatchBackendRef
    description: Reference/config for a pluggable batch analytics/storage backend (default OSS profile e.g., Mimir/Prometheus, ClickHouse, S3-compatible MinIO).
    attributes:
      - name: profile
        type: enum[oss-default, clickhouse, s3-compatible, mimir]
        required: true
        default: oss-default
      - name: endpoint
        type: string
        required: false
      - name: credentialSecretRef
        type: SecretReference
        required: false
      - name: queryEndpoint
        type: string
        required: false
      - name: writeEndpoint
        type: string
        required: false
    constraints:
      - "backend interface pluggable; default OSS profile usable in air-gapped environment (AC3.5.1)"
      - "backends swappable through configuration without changing shared API or application-facing interfaces (AC3.5.3)"

  - name: BatchJob
    description: Batch analytics run reading telemetry from selected backend and writing derived results.
    attributes:
      - name: jobId
        type: string
        required: true
      - name: backend
        type: BatchBackendRef
        required: true
      - name: query
        type: string
        required: true
      - name: schedule
        type: string
        required: false
        constraints: "cron or one-shot trigger"
      - name: backpressurePolicy
        type: object
        required: true
        constraints: "maxConcurrentQueries, rateLimit, retry/backoff + DLQ documented"
      - name: status
        type: enum[Pending, Running, Succeeded, Failed, Retrying]
        required: true
      - name: outputRef
        type: string
        required: false
        constraints: "location of derived results in configured backend"
    constraints:
      - "job is declared as namespaced `BatchJob` CRD `monitoring.platform.io/v1alpha1` (Contract 3 amendment C3-A4, owner U1 CRD framework, consumer U4); spec: backend (BatchBackendRef), query, schedule, backpressurePolicy; status: jobId, state, outputRef, conditions"
      - "job reads/writes via backend interface; backpressure and retry behavior documented and enforced (AC3.5.2)"

  - name: Instrumentation
    description: Declarative auto-instrumentation hook for workloads supporting Java, Python, Go, Rust (requires Contract 3 amendment C3-A1 adding Instrumentation CRD).
    attributes:
      - name: instrumentationId
        type: string
        required: true
        constraints: "metadata.name namespace-scoped"
      - name: namespace
        type: string
        required: true
      - name: selector
        type: object
        required: true
        constraints: "labelSelector matching target workloads in namespace"
      - name: language
        type: enum[java, python, go, rust]
        required: true
        constraints: "supported languages only; unsupported declaration is rejected/condition"
      - name: image
        type: string
        required: false
        constraints: "optional explicit instrumentation image; supported only if listed in U15 pinned offline bundle manifest `instrumentation.supportedImages` ConfigMap for that language; otherwise status Unsupported"
      - name: collectorEndpoint
        type: string
        required: false
        constraints: "OTLP endpoint override; defaults to U4 collector endpoints"
      - name: enabled
        type: boolean
        required: true
        default: true
      - name: status
        type: enum[Pending, Applied, Unsupported, Failed]
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "declared workload in tenant namespace with supported language gets traces and metrics in pipeline without manual instrumentation (AC3.2.1)"
      - "workloads without declaration receive no injection and are unaffected (AC3.2.2)"
      - "unsupported language/image leaves workload running/healthy and reports clear condition/event (AC3.2.3)"

  - name: InstrumentedWorkload
    description: Observation record for a workload matched by Instrumentation declaration and injection state.
    attributes:
      - name: workloadRef
        type: string
        required: true
        constraints: "Deployment/StatefulSet/DaemonSet reference"
      - name: namespace
        type: string
        required: true
      - name: language
        type: enum[java, python, go, rust, unsupported]
        required: true
      - name: injectionState
        type: enum[NotInjected, Injected, Unsupported, Failed]
        required: true
      - name: reason
        type: string
        required: false
        constraints: "secret-free explanatory reason"
      - name: lastObservedAt
        type: timestamp
        required: true

  - name: TelemetryRecord
    description: Normalized telemetry point/span/log with required identity attributes for tenant attribution and correlation.
    attributes:
      - name: signal
        type: enum[metrics, logs, traces, profiles]
        required: true
      - name: clusterId
        type: string
        required: true
      - name: namespace
        type: string
        required: true
      - name: tenantId
        type: string
        required: true
        constraints: "resolved via U2 tenant/namespace mapping and tenancy.enrichTenantId; missing identity attributed per documented rules and never exposed cross-tenant"
      - name: workload
        type: string
        required: true
        constraints: "attribute key always present; node-scoped/host telemetry uses explicit `unknown` or `node/<name>` sentinel, never omitted"
      - name: pod
        type: string
        required: true
        constraints: "attribute key always present; node-scoped/host telemetry uses explicit `unknown` or `node/<name>` sentinel, never omitted"
      - name: traceId
        type: string
        required: false
      - name: spanId
        type: string
        required: false
      - name: resourceAttributes
        type: map[string]string
        required: true
      - name: timestamp
        type: timestamp
        required: true
    constraints:
      - "each ingested point carries cluster, namespace, tenant, workload and pod identity attributes (AC3.3.1)"
      - "tenant-isolation checks ensure tenant A never sees tenant B points (AC3.3.2)"
      - "missing tenant identity attributed per documented rules (namespace mapping/owner labels) and never exposed cross-tenant (AC3.3.3)"

  - name: OTelPipelineStatus
    description: Contract 10 read-only pipeline status and ingestion metrics shape.
    attributes:
      - name: pipelineStatus
        type: string
        required: true
      - name: collectors
        type: list[CollectorStatus]
        required: true
        constraints: "name, mode, ready"
      - name: ingestionMetrics
        type: object
        required: true
        constraints: "eventsPerSecond, bytesPerSecond, droppedSpans"
      - name: adapters
        type: list[AdapterStatus]
        required: false
        constraints: "requires Contract 10 amendment C10-A1 (U4-owned additive optional field) exposing failed/unsupported adapter/vendor status to U7 and conditions/metrics"
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "served at https://otel-pipeline.svc.cluster.local:8443/api/v1/otel/status read-only for U7; secret-free"

  - name: AdapterStatus
    description: Status of a streaming/analytics adapter or detected CNI/CSI vendor source, including failed and unsupported entries.
    attributes:
      - name: name
        type: string
        required: true
        constraints: "adapter or vendor name (e.g., cilium, calico, rook-ceph, portworx, kafka, kinesis)"
      - name: kind
        type: enum[streaming, cni-csi]
        required: true
      - name: supported
        type: boolean
        required: true
      - name: status
        type: enum[Healthy, Degraded, Failed, Unsupported, Unknown]
        required: true
      - name: detectedFrom
        type: string
        required: true
        constraints: "detection source: Contract 23 feed presence, U4 own read-only cluster discovery (DaemonSets/Pods/StorageClasses/CRDs matching Cilium/Calico/Rook/Portworx signatures), or configured adapter"
      - name: message
        type: string
        required: false
        constraints: "secret-free status/error detail"
      - name: lastObservedAt
        type: timestamp
        required: true
    constraints:
      - "failed adapter/feed has status Failed with name and reported in conditions/metrics/Contract 10 adapters; other adapters/core continue (AC2.5.2)"
      - "detected CNI/CSI vendor without adapter/feed has status Unsupported/Unknown (supported=false) and never fails pipeline/stack (AC2.5.3)"

  - name: TelemetrySummary
    description: Contract 19 outbound payload for U10 AI/RAG pipeline summaries (U4 provider).
    attributes:
      - name: summaryId
        type: string
        required: true
      - name: tenantId
        type: string
        required: true
      - name: clusterId
        type: string
        required: true
      - name: namespace
        type: string
        required: false
      - name: signalSummary
        type: object
        required: true
        constraints: "bounded summary of metrics/logs/traces (counts, anomalies, top series/workloads); no raw secrets/PII"
      - name: windowStart
        type: timestamp
        required: true
      - name: windowEnd
        type: timestamp
        required: true
      - name: generatedAt
        type: timestamp
        required: true
    constraints:
      - "U4 publishes summaries asynchronously to U10 on Contract 19 channel after batch/aggregation window; idempotent by summaryId/window; failed publish retried/DLQ with metric"

  - name: CostMetrics
    description: Contract 21 outbound payload for U12 FinOpsAllocator usage metrics (U4 provider).
    attributes:
      - name: metricId
        type: string
        required: true
      - name: tenantId
        type: string
        required: true
      - name: clusterId
        type: string
        required: true
      - name: namespace
        type: string
        required: true
      - name: workload
        type: string
        required: true
        constraints: "explicit unknown/node sentinel when not workload-scoped"
      - name: cpuHours
        type: number
        required: true
        constraints: "computed by U4 usage aggregator from OTel container_cpu_usage_seconds_total / node CPU metrics integrated over window and normalized to hours"
      - name: memGbHours
        type: number
        required: true
        constraints: "computed by U4 usage aggregator from container_memory_working_set_bytes / node memory metrics integrated over window normalized to GB-hours"
      - name: storageGbHours
        type: number
        required: false
      - name: periodStart
        type: timestamp
        required: true
      - name: periodEnd
        type: timestamp
        required: true
    constraints:
      - "U4 publishes usage metrics asynchronously to U12 on Contract 21 channel; zero/unknown usage explicitly flagged; tenant/namespace scoped; no cost price calculation in U4 (U12 applies cost model)"

  - name: EbpfProfileRecord
    description: Contract 20 inbound eBPF profile payload from U11 ingested into pipeline/storage.
    attributes:
      - name: profileId
        type: string
        required: true
      - name: clusterId
        type: string
        required: true
      - name: namespace
        type: string
        required: true
      - name: tenantId
        type: string
        required: true
      - name: service
        type: string
        required: false
      - name: pod
        type: string
        required: false
      - name: language
        type: string
        required: true
        constraints: "profile language from U11 (java/python/go/rust/native)"
      - name: profileType
        type: enum[cpu, memory, io, lock, other]
        required: true
      - name: profileData
        type: object
        required: true
        constraints: "stack samples/profile payload from Contract 20; stored/forwarded as telemetry profile signal, attribution rules BR3.1/BR3.3 applied"
      - name: timestamp
        type: timestamp
        required: true
    constraints:
      - "U4 consumes Contract 20 ebpf.profiles channel, validates payload, attributes cluster/namespace/tenant/service/pod/language, stores/exports profile signal; malformed messages quarantined/DLQ without failing pipeline"

  - name: CollectorStatus
    description: Collector entry in Contract 10 status.
    attributes:
      - name: name
        type: string
        required: true
      - name: mode
        type: string
        required: true
      - name: ready
        type: boolean
        required: true

  - name: SecretReference
    description: Reference to a Kubernetes Secret in the same namespace (name/key; never plaintext credentials).
    attributes:
      - name: name
        type: string
        required: true
      - name: key
        type: string
        required: false
    constraints:
      - "resolved at runtime via Kubernetes Secrets; values never in spec/status/logs/events"

  - name: OperatorCondition
    description: Shared operational condition shape.
    attributes:
      - name: type
        type: string
        required: true
      - name: status
        type: enum[True, False, Unknown]
        required: true
      - name: reason
        type: string
        required: false
      - name: message
        type: string
        required: false
      - name: lastTransitionTime
        type: timestamp
        required: false
```

## Ownership summary

| Entity | Owner | Notes |
|---|---|---|
| OTelCollector / SamplingPolicy / CardinalityPolicy / StreamingConfig / BatchConfig | U4 OTelPipeline | Contract 3 base + required amendments C3-A2/C3-A3 for relabel/downsample/retention/batch backend |
| Instrumentation / InstrumentedWorkload | U4 OTelPipeline | Requires Contract 3 amendment C3-A1 (new namespaced Instrumentation CRD, owner U1 framework, consumer U4) |
| StreamingAdapter / BatchBackendRef / BatchJob | U4 OTelPipeline | Pluggable adapters/backends; offline default |
| TelemetryRecord | U4 OTelPipeline (pipeline attribution), U2 tenancy scope, U7 query enforcement | Required identity attributes incl explicit unknown/node sentinel for workload/pod; tenant isolation enforced downstream too |
| TelemetrySummary / CostMetrics / EbpfProfileRecord | U4 OTelPipeline (provider/consumer per Contracts 19/20/21) | Outbound summaries/cost metrics payloads; inbound eBPF profile payload with language/profileData |
| OTelPipelineStatus / CollectorStatus / AdapterStatus | U4 OTelPipeline | Contract 10 read-only status API for U7 (+ additive C10-A1 adapters field for failed/unsupported adapter/vendor status) |
| OperatorCondition / SecretReference | U1/Shared shapes | Used by U4 CRDs/status |
