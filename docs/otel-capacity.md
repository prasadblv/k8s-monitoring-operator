# OTel Pipeline Capacity and Sizing (U4)

## Baseline target

500 nodes / 15,000 pods / 50,000 samples per second per cluster installation.

## Resource budget

| Component | Replicas | Requests | Limits | Storage |
|---|---|---|---|---|
| U4 controller share (inside shared operator manager pod) | shared manager >=2 | idle <=100m / <=192Mi, steady <=250m / <=512Mi | peak <=500m / <=768Mi (manager container total 250m/512Mi request, 500m/768Mi limit) | none |
| Collector agent (`mode=daemonset`) | one pod per node | 200m / 256Mi | 1 CPU / 1Gi | bounded emptyDir 1Gi best-effort queue |
| Collector gateway (`mode=deployment`) | >=2 (baseline 3) | 500m / 512Mi | 2 CPU / 2Gi | volumeClaimTemplate 10Gi per replica |
| Collector sidecar (`mode=sidecar`) | per selected workload | 100m / 128Mi | 500m / 512Mi | bounded emptyDir / in-memory best-effort |
| Broker `monitoring-kafka` | 1 (single-node KRaft) | 500m / 1Gi | 2 CPU / 4Gi | 50Gi PVC |
| Batch worker pool | max 2 concurrent per backend (in-process) | — | — | backend storage |
| MinIO/ClickHouse (U15 offline profile when deployed) | each | 250m / 512Mi | 1 CPU / 1Gi | 50Gi PVC each |

## Durability

- Gateway StatefulSet persistent queue (10Gi per replica) and broker PVC (50Gi)
  provide durable no-loss buffering; RPO 0 for persisted queue, RTO <=5m pod
  reschedule.
- Agent DaemonSet and sidecar queues are explicitly best-effort: node loss can
  lose at most the bounded 1Gi/batch window per node.
- Broker single-node RTO <=5m on pod restart/reschedule, RPO <=5m of
  broker-buffered topic data.

## Capacity notes

- The offline broker runs `--mode=offline-broker` (framed-JSON TLS/mTLS
  produce/fetch protocol persisted on the 50Gi PVC), not the Kafka binary
  protocol; topic retention/bounds are enforced by the broker
  (`monitoring-kafka-topics` for topic layout).
- Topic retention default 24h, configurable in `monitoring-kafka-topics`.
- Collector configs are generated deterministically; reconcile resync is 5m.
- Self-tracing default is disabled; when `OTEL_EXPORTER_OTLP_ENDPOINT` is set it
  must point at a separate collector endpoint. Requests carrying header
  `x-otel-self-trace: 1` and resource attribute `service.name=otel-pipeline`
  are dropped by the collector export pipeline to prevent recursive ingestion.
- Per-tenant cardinality limits (`maxSeriesPerTenant`, `maxLabelCardinality`)
  protect against noisy neighbours; overflow increments bounded-reason metrics
  and quarantines or drops per `overflowAction`.

## Cross-namespace transport resolution

Consumers (U10/U11/U12/U13) get a namespace-local ExternalName Service `kafka`
mapping to `kafka.monitoring-system.svc.cluster.local`; configuration uses
`kafka:9092` or the FQDN `kafka.monitoring-system.svc.cluster.local:9092`. The
contract literal `kafka://kafka.svc.cluster.local:9092` is mapped by U15 chart
values. Contract 10 consumers use `otel-pipeline:8443` or
`otel-pipeline.monitoring-system.svc.cluster.local:8443`.
