package lifecycle

import (
	"context"
	"fmt"
	"reflect"
	"strings"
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

// ActorAnnotation lets a requester identify the actor recorded in audit
// records; it never contains credentials.
const ActorAnnotation = "monitoring.platform.io/requested-by"

// DefaultDeletionActor is recorded when no actor annotation is present.
const DefaultDeletionActor = "operator-core/lifecycle-controller"

// OperatorConfigReconciler reconciles the singleton OperatorConfig state
// machine (SM-1): normal, degraded (paused, data retained) and uninstall
// (retained or explicit audited deletion).
type OperatorConfigReconciler struct {
	client.Client
	Recorder         record.EventRecorder
	Clock            ports.Clock
	Audit            ports.AuditStore
	Metrics          *observability.Metrics
	Log              logr.Logger
	DeletionExecutor DeletionExecutor
	Actor            string
	DecisionIDFn     func(cfg *v1alpha1.OperatorConfig, kind string) string
}

// Reconcile implements the OperatorConfig lifecycle.
func (r *OperatorConfigReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	clock := r.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	metrics := r.Metrics
	if metrics == nil {
		metrics = observability.DefaultMetrics()
	}
	cfg := &v1alpha1.OperatorConfig{}
	if err := r.Client.Get(ctx, req.NamespacedName, cfg); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get OperatorConfig %s: %w", req.NamespacedName, err)
	}

	oldStatus := cfg.Status
	oldStatus.Conditions = append([]metav1.Condition(nil), cfg.Status.Conditions...)
	now := clock.Now().UTC()
	actor := r.actorFor(cfg)
	var reconcileErr error

	if verr := cfg.Spec.Validate(); verr != nil {
		reason := v1alpha1.ReasonValidationFailed
		if cfg.Spec.DeletionRequested {
			reason = v1alpha1.ReasonDeletionRejected
		}
		r.setCondition(cfg, metav1.ConditionFalse, reason,
			fmt.Sprintf("OperatorConfig rejected: %s; correct the spec and retry", verr.Error()), now)
		cfg.Status.ReconciliationPaused = false
		cfg.Status.ObservedGeneration = cfg.Generation
		if r.Recorder != nil {
			r.Recorder.Eventf(cfg, corev1.EventTypeWarning, reason, "OperatorConfig rejected: %s", verr.Error())
		}
		if !reflect.DeepEqual(oldStatus, cfg.Status) {
			if err := r.Client.Status().Update(ctx, cfg); err != nil {
				return ctrl.Result{}, fmt.Errorf("update OperatorConfig %s status: %w", cfg.Name, err)
			}
		}
		return ctrl.Result{}, nil
	}

	switch cfg.Spec.Mode {
	case v1alpha1.OperatorConfigModeNormal:
		r.reconcileNormal(cfg, now)
	case v1alpha1.OperatorConfigModeDegraded:
		r.reconcileDegraded(ctx, cfg, now, actor, metrics)
	case v1alpha1.OperatorConfigModeUninstall:
		reconcileErr = r.reconcileUninstall(ctx, cfg, now, actor, metrics)
	default:
		r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed,
			fmt.Sprintf("mode %q is invalid: set mode to normal, degraded or uninstall", cfg.Spec.Mode), now)
		cfg.Status.ReconciliationPaused = false
		if r.Recorder != nil {
			r.Recorder.Eventf(cfg, corev1.EventTypeWarning, v1alpha1.ReasonValidationFailed,
				"invalid OperatorConfig mode %q; set mode to normal, degraded or uninstall", cfg.Spec.Mode)
		}
	}
	cfg.Status.ObservedGeneration = cfg.Generation
	r.updateMetrics(cfg, metrics)

	if !reflect.DeepEqual(oldStatus, cfg.Status) {
		if err := r.Client.Status().Update(ctx, cfg); err != nil {
			return ctrl.Result{}, fmt.Errorf("update OperatorConfig %s status: %w", cfg.Name, err)
		}
	}
	if reconcileErr != nil {
		return ctrl.Result{}, reconcileErr
	}
	return ctrl.Result{}, nil
}

