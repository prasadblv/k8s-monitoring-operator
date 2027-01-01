# U5 SecurityPolicyEngine — Performance Design

Derived from NFR Requirements: PR1-PR6, NFR1.4, NFR1.5, NFR10.2.

**Consumes:** [[performance-requirements]], [[scalability-requirements]], [[reliability-requirements]], [[tech-stack-decisions]], [[functional-spec]]

---

## PD1 — Latency Budget Architecture

### PD1.1 — Admission Webhook Latency Budget (10s total)

```
┌─────────────────────────────────────────────────────────────────┐
│                    Webhook Timeout: 10s                          │
├─────────────────────────────────────────────────────────────────┤
│  Deserialization & Validation     │ ~5ms                         │
│  Policy Cache Lookup              │ ~2ms                         │
│  Policy Priority Sort             │ ~1ms                         │
│  ┌─────────────────────────────┐  │                              │
│  │ Evaluation Pipeline         │  │ ← Context with 10s deadline  │
│  │  • Built-in evaluators      │  │    (PR1.1: ≤50ms excl SPI)   │
│  │  • External SPI (HTTP)      │  │    (PR1.2: ≤200ms incl SPI)  │
│  │  • ImageProvenance (cosign) │  │    (PR1.3: ≤500ms external)  │
│  └─────────────────────────────┘  │                              │
│  AuditWriter Local Buffer Write   │ ~1ms                         │
│  Response Serialization           │ ~2ms                         │
│  ────────────────────────────────  │                              │
│  Reserve for SPI timeouts         │ Up to 10s cumulative         │
└─────────────────────────────────────────────────────────────────┘
```

### PD1.2 — Context Deadline Propagation (Answer Q9)

```go
func (w *WebhookHandler) Admit(ctx context.Context, req *admissionv1.AdmissionReview) *admissionv1.AdmissionReview {
    // Create context with webhook deadline (10s from OperatorConfig)
    evalCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Evaluation.MaxTotalTimeoutSeconds)*time.Second)
    defer cancel()
    
    // Pass deadline to evaluation pipeline
    result, err := w.pipeline.Evaluate(evalCtx, req, tenantScope)
    // ...
}
```

All downstream calls (SPI HTTP, AuditWriter, cosign verify) inherit `evalCtx` deadline.

### PD1.3 — Per-Policy Timeout Enforcement (PR1.6, BR2.5)

```go
func (p *Pipeline) evaluatePolicy(ctx context.Context, policy SecurityPolicy, req PolicyEvaluationRequest) (PolicyEvaluationResult, error) {
    // Get per-policy timeout (default 5s, max 30s, but capped by parent context)
    timeout := policy.GetEvaluationTimeout() // Custom: 5s; Built-in: 5s; max 30s
    
    // Create child context with per-policy timeout
    policyCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
    defer cancel()
    
    // Execute with panic recovery
    return p.failClosedWrapper.Evaluate(policyCtx, policy, req)
}
```

---

## PD2 — Caching Strategy

### PD2.1 — Policy Cache Architecture (PR4.1, PR4.2, PR4.3)

```go
type PolicyCache struct {
    mu           sync.RWMutex
    policies     map[string]*SecurityPolicy  // key: policyUid
    byScope      map[ScopeKey][]*SecurityPolicy // sorted by priority
    watcher      watch.Interface
    invalidation chan struct{}
}

func (c *PolicyCache) Start(ctx context.Context) error {
    // 1. Initial list
    list, err := c.client.List(ctx, &v1alpha1.SecurityPolicyList{})
    c.rebuild(list.Items)
    
    // 2. Watch for changes (K8s Watch)
    c.watcher, _ = c.client.Watch(ctx, &v1alpha1.SecurityPolicyList{}, 
        client.MatchingLabels{"monitoring.platform.io/managed-by": "security-policy-engine"})
    go c.processEvents(ctx)
    
    // 3. Periodic full resync (10min)
    go c.periodicResync(ctx)
    
    return nil
}

func (c *PolicyCache) processEvents(ctx context.Context) {
    for event := range c.watcher.ResultChan() {
        c.mu.Lock()
        c.applyEvent(event)
        c.mu.Unlock()
        // Broadcast to all goroutines waiting on invalidation
        close(c.invalidation)
        c.invalidation = make(chan struct{})
    }
}
```

