package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func freshControllerMetrics() *observability.Metrics {
	return observability.NewMetrics(prometheus.NewRegistry())
}

func TestClassifyError(t *testing.T) {
	gr := schema.GroupResource{Resource: "managedclusters"}
	tests := []struct {
		name string
		err  error
		want ErrorClass
	}{
		{"nil is transient", nil, ClassTransient},
		{"forbidden", apierrors.NewForbidden(gr, "x", errors.New("no")), ClassAuthorization},
		{"unauthorized", apierrors.NewUnauthorized("nope"), ClassAuthorization},
		{"invalid", apierrors.NewInvalid(schema.GroupKind{Kind: "ManagedCluster"}, "x", nil), ClassValidation},
		{"bad request", apierrors.NewBadRequest("bad"), ClassValidation},
		{"not found", apierrors.NewNotFound(gr, "x"), ClassTransient},
		{"conflict", apierrors.NewConflict(gr, "x", errors.New("c")), ClassTransient},
		{"already exists", apierrors.NewAlreadyExists(gr, "x"), ClassTransient},
		{"timeout", apierrors.NewTimeoutError("t", 1), ClassTransient},
		{"server timeout", apierrors.NewServerTimeout(gr, "x", 1), ClassTransient},
		{"too many requests", apierrors.NewTooManyRequests("slow", 1), ClassTransient},
		{"service unavailable", apierrors.NewServiceUnavailable("down"), ClassTransient},
		{"internal", apierrors.NewInternalError(errors.New("i")), ClassTransient},
		{"deadline exceeded", context.DeadlineExceeded, ClassTransient},
		{"canceled", context.Canceled, ClassTransient},
		{"sentinel validation", fmt.Errorf("wrap: %w", ErrValidation), ClassValidation},
		{"sentinel forbidden", fmt.Errorf("wrap: %w", ErrForbidden), ClassAuthorization},
		{"terminal validation", Terminal(ClassValidation, errors.New("bad")), ClassValidation},
		{"terminal authorization", Terminal(ClassAuthorization, errors.New("no")), ClassAuthorization},
		{"terminal error fallback", Terminal(ClassTransient, errors.New("x")), ClassTerminal},
		{"unknown error transient", errors.New("network flake"), ClassTransient},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifyError(tt.err); got != tt.want {
				t.Fatalf("ClassifyError(%v) = %s, want %s", tt.err, got, tt.want)
			}
			wantTerminal := tt.want == ClassValidation || tt.want == ClassAuthorization || tt.want == ClassTerminal
			if IsTerminal(tt.err) != wantTerminal {
				t.Fatalf("IsTerminal(%v) = %v, want %v", tt.err, IsTerminal(tt.err), wantTerminal)
			}
		})
	}
}

func TestValidationErrorIsTerminal(t *testing.T) {
	err := ValidationError("clusterId %q is invalid", "bad id")
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ValidationError must wrap ErrValidation: %v", err)
	}
	if !IsTerminal(err) || ClassifyError(err) != ClassValidation {
		t.Fatalf("ValidationError must classify as terminal validation: %s", ClassifyError(err))
	}
	if !strings.Contains(err.Error(), "bad id") {
		t.Fatalf("message context lost: %v", err)
	}
}

func TestBackoffExponentialJitterAndCap(t *testing.T) {
	mid := func() float64 { return 0.5 }
	one := Backoff(1, BaseBackoff, mid)
	if one != BaseBackoff {
		t.Fatalf("attempt 1 = %v, want %v", one, BaseBackoff)
	}
	two := Backoff(2, BaseBackoff, mid)
	if two != 2*BaseBackoff {
		t.Fatalf("attempt 2 = %v, want %v", two, 2*BaseBackoff)
	}
	high := Backoff(50, BaseBackoff, mid)
	if high != MaxBackoff {
		t.Fatalf("high attempt must cap at %v, got %v", MaxBackoff, high)
	}
	plus := Backoff(1, BaseBackoff, func() float64 { return 1.0 })
	minus := Backoff(1, BaseBackoff, func() float64 { return 0.0 })
	if plus <= one || minus >= one {
		t.Fatalf("jitter must vary delay: plus=%v one=%v minus=%v", plus, one, minus)
	}
	if minus < 0 {
		t.Fatal("backoff must never be negative")
	}
	if got := Backoff(0, 0, mid); got != BaseBackoff {
		t.Fatalf("zero attempt/base should default, got %v", got)
	}
	if MaxBackoff != 5*time.Minute {
		t.Fatalf("max backoff must be 5 minutes, got %v", MaxBackoff)
	}
}

