package audit

import (
	"context"
	"fmt"
	"sync"
	"testing"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockAnchorWriter is a test implementation of AnchorWriter.
type mockAnchorWriter struct {
	mu       sync.Mutex
	anchors  []*v1alpha1.AuditAnchor
	failNext bool
}

func (m *mockAnchorWriter) Create(ctx context.Context, anchor *v1alpha1.AuditAnchor) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failNext {
		m.failNext = false
		return fmt.Errorf("mock write failed")
	}
	m.anchors = append(m.anchors, anchor)
	return nil
}

func (m *mockAnchorWriter) getAnchors() []*v1alpha1.AuditAnchor {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*v1alpha1.AuditAnchor, len(m.anchors))
	copy(out, m.anchors)
	return out
}

func TestWriter_WriteCreatesAnchor(t *testing.T) {
	mockWriter := &mockAnchorWriter{}
	writer := NewWriter(WriterOptions{AnchorSink: mockWriter})

	d := PolicyDecision{
		TenantID:  "tenant-a",
		ClusterID: "cluster-1",
		Decision:  "ALLOW",
	}

	err := writer.Write(context.Background(), d)
	require.NoError(t, err)

	anchors := mockWriter.getAnchors()
	require.Len(t, anchors, 1)
	assert.Equal(t, "tenant-a", anchors[0].Spec.TenantId)
	assert.Equal(t, "cluster-1", anchors[0].Spec.ClusterId)
	assert.Equal(t, int64(1), anchors[0].Spec.Sequence)
	assert.Equal(t, int64(1), anchors[0].Spec.SegmentSequence)
	assert.Empty(t, anchors[0].Spec.PrevHash)
	assert.NotEmpty(t, anchors[0].Spec.PayloadHash)
	assert.Equal(t, "security-policy-engine", anchors[0].Spec.SignedBy)
}

func TestWriter_LinkageAcrossWrites(t *testing.T) {
	mockWriter := &mockAnchorWriter{}
	writer := NewWriter(WriterOptions{AnchorSink: mockWriter})

	// First write (genesis)
	d1 := PolicyDecision{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}
	require.NoError(t, writer.Write(context.Background(), d1))

	// Second write
	d2 := PolicyDecision{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "DENY"}
	require.NoError(t, writer.Write(context.Background(), d2))

	anchors := mockWriter.getAnchors()
	require.Len(t, anchors, 2)

	// Second anchor should link to first
	assert.Equal(t, int64(1), anchors[0].Spec.Sequence)
	assert.Equal(t, int64(2), anchors[1].Spec.Sequence)
	assert.Empty(t, anchors[0].Spec.PrevHash)
	assert.Equal(t, anchors[0].Spec.PayloadHash, anchors[1].Spec.PrevHash)
}

func TestWriter_SeparateChainsPerTenantCluster(t *testing.T) {
	mockWriter := &mockAnchorWriter{}
	writer := NewWriter(WriterOptions{AnchorSink: mockWriter})

	// Write to tenant-a/cluster-1
	require.NoError(t, writer.Write(context.Background(), PolicyDecision{
		TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}))
	require.NoError(t, writer.Write(context.Background(), PolicyDecision{
		TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}))

	// Write to tenant-b/cluster-1 (separate chain)
	require.NoError(t, writer.Write(context.Background(), PolicyDecision{
		TenantID: "tenant-b", ClusterID: "cluster-1", Decision: "ALLOW"}))

	anchors := mockWriter.getAnchors()
	require.Len(t, anchors, 3)

	// tenant-b should start at sequence 1
	assert.Equal(t, int64(1), anchors[2].Spec.Sequence)
	assert.Empty(t, anchors[2].Spec.PrevHash)
}

func TestWriter_WriteFailClosed(t *testing.T) {
	mockWriter := &mockAnchorWriter{failNext: true}
	writer := NewWriter(WriterOptions{AnchorSink: mockWriter})

	d := PolicyDecision{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}
	err := writer.Write(context.Background(), d)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write audit anchor")

	// Chain head should be rolled back
	anchors := mockWriter.getAnchors()
	assert.Len(t, anchors, 0) // No anchor persisted
}

func TestWriter_RecoverChain(t *testing.T) {
	mockWriter := &mockAnchorWriter{}
	writer := NewWriter(WriterOptions{AnchorSink: mockWriter})

	// Simulate recovery from existing anchor at sequence 5
	writer.RecoverChain("tenant-a", "cluster-1", "prev-hash-5", 5)

	d := PolicyDecision{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}
	require.NoError(t, writer.Write(context.Background(), d))

	anchors := mockWriter.getAnchors()
	require.Len(t, anchors, 1)
	assert.Equal(t, int64(6), anchors[0].Spec.Sequence)
	assert.Equal(t, "prev-hash-5", anchors[0].Spec.PrevHash)
}

func TestWriter_RecoverChainsFromAnchors(t *testing.T) {
	mockWriter := &mockAnchorWriter{}
	writer := NewWriter(WriterOptions{AnchorSink: mockWriter})

	anchors := []v1alpha1.AuditAnchor{
		{
			Spec: v1alpha1.AuditAnchorSpec{
				TenantId:        "tenant-a",
				ClusterId:       "cluster-1",
				Sequence:        3,
				PayloadHash:     "hash-3",
			},
		},
		{
			Spec: v1alpha1.AuditAnchorSpec{
				TenantId:        "tenant-a",
				ClusterId:       "cluster-1",
				Sequence:        5, // Higher sequence wins
				PayloadHash:     "hash-5",
			},
		},
		{
			Spec: v1alpha1.AuditAnchorSpec{
				TenantId:        "tenant-b",
				ClusterId:       "cluster-1",
				Sequence:        2,
				PayloadHash:     "hash-2",
			},
		},
	}

	writer.RecoverChainsFromAnchors(anchors)

	// Write new decision for tenant-a - should continue from 5
	require.NoError(t, writer.Write(context.Background(), PolicyDecision{
		TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}))

	// Write new decision for tenant-b - should continue from 2
	require.NoError(t, writer.Write(context.Background(), PolicyDecision{
		TenantID: "tenant-b", ClusterID: "cluster-1", Decision: "ALLOW"}))

	written := mockWriter.getAnchors()
	require.Len(t, written, 2)
	assert.Equal(t, int64(6), written[0].Spec.Sequence) // tenant-a continues from 5
	assert.Equal(t, int64(3), written[1].Spec.Sequence) // tenant-b continues from 2
}

