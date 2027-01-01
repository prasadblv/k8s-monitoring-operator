package ports

import (
	"context"
	"time"
)

// AuditEntry is the canonical data appended to the operator decision log.
type AuditEntry struct {
	DecisionId   string
	DecisionType string
	Actor        string
	Reason       string
	Consequences string
	Subject      string
	PolicyId     string
	Outcome      string
	RequestedAt  time.Time
}

// AuditReceipt is returned after a successful synchronous append.
type AuditReceipt struct {
	DecisionId      string
	ReplicaId       string
	SegmentSequence int64
	PreviousDigest  string
	Digest          string
}

// AuditStore is the synchronous, append-only decision log port. A successful
// Append means the record is durably persisted (or accepted by the configured
// store) and hash-chained. Any error must make the caller fail closed.
type AuditStore interface {
	Append(ctx context.Context, entry AuditEntry) (AuditReceipt, error)
	Verify(ctx context.Context) error
}