func TestJitteredRateLimiter(t *testing.T) {
	limiter := NewRateLimiter()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "x"}}
	first := limiter.When(req)
	if first <= 0 || first > MaxBackoff {
		t.Fatalf("first delay out of range: %v", first)
	}
	second := limiter.When(req)
	if second <= 0 || second > MaxBackoff {
		t.Fatalf("second delay out of range: %v", second)
	}
	if limiter.NumRequeues(req) == 0 {
		t.Fatal("NumRequeues should count failures")
	}
	limiter.Forget(req)
	if limiter.NumRequeues(req) != 0 {
		t.Fatal("Forget must clear failure history")
	}
	for i := 0; i < 30; i++ {
		d := limiter.When(req)
		if d > MaxBackoff {
			t.Fatalf("rate limiter exceeded 5m cap: %v", d)
		}
	}
}

func newMCClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.ManagedCluster{}, &v1alpha1.OperatorConfig{}, &v1alpha1.DiscoverySnapshot{}, &v1alpha1.Tenant{}, &v1alpha1.MonitoringStack{}, &v1alpha1.OTelCollector{}, &v1alpha1.VulnerabilityGatePolicy{}).
		WithObjects(objs...).
		Build()
}

func newMCReconciler(cl client.Client, paused PausedChecker, clock ports.Clock) (*ManagedClusterReconciler, chan string, *observability.Metrics) {
	rec, events := testutil.FakeRecorder()
	metrics := freshControllerMetrics()
	return &ManagedClusterReconciler{
		Client:        cl,
		Recorder:      rec,
		Clock:         clock,
		Metrics:       metrics,
		PausedChecker: paused,
	}, events, metrics
}

func getMC(t *testing.T, cl client.Client, name string) *v1alpha1.ManagedCluster {
	t.Helper()
	mc := &v1alpha1.ManagedCluster{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: name}, mc); err != nil {
		t.Fatalf("get ManagedCluster: %v", err)
	}
	return mc
}

func TestManagedClusterReconcileHappyPath(t *testing.T) {
	mc := testutil.NewManagedCluster("cluster").Build()
	cl := newMCClient(t, mc)
	clock := ports.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	r, events, metrics := newMCReconciler(cl, nil, clock)
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := getMC(t, cl, "cluster")
	if got.Status.Status != v1alpha1.ManagedClusterStatusReady {
		t.Fatalf("status = %s, want Ready", got.Status.Status)
	}
	if got.Status.ObservedGeneration != 1 || got.Status.ClusterId != "cluster-001" ||
		got.Status.KubernetesVersion != "1.30.0" || got.Status.OperatorVersion != "0.1.0-alpha.1" ||
		got.Status.AggregationApiVersion != v1alpha1.AggregationAPIVersion || got.Status.Name != "cluster" {
		t.Fatalf("status not mirrored: %+v", got.Status)
	}
	if got.Status.LastSeenAt.IsZero() || got.Status.Labels["region"] != "test" {
		t.Fatalf("lastSeenAt/labels missing: %+v", got.Status)
	}
	ready := findCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != v1alpha1.ReasonReconciled {
		t.Fatalf("expected Ready=True Reconciled, got %+v", got.Status.Conditions)
	}
	if !strings.Contains(ready.Message, "one operator per cluster") {
		t.Fatalf("message should state single-operator invariant: %q", ready.Message)
	}
	evts := strings.Join(testutil.DrainEvents(events), "\n")
	if !strings.Contains(evts, "Ready") || !strings.Contains(evts, "Pending -> Ready") {
		t.Fatalf("expected notable transition event, got %q", evts)
	}
	if v := counterMetric(t, metrics.ReconcileTotal.WithLabelValues("managedcluster", "success")); v != 1 {
		t.Fatalf("expected reconcile success metric 1, got %v", v)
	}
	// Second reconcile with no generation change is a no-op.
	before := got.ResourceVersion
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if after := getMC(t, cl, "cluster"); after.ResourceVersion != before {
		t.Fatal("unchanged Ready resource must not be updated")
	}
	if len(testutil.DrainEvents(events)) != 0 {
		t.Fatal("unchanged reconcile must not emit another notable event")
	}
}

