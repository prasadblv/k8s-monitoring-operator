# OTel Pipeline (U4 OTelPipeline)

U4 implements OpenTelemetry Collector lifecycle management, auto-instrumentation
declarations, tenant attribution and isolation, pluggable streaming and batch
adapters, high-cardinality controls, and the Contract 10 read-only status API.

## Custom resources

| CRD | Scope | Purpose |
|---|---|---|
| `OTelCollector` (`monitoring.platform.io/v1alpha1`) | Namespaced | Contract 3 pipeline configuration plus amendments C3-A2 (relabeling, downsampling, retention tiers, overflow action, tenant isolation, correlation keys, streaming adapter/credentials, workload selector) and C3-A3 (`spec.batch.backendProfile`) |
| `Instrumentation` (C3-A1) | Namespaced | Auto-instrumentation declarations (`selector`, `language` java/python/go/rust, optional `image`, `collectorEndpoint`, `enabled`) |
| `BatchJob` (C3-A4) | Namespaced | Batch analytics job (`backend` BatchBackendRef, `query`, `schedule`, `backpressurePolicy`) with SM-4 status |

## Collector deployment modes

- `mode=daemonset` renders an agent DaemonSet per node with hardened
  securityContext (non-root, read-only root fs, drop ALL caps, RuntimeDefault
  seccomp/AppArmor), bounded emptyDir `1Gi` best-effort queue, OTLP gRPC `:4317`
  and HTTP `:4318` receivers.
- `mode=deployment` renders a gateway **StatefulSet** with at least 2 replicas
  (baseline 3), a `10Gi` `volumeClaimTemplate` persistent queue per replica,
  PDB `minAvailable=1`, anti-affinity and Service `otel-gateway`.
- `mode=sidecar` injects a sidecar collector into workloads selected by
  `spec.workloadSelector` or matching `Instrumentation` declarations in the
  namespace via the U1-owned mutating webhook `operator-core-instrumentation`
  (mutation evaluator in U4; no U4 patch RBAC on tenant workloads).

Invalid configuration is rejected terminally and the previously rendered
healthy ConfigMap/workloads are preserved unchanged; the controller stops
retrying until `metadata.generation` changes.

## Contract 10 status API

- Service `otel-pipeline` in `monitoring-system` exposes port `8443` targeting
  pod port `8447` (`--otel-api-bind-address=:8447`).
- `GET /api/v1/otel/status` returns `pipelineStatus`, `collectors`
  (`name`, `mode`, `ready`), `ingestionMetrics` (`eventsPerSecond`,
  `bytesPerSecond`, `droppedSpans`), `adapters[]` (C10-A1 `AdapterStatus`) and
  `conditions`. More than 200 collectors returns `503 TooManyPipelines`.
- TLS-only: Secret `operator-otel-tls` (keys `tls.crt`, `tls.key`, `ca.crt`),
  SANs `otel-pipeline`, `otel-pipeline.monitoring-system`, `.svc`,
  `.svc.cluster.local`; 10 second reload; missing/expired certificate fails
  closed.
- Browsers/clients dial `otel-pipeline.monitoring-system.svc.cluster.local:8443`
  or namespace-local ExternalName `otel-pipeline:8443`.
- Authentication: `Authorization: Bearer <token>` via Kubernetes TokenReview
  (`401` invalid/missing, `503` backend error); authorization via
  SubjectAccessReview on `monitoring.platform.io` resource `otelcollectors`
  verb `list` (`403` denial). Errors are secret-free.
- NetworkPolicy admits pod port `8447` only from `monitoring-system`,
  `observability`, and namespaces with admin-applied label
  `monitoring.platform.io/otel-pipeline-consumer: "true"` (namespace selector
  only).

## Streaming, offline broker and contracts

The offline default profile includes the in-cluster broker `monitoring-kafka`
(single-node StatefulSet, `50Gi` PVC, TLS `:9092`, mTLS client certificates,
topics `telemetry.summaries`, `ebpf.profiles`, `cost.metrics`,
`cni.csi.metrics` with 3 partitions). It runs the operator-core image in
`--mode=offline-broker`, serving a documented framed-JSON produce/fetch
protocol over TLS/mTLS (8-digit decimal length prefix + JSON frame;
`platform/operator/internal/otel/offline_broker.go`), persisted under
`/var/lib/kafka/data`; it is not the Apache Kafka binary protocol. Collectors
dial `kafka:9092` (namespace local ExternalName) or
`kafka.monitoring-system.svc.cluster.local:9092`; the contract literal
`kafka://kafka.svc.cluster.local:9092` is mapped by consumer values.
`streaming.backend=none` means no external sink adapter is enabled; `kafka`
(offline broker framed-JSON TLS/mTLS) and `kinesis` (HTTPS Kinesis-compatible
endpoint signed with AWS SigV4 using stdlib HMAC-SHA256, no AWS SDK) are
pluggable through the `StreamingAdapter` interface with bounded buffer,
retry, DLQ and `AdapterStatus`.

