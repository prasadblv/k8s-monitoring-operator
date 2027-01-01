# U5 SecurityPolicyEngine — Functional Specification

This document provides the detailed functional specification for the SecurityPolicyEngine unit (u5-security-policy-engine). It covers component architecture, API contracts, data flows, sequence diagrams, and implementation guidance.

---

## 1. Component Overview

### 1.1 Responsibility Summary

The SecurityPolicyEngine provides an extensible, declarative security policy framework for Kubernetes admission control. It:

- Defines `SecurityPolicy` CRD for declarative policy specification
- Registers and manages validating admission webhooks via OperatorCore (Contract 4)
- Evaluates policies at admission through built-in evaluators or SPI extensions
- Supports multiple policy types: PodSecurity, WorkloadAdmission, RegistryAllowlist, ImageProvenance, Custom
- Exposes SPI for custom evaluators (OPA Gatekeeper, Kyverno adapters, proprietary scanners)
- Implements secure-by-default controls with per-tenant/cluster configurability
- Produces immutable audit records for every admission decision (Contract 25, FR7.4)
- Exposes policy status and decisions via AggregationAPI (Contract 11) and async to ComplianceMapper (Contract 25)

### 1.2 Component Boundaries

```
┌─────────────────────────────────────────────────────────────────┐
│                    SecurityPolicyEngine                          │
│  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐             │
│  │  CRD        │  │  Admission  │  │  SPI        │             │
│  │  Controller │  │  Webhook    │  │  Registry   │             │
│  └──────┬──────┘  └──────┬──────┘  └──────┬──────┘             │
│         │                │                │                    │
│         ▼                ▼                ▼                    │
│  ┌─────────────────────────────────────────────────────────┐   │
│  │              Evaluation Pipeline                         │   │
│  │  Cache → Priority Sort → SPI Router → Built-in/External │   │
│  └─────────────────────────────────────────────────────────┘   │
│         │                │                │                    │
│         ▼                ▼                ▼                    │
│  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐             │
│  │  Audit      │  │  Status     │  │  Async      │             │
│  │  Writer     │  │  Server     │  │  Publisher  │             │
│  └─────────────┘  └─────────────┘  └─────────────┘             │
└─────────────────────────────────────────────────────────────────┘
```

### 1.3 Deployment Model

- **Independent deploy**: Admission webhook server + policy engine adapters
- **HA**: Minimum 2 webhook replicas (leader-elected controller)
- **TLS**: All endpoints mTLS; CA managed by OperatorCore (Contract 4)
- **Ports**: 8443 (admission webhook + SPI/Status HTTPS), 8444 (metrics/health)
- **RBAC**: Least-privilege; no Secret list/watch/delete; no cluster-admin

---

## 2. API Specification

### 2.1 SecurityPolicy CRD

**Group/Version/Kind:** `monitoring.platform.io/v1alpha1/SecurityPolicy`
**Scope:** Cluster
**Status Subresource:** Yes

```yaml
apiVersion: monitoring.platform.io/v1alpha1
kind: SecurityPolicy
metadata:
  name: <unique-within-scope>
spec:
  kind: PodSecurity | WorkloadAdmission | RegistryAllowlist | ImageProvenance | Custom
  scope: Tenant | Cluster
  tenantRef: <tenant-uid>  # required when scope=Tenant
  spec: <PolicySpec>       # polymorphic, validated by kind
  decisionMode: Enforce | Audit | Warn  # default: Enforce
  priority: 100            # lower = evaluated first
status:
  phase: Pending | Active | Suspended | Failed | Deleting
  conditions: []OperatorCondition
  webhookRegistered: true
  lastEvaluatedAt: <timestamp>
  evaluationCount: 1234
```

**Validation:**
- `name` unique within (scope, tenantRef) — webhook
- `spec` structure matches `kind` — CRD schema + webhook
- `priority` unique within (scope, tenantRef, kind) — webhook
- `tenantRef` valid Tenant UID when scope=Tenant — webhook

### 2.2 SecurityPolicyEvaluator CRD (SPI Registration)

**Group/Version/Kind:** `monitoring.platform.io/v1alpha1/SecurityPolicyEvaluator`
**Scope:** Cluster

