package lifecycle

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Applier applies operator/CRD manifests during an upgrade.
type Applier interface {
	Apply(ctx context.Context, rec *v1alpha1.UpgradeRecord) error
}

// ApplierFunc adapts a function to Applier.
type ApplierFunc func(ctx context.Context, rec *v1alpha1.UpgradeRecord) error

// Apply implements Applier.
func (f ApplierFunc) Apply(ctx context.Context, rec *v1alpha1.UpgradeRecord) error {
	return f(ctx, rec)
}

// PreservationChecker verifies existing tenants, policies, dashboards and
// audit records are preserved across the upgrade.
type PreservationChecker interface {
	VerifyPreserved(ctx context.Context, rec *v1alpha1.UpgradeRecord) (bool, error)
}

// PreservationCheckerFunc adapts a function to PreservationChecker.
type PreservationCheckerFunc func(ctx context.Context, rec *v1alpha1.UpgradeRecord) (bool, error)

// VerifyPreserved implements PreservationChecker.
func (f PreservationCheckerFunc) VerifyPreserved(ctx context.Context, rec *v1alpha1.UpgradeRecord) (bool, error) {
	return f(ctx, rec)
}

// SmokeChecker runs the documented post-upgrade smoke check.
type SmokeChecker interface {
	RunSmokeCheck(ctx context.Context, rec *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error)
}

// SmokeCheckerFunc adapts a function to SmokeChecker.
type SmokeCheckerFunc func(ctx context.Context, rec *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error)

// RunSmokeCheck implements SmokeChecker.
func (f SmokeCheckerFunc) RunSmokeCheck(ctx context.Context, rec *v1alpha1.UpgradeRecord) (v1alpha1.SmokeCheckResult, error) {
	return f(ctx, rec)
}

// UpgradeReconciler drives UpgradeRecord through
// Pending -> Validating -> Applying -> SmokeCheck -> Completed|Failed (SM-2).
// Each reconcile advances one phase so transitions are observable and safe to
// retry.
type UpgradeReconciler struct {
	client.Client
	Recorder     record.EventRecorder
	Clock        ports.Clock
	Metrics      *observability.Metrics
	Audit        ports.AuditStore
	Log          logr.Logger
	Applier      Applier
	Preservation PreservationChecker
	SmokeCheck   SmokeChecker
	Actor        string
}

