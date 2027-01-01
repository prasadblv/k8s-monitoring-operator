package controller

import (
	"context"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockRegistry implements the minimal SPI registry interface for testing.
type mockRegistry struct {
	builtins map[string]bool
	externals map[string]bool
	health    map[string]error
}

func newMockRegistry() *mockRegistry {
	return &mockRegistry{
		builtins:  map[string]bool{"pod-security": true, "workload-admission": true},
		externals: map[string]bool{},
		health:    map[string]error{},
	}
}

func (m *mockRegistry) Get(name string) (Evaluator, bool) { return nil, m.builtins[name] || m.externals[name] }
func (m *mockRegistry) IsBuiltin(name string) bool { return m.builtins[name] }
func (m *mockRegistry) RegisterExternal(name string, e Evaluator) error { m.externals[name] = true; return nil }
func (m *mockRegistry) ReplaceExternal(name string, e Evaluator) error { m.externals[name] = true; return nil }
func (m *mockRegistry) UnregisterExternal(name string) { delete(m.externals, name); delete(m.health, name) }
func (m *mockRegistry) SetHealth(name string, err error) { m.health[name] = err }

func TestSecurityPolicyEvaluatorReconciler_ReconcileBuiltIn_Success(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	reg := newMockRegistry()

	// Create built-in evaluator CR
	ev := &v1alpha1.SecurityPolicyEvaluator{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-security"},
		Spec: v1alpha1.SecurityPolicyEvaluatorSpec{
			Type: v1alpha1.EvaluatorTypeBuiltIn,
		},
	}
	require.NoError(t, cl.Create(ctx, ev))

	reconciler := &SecurityPolicyEvaluatorReconciler{
		Client:   cl,
		Registry: reg,
	}

	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ev)})
	require.NoError(t, err)

	// Verify status updated
	updated := &v1alpha1.SecurityPolicyEvaluator{}
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(ev), updated))
	assert.Equal(t, v1alpha1.EvaluatorPhaseReady, updated.Status.Phase)
	assert.NotNil(t, updated.Status.HealthCheck)
}

func TestSecurityPolicyEvaluatorReconciler_ReconcileBuiltIn_NotFound(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	reg := newMockRegistry()

	reconciler := &SecurityPolicyEvaluatorReconciler{
		Client:   cl,
		Registry: reg,
	}

	// Reconcile non-existent evaluator - should not error
	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Name: "non-existent"}})
	require.NoError(t, err)
}

func TestSecurityPolicyEvaluatorReconciler_ReconcileExternal_Success(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	reg := newMockRegistry()

	// Mock health checker that always succeeds
	healthChecker := HealthCheckerFunc(func(ctx context.Context, endpoint string) error {
		return nil
	})

	ev := &v1alpha1.SecurityPolicyEvaluator{
		ObjectMeta: metav1.ObjectMeta{Name: "my-external"},
		Spec: v1alpha1.SecurityPolicyEvaluatorSpec{
			Type:     v1alpha1.EvaluatorTypeExternal,
			Endpoint: "https://example.com/evaluate",
		},
	}
	require.NoError(t, cl.Create(ctx, ev))

	reconciler := &SecurityPolicyEvaluatorReconciler{
		Client:        cl,
		Registry:      reg,
		HealthChecker: healthChecker,
	}

	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ev)})
	require.NoError(t, err)

	// Verify status updated
	updated := &v1alpha1.SecurityPolicyEvaluator{}
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(ev), updated))
	assert.Equal(t, v1alpha1.EvaluatorPhaseReady, updated.Status.Phase)
	assert.True(t, reg.externals["my-external"])
}