func TestManagedClusterGenerationChangeReconcilesAgain(t *testing.T) {
	mc := testutil.NewManagedCluster("cluster").Generation(1).Build()
	cl := newMCClient(t, mc)
	clock := ports.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	r, events, _ := newMCReconciler(cl, nil, clock)
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	testutil.DrainEvents(events)
	got := getMC(t, cl, "cluster")
	got.Spec.OperatorVersion = "0.2.0-alpha.1"
	got.Generation = 2
	if err := cl.Update(context.Background(), got); err != nil {
		t.Fatalf("update: %v", err)
	}
	clock.Advance(time.Minute)
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile gen 2: %v", err)
	}
	after := getMC(t, cl, "cluster")
	if after.Status.ObservedGeneration != 2 || after.Status.OperatorVersion != "0.2.0-alpha.1" {
		t.Fatalf("generation 2 not reconciled: %+v", after.Status)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "generation 2") {
		t.Fatal("expected event for generation change")
	}
}

func TestManagedClusterTerminalValidationFailure(t *testing.T) {
	mc := testutil.NewManagedCluster("cluster").KubernetesVersion("1.26.0").Build()
	cl := newMCClient(t, mc)
	r, events, _ := newMCReconciler(cl, nil, ports.NewFakeClock(time.Now()))
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("terminal validation failure must not return error: %v", err)
	}
	got := getMC(t, cl, "cluster")
	if got.Status.Status != v1alpha1.ManagedClusterStatusFailed {
		t.Fatalf("status = %s, want Failed", got.Status.Status)
	}
	if got.Status.ObservedGeneration != 1 {
		t.Fatalf("terminal failure must update observedGeneration, got %d", got.Status.ObservedGeneration)
	}
	ready := findCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != v1alpha1.ReasonValidationFailed || !strings.Contains(ready.Message, "next") && !strings.Contains(ready.Message, "retry") {
		t.Fatalf("expected actionable ValidationFailed condition, got %+v", ready)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "ValidationFailed") {
		t.Fatal("expected ValidationFailed event")
	}
	// Re-reconcile same generation does not loop/emit duplicate events.
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("second reconcile should not error: %v", err)
	}
	got = getMC(t, cl, "cluster")
	ready2 := findCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	count := 0
	for _, c := range got.Status.Conditions {
		if c.Type == v1alpha1.ConditionReady {
			count++
		}
	}
	if count != 1 || ready2.Reason != v1alpha1.ReasonValidationFailed {
		t.Fatalf("condition must not duplicate: %+v", got.Status.Conditions)
	}
}