```yaml
apiVersion: monitoring.platform.io/v1alpha1
kind: SecurityPolicyEvaluator
metadata:
  name: <evaluator-name>  # e.g., "opa-gatekeeper"
spec:
  type: BuiltIn | External
  endpoint: <https-url>    # for External type
  config:                  # evaluator-specific
    key: value
status:
  phase: Ready | NotReady | Failed
  healthCheck: <timestamp>
  lastError: <string>
```

### 2.3 Admission Webhook (Contract 4)

**Registration:** Via OperatorCore `AdmissionWebhookRegistration` CRD
```yaml
apiVersion: monitoring.platform.io/v1alpha1
kind: AdmissionWebhookRegistration
metadata:
  name: security-policy-engine
spec:
  path: /api/v1/admission/security-policy
  failurePolicy: Fail
  timeoutSeconds: 10
  replicas: 2
  caBundleRef: operator-core-webhook-ca
```

**Webhook Types:**
- **Validating Webhook** (always registered): Evaluates all policies, returns `allowed: true/false` with `status.message` for DENY
- **Mutating Webhook** (registered when any Active policy has `decisionMode=Warn`): Adds warning annotations to workload on policy violations with `decisionMode=Warn`; does not modify workload for `Enforce` or `Audit` modes

**AdmissionReview Request Handling:**
- Only processes CREATE/UPDATE for workload resources (Pod, Deployment, StatefulSet, DaemonSet, Job, CronJob, ReplicaSet)
- Skips resources in namespaces without tenant mapping (cluster-scoped policies still evaluate)
- Returns `AdmissionReview` response with `allowed: true/false` and `status.message` for DENY (validating)
- Mutating webhook patches workload with annotations: `security.policy.engine/warning-<policyUid>: "<reason>"` for Warn mode violations

### 2.4 SPI Evaluation Endpoint (Contract 5)

**Base URL:** `https://security-policy.svc.cluster.local:8443`
**Endpoint:** `POST /api/v1/policies/{policyId}/evaluate`

**Request:**
```json
{
  "workload": { /* AdmissionReview.request.object */ },
  "tenantScope": "tenant-uid-or-cluster",
  "image": "registry.io/ns/app:v1.2.3",
  "annotations": { "key": "value" }
}
```

**Response (200):**
```json
{
  "decision": "ALLOW | DENY | WAIVED",
  "reason": "Pod violates restricted PSS: privileged container",
  "policyId": "pol-abc123",
  "severity": "HIGH",
  "affectedPackages": [],
  "evaluatorName": "pod-security",
  "metadata": {}
}
```

**Error Responses (Addresses NF-08):**
- 400: Invalid request body
- 200 with `decision: "DENY"`: Admission denied (not 403; HTTP 200 with decision field indicates evaluation completed)
- 404: Policy not found
- 503: Evaluator unhealthy
- 504: Evaluation timeout

**Rationale:** HTTP 403 traditionally means "forbidden" (authentication/authorization failure). Here, evaluation completed and produced a DENY decision — distinct from HTTP-level failure. Clients check `decision` field, not HTTP status, for admission outcome.

### 2.5 Status Endpoint (Contract 11)

**Endpoint:** `GET /api/v1/security/policy-status`

**Query Parameters:**
- `tenantId` (optional) — filter by tenant
- `clusterId` (optional) — filter by cluster
- `since` (optional, RFC3339) — decisions since timestamp
- `limit` (optional, default 100, max 1000) — pagination

**Response (200):**
```json
{
  "policyStatus": "Healthy",
  "policies": [
    {
      "name": "default-pod-security",
      "decisionMode": "Enforce",
      "verdictsToday": 1247
    }
  ],
  "policyDecisions": [
    {
      "tenantId": "tenant-abc",
      "clusterId": "cluster-1",
      "namespace": "prod",
      "workload": "Deployment/myapp",
      "policyId": "pol-xyz",
      "decision": "DENY",
      "reason": "Privileged container not allowed",
      "timestamp": "2027-01-01T12:00:00Z"
    }
  ],
  "conditions": []
}
```

### 2.6 Async Policy Decisions (Contract 25)

**Topic:** `policy.decisions.async` (Kafka)
**Format:** AsyncAPI 2.6.0, Avro/JSON

