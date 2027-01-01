# U5 SecurityPolicyEngine — Scalability Requirements

Derived from inception NFRs: NFR5 (primary), NFR2, NFR10.

**Consumes:** [[functional-spec]], [[rules]], [[requirements]] (per NFR Requirements stage inputs)

---

## SCL1 — Horizontal Scaling

| ID | Requirement | Target | Mechanism |
|----|-------------|--------|-----------|
| SCL1.1 | Webhook replicas | 2–10 (HPA) | CPU > 70% → scale up; < 30% → scale down |
| SCL1.2 | Controller replicas | 1 (leader-elected) | Leader election via configmap/lease |
| SCL1.3 | AuditWriter sidecar | 1 per webhook pod | Co-located, scales with webhook |
| SCL1.4 | SPI evaluator processes | In-process (built-in) | External adapters: separate deployment |
| SCL1.5 | Policy cache | Per-replica in-memory | Broadcast invalidation on CRUD |

---

## SCL2 — Load Capacity

| ID | Requirement | Target | Notes |
|----|-------------|--------|-------|
| SCL2.1 | Policies per cluster | ≤ 10,000 | 10k policies, cache fit in memory |
| SCL2.2 | Policies per tenant | ≤ 1,000 | Tenant isolation |
| SCL2.3 | Admission throughput | ≥ 5,000 req/s (2 replicas) | Linear scaling with replicas |
| SCL2.4 | Concurrent evaluations | ≤ 1,000 | Semaphore-limited |
| SCL2.5 | Audit chain writes | ≥ 10,000 writes/s | Batched, async |

---

## SCL3 — Data Growth

| ID | Requirement | Target | Notes |
|----|-------------|--------|-------|
| SCL3.1 | AuditAnchor chain size | Unbounded (etcd) | Compaction via TTL |
| SCL3.2 | PolicyDecision retention | 90 days default | Configurable per tenant |
| SCL3.3 | TrustedRootRefs ConfigMaps | ≤ 100 ConfigMaps | Per-cluster |
| SCL3.4 | SPI evaluator registry | ≤ 50 evaluators | Built-in + external |

---

## SCL4 — Multi-Tenant Isolation (NFR5.2)

| ID | Requirement | Target | Verification |
|----|-------------|--------|--------------|
| SCL4.1 | Noisy neighbor prevention | Per-tenant policy eval budget | Priority + timeout per tenant |
| SCL4.2 | Tenant policy limit | ≤ 1,000 policies/tenant | Webhook validation |
| SCL4.3 | Cross-tenant eval isolation | Zero cross-tenant leakage | CI tenant-isolation suite |
| SCL4.4 | Per-tenant audit query | Filtered by tenantId | Contract 11 |

---

## SCL5 — Pluggable Backends (NFR5.3)

| ID | Requirement | Target | Verification |
|----|-------------|--------|--------------|
| SCL5.1 | SPI evaluator swap | No webhook restart | CRD-based registration |
| SCL5.2 | Streaming adapter swap | No API change | Contract 3/4 abstraction |
| SCL5.3 | Batch backend swap | Config only | U4 OTelPipeline contract (C3-A3 equivalent) |

---

## SCL6 — Capacity Planning

| Metric | Baseline (2 replicas) | At 10 replicas | Scaling Trigger |
|--------|----------------------|----------------|-----------------|
| CPU/pod | 100m | 100m | HPA > 70% |
| Memory/pod | 256Mi | 256Mi | HPA > 80% |
| Policies cached | 10k | 10k (per pod) | N/A |
| Throughput | 5k req/s | 25k req/s | Linear |
| Audit writes | 10k/s | 50k/s | Batched |

---

## SCL7 — Failure Domain Scaling

| Scenario | Behavior |
|----------|----------|
| Single pod failure | Other replicas absorb; HPA replaces |
| AZ failure | Multi-AZ deployment; surviving AZ absorbs |
| API server latency spike | Local buffer (30s); fail-closed if buffer full |
| etcd write latency | Local buffer; retry with backoff; DENY after 30s |
| External SPI adapter down | Health check fails → fail-closed per policy |

---

## Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  scaling:
    webhook:
      minReplicas: 2
      maxReplicas: 10
      targetCPUUtilization: 70
      targetMemoryUtilization: 80
    controller:
      replicas: 1
    auditWriter:
      bufferSize: 100000
      flushIntervalSeconds: 5
  limits:
    maxPoliciesPerCluster: 10000
    maxPoliciesPerTenant: 1000
    maxConcurrentEvaluations: 1000
    evaluationSemaphore: 1000
  cache:
    ttlSeconds: 10
    invalidationBroadcast: true
```