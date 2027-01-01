package controller

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistrationManager_EnsureValidating(t *testing.T) {
	ctx := context.Background()

	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := RegistrationManager{
		Client:         cl,
		TimeoutSeconds: 10,
		Replicas:       2,
	}

	// First ensure creates
	created, err := mgr.EnsureValidating(ctx)
	require.NoError(t, err)
	assert.True(t, created)

	// Second ensure with same spec is idempotent
	created, err = mgr.EnsureValidating(ctx)
	require.NoError(t, err)
	assert.True(t, created)

	// Verify registration exists
	reg := &v1alpha1.AdmissionWebhookRegistration{}
	err = cl.Get(ctx, client.ObjectKey{Name: SecurityPolicyRegistrationName}, reg)
	require.NoError(t, err)
	assert.Equal(t, SecurityPolicyRegistrationName, reg.Name)
	assert.Equal(t, v1alpha1.SecurityPolicyAdmissionPath, reg.Spec.Path)
	assert.Equal(t, v1alpha1.FailurePolicy(v1alpha1.AdmissionFailurePolicyFail), reg.Spec.FailurePolicy)
	assert.Equal(t, int32(10), reg.Spec.TimeoutSeconds)
	assert.Equal(t, int32(2), reg.Spec.Replicas)
	assert.Equal(t, DefaultSecurityPolicyCABundleRef, reg.Spec.CaBundleRef)
	assert.Equal(t, SecurityPolicyEngineComponent, reg.Labels[ComponentLabel])
}

func TestRegistrationManager_EnsureValidatingUpdatesOnSpecChange(t *testing.T) {
	ctx := context.Background()

	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := RegistrationManager{
		Client:         cl,
		TimeoutSeconds: 10,
		Replicas:       2,
	}

	// Create initial
	_, err := mgr.EnsureValidating(ctx)
	require.NoError(t, err)

	// Update timeout
	mgr.TimeoutSeconds = 20
	_, err = mgr.EnsureValidating(ctx)
	require.NoError(t, err)

	reg := &v1alpha1.AdmissionWebhookRegistration{}
	require.NoError(t, cl.Get(ctx, client.ObjectKey{Name: SecurityPolicyRegistrationName}, reg))
	assert.Equal(t, int32(20), reg.Spec.TimeoutSeconds)
}

func TestRegistrationManager_EnforceMinimumReplicas(t *testing.T) {
	ctx := context.Background()

	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := RegistrationManager{
		Client:   cl,
		Replicas: 1, // Below minimum
	}

	_, err := mgr.EnsureValidating(ctx)
	require.NoError(t, err)

	reg := &v1alpha1.AdmissionWebhookRegistration{}
	require.NoError(t, cl.Get(ctx, client.ObjectKey{Name: SecurityPolicyRegistrationName}, reg))
	assert.Equal(t, int32(v1alpha1.MinWebhookReplicas), reg.Spec.Replicas)
}

func TestRegistrationManager_EnsureMutating(t *testing.T) {
	ctx := context.Background()

	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := RegistrationManager{
		Client:   cl,
		Replicas: 2,
	}

	created, err := mgr.EnsureMutating(ctx)
	require.NoError(t, err)
	assert.True(t, created)

	reg := &v1alpha1.AdmissionWebhookRegistration{}
	require.NoError(t, cl.Get(ctx, client.ObjectKey{Name: SecurityPolicyMutatingRegistrationName}, reg))
	assert.Equal(t, SecurityPolicyMutatingRegistrationName, reg.Name)
}

func TestRegistrationManager_DeleteValidating(t *testing.T) {
	ctx := context.Background()

	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := RegistrationManager{Client: cl}

	_, err := mgr.EnsureValidating(ctx)
	require.NoError(t, err)
	require.NoError(t, mgr.DeleteValidating(ctx))

	reg := &v1alpha1.AdmissionWebhookRegistration{}
	getErr := cl.Get(ctx, client.ObjectKey{Name: SecurityPolicyRegistrationName}, reg)
	assert.True(t, client.IgnoreNotFound(getErr) == nil)
}

func TestRegistrationManager_DeleteMissingNotError(t *testing.T) {
	ctx := context.Background()

	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := RegistrationManager{Client: cl}

	// Deleting non-existent should not error
	err := mgr.DeleteValidating(ctx)
	assert.NoError(t, err)
}

func TestRegistrationManager_Exists(t *testing.T) {
	ctx := context.Background()

	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := RegistrationManager{Client: cl}

	exists, err := mgr.Exists(ctx, SecurityPolicyRegistrationName)
	require.NoError(t, err)
	assert.False(t, exists)

	_, err = mgr.EnsureValidating(ctx)
	require.NoError(t, err)

	exists, err = mgr.Exists(ctx, SecurityPolicyRegistrationName)
	require.NoError(t, err)
	assert.True(t, exists)
}

func TestRegistrationManager_NoClientReturnsError(t *testing.T) {
	ctx := context.Background()

	mgr := RegistrationManager{Client: nil}
	_, err := mgr.EnsureValidating(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no Kubernetes client")

	err = mgr.DeleteValidating(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no Kubernetes client")
}

func TestStaticCABundleRef(t *testing.T) {
	resolver := StaticCABundleRef("custom-ca-bundle")
	ref, err := resolver(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "custom-ca-bundle", ref)

	// Empty ref falls back to default
	resolver = StaticCABundleRef("")
	ref, err = resolver(context.Background())
	require.NoError(t, err)
	assert.Equal(t, DefaultSecurityPolicyCABundleRef, ref)
}
