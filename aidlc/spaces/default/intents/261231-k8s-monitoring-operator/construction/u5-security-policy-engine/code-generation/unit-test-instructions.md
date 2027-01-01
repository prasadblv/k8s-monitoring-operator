# U5 SecurityPolicyEngine — Unit Test Instructions

**Unit:** u5-security-policy-engine
**Phase:** Construction
**Stage:** Code Generation
**Test Strategy:** Comprehensive

---

## 1. Test Organization

### 1.1 Test File Naming Convention
- Unit tests: `<package>/*_test.go` (co-located with source)
- Integration tests: `<package>/integration_test.go` (build tag `integration`)
- BDD tests: `<package>/bdd_test.go` (build tag `bdd`)

### 1.2 Test Dependencies
```go
// Unit tests
import (
    "testing"
    "github.com/stretchr/testify/assert"
    "github.com/stretchr/testify/require"
    "github.com/google/go-cmp/cmp"
)

// Integration tests (envtest)
import (
    "testing"
    "sigs.k8s.io/controller-runtime/pkg/envtest"
    "sigs.k8s.io/controller-runtime/pkg/client"
)

// BDD tests (Ginkgo)
import (
    . "github.com/onsi/ginkgo/v2"
    . "github.com/onsi/gomega"
)
```

---

## 2. Unit Test Categories

### 2.1 Policy Spec Validation Tests

**File:** `api/v1alpha1/securitypolicy_types_test.go`

```go
func TestSecurityPolicySpecValidation(t *testing.T) {
    tests := []struct{
        name        string
        kind        string
        spec        map[string]interface{}
        expectError bool
    }{
        {
            name: "valid PodSecurity spec",
            kind: "PodSecurity",
            spec: map[string]interface{}{
                "level": "restricted",
            },
            expectError: false,
        },
        {
            name: "invalid PodSecurity level",
            kind: "PodSecurity",
            spec: map[string]interface{}{
                "level": "invalid",
            },
            expectError: true,
        },
        {
            name: "valid WorkloadAdmission spec",
            kind: "WorkloadAdmission",
            spec: map[string]interface{}{
                "rules": []interface{}{
                    map[string]interface{}{
                        "fieldPath": "spec.template.spec.containers[*].securityContext.privileged",
                        "operator": "Equals",
                        "values": []string{"true"},
                        "message": "privileged containers not allowed",
                    },
                },
            },
            expectError: false,
        },
        {
            name: "valid RegistryAllowlist spec",
            kind: "RegistryAllowlist",
            spec: map[string]interface{}{
                "allowlist": []string{"ghcr.io", "*.ecr.amazonaws.com"},
                "denylist":  []string{"bad.registry.com"},
                "allowEmpty": false,
            },
            expectError: false,
        },
        {
            name: "valid ImageProvenance spec",
            kind: "ImageProvenance",
            spec: map[string]interface{}{
                "requireSignatures": true,
                "trustedRootRefs": []string{"trusted-roots-fulcio", "trusted-roots-rekor"},
                "transparencyLog": true,
                "allowUnsigned": false,
            },
            expectError: false,
        },
        {
            name: "valid Custom spec",
            kind: "Custom",
            spec: map[string]interface{}{
                "evaluatorRef": "my-custom-evaluator",
                "config": map[string]string{
                    "threshold": "0.8",
                },
                "timeoutSeconds": 10,
            },
            expectError: false,
        },
        {
            name: "Custom spec missing evaluatorRef",
            kind: "Custom",
            spec: map[string]interface{}{
                "config": map[string]string{},
            },
            expectError: true,
        },
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            // Marshal spec to JSON
            specBytes, _ := json.Marshal(tt.spec)
            
            // Create SecurityPolicy with spec
            policy := &v1alpha1.SecurityPolicy{
                Spec: v1alpha1.SecurityPolicySpec{
                    Kind: v1alpha1.PolicyKind(tt.kind),
                    Spec: json.RawMessage(specBytes),
                },
            }
            
            // Validate using webhook validator or direct validation
            err := validateSecurityPolicySpec(policy)
            
            if tt.expectError {
                assert.Error(t, err)
            } else {
                assert.NoError(t, err)
            }
        })
    }
}
```

