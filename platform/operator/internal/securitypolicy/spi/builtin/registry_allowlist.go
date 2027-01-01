package builtin

import (
	"context"
	"fmt"
	"strings"

	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// RegistryAllowlistEvaluator enforces image registry allow/deny lists.
type RegistryAllowlistEvaluator struct{}

// NewRegistryAllowlistEvaluator returns the built-in registry-allowlist evaluator.
func NewRegistryAllowlistEvaluator() *RegistryAllowlistEvaluator {
	return &RegistryAllowlistEvaluator{}
}

// Name returns the evaluator name.
func (*RegistryAllowlistEvaluator) Name() string { return "registry-allowlist" }

// Kind returns the PolicyKind handled.
func (*RegistryAllowlistEvaluator) Kind() string { return "RegistryAllowlist" }

// ValidateConfig accepts no configuration keys.
func (*RegistryAllowlistEvaluator) ValidateConfig(map[string]string) error { return nil }

// HealthCheck always reports healthy.
func (*RegistryAllowlistEvaluator) HealthCheck(context.Context) error { return nil }

// Evaluate checks every container image against the allowlist and denylist.
func (e *RegistryAllowlistEvaluator) Evaluate(_ context.Context, req spi.EvalRequest) (spi.EvalResult, error) {
	if req.Policy == nil || req.Policy.Spec.Spec.RegistryAllowlist == nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "registry-allowlist policy spec missing"}, nil
	}
	spec := req.Policy.Spec.Spec.RegistryAllowlist
	images := make([]string, 0, 2)
	for _, c := range workloadContainers(req.Workload) {
		if strings.TrimSpace(c.Image) != "" {
			images = append(images, c.Image)
		}
	}
	if req.Image != "" {
		images = append(images, req.Image)
	}
	if len(images) == 0 {
		return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "no container images to evaluate"}, nil
	}
	for _, image := range images {
		host, explicit := imageRegistry(image)
		for _, denied := range spec.Denylist {
			if matchRegistryHost(denied, host) {
				return spi.EvalResult{
					Decision: spi.DecisionDeny,
					Reason:   fmt.Sprintf("image %s matches denylisted registry %s", image, host),
					Metadata: map[string]string{"image": image, "registry": host},
				}, nil
			}
		}
		if !explicit && !spec.AllowEmpty {
			return spi.EvalResult{
				Decision: spi.DecisionDeny,
				Reason:   fmt.Sprintf("image %s has no explicit registry and allowEmpty is false", image),
				Metadata: map[string]string{"image": image, "registry": host},
			}, nil
		}
		if len(spec.Allowlist) > 0 {
			allowed := false
			for _, a := range spec.Allowlist {
				if matchRegistryHost(a, host) {
					allowed = true
					break
				}
			}
			if !allowed {
				return spi.EvalResult{
					Decision: spi.DecisionDeny,
					Reason:   fmt.Sprintf("image %s registry %s is not allowlisted", image, host),
					Metadata: map[string]string{"image": image, "registry": host},
				}, nil
			}
		}
	}
	return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "all images use allowed registries"}, nil
}
