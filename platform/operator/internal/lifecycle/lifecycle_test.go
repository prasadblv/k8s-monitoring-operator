package lifecycle

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/audit"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func freshLifecycleMetrics() *observability.Metrics {
	return observability.NewMetrics(prometheus.NewRegistry())
}

func lifecycleClient(objs ...client.Object) client.Client {
	return fake.NewClientBuilder().
		WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.OperatorConfig{}, &v1alpha1.UpgradeRecord{}, &v1alpha1.CRDVersion{}, &v1alpha1.ManagedCluster{}).
		WithObjects(objs...).
		Build()
}

type recordingExecutor struct {
	calls   []DeletionRequest
	err     error
	steps   []string
	onStart func()
}

func (e *recordingExecutor) Execute(_ context.Context, req DeletionRequest) (DeletionResult, error) {
	e.calls = append(e.calls, req)
	if e.onStart != nil {
		e.onStart()
	}
	if e.err != nil {
		return DeletionResult{Steps: e.steps}, e.err
	}
	return DeletionResult{Steps: append([]string{"record-deletion-start"}, e.steps...)}, nil
}

func requestFor(name string) ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Name: name}}
}

func findMetaCondition(conds []metav1.Condition, condType string) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}

func getOperatorConfig(t *testing.T, cl client.Client, name string) *v1alpha1.OperatorConfig {
	t.Helper()
	cfg := &v1alpha1.OperatorConfig{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: name}, cfg); err != nil {
		t.Fatalf("get OperatorConfig: %v", err)
	}
	return cfg
}

func newOperatorConfigReconciler(cl client.Client, audit ports.AuditStore, exec DeletionExecutor, clock ports.Clock) (*OperatorConfigReconciler, chan string, *observability.Metrics) {
	rec, events := testutil.FakeRecorder()
	metrics := freshLifecycleMetrics()
	return &OperatorConfigReconciler{
		Client:           cl,
		Recorder:         rec,
		Clock:            clock,
		Audit:            audit,
		Metrics:          metrics,
		DeletionExecutor: exec,
	}, events, metrics
}

func TestOperatorConfigNormalMode(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").Build()
	cl := lifecycleClient(cfg)
	audit := &testutil.FakeAuditStore{}
	r, events, metrics := newOperatorConfigReconciler(cl, audit, nil, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := getOperatorConfig(t, cl, "operator-config")
	if got.Status.ObservedGeneration != got.Generation {
		t.Fatalf("observedGeneration not updated: %d", got.Status.ObservedGeneration)
	}
	if got.Status.ReconciliationPaused {
		t.Fatal("normal mode must not pause reconciliation")
	}
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != v1alpha1.ReasonReconciled {
		t.Fatalf("expected Ready=True Reconciled, got %+v", got.Status.Conditions)
	}
	if len(audit.Recorded()) != 0 {
		t.Fatalf("normal mode must not create audit records, got %d", len(audit.Recorded()))
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "Ready") {
		t.Fatal("expected Ready event for normal mode")
	}
	if v, _ := metricValue(metrics.OperatorReady); v != 1 {
		t.Fatalf("expected operator_ready=1, got %v", v)
	}
}

func metricValue(m interface{ Write(*dto.Metric) error }) (float64, error) {
	d := &dto.Metric{}
	if err := m.Write(d); err != nil {
		return 0, err
	}
	if d.Counter != nil {
		return d.Counter.GetValue(), nil
	}
	if d.Gauge != nil {
		return d.Gauge.GetValue(), nil
	}
	return 0, nil
}

func newAuditMemoryStore() *audit.MemoryStore { return audit.NewMemoryStore() }

func newAuditRecorder(replicaID string, store audit.Store) (*audit.Recorder, error) {
	return audit.NewRecorder(audit.RecorderConfig{
		ReplicaID: replicaID,
		Clock:     ports.NewFakeClock(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)),
		Store:     store,
		Metrics:   observability.NewMetrics(prometheus.NewRegistry()),
	})
}

