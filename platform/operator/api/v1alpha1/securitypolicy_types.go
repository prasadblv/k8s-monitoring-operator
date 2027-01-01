package v1alpha1

import (
	"fmt"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// PolicyKind selects the policy evaluation variant.
// +kubebuilder:validation:Enum=PodSecurity;WorkloadAdmission;RegistryAllowlist;ImageProvenance;Custom
type PolicyKind string

const (
	PolicyKindPodSecurity       PolicyKind = "PodSecurity"
	PolicyKindWorkloadAdmission PolicyKind = "WorkloadAdmission"
	PolicyKindRegistryAllowlist PolicyKind = "RegistryAllowlist"
	PolicyKindImageProvenance   PolicyKind = "ImageProvenance"
	PolicyKindCustom            PolicyKind = "Custom"
)

// PolicyScope selects tenant or cluster scope.
// +kubebuilder:validation:Enum=Tenant;Cluster
type PolicyScope string

const (
	PolicyScopeTenant  PolicyScope = "Tenant"
	PolicyScopeCluster PolicyScope = "Cluster"
)

// DecisionMode controls how a violation affects admission.
// +kubebuilder:validation:Enum=Enforce;Audit;Warn
// +kubebuilder:default=Enforce
type DecisionMode string

const (
	DecisionModeEnforce DecisionMode = "Enforce"
	DecisionModeAudit   DecisionMode = "Audit"
	DecisionModeWarn    DecisionMode = "Warn"
)

// PolicyPhase is the lifecycle phase of a SecurityPolicy.
// +kubebuilder:validation:Enum=Pending;Active;Suspended;Failed;Deleting
type PolicyPhase string

const (
	PolicyPhasePending   PolicyPhase = "Pending"
	PolicyPhaseActive    PolicyPhase = "Active"
	PolicyPhaseSuspended PolicyPhase = "Suspended"
	PolicyPhaseFailed    PolicyPhase = "Failed"
	PolicyPhaseDeleting  PolicyPhase = "Deleting"
)

// Decision is the outcome of a policy evaluation (Contract 5).
// +kubebuilder:validation:Enum=ALLOW;DENY;WAIVED
type Decision string

const (
	DecisionAllow  Decision = "ALLOW"
	DecisionDeny   Decision = "DENY"
	DecisionWaived Decision = "WAIVED"
)

// Severity is the finding severity of a policy decision.
// +kubebuilder:validation:Enum=CRITICAL;HIGH;MEDIUM;LOW;INFO
type Severity string

const (
	SeverityCritical Severity = "CRITICAL"
	SeverityHigh     Severity = "HIGH"
	SeverityMedium   Severity = "MEDIUM"
	SeverityLow      Severity = "LOW"
	SeverityInfo     Severity = "INFO"
)

// DefaultPolicyPriority is the default evaluation priority.
const DefaultPolicyPriority int32 = 100

// MaxEvaluationTimeoutSeconds is the maximum per-policy evaluation timeout.
const MaxEvaluationTimeoutSeconds int32 = 30

// PodSecuritySpec configures Pod Security Standards evaluation.
type PodSecuritySpec struct {
	// Level is restricted, baseline or privileged.
	// +kubebuilder:validation:Enum=restricted;baseline;privileged
	Level string `json:"level"`
	// Exemptions lists namespaces, runtime classes or namespace labels exempt
	// from evaluation.
	// +optional
	Exemptions []string `json:"exemptions,omitempty"`
	// Version optionally pins the PSS version.
	// +optional
	Version string `json:"version,omitempty"`
}

// AdmissionRule is one workload admission constraint.
type AdmissionRule struct {
	// FieldPath is a JSONPath-like path into the workload object.
	FieldPath string `json:"fieldPath"`
	// Operator is one of Equals, NotEquals, In, NotIn, Exists, NotExists, Regex.
	// +kubebuilder:validation:Enum=Equals;NotEquals;In;NotIn;Exists;NotExists;Regex
	Operator string `json:"operator"`
	// Values are the expected values for the operator.
	// +optional
	Values []string `json:"values,omitempty"`
	// Message is the denial reason.
	Message string `json:"message"`
}

// WorkloadAdmissionSpec is a list of workload constraints.
type WorkloadAdmissionSpec struct {
	// +kubebuilder:validation:MinItems=1
	Rules []AdmissionRule `json:"rules"`
}

// RegistryAllowlistSpec constrains container image registries.
type RegistryAllowlistSpec struct {
	// Allowlist contains allowed registry hostnames (wildcard *.domain supported).
	// +optional
	Allowlist []string `json:"allowlist,omitempty"`
	// Denylist takes precedence over Allowlist.
	// +optional
	Denylist []string `json:"denylist,omitempty"`
	// AllowEmpty permits images without an explicit registry prefix.
	// +optional
	AllowEmpty bool `json:"allowEmpty,omitempty"`
}

// ImageProvenanceSpec configures signature and provenance verification.
type ImageProvenanceSpec struct {
	RequireSignatures bool `json:"requireSignatures"`
	// TrustedRootRefs references ConfigMaps holding trusted roots (root.pem/root.pub).
	// +optional
	TrustedRootRefs []string `json:"trustedRootRefs,omitempty"`
	// +optional
	TransparencyLog bool `json:"transparencyLog,omitempty"`
	// +optional
	AllowUnsigned bool `json:"allowUnsigned,omitempty"`
}

// CustomSpec configures an SPI-backed evaluator.
type CustomSpec struct {
	EvaluatorRef string `json:"evaluatorRef"`
	// +optional
	Config map[string]string `json:"config,omitempty"`
	// TimeoutSeconds bounds evaluation (default 5, max 30).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`
}

// PolicySpec is the polymorphic kind-specific policy configuration. Exactly
// one variant matching the policy kind must be set.
type PolicySpec struct {
	// +optional
	PodSecurity *PodSecuritySpec `json:"podSecurity,omitempty"`
	// +optional
	WorkloadAdmission *WorkloadAdmissionSpec `json:"workloadAdmission,omitempty"`
	// +optional
	RegistryAllowlist *RegistryAllowlistSpec `json:"registryAllowlist,omitempty"`
	// +optional
	ImageProvenance *ImageProvenanceSpec `json:"imageProvenance,omitempty"`
	// +optional
	Custom *CustomSpec `json:"custom,omitempty"`
}

// Validate checks that the PolicySpec has exactly the variant for kind.
func (s PolicySpec) Validate(kind PolicyKind) error {
	set := 0
	if s.PodSecurity != nil {
		set++
	}
	if s.WorkloadAdmission != nil {
		set++
	}
	if s.RegistryAllowlist != nil {
		set++
	}
	if s.ImageProvenance != nil {
		set++
	}
	if s.Custom != nil {
		set++
	}
	if set != 1 {
		return fmt.Errorf("spec must contain exactly one policy variant, got %d", set)
	}
	switch kind {
	case PolicyKindPodSecurity:
		if s.PodSecurity == nil {
			return fmt.Errorf("kind PodSecurity requires spec.podSecurity")
		}
		switch s.PodSecurity.Level {
		case "restricted", "baseline", "privileged":
		default:
			return fmt.Errorf("podSecurity.level %q must be restricted, baseline or privileged", s.PodSecurity.Level)
		}
	case PolicyKindWorkloadAdmission:
		if s.WorkloadAdmission == nil {
			return fmt.Errorf("kind WorkloadAdmission requires spec.workloadAdmission")
		}
		if len(s.WorkloadAdmission.Rules) == 0 {
			return fmt.Errorf("workloadAdmission.rules must not be empty")
		}
		for i, r := range s.WorkloadAdmission.Rules {
			if err := validateAdmissionRule(r); err != nil {
				return fmt.Errorf("workloadAdmission.rules[%d]: %w", i, err)
			}
		}
	case PolicyKindRegistryAllowlist:
		if s.RegistryAllowlist == nil {
			return fmt.Errorf("kind RegistryAllowlist requires spec.registryAllowlist")
		}
	case PolicyKindImageProvenance:
		if s.ImageProvenance == nil {
			return fmt.Errorf("kind ImageProvenance requires spec.imageProvenance")
		}
	case PolicyKindCustom:
		if s.Custom == nil {
			return fmt.Errorf("kind Custom requires spec.custom")
		}
		if strings.TrimSpace(s.Custom.EvaluatorRef) == "" {
			return fmt.Errorf("custom.evaluatorRef is required")
		}
		if s.Custom.TimeoutSeconds < 0 || s.Custom.TimeoutSeconds > MaxEvaluationTimeoutSeconds {
			return fmt.Errorf("custom.timeoutSeconds %d out of range [1,%d]", s.Custom.TimeoutSeconds, MaxEvaluationTimeoutSeconds)
		}
	default:
		return fmt.Errorf("unknown policy kind %q", kind)
	}
	return nil
}

func validateAdmissionRule(r AdmissionRule) error {
	if strings.TrimSpace(r.FieldPath) == "" {
		return fmt.Errorf("fieldPath is required")
	}
	if strings.TrimSpace(r.Message) == "" {
		return fmt.Errorf("message is required")
	}
	switch r.Operator {
	case "Equals", "NotEquals", "In", "NotIn", "Exists", "NotExists", "Regex":
	default:
		return fmt.Errorf("operator %q is invalid", r.Operator)
	}
	if (r.Operator == "Equals" || r.Operator == "NotEquals" || r.Operator == "In" || r.Operator == "NotIn" || r.Operator == "Regex") && len(r.Values) == 0 {
		return fmt.Errorf("operator %s requires at least one value", r.Operator)
	}
	return nil
}

// SecurityPolicySpec is the declarative security policy specification.
// +kubebuilder:validation:XValidation:rule="self.scope != 'Tenant' || (has(self.tenantRef) && size(self.tenantRef) > 0)",message="tenantRef is required when scope is Tenant"
// +kubebuilder:validation:XValidation:rule="self.scope != 'Cluster' || !has(self.tenantRef) || size(self.tenantRef) == 0",message="tenantRef must be empty when scope is Cluster"
type SecurityPolicySpec struct {
	Kind  PolicyKind  `json:"kind"`
	Scope PolicyScope `json:"scope"`
	// TenantRef is the Tenant UID when scope=Tenant.
	// +optional
	TenantRef string     `json:"tenantRef,omitempty"`
	Spec      PolicySpec `json:"spec"`
	// DecisionMode is Enforce (default), Audit or Warn.
	// +kubebuilder:default=Enforce
	DecisionMode DecisionMode `json:"decisionMode"`
	// Priority orders evaluation (lower is earlier; default 100).
	// +kubebuilder:default=100
	// +kubebuilder:validation:Minimum=0
	Priority int32 `json:"priority"`
	// AllowIncompleteCheck permits admission when evaluation cannot complete.
	// Only settable by security-policy-admin/cluster-admin principals.
	// +kubebuilder:default=false
	// +optional
	AllowIncompleteCheck bool `json:"allowIncompleteCheck,omitempty"`
	// Version is a monotonically increasing policy version for optimistic
	// locking and cache invalidation.
	// +optional
	Version string `json:"version,omitempty"`
}

// Validate checks the SecurityPolicy spec invariants.
func (s SecurityPolicySpec) Validate() error {
	switch s.Kind {
	case PolicyKindPodSecurity, PolicyKindWorkloadAdmission, PolicyKindRegistryAllowlist, PolicyKindImageProvenance, PolicyKindCustom:
	default:
		return fmt.Errorf("kind %q is invalid", s.Kind)
	}
	switch s.Scope {
	case PolicyScopeTenant:
		if strings.TrimSpace(s.TenantRef) == "" {
			return fmt.Errorf("tenantRef is required when scope is Tenant")
		}
	case PolicyScopeCluster:
		if s.TenantRef != "" {
			return fmt.Errorf("tenantRef must be empty when scope is Cluster")
		}
	default:
		return fmt.Errorf("scope %q is invalid", s.Scope)
	}
	switch s.DecisionMode {
	case DecisionModeEnforce, DecisionModeAudit, DecisionModeWarn:
	case "":
		return fmt.Errorf("decisionMode is required")
	default:
		return fmt.Errorf("decisionMode %q is invalid", s.DecisionMode)
	}
	if s.Priority < 0 {
		return fmt.Errorf("priority must be >= 0")
	}
	if err := s.Spec.Validate(s.Kind); err != nil {
		return err
	}
	return nil
}

// EvaluationTimeoutSeconds resolves the per-policy evaluation timeout.
func (s SecurityPolicySpec) EvaluationTimeoutSeconds(defaultSeconds int32) int32 {
	timeout := defaultSeconds
	if timeout <= 0 {
		timeout = 5
	}
	if s.Kind == PolicyKindCustom && s.Spec.Custom != nil && s.Spec.Custom.TimeoutSeconds > 0 {
		timeout = s.Spec.Custom.TimeoutSeconds
	}
	if timeout > MaxEvaluationTimeoutSeconds {
		timeout = MaxEvaluationTimeoutSeconds
	}
	return timeout
}

// EvaluationTimeout returns the resolved timeout duration.
func (s SecurityPolicySpec) EvaluationTimeout(defaultSeconds int32) time.Duration {
	return time.Duration(s.EvaluationTimeoutSeconds(defaultSeconds)) * time.Second
}

// SecurityPolicyStatus reports observed policy lifecycle state.
type SecurityPolicyStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Phase PolicyPhase `json:"phase,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
	// +optional
	WebhookRegistered bool `json:"webhookRegistered,omitempty"`
	// +optional
	LastEvaluatedAt *metav1.Time `json:"lastEvaluatedAt,omitempty"`
	// +optional
	EvaluationCount int64 `json:"evaluationCount,omitempty"`
	// PolicyUid is the generated UUIDv7 identifier.
	// +optional
	PolicyUid string `json:"policyUid,omitempty"`
}

// PolicyUID returns the stable policy identifier: status.policyUid when set,
// else metadata.uid, else metadata.name.
func (p SecurityPolicy) PolicyUID() string {
	if p.Status.PolicyUid != "" {
		return p.Status.PolicyUid
	}
	if p.UID != "" {
		return string(p.UID)
	}
	return p.Name
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=sp
// +kubebuilder:printcolumn:name="Kind",type=string,JSONPath=`.spec.kind`
// +kubebuilder:printcolumn:name="Scope",type=string,JSONPath=`.spec.scope`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type SecurityPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SecurityPolicySpec   `json:"spec"`
	Status SecurityPolicyStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type SecurityPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SecurityPolicy `json:"items"`
}

func init() {
	SchemeBuilder.Register(&SecurityPolicy{}, &SecurityPolicyList{})
}
