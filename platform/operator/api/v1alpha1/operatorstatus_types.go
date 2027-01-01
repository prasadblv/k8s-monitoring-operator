package v1alpha1

// OperatorStatus is the read-only Contract 7 projection served at
// GET /api/v1/operator/status. It never exposes secrets and never grants
// cross-cluster write access.
// +kubebuilder:object:generate=false
type OperatorStatus struct {
	OperatorVersion       string              `json:"operatorVersion,omitempty"`
	OperatorStatus        string              `json:"operatorStatus"`
	Leader                bool                `json:"leader"`
	ObservedGeneration    int64               `json:"observedGeneration"`
	ClusterId             string              `json:"clusterId,omitempty"`
	AggregationAPIVersion string              `json:"aggregationApiVersion,omitempty"`
	CrdObjects            CRDObjects          `json:"crdObjects"`
	Clusters              []ClusterStatus     `json:"clusters"`
	Workloads             []WorkloadStatus    `json:"workloads"`
	Conditions            []OperatorCondition `json:"conditions"`
}

// CRDObjects groups typed collections of the platform CRD objects.
// +kubebuilder:object:generate=false
type CRDObjects struct {
	Tenants                   []map[string]interface{} `json:"tenants"`
	MonitoringStacks          []map[string]interface{} `json:"monitoringStacks"`
	OtelCollectors            []map[string]interface{} `json:"otelCollectors"`
	SecurityPolicies          []map[string]interface{} `json:"securityPolicies"`
	VulnerabilityGatePolicies []map[string]interface{} `json:"vulnerabilityGatePolicies"`
}

// ClusterStatus is a read-only cluster identity summary.
// +kubebuilder:object:generate=false
type ClusterStatus struct {
	ClusterId             string `json:"clusterId"`
	Name                  string `json:"name"`
	Status                string `json:"status"`
	AggregationAPIVersion string `json:"aggregationApiVersion,omitempty"`
}

// WorkloadStatus is a read-only workload summary for Contract 7.
// +kubebuilder:object:generate=false
type WorkloadStatus struct {
	ClusterId string `json:"clusterId"`
	TenantId  string `json:"tenantId"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Pod       string `json:"pod"`
	Replicas  string `json:"replicas"`
	Ready     string `json:"ready"`
	CPU       string `json:"cpu"`
	Mem       string `json:"mem"`
	Risk      string `json:"risk"`
}