// Reconcile advances the upgrade state machine by one phase.
func (r *UpgradeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	clock := r.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	metrics := r.Metrics
	if metrics == nil {
		metrics = observability.DefaultMetrics()
	}
	rec := &v1alpha1.UpgradeRecord{}
	if err := r.Client.Get(ctx, req.NamespacedName, rec); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get UpgradeRecord %s: %w", req.NamespacedName, err)
	}
	if rec.Status.Phase.Terminal() {
		return ctrl.Result{}, nil
	}
	oldStatus := rec.Status
	oldStatus.Conditions = append([]v1alpha1.OperatorCondition(nil), rec.Status.Conditions...)
	now := clock.Now().UTC()

	if err := rec.Spec.Validate(); err != nil {
		r.fail(ctx, rec, now, "InvalidUpgradeRecord", err.Error(), false, metrics)
		if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
			return ctrl.Result{}, uerr
		}
		return ctrl.Result{}, nil
	}

	switch rec.Status.Phase {
	case "", v1alpha1.UpgradePhasePending:
		if rec.Status.StartedAt.IsZero() {
			rec.Status.StartedAt = metav1.NewTime(now)
		}
		rec.Status.Phase = v1alpha1.UpgradePhaseValidating
		r.setUpgradeCondition(rec, v1alpha1.ConditionProgressing, metav1.ConditionTrue, v1alpha1.ReasonUpgradeStarted,
			fmt.Sprintf("upgrade %s from %s to %s: validating CRD compatibility and deprecation windows", rec.Spec.UpgradeId, rec.Spec.FromVersion, rec.Spec.ToVersion), now)
		r.setUpgradeCondition(rec, v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonUpgradeStarted, "upgrade in progress (Validating)", now)
		rec.Status.ObservedGeneration = rec.Generation
		if r.Recorder != nil {
			r.Recorder.Eventf(rec, corev1.EventTypeNormal, v1alpha1.ReasonUpgradeStarted,
				"upgrade %s from %s to %s started", rec.Spec.UpgradeId, rec.Spec.FromVersion, rec.Spec.ToVersion)
		}
		if err := r.saveStatus(ctx, rec, oldStatus); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil

	case v1alpha1.UpgradePhaseValidating:
		if err := r.validateUpgrade(ctx, rec, now); err != nil {
			r.fail(ctx, rec, now, v1alpha1.ReasonUpgradeFailed, "validation failed: "+err.Error(), false, metrics)
			if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{}, nil
		}
		rec.Status.Phase = v1alpha1.UpgradePhaseApplying
		r.setUpgradeCondition(rec, v1alpha1.ConditionProgressing, metav1.ConditionTrue, "Applying",
			"CRD compatibility validated; applying CRDs and operator manifests (old served versions kept during the deprecation window)", now)
		rec.Status.ObservedGeneration = rec.Generation
		if err := r.saveStatus(ctx, rec, oldStatus); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil

	case v1alpha1.UpgradePhaseApplying:
		if r.Applier == nil {
			r.fail(ctx, rec, now, "UpgradeApplierNotConfigured",
				"no manifest applier is wired; upgrade blocked before applying any manifests; previous healthy state retained", false, metrics)
			if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{}, nil
		}
		if err := r.Applier.Apply(ctx, rec); err != nil {
			r.fail(ctx, rec, now, v1alpha1.ReasonUpgradeFailed, "apply failed: "+err.Error(), false, metrics)
			if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{}, nil
		}
		rec.Status.Phase = v1alpha1.UpgradePhaseSmokeCheck
		r.setUpgradeCondition(rec, v1alpha1.ConditionProgressing, metav1.ConditionTrue, "SmokeCheck",
			"apply completed; verifying preserved objects and running the documented post-upgrade smoke check", now)
		rec.Status.ObservedGeneration = rec.Generation
		if err := r.saveStatus(ctx, rec, oldStatus); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil

	case v1alpha1.UpgradePhaseSmokeCheck:
		if r.Preservation == nil {
			rec.Status.SmokeCheckResult = v1alpha1.SmokeCheckNotRun
			rec.Status.PreservedObjectsVerified = false
			r.fail(ctx, rec, now, "PreservationCheckerNotConfigured",
				"no preservation checker is wired; preserved objects cannot be verified so the upgrade is blocked from completing", false, metrics)
			if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{}, nil
		}
		verified, err := r.Preservation.VerifyPreserved(ctx, rec)
		if err != nil || !verified {
			msg := "preserved-object verification failed"
			if err != nil {
				msg += ": " + observability.Redact(err.Error())
			}
			rec.Status.SmokeCheckResult = v1alpha1.SmokeCheckNotRun
			r.fail(ctx, rec, now, "PreservedObjectsVerificationFailed", msg, true, metrics)
			if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{}, nil
		}
		rec.Status.PreservedObjectsVerified = true
		if r.SmokeCheck == nil {
			rec.Status.SmokeCheckResult = v1alpha1.SmokeCheckNotRun
			r.fail(ctx, rec, now, "SmokeCheckerNotConfigured",
				"no smoke checker is wired; the post-upgrade smoke check cannot be reported passed so the upgrade is blocked from completing", false, metrics)
			if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{}, nil
		}
		result, err := r.SmokeCheck.RunSmokeCheck(ctx, rec)
		if err != nil {
			rec.Status.SmokeCheckResult = v1alpha1.SmokeCheckFailed
			r.fail(ctx, rec, now, v1alpha1.ReasonSmokeCheckFailed, "smoke check error: "+observability.Redact(err.Error()), true, metrics)
			if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{}, nil
		}
		if result != v1alpha1.SmokeCheckPassed {
			rec.Status.SmokeCheckResult = result
			if result == "" {
				rec.Status.SmokeCheckResult = v1alpha1.SmokeCheckFailed
			}
			r.fail(ctx, rec, now, v1alpha1.ReasonSmokeCheckFailed, "post-upgrade smoke check did not pass: result="+string(rec.Status.SmokeCheckResult)+"; upgrade blocked from completing", true, metrics)
			if uerr := r.saveStatus(ctx, rec, oldStatus); uerr != nil {
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{}, nil
		}
		rec.Status.SmokeCheckResult = v1alpha1.SmokeCheckPassed
		rec.Status.Phase = v1alpha1.UpgradePhaseCompleted
		completed := metav1.NewTime(now)
		rec.Status.CompletedAt = &completed
		rec.Status.ObservedGeneration = rec.Generation
		r.setUpgradeCondition(rec, v1alpha1.ConditionProgressing, metav1.ConditionFalse, v1alpha1.ReasonUpgradeCompleted,
			"upgrade completed: preserved objects verified and smoke check passed", now)
		r.setUpgradeCondition(rec, v1alpha1.ConditionReady, metav1.ConditionTrue, v1alpha1.ReasonUpgradeCompleted,
			fmt.Sprintf("upgrade %s to %s completed", rec.Spec.UpgradeId, rec.Spec.ToVersion), now)
		metrics.UpgradeSmokeCheckSuccess.Set(1)
		metrics.UpgradeOperations.WithLabelValues("success").Inc()
		r.recordUpgradeAudit(ctx, rec, "completed", "upgrade completed: preserved objects verified and smoke check passed", string(v1alpha1.AuditOutcomeApproved), metrics)
		if r.Recorder != nil {
			r.Recorder.Eventf(rec, corev1.EventTypeNormal, v1alpha1.ReasonUpgradeCompleted,
				"upgrade %s completed from %s to %s", rec.Spec.UpgradeId, rec.Spec.FromVersion, rec.Spec.ToVersion)
		}
		if err := r.saveStatus(ctx, rec, oldStatus); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil

	default:
		unknown := rec.Status.Phase
		r.fail(ctx, rec, now, v1alpha1.ReasonUpgradeFailed,
			fmt.Sprintf("unknown upgrade phase %q; marking Failed without destructive changes", unknown), false, metrics)
		if err := r.saveStatus(ctx, rec, oldStatus); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}
}

