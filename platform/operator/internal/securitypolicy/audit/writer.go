package audit

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// AnchorWriter persists an AuditAnchor (usually via the Kubernetes API).
type AnchorWriter interface {
	Create(ctx context.Context, anchor *v1alpha1.AuditAnchor) error
}

// AnchorWriterFunc adapts a function to AnchorWriter.
type AnchorWriterFunc func(ctx context.Context, anchor *v1alpha1.AuditAnchor) error

// Create calls f.
func (f AnchorWriterFunc) Create(ctx context.Context, anchor *v1alpha1.AuditAnchor) error {
	return f(ctx, anchor)
}

type chainHead struct {
	payloadHash string
	sequence    int64
}

// WriterOptions configures the audit Writer.
type WriterOptions struct {
	// AnchorSink persists AuditAnchors. When nil the Writer only maintains the
	// in-memory chain (status/unit use).
	AnchorSink AnchorWriter
	// Sequence coordinates per-tenant sequences; defaults to a new one.
	Sequence *SequenceCoordinator
	// Clock overrides the wall clock.
	Clock func() time.Time
	// Namespace is the namespace AuditAnchors are written to.
	Namespace string
	// Retention is the compaction retention (default 90 days).
	Retention time.Duration
	// OnAnchor optionally observes every emitted anchor (metrics/tests).
	OnAnchor func(*v1alpha1.AuditAnchor)
}

// Writer assigns chain linkage, emits AuditAnchors and buffers decisions
// locally for sidecar crash recovery.
type Writer struct {
	opts     WriterOptions
	mu       sync.Mutex
	heads    map[string]chainHead
	buffered []PolicyDecision
}

// NewWriter creates an audit Writer.
func NewWriter(opts WriterOptions) *Writer {
	if opts.Sequence == nil {
		opts.Sequence = NewSequenceCoordinator(1000)
	}
	if opts.Clock == nil {
		opts.Clock = func() time.Time { return time.Now().UTC() }
	}
	if opts.Retention <= 0 {
		opts.Retention = 90 * 24 * time.Hour
	}
	return &Writer{opts: opts, heads: map[string]chainHead{}}
}

// Write implements DecisionSink: it sanitizes the decision, links it into the
// chain and writes an AuditAnchor. Any persistence failure is returned so the
// webhook fails closed.
func (w *Writer) Write(ctx context.Context, d PolicyDecision) error {
	d = SanitizeDecision(d)
	if d.Timestamp.IsZero() {
		d.Timestamp = w.opts.Clock().UTC()
	}
	if d.DecisionUID == "" {
		d.DecisionUID = NewUUIDv7(d.Timestamp)
	}
	k := seqKey(d.TenantID, d.ClusterID)

	w.mu.Lock()
	head := w.heads[k]
	seq := w.opts.Sequence.Next(d.TenantID, d.ClusterID)
	if head.sequence >= seq {
		seq = head.sequence + 1
	}
	d.Sequence = seq
	d.PrevHash = head.payloadHash
	d.PayloadHash = CanonicalHash(d)
	anchor := w.anchorFor(d)
	w.heads[k] = chainHead{payloadHash: d.PayloadHash, sequence: seq}
	w.mu.Unlock()

	if w.opts.AnchorSink != nil {
		if err := w.opts.AnchorSink.Create(ctx, anchor); err != nil {
			// Roll back chain head so a retry does not create a gap.
			w.mu.Lock()
			w.heads[k] = head
			w.mu.Unlock()
			return fmt.Errorf("write audit anchor: %w", err)
		}
	}
	if w.opts.OnAnchor != nil {
		w.opts.OnAnchor(anchor)
	}
	return nil
}

func (w *Writer) anchorFor(d PolicyDecision) *v1alpha1.AuditAnchor {
	ts := metav1.NewTime(d.Timestamp.UTC())
	ns := w.opts.Namespace
	if ns == "" {
		ns = "monitoring-system"
	}
	name := d.DecisionUID
	if name == "" {
		name = fmt.Sprintf("anchor-%d", d.Sequence)
	}
	return &v1alpha1.AuditAnchor{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
			Labels: map[string]string{
				"monitoring.platform.io/tenant":  labelValue(d.TenantID),
				"monitoring.platform.io/cluster": labelValue(d.ClusterID),
			},
		},
		Spec: v1alpha1.AuditAnchorSpec{
			AnchorId:        d.DecisionUID,
			AnchorUid:       d.DecisionUID,
			DecisionUid:     d.DecisionUID,
			ReplicaId:       "security-policy-engine",
			SegmentSequence: d.Sequence,
			Sequence:        d.Sequence,
			HeadDigest:      d.PayloadHash,
			PayloadHash:     d.PayloadHash,
			PrevHash:        d.PrevHash,
			TenantId:        d.TenantID,
			ClusterId:       d.ClusterID,
			SignedBy:        "security-policy-engine",
			SignedAt:        ts,
			Timestamp:       &ts,
			Signature:       v1alpha1.AuditAnchorChainHash(d.PayloadHash, d.PrevHash),
		},
	}
}

