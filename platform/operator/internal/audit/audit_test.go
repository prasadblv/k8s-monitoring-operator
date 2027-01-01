package audit

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func testMetrics() *observability.Metrics {
	return observability.NewMetrics(prometheus.NewRegistry())
}

func entryInput(id, reason string, now time.Time) ports.AuditEntry {
	return ports.AuditEntry{
		DecisionId:   id,
		DecisionType: string(v1alpha1.DecisionAdmissionAllow),
		Actor:        "system:serviceaccount:default:deployer",
		Reason:       reason,
		Consequences: "workload admitted",
		Subject:      "CREATE pods/default/web",
		PolicyId:     "policy-1",
		Outcome:      string(v1alpha1.AuditOutcomeApproved),
		RequestedAt:  now,
	}
}

func newTestRecorder(t *testing.T, replica string, store Store, now time.Time) (*Recorder, *ports.FakeClock, *observability.Metrics) {
	t.Helper()
	clock := ports.NewFakeClock(now)
	metrics := testMetrics()
	rec, err := NewRecorder(RecorderConfig{ReplicaID: replica, Clock: clock, Store: store, Metrics: metrics})
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	return rec, clock, metrics
}

func TestRecorderAppendBuildsHashChain(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	rec, clock, _ := newTestRecorder(t, "replica-a", store, now)
	ctx := context.Background()
	r1, err := rec.Append(ctx, entryInput("d-1", "first reason", clock.Now()))
	if err != nil {
		t.Fatalf("append 1: %v", err)
	}
	clock.Advance(time.Minute)
	r2, err := rec.Append(ctx, entryInput("d-2", "second reason", clock.Now()))
	if err != nil {
		t.Fatalf("append 2: %v", err)
	}
	if r1.SegmentSequence != 1 || r2.SegmentSequence != 2 {
		t.Fatalf("expected sequences 1,2 got %d,%d", r1.SegmentSequence, r2.SegmentSequence)
	}
	if r1.PreviousDigest != GenesisDigest("replica-a") {
		t.Fatal("first entry must link to genesis digest")
	}
	if r2.PreviousDigest != r1.Digest {
		t.Fatal("second entry must link to first digest")
	}
	entries := rec.Entries()
	if len(entries) != 2 || entries[0].Digest != r1.Digest || entries[1].Digest != r2.Digest {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	for _, e := range entries {
		if !e.Immutable {
			t.Fatal("entries must be immutable")
		}
		if ComputeDigest(e) != e.Digest {
			t.Fatal("digest must be sha256(previousDigest + canonical fields)")
		}
	}
	if err := rec.Verify(ctx); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := VerifyStore(ctx, store, nil); err != nil {
		t.Fatalf("VerifyStore: %v", err)
	}
}

func TestRecorderIdempotentAppend(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	rec, _, _ := newTestRecorder(t, "replica-a", NewMemoryStore(), now)
	ctx := context.Background()
	in := entryInput("d-1", "same reason", now)
	r1, err := rec.Append(ctx, in)
	if err != nil {
		t.Fatalf("first append: %v", err)
	}
	r2, err := rec.Append(ctx, in)
	if err != nil {
		t.Fatalf("idempotent append should succeed: %v", err)
	}
	if r1 != r2 || len(rec.Entries()) != 1 {
		t.Fatalf("identical decision must be idempotent: r1=%+v r2=%+v entries=%d", r1, r2, len(rec.Entries()))
	}
	if errors.Is(err, ErrImmutableRecord) {
		t.Fatal("idempotent re-append must not be an error")
	}
}

func TestRecorderIdempotentAppendIgnoresRequestTimestamp(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	rec, _, _ := newTestRecorder(t, "replica-a", NewMemoryStore(), now)
	ctx := context.Background()
	r1, err := rec.Append(ctx, entryInput("d-1", "same reason", now))
	if err != nil {
		t.Fatalf("first append: %v", err)
	}
	// A retried reconcile or process restart stamps a new clock reading.
	r2, err := rec.Append(ctx, entryInput("d-1", "same reason", now.Add(5*time.Minute)))
	if err != nil {
		t.Fatalf("retried append with new timestamp must be idempotent: %v", err)
	}
	if r1 != r2 || len(rec.Entries()) != 1 {
		t.Fatalf("expected original receipt and one entry, got r1=%+v r2=%+v entries=%d", r1, r2, len(rec.Entries()))
	}
	if !rec.Entries()[0].RequestedAt.Equal(now) {
		t.Fatalf("original timestamp must be retained, got %v", rec.Entries()[0].RequestedAt)
	}
}

func TestRecorderRejectsConflictingDecision(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	rec, _, _ := newTestRecorder(t, "replica-a", NewMemoryStore(), now)
	ctx := context.Background()
	if _, err := rec.Append(ctx, entryInput("d-1", "original", now)); err != nil {
		t.Fatalf("append: %v", err)
	}
	_, err := rec.Append(ctx, entryInput("d-1", "tampered reason", now))
	if !errors.Is(err, ErrImmutableRecord) {
		t.Fatalf("expected ErrImmutableRecord, got %v", err)
	}
	if len(rec.Entries()) != 1 {
		t.Fatal("conflicting append must not add an entry")
	}
}

func TestRecorderValidationErrors(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	base := entryInput("d-1", "reason", now)
	tests := []struct {
		name   string
		mutate func(*ports.AuditEntry)
	}{
		{"missing decision id", func(e *ports.AuditEntry) { e.DecisionId = "" }},
		{"missing reason", func(e *ports.AuditEntry) { e.Reason = "" }},
		{"missing actor", func(e *ports.AuditEntry) { e.Actor = "" }},
		{"missing consequences", func(e *ports.AuditEntry) { e.Consequences = "" }},
		{"invalid decision type", func(e *ports.AuditEntry) { e.DecisionType = "BOGUS" }},
		{"invalid outcome", func(e *ports.AuditEntry) { e.Outcome = "Maybe" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _, _ := newTestRecorder(t, "replica-a", NewMemoryStore(), now)
			in := base
			tt.mutate(&in)
			if _, err := rec.Append(context.Background(), in); err == nil {
				t.Fatal("expected validation error")
			}
			if len(rec.Entries()) != 0 {
				t.Fatal("invalid entry must not be appended")
			}
		})
	}
	if _, err := NewRecorder(RecorderConfig{ReplicaID: ""}); err == nil {
		t.Fatal("empty replicaId must be rejected")
	}
	if _, err := NewRecorder(RecorderConfig{ReplicaID: "r", RetentionDays: 30}); !errors.Is(err, ErrInvalidRetention) {
		t.Fatalf("retention below 90 days must be rejected, got %v", err)
	}
}

type failingStore struct {
	Store
	failAppend error
	failSave   error
	failList   error
}

func (f *failingStore) Append(ctx context.Context, e Entry) error {
	if f.failAppend != nil {
		return f.failAppend
	}
	return f.Store.Append(ctx, e)
}

func (f *failingStore) SaveAnchor(ctx context.Context, a v1alpha1.AuditAnchor) error {
	if f.failSave != nil {
		return f.failSave
	}
	return f.Store.SaveAnchor(ctx, a)
}

func (f *failingStore) List(ctx context.Context, r string) ([]Entry, error) {
	if f.failList != nil {
		return nil, f.failList
	}
	return f.Store.List(ctx, r)
}

func TestRecorderPersistenceFailureFailsClosed(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store := &failingStore{Store: NewMemoryStore(), failAppend: errors.New("etcd unavailable")}
	rec, _, metrics := newTestRecorder(t, "replica-a", store, now)
	_, err := rec.Append(context.Background(), entryInput("d-1", "reason", now))
	if err == nil || !strings.Contains(err.Error(), "persist audit decision") {
		t.Fatalf("expected wrapped persistence error, got %v", err)
	}
	if len(rec.Entries()) != 0 {
		t.Fatal("failed append must not advance the local chain")
	}
	failures, _ := metricValue(metrics.AuditDecisionWrites.WithLabelValues("failure"))
	if failures != 1 {
		t.Fatalf("expected audit failure metric 1, got %v", failures)
	}
	// After the store recovers, the next append uses sequence 1.
	store.failAppend = nil
	receipt, err := rec.Append(context.Background(), entryInput("d-2", "reason", now))
	if err != nil || receipt.SegmentSequence != 1 {
		t.Fatalf("recovered append should continue at sequence 1: receipt=%+v err=%v", receipt, err)
	}
}

func metricValue(c prometheus.Counter) (float64, error) {
	m := &dto.Metric{}
	if err := c.Write(m); err != nil {
		return 0, err
	}
	return m.GetCounter().GetValue(), nil
}

func TestVerifyChainDetectsTampering(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()

	makeEntries := func(t *testing.T) ([]Entry, *MemoryStore) {
		t.Helper()
		store := NewMemoryStore()
		rec, _, _ := newTestRecorder(t, "replica-a", store, now)
		for _, id := range []string{"d-1", "d-2", "d-3"} {
			if _, err := rec.Append(ctx, entryInput(id, "reason "+id, now)); err != nil {
				t.Fatalf("append %s: %v", id, err)
			}
		}
		entries, _ := store.List(ctx, "replica-a")
		return entries, store
	}

	t.Run("intact chain verifies", func(t *testing.T) {
		entries, _ := makeEntries(t)
		if err := VerifyChain("replica-a", entries); err != nil {
			t.Fatalf("intact chain rejected: %v", err)
		}
	})
	t.Run("modified reason detected", func(t *testing.T) {
		entries, _ := makeEntries(t)
		entries[1].Reason = "tampered"
		if err := VerifyChain("replica-a", entries); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected tamper detection, got %v", err)
		}
	})
	t.Run("modified digest detected", func(t *testing.T) {
		entries, _ := makeEntries(t)
		entries[2].Digest = strings.Repeat("0", 64)
		if err := VerifyChain("replica-a", entries); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected tamper detection, got %v", err)
		}
	})
	t.Run("missing entry detected", func(t *testing.T) {
		entries, _ := makeEntries(t)
		if err := VerifyChain("replica-a", []Entry{entries[0], entries[2]}); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected sequence gap detection, got %v", err)
		}
	})
	t.Run("reordered entries detected", func(t *testing.T) {
		entries, _ := makeEntries(t)
		swapped := []Entry{entries[1], entries[0], entries[2]}
		if err := VerifyChain("replica-a", swapped); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected reorder detection, got %v", err)
		}
	})
	t.Run("broken previous digest detected", func(t *testing.T) {
		entries, _ := makeEntries(t)
		entries[2].PreviousDigest = entries[0].Digest
		entries[2].Digest = ComputeDigest(entries[2])
		if err := VerifyChain("replica-a", entries); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected link break detection, got %v", err)
		}
	})
	t.Run("wrong replica detected", func(t *testing.T) {
		entries, _ := makeEntries(t)
		entries[0].ReplicaId = "replica-b"
		entries[0].Digest = ComputeDigest(entries[0])
		if err := VerifyChain("replica-a", entries); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected replica mismatch detection, got %v", err)
		}
	})
	t.Run("mutable flag detected", func(t *testing.T) {
		entries, _ := makeEntries(t)
		entries[0].Immutable = false
		entries[0].Digest = ComputeDigest(entries[0])
		if err := VerifyChain("replica-a", entries); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected immutable flag detection, got %v", err)
		}
	})
	t.Run("store tamper detected by recorder verify", func(t *testing.T) {
		_, store := makeEntries(t)
		if err := store.Tamper("replica-a", 2, func(e *Entry) { e.Reason = "injected" }); err != nil {
			t.Fatalf("tamper helper: %v", err)
		}
		rec, _, metrics := newTestRecorder(t, "replica-a", store, now)
		if err := rec.Verify(ctx); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected tamper detection, got %v", err)
		}
		tampered, _ := metricValue(metrics.AuditTamperDetected)
		if tampered != 1 {
			t.Fatalf("expected tamper metric 1, got %v", tampered)
		}
	})
	if err := VerifyChain("", nil); !errors.Is(err, ErrTamperDetected) {
		t.Fatalf("empty replica id must fail verification, got %v", err)
	}
}

