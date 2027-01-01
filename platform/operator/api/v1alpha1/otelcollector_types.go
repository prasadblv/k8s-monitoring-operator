package v1alpha1

import (
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// OTelCollector CRD schema (Contract 3, including amendments C3-A2 and
// C3-A3). Namespaced.

// OTelCollectorMode is daemonset, deployment or sidecar.
// +kubebuilder:validation:Enum=daemonset;deployment;sidecar
type OTelCollectorMode string

const (
	OTelCollectorModeDaemonSet  OTelCollectorMode = "daemonset"
	OTelCollectorModeDeployment OTelCollectorMode = "deployment"
	OTelCollectorModeSidecar    OTelCollectorMode = "sidecar"
)

// ResourceLimits sets collector resource limits.
type ResourceLimits struct {
	// +optional
	CPU string `json:"cpu,omitempty"`
	// +optional
	Memory string `json:"memory,omitempty"`
}

// OverflowAction selects the action when per-tenant cardinality limits are
// exceeded (Contract 3 amendment C3-A2).
// +kubebuilder:validation:Enum=sample;drop;aggregate
type OverflowAction string

const (
	OverflowActionSample    OverflowAction = "sample"
	OverflowActionDrop      OverflowAction = "drop"
	OverflowActionAggregate OverflowAction = "aggregate"
)

// CardinalityLimits bounds series and label cardinality per tenant.
type CardinalityLimits struct {
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxSeriesPerTenant *int32 `json:"maxSeriesPerTenant,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxLabelCardinality *int32 `json:"maxLabelCardinality,omitempty"`
	// OverflowAction selects sample, drop or aggregate when a per-tenant
	// limit is exceeded (C3-A2).
	// +kubebuilder:validation:Enum=sample;drop;aggregate
	// +kubebuilder:default=drop
	// +optional
	OverflowAction OverflowAction `json:"overflowAction,omitempty"`
	// TenantIsolation enforces per-tenant quota buckets so one tenant cannot
	// starve another (C3-A2).
	// +kubebuilder:default=true
	// +optional
	TenantIsolation *bool `json:"tenantIsolation,omitempty"`
}

// TraceSampling configures sampling strategy.
type TraceSampling struct {
	// +kubebuilder:validation:Enum=head;tail;always_on;always_off
	// +optional
	Strategy string `json:"strategy,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	Percentage *float64 `json:"percentage,omitempty"`
	// CorrelationKeys lists resource attributes preserved so traces correlate
	// with metrics and logs (C3-A2).
	// +optional
	CorrelationKeys []string `json:"correlationKeys,omitempty"`
}

// CredentialSecretRef references a credential key in a same-namespace
// Kubernetes Secret (Contract 3 amendment C3-A2). Credential values are never
// stored in spec or status.
// +kubebuilder:object:generate=true
type CredentialSecretRef struct {
	// Name is the Secret metadata.name in the same namespace.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// Key is the optional data key within the Secret.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Key string `json:"key,omitempty"`
}

// Streaming configures streaming export.
type Streaming struct {
	// +kubebuilder:validation:Enum=kafka;kinesis;none
	// +kubebuilder:default=none
	// +optional
	Backend string `json:"backend,omitempty"`
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// AdapterId selects a named StreamingAdapter implementation (C3-A2).
	// +optional
	AdapterId string `json:"adapterId,omitempty"`
	// CredentialSecretRef references TLS/credential material for the adapter
	// (C3-A2). No value is ever stored in spec/status.
	// +optional
	CredentialSecretRef *CredentialSecretRef `json:"credentialSecretRef,omitempty"`
}

// Batch configures batch export and the pluggable batch backend profile.
type Batch struct {
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +optional
	TimeoutMs *int32 `json:"timeoutMs,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +optional
	BatchSize *int32 `json:"batchSize,omitempty"`
	// BackendProfile selects the pluggable batch analytics backend
	// (Contract 3 amendment C3-A3). Defaults to the offline OSS profile.
	// +optional
	BackendProfile *BatchBackendRef `json:"backendProfile,omitempty"`
}

// Tenancy configures tenant attribution.
type Tenancy struct {
	// +kubebuilder:default=true
	// +optional
	EnrichTenantId *bool `json:"enrichTenantId,omitempty"`
}

// RelabelingRule is one ordered OTel relabel rule (C3-A2).
type RelabelingRule struct {
	// +kubebuilder:validation:Enum=keep;drop;replace;hashmod;labeldrop;labelkeep
	Action string `json:"action"`
	// +optional
	SourceLabels []string `json:"sourceLabels,omitempty"`
	// +optional
	Regex string `json:"regex,omitempty"`
	// +optional
	TargetLabel string `json:"targetLabel,omitempty"`
	// +optional
	Replacement string `json:"replacement,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +optional
	Modulus *uint64 `json:"modulus,omitempty"`
}

// DownsamplingRule downsamples older metrics to a coarser resolution (C3-A2).
type DownsamplingRule struct {
	// Match is an optional metric name regex; empty matches all metrics.
	// +optional
	Match string `json:"match,omitempty"`
	// MinAgeSeconds is the minimum series age before downsampling applies.
	// +kubebuilder:validation:Minimum=1
	MinAgeSeconds int32 `json:"minAgeSeconds"`
	// ResolutionSeconds is the target downsampled resolution.
	// +kubebuilder:validation:Minimum=1
	ResolutionSeconds int32 `json:"resolutionSeconds"`
	// Aggregation selects avg, sum, min, max or last.
	// +kubebuilder:validation:Enum=avg;sum;min;max;last
	Aggregation string `json:"aggregation"`
}

// RetentionTier declares a retention window for pipeline export routing
// (C3-A2). Storage aging for managed backends is owned by U3 (C2-A3 open).
type RetentionTier struct {
	// Name identifies the tier.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Days is the tier retention in days.
	// +kubebuilder:validation:Minimum=1
	Days int32 `json:"days"`
	// ResolutionSeconds is the optional tier resolution metadata.
	// +kubebuilder:validation:Minimum=1
	// +optional
	ResolutionSeconds *int32 `json:"resolutionSeconds,omitempty"`
	// ExportTarget optionally names the exporter/backend for the tier.
	// +optional
	ExportTarget string `json:"exportTarget,omitempty"`
}

// OTelCollectorSpec is the OTelCollector CRD spec (Contract 3 + C3-A2/A3).
type OTelCollectorSpec struct {
	Mode OTelCollectorMode `json:"mode"`
	// +kubebuilder:validation:MinItems=1
	Receivers []string `json:"receivers"`
	// +kubebuilder:validation:MinItems=1
	Exporters []string `json:"exporters"`
	// +optional
	Processors []string `json:"processors,omitempty"`
	// +optional
	NodePlacement map[string]string `json:"nodePlacement,omitempty"`
	// +optional
	ResourceLimits *ResourceLimits `json:"resourceLimits,omitempty"`
	// +optional
	CardinalityLimits *CardinalityLimits `json:"cardinalityLimits,omitempty"`
	// +optional
	TraceSampling *TraceSampling `json:"traceSampling,omitempty"`
	// +optional
	Streaming *Streaming `json:"streaming,omitempty"`
	// +optional
	Batch *Batch `json:"batch,omitempty"`
	// +optional
	Tenancy *Tenancy `json:"tenancy,omitempty"`
	// RelabelingRules are applied in order before storage (C3-A2).
	// +optional
	RelabelingRules []RelabelingRule `json:"relabelingRules,omitempty"`
	// Downsampling rules apply per age/resolution/aggregation (C3-A2).
	// +optional
	Downsampling []DownsamplingRule `json:"downsampling,omitempty"`
	// RetentionTiers route exported data per retention tier (C3-A2).
	// +optional
	RetentionTiers []RetentionTier `json:"retentionTiers,omitempty"`
	// WorkloadSelector selects workloads for mode=sidecar injection
	// (C3-A2). Null selects none.
	// +optional
	WorkloadSelector *metav1.LabelSelector `json:"workloadSelector,omitempty"`
}

// OTelCollectorStatus reports collector phase and endpoints.
type OTelCollectorStatus struct {
	// +kubebuilder:validation:Enum=Pending;Ready;Degraded;Failed
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	CollectorEndpoints []string `json:"collectorEndpoints,omitempty"`
	// +optional
	ReadyCollectors int32 `json:"readyCollectors,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=otel
type OTelCollector struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OTelCollectorSpec   `json:"spec"`
	Status OTelCollectorStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type OTelCollectorList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OTelCollector `json:"items"`
}

// EffectiveEnrichTenantID returns spec.tenancy.enrichTenantId default true.
func (s OTelCollectorSpec) EffectiveEnrichTenantID() bool {
	if s.Tenancy == nil || s.Tenancy.EnrichTenantId == nil {
		return true
	}
	return *s.Tenancy.EnrichTenantId
}

// EffectiveStreamingBackend returns spec.streaming.backend default none.
func (s OTelCollectorSpec) EffectiveStreamingBackend() string {
	if s.Streaming == nil || strings.TrimSpace(s.Streaming.Backend) == "" {
		return "none"
	}
	return s.Streaming.Backend
}

// EffectiveOverflowAction returns cardinalityLimits.overflowAction default drop.
func (s OTelCollectorSpec) EffectiveOverflowAction() OverflowAction {
	if s.CardinalityLimits == nil || s.CardinalityLimits.OverflowAction == "" {
		return OverflowActionDrop
	}
	return s.CardinalityLimits.OverflowAction
}

// EffectiveBatchEnabled returns spec.batch.enabled default true.
func (s OTelCollectorSpec) EffectiveBatchEnabled() bool {
	if s.Batch == nil || s.Batch.Enabled == nil {
		return true
	}
	return *s.Batch.Enabled
}

// ValidateCredentialSecretRef validates a C3-A2 credential reference without
// exposing values.
func ValidateCredentialSecretRef(field string, ref *CredentialSecretRef) error {
	if ref == nil {
		return nil
	}
	name := strings.TrimSpace(ref.Name)
	if name == "" {
		return fmt.Errorf("%s.name is required", field)
	}
	if len(name) > 253 {
		return fmt.Errorf("%s.name exceeds 253 characters", field)
	}
	for i, r := range name {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
		if !ok || (r == '-' && (i == 0 || i == len(name)-1)) {
			return fmt.Errorf("%s.name must be a DNS-1123 label", field)
		}
	}
	if len(ref.Key) > 253 {
		return fmt.Errorf("%s.key exceeds 253 characters", field)
	}
	return nil
}

func init() {
	SchemeBuilder.Register(&OTelCollector{}, &OTelCollectorList{})
}
