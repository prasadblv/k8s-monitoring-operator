package evaluation

import (
	"context"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// stubEvaluator is a configurable spi.Evaluator for unit tests.
type stubEvaluator struct {
	name      string
	kind      string
	decision  string
	reason    string
	severity  string
	err       error
	panicMsg  string
	unhealthy error
	delay     time.Duration
	calls     int
	lastReq   spi.EvalRequest
}

func (s *stubEvaluator) Name() string { return s.name }

func (s *stubEvaluator) Kind() string { return s.kind }

func (s *stubEvaluator) Evaluate(_ context.Context, req spi.EvalRequest) (spi.EvalResult, error) {
	s.calls++
	s.lastReq = req
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	if s.panicMsg != "" {
		panic(s.panicMsg)
	}
	if s.err != nil {
		return spi.EvalResult{}, s.err
	}
	return spi.EvalResult{
		Decision:      s.decision,
		Reason:        s.reason,
		Severity:      s.severity,
		EvaluatorName: s.name,
	}, nil
}

func (s *stubEvaluator) ValidateConfig(map[string]string) error { return nil }

func (s *stubEvaluator) HealthCheck(context.Context) error { return s.unhealthy }

// newTestRegistry builds a registry with a stub registered under each
// built-in evaluator name plus any extras.
func newTestRegistry(stubs ...*stubEvaluator) *spi.Registry {
	reg := spi.NewRegistry()
	for _, s := range stubs {
		if err := reg.RegisterExternal(s.name, s); err != nil {
			// Built-in names cannot be registered externally; register them
			// as built-ins instead (test registries only).
			_ = reg.RegisterBuiltin(s)
		}
	}
	return reg
}

// testPolicy builds a SecurityPolicy fixture for evaluation tests.
func testPolicy(name string, kind v1alpha1.PolicyKind, scope v1alpha1.PolicyScope, tenantRef string,
	mode v1alpha1.DecisionMode, priority int32, allowIncomplete bool, spec v1alpha1.PolicySpec) v1alpha1.SecurityPolicy {
	p := v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name)},
		Spec: v1alpha1.SecurityPolicySpec{
			Kind:                 kind,
			Scope:                scope,
			TenantRef:            tenantRef,
			DecisionMode:         mode,
			Priority:             priority,
			Spec:                 spec,
			AllowIncompleteCheck: allowIncomplete,
		},
		Status: v1alpha1.SecurityPolicyStatus{Phase: v1alpha1.PolicyPhaseActive},
	}
	return p
}

// customPolicy builds a Custom-kind policy referencing evaluatorRef.
func customPolicy(name string, evaluatorRef string, timeoutSeconds int32, allowIncomplete bool) v1alpha1.SecurityPolicy {
	return testPolicy(name, v1alpha1.PolicyKindCustom, v1alpha1.PolicyScopeCluster, "",
		v1alpha1.DecisionModeEnforce, 100, allowIncomplete,
		v1alpha1.PolicySpec{Custom: &v1alpha1.CustomSpec{EvaluatorRef: evaluatorRef, TimeoutSeconds: timeoutSeconds}})
}

func podSecurityPolicy(name string, level string, allowIncomplete bool) v1alpha1.SecurityPolicy {
	return testPolicy(name, v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeCluster, "",
		v1alpha1.DecisionModeEnforce, 100, allowIncomplete,
		v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: level}})
}