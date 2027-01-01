# U5 SecurityPolicyEngine — Logical Components

Derived from NFR Design artifacts; bridges NFR patterns to Infrastructure Design.

**Consumes:** [[performance-design]], [[security-design]], [[scalability-design]], [[reliability-design]], [[observability-design]], [[functional-spec]]

---

## LC1 — Component Inventory

### LC1.1 — Runtime Components

| Component | Type | Replicas | Failure Domain | NFR Patterns Applied |
|-----------|------|----------|----------------|---------------------|
| **Controller** | Stateful (leader-elected) | 1 active | Control-plane | Self-healing (RL6); config hot reload (RL8) |
| **Webhook Pod** | Stateless | 2–10 (HPA) | Admission path | HA (RL1); circuit breaker (RL2); local buffer (RL4) |
| **AuditWriter Sidecar** | Stateless | 1 per webhook pod | Audit path | Batched writes (PD5); retry/backoff (RL2) |
| **SPI Registry** | In-process | Per webhook pod | Extensibility | Circuit breaker (RL2); hot-swap (SCD5) |
| **Policy Cache** | In-process | Per webhook pod | Data path | K8s Watch invalidation (PD2); tenant isolation (SCD4) |

### LC1.2 — External Dependencies

| Dependency | Type | Failure Impact | Mitigation |
|------------|------|----------------|------------|
| **K8s API Server** | Control-plane | Admission fails if unavailable | Local buffer (100k); fail-closed after 30s |
| **etcd (via K8s)** | Storage | Audit writes fail | Local buffer; retry 5x; fail-closed |
| **OperatorCore** | Platform | Webhook registration fails | Retry with backoff; cached registration |
| **Cert Manager** | PKI | TLS cert rotation fails | 90-day certs; 30-day renewal window |
| **Kafka** | Async messaging | ComplianceMapper sync delayed | Local buffer; DLQ; no admission impact |
| **External SPI Adapters** | Extensibility | Adapter-specific policies fail-closed | Circuit breaker; health checks |
| **ConfigMaps (TrustedRootRefs)** | Config | ImageProvenance fails | Health check → fail-closed |

---

## LC2 — Failure Domains & Blast Radius

