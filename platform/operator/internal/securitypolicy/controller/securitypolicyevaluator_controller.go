package controller

import (
	"context"
	"fmt"

	logr "github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi/external"
)

// Reason constants for evaluator conditions.
const (
	ReasonEvaluatorReady            = "EvaluatorReady"
	ReasonEvaluatorNotReady         = "EvaluatorNotReady"
	ReasonEvaluatorBuiltinOK        = "BuiltinEvaluatorVerified"
	ReasonEvaluatorOverrideRejected = "BuiltinOverrideRejected"
	ReasonEvaluatorInvalid          = "EvaluatorInvalid"
)

// EvaluatorHealthChecker health-checks an external evaluator endpoint (the
// adapter's GET /health, functional spec §8.6). It is injectable for tests.
type EvaluatorHealthChecker interface {
	HealthCheck(ctx context.Context, endpoint string) error
}

// HealthCheckerFunc adapts a function to EvaluatorHealthChecker.
type HealthCheckerFunc func(ctx context.Context, endpoint string) error

// HealthCheck calls f.
func (f HealthCheckerFunc) HealthCheck(ctx context.Context, endpoint string) error {
	return f(ctx, endpoint)
}

// SecurityPolicyEvaluatorReconciler reconciles SecurityPolicyEvaluator
// objects (functional spec §6.2): built-in evaluators are verified as
// compiled into the binary, external evaluators are health-checked and
// registered into the SPI registry, and built-in name overrides are rejected
// (override protection, plan Task 2.2).
type SecurityPolicyEvaluatorReconciler struct {
	Client        client.Client
	Registry      *spi.Registry
	HealthChecker EvaluatorHealthChecker
	Clock         ports.Clock
	Log           logr.Logger
}

func (r *SecurityPolicyEvaluatorReconciler) logger() logr.Logger {
	if r.Log.GetSink() != nil {
		return r.Log
	}
	return log.Log.WithName("securitypolicyevaluator")
}

// Reconcile implements the SecurityPolicyEvaluator reconcile loop.
func (r *SecurityPolicyEvaluatorReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	lvl := r.logger()
	ev := &v1alpha1.SecurityPolicyEvaluator{}
	if err := r.Client.Get(ctx, req.NamespacedName, ev); err != nil {
		if apierrors.IsNotFound(err) {
			// Deleted: deregister the external evaluator (built-ins are never
			// unregistered).
			if r.Registry != nil {
				r.Registry.UnregisterExternal(req.Name)
			}
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	if !ev.DeletionTimestamp.IsZero() {
		if r.Registry != nil {
			r.Registry.UnregisterExternal(ev.Name)
		}
		return ctrl.Result{}, nil
	}

	// Override protection (defense in depth; the CRD validating webhook
	// rejects these at admission too).
	if v1alpha1.IsBuiltinEvaluatorName(ev.Name) {
		lvl.Info("rejecting SecurityPolicyEvaluator overriding a built-in evaluator", "evaluator", ev.Name)
		return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseFailed,
			v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonEvaluatorOverrideRejected,
				fmt.Sprintf("evaluator name %q is reserved for a built-in evaluator and cannot be overridden", ev.Name),
				metav1.Now().Time))
	}

	// Spec validation.
	if err := ev.Validate(); err != nil {
		if r.Registry != nil {
			r.Registry.UnregisterExternal(ev.Name)
		}
		return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseFailed,
			v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonEvaluatorInvalid,
				err.Error(), metav1.Now().Time))
	}

	switch ev.Spec.Type {
	case v1alpha1.EvaluatorTypeBuiltIn:
		return r.reconcileBuiltIn(ctx, ev)
	case v1alpha1.EvaluatorTypeExternal:
		return r.reconcileExternal(ctx, ev)
	default:
		return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseFailed,
			v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonEvaluatorInvalid,
				fmt.Sprintf("evaluator type %q is invalid", ev.Spec.Type), metav1.Now().Time))
	}
}

// reconcileBuiltIn verifies the evaluator is compiled into the binary and is
// registered in the SPI registry.
func (r *SecurityPolicyEvaluatorReconciler) reconcileBuiltIn(ctx context.Context, ev *v1alpha1.SecurityPolicyEvaluator) (ctrl.Result, error) {
	if r.Registry == nil {
		return ctrl.Result{}, nil
	}
	if _, ok := r.Registry.Get(ev.Name); !ok || !r.Registry.IsBuiltin(ev.Name) {
		return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseFailed,
			v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonEvaluatorNotReady,
				fmt.Sprintf("built-in evaluator %q is not compiled into this binary", ev.Name), metav1.Now().Time))
	}
	return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseReady,
		v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonEvaluatorBuiltinOK,
			fmt.Sprintf("built-in evaluator %q is compiled in and healthy", ev.Name), metav1.Now().Time))
}

