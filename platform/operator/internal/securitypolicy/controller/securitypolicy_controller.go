package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"

	logr "github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
)

// SecurityPolicyFinalizer guards webhook unregistration on SecurityPolicy
// deletion (plan Task 2.1, step 6).
const SecurityPolicyFinalizer = "monitoring.platform.io/securitypolicy-finalizer"

// Reason constants for U5 conditions.
const (
	ReasonPolicyActive              = "PolicyActive"
	ReasonPolicySuspended           = "PolicySuspended"
	ReasonPolicyInvalid             = "PolicyInvalid"
	ReasonPriorityConflict          = "PriorityConflict"
	ReasonWebhookRegistered         = "WebhookRegistered"
	ReasonWebhookUnregistered       = "WebhookUnregistered"
	ReasonWebhookRegistrationFailed = "WebhookRegistrationFailed"
)

// SecurityPolicyReconciler reconciles SecurityPolicy objects (functional spec
// §6.1): it validates the spec (defense in depth), maintains the in-memory
// policy cache, drives the lifecycle phase, registers/unregisters the U5
// admission webhook through OperatorCore (Contract 4) and reports status.
type SecurityPolicyReconciler struct {
	Client       client.Client
	Cache        *evaluation.PolicyCache
	Registration *RegistrationManager
	Config       ConfigProvider
	Clock        ports.Clock
	Log          logr.Logger
}

func (r *SecurityPolicyReconciler) logger() logr.Logger {
	if r.Log.GetSink() != nil {
		return r.Log
	}
	return log.Log.WithName("securitypolicy")
}

func (r *SecurityPolicyReconciler) now() metav1.Time {
	if r.Clock != nil {
		return metav1.NewTime(r.Clock.Now().UTC())
	}
	return metav1.Now()
}

// Reconcile implements the SecurityPolicy reconcile loop.
func (r *SecurityPolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	lvl := r.logger()
	policy := &v1alpha1.SecurityPolicy{}
	if err := r.Client.Get(ctx, req.NamespacedName, policy); err != nil {
		if apierrors.IsNotFound(err) {
			// Deleted (or gone): drop it from the cache; the registration
			// controller unregisters the webhook when no Active policy remains.
			if r.Cache != nil {
				r.Cache.Delete(req.Name)
			}
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// Deletion path: cache out, unregister when last in scope, drop finalizer.
	if !policy.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, policy)
	}

	// Defense in depth: the CRD webhook validated at admission, re-validate.
	if err := policy.Spec.Validate(); err != nil {
		if r.Cache != nil {
			r.Cache.Delete(policy.PolicyUID())
			r.Cache.Delete(policy.Name)
		}
		return ctrl.Result{}, r.markInvalid(ctx, policy, err)
	}

	// BR1.2: priority must be unique per (scope, tenantRef, kind).
	if conflict, err := r.priorityConflict(ctx, policy); err != nil {
		return ctrl.Result{}, err
	} else if conflict != nil {
		if r.Cache != nil {
			r.Cache.Delete(policy.PolicyUID())
			r.Cache.Delete(policy.Name)
		}
		return ctrl.Result{}, r.markPriorityConflict(ctx, policy, conflict)
	}

	// Finalizer ensures webhook cleanup on DELETE.
	if !controllerutil.ContainsFinalizer(policy, SecurityPolicyFinalizer) {
		updated := policy.DeepCopy()
		controllerutil.AddFinalizer(updated, SecurityPolicyFinalizer)
		if err := r.Client.Update(ctx, updated); err != nil {
			return ctrl.Result{}, err
		}
		policy = updated
	}

	// Suspended policies are not enforceable: keep them out of the cache.
	if policy.Status.Phase == v1alpha1.PolicyPhaseSuspended {
		if r.Cache != nil {
			r.Cache.Delete(policy.PolicyUID())
			r.Cache.Delete(policy.Name)
		}
		return ctrl.Result{}, r.updateStatus(ctx, policy, v1alpha1.PolicyPhaseSuspended, false,
			v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonPolicySuspended,
				"policy is suspended; it does not participate in admission evaluation", r.now().Time))
	}

	// Active: populate the cache and ensure the webhook registration.
	if r.Cache != nil {
		r.Cache.Upsert(*policy.DeepCopy())
	}
	webhookRegistered := false
	if r.Registration != nil {
		registered, err := r.Registration.EnsureValidating(ctx)
		if err != nil {
			lvl.Error(err, "webhook registration ensure failed; policy remains pending enforcement")
			return ctrl.Result{}, r.updateStatus(ctx, policy, v1alpha1.PolicyPhaseActive, false,
				v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonWebhookRegistrationFailed,
					err.Error(), r.now().Time))
		}
		webhookRegistered = registered
	}
	lvl.Info("security policy reconciled", "policy", policy.Name, "kind", policy.Spec.Kind,
		"scope", policy.Spec.Scope, "phase", policy.Status.Phase, "webhookRegistered", webhookRegistered)
	return ctrl.Result{}, r.updateStatus(ctx, policy, v1alpha1.PolicyPhaseActive, webhookRegistered,
		v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonPolicyActive,
			"policy is active and enforcing", r.now().Time))
}

