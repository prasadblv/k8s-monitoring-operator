package otel

import (
	"context"
	"encoding/json"
	"strings"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// AdmissionEvaluator validates OTelCollector, Instrumentation and BatchJob
// resources on the U1 validating webhook path and delegates other kinds to
// the next evaluator. It implements the fail-closed ports.DecisionEvaluator
// contract owned by the U1 admission Handler.
type AdmissionEvaluator struct {
	Next ports.DecisionEvaluator
}

// PolicyOTelValidation identifies OTelPipeline admission decisions.
const PolicyOTelValidation = "OTelPipelineValidation"

// NewAdmissionEvaluator wraps next with U4 CRD validation.
func NewAdmissionEvaluator(next ports.DecisionEvaluator) *AdmissionEvaluator {
	if next == nil {
		next = ports.DenyAllEvaluator{}
	}
	return &AdmissionEvaluator{Next: next}
}

// BypassDecisionCache implements ports.CacheBypassEvaluator.
func (e *AdmissionEvaluator) BypassDecisionCache(req ports.EvaluationRequest) bool {
	return otelKindOf(req.Object, req.OldObject) != ""
}

// Evaluate implements ports.DecisionEvaluator.
func (e *AdmissionEvaluator) Evaluate(ctx context.Context, req ports.EvaluationRequest) (ports.EvaluationResult, error) {
	kind := otelKindOf(req.Object, req.OldObject)
	if kind == "" {
		next := e.Next
		if next == nil {
			next = ports.DenyAllEvaluator{}
		}
		return next.Evaluate(ctx, req)
	}
	op := strings.ToUpper(strings.TrimSpace(req.Operation))
	if op == "DELETE" {
		return ports.EvaluationResult{
			Allowed: true, PolicyId: PolicyOTelValidation,
			Reason: kind + " deletion admitted: owned children are cleaned up and prior config is retained until removed",
		}, nil
	}
	if req.Object == nil {
		return denyOTel("invalid " + kind + " admission request: object is missing"), nil
	}
	raw, err := json.Marshal(req.Object)
	if err != nil {
		return denyOTel("invalid " + kind + " admission request: object could not be encoded"), nil
	}
	switch kind {
	case "OTelCollector":
		c := &v1alpha1.OTelCollector{}
		if err := json.Unmarshal(raw, c); err != nil {
			return denyOTel("invalid OTelCollector admission request: object could not be decoded"), nil
		}
		if err := ValidateOTelCollectorSpec(&c.Spec); err != nil {
			return denyOTel("invalid OTelCollector: " + err.Error()), nil
		}
		return allowOTel("OTelCollector spec validated: mode, OTLP receivers/exporters, limits, sampling, streaming, batch and C3-A2/A3 fields are valid"), nil
	case "Instrumentation":
		ins := &v1alpha1.Instrumentation{}
		if err := json.Unmarshal(raw, ins); err != nil {
			return denyOTel("invalid Instrumentation admission request: object could not be decoded"), nil
		}
		if err := ValidateInstrumentationSpec(&ins.Spec); err != nil {
			return denyOTel("invalid Instrumentation: " + err.Error()), nil
		}
		return allowOTel("Instrumentation spec validated: selector, language and pinned/optional image are valid"), nil
	case "BatchJob":
		job := &v1alpha1.BatchJob{}
		if err := json.Unmarshal(raw, job); err != nil {
			return denyOTel("invalid BatchJob admission request: object could not be decoded"), nil
		}
		if err := ValidateBatchJobSpec(&job.Spec); err != nil {
			return denyOTel("invalid BatchJob: " + err.Error()), nil
		}
		return allowOTel("BatchJob spec validated: backend, bounded query, schedule and backpressure are valid"), nil
	}
	return denyOTel("unsupported resource kind"), nil
}

func allowOTel(reason string) ports.EvaluationResult {
	return ports.EvaluationResult{Allowed: true, Reason: observability.Redact(reason), PolicyId: PolicyOTelValidation}
}

func denyOTel(reason string) ports.EvaluationResult {
	return ports.EvaluationResult{Allowed: false, Reason: observability.Redact(reason), PolicyId: PolicyOTelValidation}
}

func otelKindOf(obj, old map[string]interface{}) string {
	for _, m := range []map[string]interface{}{obj, old} {
		if m == nil {
			continue
		}
		kind, _ := m["kind"].(string)
		switch kind {
		case "OTelCollector", "Instrumentation", "BatchJob":
		default:
			continue
		}
		apiVersion, _ := m["apiVersion"].(string)
		if apiVersion == "" || strings.HasPrefix(apiVersion, v1alpha1.GroupVersion.Group+"/") {
			return kind
		}
	}
	return ""
}
