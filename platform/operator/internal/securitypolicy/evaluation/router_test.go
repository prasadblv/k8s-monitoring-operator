package evaluation

import (
	"context"
	"errors"
	"strings"
	"testing"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// TestEvaluatorNameForPolicy covers the kind → evaluator name mapping
// (plan Task 4.4).
func TestEvaluatorNameForPolicy(t *testing.T) {
	cases := []struct {
		name     string
		policy   v1alpha1.SecurityPolicy
		expected string
		wantErr  bool
	}{
		{
			name:     "PodSecurity routes to pod-security",
			policy:   podSecurityPolicy("p", "restricted", false),
			expected: EvaluatorPodSecurity,
		},
		{
			name: "WorkloadAdmission routes to workload-admission",
			policy: testPolicy("p", v1alpha1.PolicyKindWorkloadAdmission, v1alpha1.PolicyScopeCluster, "",
				v1alpha1.DecisionModeEnforce, 1, false,
				v1alpha1.PolicySpec{WorkloadAdmission: &v1alpha1.WorkloadAdmissionSpec{Rules: []v1alpha1.AdmissionRule{{FieldPath: "a", Operator: "Exists", Message: "m"}}}}),
			expected: EvaluatorWorkloadAdmission,
		},
		{
			name: "RegistryAllowlist routes to registry-allowlist",
			policy: testPolicy("p", v1alpha1.PolicyKindRegistryAllowlist, v1alpha1.PolicyScopeCluster, "",
				v1alpha1.DecisionModeEnforce, 1, false,
				v1alpha1.PolicySpec{RegistryAllowlist: &v1alpha1.RegistryAllowlistSpec{Allowlist: []string{"ghcr.io"}}}),
			expected: EvaluatorRegistryAllowlist,
		},
		{
			name:     "ImageProvenance routes to image-provenance",
			policy: testPolicy("p", v1alpha1.PolicyKindImageProvenance, v1alpha1.PolicyScopeCluster, "",
				v1alpha1.DecisionModeEnforce, 1, false,
				v1alpha1.PolicySpec{ImageProvenance: &v1alpha1.ImageProvenanceSpec{RequireSignatures: true}}),
			expected: EvaluatorImageProvenance,
		},
		{
			name:     "Custom routes to evaluatorRef",
			policy:   customPolicy("p", "my-evaluator", 0, false),
			expected: "my-evaluator",
		},
		{
			name:    "Custom without evaluatorRef is rejected",
			policy:  customPolicy("p", "", 0, false),
			wantErr: true,
		},
		{
			name: "unknown kind is rejected",
			policy: testPolicy("p", v1alpha1.PolicyKind("Mystery"), v1alpha1.PolicyScopeCluster, "",
				v1alpha1.DecisionModeEnforce, 1, false, v1alpha1.PolicySpec{}),
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EvaluatorNameForPolicy(tc.policy)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("EvaluatorNameForPolicy = %q, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.expected {
				t.Fatalf("EvaluatorNameForPolicy = %q, want %q", got, tc.expected)
			}
		})
	}
}

// TestRouterRouteBuiltin verifies built-in kinds route to registered
// evaluators (BR4.1, BR4.2).
func TestRouterRouteBuiltin(t *testing.T) {
	reg := newTestRegistry(
		&stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity"},
		&stubEvaluator{name: EvaluatorWorkloadAdmission, kind: "WorkloadAdmission"},
		&stubEvaluator{name: EvaluatorRegistryAllowlist, kind: "RegistryAllowlist"},
		&stubEvaluator{name: EvaluatorImageProvenance, kind: "ImageProvenance"},
	)
	router := NewRouter(reg)
	for _, pol := range []v1alpha1.SecurityPolicy{
		podSecurityPolicy("p1", "restricted", false),
		customPolicy("p2", "missing", 0, false),
	} {
		if pol.Spec.Kind == v1alpha1.PolicyKindCustom {
			continue
		}
		ev, err := router.Route(pol)
		if err != nil {
			t.Fatalf("Route(%s) error: %v", pol.Name, err)
		}
		if ev.Name() == "" {
			t.Fatal("routed evaluator has no name")
		}
	}
}

// TestRouterRouteUnknownEvaluator verifies unknown external refs fail with
// ErrUnknownEvaluator.
func TestRouterRouteUnknownEvaluator(t *testing.T) {
	router := NewRouter(spi.NewRegistry())
	policy := customPolicy("p", "no-such-evaluator", 0, false)
	_, err := router.Route(policy)
	if !errors.Is(err, spi.ErrUnknownEvaluator) {
		t.Fatalf("Route error = %v, want ErrUnknownEvaluator", err)
	}
}

// TestRouterRouteExternal verifies CRD-registered external evaluators are
// routable through the router.
func TestRouterRouteExternal(t *testing.T) {
	ext := &stubEvaluator{name: "custom-check", kind: "Custom", decision: spi.DecisionAllow}
	reg := newTestRegistry(ext)
	router := NewRouter(reg)
	policy := customPolicy("p", "custom-check", 0, false)
	ev, err := router.Route(policy)
	if err != nil {
		t.Fatalf("Route error: %v", err)
	}
	if ev.Name() != "custom-check" {
		t.Fatalf("routed %q, want custom-check", ev.Name())
	}
}

// TestRouterEvaluateStamping verifies Router.Evaluate stamps PolicyID and
// EvaluatorName and fails closed on evaluator errors.
func TestRouterEvaluateStamping(t *testing.T) {
	ok := &stubEvaluator{name: "custom-check", kind: "Custom", decision: spi.DecisionAllow, reason: "fine"}
	broken := &stubEvaluator{name: "broken", kind: "Custom", err: errors.New("boom")}
	reg := newTestRegistry(ok, broken)
	router := NewRouter(reg)

	policy := customPolicy("p", "custom-check", 0, false)
	res, err := router.Evaluate(context.Background(), policy, spi.EvalRequest{})
	if err != nil || res.Decision != spi.DecisionAllow {
		t.Fatalf("Evaluate = %+v err=%v", res, err)
	}
	if res.PolicyID != policy.PolicyUID() || res.EvaluatorName != "custom-check" {
		t.Fatalf("stamping wrong: %+v", res)
	}

	badPolicy := customPolicy("p2", "broken", 0, false)
	res, err = router.Evaluate(context.Background(), badPolicy, spi.EvalRequest{})
	if err == nil || res.Decision != spi.DecisionDeny {
		t.Fatalf("evaluator error must fail closed, got %+v err=%v", res, err)
	}
	if !strings.Contains(res.Reason, "evaluation failed") {
		t.Fatalf("reason = %q", res.Reason)
	}
}

// TestRouterEvaluateEmptyDecision verifies an empty decision is normalized to
// DENY rather than being treated as allow.
func TestRouterEvaluateEmptyDecision(t *testing.T) {
	ev := &stubEvaluator{name: "custom-check", kind: "Custom", decision: ""}
	reg := newTestRegistry(ev)
	router := NewRouter(reg)
	policy := customPolicy("p", "custom-check", 0, false)
	res, err := router.Evaluate(context.Background(), policy, spi.EvalRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Decision != spi.DecisionDeny {
		t.Fatalf("empty decision must normalize to DENY, got %q", res.Decision)
	}
}