### 2.2 Priority Uniqueness Tests

**File:** `controller/securitypolicy_controller_test.go`

```go
func TestSecurityPolicyPriorityUniqueness(t *testing.T) {
    // Setup: Create two policies with same scope/kind but different priorities
    // First policy: priority 100
    // Second policy: priority 100 (should be rejected)
    
    // Test that webhook rejects duplicate priority within same (scope, tenantRef, kind)
}
```

### 2.3 allowIncompleteCheck Tests

**File:** `evaluation/fail_closed_test.go`

```go
func TestFailClosedWrapper_AllowIncompleteCheck(t *testing.T) {
    tests := []struct{
        name              string
        policy            *v1alpha1.SecurityPolicy
        evaluatorErr      error
        expectDecision    Decision
        expectReasonContains string
    }{
        {
            name: "allowIncompleteCheck=true permits on error",
            policy: &v1alpha1.SecurityPolicy{
                Spec: v1alpha1.SecurityPolicySpec{
                    AllowIncompleteCheck: true,
                },
            },
            evaluatorErr: fmt.Errorf("evaluator timeout"),
            expectDecision: DecisionAllow,
            expectReasonContains: "Incomplete check permitted",
        },
        {
            name: "allowIncompleteCheck=false denies on error",
            policy: &v1alpha1.SecurityPolicy{
                Spec: v1alpha1.SecurityPolicySpec{
                    AllowIncompleteCheck: false,
                },
            },
            evaluatorErr: fmt.Errorf("evaluator timeout"),
            expectDecision: DecisionDeny,
            expectReasonContains: "Evaluation incomplete",
        },
        {
            name: "allowIncompleteCheck=false denies on panic",
            policy: &v1alpha1.SecurityPolicy{
                Spec: v1alpha1.SecurityPolicySpec{
                    AllowIncompleteCheck: false,
                },
            },
            evaluatorErr: panic("evaluator panic"),
            expectDecision: DecisionDeny,
            expectReasonContains: "Evaluation failed",
        },
        {
            name: "allowIncompleteCheck=true permits on panic",
            policy: &v1alpha1.SecurityPolicy{
                Spec: v1alpha1.SecurityPolicySpec{
                    AllowIncompleteCheck: true,
                },
            },
            evaluatorErr: panic("evaluator panic"),
            expectDecision: DecisionAllow,
            expectReasonContains: "Evaluation error permitted",
        },
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            wrapper := NewFailClosedWrapper(mockRouter)
            
            // Mock evaluator that returns error or panics
            mockEvaluator := &mockEvaluator{
                err: tt.evaluatorErr,
            }
            
            result, err := wrapper.Evaluate(context.Background(), tt.policy, req)
            
            assert.NoError(t, err)
            assert.Equal(t, tt.expectDecision, result.Decision)
            assert.Contains(t, result.Reason, tt.expectReasonContains)
        })
    }
}
```

---

## 3. Integration Tests (envtest)

### 3.1 SecurityPolicy CRD Lifecycle

**File:** `controller/securitypolicy_integration_test.go`

