package evaluation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// TestFailClosedWrapperAllowIncompleteCheck covers the allowIncompleteCheck
// escape hatch (unit-test instructions §2.3, functional spec §4.3): incomplete
// evaluations are permitted only when the policy explicitly allows them, and
// every permission carries an auditable reason. Without the flag every
// failure path fails closed (DENY).
func TestFailClosedWrapperAllowIncompleteCheck(t *testing.T) {
	tests := []struct {
		name           string
		allowIncomplete bool
		evaluator      *stubEvaluator
		expectDecision string
		expectReason   string
		expectErr      bool
		errIs          error
	}{
		{
			name:           "allowIncompleteCheck=true permits on evaluator error",
			allowIncomplete: true,
			evaluator:      &stubEvaluator{name: "custom-check", kind: "Custom", err: errors.New("evaluator timeout")},
			expectDecision: spi.DecisionAllow,
			expectReason:   "permitted by policy",
		},
		{
			name:           "allowIncompleteCheck=false denies on evaluator error",
			allowIncomplete: false,
			evaluator:      &stubEvaluator{name: "custom-check", kind: "Custom", err: errors.New("evaluator timeout")},
			expectDecision: spi.DecisionDeny,
			expectReason:   "Evaluation failed",
			expectErr:      true,
		},
		{
			name:           "allowIncompleteCheck=false denies on panic",
			allowIncomplete: false,
			evaluator:      &stubEvaluator{name: "custom-check", kind: "Custom", panicMsg: "evaluator panic"},
			expectDecision: spi.DecisionDeny,
			expectReason:   "Evaluation failed",
			expectErr:      true,
			errIs:          ErrEvaluatorPanicked,
		},
		{
			name:           "allowIncompleteCheck=true permits on panic",
			allowIncomplete: true,
			evaluator:      &stubEvaluator{name: "custom-check", kind: "Custom", panicMsg: "evaluator panic"},
			expectDecision: spi.DecisionAllow,
			expectReason:   "permitted by policy",
		},
		{
			name:           "allowIncompleteCheck=false denies on unhealthy evaluator",
			allowIncomplete: false,
			evaluator:      &stubEvaluator{name: "custom-check", kind: "Custom", decision: spi.DecisionAllow, unhealthy: errors.New("connection refused")},
			expectDecision: spi.DecisionDeny,
			expectReason:   "Evaluator unhealthy",
			expectErr:      true,
			errIs:          ErrEvaluatorUnhealthy,
		},
		{
			name:           "allowIncompleteCheck=true permits on unhealthy evaluator",
			allowIncomplete: true,
			evaluator:      &stubEvaluator{name: "custom-check", kind: "Custom", decision: spi.DecisionDeny, unhealthy: errors.New("connection refused")},
			expectDecision: spi.DecisionAllow,
			expectReason:   "Incomplete check permitted by policy",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := newTestRegistry(tt.evaluator)
			wrapper := NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg)})
			policy := customPolicy("pol-failclosed", tt.evaluator.name, 0, tt.allowIncomplete)
			policy.Spec.Spec.Custom.EvaluatorRef = tt.evaluator.name

			res, err := wrapper.Evaluate(context.Background(), policy, spi.EvalRequest{TenantScope: "cluster"})
			if res.Decision != tt.expectDecision {
				t.Fatalf("decision = %q, want %q (result %+v)", res.Decision, tt.expectDecision, res)
			}
			if !strings.Contains(res.Reason, tt.expectReason) {
				t.Fatalf("reason = %q, want it to contain %q", res.Reason, tt.expectReason)
			}
			if tt.expectErr && err == nil {
				t.Fatal("failure path must return a non-nil error")
			}
			if !tt.expectErr && err != nil {
				t.Fatalf("permitted path must not return an error, got %v", err)
			}
			if tt.errIs != nil && !errors.Is(err, tt.errIs) {
				t.Fatalf("error = %v, want it to wrap %v", err, tt.errIs)
			}
			if res.PolicyID != policy.PolicyUID() {
				t.Fatalf("result PolicyID = %q, want %q", res.PolicyID, policy.PolicyUID())
			}
		})
	}
}