// fail marks the upgrade Failed with a clear condition and event; previously
// healthy state is left intact where possible.
func (r *UpgradeReconciler) fail(ctx context.Context, rec *v1alpha1.UpgradeRecord, now time.Time, reason, message string, smoke bool, metrics *observability.Metrics) {
	rec.Status.Phase = v1alpha1.UpgradePhaseFailed
	if rec.Status.CompletedAt == nil {
		t := metav1.NewTime(now)
		rec.Status.CompletedAt = &t
	}
	rec.Status.ObservedGeneration = rec.Generation
	msg := observability.Redact(message)
	r.setUpgradeCondition(rec, v1alpha1.ConditionProgressing, metav1.ConditionFalse, reason, msg, now)
	r.setUpgradeCondition(rec, v1alpha1.ConditionReady, metav1.ConditionFalse, reason, msg+"; previous healthy state retained where possible; correct the issue and create a new UpgradeRecord", now)
	metrics.UpgradeOperations.WithLabelValues("failure").Inc()
	if smoke {
		metrics.UpgradeSmokeCheckSuccess.Set(0)
	}
	r.recordUpgradeAudit(ctx, rec, "failed", reason+": "+msg, string(v1alpha1.AuditOutcomeRejected), metrics)
	if r.Recorder != nil {
		r.Recorder.Eventf(rec, corev1.EventTypeWarning, v1alpha1.ReasonUpgradeFailed, "%s", msg)
	}
}

func (r *UpgradeReconciler) recordUpgradeAudit(ctx context.Context, rec *v1alpha1.UpgradeRecord, state, reason, outcome string, metrics *observability.Metrics) {
	if r.Audit == nil {
		return
	}
	actor := r.Actor
	if actor == "" {
		actor = "operator-core/upgrade-controller"
	}
	clock := r.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	entry := ports.AuditEntry{
		DecisionId:   r.upgradeDecisionID(rec, state),
		DecisionType: string(v1alpha1.DecisionUpgradeAction),
		Actor:        observability.Redact(actor),
		Reason:       observability.Redact(reason),
		Consequences: fmt.Sprintf("upgrade %s from %s to %s %s", rec.Spec.UpgradeId, rec.Spec.FromVersion, rec.Spec.ToVersion, state),
		Subject:      "UpgradeRecord/" + rec.Name,
		PolicyId:     "BR4.1",
		Outcome:      outcome,
		RequestedAt:  clock.Now().UTC(),
	}
	if _, err := r.Audit.Append(ctx, entry); err != nil {
		if metrics != nil {
			metrics.AuditDecisionWrites.WithLabelValues("failure").Inc()
		}
		if r.Recorder != nil {
			r.Recorder.Eventf(rec, corev1.EventTypeWarning, v1alpha1.ReasonAuditWriteFailed,
				"UPGRADE_ACTION audit record could not be written: %s", observability.Redact(err.Error()))
		}
	}
}

// upgradeDecisionID builds a deterministic decision id scoped by resource
// identity, generation and action state so two UpgradeRecords reusing an
// upgradeId never collide, while a retried attempt stays idempotent.
func (r *UpgradeReconciler) upgradeDecisionID(rec *v1alpha1.UpgradeRecord, state string) string {
	identity := string(rec.UID)
	if identity == "" {
		identity = rec.Name
	}
	if identity == "" {
		identity = rec.Spec.UpgradeId
	}
	return fmt.Sprintf("upgrade-%s-%s-g%d", sanitizeID(identity), sanitizeID(state), rec.Generation)
}

