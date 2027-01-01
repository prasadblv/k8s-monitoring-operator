package audit

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// RecorderConfig configures a per-replica Recorder.
type RecorderConfig struct {
	ReplicaID     string
	Clock         ports.Clock
	Store         Store
	Metrics       *observability.Metrics
	RetentionDays int
}

// Recorder appends hash-chained entries synchronously to its replica segment.
// A failed append returns an error and advances no local state, so callers
// (admission, lifecycle) fail closed.
type Recorder struct {
	replicaID string
	clock     ports.Clock
	store     Store
	metrics   *observability.Metrics
	retention RetentionPolicy

	mu         sync.Mutex
	loaded     bool
	seq        int64
	prevDigest string
	entries    []Entry
	byDecision map[string]Entry
}

var _ ports.AuditStore = (*Recorder)(nil)

// NewRecorder builds a recorder. RetentionDays defaults to 90; values below
// 90 are rejected.
func NewRecorder(cfg RecorderConfig) (*Recorder, error) {
	if cfg.ReplicaID == "" {
		return nil, fmt.Errorf("replicaId is required")
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.Store == nil {
		cfg.Store = NewMemoryStore()
	}
	if cfg.Metrics == nil {
		cfg.Metrics = observability.DefaultMetrics()
	}
	if cfg.RetentionDays == 0 {
		cfg.RetentionDays = MinRetentionDays
	}
	retention, err := NewRetentionPolicy(cfg.RetentionDays)
	if err != nil {
		return nil, err
	}
	return &Recorder{
		replicaID:  cfg.ReplicaID,
		clock:      cfg.Clock,
		store:      cfg.Store,
		metrics:    cfg.Metrics,
		retention:  retention,
		prevDigest: GenesisDigest(cfg.ReplicaID),
		byDecision: map[string]Entry{},
	}, nil
}

// ReplicaID returns the stable replica identifier.
func (r *Recorder) ReplicaID() string { return r.replicaID }

// Retention returns the retention policy.
func (r *Recorder) Retention() RetentionPolicy { return r.retention }

func (r *Recorder) ensureLoaded(ctx context.Context) error {
	if r.loaded {
		return nil
	}
	entries, err := r.store.List(ctx, r.replicaID)
	if err != nil {
		return fmt.Errorf("load audit segment %s: %w", r.replicaID, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].SegmentSequence < entries[j].SegmentSequence })
	if err := VerifyChain(r.replicaID, entries); err != nil {
		r.metrics.AuditTamperDetected.Inc()
		return err
	}
	for _, e := range entries {
		if _, dup := r.byDecision[e.DecisionId]; dup {
			r.metrics.AuditTamperDetected.Inc()
			return fmt.Errorf("%w: duplicate decisionId %s in segment %s", ErrTamperDetected, e.DecisionId, r.replicaID)
		}
		r.byDecision[e.DecisionId] = e
	}
	r.entries = entries
	r.seq = int64(len(entries))
	r.prevDigest = GenesisDigest(r.replicaID)
	if len(entries) > 0 {
		r.prevDigest = entries[len(entries)-1].Digest
	}
	r.loaded = true
	return nil
}

// Append synchronously appends one decision to the replica's hash chain.
func (r *Recorder) Append(ctx context.Context, in ports.AuditEntry) (ports.AuditReceipt, error) {
	start := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ensureLoaded(ctx); err != nil {
		r.metrics.AuditDecisionWrites.WithLabelValues("failure").Inc()
		return ports.AuditReceipt{}, err
	}
	// Idempotency: same decisionId with identical content (ignoring the
	// request timestamp, so a retried reconcile or process restart returns the
	// stored record instead of colliding with the immutable record check).
	if existing, ok := r.byDecision[in.DecisionId]; ok {
		if sameDecisionContent(existing, in) {
			return receiptOf(existing), nil
		}
		r.metrics.AuditDecisionWrites.WithLabelValues("failure").Inc()
		return ports.AuditReceipt{}, fmt.Errorf("%w: decision %s exists with different content", ErrImmutableRecord, in.DecisionId)
	}
	candidate := NewEntry(r.replicaID, r.seq+1, r.prevDigest, in, r.clock.Now())
	if err := ValidateEntry(candidate); err != nil {
		r.metrics.AuditDecisionWrites.WithLabelValues("failure").Inc()
		return ports.AuditReceipt{}, err
	}
	if err := r.store.Append(ctx, candidate); err != nil {
		r.metrics.AuditDecisionWrites.WithLabelValues("failure").Inc()
		return ports.AuditReceipt{}, fmt.Errorf("persist audit decision %s: %w", candidate.DecisionId, err)
	}
	r.metrics.AuditWriteDuration.Observe(time.Since(start).Seconds())
	r.entries = append(r.entries, candidate)
	r.byDecision[candidate.DecisionId] = candidate
	r.seq = candidate.SegmentSequence
	r.prevDigest = candidate.Digest
	r.metrics.AuditDecisionWrites.WithLabelValues("success").Inc()
	return receiptOf(candidate), nil
}

