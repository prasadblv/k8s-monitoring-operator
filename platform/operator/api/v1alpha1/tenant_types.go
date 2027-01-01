package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Tenant CRD schema (Contract 1). Cluster-scoped.

// TenantRole is an RBAC binding role.
// +kubebuilder:validation:Enum=viewer;operator;admin
type TenantRole string

const (
	TenantRoleViewer   TenantRole = "viewer"
	TenantRoleOperator TenantRole = "operator"
	TenantRoleAdmin    TenantRole = "admin"
)

// TenantSubjectKind is the Kubernetes subject kind.
// +kubebuilder:validation:Enum=User;Group;ServiceAccount
type TenantSubjectKind string

// TenantQuotas defines tenant resource quotas.
type TenantQuotas struct {
	// +optional
	CPU string `json:"cpu,omitempty"`
	// +optional
	Memory string `json:"memory,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	Pods *int32 `json:"pods,omitempty"`
	// +optional
	Storage string `json:"storage,omitempty"`
}

// TenantRateLimits defines tenant rate limits.
type TenantRateLimits struct {
	// +kubebuilder:validation:Minimum=0
	// +optional
	RequestsPerMinute *int32 `json:"requestsPerMinute,omitempty"`
	// +optional
	IngestBytesPerDay string `json:"ingestBytesPerDay,omitempty"`
	// CardinalityLimit bounds active metric series per tenant
	// (Contract 1 amendment CR-1).
	// +kubebuilder:validation:Minimum=0
	// +optional
	CardinalityLimit *int32 `json:"cardinalityLimit,omitempty"`
	// QueryConcurrencyLimit bounds concurrent tenant-scoped queries
	// (Contract 1 amendment CR-1).
	// +kubebuilder:validation:Minimum=0
	// +optional
	QueryConcurrencyLimit *int32 `json:"queryConcurrencyLimit,omitempty"`
}

// TenantRetentionPolicy defines per-signal telemetry retention
// (Contract 1 amendment CR-2). Each value is a minimum of one day; the
// 90-day minimum applies only to the audit trail, not telemetry.
type TenantRetentionPolicy struct {
	// MetricsDays is the metrics retention in days (minimum 1, default 90).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=90
	// +optional
	MetricsDays *int32 `json:"metricsDays,omitempty"`
	// LogsDays is the logs retention in days (minimum 1, default 30).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=30
	// +optional
	LogsDays *int32 `json:"logsDays,omitempty"`
	// TracesDays is the traces retention in days (minimum 1, default 30).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=30
	// +optional
	TracesDays *int32 `json:"tracesDays,omitempty"`
}

// TenantRBACSubject is one RBAC subject.
type TenantRBACSubject struct {
	Kind TenantSubjectKind `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// TenantRBACBinding binds one role to subjects.
type TenantRBACBinding struct {
	Role TenantRole `json:"role"`
	// +kubebuilder:validation:MinItems=1
	Subjects []TenantRBACSubject `json:"subjects"`
}

// TenantSpec is the Tenant CRD spec (Contract 1).
type TenantSpec struct {
	// Namespaces must be non-empty and unique.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:UniqueItems=true
	Namespaces []string `json:"namespaces"`
	// +optional
	Quotas *TenantQuotas `json:"quotas,omitempty"`
	// +optional
	RateLimits *TenantRateLimits `json:"rateLimits,omitempty"`
	// +optional
	RbacBindings []TenantRBACBinding `json:"rbacBindings,omitempty"`
	// MonitoringScope is tenant or cluster (default tenant).
	// +kubebuilder:validation:Enum=tenant;cluster
	// +kubebuilder:default=tenant
	// +optional
	MonitoringScope string `json:"monitoringScope,omitempty"`
	// Retention defines per-tenant telemetry retention (Contract 1 amendment CR-2).
	// +optional
	Retention *TenantRetentionPolicy `json:"retention,omitempty"`
	// DataClassification lists documented data classes for minimisation and
	// redaction (Contract 1 amendment CR-2).
	// +optional
	DataClassification []string `json:"dataClassification,omitempty"`
	// DeletionRequested requests explicit tenant data deletion
	// (Contract 1 amendment CR-2). Requires deletionDecisionRef.
	// +optional
	DeletionRequested bool `json:"deletionRequested,omitempty"`
	// DeletionDecisionRef references the immutable AuditDecisionRecord that
	// authorises explicit deletion (Contract 1 amendment CR-2).
	// +optional
	DeletionDecisionRef string `json:"deletionDecisionRef,omitempty"`
	// Suspended suspends tenant access and ingestion while retaining data
	// (proposed Contract 1 amendment CR-4).
	// +optional
	Suspended bool `json:"suspended,omitempty"`
}

// TenantStatus reports tenant phase and namespaces.
type TenantStatus struct {
	// +optional
	TenantId string `json:"tenantId,omitempty"`
	// +kubebuilder:validation:Enum=Active;Suspended;Deleting;Failed
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Namespaces []string `json:"namespaces,omitempty"`
	// QuotaEnforcementStatus reports resource quota enforcement state.
	// +kubebuilder:validation:Enum=Pending;Enforced;Exceeded
	// +optional
	QuotaEnforcementStatus string `json:"quotaEnforcementStatus,omitempty"`
	// RateLimitEnforcementStatus reports rate-limit enforcement state.
	// +kubebuilder:validation:Enum=Pending;Enforced;Throttled
	// +optional
	RateLimitEnforcementStatus string `json:"rateLimitEnforcementStatus,omitempty"`
	// DeletionStatus reports the explicit deletion workflow status.
	// +kubebuilder:validation:Enum=NotRequested;Requested;InProgress;Completed;Failed
	// +optional
	DeletionStatus string `json:"deletionStatus,omitempty"`
	// DeletionDecisionId records the audited decision reference used for
	// explicit deletion.
	// +optional
	DeletionDecisionId string `json:"deletionDecisionId,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// Tenant lifecycle phase constants (Contract 1).
const (
	TenantPhaseActive    = "Active"
	TenantPhaseSuspended = "Suspended"
	TenantPhaseDeleting  = "Deleting"
	TenantPhaseFailed    = "Failed"
)

// Tenant enforcement and deletion status constants (U2 status extensions).
const (
	EnforcementStatusPending   = "Pending"
	EnforcementStatusEnforced  = "Enforced"
	EnforcementStatusExceeded  = "Exceeded"
	EnforcementStatusThrottled = "Throttled"

	DeletionStatusNotRequested = "NotRequested"
	DeletionStatusRequested    = "Requested"
	DeletionStatusInProgress   = "InProgress"
	DeletionStatusCompleted    = "Completed"
	DeletionStatusFailed       = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=tn
type Tenant struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TenantSpec   `json:"spec"`
	Status TenantStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type TenantList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Tenant `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Tenant{}, &TenantList{})
}
