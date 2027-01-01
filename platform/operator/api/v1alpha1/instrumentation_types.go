package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Instrumentation CRD schema (Contract 3 amendment C3-A1). Namespaced.

// InstrumentationLanguage is a supported auto-instrumentation language.
// +kubebuilder:validation:Enum=java;python;go;rust
type InstrumentationLanguage string

const (
	InstrumentationLanguageJava   InstrumentationLanguage = "java"
	InstrumentationLanguagePython InstrumentationLanguage = "python"
	InstrumentationLanguageGo     InstrumentationLanguage = "go"
	InstrumentationLanguageRust   InstrumentationLanguage = "rust"
)

// InstrumentationSpec declares auto-instrumentation for matching workloads.
type InstrumentationSpec struct {
	// Selector matches workloads in the same namespace only.
	Selector metav1.LabelSelector `json:"selector"`
	// Language selects the instrumentation hook language.
	Language InstrumentationLanguage `json:"language"`
	// Image optionally pins the instrumentation image; only images in the
	// U15 pinned allowlist are accepted.
	// +optional
	Image string `json:"image,omitempty"`
	// CollectorEndpoint optionally overrides the OTLP endpoint; defaults to
	// the namespace sidecar/gateway collector.
	// +optional
	CollectorEndpoint string `json:"collectorEndpoint,omitempty"`
	// Enabled toggles injection; default true.
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// InstrumentedWorkload records one matched workload's injection state.
type InstrumentedWorkload struct {
	Namespace string `json:"namespace,omitempty"`
	// +kubebuilder:validation:Enum=Deployment;StatefulSet;DaemonSet
	Kind string `json:"kind,omitempty"`
	Name string `json:"name,omitempty"`
	// +kubebuilder:validation:Enum=Injected;NotInjected;Unchanged;Removed;Skipped
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// InstrumentationStatus reports observed instrumentation state.
type InstrumentationStatus struct {
	// +kubebuilder:validation:Enum=Pending;Applied;Unsupported;Failed;Unchanged
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
	// +optional
	InstrumentedWorkloads []InstrumentedWorkload `json:"instrumentedWorkloads,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=instr
type Instrumentation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   InstrumentationSpec   `json:"spec"`
	Status InstrumentationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type InstrumentationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Instrumentation `json:"items"`
}

// EffectiveEnabled returns spec.enabled default true.
func (s InstrumentationSpec) EffectiveEnabled() bool {
	if s.Enabled == nil {
		return true
	}
	return *s.Enabled
}

func init() {
	SchemeBuilder.Register(&Instrumentation{}, &InstrumentationList{})
}
