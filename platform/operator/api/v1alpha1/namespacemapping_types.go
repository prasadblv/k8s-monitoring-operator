package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NamespaceMapping associates an existing Kubernetes namespace with a tenant
// without recreating workloads (Contract 22 / U2 CRD addition CR-2).
// Cluster-scoped: one mapping record per namespace.

// NamespaceMappingType classifies how a namespace belongs to a tenant.
// +kubebuilder:validation:Enum=owned;mapped
type NamespaceMappingType string

const (
	// NamespaceMappingTypeOwned is a namespace owned by the tenant.
	NamespaceMappingTypeOwned NamespaceMappingType = "owned"
	// NamespaceMappingTypeMapped is a pre-existing namespace mapped to the tenant.
	NamespaceMappingTypeMapped NamespaceMappingType = "mapped"
)

// NamespaceMappingStatusType is the reconciliation status of a mapping.
// +kubebuilder:validation:Enum=Pending;Active;Conflict
type NamespaceMappingStatusType string

const (
	NamespaceMappingStatusPending  NamespaceMappingStatusType = "Pending"
	NamespaceMappingStatusActive   NamespaceMappingStatusType = "Active"
	NamespaceMappingStatusConflict NamespaceMappingStatusType = "Conflict"
)

// NamespaceMappingSpec defines a namespace-to-tenant association.
type NamespaceMappingSpec struct {
	// TenantId references the owning/mapping Tenant metadata.name.
	// +kubebuilder:validation:MinLength=1
	TenantId string `json:"tenantId"`
	// Namespace is the Kubernetes namespace name.
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace"`
	// MappingType is owned (tenant owns the namespace) or mapped (existing
	// namespace associated with the tenant; workloads are not recreated).
	MappingType NamespaceMappingType `json:"mappingType"`
	// OwnedByTenant is true when mappingType=owned and false when mapped.
	OwnedByTenant bool `json:"ownedByTenant"`
}

// NamespaceMappingStatus reports resolution state and conflicts.
type NamespaceMappingStatus struct {
	// Status is Pending, Active or Conflict.
	// +kubebuilder:validation:Enum=Pending;Active;Conflict
	// +optional
	Status string `json:"status,omitempty"`
	// Message states why in secret-free prose.
	// +optional
	Message string `json:"message,omitempty"`
	// ObservedGeneration mirrors metadata.generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Conditions carry PascalCase conditions (Ready etc.).
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=nsm
type NamespaceMapping struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   NamespaceMappingSpec   `json:"spec"`
	Status NamespaceMappingStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type NamespaceMappingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NamespaceMapping `json:"items"`
}

func init() {
	SchemeBuilder.Register(&NamespaceMapping{}, &NamespaceMappingList{})
}
