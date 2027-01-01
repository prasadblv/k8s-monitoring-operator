package v1alpha1

import (
	"fmt"
	"regexp"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var crdKindPattern = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// CRDVersionSpec is a registry entry for a CRD kind and served version.
// +kubebuilder:validation:XValidation:rule="!self.deprecated || has(self.deprecationEndsAt)",message="deprecationEndsAt is required when deprecated is true"
type CRDVersionSpec struct {
	// Group is the API group (monitoring.platform.io).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=monitoring.platform.io
	Group string `json:"group"`

	// Version is the Kubernetes API version label (for example v1alpha1).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Version string `json:"version"`

	// Kind is the PascalCase CRD kind.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^[A-Z][A-Za-z0-9]*$`
	Kind string `json:"kind"`

	// Served indicates this version is currently served.
	Served bool `json:"served"`

	// Storage indicates this version is the storage version (exactly one per kind).
	Storage bool `json:"storage"`

	// Deprecated marks the version as deprecated.
	// +kubebuilder:default=false
	Deprecated bool `json:"deprecated"`

	// DeprecationEndsAt is required when deprecated is true; the version remains
	// served until this time.
	// +optional
	DeprecationEndsAt *metav1.Time `json:"deprecationEndsAt,omitempty"`

	// SchemaFingerprint is the sha256 of the generated CRD schema; compared
	// against CI drift checks.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	SchemaFingerprint string `json:"schemaFingerprint"`
}

// CRDVersionStatus reports reconciliation state of the registry entry.
type CRDVersionStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// Validate checks a single CRDVersion entry.
func (s CRDVersionSpec) Validate() error {
	if s.Group != GroupName {
		return fmt.Errorf("group %q is invalid: must be %s", s.Group, GroupName)
	}
	if s.Version == "" {
		return fmt.Errorf("version is required")
	}
	if !crdKindPattern.MatchString(s.Kind) {
		return fmt.Errorf("kind %q must be PascalCase", s.Kind)
	}
	if !s.Served && !s.Storage {
		return fmt.Errorf("CRD version %s/%s %s must be served or storage", s.Group, s.Version, s.Kind)
	}
	if s.Deprecated && s.DeprecationEndsAt == nil {
		return fmt.Errorf("deprecationEndsAt is required when deprecated is true")
	}
	if s.SchemaFingerprint == "" {
		return fmt.Errorf("schemaFingerprint is required")
	}
	return nil
}

// ValidateCRDVersionRegistry enforces exactly one storage version per kind and
// validates every entry.
func ValidateCRDVersionRegistry(entries []CRDVersion) error {
	storageByKind := map[string]int{}
	for i := range entries {
		if err := entries[i].Spec.Validate(); err != nil {
			return fmt.Errorf("crdversion %s/%s: %w", entries[i].Name, entries[i].Spec.Version, err)
		}
		if _, seen := storageByKind[entries[i].Spec.Kind]; !seen {
			storageByKind[entries[i].Spec.Kind] = 0
		}
		if entries[i].Spec.Storage {
			storageByKind[entries[i].Spec.Kind]++
		}
	}
	for kind, count := range storageByKind {
		if count != 1 {
			return fmt.Errorf("kind %s has %d storage versions: exactly one storage version per kind is required", kind, count)
		}
	}
	return nil
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=crdv
type CRDVersion struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   CRDVersionSpec   `json:"spec"`
	Status CRDVersionStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type CRDVersionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []CRDVersion `json:"items"`
}

func init() {
	SchemeBuilder.Register(&CRDVersion{}, &CRDVersionList{})
}