```go
func TestSecurityPolicyCRDLifecycle(t *testing.T) {
    ctx := context.Background()
    
    // 1. CREATE SecurityPolicy
    policy := &v1alpha1.SecurityPolicy{
        ObjectMeta: metav1.ObjectMeta{
            Name: "test-pod-security",
        },
        Spec: v1alpha1.SecurityPolicySpec{
            Kind:         "PodSecurity",
            Scope:        "Cluster",
            DecisionMode: "Enforce",
            Priority:     100,
            Spec: json.RawMessage(`{"level": "restricted"}`),
        },
    }
    
    err := k8sClient.Create(ctx, policy)
    require.NoError(t, err)
    
    // Verify webhook registration created
    eventually(func() bool {
        reg := &v1alpha1.AdmissionWebhookRegistration{}
        err := k8sClient.Get(ctx, types.NamespacedName{Name: "security-policy-engine"}, reg)
        return err == nil
    }).Should(BeTrue())
    
    // 2. UPDATE SecurityPolicy to Suspended
    policy.Status.Phase = "Suspended"
    err = k8sClient.Status().Update(ctx, policy)
    require.NoError(t, err)
    
    // Verify webhook unregistered (if last Active in scope)
    // ...
    
    // 3. DELETE SecurityPolicy
    err = k8sClient.Delete(ctx, policy)
    require.NoError(t, err)
    
    // Verify finalizer cleans up webhook registration
}
```

### 3.2 Admission Evaluation Tests

**File:** `webhook/admission_integration_test.go`

```go
func TestAdmissionEvaluation(t *testing.T) {
    ctx := context.Background()
    
    // Setup: Create SecurityPolicy (PodSecurity restricted)
    policy := &v1alpha1.SecurityPolicy{
        ObjectMeta: metav1.ObjectMeta{Name: "test-pss"},
        Spec: v1alpha1.SecurityPolicySpec{
            Kind:         "PodSecurity",
            Scope:        "Cluster",
            DecisionMode: "Enforce",
            Priority:     100,
            Spec:         json.RawMessage(`{"level": "restricted"}`),
        },
    }
    require.NoError(t, k8sClient.Create(ctx, policy))
    
    // Wait for webhook registration
    waitForWebhookReady(ctx)
    
    tests := []struct{
        name           string
        workload       client.Object
        expectAllowed  bool
        expectReason   string
    }{
        {
            name: "privileged container denied",
            workload: &corev1.Pod{
                ObjectMeta: metav1.ObjectMeta{Name: "privileged-pod", Namespace: "default"},
                Spec: corev1.PodSpec{
                    Containers: []corev1.Container{
                        {Name: "test", Image: "nginx", SecurityContext: &corev1.SecurityContext{Privileged: ptr.To(true)}},
                    },
                },
            },
            expectAllowed: false,
            expectReason: "privileged container",
        },
        {
            name: "non-root container allowed",
            workload: &corev1.Pod{
                ObjectMeta: metav1.ObjectMeta{Name: "nonroot-pod", Namespace: "default"},
                Spec: corev1.PodSpec{
                    SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true)},
                    Containers: []corev1.Container{
                        {Name: "test", Image: "nginx", SecurityContext: &corev1.SecurityContext{RunAsNonRoot: ptr.To(true)}},
                    },
                },
            },
            expectAllowed: true,
            expectReason: "",
        },
        {
            name: "Deployment with privileged container denied",
            workload: &appsv1.Deployment{
                ObjectMeta: metav1.ObjectMeta{Name: "priv-deploy", Namespace: "default"},
                Spec: appsv1.DeploymentSpec{
                    Template: corev1.PodTemplateSpec{
                        Spec: corev1.PodSpec{
                            Containers: []corev1.Container{
                                {Name: "test", Image: "nginx", SecurityContext: &corev1.SecurityContext{Privileged: ptr.To(true)}},
                            },
                        },
                    },
                },
            },
            expectAllowed: false,
            expectReason: "privileged container",
        },
    }
    
    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            req := createAdmissionReview(tt.workload, "CREATE")
            resp := sendAdmissionReview(req)
            
            assert.Equal(t, tt.expectAllowed, resp.Allowed)
            if !tt.expectAllowed {
                assert.Contains(t, resp.Status.Message, tt.expectReason)
            }
        })
    }
}
```

### 3.3 Built-in Evaluator Tests

**File:** `spi/builtin/*_test.go`