func (r *OperatorConfigReconciler) actorFor(cfg *v1alpha1.OperatorConfig) string {
	if cfg.Annotations != nil {
		if a := strings.TrimSpace(cfg.Annotations[ActorAnnotation]); a != "" {
			return a
		}
	}
	if r.Actor != "" {
		return r.Actor
	}
	return DefaultDeletionActor
}

func (r *OperatorConfigReconciler) reconcileNormal(cfg *v1alpha1.OperatorConfig, now time.Time) {
	cfg.Status.ReconciliationPaused = false
	r.setCondition(cfg, metav1.ConditionTrue, v1alpha1.ReasonReconciled,
		"normal mode: reconciliation active; CRDs, policies, dashboards and tenant data are managed", now)
	meta.RemoveStatusCondition(&cfg.Status.Conditions, v1alpha1.ConditionDegraded)
	if r.Recorder != nil {
		r.Recorder.Eventf(cfg, corev1.EventTypeNormal, v1alpha1.ReasonReady, "operator configuration mode is normal; reconciliation active")
	}
}

func (r *OperatorConfigReconciler) reconcileDegraded(ctx context.Context, cfg *v1alpha1.OperatorConfig, now time.Time, actor string, metrics *observability.Metrics) {
	alreadyRecorded := r.conditionSettledForGeneration(cfg, v1alpha1.ReasonDegradedMode)
	cfg.Status.ReconciliationPaused = true
	r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonDegradedMode,
		"degraded mode: reconciliation paused; CRDs, policies, dashboards and tenant data are preserved; set mode=normal to resume", now)
	meta.SetStatusCondition(&cfg.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionDegraded,
		Status:             metav1.ConditionTrue,
		Reason:             v1alpha1.ReasonDegradedMode,
		Message:            "degraded mode active: reconciliation paused and retained data preserved",
		ObservedGeneration: cfg.Generation,
		LastTransitionTime: metav1.NewTime(now),
	})
	if !alreadyRecorded {
		decisionID := r.decisionID(cfg, "degraded", "")
		entry := ports.AuditEntry{
			DecisionId:   decisionID,
			DecisionType: string(v1alpha1.DecisionDegradedMode),
			Actor:        observability.Redact(actor),
			Reason:       "mode=degraded requested: reconciliation paused; data preserved",
			Consequences: "reconciliation paused; CRDs, policies, dashboards, tenant data and audit records retained",
			Subject:      "OperatorConfig/" + cfg.Name,
			Outcome:      string(v1alpha1.AuditOutcomeRecorded),
			RequestedAt:  now,
		}
		if r.Audit != nil {
			if _, err := r.Audit.Append(ctx, entry); err != nil {
				// Degraded mode remains safe (paused, data retained); record the
				// audit failure explicitly without blocking degraded transitions.
				metrics.AuditDecisionWrites.WithLabelValues("failure").Inc()
				r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonAuditWriteFailed,
					"degraded mode active but the DEGRADED_MODE audit record could not be written; reconciliation remains paused; check the audit store", now)
				if r.Recorder != nil {
					r.Recorder.Eventf(cfg, corev1.EventTypeWarning, v1alpha1.ReasonAuditWriteFailed,
						"failed to record DEGRADED_MODE audit decision: %s", observability.Redact(err.Error()))
				}
			}
		}
	}
	if r.Recorder != nil {
		r.Recorder.Eventf(cfg, corev1.EventTypeNormal, v1alpha1.ReasonDegradedMode,
			"degraded mode active: reconciliation paused; retained data preserved")
	}
}

// conditionSettledForGeneration reports whether the Ready condition already
// records the given reason for the current generation with status stored, so a
// repeated reconcile does not re-append the same deterministic audit decision.
func (r *OperatorConfigReconciler) conditionSettledForGeneration(cfg *v1alpha1.OperatorConfig, reason string) bool {
	if cfg.Status.ObservedGeneration != cfg.Generation {
		return false
	}
	for _, c := range cfg.Status.Conditions {
		if c.Type == v1alpha1.ConditionReady && c.Reason == reason && c.ObservedGeneration == cfg.Generation {
			return true
		}
	}
	return false
}