func TestManagedClusterPausedByDegradedConfig(t *testing.T) {
	mc := testutil.NewManagedCluster("cluster").Build()
	cl := newMCClient(t, mc)
	clock := ports.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	paused := true
	mode := "degraded"
	r, events, _ := newMCReconciler(cl, func(context.Context) (bool, string, error) {
		return paused, mode, nil
	}, clock)
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile paused: %v", err)
	}
	got := getMC(t, cl, "cluster")
	if got.Status.Status != v1alpha1.ManagedClusterStatusDegraded {
		t.Fatalf("paused status = %s, want Degraded", got.Status.Status)
	}
	if got.Status.ObservedGeneration != 0 {
		t.Fatalf("paused reconciliation must not claim generation observed, got %d", got.Status.ObservedGeneration)
	}
	if got.Status.ClusterId != "" {
		t.Fatal("paused reconciliation must not mutate desired state mirrors")
	}
	ready := findCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonReconciliationPaused || !strings.Contains(ready.Message, "preserved") {
		t.Fatalf("expected ReconciliationPaused condition preserving data, got %+v", ready)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "DegradedMode") {
		t.Fatal("expected DegradedMode event")
	}
	// Resume.
	paused, mode = false, "normal"
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile resume: %v", err)
	}
	got = getMC(t, cl, "cluster")
	if got.Status.Status != v1alpha1.ManagedClusterStatusReady || got.Status.ObservedGeneration != 1 {
		t.Fatalf("resume should reconcile to Ready, got %+v", got.Status)
	}
}

func TestManagedClusterPausedCheckerErrors(t *testing.T) {
	mc := testutil.NewManagedCluster("cluster").Build()
	cl := newMCClient(t, mc)
	r, events, _ := newMCReconciler(cl, func(context.Context) (bool, string, error) {
		return false, "", errors.New("apiserver unavailable")
	}, ports.NewFakeClock(time.Now()))
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}
	if _, err := r.Reconcile(context.Background(), req); err == nil || !strings.Contains(err.Error(), "check OperatorConfig mode") {
		t.Fatalf("transient mode check error must be returned wrapped, got %v", err)
	}
	// Forbidden -> terminal condition/event, no error.
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "operatorconfigs"}, "operator-config", errors.New("rbac denied"))
	r2, events2, _ := newMCReconciler(cl, func(context.Context) (bool, string, error) {
		return false, "", forbidden
	}, ports.NewFakeClock(time.Now()))
	if _, err := r2.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("terminal authorization error must not retry indefinitely: %v", err)
	}
	got := getMC(t, cl, "cluster")
	ready := findCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonAuthorizationFailed {
		t.Fatalf("expected AuthorizationFailed condition, got %+v", got.Status.Conditions)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events2), "\n"), "AuthorizationFailed") {
		t.Fatal("expected AuthorizationFailed event")
	}
	_ = events
}

func TestManagedClusterGetErrors(t *testing.T) {
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}
	// Not found ignored.
	cl := newMCClient(t)
	r, _, _ := newMCReconciler(cl, nil, ports.NewFakeClock(time.Now()))
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("not found must be ignored: %v", err)
	}
	// Transient get error wrapped and returned.
	conflict := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build(), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return apierrors.NewServiceUnavailable("down")
		},
	})
	r2, _, _ := newMCReconciler(conflict, nil, ports.NewFakeClock(time.Now()))
	if _, err := r2.Reconcile(context.Background(), req); err == nil || !strings.Contains(err.Error(), "get ManagedCluster") {
		t.Fatalf("expected wrapped transient get error, got %v", err)
	}
	// Forbidden get error is terminal and not returned.
	forbidden := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build(), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return apierrors.NewForbidden(schema.GroupResource{Resource: "managedclusters"}, "cluster", errors.New("no"))
		},
	})
	r3, _, _ := newMCReconciler(forbidden, nil, ports.NewFakeClock(time.Now()))
	if _, err := r3.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("terminal forbidden get must not requeue: %v", err)
	}
}