```go
func TestPodSecurityEvaluator(t *testing.T) {
    evaluator := NewPodSecurityEvaluator()
    
    tests := []struct{
        name        string
        level       string
        pod         *corev1.Pod
        expectAllow bool
    }{
        {
            name: "restricted denies privileged",
            level: "restricted",
            pod: &corev1.Pod{
                Spec: corev1.PodSpec{
                    Containers: []corev1.Container{
                        {Name: "test", Image: "nginx", SecurityContext: &corev1.SecurityContext{Privileged: ptr.To(true)}},
                    },
                },
            },
            expectAllow: false,
        },
        {
            name: "restricted allows non-root",
            level: "restricted",
            pod: &corev1.Pod{
                Spec: corev1.PodSpec{
                    SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true)},
                    Containers: []corev1.Container{
                        {Name: "test", Image: "nginx", SecurityContext: &corev1.SecurityContext{RunAsNonRoot: ptr.To(true)}},
                    },
                },
            },
            expectAllow: true,
        },
        {
            name: "baseline allows privileged=false",
            level: "baseline",
            pod: &corev1.Pod{
                Spec: corev1.PodSpec{
                    Containers: []corev1.Container{
                        {Name: "test", Image: "nginx", SecurityContext: &corev1.SecurityContext{Privileged: ptr.To(false)}},
                    },
                },
            },
            expectAllow: true,
        },
    }
    
    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            spec := &v1alpha1.PodSecuritySpec{Level: tt.level}
            req := PolicyEvaluationRequest{Workload: tt.pod}
            
            result, err := evaluator.Evaluate(context.Background(), req)
            
            require.NoError(t, err)
            if tt.expectAllow {
                assert.Equal(t, DecisionAllow, result.Decision)
            } else {
                assert.Equal(t, DecisionDeny, result.Decision)
            }
        })
    }
}
```

### 3.4 SPI Registration & External Adapter Tests

**File:** `spi/registry_test.go`

```go
func TestSPIRegistry(t *testing.T) {
    registry := NewSPIRegistry()
    
    // Test built-in registration
    registry.RegisterBuiltin("pod-security", &mockEvaluator{name: "pod-security"})
    evaluator, ok := registry.Get("pod-security")
    assert.True(ok)
    assert.Equal("pod-security", evaluator.Name())
    
    // Test external registration via CRD
    crd := &v1alpha1.SecurityPolicyEvaluator{
        ObjectMeta: metav1.ObjectMeta{Name: "opa-gatekeeper"},
        Spec: v1alpha1.SecurityPolicyEvaluatorSpec{
            Type:     "External",
            Endpoint: "https://opa.example.com:8443",
        },
    }
    
    // Simulate CRD watch event
    registry.OnCRDEvent(watch.Added, crd)
    
    evaluator, ok = registry.Get("opa-gatekeeper")
    assert.True(ok)
    assert.Equal("opa-gatekeeper", evaluator.Name())
    
    // Test override protection
    overrideCRD := &v1alpha1.SecurityPolicyEvaluator{
        ObjectMeta: metav1.ObjectMeta{Name: "pod-security"}, // Built-in name
        Spec: v1alpha1.SecurityPolicyEvaluatorSpec{
            Type:     "External",
            Endpoint: "https://custom.example.com:8443",
        },
    }
    
    registry.OnCRDEvent(watch.Added, overrideCRD)
    
    // Built-in should still be registered, CRD rejected
    evaluator, _ = registry.Get("pod-security")
    assert.Equal("pod-security", evaluator.Name())
}
```

### 3.4 Multi-Tenancy Tests

**File:** `evaluation/pipeline_integration_test.go`

