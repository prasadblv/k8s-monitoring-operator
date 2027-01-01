# NFR Design — Reliability (u4-otel-pipeline)

Requirement trace: NFR2.1, NFR2.2, NFR2.3, NFR2.4, NFR12.1, NFR12.2.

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
### RD-1 — HA and failover
- Gateway collector StatefulSet >=2 replicas with PDB minAvailable 1, anti-affinity and per-replica 10Gi persistent queue PVC; U4 controllers under U1 manager HA/leader election; status API replicated via Service; broker persistent KRaft PVC with numeric recovery targets: single-node broker RTO <=5m (pod restart/reschedule from 50Gi PVC), node/PVC loss restore/manual intervention <=30m and RPO <=5m broker-buffered topic data plus collector buffers; gateway persisted data RPO 0, RTO <=5m reschedule; agent emptyDir best-effort node-loss RPO <=1Gi/batch window, pod restart RPO 0; optional multi-node KRaft HA RTO <2m/RPO 0; collector agent daemonset tolerates node failures; readiness gates on config/cache/cert.
### RD-2 — Error handling and idempotency
- Workqueue exponential backoff jitter base 1s cap 5m; terminal validation errors (invalid collector config/rule/instrumentation/BatchJob query) set terminal condition/Event and stop retry until spec/generation changes; Forbidden/Unauthorized classified terminal no endless retry; reconcilers idempotent (resourceVersion/apply) with no panics; status updates retried conflict.
- Adapter/batch operations idempotent via message/summary/metric/job IDs; duplicate delivery dedup; DLQ per channel/source with redacted metadata; retries bounded.
### RD-3 — Graceful degradation and preservation (decided)
- Invalid OTelCollector config/rule/tier update: terminal condition/Event naming error, previous healthy collector ConfigMap/workload kept running unchanged (controller validates before apply; hash/rollback); collector config only replaced after validation/render success.
- One CNI/CSI/streaming adapter failure isolated: buffered/retried per source, other adapters and core pipeline continue, AdapterStatus Failed + condition/metric, no stack/pipeline failure; detected unsupported vendor AdapterStatus Unsupported/Unknown, pipeline healthy; unsupported instrumentation workload unchanged + condition.
- Collector pod failure: remaining replicas/nodes serve; readyCollectors reflected; Degraded state; buffer backpressure prevents unbounded memory, loss bounded by documented policy and visible metrics.
### RD-4 — Durable buffering and no-loss
- Collector uses memory_limiter + persistent file_storage/queue on PVC (agent/gateway) + broker persistent PVC; backend/adapter outages buffer with retry/DLQ; bounded queue with documented drop/backpressure policy per overflowAction/priority; no silent loss of accepted buffered data; restart replays buffer; DLQ preserves failed messages with redacted metadata for replay.
### RD-5 — Certificate and credential lifecycle
- Status API certificate Secret `operator-otel-tls` (`monitoring-system`, keys tls.crt/tls.key/ca.crt, SANs `otel-pipeline`, `.monitoring-system`, `.svc`, `.svc.cluster.local`) generated/rotated by U1 `internal/certs` StackCertManager (cert-manager when detected else self-managed CA; 10s reload; missing/expired fails closed). Bootstrap empty Secret shell pre-created by U1/U15 chart. Collector↔broker/backends TLS CA references: broker/Kafka CA config Secret and U3 per-stack CA Secret refs consumed by collector config; U4 never embeds private keys in specs/status. Credentials/Secrets rotated 90 days by owning controller (owner/label guard) or chart-provided; rotation uses deterministic restart annotation derived from `rotated-at` to avoid double rollout.
### RD-6 — Upgrade/backup/recovery
- CRs/status/broker PVC/batch outputs preserved across operator upgrades; CRD conversion per U1 policy; backup of broker PVC/batch backend OSS data is cluster operator responsibility documented; previous-minor fixture validates preservation; rollback keeps collector config compatible.
## Verification
- envtest/fake client failure/requeue/Forbidden tests; invalid-config preserves previous pipeline test; adapter failure/DLQ/replay tests; cert rotation/reload tests; broker/collector restart buffer test; upgrade fixture.