func TestConcurrentReplicaSegments(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	metrics := testMetrics()
	recorders := make([]*Recorder, 3)
	for i := range recorders {
		rec, err := NewRecorder(RecorderConfig{ReplicaID: "replica-" + string(rune('a'+i)), Clock: ports.NewFakeClock(now), Store: store, Metrics: metrics})
		if err != nil {
			t.Fatalf("NewRecorder: %v", err)
		}
		recorders[i] = rec
	}
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for i, rec := range recorders {
		for j := 0; j < 10; j++ {
			wg.Add(1)
			go func(rec *Recorder, i, j int) {
				defer wg.Done()
				in := entryInput("d-"+string(rune('a'+i))+"-"+string(rune('0'+j)), "concurrent", now)
				if _, err := rec.Append(context.Background(), in); err != nil {
					errs <- err
				}
			}(rec, i, j)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent append failed: %v", err)
	}
	replicas, err := store.ListReplicas(context.Background())
	if err != nil || len(replicas) != 3 {
		t.Fatalf("expected 3 replica segments, got %v err=%v", replicas, err)
	}
	for _, replica := range replicas {
		entries, err := store.List(context.Background(), replica)
		if err != nil {
			t.Fatalf("list %s: %v", replica, err)
		}
		if len(entries) != 10 {
			t.Fatalf("expected 10 entries for %s, got %d", replica, len(entries))
		}
		if err := VerifyChain(replica, entries); err != nil {
			t.Fatalf("segment %s invalid: %v", replica, err)
		}
	}
	if err := VerifyStore(context.Background(), store, nil); err != nil {
		t.Fatalf("VerifyStore: %v", err)
	}
}

func appendForReplica(t *testing.T, store Store, replica string, count int, now time.Time) *Recorder {
	t.Helper()
	rec, _, _ := newTestRecorder(t, replica, store, now)
	for i := 0; i < count; i++ {
		id := replica + "-d-" + string(rune('a'+i))
		if _, err := rec.Append(context.Background(), entryInput(id, "reason", now)); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	return rec
}

func TestAnchorerSealAndVerify(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	appendForReplica(t, store, "replica-a", 2, now)
	appendForReplica(t, store, "replica-b", 1, now)
	signer, err := NewEd25519Signer("leader-1")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	clock := ports.NewFakeClock(now)
	anchorer := &Anchorer{Store: store, Clock: clock, Signer: signer, Metrics: testMetrics()}
	anchors, err := anchorer.Seal(context.Background())
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if len(anchors) != 2 {
		t.Fatalf("expected 2 anchors, got %d", len(anchors))
	}
	for _, a := range anchors {
		if a.Spec.Signature == "" || a.Spec.SignedBy != "leader-1" {
			t.Fatalf("anchor not signed: %+v", a.Spec)
		}
		if err := signer.Verify([]byte(a.Spec.CanonicalAnchorPayload()), a.Spec.Signature); err != nil {
			t.Fatalf("anchor signature invalid: %v", err)
		}
		if a.Spec.SegmentSequence < 1 || a.Spec.HeadDigest == "" || a.Spec.AnchorId == "" {
			t.Fatalf("anchor fields incomplete: %+v", a.Spec)
		}
	}
	if err := VerifyStore(context.Background(), store, signer); err != nil {
		t.Fatalf("VerifyStore with anchors: %v", err)
	}
	// Idempotent re-seal creates no duplicates.
	again, err := anchorer.Seal(context.Background())
	if err != nil || len(again) != 0 {
		t.Fatalf("re-seal should be a no-op: anchors=%d err=%v", len(again), err)
	}
	// New entry on replica-a is sealed with a higher sequence.
	if _, err := appendRec(store, "replica-a", "replica-a-d-new", now); err != nil {
		t.Fatalf("append: %v", err)
	}
	more, err := anchorer.Seal(context.Background())
	if err != nil || len(more) != 1 || more[0].Spec.SegmentSequence != 3 {
		t.Fatalf("expected new anchor at seq 3, got %+v err=%v", more, err)
	}
}

func appendRec(store Store, replica, id string, now time.Time) (ports.AuditReceipt, error) {
	rec, err := NewRecorder(RecorderConfig{ReplicaID: replica, Clock: ports.NewFakeClock(now), Store: store, Metrics: testMetrics()})
	if err != nil {
		return ports.AuditReceipt{}, err
	}
	return rec.Append(context.Background(), entryInput(id, "reason", now))
}

func TestVerifyAnchorsDetectsTampering(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	appendForReplica(t, store, "replica-a", 2, now)
	signer, _ := NewEd25519Signer("leader-1")
	anchorer := &Anchorer{Store: store, Clock: ports.NewFakeClock(now), Signer: signer, Metrics: testMetrics()}
	anchors, err := anchorer.Seal(context.Background())
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	entries, _ := store.List(context.Background(), "replica-a")
	byReplica := map[string][]Entry{"replica-a": entries}

	t.Run("valid", func(t *testing.T) {
		if err := VerifyAnchors(anchors, byReplica, signer); err != nil {
			t.Fatalf("valid anchors rejected: %v", err)
		}
	})
	t.Run("tampered head digest", func(t *testing.T) {
		bad := anchors[0]
		bad.Spec.HeadDigest = strings.Repeat("a", 64)
		if err := VerifyAnchors([]v1alpha1.AuditAnchor{bad}, byReplica, signer); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected tamper detection, got %v", err)
		}
	})
	t.Run("tampered signature", func(t *testing.T) {
		bad := anchors[0]
		bad.Spec.Signature = "invalid-base64!!"
		if err := VerifyAnchors([]v1alpha1.AuditAnchor{bad}, byReplica, signer); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected tamper detection, got %v", err)
		}
	})
	t.Run("anchor for missing entry", func(t *testing.T) {
		bad := anchors[0]
		bad.Spec.SegmentSequence = 9
		sig, _ := signer.Sign([]byte(bad.Spec.CanonicalAnchorPayload()))
		bad.Spec.Signature = sig
		if err := VerifyAnchors([]v1alpha1.AuditAnchor{bad}, byReplica, signer); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected missing entry detection, got %v", err)
		}
	})
	t.Run("anchor for missing replica segment", func(t *testing.T) {
		if err := VerifyAnchors(anchors, map[string][]Entry{}, signer); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected tamper detection, got %v", err)
		}
	})
	t.Run("duplicate/reordered anchors", func(t *testing.T) {
		dup := anchors[0]
		if err := VerifyAnchors([]v1alpha1.AuditAnchor{anchors[0], dup}, byReplica, signer); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected duplicate detection, got %v", err)
		}
	})
	t.Run("incomplete anchor", func(t *testing.T) {
		bad := v1alpha1.AuditAnchor{Spec: v1alpha1.AuditAnchorSpec{AnchorId: "x"}}
		if err := VerifyAnchors([]v1alpha1.AuditAnchor{bad}, byReplica, signer); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected incomplete detection, got %v", err)
		}
	})
	t.Run("missing signer", func(t *testing.T) {
		if err := VerifyAnchors(anchors, byReplica, nil); !errors.Is(err, ErrTamperDetected) {
			t.Fatalf("expected error, got %v", err)
		}
	})
	t.Run("signature from another key", func(t *testing.T) {
		other, _ := NewEd25519Signer("other")
		bad := anchors[0]
		sig, _ := other.Sign([]byte(bad.Spec.CanonicalAnchorPayload()))
		bad.Spec.Signature = sig
		if err := VerifyAnchors([]v1alpha1.AuditAnchor{bad}, byReplica, signer); err == nil {
			t.Fatal("signature from another key must fail verification")
		}
	})
}