```go
func TestTenantScopeEvaluation(t *testing.T) {
    ctx := context.Background()
    
    // Create tenant-scoped policy
    tenantPolicy := &v1alpha1.SecurityPolicy{
        ObjectMeta: metav1.ObjectMeta{Name: "tenant-policy"},
        Spec: v1alpha1.SecurityPolicySpec{
            Kind:         "RegistryAllowlist",
            Scope:        "Tenant",
            TenantRef:    "tenant-a",
            DecisionMode: "Enforce",
            Priority:     100,
            Spec: json.RawMessage(`{"allowlist": ["ghcr.io"]}`),
        },
    }
    
    // Create cluster-scoped policy
    clusterPolicy := &v1alpha1.SecurityPolicy{
        ObjectMeta: metav1.ObjectMeta{Name: "cluster-policy"},
        Spec: v1alpha1.SecurityPolicySpec{
            Kind:         "RegistryAllowlist",
            Scope:        "Cluster",
            DecisionMode: "Enforce",
            Priority:     50,
            Spec: json.RawMessage(`{"allowlist": ["docker.io"]}`),
        },
    }
    
    require.NoError(t, k8sClient.Create(ctx, tenantPolicy))
    require.NoError(t, k8sClient.Create(ctx, clusterPolicy))
    
    // Wait for policies to be cached
    waitForCacheSync()
    
    // Test: workload in tenant-a namespace with ghcr.io image
    pod := &corev1.Pod{
        ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "tenant-a-ns"},
        Spec: corev1.PodSpec{
            Containers: []corev1.Container{{Name: "test", Image: "ghcr.io/org/app:v1"}},
        },
    }
    
    req := createAdmissionReview(pod, "CREATE")
    req.Request.Namespace = "tenant-a-ns"
    resp := sendAdmissionReview(req)
    
    // Should be ALLOWED by tenant policy (ghcr.io in allowlist)
    assert.True(resp.Allowed)
    
    // Test: workload in tenant-a namespace with docker.io image
    pod2 := &corev1.Pod{
        ObjectMeta: metav1.ObjectMeta{Name: "test-pod2", Namespace: "tenant-a-ns"},
        Spec: corev1.PodSpec{
            Containers: []corev1.Container{{Name: "test", Image: "docker.io/library/nginx"}},
        },
    }
    
    req2 := createAdmissionReview(pod2, "CREATE")
    req2.Request.Namespace = "tenant-a-ns"
    resp2 := sendAdmissionReview(req2)
    
    // Should be DENIED (docker.io not in tenant allowlist)
    assert.False(resp2.Allowed)
}
```

### 3.5 Audit Chain Tests

**File:** `audit/writer_test.go`

```go
func TestAuditWriter(t *testing.T) {
    ctx := context.Background()
    
    // Setup shared volume and AuditWriter
    writer := NewAuditWriter(sharedVolumePath)
    
    decision := &PolicyDecision{
        DecisionUID:   uuid.New().String(),
        TenantID:      "tenant-a",
        ClusterID:     "cluster-1",
        Namespace:     "prod",
        Workload:      "Deployment/myapp",
        Actor:         ActorRef{Kind: "User", Name: "alice@example.com"},
        PolicyID:      "pol-123",
        PolicyVersion: "1",
        Action:        "CREATE",
        Decision:      "DENY",
        Reason:        "Privileged container not allowed",
        Inputs: map[string]interface{}{
            "fieldPath": "spec.template.spec.containers[0].securityContext.privileged",
            "value":     true,
        },
        Timestamp: time.Now(),
    }
    
    // Write decision
    err := writer.Write(ctx, decision)
    assert.NoError(t, err)
    
    // Verify AuditAnchor created
    anchors := &v1alpha1.AuditAnchorList{}
    err := k8sClient.List(ctx, anchors, client.MatchingLabels{"tenantId": "tenant-a"})
    assert.NoError(t, err)
    assert.Len(anchors.Items, 1)
    
    anchor := anchors.Items[0]
    assert.Equal(decision.DecisionUID, anchor.DecisionUID)
    assert.Equal("tenant-a", anchor.TenantID)
    assert.Equal(int64(1), anchor.Sequence) // First in chain
    assert.Empty(anchor.PrevHash) // Genesis
    
    // Test concurrent writes (sequence coordination)
    // ... simulate concurrent writers
}
```

### 3.6 Audit Compaction Tests