func (r *UpgradeReconciler) saveStatus(ctx context.Context, rec *v1alpha1.UpgradeRecord, old v1alpha1.UpgradeRecordStatus) error {
	if reflect.DeepEqual(old, rec.Status) {
		return nil
	}
	if err := r.Client.Status().Update(ctx, rec); err != nil {
		return fmt.Errorf("update UpgradeRecord %s status: %w", rec.Name, err)
	}
	return nil
}

func (r *UpgradeReconciler) setUpgradeCondition(rec *v1alpha1.UpgradeRecord, condType string, status metav1.ConditionStatus, reason, message string, now time.Time) {
	conds, _ := v1alpha1.SetCondition(rec.Status.Conditions, v1alpha1.NewCondition(condType, status, reason, observability.Redact(message), now))
	rec.Status.Conditions = conds
}

// validateUpgrade validates CRD compatibility and deprecation windows against
// the CRDVersion registry, plus version ordering.
func (r *UpgradeReconciler) validateUpgrade(ctx context.Context, rec *v1alpha1.UpgradeRecord, now time.Time) error {
	from, err := parseSemver(rec.Spec.FromVersion)
	if err != nil {
		return fmt.Errorf("fromVersion: %w", err)
	}
	to, err := parseSemver(rec.Spec.ToVersion)
	if err != nil {
		return fmt.Errorf("toVersion: %w", err)
	}
	if compareSemver(to, from) < 0 {
		return fmt.Errorf("toVersion %s is older than fromVersion %s", rec.Spec.ToVersion, rec.Spec.FromVersion)
	}
	list := &v1alpha1.CRDVersionList{}
	if err := r.Client.List(ctx, list); err != nil {
		return fmt.Errorf("list CRDVersion registry: %w", err)
	}
	if len(list.Items) == 0 {
		return nil
	}
	if err := v1alpha1.ValidateCRDVersionRegistry(list.Items); err != nil {
		return err
	}
	for i := range list.Items {
		entry := list.Items[i]
		if err := ValidateDeprecationWindow(entry.Spec, now); err != nil {
			return fmt.Errorf("kind %s version %s: %w", entry.Spec.Kind, entry.Spec.Version, err)
		}
	}
	return nil
}

// ValidateDeprecationWindow enforces BR4.2: deprecated versions within their
// window remain served; versions past deprecationEndsAt are rejected with a
// clear version error.
func ValidateDeprecationWindow(spec v1alpha1.CRDVersionSpec, now time.Time) error {
	if !spec.Deprecated {
		return nil
	}
	if spec.DeprecationEndsAt == nil {
		return fmt.Errorf("deprecated version has no deprecationEndsAt; set the published deprecation schedule")
	}
	if now.After(spec.DeprecationEndsAt.Time) {
		return fmt.Errorf("deprecated version %s is past deprecationEndsAt %s and is no longer served", spec.Version, spec.DeprecationEndsAt.UTC().Format(time.RFC3339))
	}
	if !spec.Served {
		return fmt.Errorf("deprecated version %s is within its deprecation window and must remain served until %s", spec.Version, spec.DeprecationEndsAt.UTC().Format(time.RFC3339))
	}
	return nil
}

// semver is a minimal semantic version comparator.
type semver struct {
	major, minor, patch int
	pre                 string
}

func parseSemver(v string) (semver, error) {
	s := strings.TrimPrefix(v, "v")
	var out semver
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		out.pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return out, fmt.Errorf("%q is not a semantic version", v)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, fmt.Errorf("%q is not a semantic version", v)
		}
		nums[i] = n
	}
	out.major, out.minor, out.patch = nums[0], nums[1], nums[2]
	return out, nil
}

func compareSemver(a, b semver) int {
	if a.major != b.major {
		return sign(a.major - b.major)
	}
	if a.minor != b.minor {
		return sign(a.minor - b.minor)
	}
	if a.patch != b.patch {
		return sign(a.patch - b.patch)
	}
	// A pre-release sorts before the release.
	switch {
	case a.pre == b.pre:
		return 0
	case a.pre == "":
		return 1
	case b.pre == "":
		return -1
	case a.pre < b.pre:
		return -1
	default:
		return 1
	}
}

func sign(n int) int {
	if n < 0 {
		return -1
	}
	if n > 0 {
		return 1
	}
	return 0
}

// SetupWithManager registers the UpgradeRecord controller.
func (r *UpgradeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("operator-core-upgrade")
	}
	if r.Clock == nil {
		r.Clock = ports.RealClock{}
	}
	if r.Metrics == nil {
		r.Metrics = observability.DefaultMetrics()
	}
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("upgrade")
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("upgraderecord").
		For(&v1alpha1.UpgradeRecord{}).
		Complete(r)
}