**Message Payload:**
```json
{
  "tenantId": "tenant-abc",
  "clusterId": "cluster-1",
  "namespace": "prod",
  "workload": "Deployment/myapp",
  "pod": "myapp-7b8c9d-xyz",
  "actor": { "kind": "User", "name": "alice@example.com" },
  "policyId": "pol-xyz",
  "policyVersion": "3",
  "action": "CREATE",
  "decision": "DENY",
  "reason": "Privileged container not allowed",
  "inputs": { "fieldPath": "spec.template.spec.containers[0].securityContext.privileged", "value": true },
  "timestamp": "2027-01-01T12:00:00.123Z"
}
```

---

## 3. Data Flow & Sequence Diagrams

### 3.1 Policy Registration Flow

```mermaid
sequenceDiagram
    participant User
    participant K8sAPI as Kubernetes API
    participant SPController as SecurityPolicy Controller
    participant OperatorCore as OperatorCore
    participant Webhook as Admission Webhook

    User->>K8sAPI: CREATE SecurityPolicy
    K8sAPI->>SPController: Webhook validates (unique name, spec valid)
    SPController->>SPController: Persist SecurityPolicy
    SPController->>OperatorCore: CREATE/UPDATE AdmissionWebhookRegistration
    OperatorCore->>Webhook: Reconcile webhook config (CA, path, replicas)
    Webhook-->>OperatorCore: Webhook ready
    OperatorCore-->>SPController: Registration confirmed
    SPController->>K8sAPI: UPDATE SecurityPolicy status (Active, webhookRegistered=true)
```

### 3.2 Admission Evaluation Flow

```mermaid
sequenceDiagram
    participant Client
    participant K8sAPI as Kubernetes API
    participant Webhook as SecurityPolicy Webhook
    participant Cache as Policy Cache
    participant Pipeline as Evaluation Pipeline
    participant SPI as SPI Registry
    participant Audit as Audit Writer
    participant Async as Async Publisher

    Client->>K8sAPI: CREATE Pod/Deployment/...
    K8sAPI->>Webhook: AdmissionReview (request)
    Webhook->>Cache: Get active policies for scope (tenant/cluster)
    Cache-->>Webhook: Sorted policy list (by priority)
    Webhook->>Pipeline: Evaluate(workload, policies, tenantScope)
    
    loop For each policy (priority order)
        Pipeline->>SPI: Route to evaluator (by policy.kind)
        alt Built-in evaluator
            SPI->>Pipeline: PolicyEvaluationResult
        else External adapter (OPA/Kyverno)
            SPI->>External: HTTP POST /evaluate
            External-->>SPI: Result
        end
        SPI-->>Pipeline: Result (ALLOW/DENY/WAIVED)
        alt DENY and decisionMode=Enforce
            Pipeline->>Pipeline: Short-circuit, build denial response
            break
        else WAIVED
            Pipeline->>Pipeline: Record waiver, continue
        end
    end
    
    Pipeline-->>Webhook: Final decision + reason + policyId
    Webhook->>Audit: Write PolicyDecision (async, non-blocking)
    Webhook->>Async: Publish PolicyDecision to Kafka (Contract 25)
    Webhook-->>K8sAPI: AdmissionReview (response: allowed=true/false)
    K8sAPI-->>Client: Admission decision
```

### 3.3 Secure-by-Default Policy Creation (Install)

```mermaid
sequenceDiagram
    participant Install as Install/Upgrade
    participant OperatorCore
    participant SPController as SecurityPolicy Controller
    participant K8sAPI as Kubernetes API

    Install->>OperatorCore: Apply manifests (including default SecurityPolicies)
    OperatorCore->>K8sAPI: CREATE default SecurityPolicies (system:true)
    K8sAPI->>SPController: Webhook validates
    SPController->>SPController: Mark as system-owned, Active
    SPController->>OperatorCore: Register webhook (if first Active policy)
    OperatorCore-->>SPController: Webhook registered
    SPController->>K8sAPI: UPDATE status (Active, webhookRegistered=true)
```

---

## 4. Evaluation Pipeline Details

### 4.1 Policy Matching & Scope Resolution

