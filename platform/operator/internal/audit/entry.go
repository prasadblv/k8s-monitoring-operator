// Package audit implements U1's append-only, tamper-evident operator decision
// log: per-replica hash-chain segments, leader-sealed signed anchors, tamper
// verification, retention and JSON-lines export.
package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

var (
	// ErrTamperDetected indicates a broken hash chain, mismatched anchor or
	// otherwise invalid audit evidence.
	ErrTamperDetected = errors.New("audit tamper detected")
	// ErrImmutableRecord indicates an attempt to overwrite an existing record
	// with different content.
	ErrImmutableRecord = errors.New("audit record is immutable")
	// ErrInvalidEntry indicates a missing required audit field.
	ErrInvalidEntry = errors.New("invalid audit entry")
	// ErrInvalidRetention indicates a retention window below the 90-day floor.
	ErrInvalidRetention = errors.New("audit retention must be at least 90 days")
)

// MinRetentionDays is the minimum audit retention window (NFR3.7).
const MinRetentionDays = 90

// Entry is one hash-chained decision record in a replica segment.
type Entry struct {
	DecisionId      string    `json:"decisionId"`
	DecisionType    string    `json:"decisionType"`
	Actor           string    `json:"actor"`
	Reason          string    `json:"reason"`
	Consequences    string    `json:"consequences"`
	Subject         string    `json:"subject,omitempty"`
	PolicyId        string    `json:"policyId,omitempty"`
	Outcome         string    `json:"outcome"`
	RequestedAt     time.Time `json:"requestedAt"`
	ReplicaId       string    `json:"replicaId"`
	SegmentSequence int64     `json:"segmentSequence"`
	PreviousDigest  string    `json:"previousDigest"`
	Digest          string    `json:"digest"`
	Immutable       bool      `json:"immutable"`
}

// canonicalBody fixes field order for deterministic hashing.
type canonicalBody struct {
	DecisionId      string `json:"decisionId"`
	DecisionType    string `json:"decisionType"`
	Actor           string `json:"actor"`
	Reason          string `json:"reason"`
	Consequences    string `json:"consequences"`
	Subject         string `json:"subject,omitempty"`
	PolicyId        string `json:"policyId,omitempty"`
	Outcome         string `json:"outcome"`
	RequestedAt     string `json:"requestedAt"`
	ReplicaId       string `json:"replicaId"`
	SegmentSequence int64  `json:"segmentSequence"`
	PreviousDigest  string `json:"previousDigest"`
}

// GenesisDigest is the deterministic previous digest for the first entry of a
// replica segment.
func GenesisDigest(replicaID string) string {
	return sha256Hex("genesis|" + replicaID)
}

