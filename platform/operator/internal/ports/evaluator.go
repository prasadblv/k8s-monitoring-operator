// Package ports defines the interfaces (ports) that OperatorCore depends on
// and that adapters implement. The core imports no concrete adapter and no
// cloud-provider SDK (port/adapter boundary, NFR8.4).
package ports

import (
	"context"
	"errors"
)

// EvaluationRequest is the normalised admission request passed to a
// DecisionEvaluator.
type EvaluationRequest struct {
	ReviewUid string
	Operation string
	Namespace string
	Name      string
	Object    map[string]interface{}
	OldObject map[string]interface{}
	UserInfo  map[string]interface{}
	ClusterId string
	TenantId  string
}

// EvaluationResult is a policy or vulnerability-gate decision.
type EvaluationResult struct {
	Allowed  bool
	Reason   string
	PolicyId string
	Inputs   map[string]string
}

// PolicyVersionProvider is optionally implemented by evaluators that can
// report a policy or vulnerability-DB version. The admission decision cache
// includes the reported version in its cache key so a policy change
// invalidates previously cached decisions.
type PolicyVersionProvider interface {
	PolicyVersion() string
}

// CacheBypassEvaluator is optionally implemented by evaluators whose decisions
// depend on live cluster state that can change without a policy-version bump.
// When BypassDecisionCache returns true for a request, the admission Handler
// neither reads nor writes the decision cache for that request.
type CacheBypassEvaluator interface {
	BypassDecisionCache(req EvaluationRequest) bool
}

// DecisionEvaluator evaluates an admission request. Implementations (U5
// SecurityPolicyEngine, U6 VulnerabilityGate) are wired in as adapters.
//
// Fail-closed contract: the caller MUST treat any error, timeout, cancelled
// context or incomplete result as a deny, MUST NOT retry on the admission
// request path, and MUST record an AuditDecisionRecord with the decision
// reason (including failures) before returning a response. An evaluator must
// honour ctx deadlines.
type DecisionEvaluator interface {
	Evaluate(ctx context.Context, req EvaluationRequest) (EvaluationResult, error)
}

// ErrEvaluatorUnavailable is returned when no evaluator is wired or the
// evaluator cannot be reached.
var ErrEvaluatorUnavailable = errors.New("decision evaluator unavailable")

// ErrAuditWriteFailed is returned when the audit record for a decision could
// not be persisted. The decision must fail closed.
var ErrAuditWriteFailed = errors.New("audit decision record write failed")

// DenyAllEvaluator is a fail-closed evaluator used when no concrete adapter is
// wired. It never allows a workload.
type DenyAllEvaluator struct{}

// Evaluate always denies with a clear, secret-free reason.
func (DenyAllEvaluator) Evaluate(_ context.Context, _ EvaluationRequest) (EvaluationResult, error) {
	return EvaluationResult{}, ErrEvaluatorUnavailable
}