**Invalidation Path:**
1. K8s Watch event → `applyEvent()` updates in-memory maps
2. Close `invalidation` channel → broadcasts to all evaluation goroutines
3. New channel created for next invalidation cycle
4. Cross-replica: Each pod runs its own watcher; no cross-pod pub/sub needed

### PD2.2 — Cache Sizing

| Metric | Value | Rationale |
|--------|-------|-----------|
| Max policies | 10,000 | PR3.1, fits in ~50MB |
| Cache TTL | 10s | PR4.1; watch provides near-real-time |
| Hit rate target | ≥ 99.9% | PR4.1 |
| Lookup latency P99 | ≤ 2ms | PR4.2; in-memory LRU |

---

## PD3 — Throughput Optimization

### PD3.1 — Concurrency Control

```go
type EvaluationPipeline struct {
    semaphores map[string]*semaphore.Weighted // key: evaluatorName
    // ...
}

func (p *Pipeline) Evaluate(ctx context.Context, req *AdmissionReview, tenantScope string) (*AdmissionResponse, error) {
    policies := p.cache.GetActivePolicies(tenantScope)
    
    // Group policies by evaluator
    byEvaluator := p.groupByEvaluator(policies)
    
    var wg sync.WaitGroup
    results := make(chan PolicyEvaluationResult, len(policies))
    
    for evaluatorName, policies := range byEvaluator {
        sem := p.getSemaphore(evaluatorName) // Default 10, configurable
        
        for _, policy := range policies {
            wg.Add(1)
            go func(pol SecurityPolicy, evalName string) {
                defer wg.Done()
                
                // Acquire semaphore slot
                if err := sem.Acquire(ctx, 1); err != nil {
                    results <- PolicyEvaluationResult{Decision: DENY, Reason: "Evaluator busy"}
                    return
                }
                defer sem.Release(1)
                
                result, _ := p.evaluatePolicy(ctx, pol, req)
                results <- result
            }(policy, evaluatorName)
        }
    }
    
    wg.Wait()
    close(results)
    
    // Process results in priority order...
}
```

### PD3.2 — Semaphore Configuration (Answer Q4)

| Evaluator | Default Semaphore | Configurable |
|-----------|-------------------|--------------|
| pod-security | 20 | `securityPolicyEngine.evaluation.semaphores.pod-security` |
| workload-admission | 20 | ... |
| registry-allowlist | 50 | ... |
| image-provenance | 10 | ... (cosign verify is CPU-intensive) |
| opa-gatekeeper | 5 | ... (external HTTP) |
| kyverno | 5 | ... (external HTTP) |

---

## PD4 — Resource Pooling

### PD4.1 — HTTP Client Pool for SPI

```go
var spiHTTPClient = &http.Client{
    Transport: &http.Transport{
        MaxIdleConns:        100,
        MaxIdleConnsPerHost: 20,
        IdleConnTimeout:     90 * time.Second,
        TLSHandshakeTimeout: 5 * time.Second,
        ExpectContinueTimeout: 1 * time.Second,
    },
    Timeout: 30 * time.Second, // Max per-policy timeout
}
```

### PD4.2 — Cosign Verifier Cache

```go
type ImageProvenanceEvaluator struct {
    verifierCache *lru.Cache // key: trustRootConfigMapHash → *cosign.Verifier
    mu sync.RWMutex
}

func (e *ImageProvenanceEvaluator) getVerifier(ctx context.Context, trustedRoots []string) (*cosign.Verifier, error) {
    // Hash ConfigMap names + versions for cache key
    key := hash(trustedRoots)
    
    if v, ok := e.verifierCache.Get(key); ok {
        return v, nil
    }
    
    // Build verifier from ConfigMaps
    v, err := e.buildVerifier(ctx, trustedRoots)
    if err != nil { return nil, err }
    
    e.verifierCache.Add(key, v)
    return v, nil
}
```

---

## PD5 — Async Processing

### PD5.1 — Audit Writer Pipeline

```
Webhook Handler
     │
     ▼
┌──────────────────┐
│ In-Memory Ring   │  Capacity: 100,000 entries (PR5.3)
│ Buffer (chan)    │  ~20s at 5k req/s
└────────┬─────────┘
         │
         ▼
┌──────────────────┐
│ AuditWriter      │  Single goroutine per sidecar
│ Goroutine        │  Batches writes (100 entries / 10ms)
└────────┬─────────┘
         │
         ▼
┌──────────────────┐
│ K8s API          │  AuditAnchor CREATE
│ (etcd)           │  Optimistic concurrency (resourceVersion)
└──────────────────┘
```

