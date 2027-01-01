package audit

import (
	"context"
	"fmt"
	"sort"
	"sync"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// Store persists entries and anchors. Implementations must reject attempts to
// overwrite an immutable record with different content.
type Store interface {
	Append(ctx context.Context, entry Entry) error
	List(ctx context.Context, replicaID string) ([]Entry, error)
	ListReplicas(ctx context.Context) ([]string, error)
	SaveAnchor(ctx context.Context, anchor v1alpha1.AuditAnchor) error
	ListAnchors(ctx context.Context) ([]v1alpha1.AuditAnchor, error)
}

// MemoryStore is an in-memory, concurrency-safe Store.
type MemoryStore struct {
	mu       sync.RWMutex
	segments map[string][]Entry
	byID     map[string]Entry
	anchors  map[string]v1alpha1.AuditAnchor
	failNext bool
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		segments: map[string][]Entry{},
		byID:     map[string]Entry{},
		anchors:  map[string]v1alpha1.AuditAnchor{},
	}
}

// Append persists an entry immutably.
func (m *MemoryStore) Append(_ context.Context, e Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.byID[e.DecisionId]; ok {
		if existing.Digest == e.Digest {
			return nil
		}
		return fmt.Errorf("%w: decision %s already exists with a different digest", ErrImmutableRecord, e.DecisionId)
	}
	m.segments[e.ReplicaId] = append(m.segments[e.ReplicaId], e)
	m.byID[e.DecisionId] = e
	return nil
}

// List returns a copy of a replica segment sorted by sequence.
func (m *MemoryStore) List(_ context.Context, replicaID string) ([]Entry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	src := m.segments[replicaID]
	out := make([]Entry, len(src))
	copy(out, src)
	sort.Slice(out, func(i, j int) bool { return out[i].SegmentSequence < out[j].SegmentSequence })
	return out, nil
}

// ListReplicas returns known replica identifiers sorted.
func (m *MemoryStore) ListReplicas(_ context.Context) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.segments))
	for id := range m.segments {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// SaveAnchor persists an anchor immutably.
func (m *MemoryStore) SaveAnchor(_ context.Context, anchor v1alpha1.AuditAnchor) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.anchors[anchor.Spec.AnchorId]; ok {
		if existing.Spec.HeadDigest == anchor.Spec.HeadDigest && existing.Spec.Signature == anchor.Spec.Signature {
			return nil
		}
		return fmt.Errorf("%w: anchor %s already exists with different content", ErrImmutableRecord, anchor.Spec.AnchorId)
	}
	m.anchors[anchor.Spec.AnchorId] = anchor
	return nil
}

// ListAnchors returns all anchors sorted by replica and sequence.
func (m *MemoryStore) ListAnchors(_ context.Context) ([]v1alpha1.AuditAnchor, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]v1alpha1.AuditAnchor, 0, len(m.anchors))
	for _, a := range m.anchors {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Spec.ReplicaId != out[j].Spec.ReplicaId {
			return out[i].Spec.ReplicaId < out[j].Spec.ReplicaId
		}
		return out[i].Spec.SegmentSequence < out[j].Spec.SegmentSequence
	})
	return out, nil
}

// Tamper rewrites an existing in-memory entry without recomputing its digest
// (test support for tamper-detection tests).
func (m *MemoryStore) Tamper(replicaID string, seq int64, mutate func(*Entry)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	seg := m.segments[replicaID]
	for i := range seg {
		if seg[i].SegmentSequence == seq {
			mutate(&seg[i])
			m.segments[replicaID] = seg
			m.byID[seg[i].DecisionId] = seg[i]
			return nil
		}
	}
	return fmt.Errorf("entry %s/%d not found", replicaID, seq)
}

// DeleteAnchor removes an anchor (test support for missing-anchor tests).
func (m *MemoryStore) DeleteAnchor(anchorID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.anchors, anchorID)
}