### LC2.1 — Failure Domain Mapping

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                         FAILURE DOMAIN HIERARCHY                             │
├─────────────────────────────────────────────────────────────────────────────┤
│                                                                             │
│  AZ-1                                                                       │
│  ├─ Webhook Pod 1 ──► AuditWriter Sidecar 1                                │
│  │   ├─ Policy Cache (in-memory)                                           │
│  │   ├─ SPI Registry (in-process)                                          │
│  │   └─ Local Audit Buffer (100k entries)                                  │
│  ├─ Webhook Pod 2 ──► AuditWriter Sidecar 2                                │
│  │   └─ (same internal components)                                         │
│  └─ Controller (standby)                                                   │
│                                                                             │
│  AZ-2                                                                       │
│  ├─ Webhook Pod 3 ──► AuditWriter Sidecar 3                                │
│  ├─ Webhook Pod 4 ──► AuditWriter Sidecar 4                                │
│  └─ Controller (active)                                                    │
│                                                                             │
│  SHARED INFRASTRUCTURE                                                      │
│  ├─ K8s API Server (multi-AZ)                                              │
│  ├─ etcd (multi-AZ)                                                        │
│  ├─ OperatorCore (multi-AZ)                                                │
│  ├─ Kafka (multi-AZ, Strimzi)                                              │
│  ├─ Cert Manager (multi-AZ)                                                │
│  └─ ConfigMaps / Secrets (K8s native)                                      │
│                                                                             │
└─────────────────────────────────────────────────────────────────────────────┘
```

### LC2.3 — Blast Radius Containment

| Failure | Blast Radius | Containment Mechanism |
|---------|--------------|----------------------|
| Single webhook pod | Single pod (20% capacity at 5 replicas) | HPA replaces; other pods absorb |
| AZ failure | 50% capacity | Multi-AZ spread; surviving AZ absorbs |
| Controller failure | Webhook registration pauses | Standby controller promotes (< 30s) |
| etcd failure | Audit writes fail; admission DENY after 30s | Local buffer (100k entries) absorbs |
| Kafka failure | ComplianceMapper sync delayed | No admission impact; local buffer |
| SPI adapter down | Only policies using that adapter affected | Circuit breaker; other evaluators work |
| ConfigMap drift | Policy evaluation uses stale config | Informer resync (30s); hot reload |

---

## LC3 — Component Isolation Strategy

### LC3.1 — Process Isolation

| Component | Isolation | Rationale |
|-----------|-----------|-----------|
| Controller | Separate Deployment | Leader election; no admission traffic |
| Webhook | Separate Deployment (2–10 pods) | Scales independently; admission path |
| AuditWriter | Sidecar in webhook pod | Shared localhost; no network hop; same lifecycle |
| SPI Registry | In-process (webhook) | Zero latency; semaphore control |
| External SPI Adapters | Separate Deployment/Pod | Isolation; independent lifecycle; mTLS |
| Controller (standby) | Same Deployment (leader election) | Fast failover (< 30s) |

### LC3.2 — Shared Resource Identification

| Resource | Owned By | Shared With | Isolation Mechanism |
|----------|----------|-------------|---------------------|
| `SecurityPolicy` CRD | Controller | Webhook (read), SPI (read) | RBAC; webhook validates |
| `SecurityPolicyEvaluator` CRD | Controller | SPI Registry (read) | RBAC |
| `AuditAnchor` CRD | AuditWriter (write) | ComplianceMapper (read) | Validating webhook (append-only) |
| `AdmissionWebhookRegistration` | OperatorCore | Controller (write) | OperatorCore ownership |
| Policy Cache | Webhook (per pod) | — | In-memory; per-pod |
| Audit Buffer | Webhook handler → AuditWriter | Shared memory-mapped file (emptyDir) | Survives container restart |
| SPI Registry | Webhook (per pod) | — | In-memory; per-pod |
| ConfigMaps (TrustedRootRefs) | OperatorConfig | ImageProvenance evaluator | Informer watch |

---

## LC4 — NFR Pattern Mapping per Component

| Component | Performance | Security | Scalability | Reliability | Observability |
|-----------|-------------|----------|-------------|-------------|---------------|
| **Controller** | Cache population (PD2) | RBAC least-privilege (SD2) | Leader election (SCD1) | Self-healing restart (RL6) | Config reload metrics (OD1) |
| **Webhook Pod** | Cache lookup (PD2); semaphore (PD3) | mTLS; fail-closed (SD1) | HPA 2–10 (SCD1); tenant budget (SCD4) | Local buffer (RL4); circuit breaker (RL2) | Metrics (OD1); tracing (OD3); health (OD4) |
| **AuditWriter** | Batched writes (PD5) | Immutable chain (SD5) | Per-pod scaling (SCD1) | Retry/backoff (RL2); gap detection (RL6) | Audit metrics (OD1); chain integrity (OD7) |
| **SPI Registry** | Semaphore (PD3) | mTLS; health checks (SD7) | Hot-swap (SCD5) | Circuit breaker (RL2); health checks | Health metrics (OD1); tracing (OD3) |
| **Policy Cache** | K8s Watch invalidation (PD2) | Tenant isolation (SD6) | Per-pod (SCD1) | Rebuild on startup (RL6) | Hit/miss metrics (OD1) |
| **External SPI** | HTTP/JSON (SD7) | mTLS; circuit breaker (RL2) | Separate deployment (SCD5) | Health checks; circuit breaker | Health metrics (OD1); tracing (OD3) |

---

## LC5 — Data Flow Boundaries

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                           DATA FLOW BOUNDARIES                               │
├─────────────────────────────────────────────────────────────────────────────┤
│                                                                             │
│  ADMISSION REQUEST                                                          │
│  K8s API Server ──► [Network] ──► Webhook Service ──► Webhook Pod          │
│       │                                                                    │
│       ▼                                                                    │
│  ┌─────────────────────────────────────────────────────────────────────┐   │
│  │ WEBHOOK POD                                                         │   │
│  │  1. Deserialize AdmissionReview                                     │   │
│  │  2. PolicyCache.Lookup(tenantScope) ──────────► [In-Memory Cache]   │   │
│  │  3. For each policy (priority order):                               │   │
│  │     ├─ SPIRegistry.Route(policy.kind) ──► [SPI Registry]           │   │
│  │     │    ├─ Built-in: In-process call (IMMUTABLE; cannot be overridden) │   │
│  │     │    └─ External: HTTP/mTLS ──► [External Adapter Pod]         │   │
│  │     └─ FailClosedWrapper.Evaluate()                                 │   │
│  │         ├─ Timeout (context deadline)                               │   │
│  │         ├─ CircuitBreaker.Execute()                                 │   │
│  │         ├─ Panic Recovery                                           │   │
│  │         └─ Result: ALLOW/DENY/WAIVED                                │   │
│  │  4. First DENY (Enforce) → Short-circuit                            │   │
│  │  5. AuditDecision → Shared Memory-Mapped Buffer (emptyDir)         │   │
│  │  6. Mutating Webhook (if Warn) → Add annotations                   │   │
│  │  7. Serialize AdmissionReview Response                              │   │
│  └─────────────────────────────────────────────────────────────────────┘   │
│       │                                                                    │
│       ▼                                                                    │
│  ┌─────────────────────────────────────────────────────────────────────┐   │
│  │ AUDIT WRITER SIDECAR (same pod)                                     │   │
│  │  1. Read from shared memory-mapped ring buffer                     │   │
│  │  2. Batch (100 entries / 10ms)                                      │   │
│  │  3. AuditAnchor CREATE via K8s API ──► [etcd]                      │   │
│  │     ├─ Optimistic concurrency (resourceVersion)                     │   │
│  │     ├─ Retry 5x with exponential backoff + jitter                  │   │
│  │     └─ On failure: buffer persists on shared volume                │   │
│  │  4. Kafka Produce (PolicyDecision) ──► [Kafka]                     │   │
│  │     ├─ Buffered; retry + DLQ                                        │   │
│  │     └─ Never blocks admission                                       │   │
│  └─────────────────────────────────────────────────────────────────────┘   │
│                                                                             │
│  EXTERNAL INTEGRATIONS                                                      │
│  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐       │
│  │ OperatorCore│  │ Cert Manager│  │   Kafka     │  │ SPI Adapters │       │
│  │ (webhook    │  │ (TLS certs) │  │ (async msg) │  │ (OPA/Kyverno)│       │
│  │  reg)      │  │             │  │             │  │              │       │
│  └─────────────┘  └─────────────┘  └─────────────┘  └─────────────┘       │
│                                                                             │
└─────────────────────────────────────────────────────────────────────────────┘
```