```go
func (p *Pipeline) resolvePolicies(workload Workload, tenantScope string) []SecurityPolicy {
    // 1. Get all Active policies from cache
    all := p.cache.GetActive()
    
    // 2. Filter by scope
    var matched []SecurityPolicy
    for _, pol := range all {
        if pol.Scope == ClusterScope {
            matched = append(matched, pol)
        } else if pol.Scope == TenantScope && pol.TenantRef == tenantScope {
            matched = append(matched, pol)
        }
    }
    
    // 3. Sort by priority asc, createdAt asc
    sort.Slice(matched, func(i, j int) bool {
        if matched[i].Priority != matched[j].Priority {
            return matched[i].Priority < matched[j].Priority
        }
        return matched[i].CreatedAt.Before(matched[j].CreatedAt)
    })
    
    return matched
}
```

### 4.2 SPI Router

```go
func (r *SPIRouter) Evaluate(ctx context.Context, policy SecurityPolicy, req PolicyEvaluationRequest) (PolicyEvaluationResult, error) {
    switch policy.Kind {
    case PodSecurity:
        return r.builtIn["pod-security"].Evaluate(ctx, req)
    case WorkloadAdmission:
        return r.builtIn["workload-admission"].Evaluate(ctx, req)
    case RegistryAllowlist:
        return r.builtIn["registry-allowlist"].Evaluate(ctx, req)
    case ImageProvenance:
        return r.builtIn["image-provenance"].Evaluate(ctx, req)
    case Custom:
        evaluatorName := policy.Spec.(CustomSpec).EvaluatorRef
        evaluator, ok := r.registry.Get(evaluatorName)
        if !ok {
            return PolicyEvaluationResult{}, fmt.Errorf("evaluator %q not registered", evaluatorName)
        }
        return evaluator.Evaluate(ctx, req)
    default:
        return PolicyEvaluationResult{}, fmt.Errorf("unknown policy kind %q", policy.Kind)
    }
}
```

### 4.3 Fail-Closed Wrapper

```go
func (w *FailClosedWrapper) Evaluate(ctx context.Context, policy SecurityPolicy, req PolicyEvaluationRequest) (PolicyEvaluationResult, error) {
    // Timeout context - applies to ALL policy kinds (BR2.5)
    timeout := policy.GetEvaluationTimeout() // Returns CustomSpec.TimeoutSeconds for Custom, default 5s for built-in
    if timeout <= 0 { timeout = 5 }
    if timeout > 30 { timeout = 30 }
    ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
    defer cancel()
    
    // Health check
    evaluator := w.router.GetEvaluator(policy)
    if err := evaluator.HealthCheck(ctx); err != nil {
        // Fail-closed unless policy explicitly permits
        if policy.AllowIncompleteCheck {
            return PolicyEvaluationResult{Decision: ALLOW, Reason: "Incomplete check permitted by policy"}, nil
        }
        return PolicyEvaluationResult{Decision: DENY, Reason: "Evaluator unhealthy: " + err.Error()}, nil
    }
    
    // Execute with panic recovery
    var result PolicyEvaluationResult
    var evalErr error
    func() {
        defer func() {
            if r := recover(); r != nil {
                evalErr = fmt.Errorf("evaluator panic: %v", r)
            }
        }()
        result, evalErr = evaluator.Evaluate(ctx, req)
    }()
    
    if evalErr != nil {
        if policy.AllowIncompleteCheck {
            return PolicyEvaluationResult{Decision: ALLOW, Reason: "Evaluation error permitted by policy: " + evalErr.Error()}, nil
        }
        return PolicyEvaluationResult{Decision: DENY, Reason: "Evaluation failed: " + evalErr.Error()}, nil
    }
    
    return result, nil
}
```

**Note:** `policy.GetEvaluationTimeout()` returns:
- For `Custom` kind: `Spec.(CustomSpec).TimeoutSeconds`
- For built-in kinds (`PodSecurity`, `WorkloadAdmission`, `RegistryAllowlist`, `ImageProvenance`): configured default (5s) or value from `OperatorConfig.securityPolicyEngine.evaluation.defaultTimeoutSeconds`
- Maximum enforced: 30s for all kinds (BR2.5)

**Note on PolicyDecision Timestamp Monotonicity (BR5.4):** With multiple webhook replicas, per-replica monotonic timestamps are not globally guaranteed. Implementation uses **per-pod AuditWriter sidecars** writing to a shared audit anchor chain (etcd via Kubernetes API) with sequence numbers assigned at write time, ensuring global ordering per (tenantId, clusterId).