func TestWriter_HeadReturnsChainHead(t *testing.T) {
	mockWriter := &mockAnchorWriter{}
	writer := NewWriter(WriterOptions{AnchorSink: mockWriter})

	require.NoError(t, writer.Write(context.Background(), PolicyDecision{
		TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}))
	require.NoError(t, writer.Write(context.Background(), PolicyDecision{
		TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}))

	hash, seq := writer.Head("tenant-a", "cluster-1")
	assert.Equal(t, int64(2), seq)
	assert.NotEmpty(t, hash)
}

func TestWriter_BufferOnFailure(t *testing.T) {
	mockWriter := &mockAnchorWriter{failNext: true}
	writer := NewWriter(WriterOptions{AnchorSink: mockWriter})

	d := PolicyDecision{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"}
	err := writer.Write(context.Background(), d)
	require.Error(t, err)

	// Decision should be buffered manually via BufferOnFailure
	writer.BufferOnFailure(d)

	pending := writer.Pending()
	require.Len(t, pending, 1)
	assert.Equal(t, "ALLOW", pending[0].Decision)

	// Clear and verify
	writer.ClearPending()
	assert.Empty(t, writer.Pending())
}

func TestWriter_ValidateAnchorTransition_ImmutableFields(t *testing.T) {
	old := v1alpha1.AuditAnchorSpec{
		DecisionUid:  "dec-1",
		AnchorUid:    "anc-1",
		PayloadHash:  "hash-1",
		PrevHash:     "prev-1",
		Sequence:     1,
		TenantId:     "tenant-a",
		ClusterId:    "cluster-1",
		Compacted:    false,
	}

	// Change immutable field
	next := old
	next.PayloadHash = "hash-2"
	err := ValidateAnchorTransition(old, next)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "immutable")

	// Change compacted from true to false
	oldCompacted := old
	oldCompacted.Compacted = true
	next = oldCompacted
	next.Compacted = false
	err = ValidateAnchorTransition(oldCompacted, next)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "compaction marker cannot be cleared")
}

func TestWriter_ValidateAnchorTransition_AllowCompacted(t *testing.T) {
	old := v1alpha1.AuditAnchorSpec{
		DecisionUid:  "dec-1",
		AnchorUid:    "anc-1",
		PayloadHash:  "hash-1",
		PrevHash:     "prev-1",
		Sequence:     1,
		TenantId:     "tenant-a",
		ClusterId:    "cluster-1",
		Compacted:    false,
	}

	next := old
	next.Compacted = true
	err := ValidateAnchorTransition(old, next)
	require.NoError(t, err)
}

func TestWriter_ValidateAnchorChain_Genesis(t *testing.T) {
	cur := v1alpha1.AuditAnchorSpec{
		DecisionUid:  "dec-1",
		AnchorUid:    "anc-1",
		PayloadHash:  "hash-1",
		PrevHash:     "",
		Sequence:     1,
		TenantId:     "tenant-a",
		ClusterId:    "cluster-1",
	}

	err := ValidateAnchorChain(nil, cur)
	require.NoError(t, err)
}

func TestWriter_ValidateAnchorChain_ValidLink(t *testing.T) {
	prev := v1alpha1.AuditAnchorSpec{
		PayloadHash: "hash-1",
		Sequence:    1,
	}

	cur := v1alpha1.AuditAnchorSpec{
		DecisionUid:  "dec-2",
		AnchorUid:    "anc-2",
		PayloadHash:  "hash-2",
		PrevHash:     "hash-1",
		Sequence:     2,
		TenantId:     "tenant-a",
		ClusterId:    "cluster-1",
	}

	err := ValidateAnchorChain(&prev, cur)
	require.NoError(t, err)
}

func TestWriter_ValidateAnchorChain_InvalidPrevHash(t *testing.T) {
	prev := v1alpha1.AuditAnchorSpec{
		PayloadHash: "hash-1",
		Sequence:    1,
	}

	cur := v1alpha1.AuditAnchorSpec{
		PayloadHash: "hash-2",
		PrevHash:    "wrong-hash",
		Sequence:    2,
	}

	err := ValidateAnchorChain(&prev, cur)
	require.Error(t, err)
}

func TestWriter_ValidateAnchorChain_InvalidSequence(t *testing.T) {
	prev := v1alpha1.AuditAnchorSpec{
		DecisionUid:  "dec-1",
		AnchorUid:    "anc-1",
		PayloadHash:  "hash-1",
		PrevHash:     "",
		Sequence:     1,
		TenantId:     "tenant-a",
		ClusterId:    "cluster-1",
	}

	cur := v1alpha1.AuditAnchorSpec{
		DecisionUid:  "dec-2",
		AnchorUid:    "anc-2",
		PayloadHash:  "hash-2",
		PrevHash:     "hash-1",
		Sequence:     3, // Should be 2
		TenantId:     "tenant-a",
		ClusterId:    "cluster-1",
	}

	err := ValidateAnchorChain(&prev, cur)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sequence")
}
