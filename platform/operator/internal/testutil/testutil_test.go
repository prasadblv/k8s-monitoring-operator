package testutil

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

func TestSchemeRegistersU1Types(t *testing.T) {
	s := Scheme()
	for _, gvk := range []struct{ kind string }{
		{"OperatorConfig"}, {"ManagedCluster"}, {"DiscoverySnapshot"}, {"AuditDecisionRecord"}, {"UpgradeRecord"}, {"Tenant"},
	} {
		if !s.Recognizes(v1alpha1.GroupVersion.WithKind(gvk.kind)) {
			t.Errorf("scheme does not recognize %s", gvk.kind)
		}
	}
}

func TestBuilders(t *testing.T) {
	cfg := NewOperatorConfig("cfg").Mode(v1alpha1.OperatorConfigModeUninstall).
		Deletion("reason", true).DecisionID("del-1").Generation(4).Actor("alice").Build()
	if cfg.Name != "cfg" || cfg.Spec.Mode != v1alpha1.OperatorConfigModeUninstall || !cfg.Spec.DeletionRequested ||
		cfg.Spec.DeletionReason != "reason" || !cfg.Spec.DeletionConsequencesAcknowledged ||
		cfg.Spec.DeletionDecisionId != "del-1" || cfg.Generation != 4 || cfg.Annotations["monitoring.platform.io/requested-by"] != "alice" {
		t.Fatalf("unexpected OperatorConfig: %+v", cfg)
	}
	if cfg.UID == "" {
		t.Fatal("builder should assign a UID")
	}
	mc := NewManagedCluster("cluster").ClusterID("c-9").KubernetesVersion("1.31.0").OperatorVersion("1.2.3").Generation(7).Build()
	if mc.Spec.ClusterId != "c-9" || mc.Spec.KubernetesVersion != "1.31.0" || mc.Spec.OperatorVersion != "1.2.3" || mc.Generation != 7 {
		t.Fatalf("unexpected ManagedCluster: %+v", mc)
	}
	if err := mc.Spec.Validate(); err != nil {
		t.Fatalf("builder output should be valid: %v", err)
	}
	upg := NewUpgradeRecord("u", "0.1.0", "0.2.0").Build()
	if upg.Spec.UpgradeId != "upg-u" || upg.Status.Phase != v1alpha1.UpgradePhasePending || upg.Status.SmokeCheckResult != v1alpha1.SmokeCheckNotRun {
		t.Fatalf("unexpected UpgradeRecord: %+v", upg)
	}
	res := DiscoveryFixtureResources()
	if len(res) < 8 {
		t.Fatalf("expected representative discovery fixtures, got %d", len(res))
	}
	req := AdmissionRequest("uid-1", "default", "web", "img:1")
	if req.UID != "uid-1" || req.Namespace != "default" || req.Name != "web" || req.Operation != admissionv1.Create {
		t.Fatalf("unexpected AdmissionRequest: %+v", req)
	}
	if !strings.Contains(string(req.Object.Raw), `"image":"img:1"`) {
		t.Fatalf("AdmissionRequest object missing image: %s", req.Object.Raw)
	}
}

