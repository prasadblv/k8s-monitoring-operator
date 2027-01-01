package audit

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockBlockAcquirer is a test implementation of BlockAcquirer.
type mockBlockAcquirer struct {
	mu       sync.Mutex
	blocks   map[string]int64
	blockSize int64
	failNext bool
}

func newMockBlockAcquirer(blockSize int64) *mockBlockAcquirer {
	return &mockBlockAcquirer{
		blocks:    map[string]int64{},
		blockSize: blockSize,
	}
}

func (m *mockBlockAcquirer) AcquireBlock(ctx context.Context, tenantID, clusterID string, blockSize int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failNext {
		m.failNext = false
		return 0, errors.New("mock lease acquisition failed")
	}
	k := tenantID + "\x00" + clusterID
	first := m.blocks[k] + 1
	m.blocks[k] = first + blockSize - 1
	return first, nil
}

func TestSequenceCoordinator_NewDefaultBlockSize(t *testing.T) {
	s := NewSequenceCoordinator(0)
	assert.Equal(t, int64(1000), s.BlockSize())
}

func TestSequenceCoordinator_NextIncrements(t *testing.T) {
	s := NewSequenceCoordinator(1000)
	assert.Equal(t, int64(1), s.Next("tenant-a", "cluster-1"))
	assert.Equal(t, int64(2), s.Next("tenant-a", "cluster-1"))
	assert.Equal(t, int64(1), s.Next("tenant-b", "cluster-1"))
}

func TestSequenceCoordinator_CurrentReturnsLast(t *testing.T) {
	s := NewSequenceCoordinator(1000)
	assert.Equal(t, int64(0), s.Current("tenant-a", "cluster-1"))
	s.Next("tenant-a", "cluster-1")
	s.Next("tenant-a", "cluster-1")
	assert.Equal(t, int64(2), s.Current("tenant-a", "cluster-1"))
}

func TestSequenceCoordinator_SetInitialSeedsFromRecovered(t *testing.T) {
	s := NewSequenceCoordinator(1000)
	s.SetInitial("tenant-a", "cluster-1", 100)
	assert.Equal(t, int64(100), s.Current("tenant-a", "cluster-1"))
	assert.Equal(t, int64(101), s.Next("tenant-a", "cluster-1"))
}

func TestSequenceCoordinator_SetInitialDoesNotDecrease(t *testing.T) {
	s := NewSequenceCoordinator(1000)
	s.Next("tenant-a", "cluster-1")
	s.Next("tenant-a", "cluster-1")
	// SetInitial only increases the sequence if the new value is higher
	s.SetInitial("tenant-a", "cluster-1", 50) // Higher than current (2), so it WILL increase
	assert.Equal(t, int64(50), s.Current("tenant-a", "cluster-1"))
	assert.Equal(t, int64(51), s.Next("tenant-a", "cluster-1"))
	
	// Now try to set lower
	s.SetInitial("tenant-a", "cluster-1", 30) // Lower than current (51), should NOT decrease
	assert.Equal(t, int64(51), s.Current("tenant-a", "cluster-1"))
	assert.Equal(t, int64(52), s.Next("tenant-a", "cluster-1"))
}

func TestLeaseSequenceCoordinator_NextFromBlock(t *testing.T) {
	acquirer := newMockBlockAcquirer(10)
	lsc := NewLeaseSequenceCoordinator(acquirer, 10)

	seq1, err := lsc.Next(context.Background(), "tenant-a", "cluster-1")
	require.NoError(t, err)
	assert.Equal(t, int64(1), seq1)

	seq2, err := lsc.Next(context.Background(), "tenant-a", "cluster-1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), seq2)

	// Exhaust block (10 sequences)
	for i := 3; i <= 10; i++ {
		seq, err := lsc.Next(context.Background(), "tenant-a", "cluster-1")
		require.NoError(t, err)
		assert.Equal(t, int64(i), seq)
	}

	// Next should acquire new block starting at 11
	seq11, err := lsc.Next(context.Background(), "tenant-a", "cluster-1")
	require.NoError(t, err)
	assert.Equal(t, int64(11), seq11)
}

func TestLeaseSequenceCoordinator_AcquireFailureReturnsError(t *testing.T) {
	acquirer := newMockBlockAcquirer(10)
	lsc := NewLeaseSequenceCoordinator(acquirer, 10)

	// First 10 succeed (block of 10)
	for i := 1; i <= 10; i++ {
		_, err := lsc.Next(context.Background(), "tenant-a", "cluster-1")
		require.NoError(t, err)
	}

	// Now set to fail on next acquisition (which will be for the 11th sequence)
	acquirer.failNext = true

	// 11th should fail because it tries to acquire a new block
	_, err := lsc.Next(context.Background(), "tenant-a", "cluster-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mock lease acquisition failed")
}

func TestLeaseSequenceCoordinator_RecoverSeedsInner(t *testing.T) {
	acquirer := newMockBlockAcquirer(10)
	lsc := NewLeaseSequenceCoordinator(acquirer, 10)

	lsc.Recover("tenant-a", "cluster-1", 100)

	seq, err := lsc.Next(context.Background(), "tenant-a", "cluster-1")
	require.NoError(t, err)
	assert.Equal(t, int64(101), seq)
}

func TestLeaseSequenceCoordinator_NoAcquirerReturnsError(t *testing.T) {
	lsc := NewLeaseSequenceCoordinator(nil, 10)
	_, err := lsc.Next(context.Background(), "tenant-a", "cluster-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no block acquirer")
}

func TestSeqKey_UniquePerTenantCluster(t *testing.T) {
	k1 := seqKey("tenant-a", "cluster-1")
	k2 := seqKey("tenant-b", "cluster-1")
	k3 := seqKey("tenant-a", "cluster-2")
	assert.NotEqual(t, k1, k2)
	assert.NotEqual(t, k1, k3)
}