**AuditWriter Deployment Topology (Addresses N-01):** The AuditWriter runs as a **co-located sidecar** in each webhook pod (same pod, shared localhost, no network hop). This ensures:
- In-memory channel (Go `chan`) between webhook handler and AuditWriter sidecar works reliably
- No separate service discovery or gRPC needed
- Webhook pod scales as a unit (webhook + AuditWriter sidecar)
- If webhook pod restarts, both restart together; no cross-pod IPC failure

**Audit Anchor Chain Storage (Addresses NF-02, NF-05):** The audit anchor chain is stored in **etcd via a dedicated CRD `AuditAnchor`** (`monitoring.platform.io/v1alpha1`, cluster-scoped):
- Each `AuditAnchor` record: `decisionUid`, `prevHash` (SHA-256 of previous record), `payloadHash` (SHA-256 of PolicyDecision), `timestamp`, `tenantId`, `clusterId`, `sequence`
- Written via Kubernetes API (`CREATE` only; `UPDATE`/`DELETE` rejected by validating webhook)
- Tamper-evident: any modification breaks the `prevHash` chain
- **Concurrent write safety (Addresses NF-05):** Each AuditWriter sidecar reads the latest `AuditAnchor` for its (tenantId, clusterId) before write, computes `prevHash` from that record, and writes with `sequence = latest.sequence + 1`. Kubernetes optimistic concurrency (resourceVersion) ensures only one writer succeeds per sequence; losers re-read latest and retry (bounded retries, max 3). This eliminates `prevHash` race conditions without leader election.
- AuditWriter sidecar in each webhook pod writes to this shared chain; no leader election needed

**AuditWriter HA & Failover (Addresses N-02, NF-02):** Each webhook pod runs its own AuditWriter sidecar (no leader election). The AuditWriter:
- Writes to the shared `AuditAnchor` CRD chain via Kubernetes API
- On write failure (API server unavailable, conflict, quota): **local in-memory buffer** (bounded, 10k entries) accepts decisions for up to 30s
- If buffer fills or 30s elapses without successful write: admission DENIED per BR9.2
- On recovery: buffered decisions flushed in order with original timestamps
- This avoids single-leader failover; each pod's sidecar is independent writer to shared storage

**SPI Health Check Staleness (Addresses N-03):** The 30s health check interval (configurable via `securityPolicyEngine.spi.healthCheckIntervalSeconds`) means an unhealthy evaluator may be used for up to 30s before exclusion. This is an **accepted bound**; workloads admitted during this window are evaluated by the unhealthy evaluator and will fail-closed per BR2.6 if the evaluator returns error. Explicitly acknowledged in BR4.4.

---

## 5. Built-in Evaluator Specifications

### 5.1 Pod Security Evaluator

**Kind:** `PodSecurity`
**Spec:** `PodSecuritySpec`

**Logic:**
1. Parse workload for Pod spec (handles Deployment, StatefulSet, DaemonSet, Job, CronJob, Pod)
2. Map PSS level (`restricted`/`baseline`/`privileged`) to check list
3. For each container: check `securityContext.privileged`, `runAsNonRoot`, `allowPrivilegeEscalation`, capabilities, seccomp, etc.
4. Apply namespace exemptions (if configured via `Exemptions`)
5. Return DENY with specific violation on first failure

**PSS Level Mappings (Kubernetes 1.28+):**
- `restricted`: All restricted checks (non-root, no priv, drop caps, seccomp, etc.)
- `baseline`: Baseline checks (no priv, drop caps)
- `privileged`: No restrictions (allow all)

### 5.2 Workload Admission Evaluator

**Kind:** `WorkloadAdmission`
**Spec:** `WorkloadAdmissionSpec` (array of `AdmissionRule`)

**Logic:**
1. For each rule: extract value from workload using JSONPath (`FieldPath`)
2. Apply operator (`Equals`, `NotEquals`, `In`, `NotIn`, `Exists`, `NotExists`, `Regex`)
3. On match failure: return DENY with rule's `Message` template
4. Supports array iteration via `[*]` in JSONPath (e.g., `containers[*].image`)

### 5.3 Registry Allowlist Evaluator

**Kind:** `RegistryAllowlist`
**Spec:** `RegistryAllowlistSpec`