// reconcileDelete handles the deletion path: cache eviction, webhook
// unregistration when no Active policy remains and finalizer removal.
func (r *SecurityPolicyReconciler) reconcileDelete(ctx context.Context, policy *v1alpha1.SecurityPolicy) (ctrl.Result, error) {
	if r.Cache != nil {
		r.Cache.Delete(policy.PolicyUID())
		r.Cache.Delete(policy.Name)
	}
	if r.Registration != nil {
		remaining, err := r.activePolicyCount(ctx)
		if err != nil {
			return ctrl.Result{}, err
		}
		if remaining == 0 {
			// Last policy in scope: unregister both webhook configurations.
			if err := r.Registration.DeleteValidating(ctx); err != nil {
				return ctrl.Result{}, err
			}
			if err := r.Registration.DeleteMutating(ctx); err != nil {
				return ctrl.Result{}, err
			}
		}
	}
	if controllerutil.ContainsFinalizer(policy, SecurityPolicyFinalizer) {
		updated := policy.DeepCopy()
		controllerutil.RemoveFinalizer(updated, SecurityPolicyFinalizer)
		if err := r.Client.Update(ctx, updated); err != nil {
			if apierrors.IsNotFound(err) {
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, nil
}

// activePolicyCount counts SecurityPolicies currently enforceable (phase
// Active or unset phase, not suspended/failed).
func (r *SecurityPolicyReconciler) activePolicyCount(ctx context.Context) (int, error) {
	list := &v1alpha1.SecurityPolicyList{}
	if err := r.Client.List(ctx, list); err != nil {
		return 0, err
	}
	count := 0
	for i := range list.Items {
		p := list.Items[i]
		if !p.DeletionTimestamp.IsZero() {
			continue
		}
		if evaluation.IsActive(list.Items[i]) {
			count++
		}
	}
	return count, nil
}

// priorityConflict reports another Active policy sharing the same
// (scope, tenantRef, kind, priority) tuple (BR1.2).
func (r *SecurityPolicyReconciler) priorityConflict(ctx context.Context, policy *v1alpha1.SecurityPolicy) (*v1alpha1.SecurityPolicy, error) {
	list := &v1alpha1.SecurityPolicyList{}
	if err := r.Client.List(ctx, list); err != nil {
		return nil, err
	}
	for i := range list.Items {
		other := list.Items[i]
		if other.Name == policy.Name && other.UID == policy.UID {
			continue
		}
		if !evaluation.IsActive(other) {
			continue
		}
		if other.Spec.Kind == policy.Spec.Kind &&
			other.Spec.Scope == policy.Spec.Scope &&
			other.Spec.TenantRef == policy.Spec.TenantRef &&
			other.Spec.Priority == policy.Spec.Priority {
			return &other, nil
		}
	}
	return nil, nil
}

// markInvalid records a terminal Failed status for an invalid spec.
func (r *SecurityPolicyReconciler) markInvalid(ctx context.Context, policy *v1alpha1.SecurityPolicy, cause error) error {
	msg := fmt.Sprintf("invalid SecurityPolicy spec: %v", cause)
	r.logger().Error(cause, "security policy spec invalid; policy marked Failed")
	return r.updateStatus(ctx, policy, v1alpha1.PolicyPhaseFailed, false,
		v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonPolicyInvalid, msg, r.now().Time))
}

// markPriorityConflict records a Failed status for a priority collision.
func (r *SecurityPolicyReconciler) markPriorityConflict(ctx context.Context, policy *v1alpha1.SecurityPolicy, conflict *v1alpha1.SecurityPolicy) error {
	msg := fmt.Sprintf("priority %d for kind %q scope %q tenant %q is already used by SecurityPolicy %q",
		policy.Spec.Priority, policy.Spec.Kind, policy.Spec.Scope, policy.Spec.TenantRef, conflict.Name)
	r.logger().Info("security policy priority conflict; policy marked Failed", "policy", policy.Name, "conflict", conflict.Name)
	return r.updateStatus(ctx, policy, v1alpha1.PolicyPhaseFailed, false,
		v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonPriorityConflict, msg, r.now().Time))
}

// updateStatus writes phase, webhookRegistered and conditions, bumping
// observedGeneration. Status writes are best-effort idempotent: a conflict is
// re-read and retried once.
func (r *SecurityPolicyReconciler) updateStatus(ctx context.Context, policy *v1alpha1.SecurityPolicy,
	phase v1alpha1.PolicyPhase, webhookRegistered bool, conds ...v1alpha1.OperatorCondition) error {
	if policy.Status.Phase == phase && policy.Status.WebhookRegistered == webhookRegistered &&
		policy.Status.ObservedGeneration == policy.Generation && conditionsEqual(policy.Status.Conditions, conds) {
		return nil
	}
	updated := policy.DeepCopy()
	updated.Status.Phase = phase
	updated.Status.WebhookRegistered = webhookRegistered
	updated.Status.ObservedGeneration = updated.Generation
	for _, c := range conds {
		updated.Status.Conditions, _ = v1alpha1.SetCondition(updated.Status.Conditions, c)
	}
	if err := r.Client.Status().Update(ctx, updated); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		if apierrors.IsConflict(err) {
			fresh := &v1alpha1.SecurityPolicy{}
			if getErr := r.Client.Get(ctx, client.ObjectKeyFromObject(policy), fresh); getErr != nil {
				return err
			}
			fresh.Status.Phase = phase
			fresh.Status.WebhookRegistered = webhookRegistered
			fresh.Status.ObservedGeneration = fresh.Generation
			for _, c := range conds {
				fresh.Status.Conditions, _ = v1alpha1.SetCondition(fresh.Status.Conditions, c)
			}
			return r.Client.Status().Update(ctx, fresh)
		}
		return err
	}
	return nil
}

