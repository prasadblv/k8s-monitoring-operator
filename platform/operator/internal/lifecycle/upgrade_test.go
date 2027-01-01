package lifecycle

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func findUpgradeCondition(conds []v1alpha1.OperatorCondition, condType string) *v1alpha1.OperatorCondition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}

func newUpgradeReconciler(cl client.Client, audit ports.AuditStore, clock ports.Clock) (*UpgradeReconciler, chan string) {
	rec, events := testutil.FakeRecorder()
	return &UpgradeReconciler{
		Client:   cl,
		Recorder: rec,
		Clock:    clock,
		Metrics:  freshLifecycleMetrics(),
		Audit:    audit,
		// Explicit test doubles; production wiring without hooks fails closed.
		Applier: ApplierFunc(func(context.Context, *v1alpha1.UpgradeRecord) error { return nil }),
		Preservation: PreservationCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (bool, error) {
			return true, nil
		}),
		SmokeCheck: SmokeCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error) {
			return v1alpha1.SmokeCheckPassed, nil
		}),
	}, events
}

func getUpgrade(t *testing.T, cl client.Client, name string) *v1alpha1.UpgradeRecord {
	t.Helper()
	rec := &v1alpha1.UpgradeRecord{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: name}, rec); err != nil {
		t.Fatalf("get UpgradeRecord: %v", err)
	}
	return rec
}

func TestUpgradeRecordHappyPath(t *testing.T) {
	rec := testutil.NewUpgradeRecord("upg", "0.1.0-alpha.1", "0.2.0-alpha.1").Build()
	cl := lifecycleClient(rec)
	audit := &testutil.FakeAuditStore{}
	clock := ports.NewFakeClock(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	r, events := newUpgradeReconciler(cl, audit, clock)
	ctx := context.Background()
	req := requestFor("upg")

	// Pending -> Validating
	res, err := r.Reconcile(ctx, req)
	if err != nil || !res.Requeue {
		t.Fatalf("pending transition: res=%v err=%v", res, err)
	}
	got := getUpgrade(t, cl, "upg")
	if got.Status.Phase != v1alpha1.UpgradePhaseValidating || got.Status.StartedAt.IsZero() {
		t.Fatalf("expected Validating with StartedAt, got %+v", got.Status)
	}
	// Validating -> Applying
	clock.Advance(time.Minute)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("validating transition: %v", err)
	}
	got = getUpgrade(t, cl, "upg")
	if got.Status.Phase != v1alpha1.UpgradePhaseApplying {
		t.Fatalf("expected Applying, got %s", got.Status.Phase)
	}
	// Applying -> SmokeCheck
	clock.Advance(time.Minute)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("applying transition: %v", err)
	}
	got = getUpgrade(t, cl, "upg")
	if got.Status.Phase != v1alpha1.UpgradePhaseSmokeCheck {
		t.Fatalf("expected SmokeCheck, got %s", got.Status.Phase)
	}
	// SmokeCheck -> Completed
	clock.Advance(time.Minute)
	res, err = r.Reconcile(ctx, req)
	if err != nil || res.Requeue {
		t.Fatalf("smoke check completion: res=%v err=%v", res, err)
	}
	got = getUpgrade(t, cl, "upg")
	if got.Status.Phase != v1alpha1.UpgradePhaseCompleted {
		t.Fatalf("expected Completed, got %s", got.Status.Phase)
	}
	if !got.Status.PreservedObjectsVerified || got.Status.SmokeCheckResult != v1alpha1.SmokeCheckPassed {
		t.Fatalf("preservation/smoke fields not set: %+v", got.Status)
	}
	if got.Status.CompletedAt == nil || !got.Status.CompletedAt.Time.Equal(clock.Now()) {
		t.Fatalf("completedAt not set: %v", got.Status.CompletedAt)
	}
	ready := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != v1alpha1.ReasonUpgradeCompleted {
		t.Fatalf("expected Ready=True UpgradeCompleted, got %+v", got.Status.Conditions)
	}
	progressing := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionProgressing)
	if progressing == nil || progressing.Status != metav1.ConditionFalse {
		t.Fatalf("expected Progressing=False at completion, got %+v", got.Status.Conditions)
	}
	evts := strings.Join(testutil.DrainEvents(events), "\n")
	if !strings.Contains(evts, "UpgradeStarted") || !strings.Contains(evts, "UpgradeCompleted") {
		t.Fatalf("expected UpgradeStarted and UpgradeCompleted events, got %q", evts)
	}
	entries := audit.Recorded()
	if len(entries) != 1 || entries[0].DecisionType != string(v1alpha1.DecisionUpgradeAction) ||
		entries[0].Outcome != string(v1alpha1.AuditOutcomeApproved) || entries[0].PolicyId != "BR4.1" {
		t.Fatalf("expected UPGRADE_ACTION audit record, got %+v", entries)
	}
	// Terminal phase is a no-op.
	before := got.ResourceVersion
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("terminal reconcile: %v", err)
	}
	after := getUpgrade(t, cl, "upg")
	if after.ResourceVersion != before {
		t.Fatal("terminal UpgradeRecord must not be updated again")
	}
}

