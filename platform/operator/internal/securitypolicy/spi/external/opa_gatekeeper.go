//go:build opa_gatekeeper

package external

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// OPAAdapterName is the adapter name used by SecurityPolicyEvaluator CRDs and
// the OperatorConfig spi.opaGatekeeper toggle.
const OPAAdapterName = "opa-gatekeeper"

func init() {
	RegisterAdapter(OPAAdapterName, func(opts AdapterOptions) (spi.Evaluator, error) {
		return NewOPAAdapter(opts)
	})
}

// OPAAdapter evaluates policies through an OPA Gatekeeper REST endpoint. It
// translates the Contract 5 request into an OPA input document and parses the
// OPA result back into a Contract 5 decision. Compiled only with the
// opa_gatekeeper build tag (plan Task 6.3).
type OPAAdapter struct {
	name     string
	endpoint string
	client   *HTTPAdapterClient
}

// NewOPAAdapter builds the OPA Gatekeeper adapter.
func NewOPAAdapter(opts AdapterOptions) (*OPAAdapter, error) {
	if strings.TrimSpace(opts.Name) == "" {
		opts.Name = OPAAdapterName
	}
	u, err := url.Parse(opts.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("OPA Gatekeeper endpoint %q must be an https URL", opts.Endpoint)
	}
	client := opts.Client
	if client == nil {
		client, err = NewHTTPAdapterClient(ClientOptions{TLS: opts.TLS, Timeout: opts.callTimeout()})
		if err != nil {
			return nil, err
		}
	}
	return &OPAAdapter{name: opts.Name, endpoint: strings.TrimRight(opts.Endpoint, "/"), client: client}, nil
}

// Name returns the adapter name.
func (a *OPAAdapter) Name() string { return a.name }

// Kind returns the policy kind handled.
func (*OPAAdapter) Kind() string { return "Custom" }

// ValidateConfig accepts OPA-specific configuration keys.
func (*OPAAdapter) ValidateConfig(map[string]string) error { return nil }

// HealthCheck GETs <endpoint>/health.
func (a *OPAAdapter) HealthCheck(ctx context.Context) error {
	return a.client.Health(ctx, a.endpoint+"/health")
}

// OPAInput is the OPA input document translated from a Contract 5 request.
type OPAInput struct {
	RequestID   string                 `json:"requestId,omitempty"`
	Operation   string                 `json:"operation,omitempty"`
	Kind        string                 `json:"kind,omitempty"`
	Workload    map[string]interface{} `json:"review"`
	TenantScope string                 `json:"tenantScope"`
	Image       string                 `json:"image,omitempty"`
	PolicyID    string                 `json:"policyId,omitempty"`
}

// OPAResult is the accepted OPA response shape: a direct Contract 5 result or
// an OPA data result with a boolean decision and optional violations.
type OPAResult struct {
	Decision   string   `json:"decision,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Result     *bool    `json:"result,omitempty"`
	Message    string   `json:"message,omitempty"`
	Violations []string `json:"violations,omitempty"`
}

// ToOPAInput translates a Contract 5 evaluation request to the OPA input.
func ToOPAInput(req spi.EvalRequest) OPAInput {
	kind := ""
	if req.Workload != nil {
		if k, ok := req.Workload["kind"].(string); ok {
			kind = k
		}
	}
	return OPAInput{
		RequestID:   req.RequestID,
		Operation:   req.Operation,
		Kind:        kind,
		Workload:    req.Workload,
		TenantScope: req.TenantScope,
		Image:       req.Image,
		PolicyID:    req.PolicyID,
	}
}

// FromOPAResult parses an OPA response into a Contract 5 decision. A boolean
// result maps true->ALLOW, false->DENY; violations are joined into the reason.
// An unknown shape fails closed (DENY).
func FromOPAResult(raw []byte, policyID string) (spi.EvalResult, error) {
	var out OPAResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "parse OPA result: " + err.Error(), PolicyID: policyID}, err
	}
	switch {
	case out.Decision == spi.DecisionAllow || out.Decision == spi.DecisionDeny || out.Decision == spi.DecisionWaived:
		return spi.EvalResult{Decision: out.Decision, Reason: out.Reason, PolicyID: policyID}, nil
	case out.Result != nil:
		decision := spi.DecisionDeny
		if *out.Result {
			decision = spi.DecisionAllow
		}
		reason := out.Message
		if len(out.Violations) > 0 {
			reason = strings.Join(out.Violations, "; ")
		}
		if reason == "" {
			if decision == spi.DecisionAllow {
				reason = "OPA Gatekeeper allowed the request"
			} else {
				reason = "OPA Gatekeeper denied the request"
			}
		}
		return spi.EvalResult{Decision: decision, Reason: reason, PolicyID: policyID}, nil
	default:
		return spi.EvalResult{
			Decision: spi.DecisionDeny,
			Reason:   "OPA Gatekeeper returned an unrecognized result; denied fail closed",
			PolicyID: policyID,
		}, errors.New("unrecognized OPA result")
	}
}

// Evaluate POSTs the translated OPA input to <endpoint>/evaluate.
func (a *OPAAdapter) Evaluate(ctx context.Context, req spi.EvalRequest) (spi.EvalResult, error) {
	body, err := json.Marshal(ToOPAInput(req))
	if err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "encode OPA input: " + err.Error()}, err
	}
	var raw json.RawMessage
	if err := a.client.Do(ctx, a.endpoint+"/evaluate", body, &raw); err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "OPA Gatekeeper evaluation failed: " + err.Error()}, err
	}
	res, err := FromOPAResult(raw, req.PolicyID)
	if err != nil {
		return res, err
	}
	res.EvaluatorName = a.name
	return res, nil
}
