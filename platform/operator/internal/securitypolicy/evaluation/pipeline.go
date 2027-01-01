package evaluation

import (
	"context"
	"fmt"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// WarningAnnotationPrefix prefixes annotations added for Warn-mode violations.
// Full key form: security.policy.engine/warning-<policyUid>.
const WarningAnnotationPrefix = "security.policy.engine/warning-"

// PipelineOptions configures the pipeline.
type PipelineOptions struct {
	Cache          *PolicyCache
	Registry       *spi.Registry
	Wrapper        *FailClosedWrapper
	Limiter        *TenantRateLimiter
	Clock          ports.Clock
	DefaultTimeout time.Duration
}

// Pipeline evaluates admission requests against matching active policies in
// priority order (plan Task 4.2).
type Pipeline struct {
	cache   *PolicyCache
	reg     *spi.Registry
	wrapper *FailClosedWrapper
	limiter *TenantRateLimiter
	clock   ports.Clock
}

// NewPipeline creates a pipeline, filling in safe defaults.
func NewPipeline(opts PipelineOptions) *Pipeline {
	if opts.Cache == nil {
		opts.Cache = NewPolicyCache(CacheOptions{})
	}
	if opts.Registry == nil {
		opts.Registry = spi.NewRegistry()
	}
	if opts.Wrapper == nil {
		opts.Wrapper = NewFailClosedWrapper(WrapperOptions{
			Router:         NewRouter(opts.Registry),
			DefaultTimeout: opts.DefaultTimeout,
		})
	}
	if opts.Limiter == nil {
		opts.Limiter = NewTenantRateLimiter(RateLimitOptions{})
	}
	if opts.Clock == nil {
		opts.Clock = ports.RealClock{}
	}
	return &Pipeline{
		cache:   opts.Cache,
		reg:     opts.Registry,
		wrapper: opts.Wrapper,
		limiter: opts.Limiter,
		clock:   opts.Clock,
	}
}

// Cache returns the pipeline's policy cache.
func (p *Pipeline) Cache() *PolicyCache { return p.cache }

// Registry returns the pipeline's SPI registry.
func (p *Pipeline) Registry() *spi.Registry { return p.reg }

// Wrapper returns the pipeline's fail-closed wrapper.
func (p *Pipeline) Wrapper() *FailClosedWrapper { return p.wrapper }

// Limiter returns the pipeline's rate limiter.
func (p *Pipeline) Limiter() *TenantRateLimiter { return p.limiter }

// PolicyMatches reports whether policy applies to the request's tenant scope.
func PolicyMatches(policy v1alpha1.SecurityPolicy, req spi.EvalRequest) bool {
	switch policy.Spec.Scope {
	case v1alpha1.PolicyScopeCluster:
		return true
	case v1alpha1.PolicyScopeTenant:
		tenant := policy.Spec.TenantRef
		if tenant == "" {
			return false
		}
		return tenant == req.TenantScope || tenant == req.TenantID
	default:
		return false
	}
}

// Evaluate evaluates all matching active policies and returns the aggregated
// decision.
func (p *Pipeline) Evaluate(ctx context.Context, req spi.EvalRequest) spi.PipelineResult {
	active := p.cache.ListActive()
	matching := make([]v1alpha1.SecurityPolicy, 0, len(active))
	for _, pol := range active {
		if PolicyMatches(pol, req) {
			matching = append(matching, pol)
		}
	}
	result := spi.PipelineResult{
		Allowed:     true,
		Decision:    spi.DecisionAllow,
		Reason:      "no matching policies",
		Annotations: map[string]string{},
	}
	if len(matching) == 0 {
		return result
	}
	rateKey := req.TenantScope
	if rateKey == "" {
		rateKey = req.TenantID
	}
	if rateKey == "" {
		rateKey = "cluster"
	}
	if !p.limiter.Allow(rateKey) {
		result.Allowed = false
		result.Decision = spi.DecisionDeny
		result.Reason = "Tenant rate limit exceeded"
		result.RateLimited = true
		return result
	}
	result.Reason = "allowed by policy"
	for _, pol := range matching {
		res, err := p.wrapper.Evaluate(ctx, pol, req)
		mode := pol.Spec.DecisionMode
		if mode == "" {
			mode = v1alpha1.DecisionModeEnforce
		}
		pr := spi.PolicyResult{
			PolicyID:      pol.PolicyUID(),
			PolicyName:    pol.Name,
			PolicyUID:     pol.PolicyUID(),
			Decision:      res.Decision,
			Reason:        res.Reason,
			Mode:          string(mode),
			Severity:      res.Severity,
			EvaluatorName: res.EvaluatorName,
		}
		if err != nil {
			// The fail-closed wrapper denies every failure it does not
			// explicitly permit via allowIncompleteCheck; a denied evaluation
			// short-circuits the pipeline (BR2.1, BR2.2).
			pr.Decision = spi.DecisionDeny
			pr.Reason = res.Reason
			result.Results = append(result.Results, pr)
			result.Allowed = false
			result.Decision = spi.DecisionDeny
			result.Reason = res.Reason
			return result
		}
		result.Results = append(result.Results, pr)
		if res.Allowed() {
			continue
		}
		switch mode {
		case v1alpha1.DecisionModeAudit:
			// Record the violation but allow admission.
			continue
		case v1alpha1.DecisionModeWarn:
			result.Annotations[WarningAnnotationPrefix+pol.PolicyUID()] = res.Reason
			continue
		default: // Enforce
			result.Allowed = false
			result.Decision = spi.DecisionDeny
			result.Reason = res.Reason
			return result
		}
	}
	return result
}

// EvaluatePolicy evaluates a single policy regardless of tenant/scope
// matching (used by the Contract 5 SPI endpoint). It always returns a result
// with PolicyID populated.
func (p *Pipeline) EvaluatePolicy(ctx context.Context, policy v1alpha1.SecurityPolicy, req spi.EvalRequest) spi.EvalResult {
	res, err := p.wrapper.Evaluate(ctx, policy, req)
	if err != nil {
		if res.Reason == "" {
			res.Reason = err.Error()
		}
		res.Decision = spi.DecisionDeny
		res.PolicyID = policy.PolicyUID()
		return res
	}
	if res.PolicyID == "" {
		res.PolicyID = policy.PolicyUID()
	}
	return res
}

// EvaluateByID resolves an active policy from the cache and evaluates it.
// The boolean is false when the policy is unknown or not Active (404).
func (p *Pipeline) EvaluateByID(ctx context.Context, policyID string, req spi.EvalRequest) (spi.EvalResult, bool) {
	policy, ok := p.cache.GetActive(policyID)
	if !ok {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: fmt.Sprintf("policy %q not found or inactive", policyID), PolicyID: policyID}, false
	}
	return p.EvaluatePolicy(ctx, policy, req), true
}

// EvaluateByIDDetailed is like EvaluateByID but also returns the underlying
// fail-closed wrapper error so callers can map timeout/unhealthy to 504/503.
func (p *Pipeline) EvaluateByIDDetailed(ctx context.Context, policyID string, req spi.EvalRequest) (spi.EvalResult, error, bool) {
	policy, ok := p.cache.GetActive(policyID)
	if !ok {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: fmt.Sprintf("policy %q not found or inactive", policyID), PolicyID: policyID}, nil, false
	}
	res, err := p.wrapper.Evaluate(ctx, policy, req)
	if err != nil {
		if res.Reason == "" {
			res.Reason = err.Error()
		}
		res.Decision = spi.DecisionDeny
		res.PolicyID = policy.PolicyUID()
		return res, err, true
	}
	if res.PolicyID == "" {
		res.PolicyID = policy.PolicyUID()
	}
	return res, nil, true
}

// Now returns the pipeline clock's current time.
func (p *Pipeline) Now() time.Time { return p.clock.Now() }
