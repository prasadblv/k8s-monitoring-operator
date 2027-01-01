# U5 SecurityPolicyEngine — Code Summary

**Unit:** u5-security-policy-engine
**Phase:** Construction
**Stage:** Code Generation

---

## 1. Implementation Summary

This document summarizes the implementation of the SecurityPolicyEngine unit (u5-security-policy-engine), an extensible security policy framework for Kubernetes admission control.

### 1.1 Components Implemented

| Component | Files | Description |
|-----------|-------|-------------|
| **CRD Types** | `api/v1alpha1/*.go` | SecurityPolicy, SecurityPolicyEvaluator, AuditAnchor |
| **Controllers** | `controller/*.go` | SecurityPolicy, SecurityPolicyEvaluator, WebhookRegistration |
| **Admission Webhook** | `webhook/*.go` | Validating + Mutating + SPI Evaluation + Status |
| **Evaluation Pipeline** | `evaluation/*.go` | Cache, Router, Fail-Closed, Timeout |
| **Built-in Evaluators** | `spi/builtin/*.go` | PodSecurity, WorkloadAdmission, RegistryAllowlist, ImageProvenance |
| **SPI Registry** | `spi/registry.go`, `spi/external/*.go` | Built-in + External (OPA, Kyverno) |
| **Audit Chain** | `audit/*.go` | Writer, Anchor, Buffer, Sequence, Compaction |
| **Status/Async APIs** | `status/*.go` | Contract 11 (sync), Contract 25 (async) |
| **Configuration** | `config/config.go` | OperatorConfig integration |

### 1.2 Key Design Decisions

| Decision | Rationale |
|----------|-----------|
| **Pure Go implementation** | Team expertise; Kubernetes ecosystem; performance |
| **Distroless static images** | Minimal attack surface; air-gap compatible |
| **Controller-runtime v0.19+** | Standard; CRD/webhook generation; leader election |
| **etcd via K8s API for audit chain** | Native K8s; tamper-evident; no external DB |
| **Shared emptyDir volume for audit buffer** | Survives container restarts; no network hop |
| **Lease-based sequence coordination** | K8s native; no external deps; handles multi-writer |
| **K8s Watch for cache invalidation** | Native; near-real-time; no external pub/sub |
| **Per-Pod Token Bucket for tenant rate limiting** | Native; no external deps; simple; Redis/K8s Priority options available |
| **K8s informer for ConfigMap watch** | Native; event-driven + resync; air-gap compatible |
| **External SPI adapters as separate Deployments** | Independent scaling; mTLS; independent lifecycle |

---

## 2. API Contracts Implemented

### 2.1 Contract 4: Admission Webhook Registration
- **File:** `controller/webhook_registration_controller.go`
- **Sync:** OperatorCore `AdmissionWebhookRegistration` CRD
- **Path:** `/api/v1/admission/security-policy`
- **FailurePolicy:** `Fail` (fail-closed)
- **Timeout:** 10s (configurable 1-30s)
- **Replicas:** 2+ (HA)

### 2.2 Contract 5: SPI Evaluation Endpoint
- **Endpoint:** `POST /api/v1/policies/{policyId}/evaluate`
- **Request:** `PolicyEvaluationRequest` (workload, tenantScope, image, annotations)
- **Response:** `PolicyEvaluationResult` (decision, reason, policyId, severity, affectedPackages, evaluatorName, metadata)
- **Errors:** 400 (bad request), 200 with DENY, 404, 503, 504

### 2.3 Contract 6: VulnerabilityGatePolicy Reference
- **Validation:** `VulnerabilityGatePolicy.spec.securityPolicyRef` references SecurityPolicy `policyUid`
- **Webhook validation** on CREATE/UPDATE

### 2.4 Contract 11: SecurityPolicyEngine Status Metadata
- **Endpoint:** `GET /api/v1/security/policy-status`
- **Query:** `tenantId`, `clusterId`, `since`, `limit` (default 100, max 1000)
- **Response:** `policyStatus`, `policies[]`, `policyDecisions[]`, `conditions[]`

### 2.5 Contract 25: Policy Decisions Async
- **Topic:** `policy.decisions.async` (Kafka)
- **Format:** AsyncAPI 2.6.0, Avro/JSON
- **Message:** `PolicyDecision` with full decision context
- **Delivery:** `acks=all`, `enable.idempotence=true`, DLQ support

---

## 3. Key Algorithms & Data Structures

### 3.1 Evaluation Pipeline
```go
// Priority-sorted evaluation with short-circuit
func (p *Pipeline) Evaluate(ctx context.Context, req *AdmissionReview, tenantScope string) (*AdmissionResponse, error) {
    policies := p.cache.GetActive(tenantScope) // Cached, sorted by priority
    
    for _, policy := range policies {
        result, err := p.failClosedWrapper.Evaluate(ctx, policy, req)
        if err != nil {
            return deny(err), nil
        }
        if result.Decision == DENY && policy.DecisionMode == Enforce {
            return deny(result.Reason), nil // Short-circuit
        }
        if result.Decision == WAIVED {
            recordWaiver(result) // Continue evaluation
        }
    }
    return allow(), nil
}
```

