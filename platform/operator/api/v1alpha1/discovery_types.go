package v1alpha1

import (
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Discovery window and resync defaults (BR2.1, BR2.2).
const (
	DiscoveryWindow          = 30 * time.Second
	DefaultFullResyncSeconds = 600
	MinFullResyncSeconds     = 1
	ResourceKindNode         = "Node"
	ResourceKindNamespace    = "Namespace"
	ResourceKindDeployment   = "Deployment"
	ResourceKindStatefulSet  = "StatefulSet"
	ResourceKindDaemonSet    = "DaemonSet"
	ResourceKindPod          = "Pod"
	ResourceKindService      = "Service"
	ResourceKindStorageClass = "StorageClass"
	ResourceKindCNIComponent = "CNIComponent"
	ResourceKindCSIComponent = "CSIComponent"
	ComponentTypeCNI         = "CNI"
	ComponentTypeCSI         = "CSI"
)

// DiscoverySnapshotSpec controls the periodic full resync cadence.
type DiscoverySnapshotSpec struct {
	// FullResyncIntervalSeconds is the periodic full resync interval (default
	// 600 seconds = 10 minutes).
	// +kubebuilder:default=600
	// +kubebuilder:validation:Minimum=1
	FullResyncIntervalSeconds int32 `json:"fullResyncIntervalSeconds"`
}

// Validate checks the resync interval.
func (s DiscoverySnapshotSpec) Validate() error {
	if s.FullResyncIntervalSeconds < MinFullResyncSeconds {
		return fmt.Errorf("fullResyncIntervalSeconds must be >= %d", MinFullResyncSeconds)
	}
	return nil
}

// EffectiveResyncSeconds returns the configured interval, defaulting to 600
// when unset.
func (s DiscoverySnapshotSpec) EffectiveResyncSeconds() int32 {
	if s.FullResyncIntervalSeconds <= 0 {
		return DefaultFullResyncSeconds
	}
	return s.FullResyncIntervalSeconds
}

// DiscoveredResource is a cluster resource found by auto-discovery.
type DiscoveredResource struct {
	// Kind is the discovered resource kind.
	// +kubebuilder:validation:Enum=Node;Namespace;Deployment;StatefulSet;DaemonSet;Pod;Service;StorageClass;CNIComponent;CSIComponent
	Kind string `json:"kind"`
	// Namespace is absent for cluster-scoped kinds.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// Name is the resource name.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Status is a short status summary.
	Status string `json:"status"`
	// StatusMessage is an optional human-readable status message.
	// +optional
	StatusMessage string `json:"statusMessage,omitempty"`
	// Labels are the resource labels.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// DiscoveredComponent is a CNI or CSI component detected by signature.
type DiscoveredComponent struct {
	// Name is the component name (for example cilium, calico, rook-ceph).
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Type is CNI or CSI.
	// +kubebuilder:validation:Enum=CNI;CSI
	Type string `json:"type"`
	// Detected indicates the component was observed.
	Detected bool `json:"detected"`
	// Supported indicates a known supported signature.
	Supported bool `json:"supported"`
	// StatusMessage explains unsupported status without secrets.
	// +optional
	StatusMessage string `json:"statusMessage,omitempty"`
}

// DiscoverySnapshotStatus is a point-in-time discovery result.
type DiscoverySnapshotStatus struct {
	// SnapshotId uniquely identifies this snapshot.
	// +optional
	SnapshotId string `json:"snapshotId,omitempty"`
	// ObservedAt is when the snapshot was produced.
	// +optional
	ObservedAt metav1.Time `json:"observedAt,omitempty"`
	// FullResyncIntervalSeconds mirrors the effective resync interval.
	// +optional
	FullResyncIntervalSeconds int32 `json:"fullResyncIntervalSeconds,omitempty"`
	// Resources are all discovered resources.
	// +optional
	Resources []DiscoveredResource `json:"resources,omitempty"`
	// Components are known detected CNI/CSI components.
	// +optional
	Components []DiscoveredComponent `json:"components,omitempty"`
	// UnknownComponents are detected but unsupported CNI/CSI components.
	// +optional
	UnknownComponents []DiscoveredComponent `json:"unknownComponents,omitempty"`
	// Conditions follow the shared OperatorCondition shape.
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
	// ObservedGeneration is the metadata.generation last reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// Fresh reports whether the snapshot is within the discovery window at now.
func (s DiscoverySnapshotStatus) Fresh(now time.Time) bool {
	if s.ObservedAt.IsZero() {
		return false
	}
	age := now.Sub(s.ObservedAt.Time)
	return age >= -DiscoveryWindow && age <= DiscoveryWindow
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=ds
type DiscoverySnapshot struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DiscoverySnapshotSpec   `json:"spec,omitempty"`
	Status DiscoverySnapshotStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type DiscoverySnapshotList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DiscoverySnapshot `json:"items"`
}

func init() {
	SchemeBuilder.Register(&DiscoverySnapshot{}, &DiscoverySnapshotList{})
}
