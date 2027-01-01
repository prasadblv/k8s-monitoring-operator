# U5 SecurityPolicyEngine — Domain Entities

This document defines the core domain entities for the SecurityPolicyEngine unit (u5-security-policy-engine). Each entity includes its identifier, attributes, relationships, and invariants.

## Entity Catalogue

### 1. SecurityPolicy

**Summary:** The central policy object defining a declarative security rule enforced at admission.

**Identifier:** `policyUid` (string, UUIDv7, generated at creation)

**Attributes:**

| Attribute | Type | Required | Description |
|-----------|------|----------|-------------|
| `policyUid` | string | Yes | Unique immutable identifier (UUIDv7) |
| `name` | string | Yes | Human-readable name, unique within scope |
| `kind` | PolicyKind | Yes | Type of policy (see PolicyKind enum) |
| `spec` | PolicySpec | Yes | Policy-specific configuration (validated by kind) |
| `scope` | PolicyScope | Yes | Tenant-scoped or cluster-wide |
| `tenantRef` | string | Conditional | Tenant UID when scope=tenant; empty when cluster |
| `status` | PolicyStatus | Yes | Current lifecycle state |
| `decisionMode` | DecisionMode | Yes | How evaluation results affect admission |
| `priority` | int32 | Yes | Evaluation order (lower = earlier); default 100 |
| `allowIncompleteCheck` | bool | No | Permit admission when evaluation cannot complete (default false, fail-closed) |
| `createdAt` | datetime | Yes | RFC3339 timestamp |
| `updatedAt` | datetime | Yes | RFC3339 timestamp |
| `version` | string | Yes | Semantic version for optimistic locking |

**PolicyKind Enum:**
- `PodSecurity` — Pod Security Standards (restricted/baseline/privileged) mapping
- `WorkloadAdmission` — Generic workload shape/property constraints
- `RegistryAllowlist` — Container image registry allow/deny lists
- `ImageProvenance` — Image signature/provenance verification (cosign/sigstore)
- `Custom` — SPI-backed custom policy evaluator

**PolicyScope Enum:**
- `Tenant` — Scoped to a single tenant (requires tenantRef)
- `Cluster` — Cluster-wide (tenantRef empty)

**DecisionMode Enum:**
- `Enforce` — Deny admission on violation (default)
- `Audit` — Log violation but allow admission (dry-run)
- `Warn` — Annotate workload with warning but allow

**PolicyStatus Enum:**
- `Pending` — Awaiting validation/webhook registration
- `Active` — Enforced at admission
- `Suspended` — Temporarily disabled (retained for audit)
- `Failed` — Validation or registration error
- `Deleting` — Deletion in progress

**Relationships:**
- **Owned by:** SecurityPolicyEngine
- **References:** Tenant (via tenantRef, owned by TenancyManager) — many-to-one
- **Referenced by:** VulnerabilityGatePolicy (Contract 5), ComplianceMapper (Contract 25)

**Invariants:**
- `name` unique within (scope, tenantRef) — enforced by webhook validation
- `spec` structure validated against `kind` at creation/update (CRD validation + webhook)
- `priority` must be unique within same scope/tenant for same `kind` — enforced by webhook
- `decisionMode` = `Audit` or `Warn` only permitted when explicitly configured (secure-by-default = `Enforce`)
- Cluster-scoped policies require cluster-admin RBAC; tenant-scoped require tenant operator/admin

---

### 2. PolicySpec (Polymorphic Value Object)

**Summary:** Kind-specific policy configuration. Validated by kind-specific webhook validators.

**Variants by PolicyKind:**

#### PodSecuritySpec
```go
type PodSecuritySpec struct {
    Level             string   `json:"level"`              // restricted|baseline|privileged
    Exemptions        []string `json:"exemptions,omitempty"` // runtimeClass, namespace labels
    Version           string   `json:"version,omitempty"`    // PSS version (default: latest)
}
```

