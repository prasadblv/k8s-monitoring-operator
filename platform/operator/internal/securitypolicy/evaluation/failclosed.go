package evaluation

import (
	"context"
	"errors"
	"fmt"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

var (
	// ErrEvaluationTimeout indicates the per-policy evaluation timed out.
	ErrEvaluationTimeout = errors.New("policy evaluation timed out")
	// ErrEvaluatorPanicked indicates an evaluator panicked; the panic is
	// recovered into an error so every failure path is fail-closed.
	ErrEvaluatorPanicked = errors.New("policy evaluator panicked")
	// ErrEvaluatorUnhealthy indicates the pre-evaluation health check failed.
	ErrEvaluatorUnhealthy = errors.New("policy evaluator unhealthy")
)

// WrapperOptions configures the FailClosedWrapper.
type WrapperOptions struct {
	Router         *Router
	DefaultTimeout time.Duration
	MaxTimeout     time.Duration
	// SkipHealthCheck disables the pre-evaluation health check (tests only).
	SkipHealthCheck bool
}

// FailClosedWrapper enforces timeout, health check, panic recovery and
// fail-closed semantics around evaluator invocation (plan Task 4.6,
// functional spec §4.3).
//
// Every failure path returns a DENY result and a non-nil error — the caller
// (pipeline/webhook) must treat it as a denial. A policy that sets
// allowIncompleteCheck explicitly opts into permitting incomplete checks:
// routing failures, unhealthy evaluators, timeouts, evaluation errors and
// recovered panics then yield ALLOW with an auditable "permitted by policy"
// reason instead. The escape hatch is never silent: the reason records what
// could not be completed.
type FailClosedWrapper struct {
	opts WrapperOptions
}

// NewFailClosedWrapper creates a wrapper with fail-closed defaults.
func NewFailClosedWrapper(opts WrapperOptions) *FailClosedWrapper {
	if opts.Router == nil {
		opts.Router = NewRouter(nil)
	}
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = 5 * time.Second
	}
	if opts.MaxTimeout <= 0 {
		opts.MaxTimeout = 30 * time.Second
	}
	return &FailClosedWrapper{opts: opts}
}

// Evaluate runs the policy evaluator under a bounded timeout and recovers from
// panics. Failures fail closed (DENY + error) unless the policy sets
// allowIncompleteCheck, in which case incomplete evaluations are permitted
// with an auditable reason.
func (w *FailClosedWrapper) Evaluate(ctx context.Context, policy v1alpha1.SecurityPolicy, req spi.EvalRequest) (res spi.EvalResult, err error) {
	allowIncomplete := policy.Spec.AllowIncompleteCheck
	ev, routeErr := w.opts.Router.Route(policy)
	if routeErr != nil {
		// No evaluator can serve this policy: an incomplete check.
		return incompleteOrDenied(policy, allowIncomplete, "evaluator unavailable", routeErr, routeErr)
	}
	if !w.opts.SkipHealthCheck {
		if herr := ev.HealthCheck(ctx); herr != nil {
			wrapped := fmt.Errorf("%w: %v", ErrEvaluatorUnhealthy, herr)
			if allowIncomplete {
				return allowIncompleteResult(policy, "Incomplete check permitted by policy"), nil
			}
			return denyResult(policy, "Evaluator unhealthy: "+herr.Error()), wrapped
		}
	}
	timeout := policyEvaluationTimeout(policy, w.opts.DefaultTimeout, w.opts.MaxTimeout)
	evalCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out, evalErr := w.invokeSafely(evalCtx, ev, policy, req)
	if evalErr != nil {
		if errors.Is(evalErr, context.DeadlineExceeded) || errors.Is(evalCtx.Err(), context.DeadlineExceeded) {
			timeoutErr := fmt.Errorf("%w: %v", ErrEvaluationTimeout, evalErr)
			if allowIncomplete {
				return allowIncompleteResult(policy, "Incomplete check permitted by policy"), nil
			}
			return denyResult(policy, "Evaluation failed: evaluation timed out"), timeoutErr
		}
		if allowIncomplete {
			return allowIncompleteResult(policy, "Evaluation error permitted by policy: "+evalErr.Error()), nil
		}
		return denyResult(policy, "Evaluation failed: "+evalErr.Error()), evalErr
	}
	if evalCtx.Err() == context.DeadlineExceeded {
		if allowIncomplete {
			return allowIncompleteResult(policy, "Incomplete check permitted by policy"), nil
		}
		return denyResult(policy, "Evaluation failed: evaluation timed out"), ErrEvaluationTimeout
	}
	if out.EvaluatorName == "" {
		out.EvaluatorName = ev.Name()
	}
	if out.PolicyID == "" {
		out.PolicyID = policy.PolicyUID()
	}
	if out.Decision == "" {
		err := errors.New("evaluator returned empty decision")
		if allowIncomplete {
			return allowIncompleteResult(policy, "Evaluation error permitted by policy: "+err.Error()), nil
		}
		return denyResult(policy, "Evaluation failed: "+err.Error()), err
	}
	if out.Decision != spi.DecisionAllow && out.Decision != spi.DecisionWaived && out.Decision != spi.DecisionDeny {
		err := errors.New("invalid decision " + out.Decision)
		if allowIncomplete {
			return allowIncompleteResult(policy, "Evaluation error permitted by policy: "+err.Error()), nil
		}
		return denyResult(policy, "Evaluation failed: "+err.Error()), err
	}
	return out, nil
}

// invokeSafely invokes the evaluator and recovers a panic into an error so
// the fail-closed path below handles it uniformly (BR4.5).
func (w *FailClosedWrapper) invokeSafely(ctx context.Context, ev spi.Evaluator, policy v1alpha1.SecurityPolicy, req spi.EvalRequest) (out spi.EvalResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			out = spi.EvalResult{}
			err = fmt.Errorf("%w: %v", ErrEvaluatorPanicked, r)
		}
	}()
	req.Policy = &policy
	req.PolicyID = policy.PolicyUID()
	return ev.Evaluate(ctx, req)
}

// incompleteOrDenied applies the allowIncompleteCheck policy to a routing or
// health failure: permit with an auditable reason, or fail closed.
func incompleteOrDenied(policy v1alpha1.SecurityPolicy, allowIncomplete bool, reason string, cause, wrapped error) (spi.EvalResult, error) {
	if allowIncomplete {
		return allowIncompleteResult(policy, "Incomplete check permitted by policy"), nil
	}
	return denyResult(policy, reason+": "+cause.Error()), wrapped
}

func allowIncompleteResult(policy v1alpha1.SecurityPolicy, reason string) spi.EvalResult {
	return spi.EvalResult{
		Decision: spi.DecisionAllow,
		Reason:   reason,
		PolicyID: policy.PolicyUID(),
	}
}

func denyResult(policy v1alpha1.SecurityPolicy, reason string) spi.EvalResult {
	return spi.EvalResult{
		Decision: spi.DecisionDeny,
		Reason:   reason,
		PolicyID: policy.PolicyUID(),
	}
}

func policyEvaluationTimeout(policy v1alpha1.SecurityPolicy, def, max time.Duration) time.Duration {
	t := def
	if policy.Spec.Kind == v1alpha1.PolicyKindCustom && policy.Spec.Spec.Custom != nil && policy.Spec.Spec.Custom.TimeoutSeconds > 0 {
		t = time.Duration(policy.Spec.Spec.Custom.TimeoutSeconds) * time.Second
	}
	if t <= 0 {
		t = 5 * time.Second
	}
	if t > max {
		t = max
	}
	return t
}