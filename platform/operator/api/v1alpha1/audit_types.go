package v1alpha1

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AuditDecisionType classifies an operator decision.
// +kubebuilder:validation:Enum=ADMISSION_ALLOW;ADMISSION_DENY;UNINSTALL_DELETE;DEGRADED_MODE;UPGRADE_ACTION
type AuditDecisionType string

const (
	DecisionAdmissionAllow  AuditDecisionType = "ADMISSION_ALLOW"
	DecisionAdmissionDeny   AuditDecisionType = "ADMISSION_DENY"
	DecisionUninstallDelete AuditDecisionType = "UNINSTALL_DELETE"
	DecisionDegradedMode    AuditDecisionType = "DEGRADED_MODE"
	DecisionUpgradeAction   AuditDecisionType = "UPGRADE_ACTION"
)

// AuditOutcome is the recorded outcome of a decision.
// +kubebuilder:validation:Enum=Recorded;Approved;Rejected
type AuditOutcome string

const (
	AuditOutcomeRecorded AuditOutcome = "Recorded"
	AuditOutcomeApproved AuditOutcome = "Approved"
	AuditOutcomeRejected AuditOutcome = "Rejected"
)

// AuditDecisionRecordSpec is an immutable, hash-chained decision record.
// Every admission allow/deny and every explicit deletion records one.
// +kubebuilder:validation:XValidation:rule="self.immutable == true",message="immutable must be true"
type AuditDecisionRecordSpec struct {
	// DecisionId uniquely identifies the decision.
	// +kubebuilder:validation:MinLength=1
	DecisionId string `json:"decisionId"`
	// DecisionType classifies the decision.
	DecisionType AuditDecisionType `json:"decisionType"`
	// Actor is who or what caused the decision.
	Actor string `json:"actor"`
	// Reason explains the decision without secrets.
	Reason string `json:"reason"`
	// Consequences documents what the decision changes.
	Consequences string `json:"consequences"`
	// Subject is the admission subject (workload/image/namespace) when applicable.
	// +optional
	Subject string `json:"subject,omitempty"`
	// PolicyId is the policy or gate rule identifier when applicable.
	// +optional
	PolicyId string `json:"policyId,omitempty"`
	// RequestedAt is when the decision was requested.
	RequestedAt metav1.Time `json:"requestedAt"`
	// Outcome is the decision outcome.
	Outcome AuditOutcome `json:"outcome"`
	// Immutable is always true.
	// +kubebuilder:default=true
	Immutable bool `json:"immutable"`
	// ReplicaId identifies the replica that appended the record.
	// +kubebuilder:validation:MinLength=1
	ReplicaId string `json:"replicaId"`
	// SegmentSequence is the monotonic position within the replica segment.
	// +kubebuilder:validation:Minimum=1
	SegmentSequence int64 `json:"segmentSequence"`
	// PreviousDigest is the previous entry digest (or genesis digest).
	PreviousDigest string `json:"previousDigest"`
	// Digest is the hash of the previous digest and canonical entry fields.
	Digest string `json:"digest"`
}

// AuditDecisionRecordStatus reports observed state.
type AuditDecisionRecordStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// Validate checks required fields and immutability.
func (s AuditDecisionRecordSpec) Validate() error {
	if s.DecisionId == "" {
		return fmt.Errorf("decisionId is required")
	}
	switch s.DecisionType {
	case DecisionAdmissionAllow, DecisionAdmissionDeny, DecisionUninstallDelete, DecisionDegradedMode, DecisionUpgradeAction:
	default:
		return fmt.Errorf("decisionType %q is invalid", s.DecisionType)
	}
	if s.Actor == "" {
		return fmt.Errorf("actor is required")
	}
	if s.Reason == "" {
		return fmt.Errorf("reason is required: no decision is recorded without an auditable reason")
	}
	if s.Consequences == "" {
		return fmt.Errorf("consequences is required")
	}
	if !s.Immutable {
		return fmt.Errorf("immutable must be true")
	}
	if s.ReplicaId == "" {
		return fmt.Errorf("replicaId is required")
	}
	if s.SegmentSequence < 1 {
		return fmt.Errorf("segmentSequence must be >= 1")
	}
	if s.Digest == "" || s.PreviousDigest == "" {
		return fmt.Errorf("digest and previousDigest are required")
	}
	return nil
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=adr
type AuditDecisionRecord struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AuditDecisionRecordSpec   `json:"spec"`
	Status AuditDecisionRecordStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type AuditDecisionRecordList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AuditDecisionRecord `json:"items"`
}

// AuditAnchorSpec seals a replica segment head into a signed append-only anchor.
type AuditAnchorSpec struct {
	// AnchorId uniquely identifies the anchor.
	// +kubebuilder:validation:MinLength=1
	AnchorId string `json:"anchorId"`
	// ReplicaId is the sealed replica segment.
	ReplicaId string `json:"replicaId"`
	// SegmentSequence is the sealed segment position.
	// +kubebuilder:validation:Minimum=1
	SegmentSequence int64 `json:"segmentSequence"`
	// HeadDigest is the digest of the entry at SegmentSequence.
	HeadDigest string `json:"headDigest"`
	// SignedBy identifies the signer (leader instance).
	SignedBy string `json:"signedBy"`
	// SignedAt is when the anchor was sealed.
	SignedAt metav1.Time `json:"signedAt"`
	// Signature is the signature over the canonical anchor payload.
	// +optional
	Signature string `json:"signature,omitempty"`
}

// AuditAnchorStatus reports observed state.
type AuditAnchorStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// CanonicalAnchorPayload returns the deterministic bytes signed for an anchor.
func (s AuditAnchorSpec) CanonicalAnchorPayload() string {
	return fmt.Sprintf("%s|%s|%d|%s|%s|%s", s.AnchorId, s.ReplicaId, s.SegmentSequence, s.HeadDigest, s.SignedBy, s.SignedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"))
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=aa
type AuditAnchor struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AuditAnchorSpec   `json:"spec"`
	Status AuditAnchorStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type AuditAnchorList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AuditAnchor `json:"items"`
}

func init() {
	SchemeBuilder.Register(&AuditDecisionRecord{}, &AuditDecisionRecordList{}, &AuditAnchor{}, &AuditAnchorList{})
}