func TestAnchorerFailures(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	base := NewMemoryStore()
	appendForReplica(t, base, "replica-a", 1, now)
	store := &failingStore{Store: base, failSave: errors.New("api unavailable")}
	signer, _ := NewEd25519Signer("leader-1")
	metrics := testMetrics()
	anchorer := &Anchorer{Store: store, Clock: ports.NewFakeClock(now), Signer: signer, Metrics: metrics}
	if _, err := anchorer.Seal(context.Background()); err == nil {
		t.Fatal("expected seal failure")
	}
	failures, _ := metricValue(metrics.AuditAnchorFailures)
	if failures != 1 {
		t.Fatalf("expected anchor failure metric 1, got %v", failures)
	}
	if _, err := (&Anchorer{Store: base, Clock: ports.NewFakeClock(now)}).Seal(context.Background()); err == nil {
		t.Fatal("anchorer without signer must fail")
	}
}

func TestEd25519Signer(t *testing.T) {
	signer, err := NewEd25519Signer("leader-1")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	sig, err := signer.Sign([]byte("payload"))
	if err != nil || sig == "" {
		t.Fatalf("sign failed: %v", err)
	}
	if err := signer.Verify([]byte("payload"), sig); err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if err := signer.Verify([]byte("other"), sig); !errors.Is(err, ErrTamperDetected) {
		t.Fatalf("wrong payload must fail with tamper error, got %v", err)
	}
	if err := signer.Verify([]byte("payload"), "!!!"); err == nil {
		t.Fatal("invalid base64 signature must fail")
	}
	if _, err := NewEd25519Signer(""); err == nil {
		t.Fatal("empty signer id must fail")
	}
	if _, err := NewEd25519SignerFromKey("x", ed25519.PrivateKey([]byte("short"))); err == nil {
		t.Fatal("bad key size must fail")
	}
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, 32))
	fromKey, err := NewEd25519SignerFromKey("persisted", priv)
	if err != nil {
		t.Fatalf("from key: %v", err)
	}
	if _, err := fromKey.Sign([]byte("x")); err != nil {
		t.Fatalf("sign with loaded key: %v", err)
	}
	var nilSigner *Ed25519Signer
	if _, err := nilSigner.Sign([]byte("x")); err == nil {
		t.Fatal("nil signer must fail")
	}
	if err := nilSigner.Verify([]byte("x"), "sig"); err == nil {
		t.Fatal("nil signer verify must fail")
	}
}