func TestManagedClusterStatusUpdateTransientAndTerminalErrors(t *testing.T) {
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}}
	mc := testutil.NewManagedCluster("cluster").Build()

	// Transient conflict: returns wrapped error, records Degraded condition.
	conflictBase := fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.ManagedCluster{}).WithObjects(mc).Build()
	conflictCl := interceptor.NewClient(conflictBase, interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			return apierrors.NewConflict(schema.GroupResource{Resource: "managedclusters"}, "cluster", errors.New("conflict"))
		},
	})
	r, events, metrics := newMCReconciler(conflictCl, nil, ports.NewFakeClock(time.Now()))
	_, err := r.Reconcile(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "update ManagedCluster") {
		t.Fatalf("expected wrapped status update error, got %v", err)
	}
	evts := strings.Join(testutil.DrainEvents(events), "\n")
	if !strings.Contains(evts, "TransientError") {
		t.Fatalf("expected TransientError event, got %q", evts)
	}
	if v := counterMetric(t, metrics.ReconcileTotal.WithLabelValues("managedcluster", "error")); v != 1 {
		t.Fatalf("expected reconcile error metric, got %v", v)
	}

	// Forbidden: let the first update fail forbidden and subsequent best-effort update succeed so the condition persists.
	mc2 := testutil.NewManagedCluster("cluster").Build()
	base2 := fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.ManagedCluster{}).WithObjects(mc2).Build()
	attempts := 0
	forbiddenCl := interceptor.NewClient(base2, interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			attempts++
			if attempts == 1 {
				return apierrors.NewForbidden(schema.GroupResource{Resource: "managedclusters"}, "cluster", errors.New("rbac denied"))
			}
			return c.SubResource(subResourceName).Update(ctx, obj, opts...)
		},
	})
	r2, events2, _ := newMCReconciler(forbiddenCl, nil, ports.NewFakeClock(time.Now()))
	if _, err := r2.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("terminal forbidden status update must not requeue: %v", err)
	}
	got := getMC(t, base2, "cluster")
	ready := findCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != v1alpha1.ReasonAuthorizationFailed || !strings.Contains(ready.Message, "docs/rbac-matrix.md") {
		t.Fatalf("expected AuthorizationFailed condition with RBAC guidance, got %+v", got.Status.Conditions)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events2), "\n"), "AuthorizationFailed") {
		t.Fatal("expected AuthorizationFailed event")
	}
}

func TestManagedClusterPanicRecovery(t *testing.T) {
	mc := testutil.NewManagedCluster("cluster").Build()
	cl := newMCClient(t, mc)
	r, _, metrics := newMCReconciler(cl, func(context.Context) (bool, string, error) {
		panic("boom")
	}, ports.NewFakeClock(time.Now()))
	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "cluster"}})
	if err == nil || !strings.Contains(err.Error(), "panic recovered") {
		t.Fatalf("panic must be recovered as error, got %v", err)
	}
	if v := counterMetric(t, metrics.ReconcileTotal.WithLabelValues("managedcluster", "error")); v != 1 {
		t.Fatalf("panic should count as error reconcile, got %v", v)
	}
}

func findCondition(conds []metav1.Condition, condType string) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}

func counterMetric(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	m := &dto.Metric{}
	if err := c.Write(m); err != nil {
		t.Fatalf("read metric: %v", err)
	}
	return m.GetCounter().GetValue()
}