#### WorkloadAdmissionSpec
```go
type WorkloadAdmissionSpec struct {
    Rules []AdmissionRule `json:"rules"`
}

type AdmissionRule struct {
    FieldPath   string `json:"fieldPath"`             // JSONPath into workload (e.g., "spec.template.spec.containers[*].securityContext.privileged")
    Operator    string `json:"operator"`              // Equals, NotEquals, In, NotIn, Exists, NotExists, Regex
    Values      []string `json:"values,omitempty"`
    Message     string `json:"message"`               // Denial reason template
}
```

#### RegistryAllowlistSpec
```go
type RegistryAllowlistSpec struct {
    Allowlist []string `json:"allowlist,omitempty"`  // Registry hostnames (e.g., "ghcr.io", "*.ecr.amazonaws.com")
    Denylist  []string `json:"denylist,omitempty"`   // Explicit deny (takes precedence)
    AllowEmpty  bool   `json:"allowEmpty,omitempty"` // Allow images with no registry prefix (default false)
}
```

#### ImageProvenanceSpec
```go
type ImageProvenanceSpec struct {
    RequireSignatures   bool     `json:"requireSignatures"`             // Require cosign signatures
    TrustedRootRefs     []string `json:"trustedRootRefs,omitempty"`     // ConfigMap names containing trusted root certs/keys (fulcio/rekor roots)
    TransparencyLog     bool     `json:"transparencyLog,omitempty"`     // Require Rekor/transparency log entry
    AllowUnsigned       bool     `json:"allowUnsigned,omitempty"`       // Permit unsigned if explicitly allowed (default false)
}
```

**TrustedRootRefs Resolution:** Each string references a ConfigMap in the operator namespace (e.g., `trusted-roots-fulcio`, `trusted-roots-rekor`). ConfigMap keys: `root.pem` (PEM certificate), `root.pub` (public key). Controller watches ConfigMaps for changes and refreshes verifier key cache within 30s (matches SPI health check interval).

#### CustomSpec (SPI-backed)
```go
type CustomSpec struct {
    EvaluatorRef   string            `json:"evaluatorRef"`            // Registered SPI evaluator name
    Config         map[string]string `json:"config,omitempty"`        // Evaluator-specific configuration
    TimeoutSeconds int32             `json:"timeoutSeconds,omitempty"` // Evaluation timeout (default 5s, max 30s)
}
```

**Validation Rules:**
- Exactly one variant present based on `SecurityPolicy.kind`
- Webhook validates variant structure matches `kind`
- Unknown fields rejected (strict schema)

---

### 3. PolicyEvaluationRequest / PolicyEvaluationResult

**Summary:** SPI contract types for policy evaluation at admission (Contract 5).

**PolicyEvaluationRequest:**
```go
type PolicyEvaluationRequest struct {
    Workload     map[string]interface{} `json:"workload"`      // AdmissionReview request.object
    TenantScope  string                 `json:"tenantScope"`   // Tenant UID or "cluster"
    Image        string                 `json:"image,omitempty"` // Primary container image
    Annotations  map[string]string      `json:"annotations,omitempty"`
}
```

**PolicyEvaluationResult:**
```go
type PolicyEvaluationResult struct {
    Decision       Decision      `json:"decision"`       // ALLOW | DENY | WAIVED
    Reason         string        `json:"reason"`         // Human-readable reason
    PolicyID       string        `json:"policyId"`       // policyUid
    Severity       Severity      `json:"severity,omitempty"` // CRITICAL|HIGH|MEDIUM|LOW|INFO
    AffectedPackages []PackageRef `json:"affectedPackages,omitempty"`
    EvaluatorName  string        `json:"evaluatorName,omitempty"` // SPI evaluator that produced result
    Metadata       map[string]string `json:"metadata,omitempty"` // Extensible metadata
}
```