func TestRecorderPersistenceAcrossRestartWithKubeStore(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	scheme := testutil.Scheme()
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	store := NewKubeStore(cl)
	ctx := context.Background()
	metrics := testMetrics()
	clock := ports.NewFakeClock(now)
	rec1, err := NewRecorder(RecorderConfig{ReplicaID: "replica-pod", Clock: clock, Store: store, Metrics: metrics})
	if err != nil {
		t.Fatalf("rec1: %v", err)
	}
	if _, err := rec1.Append(ctx, entryInput("d-1", "first", now)); err != nil {
		t.Fatalf("append 1: %v", err)
	}
	// Simulate process restart with a new Recorder on the same persistent store.
	rec2, err := NewRecorder(RecorderConfig{ReplicaID: "replica-pod", Clock: clock, Store: store, Metrics: metrics})
	if err != nil {
		t.Fatalf("rec2: %v", err)
	}
	r2, err := rec2.Append(ctx, entryInput("d-2", "second", now))
	if err != nil {
		t.Fatalf("append 2: %v", err)
	}
	if r2.SegmentSequence != 2 {
		t.Fatalf("expected continued sequence 2, got %d", r2.SegmentSequence)
	}
	entries, err := store.List(ctx, "replica-pod")
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected 2 persisted entries, got %d err=%v", len(entries), err)
	}
	if err := VerifyChain("replica-pod", entries); err != nil {
		t.Fatalf("persisted chain invalid: %v", err)
	}
	// Idempotent append after restart uses the persisted decision.
	again, err := rec2.Append(ctx, entryInput("d-1", "first", now))
	if err != nil || again.SegmentSequence != 1 {
		t.Fatalf("expected idempotent replay for d-1, got %+v err=%v", again, err)
	}
}

