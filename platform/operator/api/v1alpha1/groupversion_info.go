// Package v1alpha1 contains API schema definitions for the monitoring.platform.io v1alpha1 API group.
// +kubebuilder:object:generate=true
// +groupName=monitoring.platform.io
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	// GroupVersion is the group and version for every CRD owned by U1 OperatorCore.
	GroupVersion = schema.GroupVersion{Group: "monitoring.platform.io", Version: "v1alpha1"}

	// SchemeBuilder registers the U1 API types with a runtime scheme.
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}

	// AddToScheme adds every U1 OperatorCore API type to a scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// API group constants shared by the operator.
const (
	GroupName                 = "monitoring.platform.io"
	AggregationAPIVersion     = "monitoring.platform.io/v1alpha1"
	OperatorConfigDefaultName = "operator-config"
	ManagedClusterDefaultName = "cluster"
)
