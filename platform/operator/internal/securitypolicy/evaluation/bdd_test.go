//go:build bdd

package evaluation_test

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi/builtin"
)

// bddPolicy builds a SecurityPolicy fixture for BDD scenarios.
func bddPolicy(name string, kind v1alpha1.PolicyKind, scope v1alpha1.PolicyScope, tenant, mode string, priority int32, spec v1alpha1.PolicySpec) v1alpha1.SecurityPolicy {
	return v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name), CreationTimestamp: metav1.NewTime(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))},
		Spec: v1alpha1.SecurityPolicySpec{
			Kind:         kind,
			Scope:        scope,
			TenantRef:    tenant,
			DecisionMode: v1alpha1.DecisionMode(mode),
			Priority:     priority,
			Spec:         spec,
		},
	}
}

func bddPipeline() *evaluation.Pipeline {
	reg := spi.NewRegistry()
	_ = reg.RegisterBuiltin(builtin.NewPodSecurityEvaluator())
	_ = reg.RegisterBuiltin(builtin.NewWorkloadAdmissionEvaluator())
	_ = reg.RegisterBuiltin(builtin.NewRegistryAllowlistEvaluator())
	_ = reg.RegisterBuiltin(builtin.NewImageProvenanceEvaluator())
	cache := evaluation.NewPolicyCache(evaluation.CacheOptions{Capacity: 128})
	router := evaluation.NewRouter(reg)
	wrapper := evaluation.NewFailClosedWrapper(evaluation.WrapperOptions{Router: router})
	return evaluation.NewPipeline(evaluation.PipelineOptions{
		Cache:    cache,
		Registry: reg,
		Wrapper:  wrapper,
		Limiter:  evaluation.NewTenantRateLimiter(evaluation.RateLimitOptions{}),
		Clock:    ports.RealClock{},
	})
}

// Scenario US5.1: Define and enforce security policies declaratively.
func TestBDDUS51DeclarativePolicyEnforcement(t *testing.T) {
	given := "a cluster-scoped PodSecurity restricted policy is Active"
	p := bddPipeline()
	pol := bddPolicy("restricted", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeCluster, "", "Enforce", 100, v1alpha1.PolicySpec{
		PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"},
	})
	p.Cache().Upsert(pol)

	t.Run("Given "+given+", When a privileged pod is admitted, Then it is denied", func(t *testing.T) {
		res := p.Evaluate(context.Background(), spi.EvalRequest{
			TenantScope: "cluster",
			Namespace:   "default",
			Workload: map[string]interface{}{
				"kind": "Pod",
				"metadata": map[string]interface{}{
					"name": "evil", "namespace": "default",
				},
				"spec": map[string]interface{}{
					"containers": []interface{}{
						map[string]interface{}{
							"name": "app", "image": "ghcr.io/org/app:1.0",
							"securityContext": map[string]interface{}{"privileged": true},
						},
					},
				},
			},
		})
		if res.Allowed || res.Decision != spi.DecisionDeny {
			t.Fatalf("expected DENY, got %+v", res)
		}
		if len(res.Results) != 1 || res.Results[0].PolicyID == "" {
			t.Fatalf("expected policy result with policy id, got %+v", res.Results)
		}
	})

	t.Run("Given "+given+", When a compliant pod is admitted, Then it is allowed", func(t *testing.T) {
		res := p.Evaluate(context.Background(), spi.EvalRequest{
			TenantScope: "cluster",
			Namespace:   "default",
			Workload: map[string]interface{}{
				"kind": "Pod",
				"metadata": map[string]interface{}{
					"name": "good", "namespace": "default",
				},
				"spec": map[string]interface{}{
					"securityContext": map[string]interface{}{"runAsNonRoot": true, "seccompProfile": map[string]interface{}{"type": "RuntimeDefault"}},
					"containers": []interface{}{
						map[string]interface{}{
							"name": "app", "image": "ghcr.io/org/app:1.0",
							"securityContext": map[string]interface{}{
								"privileged":               false,
								"allowPrivilegeEscalation": false,
								"runAsNonRoot":             true,
								"capabilities":             map[string]interface{}{"drop": []interface{}{"ALL"}},
							},
						},
					},
				},
			},
		})
		if !res.Allowed || res.Decision != spi.DecisionAllow {
			t.Fatalf("expected ALLOW, got %+v", res)
		}
	})
}