func TestOperatorConfigDegradedModeAndResume(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").Mode(v1alpha1.OperatorConfigModeDegraded).Actor("alice").Build()
	cl := lifecycleClient(cfg)
	audit := &testutil.FakeAuditStore{}
	clock := ports.NewFakeClock(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	r, events, metrics := newOperatorConfigReconciler(cl, audit, nil, clock)
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("reconcile degraded: %v", err)
	}
	got := getOperatorConfig(t, cl, "operator-config")
	if !got.Status.ReconciliationPaused {
		t.Fatal("degraded mode must set reconciliationPaused=true")
	}
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != v1alpha1.ReasonDegradedMode {
		t.Fatalf("expected Ready=False DegradedMode, got %+v", got.Status.Conditions)
	}
	degraded := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionDegraded)
	if degraded == nil || degraded.Status != metav1.ConditionTrue {
		t.Fatalf("expected Degraded=True condition, got %+v", got.Status.Conditions)
	}
	entries := audit.Recorded()
	if len(entries) != 1 || entries[0].DecisionType != string(v1alpha1.DecisionDegradedMode) {
		t.Fatalf("expected one DEGRADED_MODE audit record, got %+v", entries)
	}
	if entries[0].Actor != "alice" || entries[0].Outcome != string(v1alpha1.AuditOutcomeRecorded) {
		t.Fatalf("unexpected degraded audit record: %+v", entries[0])
	}
	evts := strings.Join(testutil.DrainEvents(events), "\n")
	if !strings.Contains(evts, "DegradedMode") {
		t.Fatalf("expected DegradedMode event, got %q", evts)
	}
	if v, _ := metricValue(metrics.OperatorReady); v != 0 {
		t.Fatalf("expected operator_ready=0 in degraded mode, got %v", v)
	}
	// Resume: switch back to normal with a new generation.
	got.Spec.Mode = v1alpha1.OperatorConfigModeNormal
	got.Generation = 2
	if err := cl.Update(context.Background(), got); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("reconcile resume: %v", err)
	}
	resumed := getOperatorConfig(t, cl, "operator-config")
	if resumed.Status.ReconciliationPaused {
		t.Fatal("resumed normal mode must clear reconciliationPaused")
	}
	ready = findMetaCondition(resumed.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("expected Ready=True after resume, got %+v", resumed.Status.Conditions)
	}
	if findMetaCondition(resumed.Status.Conditions, v1alpha1.ConditionDegraded) != nil {
		t.Fatalf("Degraded condition must be cleared on resume: %+v", resumed.Status.Conditions)
	}
	if resumed.Status.ObservedGeneration != 2 {
		t.Fatalf("observedGeneration should be 2, got %d", resumed.Status.ObservedGeneration)
	}
}

func TestOperatorConfigDegradedModeIdempotentAcrossReconcilesWithAdvancingClock(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").Mode(v1alpha1.OperatorConfigModeDegraded).Actor("alice").Build()
	cl := lifecycleClient(cfg)
	store := newAuditMemoryStore()
	auditRec, err := newAuditRecorder("replica-degraded", store)
	if err != nil {
		t.Fatalf("audit recorder: %v", err)
	}
	clock := ports.NewFakeClock(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	r, events, _ := newOperatorConfigReconciler(cl, auditRec, nil, clock)
	ctx := context.Background()
	if _, err := r.Reconcile(ctx, requestFor("operator-config")); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	clock.Advance(15 * time.Minute)
	if _, err := r.Reconcile(ctx, requestFor("operator-config")); err != nil {
		t.Fatalf("second reconcile must be idempotent: %v", err)
	}
	entries, err := store.List(ctx, "replica-degraded")
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected exactly one DEGRADED_MODE audit record across reconciles, got %d err=%v", len(entries), err)
	}
	got := getOperatorConfig(t, cl, "operator-config")
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonDegradedMode || ready.Status != metav1.ConditionFalse {
		t.Fatalf("second reconcile must not flip to AuditWriteFailed: %+v", got.Status.Conditions)
	}
	if evts := strings.Join(testutil.DrainEvents(events), "\n"); strings.Contains(evts, "AuditWriteFailed") {
		t.Fatalf("idempotent degraded reconcile must not emit AuditWriteFailed: %q", evts)
	}
}

