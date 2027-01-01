package controller

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// PausedChecker reports whether reconciliation is paused by OperatorConfig and
// the active mode name.
type PausedChecker func(ctx context.Context) (paused bool, mode string, err error)

// ManagedClusterReconciler reconciles the singleton ManagedCluster: it mirrors
// identity/versions, updates observedGeneration and PascalCase conditions,
// emits Events for notable transitions, applies degraded/paused mode, and
// classifies errors into transient backoff versus terminal stop (BR3.1-BR3.4,
// BR5.1, BR6.1, BR7.3).
type ManagedClusterReconciler struct {
	client.Client
	Recorder      record.EventRecorder
	Clock         ports.Clock
	Metrics       *observability.Metrics
	Log           logr.Logger
	PausedChecker PausedChecker
	RateLimiter   *JitteredExponentialRateLimiter
}

// Reconcile reconciles one ManagedCluster. It never panics: a recovered panic
// is converted into a wrapped, classified error.
func (r *ManagedClusterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (res ctrl.Result, err error) {
	start := time.Now()
	clock := r.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	metrics := r.Metrics
	if metrics == nil {
		metrics = observability.DefaultMetrics()
	}
	reconcileID := observability.ReconcileIDFromContext(ctx)
	resultLabel := "success"
	outcome := "reconciled"

	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic recovered in ManagedCluster reconcile: %v", observability.Redact(fmt.Sprint(rec)))
			resultLabel = "error"
			outcome = "panic-recovered"
		}
		if err != nil {
			if resultLabel == "success" {
				resultLabel = "error"
			}
			outcome = "error"
		}
		metrics.ReconcileTotal.WithLabelValues("managedcluster", resultLabel).Inc()
		metrics.ReconcileDuration.WithLabelValues("managedcluster").Observe(time.Since(start).Seconds())
		if r.Log.GetSink() != nil {
			fields := []interface{}{
				"controller", "managedcluster",
				"reconcileId", reconcileID,
				"namespace", req.Namespace,
				"name", req.Name,
				"outcome", outcome,
				"durationMs", time.Since(start).Milliseconds(),
			}
			if err != nil {
				fields = append(fields, "errorKind", ClassifyError(err).String())
				r.Log.Error(err, "reconcile outcome", fields...)
			} else {
				r.Log.Info("reconcile outcome", fields...)
			}
		}
	}()

	mc := &v1alpha1.ManagedCluster{}
	if getErr := r.Client.Get(ctx, req.NamespacedName, mc); getErr != nil {
		if apierrors.IsNotFound(getErr) {
			outcome = "not-found"
			return ctrl.Result{}, nil
		}
		wrapped := fmt.Errorf("get ManagedCluster %s: %w", req.NamespacedName, getErr)
		if IsTerminal(getErr) {
			// Authorization/validation failures are logged and not retried
			// indefinitely (BR7.3).
			outcome = "terminal-" + ClassifyError(getErr).String()
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, wrapped
	}

	oldStatus := mc.Status
	oldStatus.Conditions = append([]metav1.Condition(nil), mc.Status.Conditions...)
	if mc.Status.Labels != nil {
		oldStatus.Labels = make(map[string]string, len(mc.Status.Labels))
		for k, v := range mc.Status.Labels {
			oldStatus.Labels[k] = v
		}
	}
	now := clock.Now().UTC()

	// Degraded/uninstall mode pauses reconciliation and preserves data (BR5.1).
	if r.PausedChecker != nil {
		paused, mode, perr := r.PausedChecker(ctx)
		if perr != nil {
			wrapped := fmt.Errorf("check OperatorConfig mode: %w", perr)
			if IsTerminal(perr) {
				r.recordErrorCondition(ctx, mc, metav1.ConditionFalse, v1alpha1.ReasonAuthorizationFailed,
					"cannot read OperatorConfig mode: "+observability.Redact(perr.Error())+"; check operator RBAC", now)
				if r.Recorder != nil {
					r.Recorder.Eventf(mc, corev1.EventTypeWarning, v1alpha1.ReasonAuthorizationFailed,
						"cannot read OperatorConfig mode: %s", observability.Redact(perr.Error()))
				}
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, wrapped
		}
		if paused {
			r.pauseReconciliation(ctx, mc, oldStatus, mode, now)
			return ctrl.Result{}, nil
		}
	}

	// Nothing to do when the generation is already reconciled and healthy.
	if mc.Generation == mc.Status.ObservedGeneration && mc.Status.Status == v1alpha1.ManagedClusterStatusReady {
		outcome = "unchanged"
		return ctrl.Result{}, nil
	}

	if verr := mc.Spec.Validate(); verr != nil {
		// Terminal validation failure: condition + Event, stop requeueing.
		mc.Status.Status = v1alpha1.ManagedClusterStatusFailed
		mc.Status.ObservedGeneration = mc.Generation
		mc.Status.LastSeenAt = metav1.NewTime(now)
		r.setManagedCondition(mc, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed,
			fmt.Sprintf("validation failed: %s; correct the ManagedCluster spec and retry", verr.Error()), now)
		if !reflect.DeepEqual(oldStatus, mc.Status) {
			if upErr := r.updateStatus(ctx, mc); upErr != nil {
				return r.classifyStatusUpdateError(ctx, mc, upErr, now)
			}
		}
		metrics.ReconcileTotal.WithLabelValues("managedcluster", "terminal").Inc()
		if r.Recorder != nil && oldStatus.Status != v1alpha1.ManagedClusterStatusFailed {
			r.Recorder.Eventf(mc, corev1.EventTypeWarning, v1alpha1.ReasonValidationFailed,
				"ManagedCluster %s terminal validation failure: %s", mc.Name, verr.Error())
		}
		return ctrl.Result{}, nil
	}

	// Healthy reconciliation: mirror identity/versions and mark Ready.
	mc.Status.ClusterId = mc.Spec.ClusterId
	mc.Status.Name = mc.Name
	mc.Status.KubernetesVersion = mc.Spec.KubernetesVersion
	mc.Status.OperatorVersion = mc.Spec.OperatorVersion
	mc.Status.AggregationApiVersion = mc.Spec.AggregationApiVersion
	mc.Status.Labels = mc.Spec.Labels
	mc.Status.Status = v1alpha1.ManagedClusterStatusReady
	mc.Status.ObservedGeneration = mc.Generation
	mc.Status.LastSeenAt = metav1.NewTime(now)
	r.setManagedCondition(mc, metav1.ConditionTrue, v1alpha1.ReasonReconciled,
		fmt.Sprintf("cluster %s reconciled: operator %s on Kubernetes %s; one operator per cluster", mc.Spec.ClusterId, mc.Spec.OperatorVersion, mc.Spec.KubernetesVersion), now)

	if !reflect.DeepEqual(oldStatus, mc.Status) {
		if upErr := r.updateStatus(ctx, mc); upErr != nil {
			return r.classifyStatusUpdateError(ctx, mc, upErr, now)
		}
	}
	if r.Recorder != nil && (oldStatus.Status != v1alpha1.ManagedClusterStatusReady || oldStatus.ObservedGeneration != mc.Generation) {
		reason := v1alpha1.ReasonReconciled
		if oldStatus.Status != v1alpha1.ManagedClusterStatusReady {
			reason = v1alpha1.ReasonReady
		}
		r.Recorder.Eventf(mc, corev1.EventTypeNormal, reason,
			"ManagedCluster %s transitioned %s -> Ready (generation %d)", mc.Name, displayStatus(oldStatus.Status), mc.Generation)
	}
	return ctrl.Result{}, nil
}

func (r *ManagedClusterReconciler) pauseReconciliation(ctx context.Context, mc *v1alpha1.ManagedCluster, oldStatus v1alpha1.ManagedClusterStatus, mode string, now time.Time) {
	mc.Status.Status = v1alpha1.ManagedClusterStatusDegraded
	mc.Status.LastSeenAt = metav1.NewTime(now)
	r.setManagedCondition(mc, metav1.ConditionFalse, v1alpha1.ReasonReconciliationPaused,
		fmt.Sprintf("reconciliation paused: OperatorConfig mode=%s; CRDs, policies, dashboards and tenant data are preserved; set mode=normal to resume", mode), now)
	if !reflect.DeepEqual(oldStatus, mc.Status) {
		if err := r.updateStatus(ctx, mc); err != nil && r.Log.GetSink() != nil {
			r.Log.Error(err, "failed to update ManagedCluster paused status", "name", mc.Name)
		}
	}
	if r.Recorder != nil && oldStatus.Status != v1alpha1.ManagedClusterStatusDegraded {
		r.Recorder.Eventf(mc, corev1.EventTypeNormal, v1alpha1.ReasonDegradedMode,
			"reconciliation paused in OperatorConfig mode=%s; data preserved", mode)
	}
}

func (r *ManagedClusterReconciler) setManagedCondition(mc *v1alpha1.ManagedCluster, status metav1.ConditionStatus, reason, message string, now time.Time) {
	meta.SetStatusCondition(&mc.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            observability.Redact(message),
		ObservedGeneration: mc.Generation,
		LastTransitionTime: metav1.NewTime(now),
	})
}