func TestUpgradeRecordValidationFailures(t *testing.T) {
	now := ports.NewFakeClock(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	tests := []struct {
		name       string
		from, to   string
		crds       []client.Object
		wantReason string
	}{
		{"to older than from", "1.2.0", "1.1.0", nil, "UpgradeFailed"},
		{"invalid from version", "not-semver", "1.1.0", nil, "InvalidUpgradeRecord"},
		{"invalid registry two storage versions", "0.1.0", "0.2.0", []client.Object{
			crdVersion("a", "Tenant", true, false, nil),
			crdVersion("b", "Tenant", true, false, nil),
		}, "UpgradeFailed"},
		{"deprecated version past window", "0.1.0", "0.2.0", []client.Object{
			crdVersion("a", "Tenant", true, true, timePtr(now.Now().Add(-time.Hour))),
		}, "UpgradeFailed"},
		{"deprecated version within window not served", "0.1.0", "0.2.0", []client.Object{
			crdVersion("a", "Tenant", false, true, timePtr(now.Now().Add(time.Hour))),
		}, "UpgradeFailed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := testutil.NewUpgradeRecord("upg", tt.from, tt.to).Build()
			objs := append([]client.Object{rec}, tt.crds...)
			cl := lifecycleClient(objs...)
			audit := &testutil.FakeAuditStore{}
			r, events := newUpgradeReconciler(cl, audit, now)
			ctx := context.Background()
			req := requestFor("upg")
			// Start (pending -> validating) or immediate spec failure.
			if tt.from == "not-semver" {
				_, err := r.Reconcile(ctx, req)
				if err != nil {
					t.Fatalf("spec failure must be terminal: %v", err)
				}
			} else {
				if _, err := r.Reconcile(ctx, req); err != nil {
					t.Fatalf("start: %v", err)
				}
				if _, err := r.Reconcile(ctx, req); err != nil {
					t.Fatalf("validation step must be terminal: %v", err)
				}
			}
			got := getUpgrade(t, cl, "upg")
			if got.Status.Phase != v1alpha1.UpgradePhaseFailed {
				t.Fatalf("expected Failed, got %s", got.Status.Phase)
			}
			if got.Status.CompletedAt == nil {
				t.Fatal("failed upgrade must set completedAt")
			}
			ready := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionReady)
			if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != tt.wantReason {
				t.Fatalf("expected Ready=False reason %s, got %+v", tt.wantReason, got.Status.Conditions)
			}
			if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "UpgradeFailed") {
				t.Fatal("expected UpgradeFailed event")
			}
			entries := audit.Recorded()
			if len(entries) != 1 || entries[0].Outcome != string(v1alpha1.AuditOutcomeRejected) {
				t.Fatalf("expected rejected UPGRADE_ACTION audit record, got %+v", entries)
			}
		})
	}
}

