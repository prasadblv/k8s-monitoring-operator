package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EbpfAgentPolicy defines U2's policy and validation expectations for the
// separately scoped eBPF agent (US5.5 / Contract 1 amendment CR-3).
// U2 validates the policy; U11 owns the DaemonSet implementation.
// Cluster-scoped.

// EbpfAgentPolicySpec describes enablement, ServiceAccount isolation and
// hardening evidence requirements for the eBPF agent.
type EbpfAgentPolicySpec struct {
	// Enabled controls whether the eBPF agent may be deployed; default false.
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// ServiceAccountName is the dedicated ServiceAccount for the agent; it
	// must never reuse an operator ServiceAccount.
	// +kubebuilder:default=ebpf-agent
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	// MinimalPrivileges lists the minimal capabilities/privileges granted to
	// the agent; wildcard or cluster-admin privileges are rejected.
	// +optional
	MinimalPrivileges []string `json:"minimalPrivileges,omitempty"`
	// IsolatedFromOperatorRBAC requires isolation from operator RBAC
	// (default true).
	// +kubebuilder:default=true
	// +optional
	IsolatedFromOperatorRBAC *bool `json:"isolatedFromOperatorRBAC,omitempty"`
	// ImageHardeningValidated records that image hardening was validated by a
	// security test (required when enabled; default false).
	// +kubebuilder:default=false
	// +optional
	ImageHardeningValidated bool `json:"imageHardeningValidated,omitempty"`
	// SecurityTestRef references the passing security-test evidence
	// (required when enabled).
	// +optional
	SecurityTestRef string `json:"securityTestRef,omitempty"`
}

// IsolatedFromOperatorRBACOrDefault reports the effective isolation setting.
func (s EbpfAgentPolicySpec) IsolatedFromOperatorRBACOrDefault() bool {
	if s.IsolatedFromOperatorRBAC == nil {
		return true
	}
	return *s.IsolatedFromOperatorRBAC
}

// EbpfAgentPolicyStatus reports validation state.
type EbpfAgentPolicyStatus struct {
	// Validated is true when the policy passed validation.
	// +optional
	Validated bool `json:"validated,omitempty"`
	// ObservedGeneration mirrors metadata.generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Conditions carry PascalCase conditions (Ready etc.).
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=eap
type EbpfAgentPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   EbpfAgentPolicySpec   `json:"spec"`
	Status EbpfAgentPolicyStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type EbpfAgentPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []EbpfAgentPolicy `json:"items"`
}

func init() {
	SchemeBuilder.Register(&EbpfAgentPolicy{}, &EbpfAgentPolicyList{})
}
