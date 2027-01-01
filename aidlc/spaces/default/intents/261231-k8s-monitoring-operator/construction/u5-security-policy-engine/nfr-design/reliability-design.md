# U5 SecurityPolicyEngine — Reliability Design

Derived from NFR Requirements: RL1-RL8, NFR2.1-NFR2.5, NFR3.1, NFR12.

**Consumes:** [[reliability-requirements]], [[performance-requirements]], [[security-requirements]], [[observability-requirements]], [[tech-stack-decisions]], [[functional-spec]], [[contract-summary]]

---

## RLD1 — Availability Architecture (RL1, NFR2.1, NFR2.4)

### RLD1.1 — High Availability Design

```
┌─────────────────────────────────────────────────────────────────────────┐
│                         AVAILABILITY LAYERS                              │
├─────────────────────────────────────────────────────────────────────────┤
│                                                                         │
│  LAYER 1: INFRASTRUCTURE                                               │
│  ├─ Multi-AZ Deployment (topologySpreadConstraints)                   │
│  ├─ 2+ Webhook Replicas (HPA: 2–10)                                   │
│  ├─ Leader-Elected Controller (1 active, standby ready)               │
│  └─ AuditWriter Sidecar per Webhook Pod (no single writer)            │
│                                                                         │
│  LAYER 2: ADMISSION PATH                                               │
│  ├─ K8s ValidatingWebhookConfiguration (failurePolicy: Fail)          │
│  ├─ 2+ Webhook Endpoints (Load Balanced by K8s Service)               │
│  ├─ Local Buffer (100k entries, 20s at 5k req/s)                      │
│  └─ Fail-Closed on ALL Failures (NFR2.4, NFR3.1)                      │
│                                                                         │
│  LAYER 3: STATE & STORAGE                                              │
│  ├─ Policy Cache: Per-replica, rebuilt from CRD on startup            │
│  ├─ AuditAnchor Chain: etcd (K8s native, HA by design)                │
│  ├─ SPI Health: 30s interval; unhealthy → fail-closed                 │
│  └─ Config: ConfigMap watch; hot reload for tunables                  │
│                                                                         │
└─────────────────────────────────────────────────────────────────────────┘
```

### RLD1.2 — Availability Targets (RL1.1, RL1.2, NFR2.1)

| Component | Target | Measurement |
|-----------|--------|-------------|
| Control-plane monthly | ≥ 99.9% | SLO dashboard |
| Admission webhook | ≥ 99.95% | Higher than control-plane |
| Audit write success | ≥ 99.99% | Prometheus metric |
| SPI evaluator health | 100% healthy | Continuous |

---

## RLD2 — Fault Tolerance Patterns (RL2, NFR2.2, NFR2.4)

### RLD2.1 — Circuit Breaker for External SPI (Answer Q1)

```go
type CircuitBreaker struct {
    mu               sync.Mutex
    failures         int
    lastFailure      time.Time
    state            State // Closed | Open | HalfOpen
    threshold        int    // 5 consecutive failures
    timeout          time.Duration // 30s
    halfOpenRequests int
}

func (cb *CircuitBreaker) Execute(ctx context.Context, fn func() error) error {
    cb.mu.Lock()
    if cb.state == Open {
        if time.Since(cb.lastFailure) > cb.timeout {
            cb.state = HalfOpen
            cb.halfOpenRequests = 0
        } else {
            cb.mu.Unlock()
            return ErrCircuitOpen // → fail-closed DENY
        }
    }
    cb.mu.Unlock()
    
    err := fn()
    
    cb.mu.Lock()
    defer cb.mu.Unlock()
    
    if err != nil {
        cb.failures++
        cb.lastFailure = time.Now()
        if cb.failures >= cb.threshold {
            cb.state = Open
        }
        return err
    }
    
    // Success
    if cb.state == HalfOpen {
        cb.halfOpenRequests++
        if cb.halfOpenRequests >= 3 {
            cb.state = Closed
            cb.failures = 0
        }
    } else {
        cb.failures = 0
    }
    return nil
}
```

**Behavior:**
- **Closed** (normal): Requests pass through; failures counted
- **Open** (tripped): All requests fail immediately → fail-closed DENY
- **Half-Open** (testing): Limited requests allowed; 3 successes → Closed