func TestFakeEvaluatorBehaviours(t *testing.T) {
	ctx := context.Background()
	allow := NewAllowEvaluator("ok")
	res, err := allow.Evaluate(ctx, ports.EvaluationRequest{ReviewUid: "u1"})
	if err != nil || !res.Allowed || res.Reason != "ok" || allow.Calls != 1 || allow.LastReq.ReviewUid != "u1" {
		t.Fatalf("allow evaluator: res=%+v err=%v calls=%d", res, err, allow.Calls)
	}
	deny := NewDenyEvaluator("blocked")
	res, err = deny.Evaluate(ctx, ports.EvaluationRequest{})
	if err != nil || res.Allowed || res.Reason != "blocked" {
		t.Fatalf("deny evaluator: %+v %v", res, err)
	}
	slow := &FakeEvaluator{Delay: 10 * time.Millisecond, Result: ports.EvaluationResult{Allowed: true}}
	if res, err := slow.Evaluate(ctx, ports.EvaluationRequest{}); err != nil || !res.Allowed {
		t.Fatalf("delayed evaluator: %+v %v", res, err)
	}
	// Delay honours context cancellation.
	cctx, cancel := context.WithTimeout(ctx, 5*time.Millisecond)
	defer cancel()
	verySlow := &FakeEvaluator{Delay: 500 * time.Millisecond}
	if _, err := verySlow.Evaluate(cctx, ports.EvaluationRequest{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
	// Block channel honours context cancellation.
	block := make(chan struct{})
	blocked := &FakeEvaluator{Block: block}
	if _, err := blocked.Evaluate(cctx, ports.EvaluationRequest{}); err == nil {
		t.Fatal("blocked evaluator must respect context")
	}
	// Error return path.
	failing := &FakeEvaluator{Err: errors.New("boom")}
	if _, err := failing.Evaluate(ctx, ports.EvaluationRequest{}); err == nil || err.Error() != "boom" {
		t.Fatalf("expected error, got %v", err)
	}
	// Panic path.
	panicking := &FakeEvaluator{Panic: true}
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("FakeEvaluator.Panic must panic")
			}
		}()
		_, _ = panicking.Evaluate(ctx, ports.EvaluationRequest{})
	}()
}

func TestFakeAuditStoreBehaviours(t *testing.T) {
	ctx := context.Background()
	store := &FakeAuditStore{}
	receipt, err := store.Append(ctx, ports.AuditEntry{DecisionId: "d-1"})
	if err != nil || receipt.SegmentSequence != 1 {
		t.Fatalf("append: %+v %v", receipt, err)
	}
	if _, err := store.Append(ctx, ports.AuditEntry{DecisionId: "d-2"}); err != nil {
		t.Fatalf("append 2: %v", err)
	}
	if len(store.Recorded()) != 2 {
		t.Fatalf("expected 2 recorded, got %d", len(store.Recorded()))
	}
	// Recorded returns a copy.
	recs := store.Recorded()
	recs[0].DecisionId = "mutated"
	if store.Recorded()[0].DecisionId != "d-1" {
		t.Fatal("Recorded must return a copy")
	}
	if err := store.Verify(ctx); err != nil {
		t.Fatalf("fake verify: %v", err)
	}
	// FailOnce fails the first append then recovers.
	failOnce := &FakeAuditStore{FailErr: errors.New("transient"), FailOnce: true}
	if _, err := failOnce.Append(ctx, ports.AuditEntry{DecisionId: "x"}); err == nil {
		t.Fatal("first append must fail")
	}
	if _, err := failOnce.Append(ctx, ports.AuditEntry{DecisionId: "x"}); err != nil {
		t.Fatalf("second append should succeed after FailOnce: %v", err)
	}
	// Delayed append honours context.
	slow := &FakeAuditStore{Delay: 500 * time.Millisecond}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Millisecond)
	defer cancel()
	if _, err := slow.Append(cctx, ports.AuditEntry{DecisionId: "slow"}); err == nil {
		t.Fatal("delayed append must respect context deadline")
	}
	// Delayed append without cancellation succeeds.
	ok := &FakeAuditStore{Delay: 2 * time.Millisecond}
	if _, err := ok.Append(ctx, ports.AuditEntry{DecisionId: "ok"}); err != nil {
		t.Fatalf("delayed append: %v", err)
	}
}

func TestFakeRecorderHelpers(t *testing.T) {
	rec, events := FakeRecorder()
	if rec == nil || events == nil {
		t.Fatal("FakeRecorder returned nil")
	}
	rec.Eventf(&v1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "c"}}, "Normal", "Ready", "message %s", "one")
	rec.Eventf(&v1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "c"}}, "Warning", "Failed", "message two")
	drained := DrainEvents(events)
	if len(drained) != 2 {
		t.Fatalf("expected 2 events, got %v", drained)
	}
	if len(DrainEvents(events)) != 0 {
		t.Fatal("draining twice should return empty")
	}
	if HasEvent(events)("anything") {
		t.Fatal("nothing should be buffered after draining")
	}
	rec.Eventf(&v1alpha1.ManagedCluster{}, "Normal", "Ready", "message three")
	has := HasEvent(events)
	if !has("message three") || !has("Ready") || has("missing") {
		t.Fatal("HasEvent lookup failed")
	}
}