// TestFailClosedWrapperRoutingFailure verifies an unregistered evaluator fails
// closed (and is permitted only with allowIncompleteCheck).
func TestFailClosedWrapperRoutingFailure(t *testing.T) {
	reg := spi.NewRegistry()
	wrapper := NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg)})

	policy := customPolicy("pol-noeval", "missing-evaluator", 0, false)
	res, err := wrapper.Evaluate(context.Background(), policy, spi.EvalRequest{})
	if res.Decision != spi.DecisionDeny || err == nil {
		t.Fatalf("missing evaluator must fail closed, got %+v err=%v", res, err)
	}
	if !strings.Contains(res.Reason, "evaluator unavailable") {
		t.Fatalf("reason = %q, want evaluator unavailable", res.Reason)
	}

	allowed := customPolicy("pol-noeval-allowed", "missing-evaluator", 0, true)
	res, err = wrapper.Evaluate(context.Background(), allowed, spi.EvalRequest{})
	if res.Decision != spi.DecisionAllow || err != nil {
		t.Fatalf("allowIncompleteCheck must permit routing failure, got %+v err=%v", res, err)
	}
}

// TestFailClosedWrapperTimeout verifies the per-policy timeout bound: an
// evaluator exceeding the budget fails closed with ErrEvaluationTimeout, and
// allowIncompleteCheck permits it.
func TestFailClosedWrapperTimeout(t *testing.T) {
	slow := &stubEvaluator{name: "custom-check", kind: "Custom", decision: spi.DecisionAllow, delay: 300 * time.Millisecond}
	reg := newTestRegistry(slow)
	// Tight budgets keep the test fast while exercising the timeout path.
	wrapper := NewFailClosedWrapper(WrapperOptions{
		Router:         NewRouter(reg),
		DefaultTimeout: 50 * time.Millisecond,
		MaxTimeout:     100 * time.Millisecond,
	})

	denied := customPolicy("pol-timeout", "custom-check", 0, false)
	res, err := wrapper.Evaluate(context.Background(), denied, spi.EvalRequest{})
	if res.Decision != spi.DecisionDeny {
		t.Fatalf("timeout must deny, got %+v", res)
	}
	if !errors.Is(err, ErrEvaluationTimeout) {
		t.Fatalf("error = %v, want ErrEvaluationTimeout", err)
	}
	if !strings.Contains(res.Reason, "timed out") {
		t.Fatalf("reason = %q, want timed out", res.Reason)
	}

	permitted := customPolicy("pol-timeout-allowed", "custom-check", 0, true)
	res, err = wrapper.Evaluate(context.Background(), permitted, spi.EvalRequest{})
	if res.Decision != spi.DecisionAllow || err != nil {
		t.Fatalf("allowIncompleteCheck must permit timeout, got %+v err=%v", res, err)
	}
}

// TestFailClosedWrapperCustomTimeoutOverride verifies CustomSpec.TimeoutSeconds
// bounds the invocation (plan Task 4.7).
func TestFailClosedWrapperCustomTimeoutOverride(t *testing.T) {
	slow := &stubEvaluator{name: "custom-check", kind: "Custom", decision: spi.DecisionAllow, delay: 120 * time.Millisecond}
	reg := newTestRegistry(slow)
	wrapper := NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg), DefaultTimeout: 5 * time.Second})

	// A 1s custom timeout does not trip the 120ms delay.
	policy := customPolicy("pol-custom-timeout", "custom-check", 1, false)
	res, err := wrapper.Evaluate(context.Background(), policy, spi.EvalRequest{})
	if err != nil || res.Decision != spi.DecisionAllow {
		t.Fatalf("custom timeout 1s must not trip 120ms delay, got %+v err=%v", res, err)
	}
}