### RLD2.2 — Retry with Exponential Backoff (Answer Q2)

```go
type RetryConfig struct {
    MaxRetries      int           // 5
    BaseDelay       time.Duration // 100ms
    MaxDelay        time.Duration // 1.6s
    Jitter          float64       // ±25%
}

func (r *RetryConfig) Execute(ctx context.Context, fn func() error) error {
    var lastErr error
    for attempt := 0; attempt <= r.MaxRetries; attempt++ {
        err := fn()
        if err == nil {
            return nil
        }
        lastErr = err
        
        if attempt == r.MaxRetries {
            break
        }
        
        // Exponential backoff with jitter
        delay := r.BaseDelay * time.Duration(1<<attempt)
        if delay > r.MaxDelay {
            delay = r.MaxDelay
        }
        jitter := delay * time.Duration(rand.Float64()*r.Jitter*2 - r.Jitter)
        select {
        case <-time.After(delay + jitter):
        case <-ctx.Done():
            return ctx.Err()
        }
    }
    return lastErr
}
```

**Applied to:** AuditAnchor writes (5 retries, then DENY per BR9.2).

### RLD2.3 — Failure Domain Isolation (RL2.1-RL2.8)

| Failure | Isolation Mechanism | User Impact |
|---------|---------------------|-------------|
| Single pod failure | Other replicas absorb; HPA replaces | None |
| AZ failure | Multi-AZ spread; surviving AZ serves | None |
| API server unavailable | Local buffer (100k, 20s); DENY after 30s | Temporary DENY |
| etcd write failure | Retry with backoff; DENY after 30s | Temporary DENY |
| External SPI down | Circuit breaker trips; fail-closed per policy | Policy-specific DENY |
| AuditWriter crash | Webhook continues; local buffer in handler | Buffered DENY if full |
| Policy cache corruption | Full rebuild from CRD on restart | Brief unavailability |
| TrustedRootRefs missing | HealthCheck fails → fail-closed | Policy-specific DENY |

---

## RLD3 — Graceful Degradation (RL3, NFR2.3)

### RLD3.1 — Degradation Matrix

| Component Failure | Degradation Mode | Security Impact |
|-------------------|------------------|-----------------|
| LLM/RAG unavailable | AI features disabled; status=Degraded | None (AI is additive) |
| eBPF profiling unavailable | Profiling unavailable; fallback to OTel SDK | No profiling data |
| External monitoring stack | Operator-managed stack or attach error | No external metrics |
| Kafka unavailable | Local buffer; audit chain continues | Delayed ComplianceMapper sync |
| SPI evaluator unhealthy | Circuit breaker trips; fail-closed per policy | Policy-specific DENY |

### RLD3.2 — Feature Flags for Degradation

```go
type FeatureFlags struct {
    AIEnabled           bool `json:"aiEnabled"`
    EBPFProfiling       bool `json:"ebpfProfiling"`
    ExternalStackAttach bool `json:"externalStackAttach"`
    KafkaEnabled        bool `json:"kafkaEnabled"`
    SPIEnabled          bool `json:"spiEnabled"` // Built-in always enabled
}

// Evaluated at webhook startup; per-tenant override via ConfigMap
```

---

## RLD4 — Data Durability (RL4, NFR2.2, NFR4.3, NFR9.2)

### RLD4.1 — AuditAnchor Durability (RL4.1, RL4.3)

```go
type AuditAnchor struct {
    DecisionUID string `json:"decisionUid"`
    PrevHash    string `json:"prevHash"`    // SHA-256(prev.PayloadHash + prev.PrevHash)
    PayloadHash string `json:"payloadHash"` // SHA-256(PolicyDecision JSON)
    TenantID    string `json:"tenantId"`
    ClusterID   string `json:"clusterId"`
    Sequence    int64  `json:"sequence"`    // Monotonic per (tenantId, clusterId)
    Timestamp   metav1.Time `json:"timestamp"`
}
```

**Tamper Evidence:**
- Chain verified on read: `SHA256(prev.PayloadHash + prev.PrevHash) == current.PrevHash`
- Validating webhook rejects UPDATE/DELETE on AuditAnchor
- Genesis anchor: `PrevHash = ""`