func crdVersion(name, kind string, storage, deprecated bool, endsAt *time.Time) *v1alpha1.CRDVersion {
	spec := v1alpha1.CRDVersionSpec{
		Group:             v1alpha1.GroupName,
		Version:           "v1alpha1",
		Kind:              kind,
		Served:            true,
		Storage:           storage,
		Deprecated:        deprecated,
		SchemaFingerprint: "sha256:abc",
	}
	if endsAt != nil {
		t := metav1.NewTime(*endsAt)
		spec.DeprecationEndsAt = &t
	}
	return &v1alpha1.CRDVersion{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       spec,
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func TestValidateDeprecationWindow(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	ends := metav1.NewTime(now.Add(24 * time.Hour))
	past := metav1.NewTime(now.Add(-24 * time.Hour))
	base := v1alpha1.CRDVersionSpec{
		Group: v1alpha1.GroupName, Version: "v1alpha1", Kind: "Tenant",
		Served: true, Storage: true, SchemaFingerprint: "sha256:abc",
	}
	tests := []struct {
		name    string
		mutate  func(*v1alpha1.CRDVersionSpec)
		wantErr bool
	}{
		{"not deprecated", func(s *v1alpha1.CRDVersionSpec) {}, false},
		{"deprecated within window served", func(s *v1alpha1.CRDVersionSpec) { s.Deprecated = true; s.DeprecationEndsAt = &ends }, false},
		{"deprecated past window", func(s *v1alpha1.CRDVersionSpec) { s.Deprecated = true; s.DeprecationEndsAt = &past }, true},
		{"deprecated missing end", func(s *v1alpha1.CRDVersionSpec) { s.Deprecated = true }, true},
		{"deprecated within window not served", func(s *v1alpha1.CRDVersionSpec) { s.Deprecated = true; s.Served = false; s.DeprecationEndsAt = &ends }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := base
			tt.mutate(&spec)
			err := ValidateDeprecationWindow(spec, now)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && !strings.Contains(err.Error(), "deprecation") {
				t.Fatalf("version error should mention deprecation: %v", err)
			}
		})
	}
}

func TestUpgradeRecordDeprecatedWithinWindowStillAllowedAndCompleted(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
	ends := now.Add(30 * 24 * time.Hour)
	objs := []client.Object{rec,
		crdVersion("old", "Tenant", false, true, &ends),
		crdVersion("new", "Tenant", true, false, nil),
	}
	cl := lifecycleClient(objs...)
	r, _ := newUpgradeReconciler(cl, &testutil.FakeAuditStore{}, ports.NewFakeClock(now))
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if _, err := r.Reconcile(ctx, requestFor("upg")); err != nil {
			t.Fatalf("reconcile %d: %v", i, err)
		}
	}
	got := getUpgrade(t, cl, "upg")
	if got.Status.Phase != v1alpha1.UpgradePhaseCompleted {
		t.Fatalf("deprecated version within window should allow completion, got %s", got.Status.Phase)
	}
}

func TestUpgradeRecordApplyFailure(t *testing.T) {
	rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
	cl := lifecycleClient(rec)
	r, events := newUpgradeReconciler(cl, &testutil.FakeAuditStore{}, ports.NewFakeClock(time.Now()))
	r.Applier = ApplierFunc(func(context.Context, *v1alpha1.UpgradeRecord) error {
		return errors.New("manifest apply rejected: immutable field")
	})
	ctx := context.Background()
	req := requestFor("upg")
	_, _ = r.Reconcile(ctx, req)
	_, _ = r.Reconcile(ctx, req)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("apply failure is terminal: %v", err)
	}
	got := getUpgrade(t, cl, "upg")
	if got.Status.Phase != v1alpha1.UpgradePhaseFailed {
		t.Fatalf("expected Failed, got %s", got.Status.Phase)
	}
	ready := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonUpgradeFailed || !strings.Contains(ready.Message, "immutable field") || !strings.Contains(ready.Message, "previous healthy state") {
		t.Fatalf("unexpected failure condition: %+v", ready)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "UpgradeFailed") {
		t.Fatal("expected UpgradeFailed event")
	}
}

func advanceToSmokeCheck(t *testing.T, r *UpgradeReconciler, req ctrl.Request) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("advance %d: %v", i, err)
		}
	}
}

