# U5 SecurityPolicyEngine — Performance Requirements

Derived from inception NFRs: NFR2, NFR3, NFR5, NFR10, NFR12.

**Consumes:** [[functional-spec]], [[rules]], [[requirements]] (per NFR Requirements stage inputs)

---

## PR1 — Admission Latency

| ID | Requirement | Target | Measurement |
|----|-------------|--------|-------------|
| PR1.1 | Validating webhook P99 latency (excluding SPI evaluation) | ≤ 50ms | Load test: 1000 req/s, 10k policies |
| PR1.2 | Validating webhook P99 latency (including built-in SPI evaluation) | ≤ 200ms | Load test: 1000 req/s, 10k policies |
| PR1.3 | Validating webhook P99 latency (including external SPI evaluation) | ≤ 500ms | Load test: 100 req/s, external adapter |
| PR1.4 | Mutating webhook P99 latency (Warn mode annotation) | ≤ 10ms | Load test: 500 req/s |
| PR1.5 | Maximum webhook timeout (Kubernetes enforced) | 10s | Configured in AdmissionWebhookRegistration |

**Budget Breakdown (10s webhook timeout):**
- Webhook overhead (deserialization, response): ~5ms
- Policy cache lookup: ~2ms
- Built-in evaluator (PodSecurity, RegistryAllowlist): ~10-50ms
- ImageProvenance evaluator (cosign verify): ~100-300ms
- External SPI adapter (HTTP): ~200-400ms
- AuditWriter local buffer write: ~1ms
- **Total reserve for SPI timeouts:** 30s cumulative per policy chain (BR2.5), but webhook fails at 10s — see PR1.6

| ID | Requirement | Resolution |
|----|-------------|------------|
| PR1.6 | Webhook timeout (10s) < cumulative SPI timeout budget (30s) | **Resolution:** Webhook timeout governs total admission; SPI timeout per policy (default 5s, max 30s) must complete within webhook timeout. If cumulative SPI time exceeds 10s, evaluation short-circuits with DENY per fail-closed (BR2.1). Documented in OperatorConfig: `securityPolicyEngine.evaluation.maxTotalTimeoutSeconds: 10` |

---

## PR2 — Throughput

| ID | Requirement | Target | Notes |
|----|-------------|--------|-------|
| PR2.1 | Sustained admission throughput | ≥ 5000 req/s (2 replicas) | Horizontal scaling via HPA |
| PR2.2 | Burst admission throughput | ≥ 10000 req/s (30s) | Local buffer absorbs burst |
| PR2.3 | Policy evaluation throughput (built-in) | ≥ 20000 eval/s | In-memory, no I/O |
| PR2.4 | Policy evaluation throughput (external SPI) | ≥ 500 eval/s | Network-bound |

---

## PR3 — Resource Utilization

| ID | Requirement | Target | Source |
|----|-------------|--------|--------|
| PR3.1 | Webhook pod CPU idle | ≤ 100m CPU | NFR10.2 |
| PR3.2 | Webhook pod memory idle | ≤ 256Mi | NFR10.2 |
| PR3.3 | Webhook pod CPU under load (5k req/s) | ≤ 500m CPU | NFR10.2 |
| PR3.4 | Webhook pod memory under load | ≤ 512Mi | NFR10.2 |
| PR3.5 | AuditWriter sidecar CPU | ≤ 50m CPU | NFR10.2 |
| PR3.6 | AuditWriter sidecar memory | ≤ 128Mi | NFR10.2 |
| PR3.7 | Controller CPU | ≤ 250m CPU | NFR10.2 |
| PR3.8 | Controller memory | ≤ 512Mi | NFR10.2 |

---

## PR4 — Cache Performance

| ID | Requirement | Target | Notes |
|----|-------------|--------|-------|
| PR4.1 | Policy cache hit rate | ≥ 99.9% | TTL 10s, invalidated on CRUD |
| PR4.2 | Cache lookup latency P99 | ≤ 2ms | In-memory LRU |
| PR4.3 | Cache invalidation propagation | ≤ 100ms | Per-replica in-memory LRU; invalidation broadcast via Kubernetes `Watch` on SecurityPolicy CRD (cross-replica) + in-process `sync.Cond` |

---

## PR5 — Audit Write Performance

| ID | Requirement | Target | Notes |
|----|-------------|--------|-------|
| PR5.1 | AuditAnchor CREATE latency P99 | ≤ 50ms | Kubernetes API call |
| PR5.2 | Local buffer flush throughput | ≥ 10000 writes/s | Batch writes on recovery |
| PR5.3 | Buffer capacity | 100000 entries | ~20s at 5000 req/s sustained; ~33min at 300 req/s |

---

## PR6 — Startup & Readiness

| ID | Requirement | Target | Notes |
|----|-------------|--------|-------|
| PR6.1 | Webhook pod ready after start | ≤ 30s | Cache warm, SPI health checks |
| PR6.2 | Controller ready after start | ≤ 10s | CRD watchers established |
| PR6.3 | First policy evaluation after deploy | ≤ 5s | Cache populated from CRD list |

---

## Benchmark & Validation

| Test | Method | Pass Criteria |
|------|--------|---------------|
| Load test | k6/Gatling, 5k req/s, 10min | P99 ≤ 200ms, error rate = 0 |
| Spike test | 10k req/s burst 30s | No OOM, buffer absorbs |
| Soak test | 1k req/s, 4h | No memory leak, stable latency |
| Chaos test | Kill webhook pod, API server partition | Fail-closed, buffer recovers |

---

## Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  evaluation:
    defaultTimeoutSeconds: 5       # per-policy timeout
    maxTimeoutSeconds: 30          # per-policy hard limit
    maxTotalTimeoutSeconds: 10     # webhook total budget (PR1.6)
    cacheTTLSeconds: 10            # PR4.1
  webhook:
    replicas: 2                    # HA minimum
    timeoutSeconds: 10             # K8s enforced (PR1.5)
  auditWriter:
    bufferSize: 100000             # PR5.3
    flushTimeoutSeconds: 30        # PR5.3
```