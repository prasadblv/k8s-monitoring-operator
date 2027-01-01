package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// Contract 10 (and additive amendment C10-A1) read-only status response
// types for GET /api/v1/otel/status. These are wire types, not CRDs.

// AdapterStatus reports one streaming/CNI/CSI adapter state (C10-A1).
type AdapterStatus struct {
	// Name is the bounded adapter name (for example cilium, calico,
	// rook-ceph, kafka, kinesis, offline).
	Name string `json:"name"`
	// Type is streaming, cni or csi.
	Type string `json:"type,omitempty"`
	// Status is Healthy, Degraded, Failed, Unsupported or Unknown.
	// +kubebuilder:validation:Enum=Healthy;Degraded;Failed;Unsupported;Unknown
	Status string `json:"status"`
	// Message is a secret-free diagnostic.
	Message string `json:"message,omitempty"`
	// LastHeartbeat is the last observation time.
	LastHeartbeat *metav1.Time `json:"lastHeartbeat,omitempty"`
}

// CollectorStatusEntry reports one OTelCollector in the Contract 10 response.
type CollectorStatusEntry struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Ready     bool   `json:"ready"`
}

// IngestionMetrics reports aggregate ingestion metrics.
type IngestionMetrics struct {
	EventsPerSecond float64 `json:"eventsPerSecond"`
	BytesPerSecond  float64 `json:"bytesPerSecond"`
	DroppedSpans    int64   `json:"droppedSpans"`
}

// OTelPipelineStatusResponse is the Contract 10 response shape including the
// additive C10-A1 adapters array.
type OTelPipelineStatusResponse struct {
	PipelineStatus   string                 `json:"pipelineStatus"`
	Collectors       []CollectorStatusEntry `json:"collectors"`
	IngestionMetrics IngestionMetrics       `json:"ingestionMetrics"`
	Adapters         []AdapterStatus        `json:"adapters,omitempty"`
	Conditions       []OperatorCondition    `json:"conditions"`
}

// OTelStatusErrorResponse is the Contract 10 secret-free error shape.
// +kubebuilder:object:generate=false
type OTelStatusErrorResponse struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	RequestId string            `json:"requestId"`
	Details   map[string]string `json:"details,omitempty"`
}