func TestKubeStoreImmutableAndConflict(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	scheme := testutil.Scheme()
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	store := NewKubeStore(cl)
	ctx := context.Background()
	rec, _, _ := newTestRecorder(t, "replica-a", store, now)
	r1, err := rec.Append(ctx, entryInput("d-1", "reason", now))
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	entries, _ := store.List(ctx, "replica-a")
	if len(entries) != 1 || entries[0].Digest != r1.Digest {
		t.Fatalf("unexpected persisted entries: %+v", entries)
	}
	// Direct conflicting append to the immutable store must fail.
	conflict := entries[0]
	conflict.Reason = "different"
	conflict.Digest = ComputeDigest(conflict)
	if err := store.Append(ctx, conflict); !errors.Is(err, ErrImmutableRecord) {
		t.Fatalf("expected ErrImmutableRecord, got %v", err)
	}
	replicas, err := store.ListReplicas(ctx)
	if err != nil || len(replicas) != 1 || replicas[0] != "replica-a" {
		t.Fatalf("unexpected replicas %v err=%v", replicas, err)
	}
}

func TestKubeStoreAnchors(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	scheme := testutil.Scheme()
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	store := NewKubeStore(cl)
	ctx := context.Background()
	appendForReplica(t, store, "replica-a", 1, now)
	appendForReplica(t, store, "replica-b", 1, now)
	signer, _ := NewEd25519Signer("leader-1")
	anchorer := &Anchorer{Store: store, Clock: ports.NewFakeClock(now), Signer: signer, Metrics: testMetrics()}
	if _, err := anchorer.Seal(ctx); err != nil {
		t.Fatalf("seal: %v", err)
	}
	anchors, err := store.ListAnchors(ctx)
	if err != nil || len(anchors) != 2 {
		t.Fatalf("expected 2 anchors, got %d err=%v", len(anchors), err)
	}
	if err := VerifyStore(ctx, store, signer); err != nil {
		t.Fatalf("verify store: %v", err)
	}
	// Conflicting anchor content is rejected.
	conflict := anchors[0]
	conflict.Spec.HeadDigest = strings.Repeat("b", 64)
	if err := store.SaveAnchor(ctx, conflict); !errors.Is(err, ErrImmutableRecord) {
		t.Fatalf("expected ErrImmutableRecord for anchor, got %v", err)
	}
	// Idempotent save of identical anchor succeeds.
	if err := store.SaveAnchor(ctx, anchors[0]); err != nil {
		t.Fatalf("idempotent anchor save failed: %v", err)
	}
}

func TestKubeStoreNameSanitization(t *testing.T) {
	if got := RecordName("ADM_1/weird id"); !strings.HasPrefix(got, "audit-") || strings.ContainsAny(got, "_/ ") {
		t.Fatalf("unexpected record name %q", got)
	}
	long := strings.Repeat("A", 400)
	if name := RecordName(long); len(name) > 253 {
		t.Fatalf("record name too long: %d", len(name))
	}
	if got := AnchorName("anchor-1"); got != "anchor-1" {
		t.Fatalf("unexpected anchor name %q", got)
	}
	if got := AnchorName("custom"); got != "anchor-custom" {
		t.Fatalf("anchor name must be prefixed, got %q", got)
	}
	if got := sanitize("--"); got != "x" {
		t.Fatalf("empty sanitize result must be x, got %q", got)
	}
	if got := labelValue(strings.Repeat("a", 100)); len(got) > 63 {
		t.Fatalf("label value too long: %d", len(got))
	}
}

type errorClient struct {
	client.Client
	err error
}

func (e errorClient) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return e.err
}
func (e errorClient) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return e.err
}
func (e errorClient) Create(context.Context, client.Object, ...client.CreateOption) error {
	return e.err
}

