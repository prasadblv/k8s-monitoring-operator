package builtin

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// policyWith builds a SecurityPolicy carrying the given kind-specific spec.
func policyWith(kind v1alpha1.PolicyKind, spec v1alpha1.PolicySpec) *v1alpha1.SecurityPolicy {
	return &v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "test-policy", UID: types.UID("uid-test")},
		Spec: v1alpha1.SecurityPolicySpec{
			Kind:         kind,
			Scope:        v1alpha1.PolicyScopeCluster,
			DecisionMode: v1alpha1.DecisionModeEnforce,
			Priority:     100,
			Spec:         spec,
		},
	}
}

func podSecurityPolicy(level string, exemptions ...string) *v1alpha1.SecurityPolicy {
	return policyWith(v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicySpec{
		PodSecurity: &v1alpha1.PodSecuritySpec{Level: level, Exemptions: exemptions},
	})
}

func workloadAdmissionPolicy(rules ...v1alpha1.AdmissionRule) *v1alpha1.SecurityPolicy {
	return policyWith(v1alpha1.PolicyKindWorkloadAdmission, v1alpha1.PolicySpec{
		WorkloadAdmission: &v1alpha1.WorkloadAdmissionSpec{Rules: rules},
	})
}

func registryAllowlistPolicy(allowlist, denylist []string, allowEmpty bool) *v1alpha1.SecurityPolicy {
	return policyWith(v1alpha1.PolicyKindRegistryAllowlist, v1alpha1.PolicySpec{
		RegistryAllowlist: &v1alpha1.RegistryAllowlistSpec{
			Allowlist: allowlist, Denylist: denylist, AllowEmpty: allowEmpty,
		},
	})
}

func imageProvenancePolicy(requireSignatures bool, allowUnsigned bool, transparencyLog bool) *v1alpha1.SecurityPolicy {
	return policyWith(v1alpha1.PolicyKindImageProvenance, v1alpha1.PolicySpec{
		ImageProvenance: &v1alpha1.ImageProvenanceSpec{
			RequireSignatures: requireSignatures,
			AllowUnsigned:     allowUnsigned,
			TransparencyLog:   transparencyLog,
			TrustedRootRefs:   []string{"trusted-roots-fulcio"},
		},
	})
}

// podWorkload builds a Pod workload map with the given container security
// contexts and pod-level security context.
func podWorkload(name string, containers ...map[string]interface{}) map[string]interface{} {
	containerList := make([]interface{}, 0, len(containers))
	for _, c := range containers {
		containerList = append(containerList, c)
	}
	return map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]interface{}{"name": name, "namespace": "default"},
		"spec": map[string]interface{}{
			"containers": containerList,
		},
	}
}

func container(name, image string, securityContext map[string]interface{}) map[string]interface{} {
	c := map[string]interface{}{"name": name, "image": image}
	if securityContext != nil {
		c["securityContext"] = securityContext
	}
	return c
}

func boolInterface(b bool) interface{} { return b }

func stringSliceInterface(items ...string) []interface{} {
	out := make([]interface{}, 0, len(items))
	for _, s := range items {
		out = append(out, s)
	}
	return out
}