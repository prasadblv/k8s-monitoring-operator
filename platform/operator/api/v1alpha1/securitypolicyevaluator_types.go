package v1alpha1

import (
	"fmt"
	"net/url"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EvaluatorType selects a compiled-in or external SPI evaluator.
// +kubebuilder:validation:Enum=BuiltIn;External
type EvaluatorType string

const (
	EvaluatorTypeBuiltIn  EvaluatorType = "BuiltIn"
	EvaluatorTypeExternal EvaluatorType = "External"
)

// EvaluatorPhase is the health phase of a SecurityPolicyEvaluator.
// +kubebuilder:validation:Enum=Ready;NotReady;Failed
type EvaluatorPhase string

const (
	EvaluatorPhaseReady    EvaluatorPhase = "Ready"
	EvaluatorPhaseNotReady EvaluatorPhase = "NotReady"
	EvaluatorPhaseFailed   EvaluatorPhase = "Failed"
)

// BuiltinEvaluatorNames are the compiled-in evaluator names. CRDs may not
// override these names (override protection).
var BuiltinEvaluatorNames = []string{
	"pod-security",
	"workload-admission",
	"registry-allowlist",
	"image-provenance",
}

// IsBuiltinEvaluatorName reports whether name is a compiled-in evaluator name.
func IsBuiltinEvaluatorName(name string) bool {
	for _, n := range BuiltinEvaluatorNames {
		if n == name {
			return true
		}
	}
	return false
}

// EvaluatorTLSConfig configures mTLS for an external evaluator endpoint.
type EvaluatorTLSConfig struct {
	// CABundleRef references the trusted CA bundle Secret/ConfigMap name.
	// +optional
	CABundleRef string `json:"caBundleRef,omitempty"`
	// ClientCertSecretRef references the client certificate Secret name.
	// +optional
	ClientCertSecretRef string `json:"clientCertSecretRef,omitempty"`
	// InsecureSkipVerify disables server verification (testing only; rejected
	// in production validation).
	// +optional
	InsecureSkipVerify bool `json:"insecureSkipVerify,omitempty"`
}

// SecurityPolicyEvaluatorSpec registers an SPI evaluator.
// +kubebuilder:validation:XValidation:rule="self.type != 'External' || (has(self.endpoint) && size(self.endpoint) > 0)",message="endpoint is required for External evaluators"
type SecurityPolicyEvaluatorSpec struct {
	Type EvaluatorType `json:"type"`
	// Kind optionally overrides the policy kind handled (default Custom).
	// +optional
	Kind PolicyKind `json:"kind,omitempty"`
	// Endpoint is the HTTPS endpoint for External evaluators.
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// Config is evaluator-specific configuration.
	// +optional
	Config map[string]string `json:"config,omitempty"`
	// TimeoutSeconds bounds per-call evaluation (default 5, max 30).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`
	// +optional
	TLS *EvaluatorTLSConfig `json:"tls,omitempty"`
}

// Validate checks evaluator configuration.
func (s SecurityPolicyEvaluatorSpec) Validate(name string) error {
	switch s.Type {
	case EvaluatorTypeBuiltIn:
		if !IsBuiltinEvaluatorName(name) {
			return fmt.Errorf("built-in evaluator %q is not compiled into this binary", name)
		}
	case EvaluatorTypeExternal:
		if IsBuiltinEvaluatorName(name) {
			return fmt.Errorf("external evaluator %q must not override a built-in evaluator", name)
		}
		u, err := url.Parse(s.Endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("external evaluator endpoint %q must be an https URL", s.Endpoint)
		}
		if s.TLS != nil && s.TLS.InsecureSkipVerify {
			return fmt.Errorf("tls.insecureSkipVerify is not permitted")
		}
	default:
		return fmt.Errorf("evaluator type %q is invalid", s.Type)
	}
	if s.TimeoutSeconds < 0 || s.TimeoutSeconds > MaxEvaluationTimeoutSeconds {
		return fmt.Errorf("timeoutSeconds %d out of range [1,%d]", s.TimeoutSeconds, MaxEvaluationTimeoutSeconds)
	}
	if s.Kind != "" && s.Kind != PolicyKindCustom {
		switch s.Kind {
		case PolicyKindPodSecurity, PolicyKindWorkloadAdmission, PolicyKindRegistryAllowlist, PolicyKindImageProvenance:
		default:
			return fmt.Errorf("kind %q is invalid", s.Kind)
		}
	}
	return nil
}

// SecurityPolicyEvaluatorStatus reports evaluator health.
type SecurityPolicyEvaluatorStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Phase EvaluatorPhase `json:"phase,omitempty"`
	// +optional
	HealthCheck *metav1.Time `json:"healthCheck,omitempty"`
	// +optional
	LastError string `json:"lastError,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=spe
type SecurityPolicyEvaluator struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SecurityPolicyEvaluatorSpec   `json:"spec"`
	Status SecurityPolicyEvaluatorStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type SecurityPolicyEvaluatorList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SecurityPolicyEvaluator `json:"items"`
}

// ValidateForObject checks the evaluator including its metadata name.
func (e SecurityPolicyEvaluator) Validate() error {
	if strings.TrimSpace(e.Name) == "" {
		return fmt.Errorf("name is required")
	}
	return e.Spec.Validate(e.Name)
}

func init() {
	SchemeBuilder.Register(&SecurityPolicyEvaluator{}, &SecurityPolicyEvaluatorList{})
}
