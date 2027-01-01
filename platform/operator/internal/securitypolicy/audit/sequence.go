package audit

import (
	"context"
	"errors"
	"sync"
)

// SequenceCoordinator allocates monotonic per-(tenant, cluster) sequences.
// The in-memory implementation is used when no Lease-backed coordinator is
// configured; reserving blocks avoids per-decision API contention.
//
// Production coordination for multi-replica writers uses the Kubernetes Lease
// API: each replica leases a sequence block per (tenantId, clusterId) and
// allocates locally within the block; lease acquisition failure retries with
// exponential backoff (max 3 retries, 100ms base). There is no etcd fallback
// — the Lease API is the sole coordination mechanism (plan Task 7.3).
type SequenceCoordinator struct {
	mu        sync.Mutex
	blockSize int64
	next      map[string]int64
}

// NewSequenceCoordinator returns a coordinator reserving blocks of blockSize
// (default 1000).
func NewSequenceCoordinator(blockSize int64) *SequenceCoordinator {
	if blockSize <= 0 {
		blockSize = 1000
	}
	return &SequenceCoordinator{blockSize: blockSize, next: map[string]int64{}}
}

// BlockSize returns the reserved block size.
func (s *SequenceCoordinator) BlockSize() int64 { return s.blockSize }

func seqKey(tenantID, clusterID string) string { return tenantID + "\x00" + clusterID }

// Next returns the next sequence for (tenantID, clusterID), starting at 1.
func (s *SequenceCoordinator) Next(tenantID, clusterID string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := seqKey(tenantID, clusterID)
	cur := s.next[k] + 1
	s.next[k] = cur
	return cur
}

// Current returns the last allocated sequence (0 when none allocated).
func (s *SequenceCoordinator) Current(tenantID, clusterID string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.next[seqKey(tenantID, clusterID)]
}

// SetInitial seeds the sequence from a recovered chain head.
func (s *SequenceCoordinator) SetInitial(tenantID, clusterID string, seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq > s.next[seqKey(tenantID, clusterID)] {
		s.next[seqKey(tenantID, clusterID)] = seq
	}
}

// BlockAcquirer leases the next sequence block for a tenant/cluster. It
// returns the first sequence of the block. KubeLeaseBlockAcquirer implements
// it over the Kubernetes Lease API (the sole coordination mechanism — there
// is no etcd fallback, plan Task 7.3).
type BlockAcquirer interface {
	AcquireBlock(ctx context.Context, tenantID, clusterID string, blockSize int64) (firstSequence int64, err error)
}

// LeaseSequenceCoordinator coordinates sequence blocks across replicas via a
// Lease-backed block allocator. It hands out sequences from the currently
// leased block and acquires a fresh block when the current one is exhausted,
// which keeps per-decision API contention at one acquire per block.
type LeaseSequenceCoordinator struct {
	mu        sync.Mutex
	acquire   BlockAcquirer
	blockSize int64
	inner     *SequenceCoordinator
	blockEnd  map[string]int64
}

// NewLeaseSequenceCoordinator wraps a block acquirer (Kubernetes Lease API in
// production) with block reservation of blockSize sequences (default 1000).
func NewLeaseSequenceCoordinator(acquire BlockAcquirer, blockSize int64) *LeaseSequenceCoordinator {
	if blockSize <= 0 {
		blockSize = 1000
	}
	return &LeaseSequenceCoordinator{
		acquire:   acquire,
		blockSize: blockSize,
		inner:     NewSequenceCoordinator(blockSize),
		blockEnd:  map[string]int64{},
	}
}

// Next returns the next sequence for (tenantID, clusterID), acquiring a new
// block when the current one is exhausted. On lease acquisition failure it
// returns the error; callers retry with exponential backoff (max 3 retries,
// 100ms base — see KubeLeaseBlockAcquirer).
func (l *LeaseSequenceCoordinator) Next(ctx context.Context, tenantID, clusterID string) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.acquire == nil {
		return 0, errors.New("lease sequence coordinator has no block acquirer")
	}
	k := seqKey(tenantID, clusterID)
	if cur := l.inner.Current(tenantID, clusterID); cur >= l.blockEnd[k] {
		first, err := l.acquire.AcquireBlock(ctx, tenantID, clusterID, l.blockSize)
		if err != nil {
			return 0, err
		}
		l.blockEnd[k] = first + l.blockSize - 1
	}
	return l.inner.Next(tenantID, clusterID), nil
}

// Recover seeds the coordinator from a recovered chain head so a restarted
// replica does not reuse sequences.
func (l *LeaseSequenceCoordinator) Recover(tenantID, clusterID string, seq int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inner.SetInitial(tenantID, clusterID, seq)
}
