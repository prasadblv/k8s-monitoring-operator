# U5 SecurityPolicyEngine — NFR Design Questions

This document captures design questions for the NFR Design stage. Answer each question by editing this file and replacing `[Answer]:` with your choice.

---

## Question 1: Circuit Breaker for External SPI Adapters

**Context:** External SPI adapters (OPA Gatekeeper, Kyverno) are called via HTTP. When an adapter is unhealthy, we fail-closed per policy. Should we add a circuit breaker pattern to prevent cascading failures and allow faster recovery detection?

**Options:**
- A. **Yes, circuit breaker** — Track failures per adapter; trip after 5 consecutive failures; half-open after 30s; fail-closed while open
- B. **No, rely on health checks** — Current 30s health check interval is sufficient; circuit breaker adds complexity
- C. **Per-policy circuit breaker** — Each policy using external adapter has its own circuit breaker state

**Default:** A (circuit breaker with fail-closed when open)

[Answer]: A

---

## Question 2: Retry Policy for AuditAnchor Writes

**Context:** AuditWriter sidecar writes to `AuditAnchor` CRD via Kubernetes API. On transient failures (API server latency, conflict), what retry strategy should we use?

**Options:**
- A. **Exponential backoff with jitter** — 100ms, 200ms, 400ms, 800ms, 1.6s (max 5 retries); jitter ±25%
- B. **Fixed interval** — 500ms fixed, max 5 retries
- C. **No retry, immediate DENY** — Per BR9.2, any audit write failure → DENY; no retry

**Default:** A (exponential backoff with jitter, max 5 retries, then DENY)

[Answer]: A

---

## Question 3: Cache Invalidation Broadcast Mechanism

**Context:** Policy cache invalidation must propagate across all webhook replicas within 100ms (PR4.3). We use Kubernetes `Watch` on SecurityPolicy CRD + in-process `sync.Cond`. Is this sufficient, or do we need a dedicated pub/sub?

**Options:**
- A. **K8s Watch + sync.Cond (current)** — Watch events trigger local invalidation; sync.Cond broadcasts to in-process goroutines
- B. **Redis pub/sub** — Dedicated Redis for cross-replica cache invalidation
- C. **In-memory gossip** — HashiCorp memberlist-style gossip between replicas

**Default:** A (K8s Watch + sync.Cond; simpler, no extra infrastructure)

[Answer]: A

---

## Question 4: SPI Evaluation Parallelism

**Context:** Multiple policies may route to the same SPI evaluator. Should we parallelize evaluations for independent policies, or serialize to avoid overwhelming external adapters?

**Options:**
- A. **Parallel with semaphore** — Semaphore limits concurrent evaluations per evaluator (default 10); independent policies run in parallel
- B. **Serial per evaluator** — FIFO queue per evaluator; one at a time
- C. **Parallel unbounded** — No limit; let adapter handle concurrency

**Default:** A (parallel with configurable semaphore per evaluator)

[Answer]: A

---

## Question 5: Metrics Cardinality for Per-Tenant Observability

**Context:** We emit metrics with `tenant_scope` label. With 1000 tenants, this creates 1000x metric series. How to balance observability with cardinality?

**Options:**
- A. **Full cardinality** — Keep `tenant_scope` label on all metrics; accept cardinality cost
- B. **Aggregated + sampled** — Global metrics without tenant label; per-tenant metrics only for top 10 tenants by volume
- C. **Two-tier** — Core metrics (latency, error rate) per tenant; detailed metrics (decision breakdown) only on demand via API

**Default:** C (two-tier: core per-tenant, detailed on-demand)

[Answer]: C

---

## Question 6: Audit Chain Sharding Strategy

**Context:** `AuditAnchor` chain is single writer per (tenantId, clusterId) for monotonic sequence. With high throughput, should we shard the chain?

**Options:**
- A. **No sharding** — Single chain per tenant/cluster; sequence guarantees ordering; current 100k buffer handles bursts
- B. **Time-based sharding** — New chain per day; sequence resets daily; correlation via timestamp
- C. **Namespace sharding** — Chain per namespace within tenant; requires cross-shard queries

**Default:** A (no sharding; single chain with 100k buffer)

[Answer]: A

---

## Question 7: Distributed Tracing Sampling Rate

**Context:** OB3 specifies 100% error sampling, 10% success. Should we adjust for admission webhook which is latency-sensitive?

**Options:**
- A. **Current (100% error, 10% success)** — Full error visibility; low overhead
- B. **Adaptive** — 100% error; success rate scales with throughput (1% at 5k req/s, 10% at 500 req/s)
- C. **Head-based fixed** — 5% all; lower overhead at high throughput

**Default:** A (current rates; OTel collector handles overhead)

[Answer]: A

---

## Question 8: Configuration Reload Strategy

**Context:** When `OperatorConfig` changes (timeouts, buffer sizes, SPI health interval), how should running components pick up changes?

**Options:**
- A. **Watch + hot reload** — Controller watches ConfigMap; broadcasts changes via in-memory channel; components apply without restart
- B. **Rolling restart** — Config change triggers Deployment rollout; zero-downtime via maxSurge/maxUnavailable
- C. **Hybrid** — Hot reload for timeouts/buffer sizes; restart for structural changes (replicas, TLS config)

**Default:** C (hybrid: hot reload for tunables, rolling restart for structural)

[Answer]: C

---

## Question 9: External Adapter Timeout vs Webhook Timeout

**Context:** PR1.6 defines `maxTotalTimeoutSeconds: 10` (webhook hard limit). External SPI adapter timeout per policy is up to 30s. How to enforce the webhook timeout?

**Options:**
- A. **Context with deadline** — Webhook creates `context.WithTimeout(10s)`; passes to evaluation pipeline; all SPI calls inherit deadline
- B. **Per-policy timeout capped at 10s** — Config validation rejects `maxTimeoutSeconds > 10` for external adapters
- C. **Separate budgets** — Webhook timeout (10s) for total; per-policy timeout (30s) for SPI; webhook kills at 10s

**Default:** A (context deadline propagates to all downstream calls)

[Answer]: A

---

## Question 10: Alerting for Security Policy Violations

**Context:** OB5.1/5.2 define infrastructure alerts. Should we also alert on security policy violation patterns (e.g., spike in DENY decisions)?

**Options:**
- A. **Yes, security alerts** — Alert on DENY rate > threshold (e.g., 50% in 5min); potential attack or misconfig
- B. **No, only infra alerts** — Security violations are expected; dashboard/CLI for investigation
- C. **Per-tenant alerts** — Tenant-specific DENY rate alerts; tenant admin configures threshold

**Default:** A (global DENY rate spike alert; per-tenant via dashboard)

[Answer]: A

---

## Summary of Answers

| Question | Answer | Decision |
|----------|--------|----------|
| 1. Circuit Breaker for SPI | A | Circuit breaker with fail-closed when open |
| 2. Retry Policy for Audit | A | Exponential backoff with jitter, max 5 retries |
| 3. Cache Invalidation | A | K8s Watch + sync.Cond |
| 4. SPI Parallelism | A | Parallel with semaphore per evaluator |
| 5. Metrics Cardinality | C | Two-tier: core per-tenant, detailed on-demand |
| 6. Audit Chain Sharding | A | No sharding |
| 7. Tracing Sampling | A | 100% error, 10% success |
| 8. Config Reload | C | Hybrid: hot reload for tunables, restart for structural |
| 9. Timeout Enforcement | A | Context deadline propagates |
| 10. Security Violation Alerts | A | Global DENY rate spike alert |

---

**Next Steps:** After reviewing answers, proceed to generate NFR Design artifacts.