---

## LC6 — Deployment Topology

### LC6.1 — Kubernetes Resources

```yaml
# Controller Deployment
apiVersion: apps/v1
kind: Deployment
metadata:
  name: security-policy-engine-controller
spec:
  replicas: 1
  selector:
    matchLabels:
      app: security-policy-engine-controller
  template:
    spec:
      containers:
      - name: controller
        image: monitoring-platform/security-policy-engine-controller:v1.0
        resources:
          requests: {cpu: "250m", memory: "512Mi"}
          limits: {cpu: "500m", memory: "1Gi"}
      serviceAccountName: security-policy-engine-controller

---
# Webhook Deployment
apiVersion: apps/v1
kind: Deployment
metadata:
  name: security-policy-engine-webhook
spec:
  replicas: 2  # HPA manages 2-10
  selector:
    matchLabels:
      app: security-policy-engine-webhook
  template:
    spec:
      containers:
      - name: webhook
        image: monitoring-platform/security-policy-engine-webhook:v1.0
        ports:
        - containerPort: 8443
        - containerPort: 8444  # metrics/health
        resources:
          requests: {cpu: "100m", memory: "256Mi"}
          limits: {cpu: "500m", memory: "512Mi"}
        livenessProbe:
          httpGet: {path: /healthz, port: 8444}
          initialDelaySeconds: 10
        readinessProbe:
          httpGet: {path: /readyz, port: 8444}
          initialDelaySeconds: 5
      - name: audit-writer
        image: monitoring-platform/security-policy-engine-audit-writer:v1.0
        resources:
          requests: {cpu: "50m", memory: "128Mi"}
          limits: {cpu: "100m", memory: "256Mi"}
      serviceAccountName: security-policy-engine-webhook
      topologySpreadConstraints:
      - maxSkew: 1
        topologyKey: topology.kubernetes.io/zone
        whenUnsatisfiable: ScheduleAnyway
        labelSelector:
          matchLabels:
            app: security-policy-engine-webhook
```

### LC6.3 — PodDisruptionBudgets

```yaml
# Webhook PDB (allows HPA to scale during voluntary disruptions)
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: security-policy-engine-webhook-pdb
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app: security-policy-engine-webhook

---
# Controller PDB
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: security-policy-engine-controller-pdb
spec:
  maxUnavailable: 1
  selector:
    matchLabels:
      app: security-policy-engine-controller

---
# External adapter PDB
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: opa-gatekeeper-adapter-pdb
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app: opa-gatekeeper-adapter
```

### LC6.2 — Network Policies