func TestSecurityPolicyEvaluatorReconciler_ReconcileExternal_HealthCheckFails(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	reg := newMockRegistry()

	// Mock health checker that fails
	healthChecker := HealthCheckerFunc(func(ctx context.Context, endpoint string) error {
		return fmt.Errorf("health check failed")
	})

	ev := &v1alpha1.SecurityPolicyEvaluator{
		ObjectMeta: metav1.ObjectMeta{Name: "unhealthy-external"},
		Spec: v1alpha1.SecurityPolicyEvaluatorSpec{
			Type:     v1alpha1.EvaluatorTypeExternal,
			Endpoint: "https://example.com/evaluate",
		},
	}
	require.NoError(t, cl.Create(ctx, ev))

	reconciler := &SecurityPolicyEvaluatorReconciler{
		Client:        cl,
		Registry:      reg,
		HealthChecker: healthChecker,
	}

	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ev)})
	require.NoError(t, err)

	// Verify status updated to NotReady
	updated := &v1alpha1.SecurityPolicyEvaluator{}
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(ev), updated))
	assert.Equal(t, v1alpha1.EvaluatorPhaseNotReady, updated.Status.Phase)
	assert.False(t, reg.externals["unhealthy-external"])
}

func TestSecurityPolicyEvaluatorReconciler_RejectsBuiltinOverride(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	reg := newMockRegistry()

	ev := &v1alpha1.SecurityPolicyEvaluator{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-security"},
		Spec: v1alpha1.SecurityPolicyEvaluatorSpec{
			Type:     v1alpha1.EvaluatorTypeExternal,
			Endpoint: "https://example.com/evaluate",
		},
	}
	require.NoError(t, cl.Create(ctx, ev))

	reconciler := &SecurityPolicyEvaluatorReconciler{
		Client:   cl,
		Registry: reg,
	}

	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ev)})
	require.NoError(t, err)

	// Verify status updated to Failed
	updated := &v1alpha1.SecurityPolicyEvaluator{}
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(ev), updated))
	assert.Equal(t, v1alpha1.EvaluatorPhaseFailed, updated.Status.Phase)
}

func TestSecurityPolicyEvaluatorReconciler_DeleteExternal(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	reg := newMockRegistry()

	// Pre-register external
	reg.RegisterExternal("to-delete", nil)

	ev := &v1alpha1.SecurityPolicyEvaluator{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "to-delete",
			DeletionTimestamp: &metav1.Time{Time: time.Now()},
		},
		Spec: v1alpha1.SecurityPolicyEvaluatorSpec{
			Type:     v1alpha1.EvaluatorTypeExternal,
			Endpoint: "https://example.com/evaluate",
		},
	}
	require.NoError(t, cl.Create(ctx, ev))

	reconciler := &SecurityPolicyEvaluatorReconciler{
		Client:   cl,
		Registry: reg,
	}

	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ev)})
	require.NoError(t, err)

	// External should be unregistered
	assert.False(t, reg.externals["to-delete"])
}

func TestSecurityPolicyEvaluatorReconciler_InvalidType(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	reg := newMockRegistry()

	ev := &v1alpha1.SecurityPolicyEvaluator{
		ObjectMeta: metav1.ObjectMeta{Name: "invalid-type"},
		Spec: v1alpha1.SecurityPolicyEvaluatorSpec{
			Type: "InvalidType",
		},
	}
	require.NoError(t, cl.Create(ctx, ev))

	reconciler := &SecurityPolicyEvaluatorReconciler{
		Client:   cl,
		Registry: reg,
	}

	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ev)})
	require.NoError(t, err)

	updated := &v1alpha1.SecurityPolicyEvaluator{}
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(ev), updated))
	assert.Equal(t, v1alpha1.EvaluatorPhaseFailed, updated.Status.Phase)
}

func TestDefaultExternalHealthChecker(t *testing.T) {
	ctx := context.Background()
	checker := defaultExternalHealthChecker{}

	// This will fail because no server is running, but we test the code path
	err := checker.HealthCheck(ctx, "https://example.com")
	require.Error(t, err)
}

func TestEvaluatorHealthCheckerFunc(t *testing.T) {
	checker := HealthCheckerFunc(func(ctx context.Context, endpoint string) error {
		return fmt.Errorf("mock error")
	})

	err := checker.HealthCheck(ctx, "https://example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mock error")
}