func TestUpgradeRecordPreservationFailure(t *testing.T) {
	tests := []struct {
		name    string
		checker PreservationChecker
		wantMsg string
	}{
		{"not verified", PreservationCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (bool, error) {
			return false, nil
		}), "preserved-object verification failed"},
		{"checker error", PreservationCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (bool, error) {
			return false, errors.New("audit records missing token=supersecret")
		}), "audit records missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
			cl := lifecycleClient(rec)
			r, events := newUpgradeReconciler(cl, &testutil.FakeAuditStore{}, ports.NewFakeClock(time.Now()))
			r.Preservation = tt.checker
			ctx := context.Background()
			req := requestFor("upg")
			advanceToSmokeCheck(t, r, req)
			if _, err := r.Reconcile(ctx, req); err != nil {
				t.Fatalf("preservation failure terminal: %v", err)
			}
			got := getUpgrade(t, cl, "upg")
			if got.Status.Phase != v1alpha1.UpgradePhaseFailed {
				t.Fatalf("expected Failed, got %s", got.Status.Phase)
			}
			if got.Status.PreservedObjectsVerified {
				t.Fatal("PreservedObjectsVerified must be false")
			}
			if got.Status.SmokeCheckResult != v1alpha1.SmokeCheckNotRun {
				t.Fatalf("smokeCheckResult should be NotRun, got %s", got.Status.SmokeCheckResult)
			}
			ready := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionReady)
			if ready == nil || ready.Reason != "PreservedObjectsVerificationFailed" || !strings.Contains(ready.Message, tt.wantMsg) {
				t.Fatalf("unexpected condition: %+v", ready)
			}
			if strings.Contains(ready.Message, "supersecret") {
				t.Fatalf("secret leaked in condition: %q", ready.Message)
			}
			if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "UpgradeFailed") {
				t.Fatal("expected UpgradeFailed event")
			}
		})
	}
}

func TestUpgradeRecordSmokeCheckFailure(t *testing.T) {
	tests := []struct {
		name       string
		smoke      SmokeChecker
		wantResult v1alpha1.SmokeCheckResult
		wantMsg    string
	}{
		{"failed result", SmokeCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error) {
			return v1alpha1.SmokeCheckFailed, nil
		}), v1alpha1.SmokeCheckFailed, "did not pass"},
		{"not run", SmokeCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error) {
			return v1alpha1.SmokeCheckNotRun, nil
		}), v1alpha1.SmokeCheckNotRun, "did not pass"},
		{"error", SmokeCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error) {
			return "", errors.New("smoke probe timed out")
		}), v1alpha1.SmokeCheckFailed, "smoke check error"},
		{"empty result", SmokeCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error) {
			return "", nil
		}), v1alpha1.SmokeCheckFailed, "did not pass"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
			cl := lifecycleClient(rec)
			r, events := newUpgradeReconciler(cl, &testutil.FakeAuditStore{}, ports.NewFakeClock(time.Now()))
			r.SmokeCheck = tt.smoke
			ctx := context.Background()
			req := requestFor("upg")
			advanceToSmokeCheck(t, r, req)
			if _, err := r.Reconcile(ctx, req); err != nil {
				t.Fatalf("smoke failure terminal: %v", err)
			}
			got := getUpgrade(t, cl, "upg")
			if got.Status.Phase != v1alpha1.UpgradePhaseFailed {
				t.Fatalf("smoke check failure must block Completed, got %s", got.Status.Phase)
			}
			if got.Status.SmokeCheckResult != tt.wantResult {
				t.Fatalf("smokeCheckResult = %s, want %s", got.Status.SmokeCheckResult, tt.wantResult)
			}
			if !got.Status.PreservedObjectsVerified {
				t.Fatal("preservation should have been verified before smoke check")
			}
			ready := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionReady)
			if ready == nil || ready.Reason != v1alpha1.ReasonSmokeCheckFailed || !strings.Contains(ready.Message, tt.wantMsg) {
				t.Fatalf("unexpected condition: %+v", ready)
			}
			if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "UpgradeFailed") {
				t.Fatal("expected UpgradeFailed event")
			}
		})
	}
}

func TestUpgradeRecordUnknownPhaseAndNotFound(t *testing.T) {
	rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
	rec.Status.Phase = "Bogus"
	cl := lifecycleClient(rec)
	r, _ := newUpgradeReconciler(cl, &testutil.FakeAuditStore{}, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("upg")); err != nil {
		t.Fatalf("unknown phase handled without error: %v", err)
	}
	got := getUpgrade(t, cl, "upg")
	if got.Status.Phase != v1alpha1.UpgradePhaseFailed {
		t.Fatalf("unknown phase must be marked Failed, got %s", got.Status.Phase)
	}
	if _, err := r.Reconcile(context.Background(), requestFor("missing")); err != nil {
		t.Fatalf("missing UpgradeRecord must be ignored: %v", err)
	}
	// Terminal Failed is a no-op.
	before := got.ResourceVersion
	if _, err := r.Reconcile(context.Background(), requestFor("upg")); err != nil {
		t.Fatalf("terminal reconcile: %v", err)
	}
	if after := getUpgrade(t, cl, "upg"); after.ResourceVersion != before {
		t.Fatal("terminal Failed UpgradeRecord must not be updated")
	}
}