func TestKubeStoreErrorPaths(t *testing.T) {
	scheme := testutil.Scheme()
	ctx := context.Background()
	failing := NewKubeStore(errorClient{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), err: errors.New("boom")})
	if err := failing.Append(ctx, Entry{DecisionId: "d-1", ReplicaId: "r"}); err == nil {
		t.Fatal("Append must propagate list/get errors")
	}
	if _, err := failing.List(ctx, "r"); err == nil {
		t.Fatal("List must propagate errors")
	}
	if _, err := failing.ListReplicas(ctx); err == nil {
		t.Fatal("ListReplicas must propagate errors")
	}
	if err := failing.SaveAnchor(ctx, v1alpha1.AuditAnchor{Spec: v1alpha1.AuditAnchorSpec{AnchorId: "a"}}); err == nil {
		t.Fatal("SaveAnchor must propagate errors")
	}
	if _, err := failing.ListAnchors(ctx); err == nil {
		t.Fatal("ListAnchors must propagate errors")
	}
	// Not-found from a read on a healthy client is handled (nil anchor list).
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	store := NewKubeStore(cl)
	if anchors, err := store.ListAnchors(ctx); err != nil || len(anchors) != 0 {
		t.Fatalf("expected empty anchors, got %v err=%v", anchors, err)
	}
	// Create error path.
	createFail := NewKubeStore(interceptorClient(cl, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			return errors.New("quota exceeded")
		},
	}))
	err := createFail.Append(ctx, Entry{
		DecisionId: "d-2", DecisionType: string(v1alpha1.DecisionAdmissionAllow), Actor: "a", Reason: "r",
		Consequences: "c", Outcome: string(v1alpha1.AuditOutcomeApproved), RequestedAt: time.Now().UTC(),
		ReplicaId: "r", SegmentSequence: 1, PreviousDigest: "p", Digest: "d", Immutable: true,
	})
	if err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("expected create error, got %v", err)
	}
}

func interceptorClient(_ client.Client, f interceptor.Funcs) client.Client {
	scheme := testutil.Scheme()
	return interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), f)
}

func TestRetentionPolicy(t *testing.T) {
	if err := ValidateRetentionDays(90); err != nil {
		t.Fatalf("90 days must be valid: %v", err)
	}
	if err := ValidateRetentionDays(89); !errors.Is(err, ErrInvalidRetention) {
		t.Fatalf("89 days must fail, got %v", err)
	}
	policy, err := NewRetentionPolicy(100)
	if err != nil {
		t.Fatalf("policy: %v", err)
	}
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	entries := []Entry{
		{DecisionId: "old", RequestedAt: now.Add(-110 * 24 * time.Hour)},
		{DecisionId: "recent", RequestedAt: now.Add(-10 * 24 * time.Hour)},
		{DecisionId: "edge", RequestedAt: now.Add(-99 * 24 * time.Hour)},
	}
	expired := policy.Expired(now, entries)
	if len(expired) != 1 || expired[0] != "old" {
		t.Fatalf("unexpected expired ids: %v", expired)
	}
	if (RetentionPolicy{}).Expired(now, entries) != nil {
		t.Fatal("zero-day policy must not expire anything")
	}
}

func TestExportJSONL(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	appendForReplica(t, store, "replica-a", 3, now)
	appendForReplica(t, store, "replica-b", 2, now)
	var buf bytes.Buffer
	count, err := ExportJSONL(context.Background(), store, &buf)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if count != 5 {
		t.Fatalf("expected 5 exported entries, got %d", count)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 json lines, got %d", len(lines))
	}
	byReplica := map[string][]Entry{}
	for _, line := range lines {
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("line is not valid JSON: %v", err)
		}
		byReplica[e.ReplicaId] = append(byReplica[e.ReplicaId], e)
	}
	for replica, entries := range byReplica {
		if err := VerifyChain(replica, entries); err != nil {
			t.Fatalf("exported chain %s invalid: %v", replica, err)
		}
	}
}

func TestAnchorRunnableSealsPeriodically(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	appendForReplica(t, store, "replica-a", 1, now)
	signer, _ := NewEd25519Signer("leader-1")
	anchorer := &Anchorer{Store: store, Clock: ports.NewFakeClock(now), Signer: signer, Metrics: testMetrics()}
	runnable := &AnchorRunnable{Anchorer: anchorer, Interval: 5 * time.Millisecond}
	if !runnable.NeedLeaderElection() {
		t.Fatal("anchor runnable must require leader election")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runnable.Start(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		anchors, _ := store.ListAnchors(context.Background())
		if len(anchors) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runnable returned error: %v", err)
	}
	anchors, _ := store.ListAnchors(context.Background())
	if len(anchors) != 1 {
		t.Fatalf("expected anchor sealed by runnable, got %d", len(anchors))
	}
}

func TestKubeKeyStorePersistsSignerAcrossRestartAndFailover(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build()
	store := NewKubeKeyStore(cl, "monitoring-system")
	signer1, err := store.EnsureSigner(ctx)
	if err != nil {
		t.Fatalf("EnsureSigner: %v", err)
	}
	if signer1.ID() == "" {
		t.Fatal("persistent key id must be set")
	}
	secret := &corev1.Secret{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "monitoring-system", Name: SigningKeySecretName}, secret); err != nil {
		t.Fatalf("signing key secret missing: %v", err)
	}
	if len(secret.Data[SigningKeyDataKey]) != ed25519.PrivateKeySize || len(secret.Data[PublicKeyDataKey]) != ed25519.PublicKeySize {
		t.Fatalf("signing key secret malformed: %+v", secret.Data)
	}
	cm := &corev1.ConfigMap{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "monitoring-system", Name: PublicKeysConfigMapName}, cm); err != nil {
		t.Fatalf("public keys configmap missing: %v", err)
	}
	if cm.Data[signer1.ID()] == "" {
		t.Fatalf("public key not published under key id %s: %+v", signer1.ID(), cm.Data)
	}
	// Seal anchors with the first leader.
	auditStore := NewKubeStore(cl)
	appendForReplica(t, auditStore, "replica-a", 2, now)
	anchorer := &Anchorer{Store: auditStore, Clock: ports.NewFakeClock(now), Signer: signer1, Metrics: testMetrics()}
	anchors, err := anchorer.Seal(ctx)
	if err != nil || len(anchors) != 1 {
		t.Fatalf("seal: anchors=%d err=%v", len(anchors), err)
	}
	if err := VerifyStore(ctx, auditStore, signer1); err != nil {
		t.Fatalf("verify with original signer: %v", err)
	}
	// Restart / leader failover: a new process reloads the same persistent key.
	restartedStore := NewKubeKeyStore(cl, "monitoring-system")
	signer2, err := restartedStore.EnsureSigner(ctx)
	if err != nil {
		t.Fatalf("EnsureSigner after restart: %v", err)
	}
	if signer2.ID() != signer1.ID() {
		t.Fatalf("key id changed across restart: %s != %s", signer2.ID(), signer1.ID())
	}
	if err := VerifyStore(ctx, auditStore, signer2); err != nil {
		t.Fatalf("anchors must remain verifiable after restart/failover: %v", err)
	}
	if _, err := signer2.Sign([]byte("payload")); err != nil {
		t.Fatalf("reloaded signer must sign: %v", err)
	}
	// External verifier uses published public verification material.
	keyring, err := restartedStore.LoadKeyring(ctx, nil)
	if err != nil {
		t.Fatalf("LoadKeyring: %v", err)
	}
	entries, _ := auditStore.List(ctx, "replica-a")
	if err := VerifyAnchors(anchors, map[string][]Entry{"replica-a": entries}, keyring); err != nil {
		t.Fatalf("keyring must verify anchors by signedBy key id: %v", err)
	}
}