### PD5.2 — Batch Flush Strategy

```go
func (aw *AuditWriter) flushLoop(ctx context.Context) {
    ticker := time.NewTicker(10 * time.Millisecond)
    defer ticker.Stop()
    
    batch := make([]*AuditAnchor, 0, 100)
    
    for {
        select {
        case decision := <-aw.buffer:
            batch = append(batch, decision.toAuditAnchor())
            if len(batch) >= 100 {
                aw.flushBatch(ctx, batch)
                batch = batch[:0]
            }
        case <-ticker.C:
            if len(batch) > 0 {
                aw.flushBatch(ctx, batch)
                batch = batch[:0]
            }
        case <-ctx.Done():
            if len(batch) > 0 { aw.flushBatch(ctx, batch) }
            return
        }
    }
}
```

---

## PD6 — Startup & Readiness Optimization

### PD6.1 — Cache Warm Strategy (PR6.3)

1. **Controller starts** → Lists all SecurityPolicy CRs
2. **Populates cache** before marking webhook ready
3. **Webhook pod readiness** waits for:
   - Cache populated (`/readyz` returns 503 until ready)
   - SPI health checks pass (built-in evaluators)
   - AuditWriter sidecar reachable

### PD6.2 — Parallel Initialization

```go
func (m *Manager) Start(ctx context.Context) error {
    var wg sync.WaitGroup
    errChan := make(chan error, 3)
    
    // 1. Start controller (cache + webhook registration)
    wg.Add(1)
    go func() { defer wg.Done(); errChan <- m.controller.Start(ctx) }()
    
    // 2. Start SPI health checks
    wg.Add(1)
    go func() { defer wg.Done(); errChan <- m.spiRegistry.StartHealthChecks(ctx) }()
    
    // 3. Start AuditWriter
    wg.Add(1)
    go func() { defer wg.Done(); errChan <- m.auditWriter.Start(ctx) }()
    
    wg.Wait()
    close(errChan)
    for err := range errChan {
        if err != nil { return err }
    }
    return nil
}
```

---

## PD7 — Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  evaluation:
    defaultTimeoutSeconds: 5           # per-policy default
    maxTimeoutSeconds: 30              # per-policy hard limit
    maxTotalTimeoutSeconds: 10         # webhook total budget (PD1.2)
    cacheTTLSeconds: 10                # PR4.1
    semaphores:                        # PD3.2
      pod-security: 20
      workload-admission: 20
      registry-allowlist: 50
      image-provenance: 10
      opa-gatekeeper: 5
      kyverno: 5
  auditWriter:
    bufferSize: 100000                 # PR5.3
    batchSize: 100                     # PD5.2
    flushIntervalMs: 10                # PD5.2
    maxRetries: 5                      # PD2.2
    retryBackoffMs: 100                # Exponential with jitter
  spi:
    healthCheckIntervalSeconds: 10
  circuitBreaker:
    enabled: true
    failureThreshold: 5
    timeoutSeconds: 30
    halfOpenRequests: 3
  webhook:
    timeoutSeconds: 10                 # PR1.5
```

---

## PD8 — Benchmarks & Validation

| Test | Target | Method |
|------|--------|--------|
| Load test | P99 ≤ 200ms at 5k req/s | k6, 10min |
| Spike test | No OOM at 10k req/s burst | k6, 30s |
| Soak test | Stable latency, no leak | 1k req/s, 4h |
| Cache hit rate | ≥ 99.9% | Prometheus metric |
| Audit buffer flush | ≤ 50ms P99 | Latency histogram |
| Startup time | ≤ 30s to ready | Integration test |

---

## PD9 — Traceability

| Requirement | Design Solution |
|-------------|-----------------|
| PR1.1-PR1.6 | Context deadline propagation; per-policy timeout; budget accounting |
| PR2.1-PR2.4 | Semaphore-controlled parallelism; HTTP pooling |
| PR3.1-PR3.8 | Resource limits in Deployment; distroless image |
| PR4.1-PR4.3 | K8s Watch + sync.Cond cache invalidation |
| PR5.1-PR5.3 | Ring buffer + batch flush + optimistic concurrency |
| PR6.1-PR6.3 | Parallel init; cache warm before ready |