### RLD4.2 — PolicyDecision No-Loss (RL4.2)

```
Admission Decision
       │
       ▼
┌──────────────────┐
│ Webhook Handler  │  (in-process)
│ Shared Buffer    │  Memory-mapped file on shared volume
│ (mmap + ring)    │  100k entries ~20s at 5k req/s
└────────┬─────────┘
         │
         ▼
┌──────────────────┐
│ AuditWriter      │  Separate goroutine (sidecar)
│ Batch Flush      │  100 entries / 10ms
└────────┬─────────┘
         │
         ▼
┌──────────────────┐
│ K8s API (etcd)   │  AuditAnchor CREATE
│ Optimistic       │  resourceVersion for concurrency
│ Concurrency      │  Retry 5x with backoff
└──────────────────┘
```

**Shared Volume Design (Addresses Audit Data Loss):**
- Both webhook container and AuditWriter sidecar mount `emptyDir` volume at `/var/audit-buffer`
- Webhook handler writes decisions to memory-mapped ring buffer on shared volume
- AuditWriter sidecar reads from same memory-mapped file
- Buffer survives container restarts (only lost on pod eviction/deletion)
- On pod restart: AuditWriter reads existing buffer and flushes before accepting new writes

**Failure Modes:**
- Webhook crash before buffer write: Decision lost (acceptable; admission already responded)
- AuditWriter crash: Buffer persists on shared volume; new sidecar flushes on restart
- Pod crash/eviction: Buffer lost (acceptable; admission already responded with ALLOW/DENY)
- etcd unavailable: Retry 5x (100ms, 200ms, 400ms, 800ms, 1.6s + jitter); then DENY

### RLD4.2.1 — Multi-Writer Sequence Coordination (Addresses Critical Gap)

With 10 webhook replicas each running an AuditWriter sidecar, we need **distributed sequence coordination** to maintain strict monotonic `sequence` per (tenantId, clusterId):

```go
type SequenceCoordinator struct {
    client     kubernetes.Interface
    lockName   string // "audit-anchor-sequence-<tenantId>-<clusterId>"
    leaseDuration time.Duration // 15s
}

func (sc *SequenceCoordinator) ReserveSequence(ctx context.Context, count int) (int64, error) {
    // 1. Acquire leader election lock for this tenant/cluster
    lock := resourcelock.NewLeaseLock(
        "", "monitoring-system", sc.lockName, sc.client.CoordinationV1(), sc.client.CoreV1(),
        resourcelock.ResourceLockConfig{Identity: sc.podName},
    )
    
    // 2. Try to become leader (or renew lease)
    ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
    defer cancel()
    
    if err := lock.Acquire(ctx); err != nil {
        return 0, fmt.Errorf("failed to acquire sequence lock: %w", err)
    }
    defer lock.Release(context.Background())
    
    // 3. Read current max sequence from AuditAnchor chain
    maxSeq, err := sc.getMaxSequence(ctx)
    if err != nil {
        return 0, err
    }
    
    // 4. Reserve range [maxSeq+1, maxSeq+count]
    if err := sc.reserveRange(ctx, maxSeq+1, maxSeq+int64(count)); err != nil {
        return 0, err
    }
    
    return maxSeq + 1, nil
}
```

**Coordination Strategy:**
- **Per (tenantId, clusterId)** lease lock in `monitoring-system` namespace
- **Leader election** via `coordination.k8s.io/v1` Lease (15s TTL, 5s renew)
- **Sequence reservation** in blocks of 1000 to reduce lock contention
- **Fallback**: If lock acquisition fails, DENY admission (fail-closed)

**Alternative (Simpler): Atomic Counter in etcd**
```go
// Use etcd's atomic compare-and-swap on a dedicated key
key := fmt.Sprintf("/audit/sequence/%s/%s", tenantId, clusterId)
for {
    resp, err := etcdClient.Txn(ctx).If(
        v3.Compare(v3.Version(key), ">", 0),
    ).Then(
        v3.OpGet(key),
    ).Else(
        v3.OpPut(key, "0"),
    ).Commit()
    // ... increment and return
}
```