**Decision Enum:**
- `ALLOW` — Workload complies
- `DENY` — Workload violates policy; admission denied
- `WAIVED` — Violation exists but waiver applies (recorded in audit)

**Severity Enum:** `CRITICAL`, `HIGH`, `MEDIUM`, `LOW`, `INFO`

---

### 4. SecurityPolicySPI (Extension Point)

**Summary:** Interface for pluggable policy evaluators, scanners, and external frameworks.

**Interface:**
```go
type SecurityPolicyEvaluator interface {
    // Name returns the unique evaluator name (matches CustomSpec.EvaluatorRef)
    Name() string
    
    // Kind returns the PolicyKind this evaluator handles (must be Custom)
    Kind() PolicyKind
    
    // Evaluate performs the policy check
    Evaluate(ctx context.Context, req PolicyEvaluationRequest) (PolicyEvaluationResult, error)
    
    // ValidateConfig validates evaluator-specific config at policy registration
    ValidateConfig(config map[string]string) error
    
    // HealthCheck returns evaluator health status
    HealthCheck(ctx context.Context) error
}
```

**Registration:**
- Evaluators register at startup via `SPIRegistry.Register(evaluator)`
- Built-in evaluators: `pod-security`, `workload-admission`, `registry-allowlist`, `image-provenance`
- External adapters: `opa-gatekeeper`, `kyverno` (optional, loaded when configured)
- Health checks run periodically; unhealthy evaluators trigger fail-closed per policy config

**Reference Implementations (built-in):**
1. `pod-security` — Maps PSS levels to admission checks
2. `workload-admission` — JSONPath-based rule engine
3. `registry-allowlist` — Registry hostname matching
4. `image-provenance` — Cosign/sigstore verification

---

### 5. PolicyDecision (Audit & Async Event)

**Summary:** Immutable audit record for every admission/policy decision (Contract 25, FR7.4, NFR3.7).

**Attributes:**
```go
type PolicyDecision struct {
    DecisionUID   string                 `json:"decisionUid"`   // UUIDv7
    TenantID      string                 `json:"tenantId"`      // Tenant UID or "cluster"
    ClusterID     string                 `json:"clusterId"`     // ManagedCluster UID
    Namespace     string                 `json:"namespace"`     // Target namespace
    Workload      string                 `json:"workload"`      // Workload name (kind/name)
    Pod           string                 `json:"pod,omitempty"` // Pod name if created
    Actor         ActorRef               `json:"actor"`         // User/ServiceAccount that triggered
    PolicyID      string                 `json:"policyId"`      // policyUid
    PolicyVersion string                 `json:"policyVersion"` // SecurityPolicy.version at decision time
    Action        string                 `json:"action"`        // CREATE|UPDATE|DELETE|CONNECT
    Decision      Decision               `json:"decision"`      // ALLOW|DENY|WAIVED
    Reason        string                 `json:"reason"`        // Detailed reason
    Inputs        map[string]interface{} `json:"inputs"`        // Evaluation inputs (sanitized)
    Timestamp     time.Time              `json:"timestamp"`     // RFC3339
    WaiverRef     string                 `json:"waiverRef,omitempty"` // Waiver UID if WAIVED
}

type ActorRef struct {
    Kind string `json:"kind"` // User|ServiceAccount|Group
    Name string `json:"name"`
}
```

**Relationships:**
- **Produced by:** SecurityPolicyEngine (at admission evaluation)
- **Consumed by:** ComplianceMapper (Contract 25 async), AggregationAPI (Contract 11 sync)
- **Stored in:** Audit anchor chain (tamper-evident, append-only)

**Invariants:**
- Immutable once written (enforced by audit anchor chain)
- `decisionUid` globally unique
- `timestamp` monotonically increasing per tenant/cluster
- Sanitized inputs: no secrets, tokens, or credentials in `inputs`

---

### 6. AdmissionWebhookRegistration (Contract 4)