### Runtime wiring

The manager binary runs a U4 runtime runnable (`internal/otel.Runtime`):
- builds StreamingAdapter managers from each OTelCollector's
  `spec.streaming` via the adapter registry and registers their live
  `AdapterStatus` in Contract 10 `adapters[]`;
- consumes Contract 20 (`ebpf.profiles`) and Contract 23 (`cni.csi.metrics`)
  from the offline broker, validating/attributing through
  `CNIIngestionBoundary` with per-adapter isolation, idempotency and DLQ, and
  runs read-only CNI/CSI vendor detection (unsupported vendors reported
  `Unsupported`, registered in `otel_cni_adapter_status`/`adapters[]`);
- aggregates every window: publishes Contract 19 `TelemetrySummary` to
  `telemetry.summaries` and Contract 21 `CostMetrics` (cpuHours/memGbHours;
  when no usage provider/backend is configured it publishes explicit
  `usageUnknown` rows rather than fabricating usage) to `cost.metrics`;
- polls/aggregates on timers with bounded exponential backoff (no busy loop),
  resolving broker mTLS from the namespace-local `monitoring-kafka-client-tls`
  Secret per operation (rotation-safe, get-only/no Secret list/watch).

Batch backends accept all supported profiles (`oss-default`, `mimir`,
`prometheus`, `clickhouse`, `s3`, `minio`); `BatchBackendResolver` resolves
per-job `spec.backend.endpoint`/`credentialSecretRef`, same-namespace
OTelCollector `spec.batch.backendProfile`, and operator settings ConfigMap
`operator-otel-config` keys `batch.backend.<name>.endpoint`,
`batch.backend.<name>.credentialSecret`, `.credentialKey` and `.caConfigMap`
(CA ConfigMap `ca.crt` or `ca.crt` in the credential Secret) with TLS CA
verification. Backend swap is configuration-only; unknown backends fail the
job terminally with a clear error.

### Auto-instrumentation webhook CA

The U1-owned `MutatingWebhookConfiguration operator-core-instrumentation`
(path `/api/v1/instrumentation/mutate`, `failurePolicy: Ignore`) receives the
same serving CA bundle as `operator-core-admission`: `internal/certs`
WebhookCAPublisher/WebhookCABundleSyncer populate and keep current
`clientConfig.caBundle` on both configurations on issue and rotation; RBAC
grants get/update on `mutatingwebhookconfigurations` scoped to
`operator-core-instrumentation` (manager and webhook roles).

Contracts published/consumed: 19 `TelemetrySummary` to U10, 21 `CostMetrics`
(cpuHours/memGbHours) to U12, 20 eBPF profile ingestion, 23 CNI/CSI metrics
ingestion with per-adapter isolation and vendor detection (Failed/Unsupported
reported via conditions, metrics and C10-A1 `adapters[]`).

## Tenant attribution and high cardinality

Every record is enriched with `clusterId`, `namespace`, `tenantId`, `workload`,
`pod` (`unknown` / `node/<name>` sentinels for host telemetry) using U2 Contract
22/26 mapping. Missing/ambiguous identity, mismatched tenant or
`tenancy.enrichTenantId=false` without a matching incoming tenantId is
quarantined to an internal scope not readable by tenants. Per-tenant limits
(`maxSeriesPerTenant`, `maxLabelCardinality`) apply `overflowAction`
`sample`/`drop`/`aggregate` with `tenantIsolation`. Relabeling, downsampling,
and retention tiers are validated and rendered; invalid rules are terminal and
preserve previous config.

Open contract item C2-A3 (retention-tier handoff to U3 storage aging) remains
owned by U1/U3; U4 owns pipeline export routing and backend adapter retention
parameters until ratified.

## Verification

Run from the repository root:

```
make -C platform/operator test test-architecture test-contracts verify-manifests coverage-check
```