**File:** `audit/compaction_test.go`

```go
func TestAuditCompaction(t *testing.T) {
    ctx := context.Background()
    
    // Create chain of anchors
    var anchors []*v1alpha1.AuditAnchor
    for i := 0; i < 100; i++ {
        anchor := &v1alpha1.AuditAnchor{
            AnchorUID:   uuid.New().String(),
            DecisionUID: uuid.New().String(),
            PayloadHash: fmt.Sprintf("hash-%d", i),
            TenantID:    "tenant-a",
            ClusterID:   "cluster-1",
            Sequence:    int64(i + 1),
            Timestamp:   metav1.Now(),
        }
        if i == 0 {
            anchor.PrevHash = ""
        } else {
            anchor.PrevHash = fmt.Sprintf("hash-%d", i-1)
        }
        anchors = append(anchors, anchor)
    }
    
    // Create all anchors
    for _, a := range anchors {
        require.NoError(t, k8sClient.Create(ctx, a))
    }
    
    // Run compaction (retention 50)
    compactor := NewChainCompactor(50, k8sClient)
    err := compactor.Compact(context.Background())
    assert.NoError(t, err)
    
    // Verify: anchors 0-49 marked compacted, 50-99 remain
    // Chain integrity preserved (no new genesis anchor)
    // ...
}
```

---

## 4. BDD Scenarios (Ginkgo)

**File:** `bdd/security_policy_bdd_test.go`

```go
var _ = Describe("SecurityPolicyEngine", func() {
    
    Context("US5.1 - Define and enforce security policies declaratively", func() {
        It("should enforce policy at admission for selected scope", func() {
            // Given a SecurityPolicy is created
            // When a violating workload is submitted
            // Then the request is denied with policy name and reason
        })
        
        It("should evaluate policies through configured adapter", func() {
            // Given a policy engine adapter is configured
            // When a policy is evaluated
            // Then the adapter is invoked and unsupported kinds are rejected
        })
    })
    
    Context("US5.2 - Extend security checks through the SPI", func() {
        It("should invoke custom check at admission", func() {
            // Given a custom SPI evaluator is registered
            // When a matching policy is evaluated
            // Then the custom check is invoked and result feeds decision
        })
        
        It("should fail-closed on failing plugin", func() {
            // Given a plugin is failing/unavailable
            // When admission is evaluated
            // Then fail-closed policy is followed
        })
    })
    
    Context("US5.3 - Secure-by-default admission controls", func() {
        It("should deny privileged workload on fresh install", func() {
            // Given a fresh install with default policies
            // When a privileged workload is submitted
            // Then admission denies with clear reason
        })
        
        It("should enforce tenant allowlist", func() {
            // Given a tenant allowlist configuration
            // When a workload is admitted
            // Then the list is enforced for that tenant only
        })
    })
    
    Context("US5.4 - Audit every admission and policy decision", func() {
        It("should write append-only audit record", func() {
            // Given any admission decision
            // When it is made
            // Then an immutable audit record is written with all required fields
        })
        
        It("should reject audit record modification", func() {
            // Given an audit record
            // When any user tries to modify/delete it
            // Then the platform rejects the change
        })
    })
})
```

---

## 5. Contract Tests

### 5.1 Contract 4: AdmissionWebhookRegistration
**File:** `internal/contracts/contract4_test.go`
- Verify webhook registration sync with OperatorCore
- Verify failurePolicy=Fail, timeout=10s, replicas=2

### 5.2 Contract 5: SPI Evaluation Endpoint
**File:** `internal/contracts/contract5_test.go`
- POST `/api/v1/policies/{policyId}/evaluate` returns correct schema
- 200 with decision=DENY (not 403)
- 404 for missing policy, 503 for unhealthy, 504 for timeout

### 5.3 Contract 11: Status Endpoint
**File:** `internal/contracts/contract11_test.go`
- GET `/api/v1/security/policy-status` returns correct schema
- Query params: tenantId, clusterId, since, limit

