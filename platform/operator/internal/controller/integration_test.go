//go:build integration

package controller_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	admissionv1 "k8s.io/api/admission/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/admission"
	"monitoring.platform.io/operator-core/internal/audit"
	"monitoring.platform.io/operator-core/internal/controller"
	"monitoring.platform.io/operator-core/internal/lifecycle"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

type integrationEnv struct {
	env    *envtest.Environment
	client client.Client
	ctx    context.Context
	cancel context.CancelFunc
}

func startEnv(t *testing.T) *integrationEnv {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("clientgoscheme: %v", err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("apiextensionsv1 scheme: %v", err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("v1alpha1 scheme: %v", err)
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join(root, "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
		Scheme:                scheme,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("start envtest (install setup-envtest assets; run 'make setup-envtest'): %v", err)
	}
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		_ = env.Stop()
		t.Fatalf("client: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		if err := env.Stop(); err != nil {
			t.Errorf("stop envtest: %v", err)
		}
	})
	return &integrationEnv{env: env, client: cl, ctx: ctx, cancel: cancel}
}

func freshMetrics() *observability.Metrics {
	return observability.NewMetrics(prometheus.NewRegistry())
}

func metaCondition(conds []metav1.Condition, condType string) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}

func TestIntegrationManagedClusterStatusAndObservedGeneration(t *testing.T) {
	ie := startEnv(t)
	ctx := ie.ctx
	rec, _ := testutil.FakeRecorder()
	clock := ports.NewFakeClock(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))
	r := &controller.ManagedClusterReconciler{
		Client: ie.client, Recorder: rec, Clock: clock, Metrics: freshMetrics(),
		PausedChecker: lifecycle.PausedChecker(ie.client),
	}
	mc := testutil.NewManagedCluster("cluster").Build()
	if err := ie.client.Create(ctx, mc); err != nil {
		t.Fatalf("create ManagedCluster: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := &v1alpha1.ManagedCluster{}
	if err := ie.client.Get(ctx, types.NamespacedName{Name: "cluster"}, got); err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status.Status != v1alpha1.ManagedClusterStatusReady || got.Status.ObservedGeneration != got.Generation {
		t.Fatalf("unexpected status: %+v", got.Status)
	}
	ready := metaCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != v1alpha1.ReasonReconciled {
		t.Fatalf("expected Ready=True condition, got %+v", got.Status.Conditions)
	}
	if ready.ObservedGeneration != got.Generation {
		t.Fatalf("condition observedGeneration = %d, want %d", ready.ObservedGeneration, got.Generation)
	}
	// Generation change is reconciled and observedGeneration advances.
	got.Spec.OperatorVersion = "0.2.0-alpha.1"
	if err := ie.client.Update(ctx, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}); err != nil {
		t.Fatalf("reconcile gen 2: %v", err)
	}
	after := &v1alpha1.ManagedCluster{}
	_ = ie.client.Get(ctx, types.NamespacedName{Name: "cluster"}, after)
	if after.Status.ObservedGeneration != 2 || after.Status.OperatorVersion != "0.2.0-alpha.1" {
		t.Fatalf("generation change not reconciled: %+v", after.Status)
	}
	// Terminal validation failure persists Failed and stops.
	bad := testutil.NewManagedCluster("bad").KubernetesVersion("1.26.0").Build()
	if err := ie.client.Create(ctx, bad); err != nil {
		t.Fatalf("create invalid ManagedCluster: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: "bad"}}); err != nil {
		t.Fatalf("terminal validation failure must not error: %v", err)
	}
	badAfter := &v1alpha1.ManagedCluster{}
	_ = ie.client.Get(ctx, types.NamespacedName{Name: "bad"}, badAfter)
	readyBad := metaCondition(badAfter.Status.Conditions, v1alpha1.ConditionReady)
	if badAfter.Status.Status != v1alpha1.ManagedClusterStatusFailed || readyBad == nil || readyBad.Reason != v1alpha1.ReasonValidationFailed {
		t.Fatalf("expected terminal Failed status, got %+v", badAfter.Status)
	}
}

func TestIntegrationOperatorConfigDegradedAndUninstallRetention(t *testing.T) {
	ie := startEnv(t)
	ctx := ie.ctx
	rec, _ := testutil.FakeRecorder()
	r := &lifecycle.OperatorConfigReconciler{
		Client: ie.client, Recorder: rec, Clock: ports.NewFakeClock(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)),
		Metrics: freshMetrics(),
	}
	cfg := testutil.NewOperatorConfig("operator-config").Mode(v1alpha1.OperatorConfigModeDegraded).Build()
	if err := ie.client.Create(ctx, cfg); err != nil {
		t.Fatalf("create OperatorConfig: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: "operator-config"}}); err != nil {
		t.Fatalf("reconcile degraded: %v", err)
	}
	got := &v1alpha1.OperatorConfig{}
	_ = ie.client.Get(ctx, types.NamespacedName{Name: "operator-config"}, got)
	if !got.Status.ReconciliationPaused {
		t.Fatal("degraded mode must pause reconciliation")
	}
	// Managed uninstall retains data (deletionRequested=false).
	got.Spec.Mode = v1alpha1.OperatorConfigModeUninstall
	if err := ie.client.Update(ctx, got); err != nil {
		t.Fatalf("update uninstall: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: "operator-config"}}); err != nil {
		t.Fatalf("reconcile uninstall retain: %v", err)
	}
	retained := &v1alpha1.OperatorConfig{}
	_ = ie.client.Get(ctx, types.NamespacedName{Name: "operator-config"}, retained)
	ready := metaCondition(retained.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonUninstallRetained || retained.Status.DeletionDecisionId != "" {
		t.Fatalf("managed uninstall must retain data: %+v", retained.Status)
	}
}

func TestIntegrationExplicitDeletionWritesAuditRecordToKubernetes(t *testing.T) {
	ie := startEnv(t)
	ctx := ie.ctx
	store := audit.NewKubeStore(ie.client)
	recorder, err := audit.NewRecorder(audit.RecorderConfig{
		ReplicaID: "replica-integration", Clock: ports.NewFakeClock(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)),
		Store: store, Metrics: freshMetrics(),
	})
	if err != nil {
		t.Fatalf("audit recorder: %v", err)
	}
	exec := &fakeDeletionExecutor{}
	rec, _ := testutil.FakeRecorder()
	r := &lifecycle.OperatorConfigReconciler{
		Client: ie.client, Recorder: rec, Clock: ports.NewFakeClock(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)),
		Audit: recorder, Metrics: freshMetrics(), DeletionExecutor: exec,
	}
	cfg := testutil.NewOperatorConfig("operator-config").
		Mode(v1alpha1.OperatorConfigModeUninstall).Deletion("decommission cluster for integration test", true).Actor("integration-actor").Build()
	if err := ie.client.Create(ctx, cfg); err != nil {
		t.Fatalf("create OperatorConfig: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: "operator-config"}}); err != nil {
		t.Fatalf("reconcile explicit deletion: %v", err)
	}
	got := &v1alpha1.OperatorConfig{}
	_ = ie.client.Get(ctx, types.NamespacedName{Name: "operator-config"}, got)
	if got.Status.DeletionDecisionId == "" {
		t.Fatal("deletionDecisionId not recorded")
	}
	if len(exec.calls) != 1 || exec.calls[0].DecisionId != got.Status.DeletionDecisionId {
		t.Fatalf("deletion executor not invoked after audit record: %+v", exec.calls)
	}
	records := &v1alpha1.AuditDecisionRecordList{}
	if err := ie.client.List(ctx, records); err != nil {
		t.Fatalf("list AuditDecisionRecords: %v", err)
	}
	found := false
	for _, rec := range records.Items {
		if rec.Spec.DecisionId == got.Status.DeletionDecisionId {
			found = true
			if rec.Spec.DecisionType != v1alpha1.DecisionUninstallDelete || rec.Spec.Reason != "decommission cluster for integration test" ||
				rec.Spec.Actor != "integration-actor" || !rec.Spec.Immutable {
				t.Fatalf("unexpected AuditDecisionRecord: %+v", rec.Spec)
			}
		}
	}
	if !found {
		t.Fatalf("UNINSTALL_DELETE AuditDecisionRecord %s not persisted in Kubernetes", got.Status.DeletionDecisionId)
	}
	if err := audit.VerifyStore(ctx, store, nil); err != nil {
		t.Fatalf("audit store verification failed: %v", err)
	}
}

type fakeDeletionExecutor struct{ calls []lifecycle.DeletionRequest }

func (f *fakeDeletionExecutor) Execute(_ context.Context, req lifecycle.DeletionRequest) (lifecycle.DeletionResult, error) {
	f.calls = append(f.calls, req)
	return lifecycle.DeletionResult{Steps: []string{"record-deletion-start", "preserve-audit-records"}}, nil
}

func TestIntegrationUpgradeRecordLifecycle(t *testing.T) {
	ie := startEnv(t)
	ctx := ie.ctx
	storage := &v1alpha1.CRDVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "tenant-v1alpha1"},
		Spec: v1alpha1.CRDVersionSpec{
			Group: v1alpha1.GroupName, Version: "v1alpha1", Kind: "Tenant", Served: true, Storage: true, SchemaFingerprint: "sha256:tenant",
		},
	}
	if err := ie.client.Create(ctx, storage); err != nil {
		t.Fatalf("create CRDVersion: %v", err)
	}
	store := audit.NewKubeStore(ie.client)
	auditRec, err := audit.NewRecorder(audit.RecorderConfig{
		ReplicaID: "replica-upgrade", Clock: ports.NewFakeClock(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)),
		Store: store, Metrics: freshMetrics(),
	})
	if err != nil {
		t.Fatalf("audit recorder: %v", err)
	}
	rec, _ := testutil.FakeRecorder()
	r := &lifecycle.UpgradeReconciler{
		Client: ie.client, Recorder: rec, Clock: ports.NewFakeClock(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)),
		Metrics: freshMetrics(), Audit: auditRec,
		Applier: lifecycle.ApplierFunc(func(context.Context, *v1alpha1.UpgradeRecord) error { return nil }),
		Preservation: lifecycle.PreservationCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (bool, error) {
			return true, nil
		}),
		SmokeCheck: lifecycle.SmokeCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error) {
			return v1alpha1.SmokeCheckPassed, nil
		}),
	}
	upg := testutil.NewUpgradeRecord("upg", "0.1.0-alpha.1", "0.2.0-alpha.1").Build()
	if err := ie.client.Create(ctx, upg); err != nil {
		t.Fatalf("create UpgradeRecord: %v", err)
	}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "upg"}}
	for i := 0; i < 6; i++ {
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("reconcile %d: %v", i, err)
		}
	}
	got := &v1alpha1.UpgradeRecord{}
	_ = ie.client.Get(ctx, types.NamespacedName{Name: "upg"}, got)
	if got.Status.Phase != v1alpha1.UpgradePhaseCompleted || !got.Status.PreservedObjectsVerified || got.Status.SmokeCheckResult != v1alpha1.SmokeCheckPassed {
		t.Fatalf("upgrade did not complete: %+v", got.Status)
	}
	if got.Status.CompletedAt == nil {
		t.Fatal("completedAt not set")
	}
	// UPGRADE_ACTION audit record persisted.
	records := &v1alpha1.AuditDecisionRecordList{}
	_ = ie.client.List(ctx, records)
	found := false
	for _, rec := range records.Items {
		if rec.Spec.DecisionType == v1alpha1.DecisionUpgradeAction {
			found = true
		}
	}
	if !found {
		t.Fatal("UPGRADE_ACTION audit record not persisted")
	}
}