// reconcileExternal health-checks the endpoint and keeps the SPI registry in
// sync. A healthy external evaluator is (re-)registered; an unhealthy one is
// deregistered so routing fails closed through the fail-closed wrapper until
// it recovers (BR2.6, BR4.4).
func (r *SecurityPolicyEvaluatorReconciler) reconcileExternal(ctx context.Context, ev *v1alpha1.SecurityPolicyEvaluator) (ctrl.Result, error) {
	health := metav1.Now()
	checker := r.HealthChecker
	if checker == nil {
		checker = defaultExternalHealthChecker{}
	}
	if err := checker.HealthCheck(ctx, ev.Spec.Endpoint); err != nil {
		if r.Registry != nil {
			r.Registry.UnregisterExternal(ev.Name)
			r.Registry.SetHealth(ev.Name, err)
		}
		return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseNotReady,
			v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonEvaluatorNotReady,
				err.Error(), health.Time))
	}
	if r.Registry != nil {
		evaluator, err := external.NewExternalEvaluator(external.AdapterOptions{
			Name:           ev.Name,
			Endpoint:       ev.Spec.Endpoint,
			Config:         ev.Spec.Config,
			TimeoutSeconds: ev.Spec.TimeoutSeconds,
		}, nil)
		if err != nil {
			r.Registry.UnregisterExternal(ev.Name)
			r.Registry.SetHealth(ev.Name, err)
			return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseFailed,
				v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonEvaluatorInvalid,
					err.Error(), health.Time))
		}
		// Replace when already registered (CRD update), otherwise register.
		regErr := r.Registry.ReplaceExternal(ev.Name, evaluator)
		if regErr != nil {
			if regErr = r.Registry.RegisterExternal(ev.Name, evaluator); regErr != nil {
				return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseFailed,
					v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, ReasonEvaluatorInvalid,
						regErr.Error(), health.Time))
			}
		}
		r.Registry.SetHealth(ev.Name, nil)
	}
	return ctrl.Result{}, r.writeStatus(ctx, ev, v1alpha1.EvaluatorPhaseReady,
		v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonEvaluatorReady,
			fmt.Sprintf("external evaluator %q is healthy", ev.Name), health.Time))
}

// writeStatus persists evaluator status (phase, last health check, lastError,
// conditions, observedGeneration). lastError mirrors the message of the first
// non-True condition.
func (r *SecurityPolicyEvaluatorReconciler) writeStatus(ctx context.Context, ev *v1alpha1.SecurityPolicyEvaluator,
	phase v1alpha1.EvaluatorPhase, conds ...v1alpha1.OperatorCondition) error {
	updated := ev.DeepCopy()
	updated.Status.Phase = phase
	updated.Status.ObservedGeneration = updated.Generation
	now := metav1.Now()
	updated.Status.HealthCheck = &now
	updated.Status.LastError = ""
	for _, c := range conds {
		if c.Status != metav1.ConditionTrue && updated.Status.LastError == "" {
			updated.Status.LastError = c.Message
		}
		updated.Status.Conditions, _ = v1alpha1.SetCondition(updated.Status.Conditions, c)
	}
	if err := r.Client.Status().Update(ctx, updated); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	return nil
}

// defaultExternalHealthChecker GETs <endpoint>/health with the SPI health
// check budget.
type defaultExternalHealthChecker struct{}

func (defaultExternalHealthChecker) HealthCheck(ctx context.Context, endpoint string) error {
	client, err := external.NewHTTPAdapterClient(external.ClientOptions{Timeout: spi.HealthCheckTimeout})
	if err != nil {
		return err
	}
	target := endpoint
	if len(target) > 0 && target[len(target)-1] == '/' {
		target = target[:len(target)-1]
	}
	return client.Health(ctx, target+"/health")
}

// SetupWithManager registers the SecurityPolicyEvaluator controller.
func (r *SecurityPolicyEvaluatorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("securitypolicyevaluator")
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("securitypolicyevaluator").
		For(&v1alpha1.SecurityPolicyEvaluator{}).
		Complete(r)
}