func (r *ManagedClusterReconciler) recordErrorCondition(ctx context.Context, mc *v1alpha1.ManagedCluster, status metav1.ConditionStatus, reason, message string, now time.Time) {
	r.setManagedCondition(mc, status, reason, message, now)
	if err := r.updateStatus(ctx, mc); err != nil && r.Log.GetSink() != nil {
		r.Log.Error(err, "failed to record ManagedCluster error condition", "name", mc.Name)
	}
}

func (r *ManagedClusterReconciler) updateStatus(ctx context.Context, mc *v1alpha1.ManagedCluster) error {
	if err := r.Client.Status().Update(ctx, mc); err != nil {
		return fmt.Errorf("update ManagedCluster %s status: %w", mc.Name, err)
	}
	return nil
}

// classifyStatusUpdateError turns status update failures into either a
// terminal condition (Forbidden/Unauthorized — no indefinite retry) or a
// wrapped transient error returned for rate-limited retry.
func (r *ManagedClusterReconciler) classifyStatusUpdateError(ctx context.Context, mc *v1alpha1.ManagedCluster, err error, now time.Time) (ctrl.Result, error) {
	if IsTerminal(err) {
		reason := v1alpha1.ReasonValidationFailed
		if ClassifyError(err) == ClassAuthorization {
			reason = v1alpha1.ReasonAuthorizationFailed
		}
		mc.Status.Status = v1alpha1.ManagedClusterStatusFailed
		r.setManagedCondition(mc, metav1.ConditionFalse, reason,
			"status update rejected: "+observability.Redact(err.Error())+"; check operator RBAC (least-privilege matrix in docs/rbac-matrix.md)", now)
		if r.Recorder != nil {
			r.Recorder.Eventf(mc, corev1.EventTypeWarning, reason,
				"ManagedCluster %s status update failed: %s", mc.Name, observability.Redact(err.Error()))
		}
		r.RecorderFailureBestEffort(ctx, mc)
		return ctrl.Result{}, nil
	}
	// Transient: record a Degraded condition best-effort and return the wrapped
	// error so controller-runtime requeues with exponential backoff.
	mc.Status.Status = v1alpha1.ManagedClusterStatusDegraded
	r.setManagedCondition(mc, metav1.ConditionFalse, v1alpha1.ReasonTransientError,
		"transient API error while updating status: "+observability.Redact(err.Error())+"; retrying with exponential backoff capped at 5 minutes", now)
	if r.Recorder != nil {
		r.Recorder.Eventf(mc, corev1.EventTypeWarning, v1alpha1.ReasonTransientError,
			"transient API error: %s; retrying with backoff", observability.Redact(err.Error()))
	}
	r.RecorderFailureBestEffort(ctx, mc)
	return ctrl.Result{}, err
}

// RecorderFailureBestEffort attempts to persist the Degraded condition once;
// failure is ignored (the original error is returned by the caller).
func (r *ManagedClusterReconciler) RecorderFailureBestEffort(ctx context.Context, mc *v1alpha1.ManagedCluster) {
	_ = r.Client.Status().Update(ctx, mc)
}

func displayStatus(s v1alpha1.ManagedClusterStatusType) string {
	if s == "" {
		return string(v1alpha1.ManagedClusterStatusPending)
	}
	return string(s)
}

// SetupWithManager registers the ManagedCluster controller with the jittered
// exponential backoff rate limiter capped at 5 minutes.
func (r *ManagedClusterReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("operator-core-managedcluster")
	}
	if r.Clock == nil {
		r.Clock = ports.RealClock{}
	}
	if r.Metrics == nil {
		r.Metrics = observability.DefaultMetrics()
	}
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("managedcluster")
	}
	if r.RateLimiter == nil {
		r.RateLimiter = NewRateLimiter()
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("managedcluster").
		For(&v1alpha1.ManagedCluster{}).
		WithOptions(controllerOptions(r.RateLimiter)).
		Complete(r)
}
