# U5 SecurityPolicyEngine — Scalability Design

Derived from NFR Requirements: SCL1-SCL7, NFR5.1-NFR5.3, NFR10.2.

**Consumes:** [[scalability-requirements]], [[performance-requirements]], [[reliability-requirements]], [[tech-stack-decisions]], [[functional-spec]]

---

## SCD1 — Horizontal Scaling Architecture

### SCD1.1 — Component Scaling Model

```
┌─────────────────────────────────────────────────────────────────────┐
│                      SECURITY POLICY ENGINE                          │
│                                                                      │
│  ┌─────────────────────────────────────────────────────────────┐   │
│  │                  Controller (1 replica)                      │   │
│  │  • Leader-elected (configmap/lease)                          │   │
│  │  • CRD watches: SecurityPolicy, SecurityPolicyEvaluator      │   │
│  │  • Webhook registration via OperatorCore                     │   │
│  │  • Cache population + invalidation broadcast                 │   │
│  │  • Does NOT serve admission requests                         │   │
│  └─────────────────────────────────────────────────────────────┘   │
│                              │                                      │
│         ┌────────────────────┼────────────────────┐               │
│         ▼                    ▼                    ▼               │
│  ┌─────────────┐      ┌─────────────┐      ┌─────────────┐       │
│  │ Webhook Pod │      │ Webhook Pod │      │ Webhook Pod │  ...  │
│  │  (Replica 1)│      │  (Replica 2)│      │  (Replica N)│       │
│  ├─────────────┤      ├─────────────┤      ├─────────────┤       │
│  │ Validating  │      │ Validating  │      │ Validating  │       │
│  │ Webhook     │      │ Webhook     │      │ Webhook     │       │
│  │ Mutating    │      │ Mutating    │      │ Mutating    │       │
│  │ Webhook*    │      │ Webhook*    │      │ Webhook*    │       │
│  ├─────────────┤      ├─────────────┤      ├─────────────┤       │
│  │ AuditWriter │      │ AuditWriter │      │ AuditWriter │       │
│  │ (sidecar)   │      │ (sidecar)   │      │ (sidecar)   │       │
│  │ Policy      │      │ Policy      │      │ Policy      │       │
│  │ Cache       │      │ Cache       │      │ Cache       │       │
│  └─────────────┘      └─────────────┘      └─────────────┘       │
└─────────────────────────────────────────────────────────────────────┘
                              │
                              ▼
                    ┌───────────────────┐
                    │ Shared Storage    │
                    │ • etcd (AuditAnchor)│
                    │ • ConfigMaps      │
                    │ • Kafka           │
                    └───────────────────┘
```

### SCD1.2 — Scaling Parameters (SCL1.1-SCL1.5)

| Component | Replicas | Scaling Mechanism | Trigger |
|-----------|----------|-------------------|---------|
| Controller | 1 (leader-elected) | N/A | Leader election |
| Webhook Pod | 2–10 | HPA | CPU > 70%, Memory > 80% |
| AuditWriter | 1 per webhook pod | Scales with webhook | Co-located sidecar |
| SPI Evaluators | In-process | N/A | Semaphore limits |

### SCD1.3 — HPA Configuration

```yaml
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: security-policy-engine
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: security-policy-engine
  minReplicas: 2
  maxReplicas: 10
  metrics:
  - type: Resource
    resource:
      name: cpu
      target:
        type: Utilization
        averageUtilization: 70
  - type: Resource
    resource:
      name: memory
      target:
        type: Utilization
        averageUtilization: 80
  behavior:
    scaleDown:
      stabilizationWindowSeconds: 300
      policies:
      - type: Percent
        value: 10
        periodSeconds: 60
    scaleUp:
      stabilizationWindowSeconds: 0
      policies:
      - type: Percent
        value: 100
        periodSeconds: 15
      - type: Pods
        value: 4
        periodSeconds: 15
      selectPolicy: Max
```

---

## SCD2 — Load Capacity Design

### SCD2.1 — Capacity Targets (SCL2.1-SCL2.5)

| Metric | Target | Design Approach |
|--------|--------|-----------------|
| Policies per cluster | ≤ 10,000 | In-memory cache fits ~50MB |
| Policies per tenant | ≤ 1,000 | Webhook validation |
| Admission throughput | ≥ 5,000 req/s (2 replicas) | Horizontal scaling + semaphore |
| Burst throughput | ≥ 10,000 req/s (30s) | Local buffer absorbs |
| Concurrent evaluations | ≤ 1,000 | Semaphore per evaluator |
| Audit chain writes | ≥ 10,000 writes/s | Batched async writes |