func (r *OperatorConfigReconciler) reconcileUninstall(ctx context.Context, cfg *v1alpha1.OperatorConfig, now time.Time, actor string, metrics *observability.Metrics) error {
	cfg.Status.ReconciliationPaused = true
	if !cfg.Spec.DeletionRequested {
		// Managed uninstall: retain tenant data and audit records (BR5.2).
		r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonUninstallRetained,
			"managed uninstall: tenant data and audit records retained; reclaim manually per docs/degraded-uninstall.md", now)
		meta.SetStatusCondition(&cfg.Status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionDegraded,
			Status:             metav1.ConditionTrue,
			Reason:             v1alpha1.ReasonUninstallRetained,
			Message:            "operator uninstall requested without explicit deletion; data retained",
			ObservedGeneration: cfg.Generation,
			LastTransitionTime: metav1.NewTime(now),
		})
		if r.Recorder != nil {
			r.Recorder.Eventf(cfg, corev1.EventTypeNormal, v1alpha1.ReasonUninstallRetained,
				"managed uninstall without explicit deletion: tenant data and audit records retained")
		}
		return nil
	}

	// Explicit deletion requires reason + acknowledged consequences (BR5.3).
	if err := cfg.Spec.Validate(); err != nil {
		r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonDeletionRejected,
			fmt.Sprintf("explicit deletion refused: %s; set deletionReason and deletionConsequencesAcknowledged=true, then retry", err.Error()), now)
		if r.Recorder != nil {
			r.Recorder.Eventf(cfg, corev1.EventTypeWarning, v1alpha1.ReasonDeletionRejected,
				"explicit deletion refused: %s; no audit record was created", err.Error())
		}
		return nil
	}

	// Idempotent repeat reconcile after deletion completed: keep the status
	// and the retained audit record without re-appending or re-running steps.
	if cfg.Status.DeletionDecisionId != "" &&
		r.conditionSettledForGeneration(cfg, v1alpha1.ReasonDeletionCompleted) {
		return nil
	}

	decisionID := cfg.Status.DeletionDecisionId
	if decisionID == "" {
		decisionID = r.decisionID(cfg, "uninstall", cfg.Spec.DeletionDecisionId)
		entry := ports.AuditEntry{
			DecisionId:   decisionID,
			DecisionType: string(v1alpha1.DecisionUninstallDelete),
			Actor:        observability.Redact(actor),
			Reason:       observability.Redact(cfg.Spec.DeletionReason),
			Consequences: "explicit deletion acknowledged (deletionConsequencesAcknowledged=true): tenant data is deleted in documented order; immutable AuditDecisionRecord retained as evidence",
			Subject:      "OperatorConfig/" + cfg.Name,
			PolicyId:     "BR5.3",
			Outcome:      string(v1alpha1.AuditOutcomeApproved),
			RequestedAt:  now,
		}
		if r.Audit == nil {
			r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonAuditWriteFailed,
				"explicit deletion blocked: no audit store is configured so the UNINSTALL_DELETE record cannot be persisted; no data was deleted", now)
			if r.Recorder != nil {
				r.Recorder.Eventf(cfg, corev1.EventTypeWarning, v1alpha1.ReasonAuditWriteFailed,
					"explicit deletion blocked: audit store is not configured; no data deleted")
			}
			return fmt.Errorf("explicit deletion blocked: %w", ports.ErrAuditWriteFailed)
		}
		if _, err := r.Audit.Append(ctx, entry); err != nil {
			metrics.AuditDecisionWrites.WithLabelValues("failure").Inc()
			r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonAuditWriteFailed,
				"explicit deletion blocked: the mandatory UNINSTALL_DELETE audit record could not be persisted; no data was deleted; retry when the audit store is available", now)
			if r.Recorder != nil {
				r.Recorder.Eventf(cfg, corev1.EventTypeWarning, v1alpha1.ReasonAuditWriteFailed,
					"explicit deletion blocked: audit record write failed: %s", observability.Redact(err.Error()))
			}
			return fmt.Errorf("persist UNINSTALL_DELETE audit record: %w", err)
		}
		cfg.Status.DeletionDecisionId = decisionID
		if r.Recorder != nil {
			r.Recorder.Eventf(cfg, corev1.EventTypeNormal, v1alpha1.ReasonDeletionRecorded,
				"immutable UNINSTALL_DELETE audit record %s persisted before deletion", decisionID)
		}
	}

	exec := r.DeletionExecutor
	if exec == nil {
		exec = &StepwiseExecutor{Steps: DefaultDeletionSteps(nil)}
	}
	res, err := exec.Execute(ctx, DeletionRequest{
		DecisionId:   decisionID,
		ConfigName:   cfg.Name,
		Reason:       cfg.Spec.DeletionReason,
		Consequences: fmt.Sprintf("deletionConsequencesAcknowledged=%t", cfg.Spec.DeletionConsequencesAcknowledged),
	})
	if err != nil {
		r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonDeletionFailed,
			fmt.Sprintf("explicit deletion stopped at a failed step: %s; audit record %s retained; no silent data loss; investigate and retry", observability.Redact(err.Error()), decisionID), now)
		if r.Recorder != nil {
			r.Recorder.Eventf(cfg, corev1.EventTypeWarning, v1alpha1.ReasonDeletionFailed,
				"explicit deletion failed: %s; audit record %s retained", observability.Redact(err.Error()), decisionID)
		}
		return fmt.Errorf("execute explicit deletion: %w", err)
	}
	steps := strings.Join(res.Steps, ", ")
	r.setCondition(cfg, metav1.ConditionFalse, v1alpha1.ReasonDeletionCompleted,
		fmt.Sprintf("explicit deletion completed in documented order (%s); immutable AuditDecisionRecord %s retained as evidence", steps, decisionID), now)
	meta.SetStatusCondition(&cfg.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionDegraded,
		Status:             metav1.ConditionTrue,
		Reason:             v1alpha1.ReasonDeletionCompleted,
		Message:            "operator uninstall complete; tenant data explicitly deleted and audit records retained",
		ObservedGeneration: cfg.Generation,
		LastTransitionTime: metav1.NewTime(now),
	})
	if r.Recorder != nil {
		r.Recorder.Eventf(cfg, corev1.EventTypeNormal, v1alpha1.ReasonDeletionCompleted,
			"explicit deletion completed; AuditDecisionRecord %s retained as evidence", decisionID)
	}
	return nil
}

