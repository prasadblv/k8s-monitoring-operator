package v1alpha1

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// OperatorConfigMode selects normal operation, degraded (paused) operation, or
// uninstall.
// +kubebuilder:validation:Enum=normal;degraded;uninstall
type OperatorConfigMode string

const (
	OperatorConfigModeNormal    OperatorConfigMode = "normal"
	OperatorConfigModeDegraded  OperatorConfigMode = "degraded"
	OperatorConfigModeUninstall OperatorConfigMode = "uninstall"
)

// OperatorConfigSpec is cluster-scoped operator settings. The resource is a
// singleton per cluster (recommended name "operator-config").
// +kubebuilder:validation:XValidation:rule="!self.deletionRequested || (has(self.deletionReason) && size(self.deletionReason) > 0)",message="deletionReason is required when deletionRequested is true"
// +kubebuilder:validation:XValidation:rule="!self.deletionRequested || self.deletionConsequencesAcknowledged == true",message="deletionConsequencesAcknowledged must be true when deletionRequested is true"
type OperatorConfigSpec struct {
	// Mode controls reconciliation: normal, degraded (paused, data retained) or
	// uninstall (managed retention or explicit audited deletion).
	// +kubebuilder:default=normal
	Mode OperatorConfigMode `json:"mode"`

	// DeletionRequested requests explicit deletion during uninstall.
	// +kubebuilder:default=false
	DeletionRequested bool `json:"deletionRequested"`

	// DeletionReason is required when DeletionRequested is true and is copied
	// into the AuditDecisionRecord reason.
	// +optional
	DeletionReason string `json:"deletionReason,omitempty"`

	// DeletionConsequencesAcknowledged must be true when DeletionRequested is
	// true and is recorded in AuditDecisionRecord.consequences.
	// +kubebuilder:default=false
	DeletionConsequencesAcknowledged bool `json:"deletionConsequencesAcknowledged,omitempty"`

	// DeletionDecisionId optionally supplies the decision id to use for the
	// UNINSTALL_DELETE AuditDecisionRecord; when empty the lifecycle controller
	// generates one.
	// +optional
	DeletionDecisionId string `json:"deletionDecisionId,omitempty"`

	// SecurityPolicyEngine configures the U5 SecurityPolicyEngine.
	// +optional
	SecurityPolicyEngine *SecurityPolicyEngineConfig `json:"securityPolicyEngine,omitempty"`
}

// OperatorConfigStatus reports observed state of the singleton config.
type OperatorConfigStatus struct {
	// ObservedGeneration is the metadata.generation last reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions follows Kubernetes conventions with PascalCase types.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// DeletionDecisionId is the U1-created immutable AuditDecisionRecord
	// decisionId backing an explicit deletion request.
	// +optional
	DeletionDecisionId string `json:"deletionDecisionId,omitempty"`

	// ReconciliationPaused is true when mode is degraded or uninstall.
	// +optional
	ReconciliationPaused bool `json:"reconciliationPaused,omitempty"`
}

// Validate checks cross-field rules that protect explicit deletion (BR5.3).
func (s OperatorConfigSpec) Validate() error {
	switch s.Mode {
	case OperatorConfigModeNormal, OperatorConfigModeDegraded, OperatorConfigModeUninstall:
	default:
		return fmt.Errorf("invalid mode %q: must be one of normal, degraded, uninstall", s.Mode)
	}
	if s.DeletionRequested {
		if s.Mode != OperatorConfigModeUninstall {
			return fmt.Errorf("deletionRequested requires mode=uninstall")
		}
		if s.DeletionReason == "" {
			return fmt.Errorf("deletionRequested requires deletionReason")
		}
		if !s.DeletionConsequencesAcknowledged {
			return fmt.Errorf("deletionRequested requires deletionConsequencesAcknowledged=true")
		}
	}
	if s.SecurityPolicyEngine != nil {
		if err := s.SecurityPolicyEngine.Validate(); err != nil {
			return fmt.Errorf("securityPolicyEngine: %w", err)
		}
	}
	return nil
}

// Paused reports whether reconciliation must be paused for this mode.
func (s OperatorConfigSpec) Paused() bool {
	return s.Mode == OperatorConfigModeDegraded || s.Mode == OperatorConfigModeUninstall
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=opcfg
type OperatorConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OperatorConfigSpec   `json:"spec"`
	Status OperatorConfigStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type OperatorConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OperatorConfig `json:"items"`
}

func init() {
	SchemeBuilder.Register(&OperatorConfig{}, &OperatorConfigList{})
}