func labelValue(s string) string {
	if s == "" {
		return "cluster"
	}
	if len(s) > 63 {
		return s[:63]
	}
	return s
}

// RecoverChain seeds the chain head for a tenant/cluster from the latest
// persisted anchor.
func (w *Writer) RecoverChain(tenantID, clusterID, payloadHash string, sequence int64) {
	k := seqKey(tenantID, clusterID)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.heads[k] = chainHead{payloadHash: payloadHash, sequence: sequence}
	w.opts.Sequence.SetInitial(tenantID, clusterID, sequence)
}

// RecoverChainsFromAnchors seeds the Writer's chain heads and sequence
// coordinators from persisted anchors (startup recovery, plan Task 7.2). For
// each (tenantId, clusterId) the anchor with the highest sequence wins; its
// payloadHash becomes the chain head so the next write links correctly.
func (w *Writer) RecoverChainsFromAnchors(anchors []v1alpha1.AuditAnchor) {
	type chainState struct {
		payloadHash string
		sequence    int64
	}
	best := map[string]chainState{}
	for _, a := range anchors {
		k := seqKey(a.Spec.TenantId, a.Spec.ClusterId)
		seq := a.Spec.EffectiveSequence()
		if seq <= best[k].sequence {
			continue
		}
		best[k] = chainState{payloadHash: a.Spec.PayloadHash, sequence: seq}
	}
	for k, state := range best {
		tenantID, clusterID, _ := strings.Cut(k, "\x00")
		w.RecoverChain(tenantID, clusterID, state.payloadHash, state.sequence)
	}
}

// Head returns the current chain head for a tenant/cluster.
func (w *Writer) Head(tenantID, clusterID string) (payloadHash string, sequence int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	h := w.heads[seqKey(tenantID, clusterID)]
	return h.payloadHash, h.sequence
}

// BufferOnFailure stores a decision locally when its anchor write failed so
// the sidecar/resync can replay it after recovery.
func (w *Writer) BufferOnFailure(d PolicyDecision) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buffered = append(w.buffered, d)
}

// Pending returns a copy of the local recovery buffer.
func (w *Writer) Pending() []PolicyDecision {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]PolicyDecision, len(w.buffered))
	copy(out, w.buffered)
	return out
}

// ClearPending drops the local recovery buffer.
func (w *Writer) ClearPending() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buffered = nil
}

// ValidateAnchorTransition verifies an AuditAnchor update preserves chain
// integrity and immutability. Only compaction markers may change.
func ValidateAnchorTransition(old, next v1alpha1.AuditAnchorSpec) error {
	if next.PrevHash != old.PrevHash || next.PayloadHash != old.PayloadHash ||
		next.DecisionUid != old.DecisionUid || next.AnchorUid != old.AnchorUid ||
		next.Sequence != old.Sequence || next.TenantId != old.TenantId || next.ClusterId != old.ClusterId {
		return fmt.Errorf("audit anchor chain fields are immutable")
	}
	if old.Compacted && !next.Compacted {
		return fmt.Errorf("audit anchor compaction marker cannot be cleared")
	}
	return nil
}

// ValidateAnchorChain verifies linkage from prev to cur. A nil prev means the
// genesis anchor whose prevHash must be empty.
func ValidateAnchorChain(prev *v1alpha1.AuditAnchorSpec, cur v1alpha1.AuditAnchorSpec) error {
	expectedPrev := ""
	var expectedSeq int64 = 1
	if prev != nil {
		expectedPrev = prev.PayloadHash
		expectedSeq = prev.Sequence + 1
	}
	if err := cur.ValidateChainIntegrity(expectedPrev); err != nil {
		return err
	}
	if cur.Sequence != expectedSeq {
		return fmt.Errorf("sequence %d does not follow %d", cur.Sequence, expectedSeq-1)
	}
	return nil
}