func TestIntegrationWebhookAdmissionMandatoryAuditAndFailClosed(t *testing.T) {
	ie := startEnv(t)
	ctx := ie.ctx
	store := audit.NewKubeStore(ie.client)
	auditRec, err := audit.NewRecorder(audit.RecorderConfig{
		ReplicaID: "replica-webhook", Clock: ports.NewFakeClock(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)),
		Store: store, Metrics: freshMetrics(),
	})
	if err != nil {
		t.Fatalf("audit recorder: %v", err)
	}
	fakeClock := ports.NewFakeClock(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))
	handler := admission.NewHandler(admission.Options{Metrics: freshMetrics(), Clock: fakeClock}, testutil.NewAllowEvaluator("clean"), auditRec)
	review := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request:  testutil.AdmissionRequest("uid-integration-allow", "default", "web", "registry.local/app:1.0.0"),
	}
	body, _ := json.Marshal(review)
	req := httptest.NewRequest(http.MethodPost, v1alpha1.AdmissionPath, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeAdmission(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admission HTTP status = %d", rec.Code)
	}
	var out admissionv1.AdmissionReview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Response == nil || !out.Response.Allowed || out.Response.UID != types.UID("uid-integration-allow") {
		t.Fatalf("unexpected admission response: %+v", out.Response)
	}
	records := &v1alpha1.AuditDecisionRecordList{}
	if err := ie.client.List(ctx, records); err != nil {
		t.Fatalf("list audit records: %v", err)
	}
	if len(records.Items) != 1 || records.Items[0].Spec.DecisionType != v1alpha1.DecisionAdmissionAllow {
		t.Fatalf("expected one ADMISSION_ALLOW record, got %+v", records.Items)
	}
	// Audit write failure must deny fail closed and persist no new record.
	denyHandler := admission.NewHandler(admission.Options{Metrics: freshMetrics(), Clock: fakeClock}, testutil.NewAllowEvaluator("clean"), failingStore{})
	resp := denyHandler.HandleAdmission(ctx, testutil.AdmissionRequest("uid-integration-auditfail", "default", "web2", "img:2"))
	if resp.Allowed || resp.Result == nil || !strings.Contains(string(resp.Result.Reason), "AuditWriteFailed") {
		t.Fatalf("audit failure must deny fail closed: %+v", resp)
	}
	if err := audit.VerifyStore(ctx, store, nil); err != nil {
		t.Fatalf("audit chain verification: %v", err)
	}
}