// Scenario US5.2: Extend security checks through the SPI.
func TestBDDUS52ExtendChecksThroughSPI(t *testing.T) {
	p := bddPipeline()
	custom := &stubEvaluator{name: "custom-check", kind: "Custom", decision: spi.DecisionDeny, reason: "custom rule violated"}
	if err := p.Registry().RegisterExternal("custom-check", custom); err != nil {
		t.Fatalf("register external: %v", err)
	}
	p.Cache().Upsert(bddPolicy("custom-policy", v1alpha1.PolicyKindCustom, v1alpha1.PolicyScopeCluster, "", "Enforce", 10, v1alpha1.PolicySpec{
		Custom: &v1alpha1.CustomSpec{EvaluatorRef: "custom-check", TimeoutSeconds: 2},
	}))

	t.Run("Given a custom evaluator is registered, When a policy references it, Then the evaluator decides admission", func(t *testing.T) {
		res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster", Workload: map[string]interface{}{"kind": "Pod", "metadata": map[string]interface{}{"name": "p"}}})
		if res.Allowed || res.Decision != spi.DecisionDeny || custom.calls != 1 {
			t.Fatalf("expected custom DENY with one call, got %+v calls=%d", res, custom.calls)
		}
	})

	t.Run("Given a custom evaluator is registered, When it panics, Then admission fails closed", func(t *testing.T) {
		panicker := &stubEvaluator{name: "panicker", kind: "Custom", panicNow: true}
		if err := p.Registry().RegisterExternal("panicker", panicker); err != nil {
			t.Fatalf("register: %v", err)
		}
		p.Cache().Upsert(bddPolicy("panic-policy", v1alpha1.PolicyKindCustom, v1alpha1.PolicyScopeCluster, "", "Enforce", 5, v1alpha1.PolicySpec{
			Custom: &v1alpha1.CustomSpec{EvaluatorRef: "panicker", TimeoutSeconds: 1},
		}))
		res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster", Workload: map[string]interface{}{"kind": "Pod"}})
		if res.Allowed {
			t.Fatalf("panic must fail closed, got %+v", res)
		}
	})

	t.Run("Given a custom evaluator is registered, When a CRD tries to override a built-in name, Then registration is rejected", func(t *testing.T) {
		if err := p.Registry().RegisterExternal("pod-security", custom); err == nil {
			t.Fatal("overriding built-in evaluator must be rejected")
		}
	})
}

// Scenario US5.3: Secure-by-default admission controls per tenant/cluster.
func TestBDDUS53SecureByDefaultAndTenantScope(t *testing.T) {
	p := bddPipeline()
	p.Cache().Upsert(bddPolicy("tenant-a-restricted", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeTenant, "tenant-a", "Enforce", 100, v1alpha1.PolicySpec{
		PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"},
	}))
	privPod := map[string]interface{}{
		"kind": "Pod",
		"spec": map[string]interface{}{
			"containers": []interface{}{map[string]interface{}{"name": "app", "image": "ghcr.io/org/app:1", "securityContext": map[string]interface{}{"privileged": true}}},
		},
	}

	t.Run("Given a tenant-scoped policy, When another tenant admits a privileged pod, Then the policy does not apply", func(t *testing.T) {
		res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "tenant-b", Namespace: "tenant-b-ns", Workload: privPod})
		if !res.Allowed {
			t.Fatalf("tenant-b should not be subject to tenant-a policy, got %+v", res)
		}
	})

	t.Run("Given a tenant-scoped policy, When its tenant admits a privileged pod, Then it is denied", func(t *testing.T) {
		res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "tenant-a", Namespace: "tenant-a-ns", Workload: privPod})
		if res.Allowed {
			t.Fatalf("tenant-a policy must deny privileged pod, got %+v", res)
		}
	})

	t.Run("Given Audit and Warn modes, When a privileged pod violates them, Then admission is allowed with warning annotation", func(t *testing.T) {
		p.Cache().Upsert(bddPolicy("warn-policy", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeCluster, "", "Warn", 200, v1alpha1.PolicySpec{
			PodSecurity: &v1alpha1.PodSecuritySpec{Level: "baseline"},
		}))
		res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster", Workload: privPod})
		if !res.Allowed {
			t.Fatalf("Warn mode must allow, got %+v", res)
		}
		if len(res.Annotations) == 0 {
			t.Fatalf("Warn mode must produce warning annotations: %+v", res)
		}
	})

	t.Run("Given no policies match, When admission is evaluated, Then it is allowed (fail-closed only applies to evaluation failures)", func(t *testing.T) {
		empty := bddPipeline()
		res := empty.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster", Workload: privPod})
		if !res.Allowed || len(res.Results) != 0 {
			t.Fatalf("expected allow with no policies, got %+v", res)
		}
	})
}

// Scenario US5.4: Audit every admission and policy decision.
func TestBDDUS54AuditEveryDecision(t *testing.T) {
	p := bddPipeline()
	p.Cache().Upsert(bddPolicy("audit-policy", v1alpha1.PolicyKindRegistryAllowlist, v1alpha1.PolicyScopeCluster, "", "Audit", 100, v1alpha1.PolicySpec{
		RegistryAllowlist: &v1alpha1.RegistryAllowlistSpec{Allowlist: []string{"ghcr.io"}},
	}))
	res := p.Evaluate(context.Background(), spi.EvalRequest{
		TenantScope: "cluster",
		Workload: map[string]interface{}{
			"kind": "Pod",
			"spec": map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "c", "image": "docker.io/library/nginx:1"}}},
		},
	})
	if !res.Allowed {
		t.Fatalf("Audit mode must allow, got %+v", res)
	}
	if len(res.Results) != 1 || res.Results[0].Decision != spi.DecisionDeny {
		t.Fatalf("Audit mode must record the violation decision: %+v", res.Results)
	}
}

type stubEvaluator struct {
	name      string
	kind      string
	decision  string
	reason    string
	panicNow  bool
	err       error
	unhealthy error
	calls     int
}

func (s *stubEvaluator) Name() string { return s.name }
func (s *stubEvaluator) Kind() string { return s.kind }
func (s *stubEvaluator) Evaluate(_ context.Context, _ spi.EvalRequest) (spi.EvalResult, error) {
	s.calls++
	if s.panicNow {
		panic("boom")
	}
	if s.err != nil {
		return spi.EvalResult{}, s.err
	}
	return spi.EvalResult{Decision: s.decision, Reason: s.reason}, nil
}
func (s *stubEvaluator) ValidateConfig(map[string]string) error { return nil }
func (s *stubEvaluator) HealthCheck(context.Context) error      { return s.unhealthy }