### 3.2 SPI Router
```go
func (r *SPIRouter) Evaluate(ctx context.Context, policy SecurityPolicy, req PolicyEvaluationRequest) (PolicyEvaluationResult, error) {
    switch policy.Kind {
    case PodSecurity: return r.builtIn["pod-security"].Evaluate(ctx, req)
    case WorkloadAdmission: return r.builtin["workload-admission"].Evaluate(ctx, req)
    case RegistryAllowlist: return r.builtin["registry-allowlist"].Evaluate(ctx, req)
    case ImageProvenance: return r.builtin["image-provenance"].Evaluate(ctx, req)
    case Custom:
        evaluator, ok := r.registry.Get(policy.Spec.(CustomSpec).EvaluatorRef)
        if !ok { return error }
        return evaluator.Evaluate(ctx, req)
    }
}
```

### 3.3 Fail-Closed Wrapper
```go
func (w *FailClosedWrapper) Evaluate(ctx context.Context, policy SecurityPolicy, req PolicyEvaluationRequest) (PolicyEvaluationResult, error) {
    // 1. Timeout context (5s default, 30s max, per-policy configurable)
    // 2. Health check (fail-closed unless allowIncompleteCheck)
    // 3. Execute with panic recovery
    // 4. On error: fail-closed unless allowIncompleteCheck
}
```

### 3.4 Audit Writer (Shared Volume)
```go
// Webhook handler writes to shared memory-mapped ring buffer (emptyDir)
// AuditWriter sidecar reads from same buffer, batches writes (100 entries / 10ms)
// Writes to AuditAnchor CRD with optimistic concurrency (resourceVersion)
// Retry 5x with exponential backoff + jitter
// Local buffer in webhook for sidecar crash recovery
```

### 3.5 Sequence Coordination
```go
// Per (tenantId, clusterId) lease lock via K8s Lease API
// Reserve sequence blocks (1000) to reduce contention
// On lease acquisition failure: retry with exponential backoff (max 3 retries, 100ms base)
// No etcd fallback — K8s Lease API is the sole coordination mechanism
```

### 3.6 Tenant Rate Limiting (Option A: Per-Pod Token Bucket)
```go
type TenantBudget struct {
    mu           sync.Mutex
    budgets      map[string]*TokenBucket
    defaultRate  float64
    defaultBurst int
}
```

### 3.7 Cache Invalidation
```go
// K8s Watch on SecurityPolicy CRD → broadcast invalidation via sync.Cond
// Periodic full resync every 10s
// In-memory LRU with policyUid key
```

---

## 4. Configuration (OperatorConfig)

```go
type SecurityPolicyEngineConfig struct {
    Webhook struct {
        Replicas       int    // 2
        TimeoutSeconds int    // 10
        Port           int    // 8443
        Path           string // /api/v1/admission/security-policy
    }
    Evaluation struct {
        DefaultTimeoutSeconds int // 5
        MaxTimeoutSeconds     int // 30
        CacheTTLSeconds       int // 10
        MaxTotalTimeoutSeconds int // 10
        Semaphores map[string]int // per-evaluator concurrency
    }
    SPI struct {
        HealthCheckIntervalSeconds int // 10
        BuiltInEvaluators []string
        ExternalAdapters map[string]ExternalAdapterConfig
    }
    DefaultPolicies struct {
        PodSecurity     PodSecurityConfig
        ImageProvenance ImageProvenanceConfig
        RegistryAllowlist RegistryAllowlistConfig
    }
    Audit struct {
        SanitizeInputs     bool
        AnchorChainEnabled bool
        RetentionDays      int // 90
    }
    AsyncPublishing AsyncPublishingConfig
}
```

---

## 5. Deployment Artifacts

### 5.1 Kubernetes Manifests
- **Controller Deployment:** 1 replica (leader-elected)
- **Webhook Deployment:** 2-10 replicas (HPA), AuditWriter sidecar
- **External Adapter Deployments:** 2-10 replicas (HPA) per adapter
- **Services:** ClusterIP for webhook (8443), metrics (8444)
- **ValidatingWebhookConfiguration + MutatingWebhookConfiguration** (via OperatorCore)
- **NetworkPolicies:** Ingress/Egress for webhook, adapters
- **PodDisruptionBudgets:** Webhook (minAvailable: 1), Controller (maxUnavailable: 1), Adapters (minAvailable: 1)
- **RBAC:** ClusterRoles, Roles, ClusterRoleBindings, RoleBindings
- **Certificates:** cert-manager Certificates for webhook, SPI, Kafka

### 5.2 Helm Chart
- **Values:** Environment-specific (dev/staging/prod)
- **Overlays:** Kustomize for environment overrides

---

