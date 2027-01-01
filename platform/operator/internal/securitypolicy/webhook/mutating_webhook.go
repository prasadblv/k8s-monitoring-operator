package webhook

import (
	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
)

// Mutating webhook behavior (plan Task 3.3, functional spec §2.3):
//
// The SecurityPolicyEngine serves one admission endpoint
// (POST /api/v1/admission/security-policy). The same handler evaluates every
// matching Active policy and, when any violation carries decisionMode=Warn,
// returns a JSONPatch that adds
// security.policy.engine/warning-<policyUid>: "<reason>" annotations to the
// workload. Enforce and Audit modes never modify the workload: Enforce DENYs
// (validating behavior) and Audit only records the violation.
//
// Registration: the mutating webhook configuration is ensured only while any
// Active policy has decisionMode=Warn (See
// controller.WebhookRegistrationReconciler and ShouldRegisterMutatingWebhook
// below). The Kubernetes API server applies the response patch only through
// the mutating configuration; a patch returned to a validating webhook call
// is ignored, so the shared handler is safe for both configurations.
const (
	// WarningAnnotationPrefix prefixes warning annotations added for Warn-mode
	// violations: security.policy.engine/warning-<policyUid>.
	WarningAnnotationPrefix = evaluation.WarningAnnotationPrefix
)

// ShouldRegisterMutatingWebhook reports whether the mutating webhook
// configuration must be registered: true when any Active policy carries
// decisionMode=Warn (plan Task 3.3).
func ShouldRegisterMutatingWebhook(policies []v1alpha1.SecurityPolicy) bool {
	for _, p := range policies {
		if !isActivePolicy(p) {
			continue
		}
		if p.Spec.DecisionMode == v1alpha1.DecisionModeWarn {
			return true
		}
	}
	return false
}

func isActivePolicy(p v1alpha1.SecurityPolicy) bool {
	return p.Status.Phase == "" || p.Status.Phase == v1alpha1.PolicyPhaseActive
}

// WarningAnnotations extracts the Warn-mode warning annotations from a
// pipeline result (diagnostics/tests).
func WarningAnnotations(annotations map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range annotations {
		if len(k) > len(WarningAnnotationPrefix) && k[:len(WarningAnnotationPrefix)] == WarningAnnotationPrefix {
			out[k] = v
		}
	}
	return out
}