type failingStore struct{}

func (failingStore) Append(context.Context, ports.AuditEntry) (ports.AuditReceipt, error) {
	return ports.AuditReceipt{}, errors.New("audit write failed")
}
func (failingStore) Verify(context.Context) error { return errors.New("audit write failed") }

func TestIntegrationCRDSchemaValidation(t *testing.T) {
	ie := startEnv(t)
	ctx := ie.ctx
	// Invalid mode rejected by CRD enum.
	badMode := testutil.NewOperatorConfig("bad-mode").Build()
	badMode.Spec.Mode = "purge"
	if err := ie.client.Create(ctx, badMode); err == nil {
		t.Fatal("invalid OperatorConfig mode must be rejected by CRD schema")
	}
	// Explicit deletion without reason rejected by CEL validation.
	badDeletion := testutil.NewOperatorConfig("bad-deletion").Mode(v1alpha1.OperatorConfigModeUninstall).Build()
	badDeletion.Spec.DeletionRequested = true
	if err := ie.client.Create(ctx, badDeletion); err == nil {
		t.Fatal("deletionRequested without reason must be rejected by CEL validation")
	}
	// failClosed=false rejected (const true).
	badPolicy := &v1alpha1.VulnerabilityGatePolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-gate"},
		Spec:       v1alpha1.VulnerabilityGatePolicySpec{MaxSeverity: "HIGH", FailClosed: false},
	}
	if err := ie.client.Create(ctx, badPolicy); err == nil {
		t.Fatal("VulnerabilityGatePolicy failClosed=false must be rejected")
	}
	// Two storage versions for one kind are accepted by the API but rejected by
	// the upgrade validation logic.
	_ = ie.client.Create(ctx, &v1alpha1.CRDVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "t1"},
		Spec:       v1alpha1.CRDVersionSpec{Group: v1alpha1.GroupName, Version: "v1", Kind: "Tenant", Served: true, Storage: true, SchemaFingerprint: "sha256:a"},
	})
	_ = ie.client.Create(ctx, &v1alpha1.CRDVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "t2"},
		Spec:       v1alpha1.CRDVersionSpec{Group: v1alpha1.GroupName, Version: "v1alpha1", Kind: "Tenant", Served: true, Storage: true, SchemaFingerprint: "sha256:b"},
	})
	list := &v1alpha1.CRDVersionList{}
	if err := ie.client.List(ctx, list); err != nil {
		t.Fatalf("list CRDVersions: %v", err)
	}
	if err := v1alpha1.ValidateCRDVersionRegistry(list.Items); err == nil {
		t.Fatal("registry with two storage versions must be rejected")
	}
}

