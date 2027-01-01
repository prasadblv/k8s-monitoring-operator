# U5 SecurityPolicyEngine — Security Design

Derived from NFR Requirements: SR1-SR10, NFR3.1-NFR3.7, project.md Forbidden/Mandated.

**Consumes:** [[security-requirements]], [[reliability-requirements]], [[observability-requirements]], [[tech-stack-decisions]], [[functional-spec]], [[contract-summary]]

---

## SD1 — Fail-Closed Architecture (SR1, NFR3.1, Project.md Forbidden)

### SD1.1 — Fail-Closed at Every Boundary

```
┌────────────────────────────────────────────────────────────────────┐
│                    ADMISSION REQUEST                                │
└─────────────────────────────┬──────────────────────────────────────┘
                              ▼
┌────────────────────────────────────────────────────────────────────┐
│  1. INPUT VALIDATION                                              │
│     └─ Invalid request → DENY (400)                               │
└─────────────────────────────┬──────────────────────────────────────┘
                              ▼
┌────────────────────────────────────────────────────────────────────┐
│  2. POLICY CACHE LOOKUP                                           │
│     └─ Cache miss/err → Full CRD list rebuild → DENY if empty     │
└─────────────────────────────┬──────────────────────────────────────┘
                              ▼
┌────────────────────────────────────────────────────────────────────┐
│  3. EVALUATION PIPELINE (per policy)                              │
│     ├─ SPI Health Check → FAIL → DENY (unless allowIncompleteCheck)│
│     ├─ Timeout (5s/30s) → FAIL → DENY                             │
│     ├─ Panic Recovery → FAIL → DENY                               │
│     └─ Evaluator Error → FAIL → DENY (unless allowIncompleteCheck)│
└─────────────────────────────┬──────────────────────────────────────┘
                              ▼
┌────────────────────────────────────────────────────────────────────┐
│  4. AUDIT WRITE                                                   │
│     └─ Anchor chain write FAIL → DENY (BR9.2)                     │
└─────────────────────────────┬──────────────────────────────────────┘
                              ▼
┌────────────────────────────────────────────────────────────────────┐
│  5. RESPONSE                                                      │
│     └─ ALLOW only if ALL policies return ALLOW/WAIVED/AUDIT       │
└────────────────────────────────────────────────────────────────────┘
```

### SD1.2 — No Fail-Open Paths

| Failure Point | Behavior | Code Reference |
|---------------|----------|----------------|
| Invalid AdmissionReview | DENY (400) | `Admit()` input validation |
| Policy cache miss | Rebuild from CRD; DENY if empty | `PolicyCache.GetActive()` |
| SPI evaluator unhealthy | DENY (unless `allowIncompleteCheck`) | `FailClosedWrapper.Evaluate()` |
| Evaluation timeout | DENY (context deadline) | `context.WithTimeout()` |
| Evaluator panic | Recovered → DENY | `FailClosedWrapper` panic recovery |
| Evaluator error | DENY (unless `allowIncompleteCheck`) | `FailClosedWrapper.Evaluate()` |
| Audit write failure | DENY (BR9.2) | `AuditWriter.Write()` |
| Webhook timeout (10s) | K8s kills request → DENY | `failurePolicy: Fail` |

### SD1.3 — allowIncompleteCheck Escape Hatch (SR1.3)

```go
type SecurityPolicySpec struct {
    // ... other fields
    AllowIncompleteCheck bool `json:"allowIncompleteCheck,omitempty"` // default: false
}

func (p *SecurityPolicy) AllowIncompleteCheck() bool {
    return p.Spec.AllowIncompleteCheck
}

// Usage in FailClosedWrapper:
if err != nil {
    if policy.AllowIncompleteCheck() {
        return PolicyEvaluationResult{Decision: ALLOW, Reason: "Incomplete check permitted"}, nil
    }
    return PolicyEvaluationResult{Decision: DENY, Reason: err.Error()}, nil
}
```

**Security Control:** Only cluster-admin can set `allowIncompleteCheck=true` (RBAC validation in webhook).

### SD1.4 — RBAC Enforcement for allowIncompleteCheck (SR1.3)

A validating webhook enforces that only users with `cluster-admin` role (or explicit `security-policy-admin` ClusterRole) can set `allowIncompleteCheck=true`:

```go
func (v *SecurityPolicyValidator) ValidateCreate(ctx context.Context, policy *SecurityPolicy) error {
    if policy.Spec.AllowIncompleteCheck {
        // Check if user has cluster-admin or security-policy-admin role
        if !v.authorizer.HasClusterAdmin(ctx) && !v.authorizer.HasRole(ctx, "security-policy-admin") {
            return fmt.Errorf("allowIncompleteCheck requires cluster-admin or security-policy-admin role")
        }
    }
    return nil
}
```