### 5.4 Contract 25: Async Policy Decisions
**File:** `internal/contracts/contract25_test.go`
- Kafka message schema validation (AsyncAPI 2.6.0)
- Partitioned by tenantId

---

## 6. Performance Tests

**File:** `performance/load_test.go`

```go
func TestLoad(t *testing.T) {
    if testing.Short() {
        t.Skip("Skipping load test in short mode")
    }
    
    // Run k6 or vegeta load test
    // Target: 5000 req/s for 10min
    // Assert: P99 ≤ 200ms (built-in), P99 ≤ 500ms (external)
    // Error rate = 0
}
```

---

## 6. Test Commands

```bash
# Unit tests
make -C platform/operator test

# Integration tests (envtest)
make -C platform/operator test-integration

# Contract tests
make -C platform/operator test-contracts

# Architecture tests
make -C platform/operator test-architecture

# BDD tests
make -C platform/operator test-bdd

# Load tests
make -C platform/operator test-load

# Full verify
make -C platform/operator verify
```

---

## 7. Coverage Requirements

- **Overall coverage:** ≥ 80% (measured by `go test -covermode=atomic`)
- **Generated code excluded:** `zz_generated.*`, CRD manifests, webhook manifests
- **Per-package minimum:** 70%
- **Critical packages (evaluation, audit, webhook):** ≥ 90%

---

## 8. Test Data Fixtures

**Directory:** `test/fixtures/`
- `pod_privileged.yaml`
- `pod_nonroot.yaml`
- `deployment_privileged.yaml`
- `securitypolicy_podsecurity.yaml`
- `securitypolicy_workloadadmission.yaml`
- `securitypolicy_registryallowlist.yaml`
- `securitypolicy_imageprovenance.yaml`
- `securitypolicy_custom.yaml`
- `admissionreview_create_pod.yaml`
- `admissionreview_create_deployment.yaml`
- `policyevaluationrequest.json`
- `policyevaluationresult_allow.json`
- `policyevaluationresult_deny.json`

---

## 9. Mock Implementations

**Directory:** `test/mocks/`
- `mock_evaluator.go` - Implements `SecurityPolicyEvaluator` for testing
- `mock_cache.go` - Mock policy cache
- `mock_spi_registry.go` - Mock SPI registry
- `mock_audit_writer.go` - Mock audit writer
- `mock_kafka_producer.go` - Mock Kafka producer
- `mock_k8s_client.go` - Mock Kubernetes client (using `controller-runtime/pkg/client/fake`)

---

## 10. CI Integration

```yaml
# .github/workflows/test.yml
jobs:
  unit-test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
      - run: make -C platform/operator test
      
  integration-test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
      - run: make -C platform/operator test-integration
      
  contract-test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
      - run: make -C platform/operator test-contracts
      
  load-test:
    runs-on: ubuntu-latest
    if: github.event_name == 'schedule' || github.event_name == 'workflow_dispatch'
    steps:
      - uses: actions/checkout@v4
      - run: make -C platform/operator test-load
```

---

## 11. Test Quality Gates

| Gate | Criteria | Enforcement |
|------|----------|-------------|
| Coverage | ≥ 80% overall, ≥ 90% critical packages | `make coverage-check` |
| Unit Tests | All pass | `make test` |
| Integration Tests | All pass | `make test-integration` |
| Contract Tests | All pass | `make test-contracts` |
| Race Detector | No races | `go test -race` |
| Lint | Zero errors | `make lint` |
| Vulnerability Scan | No CRITICAL/HIGH | `govulncheck` |

---

## 12. Test Documentation

Each test file should include:
1. **Purpose** - What behavior is being tested
2. **Setup** - Prerequisites and fixtures
3. **Test Cases** - Table-driven with clear names
4. **Assertions** - Specific, meaningful assertions
5. **Cleanup** - Proper resource cleanup

---

*Generated as part of U5 SecurityPolicyEngine Code Generation Plan*