### SCD2.2 — Resource Scaling Profile (SCL6)

| Replicas | CPU/Pod | Memory/Pod | Throughput | Audit Writes |
|----------|---------|------------|------------|--------------|
| 2 (baseline) | 100m | 256Mi | 5k req/s | 10k/s |
| 4 | 100m | 256Mi | 10k req/s | 20k/s |
| 6 | 100m | 256Mi | 15k req/s | 30k/s |
| 10 | 100m | 256Mi | 25k req/s | 50k/s |

**Scaling is linear** because:
- Each pod has independent cache (populated from same CRD source)
- AuditWriter writes to shared etcd (batched, no coordination)
- SPI calls are stateless HTTP

---

## SCD3 — Data Growth Management

### SCD3.1 — AuditAnchor Chain (SCL3.1, SCL3.2)

```go
// AuditAnchor chain per (tenantId, clusterId)
// No sharding (SCD6.1, Answer Q6)

// Compaction strategy that PRESERVES hash chain integrity:
type ChainCompactor struct {
    retentionDays int
    client        kubernetes.Interface
}

func (c *ChainCompactor) Compact(ctx context.Context) error {
    // 1. Query anchors older than retention
    cutoff := time.Now().Add(-time.Duration(c.retentionDays) * 24 * time.Hour)
    
    // 2. For each tenant/cluster, find anchors to delete (older than cutoff)
    // 3. Instead of creating new genesis, MARK anchors as compacted:
    //    - Add `compacted: true` field to AuditAnchor CRD
    //    - Add `compactedAt` timestamp
    //    - Preserve ALL existing anchors and their hash chain
    //    - Query layer filters out compacted anchors by default
    
    // 4. Physical deletion only after grace period (e.g., 30 days after compaction)
    //    to allow verification tools to still verify full chain
    
    // 5. Update tenant's retention config with last compaction timestamp
    
    return nil
}
```

**Compaction Schedule:** Daily CronJob (2 AM); runs per-tenant to avoid etcd overload.

**Chain Integrity Preserved:**
- Original hash chain (`prevHash` links) remains completely intact
- Verification tools (`distctl audit verify`) can still validate full chain
- Compacted anchors are filtered by default but available for forensic analysis
- No cryptographic break in tamper-evidence chain

### SCD3.2 — Data Growth Limits

| Data Type | Limit | Management |
|-----------|-------|------------|
| AuditAnchor chain | Unbounded (etcd) | TTL compaction |
| PolicyDecision (Kafka) | Per tenant policy | Kafka retention + compaction |
| TrustedRootRefs ConfigMaps | ≤ 100 ConfigMaps | Manual cleanup |
| SPI evaluator registry | ≤ 50 evaluators | Controller validation |

---

## SCD4 — Multi-Tenant Isolation (SCL4.1-SCL4.4, NFR5.2)

### SCD4.1 — Noisy Neighbor Prevention (SCL4.1)

**Option A: Per-Pod Token Bucket (Simple, No External Deps)**
```go
type TenantBudget struct {
    mu           sync.Mutex
    budgets      map[string]*TokenBucket // key: tenantId
    defaultRate  float64                 // req/s per tenant
    defaultBurst int
}

func (tb *TenantBudget) Allow(tenantID string) bool {
    tb.mu.Lock()
    defer tb.mu.Unlock()
    
    b, ok := tb.budgets[tenantID]
    if !ok {
        b = tokenbucket.NewBucket(tb.defaultRate, tb.defaultBurst)
        tb.budgets[tenantID] = b
    }
    return b.Take(1)
}
```
- **Pros**: Zero external dependencies; simple; works for small clusters (≤5 replicas)
- **Cons**: Rate limits are per-pod, not global; 10 pods × 500 req/s = 5000 req/s effective limit per tenant

**Option B: Distributed Rate Limiting via Redis (Global Limits)**
```go
type DistributedTenantBudget struct {
    redisClient *redis.Client
    defaultRate  float64
    defaultBurst int
}

func (dtb *DistributedTenantBudget) Allow(ctx context.Context, tenantID string) (bool, error) {
    key := fmt.Sprintf("ratelimit:tenant:%s", tenantID)
    // Use Redis sliding window log or token bucket
    allowed, err := dtb.redisClient.Eval(ctx, `
        local key = KEYS[1]
        local rate = tonumber(ARGV[1])
        local burst = tonumber(ARGV[2])
        local now = tonumber(ARGV[3])
        local window = 1000 -- 1 second in ms
        
        redis.call('ZREMRANGEBYSCORE', key, 0, now - window)
        local count = redis.call('ZCARD', key)
        if count < burst then
            redis.call('ZADD', key, now, now .. '-' .. math.random())
            redis.call('EXPIRE', key, 2)
            return 1
        end
        return 0
    `, 1, key, dtb.defaultRate, dtb.defaultBurst, time.Now().UnixMilli()).Bool()
    return allowed, err
}
```
- **Pros**: True global rate limiting; exact limits across all replicas
- **Cons**: Adds Redis dependency; additional latency; single point of failure (mitigate with Redis Cluster)