func TestOperatorConfigDegradedAuditFailureDoesNotBlock(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").Mode(v1alpha1.OperatorConfigModeDegraded).Build()
	cl := lifecycleClient(cfg)
	audit := &testutil.FakeAuditStore{FailErr: errors.New("audit down")}
	r, events, _ := newOperatorConfigReconciler(cl, audit, nil, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("degraded mode must remain safe even if audit write fails: %v", err)
	}
	got := getOperatorConfig(t, cl, "operator-config")
	if !got.Status.ReconciliationPaused {
		t.Fatal("degraded mode must still pause reconciliation")
	}
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonAuditWriteFailed {
		t.Fatalf("expected AuditWriteFailed condition, got %+v", got.Status.Conditions)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "AuditWriteFailed") {
		t.Fatal("expected AuditWriteFailed event")
	}
}

func TestOperatorConfigUninstallRetain(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").Mode(v1alpha1.OperatorConfigModeUninstall).Build()
	cl := lifecycleClient(cfg)
	audit := &testutil.FakeAuditStore{}
	exec := &recordingExecutor{}
	r, events, _ := newOperatorConfigReconciler(cl, audit, exec, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := getOperatorConfig(t, cl, "operator-config")
	if !got.Status.ReconciliationPaused {
		t.Fatal("uninstall mode must pause reconciliation")
	}
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonUninstallRetained || !strings.Contains(ready.Message, "retained") {
		t.Fatalf("expected UninstallRetained condition, got %+v", got.Status.Conditions)
	}
	if len(audit.Recorded()) != 0 {
		t.Fatal("managed uninstall without deletion must not create audit records")
	}
	if len(exec.calls) != 0 {
		t.Fatal("managed uninstall must not execute deletion")
	}
	if got.Status.DeletionDecisionId != "" {
		t.Fatal("managed uninstall must not set deletionDecisionId")
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "UninstallRetained") {
		t.Fatal("expected UninstallRetained event")
	}
}

func TestOperatorConfigExplicitDeletionInvalidIsRefused(t *testing.T) {
	tests := []struct {
		name string
		cfg  *v1alpha1.OperatorConfig
	}{
		{"missing reason", testutil.NewOperatorConfig("operator-config").Mode(v1alpha1.OperatorConfigModeUninstall).Deletion("", true).Build()},
		{"missing consequences ack", testutil.NewOperatorConfig("operator-config").Mode(v1alpha1.OperatorConfigModeUninstall).Deletion("decommission", false).Build()},
		{"deletion requested outside uninstall", func() *v1alpha1.OperatorConfig {
			c := testutil.NewOperatorConfig("operator-config").Build()
			c.Spec.DeletionRequested = true
			c.Spec.DeletionReason = "r"
			c.Spec.DeletionConsequencesAcknowledged = true
			return c
		}()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cl := lifecycleClient(tt.cfg)
			audit := &testutil.FakeAuditStore{}
			exec := &recordingExecutor{}
			r, events, _ := newOperatorConfigReconciler(cl, audit, exec, ports.NewFakeClock(time.Now()))
			if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
				t.Fatalf("refused deletion must not return transient error: %v", err)
			}
			got := getOperatorConfig(t, cl, "operator-config")
			ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
			if ready == nil || ready.Reason != v1alpha1.ReasonDeletionRejected {
				t.Fatalf("expected DeletionRejected condition, got %+v", got.Status.Conditions)
			}
			if len(audit.Recorded()) != 0 {
				t.Fatalf("refused deletion must not create an audit record, got %d", len(audit.Recorded()))
			}
			if got.Status.DeletionDecisionId != "" {
				t.Fatal("refused deletion must not set deletionDecisionId")
			}
			if len(exec.calls) != 0 {
				t.Fatal("refused deletion must not execute deletion")
			}
			if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "DeletionRejected") {
				t.Fatal("expected DeletionRejected event")
			}
		})
	}
}

