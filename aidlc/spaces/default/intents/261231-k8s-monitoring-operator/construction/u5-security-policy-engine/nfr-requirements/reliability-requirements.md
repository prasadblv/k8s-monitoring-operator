# U5 SecurityPolicyEngine — Reliability Requirements

Derived from inception NFRs: NFR2 (primary), NFR3, NFR5, NFR12.

**Consumes:** [[functional-spec]], [[rules]], [[requirements]] (per NFR Requirements stage inputs)

---

## RL1 — Availability (NFR2.1, NFR2.4)

| ID | Requirement | Target | Measurement |
|----|-------------|--------|-------------|
| RL1.1 | Control-plane monthly availability | ≥ 99.9% | SLO dashboard |
| RL1.2 | Admission webhook availability | ≥ 99.95% | Higher than control-plane |
| RL1.3 | No single point of failure | 2+ webhook replicas, leader-elected controller | Deployment spec |
| RL1.4 | Admission path fail-closed | Never fail-open | BR9.1, SR1.1 |

---

## RL2 — Fault Tolerance (NFR2.2, NFR2.4)

| ID | Requirement | Behavior | Verification |
|----|-------------|----------|--------------|
| RL2.1 | Single pod failure | Other replicas absorb; HPA replaces in < 60s | Chaos test |
| RL2.2 | AZ failure | Multi-AZ deployment; surviving AZ serves traffic | Multi-AZ test |
| RL2.3 | API server unavailable | Local buffer (20s at 5k req/s, 100k entries); DENY after buffer full or 30s elapsed | Chaos test |
| RL2.4 | etcd write failure | Retry with exponential backoff (max 3); DENY after 30s | Chaos test |
| RL2.5 | External SPI adapter failure | Health check fails → fail-closed per policy | Contract 5 test |
| RL2.6 | AuditWriter sidecar crash | Webhook continues; local buffer in webhook; DENY if buffer full | OOM kill test |
| RL2.7 | Policy cache corruption | Full rebuild from CRD list on controller restart | Restart test |
| RL2.8 | ConfigMap (TrustedRootRefs) missing | Evaluator HealthCheck fails → fail-closed | Missing ConfigMap test |

---

## RL3 — Graceful Degradation (NFR2.3)

| Component Failure | Degradation Mode | User Impact |
|-------------------|------------------|-------------|
| LLM/RAG unavailable | AI features disabled; status=Degraded | No chatbot/analysis |
| eBPF profiling unavailable | Profiling unavailable; fallback to OTel SDK | No profiling data |
| External stack unavailable | Operator-managed stack or attach error | No external metrics |
| Kafka unavailable | Local buffer; audit chain continues | Delayed ComplianceMapper sync |
| SPI evaluator unhealthy | Fail-closed; deny admission for affected policies | Policy-specific denial |

---

## RL4 — Data Durability (NFR2.2, NFR4.3, NFR9.2)

| ID | Requirement | Target | Mechanism |
|----|-------------|--------|-----------|
| RL4.1 | AuditAnchor chain durability | Persisted in etcd | Kubernetes etcd |
| RL4.2 | PolicyDecision no-loss | Buffered locally 30s; flushed on recovery | In-memory buffer |
| RL4.3 | Audit chain tamper evidence | SHA-256 `prevHash` chain | Validating webhook |
| RL4.4 | Retention compliance | ≥ 90 days default | TTL controller |
| RL4.5 | Right to erasure | Tenant deletion purges audit records | Contract 26 |

---

## RL5 — Disaster Recovery (NFR12)

| ID | Requirement | Target | Verification |
|----|-------------|--------|--------------|
| RL5.1 | Backup/restore audit chain | RPO < 5min, RTO < 30min | etcd backup/restore test |
| RL5.2 | Policy resource backup | Velero/etcd backup | Restore test |
| RL5.3 | CRD upgrade preservation | v1alpha1 → v1beta1 preserves all fields | Conversion test |
| RL5.4 | Rollback safety | Failed upgrade rolls back without data loss | Rollback test |

---

## RL6 — Self-Healing

| ID | Requirement | Mechanism |
|----|-------------|-----------|
| RL6.1 | Controller restart | Reconcile loop rebuilds cache from CRD |
| RL6.2 | Webhook pod restart | HPA replaces; AuditWriter sidecar restarts |
| RL6.3 | SPI evaluator crash | Panic recovery → fail-closed; HealthCheck excludes |
| RL6.4 | ConfigMap drift | Informer resync (30s) corrects cache |
| RL6.5 | Audit chain gap detection | Sequence gap → alert; reconciliation job |

---

## RL7 — Upgrade Reliability (NFR12)

| ID | Requirement | Target | Verification |
|----|-------------|--------|--------------|
| RL7.1 | Minor upgrade zero-downtime | Rolling update; no admission interruption | Upgrade test |
| RL7.2 | CRD conversion | Previous minor supported | Conversion webhook test |
| RL7.3 | Post-upgrade smoke check | Admission works; audit chain intact | CI smoke test |
| RL7.4 | Rollback | < 5min rollback to previous version | Rollback test |

---

## RL8 — Configuration Reliability

| ID | Requirement | Behavior |
|----|-------------|----------|
| RL8.1 | Config change rollout | Controller applies; webhook reloads gracefully |
| RL8.2 | Invalid config rejected | Validating webhook on OperatorConfig |
| RL8.3 | Last-known-good fallback | On config reload failure, continue with previous |
| RL8.4 | Feature flags | Per-component enable/disable without restart |

---

## SLO Summary

| SLI | SLO | Measurement Window | Alert Threshold |
|-----|-----|-------------------|-----------------|
| Webhook availability | 99.95% | 30 days | < 99.9% for 5min |
| Admission latency P99 | ≤ 200ms | 5 min | > 500ms for 5min |
| Audit write success rate | 99.99% | 1 hour | < 99.9% for 10min |
| Policy cache hit rate | 99.9% | 5 min | < 99% for 5min |
| SPI evaluator health | 100% healthy | Continuous | Any unhealthy > 30s |
| Audit chain integrity | 100% | Continuous | Any gap detected |

---

## Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  reliability:
    webhook:
      replicas: 2
      maxSurge: 1
      maxUnavailable: 0
    auditWriter:
      bufferSize: 100000
      flushIntervalSeconds: 5
      maxRetryAttempts: 3
      retryBackoffSeconds: 2
    cache:
      rebuildOnStartup: true
      fullResyncIntervalMinutes: 10
    healthChecks:
      spiIntervalSeconds: 30
      webhookIntervalSeconds: 10
      auditChainIntervalSeconds: 60
    disasterRecovery:
      etcdBackupEnabled: true
      backupIntervalHours: 6
      retentionDays: 30
```