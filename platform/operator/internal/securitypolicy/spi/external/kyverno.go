//go:build kyverno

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

// KyvernoAdapterName is the adapter name used by SecurityPolicyEvaluator CRDs
// and the OperatorConfig spi.kyverno toggle.
const KyvernoAdapterName = "kyverno"

func init() {
	RegisterAdapter(KyvernoAdapterName, func(opts AdapterOptions) (spi.Evaluator, error) {
		return NewKyvernoAdapter(opts)
	})
}

// KyvernoAdapter evaluates policies through a Kyverno policy endpoint. It
// translates the Contract 5 request into a Kyverno-style audit input document
// and parses the Kyverno response back into a Contract 5 decision. Compiled
// only with the kyverno build tag (plan Task 6.4).
type KyvernoAdapter struct {
	name     string
	endpoint string
	client   *HTTPAdapterClient
}

// NewKyvernoAdapter builds the Kyverno adapter.
func NewKyvernoAdapter(opts AdapterOptions) (*KyvernoAdapter, error) {
	if strings.TrimSpace(opts.Name) == "" {
		opts.Name = KyvernoAdapterName
	}
	u, err := url.Parse(opts.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("Kyverno endpoint %q must be an https URL", opts.Endpoint)
	}
	client := opts.Client
	if client == nil {
		client, err = NewHTTPAdapterClient(ClientOptions{TLS: opts.TLS, Timeout: opts.callTimeout()})
		if err != nil {
			return nil, err
		}
	}
	return &KyvernoAdapter{name: opts.Name, endpoint: strings.TrimRight(opts.Endpoint, "/"), client: client}, nil
}

// Name returns the adapter name.
func (a *KyvernoAdapter) Name() string { return a.name }

// Kind returns the policy kind handled.
func (*KyvernoAdapter) Kind() string { return "Custom" }

// ValidateConfig accepts Kyverno-specific configuration keys.
func (*KyvernoAdapter) ValidateConfig(map[string]string) error { return nil }

// HealthCheck GETs <endpoint>/health.
func (a *KyvernoAdapter) HealthCheck(ctx context.Context) error {
	return a.client.Health(ctx, a.endpoint+"/health")
}

// KyvernoInput is the Kyverno-style audit input translated from Contract 5.
type KyvernoInput struct {
	RequestID   string                 `json:"requestId,omitempty"`
	Kind        string                 `json:"kind,omitempty"`
	Workload    map[string]interface{} `json:"review"`
	TenantScope string                 `json:"tenantScope"`
	Image       string                 `json:"image,omitempty"`
	PolicyID    string                 `json:"policyId,omitempty"`
}

// KyvernoResult is the accepted Kyverno response shape: a direct Contract 5
// result or a Kyverno pass/fail result with optional policy messages.
type KyvernoResult struct {
	Decision string   `json:"decision,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Pass     *bool    `json:"pass,omitempty"`
	Messages []string `json:"messages,omitempty"`
}

// ToKyvernoInput translates a Contract 5 evaluation request.
func ToKyvernoInput(req spi.EvalRequest) KyvernoInput {
	kind := ""
	if req.Workload != nil {
		if k, ok := req.Workload["kind"].(string); ok {
			kind = k
		}
	}
	return KyvernoInput{
		RequestID:   req.RequestID,
		Kind:        kind,
		Workload:    req.Workload,
		TenantScope: req.TenantScope,
		Image:       req.Image,
		PolicyID:    req.PolicyID,
	}
}

// FromKyvernoResult parses a Kyverno response into a Contract 5 decision.
// pass=true maps to ALLOW, pass=false to DENY; an unknown shape fails closed.
func FromKyvernoResult(raw []byte, policyID string) (spi.EvalResult, error) {
	var out KyvernoResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "parse Kyverno result: " + err.Error(), PolicyID: policyID}, err
	}
	switch {
	case out.Decision == spi.DecisionAllow || out.Decision == spi.DecisionDeny || out.Decision == spi.DecisionWaived:
		return spi.EvalResult{Decision: out.Decision, Reason: out.Reason, PolicyID: policyID}, nil
	case out.Pass != nil:
		decision := spi.DecisionDeny
		if *out.Pass {
			decision = spi.DecisionAllow
		}
		reason := strings.Join(out.Messages, "; ")
		if reason == "" {
			if decision == spi.DecisionAllow {
				reason = "Kyverno policy check passed"
			} else {
				reason = "Kyverno policy check failed"
			}
		}
		return spi.EvalResult{Decision: decision, Reason: reason, PolicyID: policyID}, nil
	default:
		return spi.EvalResult{
			Decision: spi.DecisionDeny,
			Reason:   "Kyverno returned an unrecognized result; denied fail closed",
			PolicyID: policyID,
		}, errors.New("unrecognized Kyverno result")
	}
}

// Evaluate POSTs the translated Kyverno input to <endpoint>/evaluate.
func (a *KyvernoAdapter) Evaluate(ctx context.Context, req spi.EvalRequest) (spi.EvalResult, error) {
	body, err := json.Marshal(ToKyvernoInput(req))
	if err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "encode Kyverno input: " + err.Error()}, err
	}
	var raw json.RawMessage
	if err := a.client.Do(ctx, a.endpoint+"/evaluate", body, &raw); err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "Kyverno evaluation failed: " + err.Error()}, err
	}
	res, err := FromKyvernoResult(raw, req.PolicyID)
	if err != nil {
		return res, err
	}
	res.EvaluatorName = a.name
	return res, nil
}
