package ports

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDenyAllEvaluatorFailsClosed(t *testing.T) {
	var _ DecisionEvaluator = DenyAllEvaluator{}
	res, err := DenyAllEvaluator{}.Evaluate(context.Background(), EvaluationRequest{
		ReviewUid: "u-1", Operation: "CREATE", Namespace: "default", Name: "web",
	})
	if res.Allowed {
		t.Fatal("DenyAllEvaluator must never allow a workload")
	}
	if !errors.Is(err, ErrEvaluatorUnavailable) {
		t.Fatalf("expected ErrEvaluatorUnavailable, got %v", err)
	}
	// Even with a cancelled context the default is deny.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err = DenyAllEvaluator{}.Evaluate(ctx, EvaluationRequest{})
	if res.Allowed || err == nil {
		t.Fatal("cancelled context must still deny with error")
	}
}

func TestSentinelErrors(t *testing.T) {
	if !errors.Is(ErrEvaluatorUnavailable, ErrEvaluatorUnavailable) || ErrEvaluatorUnavailable.Error() == "" {
		t.Fatal("ErrEvaluatorUnavailable must be a descriptive sentinel")
	}
	if !errors.Is(ErrAuditWriteFailed, ErrAuditWriteFailed) || ErrAuditWriteFailed.Error() == "" {
		t.Fatal("ErrAuditWriteFailed must be a descriptive sentinel")
	}
}

func TestFakeClock(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := NewFakeClock(start)
	if !clock.Now().Equal(start) {
		t.Fatalf("Now() = %v, want %v", clock.Now(), start)
	}
	clock.Advance(2 * time.Hour)
	if !clock.Now().Equal(start.Add(2 * time.Hour)) {
		t.Fatalf("Advance not applied: %v", clock.Now())
	}
	if got := clock.Since(start); got != 2*time.Hour {
		t.Fatalf("Since() = %v, want 2h", got)
	}
	clock.Set(start)
	if !clock.Now().Equal(start) {
		t.Fatalf("Set not applied: %v", clock.Now())
	}
	var _ Clock = (*FakeClock)(nil)
	var _ Clock = RealClock{}
	realNow := RealClock{}.Now()
	if time.Since(realNow) > time.Minute {
		t.Fatalf("RealClock.Now() not current: %v", realNow)
	}
}

func TestEvaluationAndAuditTypesCarryContractFields(t *testing.T) {
	req := EvaluationRequest{
		ReviewUid: "u-1", Operation: "CREATE", Namespace: "default", Name: "web",
		Object: map[string]interface{}{"kind": "Pod"}, OldObject: nil,
		UserInfo: map[string]interface{}{"username": "alice"}, ClusterId: "cluster-1", TenantId: "tenant-1",
	}
	if req.ReviewUid == "" || req.ClusterId == "" || req.TenantId == "" {
		t.Fatal("request fields not retained")
	}
	res := EvaluationResult{Allowed: false, Reason: "blocked", PolicyId: "p-1", Inputs: map[string]string{"severity": "HIGH"}}
	if res.Allowed || res.Reason == "" || res.PolicyId == "" || res.Inputs["severity"] != "HIGH" {
		t.Fatal("result fields not retained")
	}
	entry := AuditEntry{
		DecisionId: "d-1", DecisionType: "ADMISSION_DENY", Actor: "alice", Reason: "blocked",
		Consequences: "rejected", Subject: "pods/default/web", PolicyId: "p-1", Outcome: "Rejected",
		RequestedAt: time.Now().UTC(),
	}
	receipt, err := (&memAuditStore{}).Append(context.Background(), entry)
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	if receipt.DecisionId != "d-1" || receipt.SegmentSequence != 1 || receipt.Digest == "" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	var _ AuditStore = (*memAuditStore)(nil)
}

type memAuditStore struct {
	entries []AuditEntry
}

func (m *memAuditStore) Append(_ context.Context, e AuditEntry) (AuditReceipt, error) {
	m.entries = append(m.entries, e)
	return AuditReceipt{DecisionId: e.DecisionId, ReplicaId: "mem", SegmentSequence: int64(len(m.entries)), Digest: "digest"}, nil
}

func (m *memAuditStore) Verify(context.Context) error { return nil }
