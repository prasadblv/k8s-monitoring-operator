// Package spi defines the SecurityPolicyEvaluator SPI (Contract 5): the
// request/result shapes exchanged between the SecurityPolicyEngine pipeline
// and built-in or external evaluators.
package spi

import (
	"context"
	"encoding/json"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// Decision values follow Contract 5.
const (
	DecisionAllow  = "ALLOW"
	DecisionDeny   = "DENY"
	DecisionWaived = "WAIVED"
)

// Severity values follow Contract 5.
const (
	SeverityCritical = "CRITICAL"
	SeverityHigh     = "HIGH"
	SeverityMedium   = "MEDIUM"
	SeverityLow      = "LOW"
	SeverityInfo     = "INFO"
)

// Actor identifies the principal that triggered an admission or evaluation.
type Actor struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// EvalRequest is the input to a policy evaluator.
type EvalRequest struct {
	RequestID   string                 `json:"requestId,omitempty"`
	TenantScope string                 `json:"tenantScope,omitempty"`
	TenantID    string                 `json:"tenantId,omitempty"`
	ClusterID   string                 `json:"clusterId,omitempty"`
	Namespace   string                 `json:"namespace,omitempty"`
	Workload    map[string]interface{} `json:"workload,omitempty"`
	Image       string                 `json:"image,omitempty"`
	Annotations map[string]string      `json:"annotations,omitempty"`
	Actor       Actor                  `json:"actor,omitempty"`
	Operation   string                 `json:"operation,omitempty"`
	PolicyID    string                 `json:"policyId,omitempty"`
	// Policy is the SecurityPolicy currently being evaluated. The pipeline
	// sets it before invoking the evaluator; external callers leave it nil.
	Policy *v1alpha1.SecurityPolicy `json:"-"`
}

// EvalResult is the Contract 5 policy evaluation result plus pipeline-internal
// metadata used for auditing.
type EvalResult struct {
	Decision         string            `json:"decision"`
	Reason           string            `json:"reason"`
	PolicyID         string            `json:"policyId,omitempty"`
	Severity         string            `json:"severity,omitempty"`
	AffectedPackages []string          `json:"affectedPackages,omitempty"`
	EvaluatorName    string            `json:"evaluatorName,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
	Inputs           map[string]string `json:"inputs,omitempty"`
}

// Allowed reports whether the result permits admission.
func (r EvalResult) Allowed() bool { return r.Decision == "" || r.Decision == DecisionAllow }

// UnmarshalResult decodes a Contract 5 result, defaulting an empty decision to
// DENY (fail closed).
func UnmarshalResult(raw []byte) (EvalResult, error) {
	var r EvalResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return EvalResult{Decision: DecisionDeny}, err
	}
	if r.Decision == "" {
		r.Decision = DecisionDeny
	}
	return r, nil
}

// PolicyResult records the per-policy outcome of one pipeline evaluation.
type PolicyResult struct {
	PolicyID      string `json:"policyId"`
	PolicyName    string `json:"policyName,omitempty"`
	PolicyUID     string `json:"policyUid,omitempty"`
	Decision      string `json:"decision"`
	Reason        string `json:"reason,omitempty"`
	Mode          string `json:"mode,omitempty"`
	Severity      string `json:"severity,omitempty"`
	EvaluatorName string `json:"evaluatorName,omitempty"`
}

// PipelineResult is the aggregated admission decision for a request.
type PipelineResult struct {
	Allowed     bool              `json:"allowed"`
	Decision    string            `json:"decision"`
	Reason      string            `json:"reason,omitempty"`
	Results     []PolicyResult    `json:"results,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	RateLimited bool              `json:"rateLimited,omitempty"`
}

// Evaluator is the SPI contract implemented by built-in and external
// evaluators.
type Evaluator interface {
	Name() string
	Kind() string
	Evaluate(ctx context.Context, req EvalRequest) (EvalResult, error)
	ValidateConfig(cfg map[string]string) error
	HealthCheck(ctx context.Context) error
}