func TestStatusProjectorReadOnlyProjection(t *testing.T) {
	mc := testutil.NewManagedCluster("cluster").Generation(3).Build()
	mc.Status = v1alpha1.ManagedClusterStatus{
		ClusterId:             "cluster-001",
		Name:                  "cluster",
		KubernetesVersion:     "1.30.0",
		OperatorVersion:       "0.1.0-alpha.1",
		AggregationApiVersion: v1alpha1.AggregationAPIVersion,
		Status:                v1alpha1.ManagedClusterStatusReady,
		ObservedGeneration:    3,
		Conditions: []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionTrue, Reason: "Reconciled", Message: "all good",
			LastTransitionTime: metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		}},
	}
	snap := &v1alpha1.DiscoverySnapshot{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Status: v1alpha1.DiscoverySnapshotStatus{
			ObservedAt: metav1.NewTime(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)),
			Resources: []v1alpha1.DiscoveredResource{
				{Kind: v1alpha1.ResourceKindDeployment, Namespace: "tenant-a", Name: "web", Status: "2/2 ready",
					Labels: map[string]string{"monitoring.platform.io/tenant": "tenant-1", "monitoring.platform.io/cpu": "250m", "monitoring.platform.io/memory": "256Mi", "monitoring.platform.io/risk": "low", "monitoring.platform.io/replicas": "2"}},
				{Kind: v1alpha1.ResourceKindPod, Namespace: "tenant-a", Name: "web-abc", Status: "Running"},
				{Kind: v1alpha1.ResourceKindNode, Name: "node-1", Status: "Ready"},
			},
		},
	}
	tenant := &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "tenant-1", Labels: map[string]string{"secret": "token=leakme"}},
		Status:     v1alpha1.TenantStatus{Phase: "Active", ObservedGeneration: 2},
	}
	stack := &v1alpha1.MonitoringStack{
		ObjectMeta: metav1.ObjectMeta{Name: "stack", Namespace: "tenant-a"},
		Status:     v1alpha1.MonitoringStackStatus{Phase: "Ready"},
	}
	otel := &v1alpha1.OTelCollector{
		ObjectMeta: metav1.ObjectMeta{Name: "collector", Namespace: "tenant-a"},
		Status:     v1alpha1.OTelCollectorStatus{Phase: "Ready"},
	}
	policy := &v1alpha1.VulnerabilityGatePolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "gate"},
		Spec:       v1alpha1.VulnerabilityGatePolicySpec{MaxSeverity: "HIGH", FailClosed: true},
		Status:     v1alpha1.VulnerabilityGatePolicyStatus{Phase: "Active"},
	}
	// Fail on any write attempt to prove the projector is read-only.
	readOnly := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithObjects(mc, snap, tenant, stack, otel, policy).Build(), interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return errors.New("status projection must never create objects")
		},
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			return errors.New("status projection must never update objects")
		},
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			return errors.New("status projection must never delete objects")
		},
	})
	p := &StatusProjector{
		Client:                readOnly,
		ClusterID:             "fallback-cluster",
		AggregationAPIVersion: v1alpha1.AggregationAPIVersion,
		OperatorVersion:       "0.1.0-alpha.1-fallback",
		Leader:                func() bool { return true },
		Clock:                 ports.NewFakeClock(time.Now()),
	}
	status, err := p.GetOperatorStatus(context.Background())
	if err != nil {
		t.Fatalf("projection failed: %v", err)
	}
	if status.OperatorStatus != "Ready" || status.Leader != true || status.ClusterId != "cluster-001" ||
		status.OperatorVersion != "0.1.0-alpha.1" || status.AggregationAPIVersion != v1alpha1.AggregationAPIVersion {
		t.Fatalf("unexpected status header: %+v", status)
	}
	if status.ObservedGeneration != 3 || len(status.Clusters) != 1 || status.Clusters[0].ClusterId != "cluster-001" {
		t.Fatalf("cluster projection wrong: %+v", status.Clusters)
	}
	if len(status.Conditions) != 1 || status.Conditions[0].Type != "Ready" || status.Conditions[0].Status != metav1.ConditionTrue {
		t.Fatalf("condition projection wrong: %+v", status.Conditions)
	}
	if len(status.Workloads) != 2 {
		t.Fatalf("expected 2 workloads (deployment+pod), got %d: %+v", len(status.Workloads), status.Workloads)
	}
	var web v1alpha1.WorkloadStatus
	for _, w := range status.Workloads {
		if w.Name == "web" {
			web = w
		}
	}
	if web.TenantId != "tenant-1" || web.CPU != "250m" || web.Mem != "256Mi" || web.Risk != "low" || web.Replicas != "2" || web.Ready != "2/2 ready" {
		t.Fatalf("workload projection wrong: %+v", web)
	}
	if len(status.CrdObjects.Tenants) != 1 || len(status.CrdObjects.MonitoringStacks) != 1 ||
		len(status.CrdObjects.OtelCollectors) != 1 || len(status.CrdObjects.VulnerabilityGatePolicies) != 1 {
		t.Fatalf("crdObjects projection wrong: %+v", status.CrdObjects)
	}
	raw, _ := json.Marshal(status)
	if strings.Contains(string(raw), "leakme") {
		t.Fatalf("status projection leaked a secret label: %s", raw)
	}
}

