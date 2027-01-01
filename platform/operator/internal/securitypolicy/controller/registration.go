package controller

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// U5 webhook registration constants (Contract 4, functional spec §8.8).
const (
	// SecurityPolicyRegistrationName is the validating AdmissionWebhookRegistration
	// name managed for the SecurityPolicyEngine webhook endpoint.
	SecurityPolicyRegistrationName = "security-policy-engine"
	// SecurityPolicyMutatingRegistrationName is the mutating registration name,
	// ensured only while an Active policy with decisionMode=Warn exists. Both
	// registrations serve the same endpoint path; the API server applies the
	// annotation patch only through the mutating configuration.
	SecurityPolicyMutatingRegistrationName = "security-policy-engine-mutating"
	// DefaultSecurityPolicyCABundleRef is the OperatorCore CA bundle reference
	// injected into the registration when OperatorConfig names none.
	DefaultSecurityPolicyCABundleRef = "operator-core-webhook-ca"
	// SystemPolicyLabel marks system-owned (secure-by-default) SecurityPolicies.
	SystemPolicyLabel = "monitoring.platform.io/system"
	// ComponentLabel identifies the owning component on system objects.
	ComponentLabel = "monitoring.platform.io/component"
	// SecurityPolicyEngineComponent is the component label value.
	SecurityPolicyEngineComponent = "security-policy-engine"
)

// CABundleRefResolver resolves the OperatorCore CA bundle reference injected
// into AdmissionWebhookRegistration.spec.caBundleRef. It is re-resolved on
// every ensure so OperatorCore CA rotation (which may move the reference to a
// new Secret/ConfigMap name) is picked up without a restart; an in-place CA
// update behind the same reference name needs no registration change.
type CABundleRefResolver func(ctx context.Context) (string, error)

// StaticCABundleRef returns a fixed reference (tests, simple wiring).
func StaticCABundleRef(ref string) CABundleRefResolver {
	return func(context.Context) (string, error) {
		if ref == "" {
			return DefaultSecurityPolicyCABundleRef, nil
		}
		return ref, nil
	}
}

// RegistrationManager creates and removes the U5 AdmissionWebhookRegistration
// CRs (plan Task 2.3). The registration spec always carries failurePolicy=Fail,
// timeoutSeconds and replicas >= 2 per Contract 4 invariants.
type RegistrationManager struct {
	Client client.Client
	// TimeoutSeconds bounds the webhook call (default 10).
	TimeoutSeconds int32
	// Replicas is the webhook replica count (minimum 2, default 2).
	Replicas int32
	// CABundleRef resolves the CA bundle reference; nil uses the default.
	CABundleRef CABundleRefResolver
}

// registrationSpec builds the registration spec with defaults applied.
func (m *RegistrationManager) registrationSpec(ctx context.Context, name string) (v1alpha1.AdmissionWebhookRegistrationSpec, error) {
	timeout := m.TimeoutSeconds
	if timeout <= 0 {
		timeout = v1alpha1.DefaultWebhookTimeout
	}
	replicas := m.Replicas
	if replicas < v1alpha1.MinWebhookReplicas {
		replicas = v1alpha1.MinWebhookReplicas
	}
	caRef := DefaultSecurityPolicyCABundleRef
	if m.CABundleRef != nil {
		resolved, err := m.CABundleRef(ctx)
		if err != nil {
			return v1alpha1.AdmissionWebhookRegistrationSpec{}, fmt.Errorf("resolve CA bundle reference: %w", err)
		}
		if resolved != "" {
			caRef = resolved
		}
	}
	spec := v1alpha1.AdmissionWebhookRegistrationSpec{
		Name:           name,
		Path:           v1alpha1.SecurityPolicyAdmissionPath,
		FailurePolicy:  v1alpha1.AdmissionFailurePolicyFail,
		TimeoutSeconds: timeout,
		Replicas:       replicas,
		CaBundleRef:    caRef,
	}
	if err := spec.Validate(); err != nil {
		return spec, fmt.Errorf("invalid U5 webhook registration spec: %w", err)
	}
	return spec, nil
}

// Ensure creates or updates the named registration so it matches the current
// desired spec. It returns true when the registration exists afterwards.
func (m *RegistrationManager) Ensure(ctx context.Context, name string) (bool, error) {
	if m.Client == nil {
		return false, errors.New("registration manager has no Kubernetes client")
	}
	spec, err := m.registrationSpec(ctx, name)
	if err != nil {
		return false, err
	}
	existing := &v1alpha1.AdmissionWebhookRegistration{}
	err = m.Client.Get(ctx, client.ObjectKey{Name: name}, existing)
	if err == nil {
		if existing.Spec.Path == spec.Path &&
			existing.Spec.FailurePolicy == spec.FailurePolicy &&
			existing.Spec.TimeoutSeconds == spec.TimeoutSeconds &&
			existing.Spec.Replicas == spec.Replicas &&
			existing.Spec.CaBundleRef == spec.CaBundleRef {
			return true, nil
		}
		updated := existing.DeepCopy()
		updated.Spec = spec
		if err := m.Client.Update(ctx, updated); err != nil {
			return false, fmt.Errorf("update webhook registration %s: %w", name, err)
		}
		return true, nil
	}
	if !apierrors.IsNotFound(err) {
		return false, err
	}
	created := &v1alpha1.AdmissionWebhookRegistration{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{ComponentLabel: SecurityPolicyEngineComponent},
		},
		Spec: spec,
	}
	if err := m.Client.Create(ctx, created); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return true, nil
		}
		return false, fmt.Errorf("create webhook registration %s: %w", name, err)
	}
	return true, nil
}

// EnsureValidating ensures the validating registration.
func (m *RegistrationManager) EnsureValidating(ctx context.Context) (bool, error) {
	return m.Ensure(ctx, SecurityPolicyRegistrationName)
}

// EnsureMutating ensures the mutating registration (Warn-mode annotation
// webhook, plan Task 3.3).
func (m *RegistrationManager) EnsureMutating(ctx context.Context) (bool, error) {
	return m.Ensure(ctx, SecurityPolicyMutatingRegistrationName)
}

// Delete removes a registration; a missing registration is not an error.
func (m *RegistrationManager) Delete(ctx context.Context, name string) error {
	if m.Client == nil {
		return errors.New("registration manager has no Kubernetes client")
	}
	existing := &v1alpha1.AdmissionWebhookRegistration{}
	err := m.Client.Get(ctx, client.ObjectKey{Name: name}, existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if err := m.Client.Delete(ctx, existing); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete webhook registration %s: %w", name, err)
	}
	return nil
}

// DeleteValidating removes the validating registration.
func (m *RegistrationManager) DeleteValidating(ctx context.Context) error {
	return m.Delete(ctx, SecurityPolicyRegistrationName)
}

// DeleteMutating removes the mutating registration.
func (m *RegistrationManager) DeleteMutating(ctx context.Context) error {
	return m.Delete(ctx, SecurityPolicyMutatingRegistrationName)
}

// Exists reports whether the named registration exists.
func (m *RegistrationManager) Exists(ctx context.Context, name string) (bool, error) {
	existing := &v1alpha1.AdmissionWebhookRegistration{}
	err := m.Client.Get(ctx, client.ObjectKey{Name: name}, existing)
	if err == nil {
		return true, nil
	}
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	return false, err
}
