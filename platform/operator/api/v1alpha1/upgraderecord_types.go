package v1alpha1

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// UpgradePhase is the UpgradeRecord state machine phase.
// +kubebuilder:validation:Enum=Pending;Validating;Applying;SmokeCheck;Completed;Failed
type UpgradePhase string

const (
	UpgradePhasePending    UpgradePhase = "Pending"
	UpgradePhaseValidating UpgradePhase = "Validating"
	UpgradePhaseApplying   UpgradePhase = "Applying"
	UpgradePhaseSmokeCheck UpgradePhase = "SmokeCheck"
	UpgradePhaseCompleted  UpgradePhase = "Completed"
	UpgradePhaseFailed     UpgradePhase = "Failed"
)

// SmokeCheckResult is the outcome of the post-upgrade smoke check.
// +kubebuilder:validation:Enum=Passed;Failed;NotRun
type SmokeCheckResult string

const (
	SmokeCheckPassed SmokeCheckResult = "Passed"
	SmokeCheckFailed SmokeCheckResult = "Failed"
	SmokeCheckNotRun SmokeCheckResult = "NotRun"
)

// UpgradeRecordSpec requests an upgrade from one version to another.
type UpgradeRecordSpec struct {
	// UpgradeId uniquely identifies the upgrade.
	// +kubebuilder:validation:MinLength=1
	UpgradeId string `json:"upgradeId"`
	// FromVersion is the semantic version being upgraded from.
	// +kubebuilder:validation:MinLength=1
	FromVersion string `json:"fromVersion"`
	// ToVersion is the semantic version being upgraded to.
	// +kubebuilder:validation:MinLength=1
	ToVersion string `json:"toVersion"`
}

// UpgradeRecordStatus tracks the upgrade state machine.
type UpgradeRecordStatus struct {
	// Phase is the current state machine phase.
	// +kubebuilder:default=Pending
	// +optional
	Phase UpgradePhase `json:"phase,omitempty"`
	// StartedAt is when the upgrade started.
	// +optional
	StartedAt metav1.Time `json:"startedAt,omitempty"`
	// CompletedAt is when the upgrade reached Completed or Failed.
	// +optional
	CompletedAt *metav1.Time `json:"completedAt,omitempty"`
	// PreservedObjectsVerified indicates preserved-object verification passed.
	// +optional
	PreservedObjectsVerified bool `json:"preservedObjectsVerified,omitempty"`
	// SmokeCheckResult is Passed, Failed or NotRun.
	// +kubebuilder:default=NotRun
	// +optional
	SmokeCheckResult SmokeCheckResult `json:"smokeCheckResult,omitempty"`
	// Conditions follow the shared OperatorCondition shape.
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
	// ObservedGeneration is the metadata.generation last reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// Validate checks required upgrade identity fields.
func (s UpgradeRecordSpec) Validate() error {
	if s.UpgradeId == "" {
		return fmt.Errorf("upgradeId is required")
	}
	if s.FromVersion == "" || s.ToVersion == "" {
		return fmt.Errorf("fromVersion and toVersion are required")
	}
	if !semverPattern.MatchString(s.FromVersion) {
		return fmt.Errorf("fromVersion %q is not a semantic version", s.FromVersion)
	}
	if !semverPattern.MatchString(s.ToVersion) {
		return fmt.Errorf("toVersion %q is not a semantic version", s.ToVersion)
	}
	return nil
}

// Terminal reports whether the phase is Completed or Failed.
func (p UpgradePhase) Terminal() bool {
	return p == UpgradePhaseCompleted || p == UpgradePhaseFailed
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=ur
type UpgradeRecord struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   UpgradeRecordSpec   `json:"spec"`
	Status UpgradeRecordStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type UpgradeRecordList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []UpgradeRecord `json:"items"`
}

func init() {
	SchemeBuilder.Register(&UpgradeRecord{}, &UpgradeRecordList{})
}