**Webhook Configuration:**
```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: security-policy-engine-validation
webhooks:
- name: security-policy-validation.monitoring.platform.io
  rules:
  - apiGroups: ["monitoring.platform.io"]
    apiVersions: ["v1alpha1"]
    resources: ["securitypolicies"]
    operations: ["CREATE", "UPDATE"]
    scope: "Cluster"
  failurePolicy: Fail
  clientConfig:
    service:
      name: security-policy-engine-webhook
      namespace: monitoring-system
      path: /api/v1/validation/security-policy
  admissionReviewVersions: ["v1"]
  sideEffects: None
  timeoutSeconds: 10
```

---


## SD2 — Defense in Depth (SR2, NFR3.2)

### SD2.1 — Container Hardening (SR2.2)

**Base Image:** `gcr.io/distroless/static:nonroot` (no shell, no package manager, no libc)

**Security Context (Deployment):**
```yaml
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  readOnlyRootFilesystem: true
  allowPrivilegeEscalation: false
  capabilities:
    drop: ["ALL"]
  seccompProfile:
    type: RuntimeDefault
```

**Pod Security Standards:** Evaluated by own `pod-security` evaluator at `restricted` level.

### SD2.2 — Network Policies (SR2.4)

```yaml
# Webhook pod egress
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: security-policy-engine-egress
spec:
  podSelector:
    matchLabels:
      app: security-policy-engine
  policyTypes: [Egress]
  egress:
  - to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: kube-system
      ports:
      - protocol: TCP
        port: 443  # API server
    - namespaceSelector:
        matchLabels:
          monitoring.platform.io/name: kafka
      ports:
      - protocol: TCP
        port: 9092  # Kafka
  - to:
    - podSelector:
        matchLabels:
          app: etcd
      ports:
      - protocol: TCP
        port: 2379
  # DNS (restricted to kube-system where CoreDNS runs)
  - to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: kube-system
      ports:
      - protocol: UDP
        port: 53
```

### SD2.3 — RBAC Least Privilege (SR2.1, NFR3.2)

```yaml
# ClusterRole for controller
rules:
- apiGroups: ["monitoring.platform.io"]
  resources: ["securitypolicies", "securitypolicyevaluators", "auditanchors"]
  verbs: ["get", "list", "watch", "create", "update", "patch"]
- apiGroups: ["monitoring.platform.io"]
  resources: ["securitypolicies/status", "securitypolicyevaluators/status", "auditanchors/status"]
  verbs: ["get", "update", "patch"]
- apiGroups: ["admissionregistration.k8s.io"]
  resources: ["validatingwebhookconfigurations", "mutatingwebhookconfigurations"]
  verbs: ["get", "list", "watch", "create", "update", "patch"]
- apiGroups: [""]
  resources: ["configmaps", "secrets"]
  verbs: ["get", "list", "watch"]  # Only for CA bundles, TrustedRootRefs
  resourceNames: ["operator-core-webhook-ca", "trusted-roots-*"]
```

**Forbidden (Project.md):**
- ❌ No `secrets` list/watch/delete (except named CA bundles)
- ❌ No wildcard (`*`) resources
- ❌ No `deletecollection`
- ❌ No `cluster-admin` escalation
- ❌ No `impersonate` users/groups/serviceaccounts

### SD2.4 — No AGPL in Operator Binary (SR2.3, Project.md Mandated)

**Enforcement:**
- `license-check` tool in CI (TSD7)
- All dependencies scanned; AGPL → build failure
- Grafana deployed separately (U3); never linked into operator binary
- Cosign/sigstore libraries are Apache-2.0

---

## SD3 — TLS & Secrets Management (SR3, NFR3.3)

### SD3.1 — mTLS Everywhere

| Connection | TLS Config | CA Source |
|------------|------------|-----------|
| Webhook ← K8s API server | mTLS (cert-manager) | OperatorCore CA |
| Webhook → SPI adapter | mTLS | OperatorCore CA |
| Webhook → AuditAnchor (etcd) | mTLS (K8s native) | K8s PKI |
| Controller → K8s API | mTLS (K8s native) | K8s PKI |
| SPI adapter health check | mTLS | OperatorCore CA |

**Certificate Rotation:** cert-manager issues 90-day certs; auto-renewal 30 days before expiry; no restart required (cert-manager injects updated certs).

### SD3.2 — Secrets Handling (SR3.3)

