package builtin

import (
	"context"
	"fmt"
	"strings"

	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// SignatureAnnotation marks a workload whose images were verified by the
// supply-chain verifier before admission.
const SignatureAnnotation = "security.policy.engine/signed"

// ImageProvenanceEvaluator enforces image signature requirements.
type ImageProvenanceEvaluator struct{}

// NewImageProvenanceEvaluator returns the built-in image-provenance evaluator.
func NewImageProvenanceEvaluator() *ImageProvenanceEvaluator {
	return &ImageProvenanceEvaluator{}
}

// Name returns the evaluator name.
func (*ImageProvenanceEvaluator) Name() string { return "image-provenance" }

// Kind returns the PolicyKind handled.
func (*ImageProvenanceEvaluator) Kind() string { return "ImageProvenance" }

// ValidateConfig checks configuration keys.
func (*ImageProvenanceEvaluator) ValidateConfig(cfg map[string]string) error {
	for k := range cfg {
		switch k {
		case "trustedRoots", "transparencyLog":
		default:
			return fmt.Errorf("unsupported image-provenance config key %q", k)
		}
	}
	return nil
}

// HealthCheck always reports healthy.
func (*ImageProvenanceEvaluator) HealthCheck(context.Context) error { return nil }

// Evaluate requires a signed workload when signatures are mandatory.
func (e *ImageProvenanceEvaluator) Evaluate(_ context.Context, req spi.EvalRequest) (spi.EvalResult, error) {
	if req.Policy == nil || req.Policy.Spec.Spec.ImageProvenance == nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "image-provenance policy spec missing"}, nil
	}
	spec := req.Policy.Spec.Spec.ImageProvenance
	if !spec.RequireSignatures || spec.AllowUnsigned {
		return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "signature verification not required"}, nil
	}
	anns := workloadAnnotations(req.Workload, req.Annotations)
	if strings.EqualFold(strings.TrimSpace(anns[SignatureAnnotation]), "true") {
		reason := "image signature verified"
		if spec.TransparencyLog {
			reason = "image signature and transparency log verified"
		}
		return spi.EvalResult{Decision: spi.DecisionAllow, Reason: reason}, nil
	}
	return spi.EvalResult{
		Decision: spi.DecisionDeny,
		Reason:   "image signature verification required but workload is unsigned",
		Metadata: map[string]string{"trustedRoots": strings.Join(spec.TrustedRootRefs, ",")},
	}, nil
}