**Recommendation:** Lease-based leader election (K8s native, no external deps).

### RLD4.3 — Retention & Erasure (RL4.4, RL4.5, NFR9.2, NFR9.3)

```go
type RetentionConfig struct {
    DefaultDays     int                    // 90
    PerTenant       map[string]int         // tenantId → days
    CompactionSchedule string              // "0 2 * * *" (daily 2AM)
}

func (rc *RetentionConfig) GetRetention(tenantID string) int {
    if days, ok := rc.PerTenant[tenantID]; ok {
        return days
    }
    return rc.DefaultDays
}

// Compaction job (daily) — MARKER-BASED (preserves hash chain):
// 1. For each tenant/cluster, find anchors older than retention
// 2. Mark anchors as `compacted: true` with `compactedAt` timestamp
// 3. DO NOT delete; preserve ALL anchors and their hash chain
// 4. Query layer filters out compacted anchors by default
// 5. Physical deletion only after 30-day grace period (allows verification)
// 6. Update tenant's retention config with last compaction timestamp
```

**Right to Erasure (GDPR/CCPA):**
- Tenant deletion API → purges AuditAnchor chain for tenant
- Kafka PolicyDecision records → purge tenant's partition
- Decision record of erasure itself preserved (audit trail)

---

## RLD5 — Disaster Recovery (RL5, NFR12)

### RLD5.1 — Backup/Restore

| Asset | Backup Method | RPO | RTO |
|-------|---------------|-----|-----|
| AuditAnchor chain | etcd snapshot (velero/etcdctl) | < 5 min | < 30 min |
| SecurityPolicy CRs | etcd snapshot / velero | < 5 min | < 30 min |
| ConfigMaps/Secrets | velero | < 5 min | < 30 min |
| SPI Evaluator CRDs | etcd snapshot | < 5 min | < 30 min |

**Automated:** Velero scheduled backups every 6 hours; retained 30 days.

### RLD5.2 — Upgrade Reliability (RL7, NFR12)

| Upgrade Aspect | Strategy |
|----------------|----------|
| Minor upgrade | Rolling update (maxSurge=1, maxUnavailable=0); zero-downtime |
| CRD conversion | v1alpha1 → v1beta1 via conversion webhook; previous minor supported |
| Post-upgrade smoke | Admission test + audit chain verification in CI |
| Rollback | `kubectl rollout undo`; < 5 min; data preserved |

---

## RLD6 — Self-Healing (RL6)

### RLD6.1 — Automated Recovery

| Trigger | Action |
|---------|--------|
| Controller restart | Reconcile loop rebuilds cache from CRD; re-registers webhooks |
| Webhook pod crash | HPA replaces; AuditWriter sidecar restarts with pod |
| SPI evaluator panic | Panic recovery → fail-closed; HealthCheck excludes evaluator |
| ConfigMap drift | Informer resync (30s) corrects cache |
| Audit chain gap | Sequence gap detected → alert + reconciliation job |

### RLD6.2 — Audit Chain Gap Detection

```go
func (aw *AuditWriter) detectGaps(ctx context.Context) {
    ticker := time.NewTicker(60 * time.Second)
    for range ticker.C {
        // Query latest anchor per tenant/cluster
        // Check sequence continuity
        // If gap > 1: fire alert; launch reconciliation
    }
}
```

---

## RLD7 — Configuration Reliability (RL8)

### RLD7.1 — Hot Reload vs Rolling Restart (Answer Q8)

| Config Change | Strategy |
|---------------|----------|
| Timeouts, buffer sizes, SPI interval | Hot reload (in-memory channel broadcast) |
| TLS config, CA bundles | Rolling restart (cert-manager handles) |
| Replica count, resource limits | Rolling restart (HPA/Deployment) |
| Feature flags | Hot reload |
| SPI evaluator registration | CRD watch (hot) |

### RLD7.2 — Last-Known-Good Fallback