func sameDecisionContent(existing Entry, in ports.AuditEntry) bool {
	return existing.DecisionId == in.DecisionId &&
		existing.DecisionType == in.DecisionType &&
		existing.Actor == observability.Redact(in.Actor) &&
		existing.Reason == observability.Redact(in.Reason) &&
		existing.Consequences == observability.Redact(in.Consequences) &&
		existing.Subject == observability.Redact(in.Subject) &&
		existing.PolicyId == observability.Redact(in.PolicyId) &&
		existing.Outcome == in.Outcome
}

func receiptOf(e Entry) ports.AuditReceipt {
	return ports.AuditReceipt{
		DecisionId:      e.DecisionId,
		ReplicaId:       e.ReplicaId,
		SegmentSequence: e.SegmentSequence,
		PreviousDigest:  e.PreviousDigest,
		Digest:          e.Digest,
	}
}

// Verify re-verifies the persisted segment for this replica.
func (r *Recorder) Verify(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entries, err := r.store.List(ctx, r.replicaID)
	if err != nil {
		return fmt.Errorf("list audit segment %s: %w", r.replicaID, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].SegmentSequence < entries[j].SegmentSequence })
	if err := VerifyChain(r.replicaID, entries); err != nil {
		r.metrics.AuditTamperDetected.Inc()
		return err
	}
	return nil
}

// Entries returns a copy of the in-memory entries for this replica.
func (r *Recorder) Entries() []Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Entry, len(r.entries))
	copy(out, r.entries)
	return out
}

// VerifyStore verifies every segment and every anchor in the store.
func VerifyStore(ctx context.Context, store Store, signer Signer) error {
	replicas, err := store.ListReplicas(ctx)
	if err != nil {
		return fmt.Errorf("list audit replicas: %w", err)
	}
	allEntries := map[string][]Entry{}
	for _, replica := range replicas {
		entries, err := store.List(ctx, replica)
		if err != nil {
			return fmt.Errorf("list audit segment %s: %w", replica, err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].SegmentSequence < entries[j].SegmentSequence })
		if err := VerifyChain(replica, entries); err != nil {
			return err
		}
		allEntries[replica] = entries
	}
	if signer == nil {
		return nil
	}
	anchors, err := store.ListAnchors(ctx)
	if err != nil {
		return fmt.Errorf("list audit anchors: %w", err)
	}
	return VerifyAnchors(anchors, allEntries, signer)
}

// ExportJSONL writes all audit entries from every replica as JSON lines and
// returns the number of entries written.
func ExportJSONL(ctx context.Context, store Store, w io.Writer) (int, error) {
	replicas, err := store.ListReplicas(ctx)
	if err != nil {
		return 0, fmt.Errorf("list audit replicas: %w", err)
	}
	bw := bufio.NewWriter(w)
	count := 0
	for _, replica := range replicas {
		entries, err := store.List(ctx, replica)
		if err != nil {
			return count, fmt.Errorf("list audit segment %s: %w", replica, err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].SegmentSequence < entries[j].SegmentSequence })
		for _, e := range entries {
			line, err := json.Marshal(e)
			if err != nil {
				return count, fmt.Errorf("marshal audit entry %s: %w", e.DecisionId, err)
			}
			if _, err := bw.Write(append(line, '\n')); err != nil {
				return count, fmt.Errorf("write audit entry %s: %w", e.DecisionId, err)
			}
			count++
		}
	}
	if err := bw.Flush(); err != nil {
		return count, fmt.Errorf("flush audit export: %w", err)
	}
	return count, nil
}

// RecordFromEntry builds a persistent AuditDecisionRecord object.
func RecordFromEntry(e Entry, labels map[string]string) *v1alpha1.AuditDecisionRecord {
	return &v1alpha1.AuditDecisionRecord{
		TypeMeta:   metaType("AuditDecisionRecord"),
		ObjectMeta: objMeta(RecordName(e.DecisionId), labels),
		Spec:       EntryToRecordSpec(e),
	}
}