**Option C: K8s Priority & Fairness (Native, No External Deps)**
```yaml
# FlowSchema + PriorityLevelConfiguration
apiVersion: flowcontrol.apiserver.k8s.io/v1beta3
kind: FlowSchema
metadata:
  name: security-policy-tenant-ratelimit
spec:
  matchingPrecedence: 1000
  priorityLevelConfiguration:
    name: tenant-ratelimit
  rules:
  - resourceRules:
    - apiGroups: ["*"]
      resources: ["*"]
      verbs: ["CREATE", "UPDATE"]
  subject:
    kind: ServiceAccount
    serviceAccount:
      name: security-policy-engine-webhook
```
- **Pros**: Native K8s; no external deps; integrates with API server priority/fairness
- **Cons**: Only works for API server admissions; complex config; less granular

**Default Choice: Option A (Per-Pod) with OperatorConfig Toggle**
```yaml
securityPolicyEngine:
  tenant:
    rateLimit:
      mode: "per-pod"  # or "redis", "k8s-priority"
      defaultRate: 500
      defaultBurst: 1000
      redis:
        enabled: false
        address: "redis.monitoring-system:6379"
        cluster: false
```

**Budget Enforcement:**
- Default: 500 req/s per tenant, burst 1000
- Configurable per tenant via `OperatorConfig`
- Exceeding budget → HTTP 429 (Too Many Requests) → admission DENY with reason "Tenant rate limit exceeded"

### SCD4.2 — Policy Limits per Tenant (SCL4.2)

```go
const (
    MaxPoliciesPerTenant = 1000  // Webhook validation
    MaxPoliciesPerCluster = 10000
)

func (v *SecurityPolicyValidator) validateCreate(policy *SecurityPolicy) error {
    if policy.Scope == TenantScope {
        count, _ := v.countTenantPolicies(policy.TenantRef)
        if count >= MaxPoliciesPerTenant {
            return fmt.Errorf("tenant policy limit (%d) exceeded", MaxPoliciesPerTenant)
        }
    }
    // ...
}
```

### SCD4.3 — Cache Isolation

Each webhook pod maintains full policy cache but evaluation filters by tenant scope. No cross-tenant data in evaluation pipeline.

---

## SCD5 — Pluggable Backends (SCL5.1-SCL5.3, NFR5.3)

### SCD5.1 — SPI Evaluator Hot-Swap (SCL5.1)

```go
type SPIRegistry struct {
    mu           sync.RWMutex
    evaluators   map[string]SecurityPolicyEvaluator
    crdWatcher   watch.Interface
}

func (r *SPIRegistry) Start(ctx context.Context) error {
    // 1. Register built-in evaluators
    r.registerBuiltins()
    
    // 2. Watch SecurityPolicyEvaluator CRD
    r.crdWatcher, _ = r.client.Watch(ctx, &v1alpha1.SecurityPolicyEvaluatorList{})
    go r.watchCRD(ctx)
    
    return nil
}

func (r *SPIRegistry) watchCRD(ctx context.Context) {
    builtinNames := map[string]bool{
        "pod-security":       true,
        "workload-admission": true,
        "registry-allowlist": true,
        "image-provenance":   true,
    }
    
    for event := range r.crdWatcher.ResultChan() {
        eval := event.Object.(*v1alpha1.SecurityPolicyEvaluator)
        
        // SECURITY: Reject CRD that tries to override built-in evaluator names
        if builtinNames[eval.Name] {
            log.Error("Rejecting CRD override of built-in evaluator", "name", eval.Name)
            // Update CRD status with rejection reason
            r.updateCRDStatus(eval, "Rejected", "Cannot override built-in evaluator: "+eval.Name)
            continue
        }
        
        switch event.Type {
        case watch.Added, watch.Modified:
            r.registerExternal(eval)
        case watch.Deleted:
            r.unregister(eval.Name)
        }
    }
}
```

**No webhook restart needed** — registration is in-memory; next evaluation uses new evaluator.
**Override Protection** — Built-in evaluator names (`pod-security`, `workload-admission`, `registry-allowlist`, `image-provenance`) are reserved; CRD attempting to override is rejected.