// TestFailClosedWrapperSuccessPath verifies stamping of PolicyID and
// EvaluatorName and pass-through of ALLOW/DENY/WAIVED decisions.
func TestFailClosedWrapperSuccessPath(t *testing.T) {
	for _, decision := range []string{spi.DecisionAllow, spi.DecisionDeny, spi.DecisionWaived} {
		t.Run(decision, func(t *testing.T) {
			ev := &stubEvaluator{name: "custom-check", kind: "Custom", decision: decision, reason: "because", severity: spi.SeverityHigh}
			reg := newTestRegistry(ev)
			wrapper := NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg)})
			policy := customPolicy("pol-ok", "custom-check", 0, false)

			res, err := wrapper.Evaluate(context.Background(), policy, spi.EvalRequest{TenantScope: "tenant-a"})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Decision != decision {
				t.Fatalf("decision = %q, want %q", res.Decision, decision)
			}
			if res.PolicyID != policy.PolicyUID() {
				t.Fatalf("PolicyID = %q, want %q", res.PolicyID, policy.PolicyUID())
			}
			if res.EvaluatorName != "custom-check" {
				t.Fatalf("EvaluatorName = %q, want custom-check", res.EvaluatorName)
			}
			if ev.lastReq.Policy == nil || ev.lastReq.PolicyID != policy.PolicyUID() {
				t.Fatal("evaluator must receive the policy and policy id on the request")
			}
		})
	}
}

// TestFailClosedWrapperInvalidDecisions verifies empty and unknown decisions
// fail closed rather than being interpreted as allow.
func TestFailClosedWrapperInvalidDecisions(t *testing.T) {
	cases := []struct {
		name     string
		decision string
	}{
		{"empty decision", ""},
		{"unknown decision", "MAYBE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := &stubEvaluator{name: "custom-check", kind: "Custom", decision: tc.decision}
			reg := newTestRegistry(ev)
			wrapper := NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg)})
			policy := customPolicy("pol-invalid", "custom-check", 0, false)
			res, err := wrapper.Evaluate(context.Background(), policy, spi.EvalRequest{})
			if res.Decision != spi.DecisionDeny || err == nil {
				t.Fatalf("%s must fail closed, got %+v err=%v", tc.name, res, err)
			}
		})
	}
}

// TestPolicyEvaluationTimeoutBounds verifies the timeout resolution rules:
// default 5s, custom override, max clamp at 30s (BR2.5).
func TestPolicyEvaluationTimeoutBounds(t *testing.T) {
	cases := []struct {
		name     string
		policy   v1alpha1.SecurityPolicy
		def      time.Duration
		max      time.Duration
		expected time.Duration
	}{
		{
			name:     "default applies to builtin kinds",
			policy:   podSecurityPolicy("p", "restricted", false),
			def:      5 * time.Second,
			max:      30 * time.Second,
			expected: 5 * time.Second,
		},
		{
			name:     "custom timeout overrides default",
			policy:   customPolicy("p", "eval", 10, false),
			def:      5 * time.Second,
			max:      30 * time.Second,
			expected: 10 * time.Second,
		},
		{
			name:     "custom timeout clamped to max",
			policy:   customPolicy("p", "eval", 60, false),
			def:      5 * time.Second,
			max:      30 * time.Second,
			expected: 30 * time.Second,
		},
		{
			name:     "zero default falls back to 5s",
			policy:   podSecurityPolicy("p", "restricted", false),
			def:      0,
			max:      30 * time.Second,
			expected: 5 * time.Second,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := policyEvaluationTimeout(tc.policy, tc.def, tc.max)
			if got != tc.expected {
				t.Fatalf("policyEvaluationTimeout = %v, want %v", got, tc.expected)
			}
		})
	}
}

// TestFailClosedWrapperBuiltinKind verifies built-in policy kinds route to
// their compiled-in evaluators through the wrapper.
func TestFailClosedWrapperBuiltinKind(t *testing.T) {
	ev := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionDeny, reason: "privileged"}
	reg := newTestRegistry(ev)
	wrapper := NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg)})
	policy := podSecurityPolicy("pol-pss", "restricted", false)
	res, err := wrapper.Evaluate(context.Background(), policy, spi.EvalRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Decision != spi.DecisionDeny || res.EvaluatorName != EvaluatorPodSecurity {
		t.Fatalf("unexpected result %+v", res)
	}
}