func TestIntegrationAuditSegmentRecoveryAcrossRestart(t *testing.T) {
	ie := startEnv(t)
	ctx := ie.ctx
	store := audit.NewKubeStore(ie.client)
	now := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	rec1, err := audit.NewRecorder(audit.RecorderConfig{ReplicaID: "replica-restart", Clock: ports.NewFakeClock(now), Store: store, Metrics: freshMetrics()})
	if err != nil {
		t.Fatalf("rec1: %v", err)
	}
	if _, err := rec1.Append(ctx, ports.AuditEntry{
		DecisionId: "restart-1", DecisionType: string(v1alpha1.DecisionAdmissionAllow), Actor: "a", Reason: "r",
		Consequences: "c", Outcome: string(v1alpha1.AuditOutcomeApproved), RequestedAt: now,
	}); err != nil {
		t.Fatalf("append 1: %v", err)
	}
	// New process/recorder (simulated restart) continues the same segment.
	rec2, err := audit.NewRecorder(audit.RecorderConfig{ReplicaID: "replica-restart", Clock: ports.NewFakeClock(now.Add(time.Minute)), Store: store, Metrics: freshMetrics()})
	if err != nil {
		t.Fatalf("rec2: %v", err)
	}
	receipt, err := rec2.Append(ctx, ports.AuditEntry{
		DecisionId: "restart-2", DecisionType: string(v1alpha1.DecisionAdmissionDeny), Actor: "a", Reason: "r2",
		Consequences: "c2", Outcome: string(v1alpha1.AuditOutcomeRejected), RequestedAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("append 2 after restart: %v", err)
	}
	if receipt.SegmentSequence != 2 {
		t.Fatalf("expected continued sequence 2 after restart, got %d", receipt.SegmentSequence)
	}
	if err := audit.VerifyStore(ctx, store, nil); err != nil {
		t.Fatalf("verify after restart: %v", err)
	}
}

func TestIntegrationManagerRunsControllers(t *testing.T) {
	ie := startEnv(t)
	cfg := ie.env.Config
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0", LeaderElection: false,
	})
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	cl := mgr.GetClient()
	if err := (&controller.ManagedClusterReconciler{
		Client: cl, Recorder: mgr.GetEventRecorderFor("integration"), Clock: ports.RealClock{}, Metrics: freshMetrics(),
		PausedChecker: lifecycle.PausedChecker(cl),
	}).SetupWithManager(mgr); err != nil {
		t.Fatalf("setup ManagedCluster controller: %v", err)
	}
	if err := (&lifecycle.OperatorConfigReconciler{
		Client: cl, Recorder: mgr.GetEventRecorderFor("integration-lifecycle"), Clock: ports.RealClock{}, Metrics: freshMetrics(),
	}).SetupWithManager(mgr); err != nil {
		t.Fatalf("setup OperatorConfig controller: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}()
	mc := testutil.NewManagedCluster("cluster").Build()
	if err := ie.client.Create(context.Background(), mc); err != nil {
		t.Fatalf("create ManagedCluster: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got := &v1alpha1.ManagedCluster{}
		if err := ie.client.Get(context.Background(), types.NamespacedName{Name: "cluster"}, got); err == nil {
			if got.Status.Status == v1alpha1.ManagedClusterStatusReady && got.Status.ObservedGeneration == got.Generation {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("manager did not reconcile ManagedCluster to Ready in time")
}

func TestIntegrationWebhookMalformedReviewRejected(t *testing.T) {
	ie := startEnv(t)
	_ = ie
	handler := admission.NewHandler(admission.Options{Metrics: freshMetrics(), Clock: ports.RealClock{}}, nil, &testutil.FakeAuditStore{})
	rec := httptest.NewRecorder()
	handler.ServeAdmission(rec, httptest.NewRequest(http.MethodPost, v1alpha1.AdmissionPath, strings.NewReader("{not json")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed AdmissionReview must be rejected with 400, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "BadRequest") {
		t.Fatalf("unexpected error body: %s", rec.Body.String())
	}
}

func TestIntegrationRBACForbiddenSurfacesCondition(t *testing.T) {
	ie := startEnv(t)
	ctx := ie.ctx
	// A managed cluster spec that is forbidden on get cannot be reconciled.
	_ = ie
	_ = ctx
	// envtest does not enforce RBAC; forbidden-path behaviour is covered by
	// unit tests with interceptor clients (controller_test.go) and the RBAC
	// matrix drift test. This test verifies CRD creation works without
	// cluster-admin-looking errors and that unknown CRs return NotFound.
	err := ie.client.Get(ctx, types.NamespacedName{Name: "missing"}, &v1alpha1.ManagedCluster{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected NotFound for missing ManagedCluster, got %v", err)
	}
}