// ComputeDigest computes sha256(previousDigest + "|" + canonical entry fields).
func ComputeDigest(e Entry) string {
	body := canonicalBody{
		DecisionId:      e.DecisionId,
		DecisionType:    e.DecisionType,
		Actor:           e.Actor,
		Reason:          e.Reason,
		Consequences:    e.Consequences,
		Subject:         e.Subject,
		PolicyId:        e.PolicyId,
		Outcome:         e.Outcome,
		RequestedAt:     e.RequestedAt.UTC().Format(time.RFC3339Nano),
		ReplicaId:       e.ReplicaId,
		SegmentSequence: e.SegmentSequence,
		PreviousDigest:  e.PreviousDigest,
	}
	b, _ := json.Marshal(body)
	return sha256Hex(e.PreviousDigest + "|" + string(b))
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ValidateEntry checks required fields and enum values.
func ValidateEntry(e Entry) error {
	if e.DecisionId == "" {
		return fmt.Errorf("%w: decisionId is required", ErrInvalidEntry)
	}
	switch v1alpha1.AuditDecisionType(e.DecisionType) {
	case v1alpha1.DecisionAdmissionAllow, v1alpha1.DecisionAdmissionDeny, v1alpha1.DecisionUninstallDelete,
		v1alpha1.DecisionDegradedMode, v1alpha1.DecisionUpgradeAction:
	default:
		return fmt.Errorf("%w: decisionType %q is invalid", ErrInvalidEntry, e.DecisionType)
	}
	if e.Actor == "" {
		return fmt.Errorf("%w: actor is required", ErrInvalidEntry)
	}
	if e.Reason == "" {
		return fmt.Errorf("%w: reason is required (no decision without an auditable reason)", ErrInvalidEntry)
	}
	if e.Consequences == "" {
		return fmt.Errorf("%w: consequences are required", ErrInvalidEntry)
	}
	switch v1alpha1.AuditOutcome(e.Outcome) {
	case v1alpha1.AuditOutcomeRecorded, v1alpha1.AuditOutcomeApproved, v1alpha1.AuditOutcomeRejected:
	default:
		return fmt.Errorf("%w: outcome %q is invalid", ErrInvalidEntry, e.Outcome)
	}
	if e.ReplicaId == "" {
		return fmt.Errorf("%w: replicaId is required", ErrInvalidEntry)
	}
	if e.SegmentSequence < 1 {
		return fmt.Errorf("%w: segmentSequence must be >= 1", ErrInvalidEntry)
	}
	return nil
}

// NewEntry builds a hash-chained entry from port input. Secret-looking values
// are redacted before hashing so audit records never store credentials.
func NewEntry(replicaID string, seq int64, previousDigest string, in ports.AuditEntry, fallbackNow time.Time) Entry {
	requestedAt := in.RequestedAt.UTC()
	if requestedAt.IsZero() {
		requestedAt = fallbackNow.UTC()
	}
	e := Entry{
		DecisionId:      in.DecisionId,
		DecisionType:    in.DecisionType,
		Actor:           observability.Redact(in.Actor),
		Reason:          observability.Redact(in.Reason),
		Consequences:    observability.Redact(in.Consequences),
		Subject:         observability.Redact(in.Subject),
		PolicyId:        observability.Redact(in.PolicyId),
		Outcome:         in.Outcome,
		RequestedAt:     requestedAt,
		ReplicaId:       replicaID,
		SegmentSequence: seq,
		PreviousDigest:  previousDigest,
		Immutable:       true,
	}
	e.Digest = ComputeDigest(e)
	return e
}

// VerifyChain validates a replica segment: sequence continuity, previous
// digest linkage and recomputed digest.
func VerifyChain(replicaID string, entries []Entry) error {
	if replicaID == "" {
		return fmt.Errorf("%w: replicaId is required for verification", ErrTamperDetected)
	}
	prevDigest := GenesisDigest(replicaID)
	for i, e := range entries {
		wantSeq := int64(i + 1)
		if e.ReplicaId != replicaID {
			return fmt.Errorf("%w: entry %d belongs to replica %q, expected %q", ErrTamperDetected, i, e.ReplicaId, replicaID)
		}
		if e.SegmentSequence != wantSeq {
			return fmt.Errorf("%w: entry %d has segmentSequence %d, expected %d (missing or reordered entries)", ErrTamperDetected, i, e.SegmentSequence, wantSeq)
		}
		if e.PreviousDigest != prevDigest {
			return fmt.Errorf("%w: entry %d previousDigest does not link to prior entry", ErrTamperDetected, e.SegmentSequence)
		}
		if got := ComputeDigest(e); got != e.Digest {
			return fmt.Errorf("%w: entry %d digest mismatch", ErrTamperDetected, e.SegmentSequence)
		}
		if !e.Immutable {
			return fmt.Errorf("%w: entry %d is not marked immutable", ErrTamperDetected, e.SegmentSequence)
		}
		prevDigest = e.Digest
	}
	return nil
}

// ValidateRetentionDays enforces the >= 90 day retention floor.
func ValidateRetentionDays(days int) error {
	if days < MinRetentionDays {
		return fmt.Errorf("%w: got %d days", ErrInvalidRetention, days)
	}
	return nil
}

// RetentionPolicy describes how long audit records are kept.
type RetentionPolicy struct {
	Days int
}

// NewRetentionPolicy validates the retention window.
func NewRetentionPolicy(days int) (RetentionPolicy, error) {
	if err := ValidateRetentionDays(days); err != nil {
		return RetentionPolicy{}, err
	}
	return RetentionPolicy{Days: days}, nil
}

// Expired returns decision ids older than the retention window at now.
func (p RetentionPolicy) Expired(now time.Time, entries []Entry) []string {
	if p.Days <= 0 {
		return nil
	}
	cutoff := now.UTC().Add(-time.Duration(p.Days) * 24 * time.Hour)
	var expired []string
	for _, e := range entries {
		if e.RequestedAt.Before(cutoff) {
			expired = append(expired, e.DecisionId)
		}
	}
	return expired
}

// EntryToRecordSpec converts an entry to an AuditDecisionRecord spec.
func EntryToRecordSpec(e Entry) v1alpha1.AuditDecisionRecordSpec {
	return v1alpha1.AuditDecisionRecordSpec{
		DecisionId:      e.DecisionId,
		DecisionType:    v1alpha1.AuditDecisionType(e.DecisionType),
		Actor:           e.Actor,
		Reason:          e.Reason,
		Consequences:    e.Consequences,
		Subject:         e.Subject,
		PolicyId:        e.PolicyId,
		RequestedAt:     metav1.NewTime(e.RequestedAt.UTC()),
		Outcome:         v1alpha1.AuditOutcome(e.Outcome),
		Immutable:       e.Immutable,
		ReplicaId:       e.ReplicaId,
		SegmentSequence: e.SegmentSequence,
		PreviousDigest:  e.PreviousDigest,
		Digest:          e.Digest,
	}
}

// RecordSpecToEntry converts a CRD spec back to an entry.
func RecordSpecToEntry(s v1alpha1.AuditDecisionRecordSpec) Entry {
	return Entry{
		DecisionId:      s.DecisionId,
		DecisionType:    string(s.DecisionType),
		Actor:           s.Actor,
		Reason:          s.Reason,
		Consequences:    s.Consequences,
		Subject:         s.Subject,
		PolicyId:        s.PolicyId,
		Outcome:         string(s.Outcome),
		RequestedAt:     s.RequestedAt.UTC(),
		ReplicaId:       s.ReplicaId,
		SegmentSequence: s.SegmentSequence,
		PreviousDigest:  s.PreviousDigest,
		Digest:          s.Digest,
		Immutable:       s.Immutable,
	}
}