func TestOperatorConfigExplicitDeletionWritesAuditBeforeDelete(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").
		Mode(v1alpha1.OperatorConfigModeUninstall).
		Deletion("decommission cluster", true).
		DecisionID("del-custom-1").
		Actor("operator@example.com").
		Build()
	cl := lifecycleClient(cfg)
	audit := &testutil.FakeAuditStore{}
	exec := &recordingExecutor{steps: []string{"remove-tenant-data", "preserve-audit-records"}}
	auditCountAtExec := -1
	exec.onStart = func() { auditCountAtExec = len(audit.Recorded()) }
	clock := ports.NewFakeClock(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	r, events, _ := newOperatorConfigReconciler(cl, audit, exec, clock)
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	entries := audit.Recorded()
	if len(entries) != 1 {
		t.Fatalf("expected one UNINSTALL_DELETE audit record, got %d", len(entries))
	}
	e := entries[0]
	if e.DecisionType != string(v1alpha1.DecisionUninstallDelete) || e.DecisionId != "del-custom-1" ||
		e.Reason != "decommission cluster" || e.Actor != "operator@example.com" ||
		e.Outcome != string(v1alpha1.AuditOutcomeApproved) || !strings.Contains(e.Consequences, "acknowledged") {
		t.Fatalf("unexpected audit record: %+v", e)
	}
	if auditCountAtExec != 1 {
		t.Fatalf("audit record must be persisted BEFORE deletion executes, count=%d", auditCountAtExec)
	}
	if len(exec.calls) != 1 || exec.calls[0].DecisionId != "del-custom-1" || exec.calls[0].Reason != "decommission cluster" {
		t.Fatalf("executor received unexpected request: %+v", exec.calls)
	}
	got := getOperatorConfig(t, cl, "operator-config")
	if got.Status.DeletionDecisionId != "del-custom-1" {
		t.Fatalf("status.deletionDecisionId = %q, want del-custom-1", got.Status.DeletionDecisionId)
	}
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonDeletionCompleted {
		t.Fatalf("expected DeletionCompleted condition, got %+v", got.Status.Conditions)
	}
	evts := strings.Join(testutil.DrainEvents(events), "\n")
	if !strings.Contains(evts, "DeletionRecorded") || !strings.Contains(evts, "DeletionCompleted") {
		t.Fatalf("expected DeletionRecorded and DeletionCompleted events, got %q", evts)
	}
}

func TestOperatorConfigExplicitDeletionAuditFailureBlocksDeletion(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").
		Mode(v1alpha1.OperatorConfigModeUninstall).
		Deletion("decommission", true).
		Build()
	cl := lifecycleClient(cfg)
	audit := &testutil.FakeAuditStore{FailErr: errors.New("audit store down")}
	exec := &recordingExecutor{}
	r, events, _ := newOperatorConfigReconciler(cl, audit, exec, ports.NewFakeClock(time.Now()))
	_, err := r.Reconcile(context.Background(), requestFor("operator-config"))
	if err == nil || !strings.Contains(err.Error(), "audit record") {
		t.Fatalf("audit failure must return retryable error, got %v", err)
	}
	if len(exec.calls) != 0 {
		t.Fatal("deletion must not proceed when the audit record cannot be written")
	}
	got := getOperatorConfig(t, cl, "operator-config")
	if got.Status.DeletionDecisionId != "" {
		t.Fatal("deletionDecisionId must not be set when audit write fails")
	}
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonAuditWriteFailed || !strings.Contains(ready.Message, "no data was deleted") {
		t.Fatalf("expected AuditWriteFailed condition, got %+v", got.Status.Conditions)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "AuditWriteFailed") {
		t.Fatal("expected AuditWriteFailed event")
	}
	// Recovery: audit store back -> deletion proceeds.
	audit.FailErr = nil
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("reconcile after audit recovery: %v", err)
	}
	if len(exec.calls) != 1 {
		t.Fatal("deletion should proceed after audit recovery")
	}
	if got := getOperatorConfig(t, cl, "operator-config"); got.Status.DeletionDecisionId == "" {
		t.Fatal("deletionDecisionId must be set after recovery")
	}
}