```yaml
# Webhook pod egress
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: security-policy-engine-webhook-egress
spec:
  podSelector:
    matchLabels:
      app: security-policy-engine-webhook
  policyTypes: [Egress]
  egress:
  - to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: kube-system
    ports:
    - protocol: TCP
      port: 443  # API server
  - to:
    - namespaceSelector:
        matchLabels:
          monitoring.platform.io/name: kafka
    ports:
    - protocol: TCP
      port: 9092  # Kafka
  - to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: kube-system
      podSelector:
        matchLabels:
          app: etcd
    ports:
    - protocol: TCP
      port: 2379
  - to:  # DNS (restricted to kube-system where CoreDNS runs)
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: kube-system
    ports:
    - protocol: UDP
      port: 53
```

### LC6.3 — Ingress NetworkPolicy for Webhook Pods

```yaml
# Webhook pod ingress (allow K8s API server to call webhook)
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: security-policy-engine-webhook-ingress
spec:
  podSelector:
    matchLabels:
      app: security-policy-engine-webhook
  policyTypes: [Ingress]
  ingress:
  - from:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: kube-system
    ports:
    - protocol: TCP
      port: 8443
  - from:
    - namespaceSelector:
        matchLabels:
          monitoring.platform.io/name: monitoring-system
    ports:
    - protocol: TCP
      port: 8444  # metrics/health
```

---

## LC7 — Configuration Summary

```yaml
# Complete OperatorConfig for U5 SecurityPolicyEngine
securityPolicyEngine:
  # Performance (PD)
  evaluation:
    defaultTimeoutSeconds: 5
    maxTimeoutSeconds: 30
    maxTotalTimeoutSeconds: 10
    cacheTTLSeconds: 10
    semaphores:
      pod-security: 20
      workload-admission: 20
      registry-allowlist: 50
      image-provenance: 10
      opa-gatekeeper: 5
      kyverno: 5
  
  # Security (SD)
  security:
    failClosed: true
    allowIncompleteCheckDefault: false
    sanitizeAuditInputs: true
    auditRetentionDays: 90
    networkPolicy:
      enabled: true
    containerHardening:
      readOnlyRootFilesystem: true
      runAsNonRoot: true
      dropAllCapabilities: true
      seccompProfile: RuntimeDefault
  tls:
    certManager:
      enabled: true
      rotationDays: 90
  spi:
    externalAdapterTLS: true
    wasmSandbox:
      enabled: false
  audit:
    sanitizeInputs: true
    anchorChainEnabled: true
  
  # Scalability (SCD)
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
    tenant:
      defaultRateLimit: 500
      defaultBurst: 1000
  
  # Reliability (RLD)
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
  
  # Observability (OD)
  observability:
    metrics:
      enabled: true
      port: 8444
      path: /metrics
      detailedMetricsEnabled: false
    logging:
      level: info
      format: json
      sampling:
        errorRate: 1.0
        successRate: 0.1
        decisionDenyRate: 1.0
      redaction:
        enabled: true
        patterns:
          - "*secret*"
          - "*token*"
          - "*password*"
          - "*key*"
          - "*credential*"
          - "*authorization*"
          - "*apikey*"
    tracing:
      enabled: true
      sampling:
        errorRate: 1.0
        successRate: 0.1
      exporter:
        otlp:
          endpoint: "${OTEL_EXPORTER_OTLP_ENDPOINT:otel-collector:4317}"
          tls:
            insecure: true
    health:
      port: 8444
      path: /healthz
      readinessPath: /readyz
    alerting:
      rulesConfigMap: security-policy-alerts
    dashboards:
      configMap: grafana-dashboards-security-policy
```

---

## LC8 — Traceability

| NFR Design Artifact | Logical Component | Key Patterns |
|---------------------|-------------------|--------------|
| Performance Design | Controller, Webhook, AuditWriter, SPI Registry, Policy Cache | Caching, semaphores, HTTP pooling, batching |
| Security Design | Controller, Webhook, AuditWriter, SPI Registry, External SPI | mTLS, fail-closed, RBAC, circuit breaker, sanitization |
| Scalability Design | Controller, Webhook (HPA), AuditWriter, SPI Registry, External SPI | HPA, per-pod cache, tenant budget, hot-swap |
| Reliability Design | Controller, Webhook, AuditWriter, SPI Registry | Circuit breaker, retry, local buffer, self-healing |
| Observability Design | Controller, Webhook, AuditWriter, SPI Registry | Metrics, logging, tracing, health, alerting, dashboards |

This document bridges NFR design decisions to Infrastructure Design (next stage) by identifying all logical components, their failure domains, isolation boundaries, shared resources, and deployment topology.