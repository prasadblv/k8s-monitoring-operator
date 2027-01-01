package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// BatchJob CRD schema (Contract 3 amendment C3-A4). Namespaced.

// BatchBackendRef selects a pluggable batch analytics backend (C3-A3).
type BatchBackendRef struct {
	// Backend names the backend profile; oss-default is the offline default.
	// +kubebuilder:validation:Enum=oss-default;mimir;prometheus;clickhouse;s3;minio
	// +kubebuilder:default=oss-default
	// +optional
	Backend string `json:"backend,omitempty"`
	// Endpoint is the in-cluster backend endpoint; empty uses operator
	// configuration defaults for the profile.
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// CredentialSecretRef references a same-namespace credential Secret.
	// +optional
	CredentialSecretRef *CredentialSecretRef `json:"credentialSecretRef,omitempty"`
}

// EffectiveBackend returns the selected backend default oss-default.
func (r *BatchBackendRef) EffectiveBackend() string {
	if r == nil || r.Backend == "" {
		return "oss-default"
	}
	return r.Backend
}

// BackpressurePolicy bounds concurrent batch execution and rate.
type BackpressurePolicy struct {
	// MaxConcurrentQueries bounds concurrent queries for this backend job.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=2
	// +optional
	MaxConcurrentQueries *int32 `json:"maxConcurrentQueries,omitempty"`
	// RateLimitPerMinute bounds query starts per minute.
	// +kubebuilder:validation:Minimum=1
	// +optional
	RateLimitPerMinute *int32 `json:"rateLimitPerMinute,omitempty"`
}

// EffectiveMaxConcurrent returns maxConcurrentQueries default 2.
func (p *BackpressurePolicy) EffectiveMaxConcurrent() int32 {
	if p == nil || p.MaxConcurrentQueries == nil || *p.MaxConcurrentQueries < 1 {
		return 2
	}
	return *p.MaxConcurrentQueries
}

// BatchJobSpec declares one batch analytics job.
type BatchJobSpec struct {
	Backend BatchBackendRef `json:"backend"`
	// Query is a bounded analytics query (PromQL/LogQL/TraceQL/SQL subset).
	// +kubebuilder:validation:MinLength=1
	Query string `json:"query"`
	// Schedule is an optional cron schedule for recurring runs.
	// +optional
	Schedule string `json:"schedule,omitempty"`
	// +optional
	BackpressurePolicy *BackpressurePolicy `json:"backpressurePolicy,omitempty"`
}

// BatchJobStatus reports SM-4 lifecycle state.
type BatchJobStatus struct {
	// +optional
	JobId string `json:"jobId,omitempty"`
	// +optional
	RunId string `json:"runId,omitempty"`
	// +kubebuilder:validation:Enum=Pending;Running;Succeeded;Failed;Retrying
	// +optional
	State string `json:"state,omitempty"`
	// +optional
	Attempts int32 `json:"attempts,omitempty"`
	// +optional
	OutputRef string `json:"outputRef,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// +optional
	CompletedAt *metav1.Time `json:"completedAt,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=bj
type BatchJob struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BatchJobSpec   `json:"spec"`
	Status BatchJobStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type BatchJobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BatchJob `json:"items"`
}

func init() {
	SchemeBuilder.Register(&BatchJob{}, &BatchJobList{})
}