func TestOperatorConfigExplicitDeletionExecutorFailureStops(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").
		Mode(v1alpha1.OperatorConfigModeUninstall).
		Deletion("decommission", true).
		Build()
	cl := lifecycleClient(cfg)
	audit := &testutil.FakeAuditStore{}
	exec := &recordingExecutor{err: errors.New("step remove-tenant-data failed: pvc in use"), steps: []string{"remove-tenant-data"}}
	r, events, _ := newOperatorConfigReconciler(cl, audit, exec, ports.NewFakeClock(time.Now()))
	_, err := r.Reconcile(context.Background(), requestFor("operator-config"))
	if err == nil {
		t.Fatal("deletion step failure must return error")
	}
	got := getOperatorConfig(t, cl, "operator-config")
	if got.Status.DeletionDecisionId == "" {
		t.Fatal("audit record id must remain recorded even when deletion fails")
	}
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonDeletionFailed || !strings.Contains(ready.Message, "audit record") {
		t.Fatalf("expected DeletionFailed condition, got %+v", got.Status.Conditions)
	}
	if len(audit.Recorded()) != 1 {
		t.Fatalf("audit record must be retained on failure, got %d", len(audit.Recorded()))
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "DeletionFailed") {
		t.Fatal("expected DeletionFailed event")
	}
}

func TestOperatorConfigInvalidMode(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").Mode("bogus").Build()
	cl := lifecycleClient(cfg)
	r, events, _ := newOperatorConfigReconciler(cl, &testutil.FakeAuditStore{}, nil, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("invalid mode is terminal, not error: %v", err)
	}
	got := getOperatorConfig(t, cl, "operator-config")
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonValidationFailed {
		t.Fatalf("expected ValidationFailed condition, got %+v", got.Status.Conditions)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "ValidationFailed") {
		t.Fatal("expected ValidationFailed event")
	}
}

func TestOperatorConfigNotFoundAndGetError(t *testing.T) {
	cl := lifecycleClient()
	r, _, _ := newOperatorConfigReconciler(cl, &testutil.FakeAuditStore{}, nil, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("missing")); err != nil {
		t.Fatalf("not found must be ignored: %v", err)
	}
	failing := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build(), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("apiserver down")
		},
	})
	r2, _, _ := newOperatorConfigReconciler(failing, &testutil.FakeAuditStore{}, nil, ports.NewFakeClock(time.Now()))
	if _, err := r2.Reconcile(context.Background(), requestFor("cfg")); err == nil || !strings.Contains(err.Error(), "get OperatorConfig") {
		t.Fatalf("expected wrapped get error, got %v", err)
	}
}

func TestStepwiseDeletionExecutorOrderAndFailure(t *testing.T) {
	var order []string
	ex := &StepwiseExecutor{Steps: []DeletionStep{
		{Name: "first", Run: func(context.Context, DeletionRequest) error { order = append(order, "first"); return nil }},
		{Name: "second", Run: func(context.Context, DeletionRequest) error {
			order = append(order, "second")
			return errors.New("boom")
		}},
		{Name: "third", Run: func(context.Context, DeletionRequest) error { order = append(order, "third"); return nil }},
	}}
	res, err := ex.Execute(context.Background(), DeletionRequest{DecisionId: "d"})
	if err == nil || !strings.Contains(err.Error(), "second") {
		t.Fatalf("expected error naming failed step, got %v", err)
	}
	if len(res.Steps) != 1 || res.Steps[0] != "first" {
		t.Fatalf("partial steps = %v, want [first]", res.Steps)
	}
	if strings.Join(order, ",") != "first,second" {
		t.Fatalf("execution must stop at failed step, order=%v", order)
	}
	defaultSteps := DefaultDeletionSteps(nil)
	if len(defaultSteps) < 2 || defaultSteps[0].Name != "record-deletion-start" || defaultSteps[len(defaultSteps)-1].Name != "preserve-audit-records" {
		t.Fatalf("unexpected default deletion steps: %+v", defaultSteps)
	}
	okEx := &StepwiseExecutor{Steps: DefaultDeletionSteps(nil)}
	okRes, err := okEx.Execute(context.Background(), DeletionRequest{})
	if err != nil || len(okRes.Steps) != 2 {
		t.Fatalf("default steps failed: %+v err=%v", okRes, err)
	}
}

