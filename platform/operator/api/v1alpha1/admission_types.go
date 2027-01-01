package v1alpha1

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Admission webhook registration constants (Contract 4, BR4.3).
const (
	AdmissionPath               = "/api/v1/admission/validate"
	SecurityPolicyAdmissionPath = "/api/v1/admission/security-policy"
	OperatorStatusPath          = "/api/v1/operator/status"
	AdmissionFailurePolicyFail  = "Fail"
	DefaultWebhookTimeout       = 10
	MaxWebhookTimeout           = 30
	MinWebhookTimeout           = 1
	MinWebhookReplicas          = 2
	// FailClosed is always true: an incomplete evaluation never admits a
	// workload (project.md Forbidden).
	FailClosed = true
)

// FailurePolicy is always Fail: security-gate webhooks never fail open.
// +kubebuilder:validation:Enum=Fail
type FailurePolicy string

// AdmissionWebhookRegistrationSpec registers the operator admission webhook.
type AdmissionWebhookRegistrationSpec struct {
	// Name is the webhook name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Path is the webhook serve path.
	// +kubebuilder:default=/api/v1/admission/validate
	Path string `json:"path"`
	// FailurePolicy is always Fail.
	// +kubebuilder:default=Fail
	FailurePolicy FailurePolicy `json:"failurePolicy"`
	// TimeoutSeconds bounds the webhook call (default 10, max 30).
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	TimeoutSeconds int32 `json:"timeoutSeconds"`
	// Replicas is at least 2 with leader election for availability during
	// rollout.
	// +kubebuilder:default=2
	// +kubebuilder:validation:Minimum=2
	Replicas int32 `json:"replicas"`
	// CaBundleRef references the CA bundle used to verify the webhook server.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	CaBundleRef string `json:"caBundleRef"`
}

// AdmissionWebhookRegistrationStatus reports webhook health.
type AdmissionWebhookRegistrationStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// Validate enforces the security-critical webhook invariants.
func (s AdmissionWebhookRegistrationSpec) Validate() error {
	if s.Name == "" {
		return fmt.Errorf("name is required")
	}
	if s.Path != AdmissionPath && s.Path != SecurityPolicyAdmissionPath {
		return fmt.Errorf("path %q is invalid: must be %s or %s", s.Path, AdmissionPath, SecurityPolicyAdmissionPath)
	}
	if s.FailurePolicy != AdmissionFailurePolicyFail {
		return fmt.Errorf("failurePolicy %q is invalid: must be Fail (webhooks never fail open)", s.FailurePolicy)
	}
	if s.TimeoutSeconds < MinWebhookTimeout || s.TimeoutSeconds > MaxWebhookTimeout {
		return fmt.Errorf("timeoutSeconds %d out of range [%d,%d]", s.TimeoutSeconds, MinWebhookTimeout, MaxWebhookTimeout)
	}
	if s.Replicas < MinWebhookReplicas {
		return fmt.Errorf("replicas %d: at least %d replicas are required", s.Replicas, MinWebhookReplicas)
	}
	if s.CaBundleRef == "" {
		return fmt.Errorf("caBundleRef is required")
	}
	return nil
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=awr
type AdmissionWebhookRegistration struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AdmissionWebhookRegistrationSpec   `json:"spec"`
	Status AdmissionWebhookRegistrationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type AdmissionWebhookRegistrationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AdmissionWebhookRegistration `json:"items"`
}

// AdmissionOperation is a Kubernetes admission operation.
// +kubebuilder:validation:Enum=CREATE;UPDATE;DELETE;CONNECT
type AdmissionOperation string

const (
	AdmissionOperationCreate  AdmissionOperation = "CREATE"
	AdmissionOperationUpdate  AdmissionOperation = "UPDATE"
	AdmissionOperationDelete  AdmissionOperation = "DELETE"
	AdmissionOperationConnect AdmissionOperation = "CONNECT"
)

// AdmissionPatchType is the response patch type.
// +kubebuilder:validation:Enum=JSONPatch;MergePatch
type AdmissionPatchType string

const (
	PatchTypeJSONPatch  AdmissionPatchType = "JSONPatch"
	PatchTypeMergePatch AdmissionPatchType = "MergePatch"
)

// AdmissionReview is the Contract 4 domain shape for an admission
// request/response. Wire transport uses admission.k8s.io/v1 AdmissionReview;
// this type is the normalised representation used inside U1.
// +kubebuilder:object:generate=false
type AdmissionReview struct {
	APIVersion     string                 `json:"apiVersion"`
	Kind           string                 `json:"kind"`
	RequestUid     string                 `json:"requestUid"`
	Operation      AdmissionOperation     `json:"operation"`
	Name           string                 `json:"name,omitempty"`
	Namespace      string                 `json:"namespace,omitempty"`
	Object         map[string]interface{} `json:"object,omitempty"`
	OldObject      map[string]interface{} `json:"oldObject,omitempty"`
	DryRun         bool                   `json:"dryRun,omitempty"`
	UserInfo       map[string]interface{} `json:"userInfo,omitempty"`
	Allowed        bool                   `json:"allowed,omitempty"`
	ResponseStatus map[string]string      `json:"responseStatus,omitempty"`
	Patch          string                 `json:"patch,omitempty"`
	PatchType      AdmissionPatchType     `json:"patchType,omitempty"`
}

// Validate checks required AdmissionReview request fields.
func (r AdmissionReview) Validate() error {
	if r.APIVersion != "admission.k8s.io/v1" {
		return fmt.Errorf("apiVersion %q is invalid: must be admission.k8s.io/v1", r.APIVersion)
	}
	if r.Kind != "AdmissionReview" {
		return fmt.Errorf("kind %q is invalid: must be AdmissionReview", r.Kind)
	}
	if r.RequestUid == "" {
		return fmt.Errorf("requestUid is required")
	}
	switch r.Operation {
	case AdmissionOperationCreate, AdmissionOperationUpdate, AdmissionOperationDelete, AdmissionOperationConnect:
	default:
		return fmt.Errorf("operation %q is invalid", r.Operation)
	}
	return nil
}

func init() {
	SchemeBuilder.Register(&AdmissionWebhookRegistration{}, &AdmissionWebhookRegistrationList{})
}