## 6. Testing Coverage

| Test Type | Coverage Target | Command |
|-----------|----------------|---------|
| Unit Tests | ≥ 90% (evaluation, audit, webhook) | `make test` |
| Integration Tests | All flows | `make test-integration` |
| Contract Tests | 100% of contracts | `make test-contracts` |
| Architecture | All boundaries | `make test-architecture` |
| BDD | All US5.x ACs | `make test-bdd` |
| Load | 5k req/s, P99 ≤ 200ms | `make test-load` |

---

## 7. Observability

### 7.1 Metrics (20+ Prometheus)
- `security_policy_evaluations_total` (Counter)
- `security_policy_evaluation_duration_seconds` (Histogram)
- `security_policy_webhook_latency_seconds` (Histogram)
- `security_policy_cache_hits_total` / `_misses_total` (Counter)
- `security_policy_active_policies` (Gauge)
- `security_policy_evaluator_health` (Gauge)
- `security_policy_audit_write_duration_seconds` (Histogram)
- `security_policy_audit_write_failures_total` (Counter)
- `security_policy_audit_buffer_size` (Gauge)
- `security_policy_evaluator_health` (Gauge)

### 7.2 Logging
- Structured JSON (zerolog)
- One log line per admission decision
- Sanitization: no secrets/tokens/passwords
- Correlation IDs via `traceparent`/`tracestate`

### 7.3 Tracing
- OTel spans: admission, policy evaluation, SPI, audit, Kafka
- Tail sampling: 100% errors, 10% success
- Export: OTLP/gRPC to Tempo

### 7.4 Health Endpoints
- `GET /healthz` — Liveness
- `GET /readyz` — Readiness (webhook registered, cache warm, SPI healthy, AuditWriter reachable)
- `GET /metrics` — Prometheus scrape

### 7.5 Alerting
**Critical (Page):**
- Webhook down, Audit write failing, Admission latency high, All evaluators unhealthy, Audit buffer critical, Sequence gap detected

**Warning (Ticket):**
- Evaluator unhealthy, Audit buffer high, Cache hit rate low, Config reload failed, Deny rate high, Tenant rate limit near limit, Low replicas, Cert expiring

---

## 8. Security Posture

| Control | Implementation |
|---------|----------------|
| **Fail-closed** | At every boundary (evaluator timeout, health check, audit write, panic) |
| **mTLS everywhere** | Webhook, SPI, Audit, Kafka; cert-manager managed |
| **Least-privilege RBAC** | No secrets list/watch/delete; no wildcards; no cluster-admin |
| **Container hardening** | Distroless, non-root, read-only fs, dropped caps, seccomp |
| **Audit immutability** | SHA-256 linked chain; validating webhook rejects UPDATE/DELETE |
| **Input sanitization** | No secrets in logs, audit records, metrics |
| **Supply chain** | govulncheck, gosec, Trivy, Syft, Cosign, license-check in CI |
| **Air-gap** | OCI bundle; no external calls; ConfigMaps for trust roots |

---

## 8. Traceability Matrix

| Upstream ID | Artifacts | Status |
|-------------|-----------|--------|
| FR7.1 | CRD, Controllers, Webhook, Pipeline | ✅ |
| FR7.2 | SPI Registry, Built-in + External Evaluators | ✅ |
| FR7.3 | Default Policies (PodSecurity, ImageProvenance, RegistryAllowlist) | ✅ |
| FR7.4 | AuditAnchor CRD, Writer, Async Publisher | ✅ |
| FR8.5 | Fail-closed gate, default deny Critical/High | ✅ |
| FR8.6 | Fail-closed on incomplete check | ✅ |
| NFR3.1 | Fail-closed at every boundary | ✅ |
| NFR3.2 | Least privilege, network policies, hardening | ✅ |
| NFR3.3 | mTLS, cert-manager, no hardcoded secrets | ✅ |
| NFR3.7 | Auditable decisions, waiver visibility | ✅ |
| NFR5.1 | HPA, per-pod cache, tenant budget | ✅ |
| NFR5.2 | Token bucket, policy limits, cache isolation | ✅ |
| NFR5.3 | CRD hot-swap, separate adapter Deployment | ✅ |
| NFR10.2 | Resource budgets per component | ✅ |

---

## 9. Deliverables

### Source Code
- `platform/operator/internal/securitypolicy/` (main package)
- `platform/operator/api/v1alpha1/` (CRD types)
- `platform/operator/config/` (CRD, RBAC, Webhook, Helm manifests)

### Documentation
- `code-generation-plan.md` (this file)
- `unit-test-instructions.md`
- `traceability.json` (upstream → downstream mapping)
- `README.md` (architecture overview)

### Generated (controller-gen)
- `zz_generated.deepcopy.go`
- `config/crd/bases/*.yaml`
- `config/rbac/*.yaml`
- `config/webhook/*.yaml`

---

*Generated as part of U5 SecurityPolicyEngine Code Generation Plan*