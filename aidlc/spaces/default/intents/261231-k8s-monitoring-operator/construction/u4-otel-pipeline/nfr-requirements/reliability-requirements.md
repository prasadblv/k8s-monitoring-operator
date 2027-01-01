# NFR Requirements — Reliability (u4-otel-pipeline)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u4-otel-pipeline workflows WF-1..WF-7a, WF-6a, WF-7, state machines SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12, FR4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Requirements
| ID | Requirement | Target / behaviour | Verification | Source |
|---|---|---|---|---|
| NFR2.1 | Pipeline availability | >=99.9% monthly availability for collector ingestion path/status API as part of platform; collectors HA per mode (daemonset every node; gateway >=2 replicas with PDB), broker persistent/HA config, operator manager HA | Failover/restart tests; kind e2e; readiness checks | NFR2.1 |
| NFR2.2 | Durable buffering | Telemetry buffered durably across collector/backend/adapter transient failures (persistent queue/WAL/file_storage + broker persistent PVC); no silent data loss; bounded queue with visible backpressure/drop metrics policy per overflowAction; retry with backoff/DLQ and idempotent delivery | Failure-injection/restart tests; buffered-data no-loss test | NFR2.2, BR4.4/BR5.2 |
| NFR2.3 | Graceful degradation and state preservation | One CNI/CSI adapter failure or one malformed contract message isolated; other adapters/core pipeline continue; invalid collector config keeps previous healthy pipeline running; unsupported instrumentation/vendor reported without workload/stack failure; collector/backend partial failure reports Degraded/readyCollectors and retries transiently | Failure injection/controller tests; invalid-config preservation; adapter isolation tests | NFR2.3, BR1.3/BR2.3/BR4.4/BR7.2/BR7.3 |
| NFR2.4 | Leader election/stateless controllers | U4 controllers run under shared U1 operator manager leader election; stateless failover; status API fail-closed if unavailable | Leader failover tests; status API negative tests | NFR2.4 |
| NFR2.5 | Health and error metrics | U4 controller health/error metrics exposed; collector readiness/readyCollectors/ingestion metrics; readiness gates on config/cache; degradation visible | Metric/readiness envtest | NFR2.5 |
| NFR12.1 | Upgrade preserves pipeline state | Operator upgrade preserves OTelCollector/BatchJob/Instrumentation CRs, status, rendered collector configs/stateful telemetry, broker PVCs and in-flight batch outputs without manual migration; collector config migration documented | Upgrade fixture previous minor; preserved objects/PVC check | NFR12.1 |
| NFR12.2 | CRD versioning/conversion | OTelCollector/Instrumentation/BatchJob CRD versioning/conversion/deprecation follows U1 CRD framework policy; old versions served until deprecation | Conversion round-trip/served-version tests | NFR12.2 |
| NFR12.3 | Previous-minor upgrade test | N/A — e2e upgrade harness owned by U1/U15; U4 provides fixture/pipeline compatibility checks | Cross-unit check | NFR12.3 |

## Recovery
- Durable state in Kubernetes API/etcd plus persistent collector/broker volumes (PVC); stateless controllers rebuild state from CRs; broker/collector restart replays buffered data idempotently; documented rollback preserving telemetry/queue data.