func TestStatusProjectorEmptyAndOptionalCRDs(t *testing.T) {
	cl := newMCClient(t)
	p := &StatusProjector{Client: cl, Leader: func() bool { return false }}
	status, err := p.GetOperatorStatus(context.Background())
	if err != nil {
		t.Fatalf("projection on empty cluster failed: %v", err)
	}
	if status.OperatorStatus != "Pending" || status.ClusterId != "unknown" || status.OperatorVersion != "unknown" {
		t.Fatalf("unexpected defaults: %+v", status)
	}
	if status.CrdObjects.Tenants == nil || status.CrdObjects.MonitoringStacks == nil ||
		status.CrdObjects.OtelCollectors == nil || status.CrdObjects.SecurityPolicies == nil ||
		status.CrdObjects.VulnerabilityGatePolicies == nil {
		t.Fatalf("crdObjects slices must be non-nil: %+v", status.CrdObjects)
	}
	if status.Clusters == nil || status.Workloads == nil || status.Conditions == nil {
		t.Fatal("Contract 7 arrays must be non-nil")
	}
	if status.AggregationAPIVersion != v1alpha1.AggregationAPIVersion {
		t.Fatalf("default aggregation api version missing: %q", status.AggregationAPIVersion)
	}
}

func TestStatusProjectorErrorPaths(t *testing.T) {
	pNil := &StatusProjector{}
	if _, err := pNil.GetOperatorStatus(context.Background()); err == nil {
		t.Fatal("nil client must error")
	}
	failingList := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build(), interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("list denied")
		},
	})
	p1 := &StatusProjector{Client: failingList}
	if _, err := p1.GetOperatorStatus(context.Background()); err == nil || !strings.Contains(err.Error(), "list ManagedCluster") {
		t.Fatalf("expected wrapped list error, got %v", err)
	}
	// CRD lister error surfaces as projection error.
	cl := newMCClient(t)
	p2 := &StatusProjector{Client: cl, CRDObjects: failingLister{err: errors.New("crd list failed")}}
	if _, err := p2.GetOperatorStatus(context.Background()); err == nil || !strings.Contains(err.Error(), "list CRD objects") {
		t.Fatalf("expected wrapped CRD lister error, got %v", err)
	}
}

type failingLister struct{ err error }

func (f failingLister) ListCRDObjects(context.Context) (v1alpha1.CRDObjects, error) {
	return v1alpha1.CRDObjects{}, f.err
}

func TestStatusProjectorSelectsNamedClusterAndLatestSnapshot(t *testing.T) {
	other := testutil.NewManagedCluster("other").ClusterID("cluster-other").Build()
	other.Status.Status = v1alpha1.ManagedClusterStatusFailed
	main := testutil.NewManagedCluster("cluster").ClusterID("cluster-main").Build()
	main.Status.Status = v1alpha1.ManagedClusterStatusReady
	main.Status.ObservedGeneration = 1
	oldSnap := &v1alpha1.DiscoverySnapshot{
		ObjectMeta: metav1.ObjectMeta{Name: "old"},
		Status: v1alpha1.DiscoverySnapshotStatus{
			ObservedAt: metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
			Resources:  []v1alpha1.DiscoveredResource{{Kind: v1alpha1.ResourceKindDeployment, Namespace: "old", Name: "old", Status: "0/1"}},
		},
	}
	newSnap := &v1alpha1.DiscoverySnapshot{
		ObjectMeta: metav1.ObjectMeta{Name: "new"},
		Status: v1alpha1.DiscoverySnapshotStatus{
			ObservedAt: metav1.NewTime(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)),
			Resources:  []v1alpha1.DiscoveredResource{{Kind: v1alpha1.ResourceKindDeployment, Namespace: "new", Name: "new", Status: "1/1"}},
		},
	}
	cl := newMCClient(t, other, main, oldSnap, newSnap)
	p := &StatusProjector{Client: cl, OperatorVersion: "v1"}
	status, err := p.GetOperatorStatus(context.Background())
	if err != nil {
		t.Fatalf("projection: %v", err)
	}
	if status.ClusterId != "cluster-main" || status.OperatorStatus != "Ready" {
		t.Fatalf("must select the default-named cluster: %+v", status)
	}
	if len(status.Workloads) != 1 || status.Workloads[0].Namespace != "new" {
		t.Fatalf("must use latest snapshot workloads: %+v", status.Workloads)
	}
	if len(status.Clusters) != 2 {
		t.Fatalf("all clusters should be listed, got %d", len(status.Clusters))
	}
}