**Logic:**
1. Extract all container images from workload
2. Parse registry hostname from each image (e.g., `ghcr.io` from `ghcr.io/org/repo:tag`)
3. If `Allowlist` non-empty: image registry MUST be in allowlist (wildcard `*.domain.com` supported)
4. If `Denylist` non-empty: image registry MUST NOT be in denylist (takes precedence)
5. If `AllowEmpty` false: images without explicit registry (e.g., `library/nginx`) denied
6. Return DENY with violating image and registry

### 5.4 Image Provenance Evaluator

**Kind:** `ImageProvenance`
**Spec:** `ImageProvenanceSpec`

**Logic:**
1. For each container image: verify cosign signature using `TrustedRootRefs` (fulcio/rekor roots)
2. If `TransparencyLog` true: verify Rekor entry exists
3. If `RequireSignatures` true and no valid signature: DENY
4. If `AllowUnsigned` true: permit unsigned but log warning
5. Uses `sigstore/cosign` library; keys cached in memory with TTL

---

## 6. Controller Reconciliation

### 6.1 SecurityPolicy Controller

**Reconcile Loop:**
1. Fetch SecurityPolicy
2. Validate spec against kind (webhook already did, but defense in depth)
3. Determine desired webhook registration state:
   - If `status.phase == Active` and no webhook registered → register
   - If `status.phase != Active` and webhook registered → check if other Active policies exist in scope
4. Call OperatorCore `AdmissionWebhookRegistration` CRD (sync)
5. Update SecurityPolicy status:
   - `phase`: Active/Suspended/Failed/Deleting
   - `webhookRegistered`: bool
   - `lastEvaluatedAt`: from cache
   - `evaluationCount`: from metrics
   - `conditions`: Ready, WebhookRegistered, ConfigValid
6. On DELETE: finalizer ensures webhook unregistration if last policy in scope

### 6.2 SecurityPolicyEvaluator Controller

**Reconcile Loop:**
1. Fetch SecurityPolicyEvaluator
2. If `type == BuiltIn`: verify evaluator compiled in binary; update status Ready
3. If `type == External`: 
   - Health check `endpoint/health`
   - If healthy: status Ready; if unhealthy: status NotReady with error
4. Update SPI registry on status change

---

## 7. Cache Invalidation Strategy

| Event | Invalidation |
|-------|--------------|
| SecurityPolicy CREATE/UPDATE/DELETE | Immediate (broadcast to all webhook replicas) |
| SecurityPolicyEvaluator status change | Immediate |
| Tenant namespace mapping change (from TenancyManager) | On next evaluation (cache key includes tenantScope) |
| Periodic TTL expiry | Every 10s (configurable) |

**Implementation:** In-memory LRU cache with `policyUid` key; invalidation via `sync.Cond` broadcast to all goroutines.

---

## 8. Metrics & Observability

### 8.1 Prometheus Metrics

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `security_policy_evaluations_total` | Counter | `policy_kind`, `decision`, `tenant_scope` | Total evaluations |
| `security_policy_evaluation_duration_seconds` | Histogram | `policy_kind`, `evaluator` | Evaluation latency |
| `security_policy_webhook_requests_total` | Counter | `operation`, `result` | AdmissionReview requests |
| `security_policy_cache_hits_total` | Counter | — | Cache hit rate |
| `security_policy_evaluator_health` | Gauge | `evaluator_name` | 1=healthy, 0=unhealthy |
| `security_policy_active_policies` | Gauge | `scope`, `kind` | Active policy count |

### 8.2 Structured Logging

- One log line per admission decision: `decision`, `policyUid`, `tenantId`, `namespace`, `workload`, `durationMs`
- Sanitized: no image pull secrets, tokens, or credentials
- Correlation ID: `requestUid` from AdmissionReview propagated through pipeline

### 8.3 Health Endpoints

- `GET /healthz` — Liveness (process alive)
- `GET /readyz` — Readiness (webhook registered, cache warm, SPI healthy)
- `GET /metrics` — Prometheus scrape

### 8.4 SPI Health Check Loop

A background goroutine runs every 30s (configurable via `securityPolicyEngine.spi.healthCheckIntervalSeconds`):
1. Iterates all registered evaluators in SPIRegistry
2. Calls `HealthCheck(ctx)` with 5s timeout per evaluator
3. Updates evaluator status in registry (Ready/NotReady/Failed)
4. Unhealthy evaluators are excluded from routing; evaluation fails closed per BR2.6
5. Metrics `security_policy_evaluator_health` updated (1=healthy, 0=unhealthy)