**Summary:** Synchronizes SecurityPolicyEngine webhook registration with OperatorCore.

**Attributes (from Contract 4):**
- `name` — Webhook name (e.g., "security-policy-engine")
- `path` — Admission path (default: `/api/v1/admission/security-policy`)
- `failurePolicy` — `Fail` (fail-closed)
- `timeoutSeconds` — 10s (configurable 1-30)
- `replicas` — Minimum 2 (HA)
- `caBundleRef` — Reference to OperatorCore-managed CA

**Lifecycle:**
- Created when first SecurityPolicy becomes `Active` in scope
- Updated when webhook config changes (path, timeout, replicas)
- Deleted when no Active policies remain in scope

---

### 7. AuditAnchor (Audit Chain Storage)

**Summary:** Immutable, append-only audit anchor record forming a tamper-evident chain for PolicyDecision records.

**Identifier:** `anchorUid` (string, UUIDv7, generated at write)

**Attributes:**

| Attribute | Type | Required | Description |
|-----------|------|----------|-------------|
| `anchorUid` | string | Yes | Unique immutable identifier (UUIDv7) |
| `decisionUid` | string | Yes | Reference to PolicyDecision.decisionUid |
| `prevHash` | string | Yes | SHA-256 hash of previous AuditAnchor in chain (empty for genesis) |
| `payloadHash` | string | Yes | SHA-256 hash of PolicyDecision payload |
| `tenantId` | string | Yes | Tenant UID or "cluster" |
| `clusterId` | string | Yes | ManagedCluster UID |
| `sequence` | int64 | Yes | Monotonic sequence number per (tenantId, clusterId) |
| `timestamp` | datetime | Yes | RFC3339 timestamp (assigned by AuditWriter at write) |

**Invariants:**
- `prevHash` chain integrity: `SHA256(prevAnchor.payloadHash + prevAnchor.prevHash)` must match current `prevHash`
- `sequence` strictly increasing per (tenantId, clusterId)
- `CREATE` only via Kubernetes API; `UPDATE`/`DELETE` rejected by validating webhook
- Written by AuditWriter sidecar in each webhook pod; no leader election
- Genesis anchor (first in chain) has `prevHash = ""` (empty string)

---

## Entity Relationship Diagram

```
┌─────────────────┐       ┌──────────────────┐       ┌──────────────────┐
│    Tenant       │◄──────│  SecurityPolicy  │──────►│ PolicyDecision   │
│  (TenancyMgr)   │       │   (SecurityPolicy│       │  (Audit/Async)   │
└─────────────────┘       │    Engine)       │       └────────┬─────────┘
                          └────────┬─────────┘                │
                                   │                          │
                    ┌──────────────┼──────────────┐          │
                    ▼              ▼              ▼          ▼
            ┌─────────────┐ ┌─────────────┐ ┌─────────┐ ┌──────────┐
            │  SPI        │ │ Vulnerability│ │Aggrega- │ │Compliance│
            │ Evaluators  │ │    Gate     │ │tionAPI  │ │  Mapper  │
            │ (CustomSpec)│ │ (Contract 5)│ │(Contract│ │(Contract│
            └─────────────┘ └─────────────┘ │ 11)     │ │  25)     │
                                            └─────────┘ └──────────┘
```

---

## CRD Mapping

| Entity | CRD Kind | API Version | Scope | Owner Unit |
|--------|----------|-------------|-------|------------|
| SecurityPolicy | `SecurityPolicy` | `monitoring.platform.io/v1alpha1` | Cluster | U5 |
| SecurityPolicySPI (config) | `SecurityPolicyEvaluator` | `monitoring.platform.io/v1alpha1` | Cluster | U5 |
| AuditAnchor (audit chain) | `AuditAnchor` | `monitoring.platform.io/v1alpha1` | Cluster | U5 |

*Generated CRDs include: validation markers, conversion webhooks, status subresource, and `kubebuilder:printcolumn` for CLI.*