| Secret Type | Storage | Rotation |
|-------------|---------|----------|
| Webhook TLS cert/key | cert-manager Secret | Auto (cert-manager) |
| SPI adapter TLS cert/key | cert-manager Secret | Auto (cert-manager) |
| Trusted root certs (fulcio/rekor) | ConfigMap (`trusted-roots-*`) | Manual/OperatorConfig |
| Kafka SASL credentials | Secret (external) | External |

**No application secrets** in code or manifests. All TLS via cert-manager.

---

## SD4 — Supply Chain Security (SR4, NFR3.4, NFR3.5, NFR3.6)

### SD4.1 — CI Security Gates

```yaml
# .github/workflows/security.yml
jobs:
  security-gates:
    steps:
    - name: govulncheck
      run: govulncheck ./...
    - name: golangci-lint (with gosec)
      run: golangci-lint run ./...
    - name: Trivy image scan
      uses: aquasecurity/trivy-action@master
      with:
        image-ref: ${{ env.REGISTRY }}/security-policy-engine:${{ github.sha }}
        severity: CRITICAL,HIGH
    - name: Syft SBOM
      uses: anchore/sbom-action@v0
    - name: Cosign sign
      uses: sigstore/cosign-installer@v3
      with:
        cosign-release: 'v2.4'
    - name: License check
      run: |
        go install github.com/uw-labs/license-check@latest
        license-check ./...
        # Fails on AGPL in operator binary
```

### SD4.2 — Vulnerability Response (NFR3.5)

| Severity | Patch Target | Process |
|----------|--------------|---------|
| CRITICAL | ≤ 7 days | Emergency release; SECURITY.md advisory |
| HIGH | ≤ 7 days | Scheduled release; SECURITY.md advisory |
| MEDIUM | ≤ 30 days | Next minor release |
| LOW | ≤ 90 days | Next minor release |

**Exception Process:** Documented in `SECURITY.md`; requires justification, owner, expiry; auto-expires.

### SD4.3 — Posture Scanning (NFR3.6)

**Integrated Scanners:**
- `kube-bench` — CIS Kubernetes Benchmark
- `kubescape` — NSA/Kubescape controls
- `trivy` — Config audit (K8s manifests, Helm charts)

**Execution:** Scheduled CronJob in cluster; results via Contract 25 to ComplianceMapper (U14).

---

## SD5 — Audit & Immutability (SR5, NFR3.7, NFR4.3, NFR9.2)

### SD5.1 — AuditAnchor Chain Design (SR5.1, SR5.2)

```go
type AuditAnchor struct {
    metav1.TypeMeta   `json:",inline"`
    metav1.ObjectMeta `json:"metadata,omitempty"`

    DecisionUID   string `json:"decisionUid"`   // Links to PolicyDecision
    PrevHash      string `json:"prevHash"`      // SHA-256 of previous anchor
    PayloadHash   string `json:"payloadHash"`   // SHA-256 of PolicyDecision JSON
    TenantID      string `json:"tenantId"`
    ClusterID     string `json:"clusterId"`
    Sequence      int64  `json:"sequence"`      // Monotonic per (tenantId, clusterId)
    Timestamp     metav1.Time `json:"timestamp"`
}
```

**Tamper Evidence:**
- `PrevHash = SHA256(prev.PayloadHash + prev.PrevHash)`
- Genesis anchor: `PrevHash = ""` (empty string)
- Validating webhook rejects UPDATE/DELETE on AuditAnchor
- Verification CLI: `distctl audit verify --tenant <id>`

### SD5.2 — Input Sanitization (SR5.3)

```go
func sanitizeInputs(inputs map[string]interface{}) map[string]interface{} {
    sensitivePatterns := []string{
        "secret", "token", "password", "key", "credential",
        "authorization", "apikey", "accesskey", "private",
    }
    
    sanitized := make(map[string]interface{})
    for k, v := range inputs {
        lower := strings.ToLower(k)
        isSensitive := false
        for _, pattern := range sensitivePatterns {
            if strings.Contains(lower, pattern) {
                isSensitive = true
                break
            }
        }
        if isSensitive {
            sanitized[k] = "<redacted>"
        } else {
            sanitized[k] = v
        }
    }
    return sanitized
}
```

### SD5.3 — Retention & Right to Erasure (SR5.4, SR5.5, NFR9.2, NFR9.3)

| Data | Retention | Erasure |
|------|-----------|---------|
| AuditAnchor chain | ≥ 90 days default (configurable per tenant) | Tenant deletion API purges tenant's anchors |
| PolicyDecision (Kafka) | Per tenant policy (Contract 25) | Tenant deletion purges Kafka partitions |
| Audit logs (stdout) | Log rotation (7 days) | N/A (no PII in logs) |

---

## SD6 — Multi-Tenancy Isolation (SR6, NFR3.2, NFR5.2)