### 8.5 TrustedRootRefs ConfigMap Watch & Refresh (Addresses N-04, NF-07)

The ImageProvenance evaluator watches ConfigMaps referenced by `TrustedRootRefs` using a **Kubernetes informer** with **resync period = health check interval (30s)**:
1. At startup: creates `SharedInformerFactory` for ConfigMaps in operator namespace with `resyncPeriod=30s`; lists all referenced ConfigMaps
2. Informer event handlers: On ConfigMap ADD/UPDATE/DELETE for watched ConfigMaps, re-parses `root.pem`/`root.pub` keys, updates in-memory verifier cache immediately
3. Periodic resync every 30s guarantees cache freshness even if events missed; worst-case staleness = 30s (matches SPI health check interval)
4. If ConfigMap missing or malformed: evaluator HealthCheck returns error → fail-closed per BR2.6
5. No external network calls; all roots from in-cluster ConfigMaps (air-gap compatible)

**NF-07 Resolution:** Informer resync period aligned with SPI health check interval (30s) to eliminate staleness inconsistency.

### 8.6 External Adapter HealthCheck Contract (Addresses N-05)

For external adapters (OPA Gatekeeper, Kyverno) loaded via `SecurityPolicyEvaluator` CRD type=External:
- Adapter MUST expose `GET /health` endpoint returning:
  - `200 OK` with `{"status": "healthy"}` when ready
  - `503 Service Unavailable` with `{"status": "unhealthy", "reason": "..."}` when not ready
- SPI background loop (BR4.4) calls this endpoint every 30s (configurable)
- Timeout: 5s per HealthCheck call; timeout → unhealthy
- No authentication required for `/health` (internal cluster network)

### 8.7 SPI Registration: Dual Path Resolution (Addresses NF-09)

Two registration paths exist; resolution order (first wins):
1. **Code-registered (built-in):** Compiled-in evaluators (`pod-security`, `workload-admission`, `registry-allowlist`, `image-provenance`) registered at binary startup via `SPIRegistry.Register()`
2. **CRD-registered (external):** `SecurityPolicyEvaluator` CRD with `type=External` and `endpoint`; controller watches CRD and registers on CREATE/UPDATE

**Conflict resolution:** If CRD registers an evaluator with same `Name()` as built-in, CRD registration **overrides** built-in (allows customizing built-in behavior). Log warning on override.

**Deregistration:** CRD DELETE → evaluator unregistered; built-in evaluators never unregistered.

### 8.8 AdmissionWebhookRegistration Scope Handling (Addresses NF-10)

The `AdmissionWebhookRegistration` CRD (Contract 4) is **cluster-scoped** and registers a **single webhook endpoint** that handles all scopes:
- Webhook receives ALL workload CREATE/UPDATE across cluster
- Evaluation pipeline filters policies by scope (tenant vs cluster) per BR6.1
- No per-tenant/namespace webhook registration; avoids webhook configuration churn
- `namespaceSelector` NOT used (see functional-design-questions.md Q9); in-code filtering is fast (cache lookup)

**Webhook path:** `/api/v1/admission/security-policy` (fixed)
**Failure policy:** `Fail` (fail-closed)
**Timeout:** 10s (configurable 1-30s)
**Replicas:** 2+ (HA)

---

## 9. Configuration (OperatorConfig)

See `rules.md` Section "Configuration Knobs" for full OperatorConfig schema.

Key sections:
- `securityPolicyEngine.webhook` — Replicas, timeout, port, path
- `securityPolicyEngine.evaluation` — Timeouts, cache TTL
- `securityPolicyEngine.spi` — Health check interval, built-in/external evaluators
- `securityPolicyEngine.defaultPolicies` — Secure-by-default policy configs
- `securityPolicyEngine.audit` — Sanitization, anchor chain
- `securityPolicyEngine.asyncPublishing` — Kafka topic, buffering, retry, DLQ

---

## 10. RBAC Requirements

### 10.1 ClusterRoles (SecurityPolicyEngine)

