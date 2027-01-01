package controller

import (
	"context"

	logr "github.com/go-logr/logr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
)

// WebhookRegistrationSingletonRequest is the fixed reconcile request the
// controller uses: the registration CR set is cluster-wide (functional spec
// §8.8 — one webhook endpoint handles all scopes), so every SecurityPolicy
// event maps to this single request.
var WebhookRegistrationSingletonRequest = ctrl.Request{}

// WebhookRegistrationReconciler keeps the U5 AdmissionWebhookRegistration CRs
// in sync with the SecurityPolicy lifecycle (plan Task 2.3, BR1.3):
//
//   - any Active SecurityPolicy → the validating registration exists;
//   - no Active SecurityPolicy → both registrations are removed;
//   - any Active policy with decisionMode=Warn → the mutating registration
//     exists (it adds warning annotations); otherwise it is removed.
//
// The CA bundle reference is re-resolved from OperatorCore on every ensure so
// CA rotation is picked up (the resolver reads the OperatorCore CA
// ConfigMap/Secret reference); in-place CA updates behind a stable reference
// name require no registration change.
type WebhookRegistrationReconciler struct {
	Client       client.Client
	Registration *RegistrationManager
	Config       ConfigProvider
	Clock        ports.Clock
	Log          logr.Logger
}

func (r *WebhookRegistrationReconciler) logger() logr.Logger {
	if r.Log.GetSink() != nil {
		return r.Log
	}
	return log.Log.WithName("securitypolicy-webhook-registration")
}

// Reconcile computes the desired registration state from the current set of
// Active SecurityPolicies and applies it.
func (r *WebhookRegistrationReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	lvl := r.logger()
	list := &v1alpha1.SecurityPolicyList{}
	if err := r.Client.List(ctx, list); err != nil {
		return ctrl.Result{}, err
	}
	activeAny, warnAny := false, false
	for i := range list.Items {
		p := list.Items[i]
		if !p.DeletionTimestamp.IsZero() || !evaluation.IsActive(p) {
			continue
		}
		activeAny = true
		if p.Spec.DecisionMode == v1alpha1.DecisionModeWarn {
			warnAny = true
		}
	}

	if r.Registration == nil {
		return ctrl.Result{}, nil
	}
	// Timeout/replicas follow OperatorConfig when present (BR10.1).
	applyConfiguredLimits(ctx, r, r.Registration)

	if !activeAny {
		// Last policy removed: unregister both webhook configurations.
		if err := r.Registration.DeleteValidating(ctx); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Registration.DeleteMutating(ctx); err != nil {
			return ctrl.Result{}, err
		}
		lvl.Info("no active security policies; webhook registrations removed")
		return ctrl.Result{}, nil
	}

	if _, err := r.Registration.EnsureValidating(ctx); err != nil {
		return ctrl.Result{}, err
	}
	if warnAny {
		if _, err := r.Registration.EnsureMutating(ctx); err != nil {
			return ctrl.Result{}, err
		}
	} else if err := r.Registration.DeleteMutating(ctx); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// applyConfiguredLimits copies webhook timeout/replicas from the resolved
// OperatorConfig section into the registration manager.
func applyConfiguredLimits(ctx context.Context, r *WebhookRegistrationReconciler, mgr *RegistrationManager) {
	if r.Config == nil {
		return
	}
	cfg, err := ResolvedSecurityPolicyEngineConfig(ctx, r.Config)
	if err != nil || cfg == nil || cfg.Webhook == nil {
		return
	}
	if cfg.Webhook.TimeoutSeconds > 0 {
		mgr.TimeoutSeconds = cfg.Webhook.TimeoutSeconds
	}
	if cfg.Webhook.Replicas >= v1alpha1.MinWebhookReplicas {
		mgr.Replicas = cfg.Webhook.Replicas
	}
}

// enqueueSingleton maps any watched object to the singleton registration
// request.
func enqueueSingleton(_ context.Context, _ client.Object) []ctrl.Request {
	return []ctrl.Request{WebhookRegistrationSingletonRequest}
}

// SetupWithManager registers the webhook registration controller, watching
// SecurityPolicy create/update/delete (plan Task 2.3).
func (r *WebhookRegistrationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("securitypolicy-webhook-registration")
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("securitypolicy-webhook-registration").
		Watches(&v1alpha1.SecurityPolicy{}, handler.EnqueueRequestsFromMapFunc(enqueueSingleton)).
		Complete(r)
}