### SD6.1 — Policy Scope Enforcement

```go
func (p *Pipeline) evaluatePolicy(ctx context.Context, policy SecurityPolicy, req PolicyEvaluationRequest) (PolicyEvaluationResult, error) {
    // Scope check
    if policy.Scope == TenantScope && policy.TenantRef != req.TenantScope {
        return PolicyEvaluationResult{}, fmt.Errorf("cross-tenant policy reference forbidden")
    }
    // ... evaluate
}
```

### SD6.2 — RBAC for Tenant Policies

| Role | Permissions |
|------|-------------|
| `tenant-operator` | Create/update tenant-scoped policies in own tenant |
| `tenant-viewer` | Read policies in own tenant |
| `cluster-admin` | All policies (cluster + tenant) |

### SD6.3 — Audit Query Isolation

Contract 11 `/api/v1/security/policy-status` enforces `tenantId` filter; cross-tenant queries return 403.

---

## SD7 — SPI Security (SR7, NFR3.2)

### SD7.1 — Evaluator Registration

```go
type SecurityPolicyEvaluator struct {
    Name        string            `json:"name"`         // Unique
    Type        EvaluatorType     `json:"type"`         // BuiltIn | External
    Endpoint    string            `json:"endpoint,omitempty"` // For External
    TLSConfig   *TLSConfig        `json:"tlsConfig,omitempty"`
}
```

**Registration:**
- Built-in: Compiled into binary; registered at startup
- External: Via `SecurityPolicyEvaluator` CRD; controller watches and registers
- **Override Protection**: CRD with same `Name()` as built-in → **REJECTED** (security control)
  - Built-in evaluators (`pod-security`, `workload-admission`, `registry-allowlist`, `image-provenance`) are immutable
  - External adapters must use unique names (e.g., `opa-gatekeeper`, `kyverno-custom`)
  - Validation webhook rejects CRD CREATE/UPDATE that conflicts with built-in names

### SD7.2 — External Adapter mTLS (SR7.2)

```yaml
apiVersion: monitoring.platform.io/v1alpha1
kind: SecurityPolicyEvaluator
metadata:
  name: opa-gatekeeper
spec:
  type: External
  endpoint: https://opa-gatekeeper.security-policy.svc:8443
  tlsConfig:
    caBundleRef: operator-core-webhook-ca
    clientCertRef: opa-client-cert
```

### SD7.3 — Health Check Contract (SR7.4)

```go
// External adapter MUST implement:
GET /health
// Response:
200 OK: {"status": "healthy"}
503: {"status": "unhealthy", "reason": "..."}
```

---

## SD8 — Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  security:
    failClosed: true                     # SD1.1 (immutable)
    allowIncompleteCheckDefault: false   # SD1.3
    sanitizeAuditInputs: true            # SD5.2
    auditRetentionDays: 90               # SD5.3
    networkPolicy:
      enabled: true                      # SD2.2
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
    externalAdapterTLS: true             # SD7.2
    wasmSandbox:
      enabled: false                     # Future
  audit:
    sanitizeInputs: true                 # SD5.2
    anchorChainEnabled: true             # SD5.1
  compliance:
    postureScanning:
      enabled: true
      schedule: "0 2 * * *"              # Daily 2AM
      scanners: [kube-bench, kubescape]
```

---

## SD9 — Traceability

| Requirement | Design Solution |
|-------------|-----------------|
| SR1.1-SR1.5 | Fail-closed at every boundary; no fail-open paths |
| SR2.1-SR2.5 | Least-privilege RBAC; network policies; container hardening; no AGPL |
| SR3.1-SR3.4 | mTLS everywhere; cert-manager rotation; no hardcoded secrets |
| SR4.1-SR4.8 | CI gates (govulncheck, gosec, Trivy, Syft, Cosign, license-check); vuln response; posture scanning |
| SR5.1-SR5.5 | AuditAnchor chain (SHA-256); sanitization; retention; right-to-erasure |
| SR6.1-SR6.4 | Scope enforcement; tenant RBAC; audit isolation |
| SR7.1-SR7.4 | Dual registration (built-in + CRD); mTLS; health contract |
| NFR3.1 | Fail-closed gate (SD1) |
| NFR3.2 | Least privilege, hardening, network policies (SD2) |
| NFR3.3 | TLS, secrets management (SD3) |
| NFR3.4 | CI security gates (SD4.1) |
| NFR3.5 | Vuln response process (SD4.2) |
| NFR3.6 | Posture scanning (SD4.3) |
| NFR3.7 | Auditable decisions; waiver visibility (SD5) |
| NFR3.7 | Waiver/bypass paths visible in audit (SD5) |