func TestKubeKeyStorePopulatesPreCreatedEmptyObjectsWithoutCreate(t *testing.T) {
	ctx := context.Background()
	scheme := testutil.Scheme()
	preSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-system", Name: SigningKeySecretName},
		Type:       corev1.SecretTypeOpaque,
	}
	preCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-system", Name: PublicKeysConfigMapName},
	}
	base := fake.NewClientBuilder().WithScheme(scheme).WithObjects(preSecret, preCM).Build()
	cl := interceptor.NewClient(base, interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return apierrors.NewForbidden(corev1.Resource("secrets"), SigningKeySecretName, errors.New("create is not granted by resourceNames RBAC"))
		},
	})
	signer, err := NewKubeKeyStore(cl, "monitoring-system").EnsureSigner(ctx)
	if err != nil {
		t.Fatalf("EnsureSigner must populate pre-created empty objects via update: %v", err)
	}
	if signer.ID() == "" {
		t.Fatal("signer from pre-created secret has no key id")
	}
	got := &corev1.Secret{}
	_ = cl.Get(ctx, types.NamespacedName{Namespace: "monitoring-system", Name: SigningKeySecretName}, got)
	if len(got.Data[SigningKeyDataKey]) != ed25519.PrivateKeySize {
		t.Fatalf("pre-created signing secret was not populated: %+v", got.Data)
	}
	gotCM := &corev1.ConfigMap{}
	_ = cl.Get(ctx, types.NamespacedName{Namespace: "monitoring-system", Name: PublicKeysConfigMapName}, gotCM)
	if gotCM.Data[signer.ID()] == "" {
		t.Fatalf("pre-created public keys configmap was not populated: %+v", gotCM.Data)
	}
}

func TestKubeKeyStoreErrorPaths(t *testing.T) {
	ctx := context.Background()
	scheme := testutil.Scheme()
	// Malformed secret (short key) is rejected.
	bad := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-system", Name: SigningKeySecretName}, Data: map[string][]byte{SigningKeyDataKey: []byte("short")}}
	clBad := fake.NewClientBuilder().WithScheme(scheme).WithObjects(bad).Build()
	if _, err := NewKubeKeyStore(clBad, "monitoring-system").EnsureSigner(ctx); err == nil || !strings.Contains(err.Error(), "invalid private key size") {
		t.Fatalf("malformed key secret = %v", err)
	}
	// Public key mismatch is rejected.
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	mismatch := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-system", Name: SigningKeySecretName},
		Data: map[string][]byte{
			SigningKeyDataKey: priv,
			PublicKeyDataKey:  bytes.Repeat([]byte{9}, ed25519.PublicKeySize),
			KeyIDDataKey:      []byte("k1"),
		},
	}
	clMismatch := fake.NewClientBuilder().WithScheme(scheme).WithObjects(mismatch).Build()
	if _, err := NewKubeKeyStore(clMismatch, "monitoring-system").EnsureSigner(ctx); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched public key = %v", err)
	}
	// Secret without key id derives the id from the public key.
	noID := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-system", Name: SigningKeySecretName}, Data: map[string][]byte{SigningKeyDataKey: priv}}
	clNoID := fake.NewClientBuilder().WithScheme(scheme).WithObjects(noID).Build()
	signer, err := NewKubeKeyStore(clNoID, "monitoring-system").EnsureSigner(ctx)
	if err != nil {
		t.Fatalf("derived key id EnsureSigner: %v", err)
	}
	if signer.ID() != KeyID(signer.PublicKey()) {
		t.Fatalf("derived key id = %q", signer.ID())
	}
	// Update path for an existing configmap missing the key.
	existingCM := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-system", Name: PublicKeysConfigMapName}, Data: map[string]string{"other": "x"}}
	clUpdate := fake.NewClientBuilder().WithScheme(scheme).WithObjects(noID.DeepCopy(), existingCM).Build()
	if _, err := NewKubeKeyStore(clUpdate, "monitoring-system").EnsureSigner(ctx); err != nil {
		t.Fatalf("EnsureSigner updating configmap: %v", err)
	}
	gotCM := &corev1.ConfigMap{}
	_ = clUpdate.Get(ctx, types.NamespacedName{Namespace: "monitoring-system", Name: PublicKeysConfigMapName}, gotCM)
	if gotCM.Data[signer.ID()] == "" || gotCM.Data["other"] != "x" {
		t.Fatalf("configmap not updated with new public key: %+v", gotCM.Data)
	}
	// Get error on secret.
	getFail := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("api down")
		},
	})
	if _, err := NewKubeKeyStore(getFail, "monitoring-system").EnsureSigner(ctx); err == nil || !strings.Contains(err.Error(), "get anchor signing key secret") {
		t.Fatalf("get failure = %v", err)
	}
	// Create error on secret.
	createFail := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return errors.New("quota exceeded")
		},
	})
	if _, err := NewKubeKeyStore(createFail, "monitoring-system").EnsureSigner(ctx); err == nil || !strings.Contains(err.Error(), "create anchor signing key secret") {
		t.Fatalf("create failure = %v", err)
	}
	// ConfigMap create/update errors.
	secretOnly := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-system", Name: SigningKeySecretName}, Data: map[string][]byte{SigningKeyDataKey: priv}}
	cmCreateFail := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(secretOnly.DeepCopy()).Build(), interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return errors.New("configmap forbidden")
		},
	})
	if _, err := NewKubeKeyStore(cmCreateFail, "monitoring-system").EnsureSigner(ctx); err == nil || !strings.Contains(err.Error(), "create anchor public keys configmap") {
		t.Fatalf("configmap create failure = %v", err)
	}
	cmUpdateFail := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(secretOnly.DeepCopy(), existingCM.DeepCopy()).Build(), interceptor.Funcs{
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			return errors.New("configmap update conflict")
		},
	})
	if _, err := NewKubeKeyStore(cmUpdateFail, "monitoring-system").EnsureSigner(ctx); err == nil || !strings.Contains(err.Error(), "update anchor public keys configmap") {
		t.Fatalf("configmap update failure = %v", err)
	}
	// LoadKeyring: missing configmap returns empty keyring; errors propagate.
	clEmpty := fake.NewClientBuilder().WithScheme(scheme).Build()
	kr, err := NewKubeKeyStore(clEmpty, "monitoring-system").LoadKeyring(ctx, nil)
	if err != nil || kr == nil {
		t.Fatalf("LoadKeyring missing configmap: %v %v", kr, err)
	}
	if _, err := NewKubeKeyStore(getFail, "monitoring-system").LoadKeyring(ctx, nil); err == nil {
		t.Fatal("LoadKeyring must propagate get error")
	}
	if _, err := (&KubeKeyStore{}).EnsureSigner(ctx); err == nil {
		t.Fatal("EnsureSigner without client must fail")
	}
	// Secret create race: AlreadyExists then re-read failure propagates.
	raceFail := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return apierrors.NewNotFound(corev1.Resource("secrets"), key.Name)
			}
			return c.Get(ctx, key, obj, opts...)
		},
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return apierrors.NewAlreadyExists(corev1.Resource("secrets"), SigningKeySecretName)
		},
	})
	if _, err := NewKubeKeyStore(raceFail, "monitoring-system").EnsureSigner(ctx); err == nil || !strings.Contains(err.Error(), "read existing anchor signing key secret") {
		t.Fatalf("AlreadyExists re-read failure = %v", err)
	}
}