func TestDefaultCRDObjectListerOptionalSecurityPolicy(t *testing.T) {
	cl := newMCClient(t, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "t1"}, Status: v1alpha1.TenantStatus{Phase: "Active"}})
	out, err := NewDefaultCRDObjectLister(cl).ListCRDObjects(context.Background())
	if err != nil {
		t.Fatalf("optional CRDs must not fail listing: %v", err)
	}
	if len(out.Tenants) != 1 || out.Tenants[0]["name"] != "t1" || out.Tenants[0]["phase"] != "Active" {
		t.Fatalf("tenant summary wrong: %+v", out.Tenants)
	}
	if out.SecurityPolicies == nil {
		t.Fatal("securityPolicies must be non-nil")
	}
}

func TestDefaultCRDObjectListerForbiddenSurfacesError(t *testing.T) {
	cl := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build(), interceptor.Funcs{
		List: func(_ context.Context, _ client.WithWatch, list client.ObjectList, _ ...client.ListOption) error {
			switch list.(type) {
			case *v1alpha1.TenantList:
				return apierrors.NewForbidden(schema.GroupResource{Group: v1alpha1.GroupName, Resource: "tenants"}, "", errors.New("rbac denied"))
			default:
				return nil
			}
		},
	})
	if _, err := NewDefaultCRDObjectLister(cl).ListCRDObjects(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "list tenants") || !apierrors.IsForbidden(err) {
		t.Fatalf("forbidden list on an owned CRD must surface as an error, got %v", err)
	}
	p := &StatusProjector{Client: cl}
	if _, err := p.GetOperatorStatus(context.Background()); err == nil || !strings.Contains(err.Error(), "list CRD objects") {
		t.Fatalf("status projection must surface forbidden CRD access, got %v", err)
	}
}

func TestStatusProjectorDefaultsAndAppsv1Unused(t *testing.T) {
	// Ensure Deployment resources in snapshot labels project deterministically.
	snap := &v1alpha1.DiscoverySnapshot{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Status: v1alpha1.DiscoverySnapshotStatus{
			ObservedAt: metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
			Resources: []v1alpha1.DiscoveredResource{
				{Kind: v1alpha1.ResourceKindStatefulSet, Namespace: "ns", Name: "db", Status: "1/1"},
				{Kind: v1alpha1.ResourceKindDaemonSet, Namespace: "ns", Name: "agent", Status: "3/3"},
				{Kind: v1alpha1.ResourceKindService, Namespace: "ns", Name: "svc", Status: "ClusterIP"},
			},
		},
	}
	cl := newMCClient(t, snap)
	status, err := (&StatusProjector{Client: cl}).GetOperatorStatus(context.Background())
	if err != nil {
		t.Fatalf("projection: %v", err)
	}
	if len(status.Workloads) != 2 {
		t.Fatalf("services must not be workloads; expected 2 workloads, got %d", len(status.Workloads))
	}
	for _, w := range status.Workloads {
		if w.CPU != "unknown" || w.Risk != "unknown" || w.TenantId != "" {
			t.Fatalf("default workload fields wrong: %+v", w)
		}
	}
}