```go
type ConfigManager struct {
    current   *OperatorConfig
    lastGood  *OperatorConfig
    mu        sync.RWMutex
}

func (cm *ConfigManager) Reload(newCfg *OperatorConfig) error {
    // Validate
    if err := cm.validate(newCfg); err != nil {
        return err
    }
    
    // Apply
    cm.mu.Lock()
    cm.lastGood = cm.current
    cm.current = newCfg
    cm.mu.Unlock()
    
    // Broadcast to components
    cm.broadcast(newCfg)
    return nil
}

func (cm *ConfigManager) OnFailure() {
    cm.mu.Lock()
    defer cm.mu.Unlock()
    if cm.lastGood != nil {
        cm.current = cm.lastGood
        cm.broadcast(cm.lastGood)
    }
}
```

---

## RLD8 — SLO & Alerting Summary

| SLI | SLO | Window | Alert |
|-----|-----|--------|-------|
| Webhook availability | 99.95% | 30 days | < 99.9% for 5min |
| Admission latency P99 | ≤ 200ms | 5 min | > 500ms for 5min |
| Audit write success | 99.99% | 1 hour | < 99.9% for 10min |
| Policy cache hit rate | 99.9% | 5 min | < 99% for 5min |
| SPI evaluator health | 100% | Continuous | Any unhealthy > 30s |
| Audit chain integrity | 100% | Continuous | Any gap detected |

---

## RLD9 — Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  reliability:
    webhook:
      replicas: 2
      maxSurge: 1
      maxUnavailable: 0
      topologySpread:
        maxSkew: 1
        topologyKey: topology.kubernetes.io/zone
    circuitBreaker:
      enabled: true
      failureThreshold: 5
      timeoutSeconds: 30
      halfOpenRequests: 3
    retry:
      maxAttempts: 5
      baseDelayMs: 100
      maxDelayMs: 1600
      jitter: 0.25
    auditWriter:
      bufferSize: 100000
      batchSize: 100
      flushIntervalMs: 10
      maxRetries: 5
      baseBackoffMs: 100
      maxBackoffMs: 1600
      jitter: 0.25
    cache:
      rebuildOnStartup: true
      fullResyncIntervalMinutes: 10
    healthChecks:
      spiIntervalSeconds: 10
      webhookIntervalSeconds: 10
      auditChainIntervalSeconds: 60
    disasterRecovery:
      etcdBackupEnabled: true
      backupIntervalHours: 6
      retentionDays: 30
    featureFlags:
      # Feature flags control graceful degradation of optional capabilities (NFR2.3)
      # Each flag can be toggled via OperatorConfig without restart (hot reload)
      aiEnabled: true                    # AI/RAG features (U10); if false, chatbot/analysis disabled
      ebpfProfiling: true                # eBPF profiling (U11); if false, fallback to OTel SDK
      externalStackAttach: true          # Attach to external monitoring stack; if false, use operator-managed
      kafkaEnabled: true                 # Kafka async messaging; if false, use local buffer only
      spiEnabled: true                   # SPI evaluators; built-in always enabled, this controls external adapters
```

---

## RLD10 — Traceability

| Requirement | Design Solution |
|-------------|-----------------|
| RL1.1-RL1.4 | Multi-AZ, 2+ replicas, leader-elected controller, fail-closed |
| RL2.1-RL2.8 | Circuit breaker; exponential backoff; local buffers; multi-AZ |
| RL3 | Feature flags; degradation matrix |
| RL4.1-RL4.5 | AuditAnchor chain (SHA-256); local buffer; retention; erasure API |
| RL5.1-RL5.4 | Velero backups; rolling upgrade; conversion webhook; rollback |
| RL6.1-RL6.2 | Auto-recovery on restart; gap detection |
| RL7.1-RL7.4 | Hot reload for tunables; rolling restart for structural; fallback |
| RL8.1-RL8.4 | SLO dashboard; critical/warning alerts |
| NFR2.1 | 99.9% control-plane availability |
| NFR2.2 | No telemetry loss; durable buffering |
| NFR2.3 | Graceful degradation of optional features |
| NFR2.4 | No SPOF; admission fail-closed |
| NFR2.5 | Health/error metrics per component |
| NFR3.1 | Fail-closed gate (circuit breaker + local buffer) |
| NFR12.1 | Zero-downtime rolling upgrade |
| NFR12.2 | CRD conversion webhook |
| NFR12.3 | Post-upgrade smoke test in CI |