func TestKeyringVerificationKeyIDs(t *testing.T) {
	signerA, err := NewEd25519Signer("key-a")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	signerB, err := NewEd25519Signer("key-b")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	payload := []byte("anchor-payload")
	sigA, _ := signerA.Sign(payload)
	sigB, _ := signerB.Sign(payload)
	kr := NewKeyring(signerA)
	if kr.ID() != "key-a" {
		t.Fatalf("Keyring ID = %q", kr.ID())
	}
	if err := kr.AddEncoded("key-b", base64Encode(signerB.PublicKey())); err != nil {
		t.Fatalf("AddEncoded: %v", err)
	}
	if err := kr.VerifyByID("key-a", payload, sigA); err != nil {
		t.Fatalf("verify key-a: %v", err)
	}
	if err := kr.VerifyByID("key-b", payload, sigB); err != nil {
		t.Fatalf("verify key-b: %v", err)
	}
	if err := kr.VerifyByID("key-b", payload, sigA); !errors.Is(err, ErrTamperDetected) {
		t.Fatalf("wrong signature must fail tamper check, got %v", err)
	}
	if err := kr.VerifyByID("unknown", payload, sigA); !errors.Is(err, ErrTamperDetected) {
		t.Fatalf("unknown key id must fail tamper check, got %v", err)
	}
	if err := kr.AddEncoded("bad", "not-base64!!"); err == nil {
		t.Fatal("invalid base64 must be rejected")
	}
	if err := kr.AddEncoded("short", base64Encode([]byte("short"))); err == nil {
		t.Fatal("wrong key size must be rejected")
	}
	if err := kr.AddEncoded("", base64Encode(signerB.PublicKey())); err == nil {
		t.Fatal("empty key id must be rejected")
	}
	if err := kr.Verify(payload, sigA); err != nil {
		t.Fatalf("Verify uses current signer: %v", err)
	}
	empty := NewKeyring(nil)
	if empty.ID() != "" {
		t.Fatal("empty keyring ID must be empty")
	}
	if _, err := empty.Sign(payload); err == nil {
		t.Fatal("signing without current key must fail")
	}
	if err := empty.Verify(payload, sigA); !errors.Is(err, ErrTamperDetected) {
		t.Fatalf("empty keyring verify = %v", err)
	}
	single := NewKeyring(nil)
	_ = single.AddEncoded("key-a", base64Encode(signerA.PublicKey()))
	if err := single.Verify(payload, sigA); err != nil {
		t.Fatalf("single-key verify = %v", err)
	}
}

func base64Encode(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}

func TestAuditMetricsRegistered(t *testing.T) {
	metrics := testMetrics()
	metrics.AuditDecisionWrites.WithLabelValues("success").Inc()
	if v, _ := metricValue(metrics.AuditDecisionWrites.WithLabelValues("success")); v != 1 {
		t.Fatalf("unexpected metric value %v", v)
	}
}