### SCD5.2 — External Adapter Deployment (SCL5.1)

```yaml
# External adapter (e.g., OPA Gatekeeper) deployed separately
# The webhook CALLS the adapter at its endpoint; adapter does NOT call the webhook
apiVersion: apps/v1
kind: Deployment
metadata:
  name: opa-gatekeeper-adapter
spec:
  replicas: 2
  template:
    spec:
      containers:
      - name: adapter
        image: monitoring-platform/opa-gatekeeper-adapter:v1.0
        ports:
        - containerPort: 8443  # Adapter exposes /evaluate endpoint here
        resources:
          requests: {cpu: "100m", memory: "256Mi"}
          limits: {cpu: "500m", memory: "512Mi"}
        env:
        - name: ADAPTER_LISTEN_PORT
          value: "8443"
        - name: TLS_CERT
          valueFrom:
            secretKeyRef:
              name: opa-adapter-tls
              key: tls.crt
        livenessProbe:
          httpGet: {path: /health, port: 8443}
          initialDelaySeconds: 10
        readinessProbe:
          httpGet: {path: /health, port: 8443}
          initialDelaySeconds: 5
```

### SCD5.3 — External Adapter HPA (Addresses Major Gap)

```yaml
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: opa-gatekeeper-adapter-hpa
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: opa-gatekeeper-adapter
  minReplicas: 2
  maxReplicas: 10
  metrics:
  - type: Resource
    resource:
      name: cpu
      target:
        type: Utilization
        averageUtilization: 70
  - type: Resource
    resource:
      name: memory
      target:
        type: Utilization
        averageUtilization: 80
  behavior:
    scaleDown:
      stabilizationWindowSeconds: 300
    scaleUp:
      stabilizationWindowSeconds: 0
      policies:
      - type: Percent
        value: 100
        periodSeconds: 15
      - type: Pods
        value: 4
        periodSeconds: 15
      selectPolicy: Max
```

---

## SCD6 — Failure Domain Scaling (SCL7)

| Failure Scenario | Scaling Behavior |
|------------------|------------------|
| Single pod failure | HPA replaces in < 60s; other replicas absorb |
| AZ failure | Multi-AZ deployment (topologySpreadConstraints); surviving AZ absorbs |
| API server latency spike | Local buffer (100k entries, 20s at 5k req/s); DENY after buffer full |
| etcd write latency | Local buffer; retry with backoff; DENY after 30s |
| External SPI adapter down | Health check fails → circuit breaker trips → fail-closed per policy |

**Topology Spread (Multi-AZ):**
```yaml
topologySpreadConstraints:
- maxSkew: 1
  topologyKey: topology.kubernetes.io/zone
  whenUnsatisfiable: DoNotSchedule
  labelSelector:
    matchLabels:
      app: security-policy-engine
```

---

## SCD7 — Configuration Knobs (OperatorConfig)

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
      batchSize: 100
      flushIntervalMs: 10
      maxRetries: 5
      retryBackoffMs: 100
  limits:
    maxPoliciesPerCluster: 10000
    maxPoliciesPerTenant: 1000
    maxConcurrentEvaluations: 1000
    semaphores:
      pod-security: 20
      workload-admission: 20
      registry-allowlist: 50
      image-provenance: 10
      opa-gatekeeper: 5
      kyverno: 5
  tenant:
    defaultRateLimit: 500        # req/s per tenant
    defaultBurst: 1000
  cache:
    ttlSeconds: 10
    fullResyncIntervalMinutes: 10
```

---

## SCD8 — Traceability

| Requirement | Design Solution |
|-------------|-----------------|
| SCL1.1-SCL1.5 | Controller (1) + Webhook (2-10 HPA) + AuditWriter sidecar |
| SCL2.1-SCL2.5 | In-memory cache; horizontal scaling; semaphore limits; batched audit |
| SCL3.1-SCL3.2 | TTL compaction; Kafka retention; ConfigMap limits |
| SCL4.1-SCL4.4 | Token bucket per tenant; policy count limits; cache filtering |
| SCL5.1-SCL5.3 | CRD-based SPI registration; hot-swap; separate adapter deployment |
| SCL6 | Linear scaling profile; etcd batching; no coordination |
| SCL7 | Multi-AZ spread; local buffers; circuit breakers |
| NFR5.1 | Horizontal scaling via HPA |
| NFR5.2 | Token bucket per tenant; policy limits |
| NFR5.3 | CRD-based SPI registration; hot-swap |
| NFR10.2 | Resource limits per replica |