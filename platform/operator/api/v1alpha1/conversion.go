package v1alpha1

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AuditAnchorV1Beta1Spec is the future chain-native v1beta1 AuditAnchor spec.
type AuditAnchorV1Beta1Spec struct {
	AnchorUid   string       `json:"anchorUid"`
	DecisionUid string       `json:"decisionUid"`
	PrevHash    string       `json:"prevHash"`
	PayloadHash string       `json:"payloadHash"`
	TenantId    string       `json:"tenantId"`
	ClusterId   string       `json:"clusterId"`
	Sequence    int64        `json:"sequence"`
	Timestamp   *metav1.Time `json:"timestamp,omitempty"`
	Compacted   bool         `json:"compacted,omitempty"`
	CompactedAt *metav1.Time `json:"compactedAt,omitempty"`
}

// AuditAnchorV1Beta1 is the future v1beta1 AuditAnchor shape. It is a
// conversion carrier rather than a served CRD kind, so it is not registered
// in the scheme or generated as a CustomResourceDefinition.
type AuditAnchorV1Beta1 struct {
	ObjectMeta metav1.ObjectMeta      `json:"metadata,omitempty"`
	Spec       AuditAnchorV1Beta1Spec `json:"spec"`
}

// ConvertAuditAnchorV1Alpha1ToV1Beta1 converts an AuditAnchor preserving the
// chain linkage (prevHash, payloadHash, sequence, tenant/cluster).
func ConvertAuditAnchorV1Alpha1ToV1Beta1(in AuditAnchor) AuditAnchorV1Beta1 {
	anchorUID := in.Spec.AnchorUid
	if anchorUID == "" {
		anchorUID = in.Spec.AnchorId
	}
	return AuditAnchorV1Beta1{
		ObjectMeta: *in.ObjectMeta.DeepCopy(),
		Spec: AuditAnchorV1Beta1Spec{
			AnchorUid:   anchorUID,
			DecisionUid: in.Spec.DecisionUid,
			PrevHash:    in.Spec.PrevHash,
			PayloadHash: in.Spec.PayloadHash,
			TenantId:    in.Spec.TenantId,
			ClusterId:   in.Spec.ClusterId,
			Sequence:    in.Spec.Sequence,
			Timestamp:   in.Spec.Timestamp,
			Compacted:   in.Spec.Compacted,
			CompactedAt: in.Spec.CompactedAt,
		},
	}
}

// ConvertAuditAnchorV1Beta1ToV1Alpha1 converts a v1beta1 AuditAnchor back to
// v1alpha1 preserving chain fields and legacy required fields.
func ConvertAuditAnchorV1Beta1ToV1Alpha1(in AuditAnchorV1Beta1) AuditAnchor {
	timestamp := in.Spec.Timestamp
	if timestamp == nil {
		timestamp = &metav1.Time{}
	}
	seq := in.Spec.Sequence
	if seq < 1 {
		seq = 1
	}
	return AuditAnchor{
		TypeMeta: metav1.TypeMeta{
			APIVersion: GroupVersion.String(),
			Kind:       "AuditAnchor",
		},
		ObjectMeta: *in.ObjectMeta.DeepCopy(),
		Spec: AuditAnchorSpec{
			AnchorId:        in.Spec.AnchorUid,
			ReplicaId:       "conversion",
			SegmentSequence: seq,
			HeadDigest:      in.Spec.PayloadHash,
			SignedBy:        "conversion",
			SignedAt:        *timestamp,
			AnchorUid:       in.Spec.AnchorUid,
			DecisionUid:     in.Spec.DecisionUid,
			PrevHash:        in.Spec.PrevHash,
			PayloadHash:     in.Spec.PayloadHash,
			TenantId:        in.Spec.TenantId,
			ClusterId:       in.Spec.ClusterId,
			Sequence:        in.Spec.Sequence,
			Timestamp:       in.Spec.Timestamp,
			Compacted:       in.Spec.Compacted,
			CompactedAt:     in.Spec.CompactedAt,
		},
	}
}

// ValidateConversionRoundTrip verifies a converted anchor preserves the
// immutable chain fields.
func ValidateConversionRoundTrip(original AuditAnchor) error {
	converted := ConvertAuditAnchorV1Beta1ToV1Alpha1(ConvertAuditAnchorV1Alpha1ToV1Beta1(original))
	if converted.Spec.PrevHash != original.Spec.PrevHash ||
		converted.Spec.PayloadHash != original.Spec.PayloadHash ||
		converted.Spec.DecisionUid != original.Spec.DecisionUid ||
		converted.Spec.Sequence != original.Spec.Sequence ||
		converted.Spec.TenantId != original.Spec.TenantId ||
		converted.Spec.ClusterId != original.Spec.ClusterId ||
		converted.Spec.AnchorId != original.Spec.AnchorId {
		return fmt.Errorf("audit anchor conversion lost chain fields")
	}
	return nil
}
