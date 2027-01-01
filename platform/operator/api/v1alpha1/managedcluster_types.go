package v1alpha1

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ManagedClusterStatusType is the lifecycle health of the single cluster
// managed by one operator installation.
// +kubebuilder:validation:Enum=Pending;Ready;Degraded;Upgrading;Failed
type ManagedClusterStatusType string

const (
	ManagedClusterStatusPending   ManagedClusterStatusType = "Pending"
	ManagedClusterStatusReady     ManagedClusterStatusType = "Ready"
	ManagedClusterStatusDegraded  ManagedClusterStatusType = "Degraded"
	ManagedClusterStatusUpgrading ManagedClusterStatusType = "Upgrading"
	ManagedClusterStatusFailed    ManagedClusterStatusType = "Failed"
)

// MinSupportedKubernetesMinor is the minimum supported Kubernetes minor
// version (AC1.1.2).
const MinSupportedKubernetesMinor = 27

var (
	semverPattern    = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?$`)
	kubeVerPattern   = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?$`)
	clusterIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// ManagedClusterSpec carries cluster identity and installed versions.
// +kubebuilder:validation:XValidation:rule="self.clusterId == oldSelf.clusterId",message="clusterId is immutable"
type ManagedClusterSpec struct {
	// ClusterId is the stable identifier generated or supplied at install.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._-]*$`
	ClusterId string `json:"clusterId"`

	// KubernetesVersion is the cluster's semantic Kubernetes version (minimum 1.27).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`
	KubernetesVersion string `json:"kubernetesVersion"`

	// OperatorVersion is the semantic version of the installed operator.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`
	OperatorVersion string `json:"operatorVersion"`

	// AggregationApiVersion is the versioned read-only AggregationAPI version
	// exposed for fleet visibility (US1.6).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	AggregationApiVersion string `json:"aggregationApiVersion"`

	// Labels are labels mirrored into status for status consumers.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// ManagedClusterStatus is the read-only health projection for the cluster.
type ManagedClusterStatus struct {
	// ClusterId mirrors spec.clusterId for read-only consumers.
	// +optional
	ClusterId string `json:"clusterId,omitempty"`

	// Name mirrors metadata.name for read-only consumers.
	// +optional
	Name string `json:"name,omitempty"`

	// KubernetesVersion mirrors spec.kubernetesVersion.
	// +optional
	KubernetesVersion string `json:"kubernetesVersion,omitempty"`

	// OperatorVersion mirrors spec.operatorVersion.
	// +optional
	OperatorVersion string `json:"operatorVersion,omitempty"`

	// AggregationApiVersion mirrors spec.aggregationApiVersion.
	// +optional
	AggregationApiVersion string `json:"aggregationApiVersion,omitempty"`

	// Status is Pending, Ready, Degraded, Upgrading or Failed.
	// +kubebuilder:default=Pending
	// +optional
	Status ManagedClusterStatusType `json:"status,omitempty"`

	// Conditions follows Kubernetes conventions with PascalCase types.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the metadata.generation last reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Labels mirrors spec.labels.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// LastSeenAt is the last successful reconciliation timestamp.
	// +optional
	LastSeenAt metav1.Time `json:"lastSeenAt,omitempty"`
}

// Validate checks ClusterId, KubernetesVersion (>=1.27) and semantic versions.
func (s ManagedClusterSpec) Validate() error {
	if s.ClusterId == "" {
		return fmt.Errorf("clusterId is required")
	}
	if !clusterIDPattern.MatchString(s.ClusterId) {
		return fmt.Errorf("clusterId %q is invalid: must match %s", s.ClusterId, clusterIDPattern.String())
	}
	if err := ValidateKubernetesVersion(s.KubernetesVersion); err != nil {
		return err
	}
	if !semverPattern.MatchString(s.OperatorVersion) {
		return fmt.Errorf("operatorVersion %q is not a semantic version", s.OperatorVersion)
	}
	if strings.TrimSpace(s.AggregationApiVersion) == "" {
		return fmt.Errorf("aggregationApiVersion is required")
	}
	return nil
}

// ValidateKubernetesVersion checks semantic version form and the minimum
// supported minor version (1.27).
func ValidateKubernetesVersion(v string) error {
	if v == "" {
		return fmt.Errorf("kubernetesVersion is required")
	}
	m := kubeVerPattern.FindStringSubmatch(v)
	if m == nil {
		return fmt.Errorf("kubernetesVersion %q is not a semantic version", v)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 1 || (major == 1 && minor < MinSupportedKubernetesMinor) {
		return fmt.Errorf("kubernetesVersion %q is unsupported: minimum supported version is 1.%d.0", v, MinSupportedKubernetesMinor)
	}
	return nil
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=mc
type ManagedCluster struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ManagedClusterSpec   `json:"spec"`
	Status ManagedClusterStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type ManagedClusterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ManagedCluster `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ManagedCluster{}, &ManagedClusterList{})
}