func TestUpgradeRecordAuditFailureDoesNotBlockCompletion(t *testing.T) {
	rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
	cl := lifecycleClient(rec)
	audit := &testutil.FakeAuditStore{FailErr: errors.New("audit unavailable")}
	r, events := newUpgradeReconciler(cl, audit, ports.NewFakeClock(time.Now()))
	ctx := context.Background()
	req := requestFor("upg")
	advanceToSmokeCheck(t, r, req)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("completion: %v", err)
	}
	got := getUpgrade(t, cl, "upg")
	if got.Status.Phase != v1alpha1.UpgradePhaseCompleted {
		t.Fatalf("audit failure must not block upgrade completion, got %s", got.Status.Phase)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "AuditWriteFailed") {
		t.Fatal("expected AuditWriteFailed event when upgrade audit record cannot be written")
	}
}

func TestUpgradeRecordGetErrorAndAdapters(t *testing.T) {
	failing := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build(), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("apiserver down")
		},
	})
	r, _ := newUpgradeReconciler(failing, nil, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("upg")); err == nil || !strings.Contains(err.Error(), "get UpgradeRecord") {
		t.Fatalf("expected wrapped get error, got %v", err)
	}
	// Function adapters delegate to the supplied functions.
	called := false
	var applier Applier = ApplierFunc(func(context.Context, *v1alpha1.UpgradeRecord) error { called = true; return nil })
	if err := applier.Apply(context.Background(), nil); err != nil || !called {
		t.Fatalf("ApplierFunc: called=%v err=%v", called, err)
	}
	preservation := PreservationCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (bool, error) { return true, nil })
	if ok, err := preservation.VerifyPreserved(context.Background(), nil); err != nil || !ok {
		t.Fatalf("PreservationCheckerFunc: %v %v", ok, err)
	}
	smoke := SmokeCheckerFunc(func(context.Context, *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error) {
		return v1alpha1.SmokeCheckPassed, nil
	})
	if res, err := smoke.RunSmokeCheck(context.Background(), nil); err != nil || res != v1alpha1.SmokeCheckPassed {
		t.Fatalf("SmokeCheckerFunc: %v %v", res, err)
	}
}

func TestUpgradeRecordMissingHooksFailClosed(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	t.Run("missing applier never advances past Applying", func(t *testing.T) {
		rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
		cl := lifecycleClient(rec)
		r, events := newUpgradeReconciler(cl, &testutil.FakeAuditStore{}, ports.NewFakeClock(now))
		r.Applier = nil
		req := requestFor("upg")
		for i := 0; i < 4; i++ {
			if _, err := r.Reconcile(ctx, req); err != nil {
				t.Fatalf("reconcile %d: %v", i, err)
			}
		}
		got := getUpgrade(t, cl, "upg")
		if got.Status.Phase != v1alpha1.UpgradePhaseFailed {
			t.Fatalf("missing applier must block upgrade at Failed, got %s", got.Status.Phase)
		}
		if got.Status.PreservedObjectsVerified || got.Status.SmokeCheckResult == v1alpha1.SmokeCheckPassed {
			t.Fatalf("missing applier must never report verified/passed: %+v", got.Status)
		}
		ready := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionReady)
		if ready == nil || !strings.Contains(ready.Message, "no manifest applier is wired") {
			t.Fatalf("expected clear missing-applier condition, got %+v", ready)
		}
		if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "UpgradeFailed") {
			t.Fatal("expected UpgradeFailed event")
		}
	})
	t.Run("missing preservation checker blocks completion", func(t *testing.T) {
		rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
		cl := lifecycleClient(rec)
		r, _ := newUpgradeReconciler(cl, &testutil.FakeAuditStore{}, ports.NewFakeClock(now))
		r.Preservation = nil
		req := requestFor("upg")
		advanceToSmokeCheck(t, r, req)
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("smoke reconcile: %v", err)
		}
		got := getUpgrade(t, cl, "upg")
		if got.Status.Phase != v1alpha1.UpgradePhaseFailed || got.Status.PreservedObjectsVerified {
			t.Fatalf("missing preservation checker must fail closed without verification: %+v", got.Status)
		}
		if got.Status.SmokeCheckResult == v1alpha1.SmokeCheckPassed {
			t.Fatalf("smoke result must not be Passed: %s", got.Status.SmokeCheckResult)
		}
		ready := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionReady)
		if ready == nil || !strings.Contains(ready.Message, "no preservation checker is wired") {
			t.Fatalf("expected clear condition, got %+v", ready)
		}
	})
	t.Run("missing smoke checker never reports Passed", func(t *testing.T) {
		rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
		cl := lifecycleClient(rec)
		r, _ := newUpgradeReconciler(cl, &testutil.FakeAuditStore{}, ports.NewFakeClock(now))
		r.SmokeCheck = nil
		req := requestFor("upg")
		advanceToSmokeCheck(t, r, req)
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("smoke reconcile: %v", err)
		}
		got := getUpgrade(t, cl, "upg")
		if got.Status.Phase != v1alpha1.UpgradePhaseFailed {
			t.Fatalf("missing smoke checker must block Completed, got %s", got.Status.Phase)
		}
		if got.Status.SmokeCheckResult == v1alpha1.SmokeCheckPassed {
			t.Fatal("missing smoke checker must never report Passed")
		}
		ready := findUpgradeCondition(got.Status.Conditions, v1alpha1.ConditionReady)
		if ready == nil || !strings.Contains(ready.Message, "no smoke checker is wired") {
			t.Fatalf("expected clear condition, got %+v", ready)
		}
	})
}