func (r *OperatorConfigReconciler) decisionID(cfg *v1alpha1.OperatorConfig, kind, supplied string) string {
	if supplied != "" {
		return supplied
	}
	if r.DecisionIDFn != nil {
		return r.DecisionIDFn(cfg, kind)
	}
	identity := string(cfg.UID)
	if identity == "" {
		identity = cfg.Name
	}
	return fmt.Sprintf("%s-%s-%d", kind, sanitizeID(identity), cfg.Generation)
}

func sanitizeID(in string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(in) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func (r *OperatorConfigReconciler) setCondition(cfg *v1alpha1.OperatorConfig, status metav1.ConditionStatus, reason, message string, now time.Time) {
	meta.SetStatusCondition(&cfg.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            observability.Redact(message),
		ObservedGeneration: cfg.Generation,
		LastTransitionTime: metav1.NewTime(now),
	})
}

func (r *OperatorConfigReconciler) updateMetrics(cfg *v1alpha1.OperatorConfig, metrics *observability.Metrics) {
	if cfg.Spec.Mode == v1alpha1.OperatorConfigModeDegraded || cfg.Spec.Mode == v1alpha1.OperatorConfigModeUninstall {
		metrics.OperatorReady.Set(0)
	} else {
		metrics.OperatorReady.Set(1)
	}
}

// SetupWithManager registers the OperatorConfig controller.
func (r *OperatorConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("operator-core-lifecycle")
	}
	if r.Clock == nil {
		r.Clock = ports.RealClock{}
	}
	if r.Metrics == nil {
		r.Metrics = observability.DefaultMetrics()
	}
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("lifecycle")
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("operatorconfig").
		For(&v1alpha1.OperatorConfig{}).
		Complete(r)
}
