package evaluation

import (
	"context"
	"fmt"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// Builtin evaluator names (plan Task 4.4).
const (
	EvaluatorPodSecurity       = "pod-security"
	EvaluatorWorkloadAdmission = "workload-admission"
	EvaluatorRegistryAllowlist = "registry-allowlist"
	EvaluatorImageProvenance   = "image-provenance"
)

// Router selects the evaluator for a policy: built-ins by PolicyKind and
// external evaluators by CustomSpec.EvaluatorRef.
type Router struct {
	registry *spi.Registry
}

// NewRouter creates a router over the SPI registry.
func NewRouter(registry *spi.Registry) *Router {
	if registry == nil {
		registry = spi.NewRegistry()
	}
	return &Router{registry: registry}
}

// EvaluatorNameForPolicy resolves the evaluator name for a policy.
func EvaluatorNameForPolicy(policy v1alpha1.SecurityPolicy) (string, error) {
	switch policy.Spec.Kind {
	case v1alpha1.PolicyKindPodSecurity:
		return EvaluatorPodSecurity, nil
	case v1alpha1.PolicyKindWorkloadAdmission:
		return EvaluatorWorkloadAdmission, nil
	case v1alpha1.PolicyKindRegistryAllowlist:
		return EvaluatorRegistryAllowlist, nil
	case v1alpha1.PolicyKindImageProvenance:
		return EvaluatorImageProvenance, nil
	case v1alpha1.PolicyKindCustom:
		if policy.Spec.Spec.Custom == nil || policy.Spec.Spec.Custom.EvaluatorRef == "" {
			return "", fmt.Errorf("custom policy %q has no evaluatorRef", policy.Name)
		}
		return policy.Spec.Spec.Custom.EvaluatorRef, nil
	default:
		return "", fmt.Errorf("unsupported policy kind %q", policy.Spec.Kind)
	}
}

// Route resolves the evaluator for a policy.
func (r *Router) Route(policy v1alpha1.SecurityPolicy) (spi.Evaluator, error) {
	name, err := EvaluatorNameForPolicy(policy)
	if err != nil {
		return nil, err
	}
	ev, ok := r.registry.Get(name)
	if !ok {
		return nil, fmt.Errorf("%w: %s", spi.ErrUnknownEvaluator, name)
	}
	return ev, nil
}

// Evaluate routes and invokes the policy's evaluator, stamping PolicyID and
// EvaluatorName on the result.
func (r *Router) Evaluate(ctx context.Context, policy v1alpha1.SecurityPolicy, req spi.EvalRequest) (spi.EvalResult, error) {
	ev, err := r.Route(policy)
	if err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "evaluator routing failed: " + err.Error()}, err
	}
	req.Policy = &policy
	req.PolicyID = policy.PolicyUID()
	res, err := ev.Evaluate(ctx, req)
	res.EvaluatorName = ev.Name()
	if res.PolicyID == "" {
		res.PolicyID = policy.PolicyUID()
	}
	if err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "evaluation failed: " + err.Error(), PolicyID: policy.PolicyUID(), EvaluatorName: ev.Name()}, err
	}
	if res.Decision == "" {
		res.Decision = spi.DecisionDeny
		res.Reason = "evaluator returned empty decision"
	}
	return res, nil
}