func TestUpgradeAuditDecisionIDUsesClockAndRecordIdentity(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clock := ports.NewFakeClock(now)
	audit := &testutil.FakeAuditStore{}
	recA := testutil.NewUpgradeRecord("upg-a", "0.1.0", "0.2.0").Build()
	recB := testutil.NewUpgradeRecord("upg-b", "0.1.0", "0.2.0").Build()
	recB.UID = "uid-upg-b"
	recB.Spec.UpgradeId = recA.Spec.UpgradeId
	cl := lifecycleClient(recA, recB)
	r, _ := newUpgradeReconciler(cl, audit, clock)
	reqA := requestFor("upg-a")
	reqB := requestFor("upg-b")
	for i := 0; i < 4; i++ {
		if _, err := r.Reconcile(ctx, reqA); err != nil {
			t.Fatalf("reconcile A %d: %v", i, err)
		}
		clock.Advance(time.Minute)
	}
	for i := 0; i < 4; i++ {
		if _, err := r.Reconcile(ctx, reqB); err != nil {
			t.Fatalf("reconcile B %d: %v", i, err)
		}
		clock.Advance(time.Minute)
	}
	entries := audit.Recorded()
	if len(entries) != 2 {
		t.Fatalf("expected one UPGRADE_ACTION record per record, got %d: %+v", len(entries), entries)
	}
	if entries[0].DecisionId == entries[1].DecisionId {
		t.Fatalf("two UpgradeRecords reusing upgradeId must have distinct decision ids: %s", entries[0].DecisionId)
	}
	// RequestedAt comes from the injected clock, not wall time.
	if entries[0].RequestedAt.Before(now) || entries[0].RequestedAt.After(now.Add(24*time.Hour)) {
		t.Fatalf("RequestedAt must come from injected clock, got %v", entries[0].RequestedAt)
	}
}

func TestUpgradeRecordStatusUpdateError(t *testing.T) {
	rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
	base := fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.UpgradeRecord{}).
		WithObjects(rec).Build()
	cl := interceptor.NewClient(base, interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			return errors.New("conflict on status update")
		},
	})
	r, _ := newUpgradeReconciler(cl, nil, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("upg")); err == nil || !strings.Contains(err.Error(), "update UpgradeRecord") {
		t.Fatalf("expected wrapped status update error, got %v", err)
	}
}

func TestUpgradeRecordAuditFailureAtTaskLevel(t *testing.T) {
	rec := testutil.NewUpgradeRecord("upg", "0.1.0", "0.2.0").Build()
	base := fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.UpgradeRecord{}).
		WithObjects(rec).Build()
	cl := interceptor.NewClient(base, interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			return errors.New("status update rejected by apiserver")
		},
	})
	r, _ := newUpgradeReconciler(cl, nil, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), requestFor("upg")); err == nil || !strings.Contains(err.Error(), "update UpgradeRecord") {
		t.Fatalf("expected wrapped status update error, got %v", err)
	}
}