func conditionsEqual(have, want []v1alpha1.OperatorCondition) bool {
	if len(have) != len(want) {
		return false
	}
	for i := range have {
		if !have[i].Equal(want[i]) {
			return false
		}
	}
	return true
}

// SortedPolicyNames returns policy names in evaluation order (ascending
// priority, then name) — shared by tests and diagnostics.
func SortedPolicyNames(policies []v1alpha1.SecurityPolicy) []string {
	sorted := append([]v1alpha1.SecurityPolicy(nil), policies...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Spec.Priority != sorted[j].Spec.Priority {
			return sorted[i].Spec.Priority < sorted[j].Spec.Priority
		}
		return sorted[i].Name < sorted[j].Name
	})
	out := make([]string, 0, len(sorted))
	for _, p := range sorted {
		out = append(out, p.Name)
	}
	return out
}

// PolicyScopeKey builds the BR1.2 uniqueness key for a policy.
func PolicyScopeKey(p v1alpha1.SecurityPolicy) string {
	return strings.Join([]string{string(p.Spec.Scope), p.Spec.TenantRef, string(p.Spec.Kind)}, "|")
}

// SetupWithManager registers the SecurityPolicy controller.
func (r *SecurityPolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("securitypolicy")
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("securitypolicy").
		For(&v1alpha1.SecurityPolicy{}).
		Complete(r)
}
