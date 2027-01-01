package monitoring

import (
	"context"
	"encoding/json"
	"strings"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// PolicyMonitoringValidation identifies MonitoringStack admission decisions.
const PolicyMonitoringValidation = "MonitoringStackValidation"

// AdmissionEvaluator validates MonitoringStack create/update requests (mode,
// attach endpoints/credential SecretReference constraints, backend/retention)
// and delegates every other resource to the next evaluator (default
// ports.DenyAllEvaluator). U1's admission Handler keeps ownership of the
// fail-closed budget and mandatory AuditDecisionRecord write.
type AdmissionEvaluator struct {
	Next ports.DecisionEvaluator
}

// NewAdmissionEvaluator wraps next with MonitoringStack validation.
func NewAdmissionEvaluator(next ports.DecisionEvaluator) *AdmissionEvaluator {
	if next == nil {
		next = ports.DenyAllEvaluator{}
	}
	return &AdmissionEvaluator{Next: next}
}

// BypassDecisionCache implements ports.CacheBypassEvaluator: MonitoringStack
// admission decisions are never served from or written into the admission
// cache.
func (e *AdmissionEvaluator) BypassDecisionCache(req ports.EvaluationRequest) bool {
	return monitoringKindOf(req.Object, req.OldObject) != ""
}

// Evaluate implements ports.DecisionEvaluator.
func (e *AdmissionEvaluator) Evaluate(ctx context.Context, req ports.EvaluationRequest) (ports.EvaluationResult, error) {
	if monitoringKindOf(req.Object, req.OldObject) != "MonitoringStack" {
		next := e.Next
		if next == nil {
			next = ports.DenyAllEvaluator{}
		}
		return next.Evaluate(ctx, req)
	}
	op := strings.ToUpper(strings.TrimSpace(req.Operation))
	if op == "DELETE" {
		return ports.EvaluationResult{
			Allowed:  true,
			Reason:   "MonitoringStack deletion admitted: owned children are garbage-collected and no fallback stack is deployed",
			PolicyId: PolicyMonitoringValidation,
		}, nil
	}
	stack := &v1alpha1.MonitoringStack{}
	if req.Object == nil {
		return denyMonitoring("invalid MonitoringStack admission request: object is missing"), nil
	}
	raw, err := json.Marshal(req.Object)
	if err != nil {
		return denyMonitoring("invalid MonitoringStack admission request: object could not be encoded"), nil
	}
	if err := json.Unmarshal(raw, stack); err != nil {
		return denyMonitoring("invalid MonitoringStack admission request: object could not be decoded"), nil
	}
	if stack.Name == "" {
		stack.Name = req.Name
	}
	if strings.TrimSpace(stack.Name) == "" {
		return denyMonitoring("invalid MonitoringStack: metadata.name is required"), nil
	}
	if err := ValidateMonitoringStackSpec(stack.Spec); err != nil {
		return denyMonitoring("invalid MonitoringStack: " + err.Error()), nil
	}
	return ports.EvaluationResult{
		Allowed:  true,
		Reason:   "MonitoringStack spec validated: mode, endpoints, C2-A1 credentialSecretRef, C2-A2 backend and retention are valid",
		PolicyId: PolicyMonitoringValidation,
	}, nil
}

func denyMonitoring(reason string) ports.EvaluationResult {
	return ports.EvaluationResult{
		Allowed:  false,
		Reason:   observability.Redact(reason),
		PolicyId: PolicyMonitoringValidation,
	}
}

func monitoringKindOf(obj, old map[string]interface{}) string {
	for _, m := range []map[string]interface{}{obj, old} {
		if m == nil {
			continue
		}
		kind, _ := m["kind"].(string)
		if kind != "MonitoringStack" {
			continue
		}
		apiVersion, _ := m["apiVersion"].(string)
		if apiVersion == "" || strings.HasPrefix(apiVersion, v1alpha1.GroupVersion.Group+"/") {
			return kind
		}
	}
	return ""
}