func TestPausedChecker(t *testing.T) {
	ctx := context.Background()
	none := lifecycleClient()
	check := PausedChecker(none)
	paused, mode, err := check(ctx)
	if err != nil || paused || mode != "normal" {
		t.Fatalf("absent config must be not paused normal: paused=%v mode=%q err=%v", paused, mode, err)
	}
	degraded := testutil.NewOperatorConfig("operator-config").Mode(v1alpha1.OperatorConfigModeDegraded).Build()
	cl := lifecycleClient(degraded)
	check = PausedChecker(cl)
	paused, mode, err = check(ctx)
	if err != nil || !paused || mode != "degraded" {
		t.Fatalf("degraded config must report paused: paused=%v mode=%q err=%v", paused, mode, err)
	}
	uninstall := testutil.NewOperatorConfig("other").Mode(v1alpha1.OperatorConfigModeUninstall).Build()
	cl2 := lifecycleClient(uninstall)
	paused, mode, _ = PausedChecker(cl2)(ctx)
	if !paused || mode != "uninstall" {
		t.Fatalf("uninstall config must report paused: paused=%v mode=%q", paused, mode)
	}
	failing := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build(), interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("list failed")
		},
	})
	if _, _, err := PausedChecker(failing)(ctx); err == nil || !strings.Contains(err.Error(), "list OperatorConfig") {
		t.Fatalf("expected wrapped list error, got %v", err)
	}
}

func TestOperatorConfigExplicitDeletionWithRealRecorderIsIdempotent(t *testing.T) {
	cfg := testutil.NewOperatorConfig("operator-config").
		Mode(v1alpha1.OperatorConfigModeUninstall).
		Deletion("decommission", true).
		Build()
	cl := lifecycleClient(cfg)
	store := newAuditMemoryStore()
	auditRec, err := newAuditRecorder("replica-1", store)
	if err != nil {
		t.Fatalf("audit recorder: %v", err)
	}
	exec := &recordingExecutor{}
	clock := ports.NewFakeClock(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
	r, events, _ := newOperatorConfigReconciler(cl, auditRec, exec, clock)
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	testutil.DrainEvents(events)
	// A status-triggered reconcile later with a new clock reading must not
	// collide with the immutable audit record or report deletion blocked.
	clock.Advance(45 * time.Minute)
	if _, err := r.Reconcile(context.Background(), requestFor("operator-config")); err != nil {
		t.Fatalf("second reconcile must be idempotent: %v", err)
	}
	entries, err := store.List(context.Background(), "replica-1")
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected exactly one UNINSTALL_DELETE audit record across reconciles, got %d err=%v", len(entries), err)
	}
	if entries[0].DecisionType != string(v1alpha1.DecisionUninstallDelete) || entries[0].Reason != "decommission" || entries[0].Actor != DefaultDeletionActor {
		t.Fatalf("unexpected audit entry: %+v", entries[0])
	}
	if len(exec.calls) != 1 {
		t.Fatalf("completed deletion must not re-execute executor steps, calls=%d", len(exec.calls))
	}
	got := getOperatorConfig(t, cl, "operator-config")
	if got.Status.DeletionDecisionId != entries[0].DecisionId {
		t.Fatalf("status decision id %q != audit decision id %q", got.Status.DeletionDecisionId, entries[0].DecisionId)
	}
	ready := findMetaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonDeletionCompleted {
		t.Fatalf("second reconcile must keep DeletionCompleted, got %+v", got.Status.Conditions)
	}
	if evts := strings.Join(testutil.DrainEvents(events), "\n"); strings.Contains(evts, "AuditWriteFailed") || strings.Contains(evts, "blocked") {
		t.Fatalf("idempotent deletion reconcile must not report failure/blocked: %q", evts)
	}
}