| Resource | Verbs | Scope |
|----------|-------|-------|
| `securitypolicies` | get, list, watch, create, update, patch, delete | Cluster |
| `securitypolicies/status` | get, update, patch | Cluster |
| `securitypolicyevaluators` | get, list, watch, create, update, patch, delete | Cluster |
| `securitypolicyevaluators/status` | get, update, patch | Cluster |
| `admissionwebhookregistrations` | get, list, watch, create, update, patch | Cluster |
| `tenants` | get, list, watch | Cluster (for tenantRef validation) |
| `namespacemappings` | get, list, watch | Cluster (for tenant scope resolution) |

### 10.2 Roles (Tenant-scoped)

| Resource | Verbs | Scope |
|----------|-------|-------|
| `securitypolicies` | get, list, watch, create, update, patch | Namespaced (tenant namespace) |
| `securitypolicies/status` | get | Namespaced |

### 10.3 Forbidden (Per Project.md)

- NO `secrets` list/watch/delete
- NO `*` (wildcard) resources
- NO `deletecollection`
- NO `cluster-admin` escalation
- NO `impersonate` users/groups/serviceaccounts

---

## 11. Testing Strategy

### 11.1 Unit Tests (Table-driven)

- Policy spec validation per kind
- Evaluation pipeline: priority sort, short-circuit, fail-closed
- SPI router: built-in + external routing
- Cache invalidation on events
- Sanitization of PolicyDecision inputs

### 11.2 Integration Tests (envtest)

- SecurityPolicy CRD CREATE/UPDATE/DELETE → webhook registration
- AdmissionReview for each workload type → correct allow/deny
- Built-in evaluators: PodSecurity (restricted/baseline/privileged), WorkloadAdmission, RegistryAllowlist, ImageProvenance
- Custom evaluator registration and invocation
- Fail-closed on evaluator timeout/unhealthy
- Multi-tenancy: tenant-scoped vs cluster-scoped policies
- Audit record written for every decision
- Async publish to Kafka (mocked)

### 11.3 Contract Tests

- Contract 4: AdmissionWebhookRegistration sync
- Contract 5: SPI evaluation endpoint OpenAPI compliance
- Contract 11: Status endpoint response shape
- Contract 25: Async PolicyDecision message schema
- Contract 6: VulnerabilityGatePolicy references SecurityPolicy

### 11.4 BDD Scenarios (Ginkgo)

- US5.1: Define and enforce security policies declaratively
- US5.2: Extend security checks through the SPI
- US5.3: Secure-by-default admission controls per tenant/cluster
- US5.4: Audit every admission and policy decision

---

## 12. Upgrade & Migration

### 12.1 CRD Conversion

- `v1alpha1` → `v1beta1` (future): conversion webhook preserves all fields
- `spec.kind` enum additions: backward compatible (unknown kinds rejected at validation)

### 12.2 Default Policy Migration

- On upgrade: existing default policies preserved
- New defaults only created if none exist (idempotent)
- `system: true` annotation protects from accidental deletion

### 12.3 SPI Evaluator Compatibility

- Interface versioned via `SecurityPolicyEvaluator` CRD `spec.version`
- Breaking changes require new evaluator name (e.g., `pod-security-v2`)

---

## 13. Security Considerations

| Concern | Mitigation |
|---------|------------|
| Webhook fail-open | `failurePolicy: Fail` + OperatorCore HA (Contract 4) |
| SPI evaluator supply chain | Built-in evaluators compiled in; external adapters optional, pinned versions |
| Audit tampering | Append-only anchor chain (SHA-256 linked); immutable API |
| Cross-tenant data leak | Tenant scope enforced at evaluation + AggregationAPI RBAC |
| Secret exposure in audit | Input sanitization (R5.4); no secrets in PolicyDecision |
| DoS via evaluation timeout | Per-policy timeout (max 30s); total admission budget |
| Privilege escalation | Least-privilege RBAC; no Secret access; non-root containers |

---

## 14. Open Implementation Decisions

1. **Custom Evaluator Sandboxing** — Currently same-process with timeout. Future: WASM sandbox for stronger isolation.
2. **Policy Decision Retention** — Audit chain permanent; async archive to ComplianceMapper per tenant retention policy.
3. **Priority Uniqueness Enforcement** — Currently webhook-validated (R1.4). Consider controller-enforced unique index.
4. **External Adapter Protocol** — Currently HTTP/JSON. Future: gRPC for lower latency.
5. **Multi-Cluster Policy Sync** — Not in U5 scope; U11/U12 may address.