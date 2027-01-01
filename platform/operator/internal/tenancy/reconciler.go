package tenancy

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/controller"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// U2 tenancy labels, finalizer and object names.
const (
	Finalizer      = "monitoring.platform.io/finalizer"
	LabelTenant    = "monitoring.platform.io/tenant"
	LabelManagedBy = "monitoring.platform.io/managed-by"
	ManagedByValue = "tenancy-manager"
	LabelRole      = "monitoring.platform.io/role"
	LabelMapping   = "monitoring.platform.io/mapping-type"

	QuotaName      = "tenant-quota"
	LimitRangeName = "tenant-limits"
)

// Condition types, reasons and event reasons (PascalCase, team style).
const (
	ConditionReady     = v1alpha1.ConditionReady
	ConditionSuspended = "Suspended"

	ReasonActive             = "Active"
	ReasonMapped             = "Mapped"
	ReasonOwnedPrecedence    = "OwnedPrecedence"
	ReasonConflict           = "Conflict"
	ReasonOwnershipConflict  = "OwnershipConflict"
	ReasonSuspended          = "Suspended"
	ReasonDisabled           = "Disabled"
	ReasonValidated          = "Validated"
	ReasonDeletionInProgress = "DeletionInProgress"

	EventTenantReady              = "TenantReady"
	EventTenantSuspended          = "TenantSuspended"
	EventTenantDeleted            = "TenantDeleted"
	EventTenantValidationFailed   = "TenantValidationFailed"
	EventNamespaceMappingConflict = "NamespaceMappingConflict"
	EventQuotaExceeded            = "QuotaExceeded"
	EventQuotaUpdated             = "QuotaUpdated"
	EventRateLimitThrottled       = "RateLimitThrottled"
	EventRateLimitUpdated         = "RateLimitUpdated"
	EventRBACBindingFailed        = "RBACBindingFailed"
	EventRBACBindingUpdated       = "RBACBindingUpdated"
	EventDeletionRecorded         = "DeletionRecorded"
	EventDeletionFailed           = "DeletionFailed"
	EventDeletionRejected         = "DeletionRejected"
)

// ErrDeletionRejected marks an explicit deletion refusal that is terminal
// until the Tenant spec is corrected (no audit record / invalid record).
var ErrDeletionRejected = errors.New("explicit deletion rejected")

// OwnedMappingName returns the deterministic NamespaceMapping object name for
// a tenant-owned namespace.
func OwnedMappingName(namespace string) string {
	return "owned-" + namespace
}

// ErasureRequest is the tenant data scope handed to U14 ComplianceMapper for
// erasure execution. U2 itself deletes only U2-owned Kubernetes objects.
type ErasureRequest struct {
	TenantId            string
	Namespaces          []string
	Retention           RetentionValues
	DataClassification  []string
	DeletionDecisionRef string
}

// ErasureHandoff is the U14 ComplianceMapper erasure handoff port.
type ErasureHandoff interface {
	Handoff(ctx context.Context, req ErasureRequest) error
}

// LoggingErasureHandoff records the handoff in structured logs (no secrets)
// until the U14 compliance adapter is wired.
type LoggingErasureHandoff struct {
	Log logr.Logger
}

// Handoff implements ErasureHandoff.
func (h LoggingErasureHandoff) Handoff(_ context.Context, req ErasureRequest) error {
	if h.Log.GetSink() != nil {
		h.Log.Info("tenant erasure scope handed off to compliance mapper",
			"tenantId", req.TenantId,
			"namespaceCount", len(req.Namespaces),
			"metricsDays", req.Retention.MetricsDays,
			"logsDays", req.Retention.LogsDays,
			"tracesDays", req.Retention.TracesDays,
			"dataClassificationCount", len(req.DataClassification),
			"deletionDecisionRef", req.DeletionDecisionRef)
	}
	return nil
}

// TenantReconciler reconciles Tenant resources: validation, owned namespace
// mappings, least-privilege RoleBindings, ResourceQuota/LimitRange objects,
// quota/rate-limit status and suspend/delete/retention lifecycle.
type TenantReconciler struct {
	client.Client
	Recorder       record.EventRecorder
	Clock          ports.Clock
	Metrics        *Metrics
	Log            logr.Logger
	Index          *Index
	Enforcer       *Enforcer
	ErasureHandoff ErasureHandoff
}

func (r *TenantReconciler) clock() ports.Clock {
	if r.Clock == nil {
		return ports.RealClock{}
	}
	return r.Clock
}

func (r *TenantReconciler) emit(obj runtime.Object, eventType, reason, message string) {
	if r.Recorder == nil {
		return
	}
	r.Recorder.Event(obj, eventType, reason, observability.Redact(message))
}

func isAuthorizationError(err error) bool {
	return apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) || controller.ClassifyError(err) == controller.ClassAuthorization
}

// Reconcile reconciles one Tenant. A recovered panic becomes a wrapped error;
// Forbidden/Unauthorized API errors are terminal with no indefinite retry
// (BR6.3).
func (r *TenantReconciler) Reconcile(ctx context.Context, req ctrl.Request) (res ctrl.Result, err error) {
	start := time.Now()
	clock := r.clock()
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic recovered in Tenant reconcile: %v", observability.Redact(fmt.Sprint(rec)))
		}
		r.Metrics.recordReconcile("tenancy-tenant", err, time.Since(start).Seconds())
		if r.Log.GetSink() != nil {
			fields := []interface{}{"controller", "tenancy-tenant", "tenant", req.Name, "durationMs", time.Since(start).Milliseconds()}
			if err != nil {
				r.Log.Error(err, "reconcile outcome", append(fields, "errorKind", controller.ClassifyError(err).String())...)
			} else {
				r.Log.Info("reconcile outcome", fields...)
			}
		}
	}()

	tenant := &v1alpha1.Tenant{}
	if getErr := r.Client.Get(ctx, req.NamespacedName, tenant); getErr != nil {
		if apierrors.IsNotFound(getErr) {
			if r.Index != nil {
				r.Index.RemoveTenant(req.Name)
				r.Metrics.setIndexSize(r.Index.Len())
			}
			if r.Enforcer != nil {
				r.Enforcer.RemoveTenant(req.Name)
			}
			return ctrl.Result{}, nil
		}
		if isAuthorizationError(getErr) {
			if r.Log.GetSink() != nil {
				r.Log.Error(getErr, "forbidden reading Tenant; terminal until RBAC changes", "tenant", req.Name)
			}
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get Tenant %s: %w", req.Name, getErr)
	}

	now := clock.Now().UTC()
	oldPhase := tenant.Status.Phase
	oldObserved := tenant.Status.ObservedGeneration
	oldQuota := tenant.Status.QuotaEnforcementStatus
	oldRate := tenant.Status.RateLimitEnforcementStatus

	if verr := ValidateTenantSpec(tenant.Spec); verr != nil {
		message := fmt.Sprintf("validation failed: %s; correct the Tenant spec and retry; no partial RBAC/namespace/quota state was created", verr.Error())
		tenant.Status.TenantId = tenant.Name
		tenant.Status.Phase = v1alpha1.TenantPhaseFailed
		tenant.Status.ObservedGeneration = tenant.Generation
		conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed, observability.Redact(message), now))
		tenant.Status.Conditions = conds
		r.emit(tenant, corev1.EventTypeWarning, EventTenantValidationFailed, "Tenant "+tenant.Name+": "+message)
		if uerr := r.updateStatus(ctx, tenant); uerr != nil {
			return ctrl.Result{}, uerr
		}
		r.refreshTenantGauge(ctx)
		return ctrl.Result{}, nil
	}

	if !tenant.DeletionTimestamp.IsZero() {
		return r.reconcileDeleting(ctx, tenant, now)
	}

	if !hasString(tenant.Finalizers, Finalizer) {
		tenant.Finalizers = append(tenant.Finalizers, Finalizer)
		if uerr := r.Client.Update(ctx, tenant); uerr != nil {
			if isAuthorizationError(uerr) {
				r.handleAuthzError(ctx, tenant, uerr, now)
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, fmt.Errorf("add finalizer to Tenant %s: %w", tenant.Name, uerr)
		}
	}

	if tenant.Spec.DeletionRequested {
		pctx, cancel := context.WithCancel(ctx)
		defer cancel()
		completed, _, derr := r.performExplicitDeletion(pctx, tenant, now)
		if derr != nil {
			if isAuthorizationError(derr) {
				r.handleAuthzError(ctx, tenant, derr, now)
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, derr
		}
		if completed {
			if r.Enforcer != nil {
				r.Enforcer.RemoveTenant(tenant.Name)
			}
			if r.Index != nil {
				r.Index.RemoveTenant(tenant.Name)
				r.Metrics.setIndexSize(r.Index.Len())
			}
			r.refreshTenantGauge(ctx)
		}
		return ctrl.Result{}, nil
	}

	if tenant.Spec.Suspended {
		return r.reconcileSuspended(ctx, tenant, now, oldPhase)
	}

	return r.reconcileActive(ctx, tenant, now, oldPhase, oldObserved, oldQuota, oldRate)
}

func (r *TenantReconciler) updateStatus(ctx context.Context, tenant *v1alpha1.Tenant) error {
	if uerr := r.Client.Status().Update(ctx, tenant); uerr != nil {
		if isAuthorizationError(uerr) {
			msg := "status update denied by Kubernetes RBAC: " + observability.Redact(uerr.Error()) + "; check docs/rbac-matrix.md; no indefinite retry until permissions change"
			r.emit(tenant, corev1.EventTypeWarning, v1alpha1.ReasonAuthorizationFailed, "Tenant "+tenant.Name+": "+msg)
			if r.Log.GetSink() != nil {
				r.Log.Error(uerr, "forbidden updating Tenant status; terminal", "tenant", tenant.Name)
			}
			return nil
		}
		return fmt.Errorf("update Tenant %s status: %w", tenant.Name, uerr)
	}
	return nil
}

func (r *TenantReconciler) handleAuthzError(ctx context.Context, tenant *v1alpha1.Tenant, err error, now time.Time) {
	msg := "Kubernetes RBAC denied a tenancy action: " + observability.Redact(err.Error()) + "; check the least-privilege matrix in docs/rbac-matrix.md; no indefinite retry until permissions change"
	conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonAuthorizationFailed, msg, now))
	tenant.Status.Conditions = conds
	tenant.Status.ObservedGeneration = tenant.Generation
	r.emit(tenant, corev1.EventTypeWarning, v1alpha1.ReasonAuthorizationFailed, "Tenant "+tenant.Name+": "+msg)
	_ = r.Client.Status().Update(ctx, tenant)
	if r.Log.GetSink() != nil {
		r.Log.Error(err, "tenancy action forbidden by Kubernetes RBAC; terminal until permissions change", "tenant", tenant.Name, "errorKind", controller.ClassifyError(err).String())
	}
}

func (r *TenantReconciler) reconcileSuspended(ctx context.Context, tenant *v1alpha1.Tenant, now time.Time, oldPhase string) (ctrl.Result, error) {
	if r.Enforcer != nil {
		r.Enforcer.SetSuspended(tenant.Name, true)
	}
	if r.Index != nil {
		_ = r.Index.SetTenantOwned(tenant.Name, tenant.Spec.Namespaces)
		r.Metrics.setIndexSize(r.Index.Len())
	}
	tenant.Status.TenantId = tenant.Name
	tenant.Status.Phase = v1alpha1.TenantPhaseSuspended
	tenant.Status.Namespaces = append([]string{}, tenant.Spec.Namespaces...)
	tenant.Status.ObservedGeneration = tenant.Generation
	if tenant.Status.QuotaEnforcementStatus == "" {
		tenant.Status.QuotaEnforcementStatus = v1alpha1.EnforcementStatusPending
	}
	if tenant.Status.RateLimitEnforcementStatus == "" {
		tenant.Status.RateLimitEnforcementStatus = v1alpha1.EnforcementStatusPending
	}
	if tenant.Status.DeletionStatus == "" {
		tenant.Status.DeletionStatus = v1alpha1.DeletionStatusNotRequested
	}
	msg := "tenant suspended: access and ingestion stopped; existing data retained per retention policy (metrics/logs/traces); set spec.suspended=false to resume"
	conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, ReasonSuspended, msg, now))
	conds, _ = v1alpha1.SetCondition(conds, v1alpha1.NewCondition(ConditionSuspended, metav1.ConditionTrue, ReasonSuspended, msg, now))
	tenant.Status.Conditions = conds
	if oldPhase != v1alpha1.TenantPhaseSuspended {
		r.emit(tenant, corev1.EventTypeNormal, EventTenantSuspended, "Tenant "+tenant.Name+" suspended: access and ingestion stopped, data retained")
	}
	if uerr := r.updateStatus(ctx, tenant); uerr != nil {
		return ctrl.Result{}, uerr
	}
	r.refreshTenantGauge(ctx)
	return ctrl.Result{}, nil
}

func (r *TenantReconciler) reconcileActive(ctx context.Context, tenant *v1alpha1.Tenant, now time.Time, oldPhase string, oldObserved int64, oldQuota, oldRate string) (ctrl.Result, error) {
	if r.Enforcer != nil {
		r.Enforcer.SetSuspended(tenant.Name, false)
	}
	conflictNs, conflictTenant, cerr := r.findOwnershipConflict(ctx, tenant)
	if cerr != nil {
		if isAuthorizationError(cerr) {
			r.handleAuthzError(ctx, tenant, cerr, now)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("check namespace ownership for Tenant %s: %w", tenant.Name, cerr)
	}
	if conflictNs != "" {
		r.Metrics.incConflict("tenant")
		msg := fmt.Sprintf("namespace %q is already owned by tenant %q; ownership unchanged, correct spec.namespaces", conflictNs, conflictTenant)
		tenant.Status.TenantId = tenant.Name
		tenant.Status.Phase = v1alpha1.TenantPhaseFailed
		tenant.Status.ObservedGeneration = tenant.Generation
		conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, ReasonOwnershipConflict, msg, now))
		tenant.Status.Conditions = conds
		r.emit(tenant, corev1.EventTypeWarning, EventNamespaceMappingConflict, "Tenant "+tenant.Name+": "+msg)
		if uerr := r.updateStatus(ctx, tenant); uerr != nil {
			return ctrl.Result{}, uerr
		}
		r.refreshTenantGauge(ctx)
		return ctrl.Result{}, nil
	}
	if r.Index != nil {
		if ierr := r.Index.SetTenantOwned(tenant.Name, tenant.Spec.Namespaces); ierr != nil {
			r.Metrics.incConflict("tenant")
			return ctrl.Result{}, fmt.Errorf("index owned namespaces for Tenant %s: %w", tenant.Name, ierr)
		}
		r.Metrics.setIndexSize(r.Index.Len())
	}

	if merr := r.reconcileOwnedMappings(ctx, tenant); merr != nil {
		if isAuthorizationError(merr) {
			r.handleAuthzError(ctx, tenant, merr, now)
			return ctrl.Result{}, nil
		}
		if controller.IsTerminal(merr) {
			r.recordActiveFailure(ctx, tenant, now, ReasonOwnershipConflict, observability.Redact(merr.Error()))
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, merr
	}

	if rberr := r.reconcileRBAC(ctx, tenant); rberr != nil {
		if isAuthorizationError(rberr) {
			r.handleAuthzError(ctx, tenant, rberr, now)
			return ctrl.Result{}, nil
		}
		r.Metrics.incRBACSync("error")
		r.emit(tenant, corev1.EventTypeWarning, EventRBACBindingFailed, "Tenant "+tenant.Name+" RBAC binding reconcile failed: "+observability.Redact(rberr.Error()))
		return ctrl.Result{}, rberr
	}
	r.Metrics.incRBACSync("success")

	quotaStatus, rateStatus, lerr := r.reconcileWorkloadLimits(ctx, tenant)
	if lerr != nil {
		if isAuthorizationError(lerr) {
			r.handleAuthzError(ctx, tenant, lerr, now)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, lerr
	}

	tenant.Status.TenantId = tenant.Name
	tenant.Status.Phase = v1alpha1.TenantPhaseActive
	tenant.Status.Namespaces = append([]string{}, tenant.Spec.Namespaces...)
	tenant.Status.ObservedGeneration = tenant.Generation
	tenant.Status.QuotaEnforcementStatus = quotaStatus
	tenant.Status.RateLimitEnforcementStatus = rateStatus
	if tenant.Status.DeletionStatus == "" {
		tenant.Status.DeletionStatus = v1alpha1.DeletionStatusNotRequested
	}
	readyMsg := "tenant reconciled: namespaces, RBAC bindings, resource quotas, rate limits and retention scope applied"
	conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionTrue, v1alpha1.ReasonReconciled, readyMsg, now))
	conds, _ = v1alpha1.SetCondition(conds, v1alpha1.NewCondition(ConditionSuspended, metav1.ConditionFalse, ReasonActive, "tenant is active", now))
	tenant.Status.Conditions = conds
	if oldQuota != quotaStatus || (oldQuota == "" && quotaStatus != "") {
		r.Metrics.incQuotaStatus(quotaStatus)
	}
	if oldRate != rateStatus || (oldRate == "" && rateStatus != "") {
		r.Metrics.incRateLimitStatus(rateStatus)
	}
	if oldPhase != v1alpha1.TenantPhaseActive || oldObserved != tenant.Generation {
		r.emit(tenant, corev1.EventTypeNormal, EventTenantReady, fmt.Sprintf("Tenant %s reconciled: phase Active; namespaces=%v", tenant.Name, tenant.Spec.Namespaces))
	}
	if uerr := r.updateStatus(ctx, tenant); uerr != nil {
		return ctrl.Result{}, uerr
	}
	r.refreshTenantGauge(ctx)
	return ctrl.Result{}, nil
}

func (r *TenantReconciler) recordActiveFailure(ctx context.Context, tenant *v1alpha1.Tenant, now time.Time, reason, message string) {
	tenant.Status.Phase = v1alpha1.TenantPhaseFailed
	tenant.Status.ObservedGeneration = tenant.Generation
	conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, reason, message, now))
	tenant.Status.Conditions = conds
	eventReason := reason
	if reason == ReasonOwnershipConflict {
		eventReason = EventNamespaceMappingConflict
	}
	r.emit(tenant, corev1.EventTypeWarning, eventReason, "Tenant "+tenant.Name+": "+message)
	if uerr := r.updateStatus(ctx, tenant); uerr != nil && r.Log.GetSink() != nil {
		r.Log.Error(uerr, "failed recording tenant failure condition", "tenant", tenant.Name)
	}
	r.refreshTenantGauge(ctx)
}

func (r *TenantReconciler) findOwnershipConflict(ctx context.Context, tenant *v1alpha1.Tenant) (string, string, error) {
	desired := make(map[string]struct{}, len(tenant.Spec.Namespaces))
	for _, ns := range tenant.Spec.Namespaces {
		desired[ns] = struct{}{}
	}
	tenants := &v1alpha1.TenantList{}
	if err := r.Client.List(ctx, tenants); err != nil {
		return "", "", err
	}
	sort.Slice(tenants.Items, func(i, j int) bool { return tenants.Items[i].Name < tenants.Items[j].Name })
	for i := range tenants.Items {
		other := &tenants.Items[i]
		if other.Name == tenant.Name {
			continue
		}
		for _, ns := range other.Spec.Namespaces {
			if _, claimed := desired[ns]; claimed {
				return ns, other.Name, nil
			}
		}
	}
	mappings := &v1alpha1.NamespaceMappingList{}
	if err := r.Client.List(ctx, mappings); err != nil {
		return "", "", err
	}
	sort.Slice(mappings.Items, func(i, j int) bool { return mappings.Items[i].Name < mappings.Items[j].Name })
	for i := range mappings.Items {
		m := &mappings.Items[i]
		if m.Spec.TenantId == tenant.Name {
			continue
		}
		if m.Status.Status == string(v1alpha1.NamespaceMappingStatusConflict) {
			continue
		}
		if _, claimed := desired[m.Spec.Namespace]; !claimed {
			continue
		}
		if m.Spec.MappingType == v1alpha1.NamespaceMappingTypeOwned || m.Spec.OwnedByTenant {
			return m.Spec.Namespace, m.Spec.TenantId, nil
		}
	}
	return "", "", nil
}

func (r *TenantReconciler) reconcileOwnedMappings(ctx context.Context, tenant *v1alpha1.Tenant) error {
	namespaces := append([]string{}, tenant.Spec.Namespaces...)
	sort.Strings(namespaces)
	desired := make(map[string]struct{}, len(namespaces))
	for _, ns := range namespaces {
		desired[ns] = struct{}{}
		mappingName := OwnedMappingName(ns)
		mapping := &v1alpha1.NamespaceMapping{}
		getErr := r.Client.Get(ctx, types.NamespacedName{Name: mappingName}, mapping)
		if getErr != nil {
			if !apierrors.IsNotFound(getErr) {
				return fmt.Errorf("get owned NamespaceMapping %s: %w", mappingName, getErr)
			}
			mapping = &v1alpha1.NamespaceMapping{
				TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NamespaceMapping"},
				ObjectMeta: metav1.ObjectMeta{
					Name:   mappingName,
					Labels: ownedLabels(tenant.Name, "owned"),
				},
				Spec: v1alpha1.NamespaceMappingSpec{
					TenantId:      tenant.Name,
					Namespace:     ns,
					MappingType:   v1alpha1.NamespaceMappingTypeOwned,
					OwnedByTenant: true,
				},
			}
			if cerr := r.Client.Create(ctx, mapping); cerr != nil {
				return fmt.Errorf("create owned NamespaceMapping %s: %w", mappingName, cerr)
			}
		} else {
			if mapping.Spec.TenantId != tenant.Name {
				return controller.Terminal(controller.ClassValidation, fmt.Errorf("owned NamespaceMapping %s belongs to tenant %q; ownership unchanged for %q", mappingName, mapping.Spec.TenantId, tenant.Name))
			}
			updated := mapping.DeepCopy()
			if updated.Labels == nil {
				updated.Labels = map[string]string{}
			}
			updated.Labels[LabelTenant] = tenant.Name
			updated.Labels[LabelManagedBy] = ManagedByValue
			updated.Labels[LabelMapping] = "owned"
			updated.Spec = v1alpha1.NamespaceMappingSpec{
				TenantId:      tenant.Name,
				Namespace:     ns,
				MappingType:   v1alpha1.NamespaceMappingTypeOwned,
				OwnedByTenant: true,
			}
			if !reflect.DeepEqual(updated.Labels, mapping.Labels) || !reflect.DeepEqual(updated.Spec, mapping.Spec) {
				if uerr := r.Client.Update(ctx, updated); uerr != nil {
					return fmt.Errorf("update owned NamespaceMapping %s: %w", mappingName, uerr)
				}
				mapping = updated
			}
		}
		status := mapping.Status
		status.Status = string(v1alpha1.NamespaceMappingStatusActive)
		status.Message = fmt.Sprintf("namespace %q owned by tenant %q", ns, tenant.Name)
		status.ObservedGeneration = mapping.Generation
		status.Conditions, _ = v1alpha1.SetCondition(status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionTrue, v1alpha1.ReasonReconciled,
			fmt.Sprintf("namespace %q owned by tenant %q", ns, tenant.Name), time.Now().UTC()))
		if !reflect.DeepEqual(status, mapping.Status) {
			mapping.Status = status
			if serr := r.Client.Status().Update(ctx, mapping); serr != nil {
				return fmt.Errorf("update owned NamespaceMapping %s status: %w", mappingName, serr)
			}
		}
		if r.Index != nil {
			r.Index.RegisterMappingName(mappingName, ns)
		}
	}

	// Remove stale U2-owned mappings for namespaces no longer in spec.namespaces.
	list := &v1alpha1.NamespaceMappingList{}
	if err := r.Client.List(ctx, list, client.MatchingLabels{LabelTenant: tenant.Name, LabelManagedBy: ManagedByValue, LabelMapping: "owned"}); err != nil {
		return fmt.Errorf("list owned NamespaceMappings: %w", err)
	}
	for i := range list.Items {
		m := &list.Items[i]
		if _, keep := desired[m.Spec.Namespace]; keep {
			continue
		}
		if derr := r.Client.Delete(ctx, m); derr != nil && !apierrors.IsNotFound(derr) {
			return fmt.Errorf("delete stale NamespaceMapping %s: %w", m.Name, derr)
		}
		if r.Index != nil {
			r.Index.RemoveMappingName(m.Name)
		}
	}
	r.refreshMappingGauge(ctx)
	return nil
}

func ownedLabels(tenantName, mappingType string) map[string]string {
	return map[string]string{
		LabelTenant:    tenantName,
		LabelManagedBy: ManagedByValue,
		LabelMapping:   mappingType,
	}
}

func (r *TenantReconciler) reconcileRBAC(ctx context.Context, tenant *v1alpha1.Tenant) error {
	desired, err := RoleBindingsForTenant(tenant.Name, tenant.Spec.Namespaces, tenant.Spec.RbacBindings)
	if err != nil {
		return controller.ValidationError("%v", err)
	}
	desiredKeys := make(map[string]struct{}, len(desired))
	changed := false
	for _, rb := range desired {
		desiredKeys[rb.Namespace+"/"+rb.Name] = struct{}{}
		existing := &rbacv1.RoleBinding{}
		getErr := r.Client.Get(ctx, types.NamespacedName{Namespace: rb.Namespace, Name: rb.Name}, existing)
		if getErr != nil {
			if !apierrors.IsNotFound(getErr) {
				return fmt.Errorf("get RoleBinding %s/%s: %w", rb.Namespace, rb.Name, getErr)
			}
			if cerr := r.Client.Create(ctx, rb); cerr != nil {
				return fmt.Errorf("create RoleBinding %s/%s: %w", rb.Namespace, rb.Name, cerr)
			}
			changed = true
			continue
		}
		if !reflect.DeepEqual(existing.RoleRef, rb.RoleRef) || !reflect.DeepEqual(existing.Subjects, rb.Subjects) || !reflect.DeepEqual(existing.Labels, rb.Labels) {
			existing.RoleRef = rb.RoleRef
			existing.Subjects = append([]rbacv1.Subject{}, rb.Subjects...)
			existing.Labels = rb.Labels
			if uerr := r.Client.Update(ctx, existing); uerr != nil {
				return fmt.Errorf("update RoleBinding %s/%s: %w", rb.Namespace, rb.Name, uerr)
			}
			changed = true
		}
	}
	list := &rbacv1.RoleBindingList{}
	if err := r.Client.List(ctx, list, client.MatchingLabels{LabelTenant: tenant.Name, LabelManagedBy: ManagedByValue}); err != nil {
		return fmt.Errorf("list tenant RoleBindings: %w", err)
	}
	for i := range list.Items {
		rb := &list.Items[i]
		if _, keep := desiredKeys[rb.Namespace+"/"+rb.Name]; keep {
			continue
		}
		if derr := r.Client.Delete(ctx, rb); derr != nil && !apierrors.IsNotFound(derr) {
			return fmt.Errorf("delete stale RoleBinding %s/%s: %w", rb.Namespace, rb.Name, derr)
		}
		changed = true
	}
	if changed {
		r.emit(tenant, corev1.EventTypeNormal, EventRBACBindingUpdated, "Tenant "+tenant.Name+" RBAC RoleBindings reconciled to least-privilege built-in roles")
	}
	return nil
}

func (r *TenantReconciler) reconcileWorkloadLimits(ctx context.Context, tenant *v1alpha1.Tenant) (string, string, error) {
	quotaStatus := v1alpha1.EnforcementStatusEnforced
	rateStatus := v1alpha1.EnforcementStatusEnforced
	if r.Enforcer != nil {
		hadObserved := tenant.Status.ObservedGeneration > 0
		if changed := r.Enforcer.SetQuota(tenant.Name, tenant.Spec.Quotas); changed && hadObserved {
			r.emit(tenant, corev1.EventTypeNormal, EventQuotaUpdated, fmt.Sprintf("Tenant %s resource quota updated: %s", tenant.Name, quotaSummary(tenant.Spec.Quotas)))
		}
		if changed := r.Enforcer.SetRateLimits(tenant.Name, tenant.Spec.RateLimits); changed && hadObserved {
			r.emit(tenant, corev1.EventTypeNormal, EventRateLimitUpdated, fmt.Sprintf("Tenant %s rate limits updated: %s", tenant.Name, rateSummary(tenant.Spec.RateLimits)))
		}
		quotaStatus = r.Enforcer.QuotaStatus(tenant.Name)
		rateStatus = r.Enforcer.RateLimitStatus(tenant.Name)
	}
	namespaces := append([]string{}, tenant.Spec.Namespaces...)
	sort.Strings(namespaces)
	desiredNS := make(map[string]struct{}, len(namespaces))
	for _, ns := range namespaces {
		desiredNS[ns] = struct{}{}
	}
	quota := buildResourceQuota(tenant)
	limitRange := buildLimitRange(tenant)
	for _, ns := range namespaces {
		if err := r.applyResourceQuota(ctx, ns, quota); err != nil {
			return "", "", err
		}
		if err := r.applyLimitRange(ctx, ns, limitRange); err != nil {
			return "", "", err
		}
	}
	// Cleanup stale owned quota/limitrange objects in removed namespaces.
	rqList := &corev1.ResourceQuotaList{}
	if err := r.Client.List(ctx, rqList, client.MatchingLabels{LabelTenant: tenant.Name, LabelManagedBy: ManagedByValue}); err != nil {
		return "", "", fmt.Errorf("list tenant ResourceQuotas: %w", err)
	}
	for i := range rqList.Items {
		rq := &rqList.Items[i]
		if _, keep := desiredNS[rq.Namespace]; keep {
			continue
		}
		if derr := r.Client.Delete(ctx, rq); derr != nil && !apierrors.IsNotFound(derr) {
			return "", "", fmt.Errorf("delete stale ResourceQuota %s/%s: %w", rq.Namespace, rq.Name, derr)
		}
	}
	lrList := &corev1.LimitRangeList{}
	if err := r.Client.List(ctx, lrList, client.MatchingLabels{LabelTenant: tenant.Name, LabelManagedBy: ManagedByValue}); err != nil {
		return "", "", fmt.Errorf("list tenant LimitRanges: %w", err)
	}
	for i := range lrList.Items {
		lr := &lrList.Items[i]
		if _, keep := desiredNS[lr.Namespace]; keep {
			continue
		}
		if derr := r.Client.Delete(ctx, lr); derr != nil && !apierrors.IsNotFound(derr) {
			return "", "", fmt.Errorf("delete stale LimitRange %s/%s: %w", lr.Namespace, lr.Name, derr)
		}
	}
	return quotaStatus, rateStatus, nil
}

func quotaSummary(q *v1alpha1.TenantQuotas) string {
	if q == nil {
		return "none"
	}
	pods := "unset"
	if q.Pods != nil {
		pods = fmt.Sprintf("%d", *q.Pods)
	}
	return fmt.Sprintf("{cpu:%s memory:%s pods:%s storage:%s}", q.CPU, q.Memory, pods, q.Storage)
}

func rateSummary(rl *v1alpha1.TenantRateLimits) string {
	if rl == nil {
		return "none"
	}
	rpm := "unset"
	if rl.RequestsPerMinute != nil {
		rpm = fmt.Sprintf("%d", *rl.RequestsPerMinute)
	}
	card := "unset"
	if rl.CardinalityLimit != nil {
		card = fmt.Sprintf("%d", *rl.CardinalityLimit)
	}
	conc := "unset"
	if rl.QueryConcurrencyLimit != nil {
		conc = fmt.Sprintf("%d", *rl.QueryConcurrencyLimit)
	}
	return fmt.Sprintf("{requestsPerMinute:%s ingestBytesPerDay:%s cardinalityLimit:%s queryConcurrencyLimit:%s}", rpm, rl.IngestBytesPerDay, card, conc)
}

func buildResourceQuota(tenant *v1alpha1.Tenant) *corev1.ResourceQuota {
	q := tenant.Spec.Quotas
	if q == nil {
		return nil
	}
	hard := corev1.ResourceList{}
	if q.CPU != "" {
		if parsed, err := resource.ParseQuantity(q.CPU); err == nil {
			hard[corev1.ResourceCPU] = parsed
		}
	}
	if q.Memory != "" {
		if parsed, err := resource.ParseQuantity(q.Memory); err == nil {
			hard[corev1.ResourceMemory] = parsed
		}
	}
	if q.Storage != "" {
		if parsed, err := resource.ParseQuantity(q.Storage); err == nil {
			hard[corev1.ResourceStorage] = parsed
		}
	}
	if q.Pods != nil {
		hard[corev1.ResourcePods] = *resource.NewQuantity(int64(*q.Pods), resource.DecimalSI)
	}
	if len(hard) == 0 {
		return nil
	}
	return &corev1.ResourceQuota{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ResourceQuota"},
		ObjectMeta: metav1.ObjectMeta{
			Name:   QuotaName,
			Labels: ownedLabels(tenant.Name, "quota"),
		},
		Spec: corev1.ResourceQuotaSpec{Hard: hard},
	}
}

func buildLimitRange(tenant *v1alpha1.Tenant) *corev1.LimitRange {
	q := tenant.Spec.Quotas
	if q == nil {
		return nil
	}
	max := corev1.ResourceList{}
	if q.CPU != "" {
		if parsed, err := resource.ParseQuantity(q.CPU); err == nil {
			max[corev1.ResourceCPU] = parsed
		}
	}
	if q.Memory != "" {
		if parsed, err := resource.ParseQuantity(q.Memory); err == nil {
			max[corev1.ResourceMemory] = parsed
		}
	}
	if len(max) == 0 {
		return nil
	}
	return &corev1.LimitRange{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "LimitRange"},
		ObjectMeta: metav1.ObjectMeta{
			Name:   LimitRangeName,
			Labels: ownedLabels(tenant.Name, "limits"),
		},
		Spec: corev1.LimitRangeSpec{
			Limits: []corev1.LimitRangeItem{{Type: corev1.LimitTypeContainer, Max: max}},
		},
	}
}

func resourceListsEqual(a, b corev1.ResourceList) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || av.Cmp(bv) != 0 {
			return false
		}
	}
	return true
}

func (r *TenantReconciler) applyResourceQuota(ctx context.Context, namespace string, template *corev1.ResourceQuota) error {
	existing := &corev1.ResourceQuota{}
	err := r.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: QuotaName}, existing)
	if template == nil {
		if err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}
			return fmt.Errorf("get ResourceQuota %s/%s: %w", namespace, QuotaName, err)
		}
		if existing.Labels[LabelManagedBy] != ManagedByValue {
			return nil
		}
		if derr := r.Client.Delete(ctx, existing); derr != nil && !apierrors.IsNotFound(derr) {
			return fmt.Errorf("delete ResourceQuota %s/%s: %w", namespace, QuotaName, derr)
		}
		return nil
	}
	desired := template.DeepCopy()
	desired.Namespace = namespace
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get ResourceQuota %s/%s: %w", namespace, QuotaName, err)
		}
		if cerr := r.Client.Create(ctx, desired); cerr != nil {
			return fmt.Errorf("create ResourceQuota %s/%s: %w", namespace, QuotaName, cerr)
		}
		return nil
	}
	if !resourceListsEqual(existing.Spec.Hard, desired.Spec.Hard) || !reflect.DeepEqual(existing.Labels, desired.Labels) {
		existing.Spec.Hard = desired.Spec.Hard
		existing.Labels = desired.Labels
		if uerr := r.Client.Update(ctx, existing); uerr != nil {
			return fmt.Errorf("update ResourceQuota %s/%s: %w", namespace, QuotaName, uerr)
		}
	}
	return nil
}

func (r *TenantReconciler) applyLimitRange(ctx context.Context, namespace string, template *corev1.LimitRange) error {
	existing := &corev1.LimitRange{}
	err := r.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: LimitRangeName}, existing)
	if template == nil {
		if err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}
			return fmt.Errorf("get LimitRange %s/%s: %w", namespace, LimitRangeName, err)
		}
		if existing.Labels[LabelManagedBy] != ManagedByValue {
			return nil
		}
		if derr := r.Client.Delete(ctx, existing); derr != nil && !apierrors.IsNotFound(derr) {
			return fmt.Errorf("delete LimitRange %s/%s: %w", namespace, LimitRangeName, derr)
		}
		return nil
	}
	desired := template.DeepCopy()
	desired.Namespace = namespace
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get LimitRange %s/%s: %w", namespace, LimitRangeName, err)
		}
		if cerr := r.Client.Create(ctx, desired); cerr != nil {
			return fmt.Errorf("create LimitRange %s/%s: %w", namespace, LimitRangeName, cerr)
		}
		return nil
	}
	if !reflect.DeepEqual(existing.Spec, desired.Spec) || !reflect.DeepEqual(existing.Labels, desired.Labels) {
		existing.Spec = desired.Spec
		existing.Labels = desired.Labels
		if uerr := r.Client.Update(ctx, existing); uerr != nil {
			return fmt.Errorf("update LimitRange %s/%s: %w", namespace, LimitRangeName, uerr)
		}
	}
	return nil
}

func (r *TenantReconciler) validateDeletionRef(ctx context.Context, tenant *v1alpha1.Tenant) error {
	ref := strings.TrimSpace(tenant.Spec.DeletionDecisionRef)
	if ref == "" {
		return fmt.Errorf("%w: spec.deletionRequested requires spec.deletionDecisionRef referencing an immutable AuditDecisionRecord", ErrDeletionRejected)
	}
	rec := &v1alpha1.AuditDecisionRecord{}
	err := r.Client.Get(ctx, types.NamespacedName{Name: ref}, rec)
	if err != nil {
		if apierrors.IsNotFound(err) {
			list := &v1alpha1.AuditDecisionRecordList{}
			if lerr := r.Client.List(ctx, list); lerr != nil {
				if isAuthorizationError(lerr) {
					return lerr
				}
				return fmt.Errorf("list AuditDecisionRecords: %w", lerr)
			}
			found := false
			for i := range list.Items {
				if list.Items[i].Spec.DecisionId == ref {
					rec = &list.Items[i]
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("%w: deletionDecisionRef %q does not reference an existing immutable AuditDecisionRecord", ErrDeletionRejected, ref)
			}
		} else if isAuthorizationError(err) {
			return err
		} else {
			return fmt.Errorf("get AuditDecisionRecord %q: %w", ref, err)
		}
	}
	if verr := ValidateDeletionDecision(rec); verr != nil {
		return fmt.Errorf("%w: deletionDecisionRef %q is not a valid immutable AuditDecisionRecord: %v", ErrDeletionRejected, ref, verr)
	}
	return nil
}

func (r *TenantReconciler) performExplicitDeletion(ctx context.Context, tenant *v1alpha1.Tenant, now time.Time) (completed bool, rejected bool, err error) {
	ref := strings.TrimSpace(tenant.Spec.DeletionDecisionRef)
	if tenant.Status.DeletionStatus == v1alpha1.DeletionStatusCompleted && tenant.Status.DeletionDecisionId == ref {
		return true, false, nil
	}
	if tenant.Status.DeletionStatus == "" || tenant.Status.DeletionStatus == v1alpha1.DeletionStatusNotRequested {
		tenant.Status.TenantId = tenant.Name
		tenant.Status.DeletionStatus = v1alpha1.DeletionStatusRequested
		tenant.Status.ObservedGeneration = tenant.Generation
		r.Metrics.incDeletionStatus(v1alpha1.DeletionStatusRequested)
		if uerr := r.updateStatus(ctx, tenant); uerr != nil {
			return false, false, uerr
		}
	}
	if verr := r.validateDeletionRef(ctx, tenant); verr != nil {
		tenant.Status.DeletionStatus = v1alpha1.DeletionStatusFailed
		tenant.Status.DeletionDecisionId = ref
		msg := "explicit deletion rejected: " + observability.Redact(verr.Error())
		conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonDeletionRejected, msg, now))
		tenant.Status.Conditions = conds
		r.Metrics.incDeletionStatus(v1alpha1.DeletionStatusFailed)
		r.emit(tenant, corev1.EventTypeWarning, EventDeletionRejected, "Tenant "+tenant.Name+": "+msg)
		r.emit(tenant, corev1.EventTypeWarning, EventDeletionFailed, "Tenant "+tenant.Name+": "+msg)
		if uerr := r.updateStatus(ctx, tenant); uerr != nil {
			return false, true, uerr
		}
		if errors.Is(verr, ErrDeletionRejected) {
			return false, true, nil
		}
		return false, true, verr
	}

	tenant.Status.Phase = v1alpha1.TenantPhaseDeleting
	tenant.Status.DeletionStatus = v1alpha1.DeletionStatusInProgress
	tenant.Status.ObservedGeneration = tenant.Generation
	r.Metrics.incDeletionStatus(v1alpha1.DeletionStatusInProgress)
	if uerr := r.updateStatus(ctx, tenant); uerr != nil {
		return false, false, uerr
	}

	if r.ErasureHandoff != nil {
		req := ErasureRequest{
			TenantId:            tenant.Name,
			Namespaces:          append([]string{}, tenant.Spec.Namespaces...),
			Retention:           RetentionOrDefault(tenant.Spec.Retention),
			DataClassification:  append([]string{}, tenant.Spec.DataClassification...),
			DeletionDecisionRef: ref,
		}
		if herr := r.ErasureHandoff.Handoff(ctx, req); herr != nil {
			msg := "explicit deletion erasure handoff failed: " + observability.Redact(herr.Error()) + "; data retained, retry"
			tenant.Status.DeletionStatus = v1alpha1.DeletionStatusFailed
			conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonDeletionFailed, msg, now))
			tenant.Status.Conditions = conds
			r.Metrics.incDeletionStatus(v1alpha1.DeletionStatusFailed)
			r.emit(tenant, corev1.EventTypeWarning, EventDeletionFailed, "Tenant "+tenant.Name+": "+msg)
			_ = r.updateStatus(ctx, tenant)
			return false, false, fmt.Errorf("erasure handoff for tenant %s: %w", tenant.Name, herr)
		}
	}
	if cerr := r.cleanupOwnedObjects(ctx, tenant.Name); cerr != nil {
		msg := "explicit deletion cleanup of U2-owned objects failed: " + observability.Redact(cerr.Error()) + "; data retained"
		tenant.Status.DeletionStatus = v1alpha1.DeletionStatusFailed
		conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonDeletionFailed, msg, now))
		tenant.Status.Conditions = conds
		r.Metrics.incDeletionStatus(v1alpha1.DeletionStatusFailed)
		r.emit(tenant, corev1.EventTypeWarning, EventDeletionFailed, "Tenant "+tenant.Name+": "+msg)
		_ = r.updateStatus(ctx, tenant)
		return false, false, fmt.Errorf("cleanup U2-owned objects for tenant %s: %w", tenant.Name, cerr)
	}

	tenant.Status.Phase = v1alpha1.TenantPhaseDeleting
	tenant.Status.DeletionStatus = v1alpha1.DeletionStatusCompleted
	tenant.Status.DeletionDecisionId = ref
	tenant.Status.ObservedGeneration = tenant.Generation
	msg := "explicit tenant deletion completed: erasure scope handed to compliance mapper; only U2-owned objects removed; namespaces/workloads/telemetry left to U14 erasure per retention policy"
	conds, _ := v1alpha1.SetCondition(tenant.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonDeletionCompleted, msg, now))
	tenant.Status.Conditions = conds
	r.Metrics.incDeletionStatus(v1alpha1.DeletionStatusCompleted)
	r.emit(tenant, corev1.EventTypeNormal, EventDeletionRecorded, "Tenant "+tenant.Name+" explicit deletion completed with immutable decision "+ref+"; erasure scope handed to U14 ComplianceMapper")
	if uerr := r.updateStatus(ctx, tenant); uerr != nil {
		return false, false, uerr
	}
	return true, false, nil
}

func (r *TenantReconciler) cleanupOwnedObjects(ctx context.Context, tenantName string) error {
	selector := client.MatchingLabels{LabelTenant: tenantName, LabelManagedBy: ManagedByValue}
	rbList := &rbacv1.RoleBindingList{}
	if err := r.Client.List(ctx, rbList, selector); err != nil {
		return fmt.Errorf("list tenant RoleBindings: %w", err)
	}
	for i := range rbList.Items {
		obj := &rbList.Items[i]
		if derr := r.Client.Delete(ctx, obj); derr != nil && !apierrors.IsNotFound(derr) {
			return fmt.Errorf("delete RoleBinding %s/%s: %w", obj.Namespace, obj.Name, derr)
		}
	}
	rqList := &corev1.ResourceQuotaList{}
	if err := r.Client.List(ctx, rqList, selector); err != nil {
		return fmt.Errorf("list tenant ResourceQuotas: %w", err)
	}
	for i := range rqList.Items {
		obj := &rqList.Items[i]
		if derr := r.Client.Delete(ctx, obj); derr != nil && !apierrors.IsNotFound(derr) {
			return fmt.Errorf("delete ResourceQuota %s/%s: %w", obj.Namespace, obj.Name, derr)
		}
	}
	lrList := &corev1.LimitRangeList{}
	if err := r.Client.List(ctx, lrList, selector); err != nil {
		return fmt.Errorf("list tenant LimitRanges: %w", err)
	}
	for i := range lrList.Items {
		obj := &lrList.Items[i]
		if derr := r.Client.Delete(ctx, obj); derr != nil && !apierrors.IsNotFound(derr) {
			return fmt.Errorf("delete LimitRange %s/%s: %w", obj.Namespace, obj.Name, derr)
		}
	}
	mappingList := &v1alpha1.NamespaceMappingList{}
	if err := r.Client.List(ctx, mappingList, selector); err != nil {
		return fmt.Errorf("list tenant NamespaceMappings: %w", err)
	}
	for i := range mappingList.Items {
		obj := &mappingList.Items[i]
		if derr := r.Client.Delete(ctx, obj); derr != nil && !apierrors.IsNotFound(derr) {
			return fmt.Errorf("delete NamespaceMapping %s: %w", obj.Name, derr)
		}
		if r.Index != nil {
			r.Index.RemoveMappingName(obj.Name)
		}
	}
	r.refreshMappingGauge(ctx)
	return nil
}

func (r *TenantReconciler) reconcileDeleting(ctx context.Context, tenant *v1alpha1.Tenant, now time.Time) (ctrl.Result, error) {
	if !hasString(tenant.Finalizers, Finalizer) {
		return ctrl.Result{}, nil
	}
	if tenant.Spec.DeletionRequested {
		completed, _, derr := r.performExplicitDeletion(ctx, tenant, now)
		if derr != nil {
			if isAuthorizationError(derr) {
				r.handleAuthzError(ctx, tenant, derr, now)
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, derr
		}
		if !completed {
			// Rejected or failed: keep finalizer and data intact.
			return ctrl.Result{}, nil
		}
	} else {
		if cerr := r.cleanupOwnedObjects(ctx, tenant.Name); cerr != nil {
			if isAuthorizationError(cerr) {
				r.handleAuthzError(ctx, tenant, cerr, now)
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, fmt.Errorf("cleanup U2-owned objects for Tenant %s: %w", tenant.Name, cerr)
		}
	}
	tenant.Finalizers = removeString(tenant.Finalizers, Finalizer)
	if uerr := r.Client.Update(ctx, tenant); uerr != nil {
		if isAuthorizationError(uerr) {
			r.handleAuthzError(ctx, tenant, uerr, now)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("remove finalizer from Tenant %s: %w", tenant.Name, uerr)
	}
	if r.Enforcer != nil {
		r.Enforcer.RemoveTenant(tenant.Name)
	}
	if r.Index != nil {
		r.Index.RemoveTenant(tenant.Name)
		r.Metrics.setIndexSize(r.Index.Len())
	}
	r.emit(tenant, corev1.EventTypeNormal, EventTenantDeleted, "Tenant "+tenant.Name+" deleted; namespaces, workloads and telemetry retained by default; explicit deletion requires spec.deletionRequested with an immutable AuditDecisionRecord")
	r.refreshTenantGauge(ctx)
	return ctrl.Result{}, nil
}

func (r *TenantReconciler) refreshTenantGauge(ctx context.Context) {
	if r.Metrics == nil || r.Metrics.TenantTotal == nil {
		return
	}
	list := &v1alpha1.TenantList{}
	if err := r.Client.List(ctx, list); err != nil {
		return
	}
	counts := map[string]int{}
	for i := range list.Items {
		phase := list.Items[i].Status.Phase
		if phase == "" {
			phase = "Pending"
		}
		counts[phase]++
	}
	for _, phase := range []string{v1alpha1.TenantPhaseActive, v1alpha1.TenantPhaseSuspended, v1alpha1.TenantPhaseDeleting, v1alpha1.TenantPhaseFailed, "Pending"} {
		r.Metrics.TenantTotal.WithLabelValues(phase).Set(float64(counts[phase]))
	}
}

func (r *TenantReconciler) refreshMappingGauge(ctx context.Context) {
	if r.Metrics == nil || r.Metrics.NamespaceMappingsTotal == nil {
		return
	}
	list := &v1alpha1.NamespaceMappingList{}
	if err := r.Client.List(ctx, list); err != nil {
		return
	}
	counts := map[[2]string]int{}
	for i := range list.Items {
		mtype := string(list.Items[i].Spec.MappingType)
		if mtype == "" {
			mtype = "unknown"
		}
		status := list.Items[i].Status.Status
		if status == "" {
			status = "Pending"
		}
		counts[[2]string{mtype, status}]++
	}
	for _, mtype := range []string{string(v1alpha1.NamespaceMappingTypeOwned), string(v1alpha1.NamespaceMappingTypeMapped), "unknown"} {
		for _, status := range []string{string(v1alpha1.NamespaceMappingStatusPending), string(v1alpha1.NamespaceMappingStatusActive), string(v1alpha1.NamespaceMappingStatusConflict)} {
			r.Metrics.NamespaceMappingsTotal.WithLabelValues(mtype, status).Set(float64(counts[[2]string{mtype, status}]))
		}
	}
}

// SetupWithManager registers the Tenant controller.
func (r *TenantReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("tenancy-tenant")
	}
	if r.Clock == nil {
		r.Clock = ports.RealClock{}
	}
	if r.Metrics == nil {
		r.Metrics = DefaultMetrics()
	}
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("tenancy-tenant")
	}
	return ctrl.NewControllerManagedBy(mgr).Named("tenancy-tenant").For(&v1alpha1.Tenant{}).Complete(r)
}

// NamespaceMappingReconciler reconciles NamespaceMapping objects: it validates
// tenant/namespace references, applies owned > mapped precedence and first
// mapping wins, reports conflicts via condition/Event and never mutates
// workloads (BR2.1-BR2.3).
type NamespaceMappingReconciler struct {
	client.Client
	Recorder record.EventRecorder
	Clock    ports.Clock
	Metrics  *Metrics
	Log      logr.Logger
	Index    *Index
}

func (r *NamespaceMappingReconciler) clock() ports.Clock {
	if r.Clock == nil {
		return ports.RealClock{}
	}
	return r.Clock
}

func (r *NamespaceMappingReconciler) emit(obj runtime.Object, eventType, reason, message string) {
	if r.Recorder == nil {
		return
	}
	r.Recorder.Event(obj, eventType, reason, observability.Redact(message))
}

func (r *NamespaceMappingReconciler) handleAuthz(ctx context.Context, mapping *v1alpha1.NamespaceMapping, err error, now time.Time) {
	msg := "Kubernetes RBAC denied NamespaceMapping reconcile: " + observability.Redact(err.Error()) + "; no indefinite retry until permissions change"
	conds, _ := v1alpha1.SetCondition(mapping.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonAuthorizationFailed, msg, now))
	mapping.Status.Conditions = conds
	mapping.Status.ObservedGeneration = mapping.Generation
	r.emit(mapping, corev1.EventTypeWarning, v1alpha1.ReasonAuthorizationFailed, "NamespaceMapping "+mapping.Name+": "+msg)
	_ = r.Client.Status().Update(ctx, mapping)
	if r.Log.GetSink() != nil {
		r.Log.Error(err, "NamespaceMapping action forbidden by Kubernetes RBAC; terminal", "mapping", mapping.Name)
	}
}

// Reconcile reconciles one NamespaceMapping.
func (r *NamespaceMappingReconciler) Reconcile(ctx context.Context, req ctrl.Request) (res ctrl.Result, err error) {
	start := time.Now()
	clock := r.clock()
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic recovered in NamespaceMapping reconcile: %v", observability.Redact(fmt.Sprint(rec)))
		}
		r.Metrics.recordReconcile("tenancy-namespacemapping", err, time.Since(start).Seconds())
	}()
	mapping := &v1alpha1.NamespaceMapping{}
	if getErr := r.Client.Get(ctx, req.NamespacedName, mapping); getErr != nil {
		if apierrors.IsNotFound(getErr) {
			if r.Index != nil {
				r.Index.RemoveMappingName(req.Name)
				r.Metrics.setIndexSize(r.Index.Len())
			}
			return ctrl.Result{}, nil
		}
		if isAuthorizationError(getErr) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get NamespaceMapping %s: %w", req.Name, getErr)
	}
	if !mapping.DeletionTimestamp.IsZero() {
		if r.Index != nil {
			r.Index.RemoveMappingName(mapping.Name)
			r.Metrics.setIndexSize(r.Index.Len())
		}
		return ctrl.Result{}, nil
	}
	now := clock.Now().UTC()
	oldStatus := mapping.Status.Status

	setStatus := func(status v1alpha1.NamespaceMappingStatusType, condStatus metav1.ConditionStatus, reason, message string) error {
		mapping.Status.Status = string(status)
		mapping.Status.Message = observability.Redact(message)
		mapping.Status.ObservedGeneration = mapping.Generation
		conds, _ := v1alpha1.SetCondition(mapping.Status.Conditions, v1alpha1.NewCondition(ConditionReady, condStatus, reason, observability.Redact(message), now))
		mapping.Status.Conditions = conds
		if serr := r.Client.Status().Update(ctx, mapping); serr != nil {
			if isAuthorizationError(serr) {
				r.handleAuthz(ctx, mapping, serr, now)
				return nil
			}
			return fmt.Errorf("update NamespaceMapping %s status: %w", mapping.Name, serr)
		}
		return nil
	}

	if verr := ValidateNamespaceMappingSpec(mapping.Spec); verr != nil {
		msg := "validation failed: " + verr.Error()
		r.emit(mapping, corev1.EventTypeWarning, v1alpha1.ReasonValidationFailed, "NamespaceMapping "+mapping.Name+": "+msg)
		if serr := setStatus(v1alpha1.NamespaceMappingStatusPending, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed, msg); serr != nil {
			return ctrl.Result{}, serr
		}
		r.refreshMappingGauge(ctx)
		return ctrl.Result{}, nil
	}

	tenant := &v1alpha1.Tenant{}
	if terr := r.Client.Get(ctx, types.NamespacedName{Name: mapping.Spec.TenantId}, tenant); terr != nil {
		if apierrors.IsNotFound(terr) {
			msg := fmt.Sprintf("tenant %q does not exist; mapping rejected", mapping.Spec.TenantId)
			r.emit(mapping, corev1.EventTypeWarning, v1alpha1.ReasonValidationFailed, "NamespaceMapping "+mapping.Name+": "+msg)
			if serr := setStatus(v1alpha1.NamespaceMappingStatusPending, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed, msg); serr != nil {
				return ctrl.Result{}, serr
			}
			r.refreshMappingGauge(ctx)
			return ctrl.Result{}, nil
		}
		if isAuthorizationError(terr) {
			r.handleAuthz(ctx, mapping, terr, now)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get tenant %q for NamespaceMapping %s: %w", mapping.Spec.TenantId, mapping.Name, terr)
	}
	ns := &corev1.Namespace{}
	if nerr := r.Client.Get(ctx, types.NamespacedName{Name: mapping.Spec.Namespace}, ns); nerr != nil {
		if apierrors.IsNotFound(nerr) {
			msg := fmt.Sprintf("namespace %q does not exist; mapping left Pending", mapping.Spec.Namespace)
			r.emit(mapping, corev1.EventTypeWarning, v1alpha1.ReasonValidationFailed, "NamespaceMapping "+mapping.Name+": "+msg)
			if serr := setStatus(v1alpha1.NamespaceMappingStatusPending, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed, msg); serr != nil {
				return ctrl.Result{}, serr
			}
			r.refreshMappingGauge(ctx)
			return ctrl.Result{}, nil
		}
		if isAuthorizationError(nerr) {
			r.handleAuthz(ctx, mapping, nerr, now)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get namespace %q for NamespaceMapping %s: %w", mapping.Spec.Namespace, mapping.Name, nerr)
	}

	existingTenant, existingOwned, existingFound, rerr := r.resolveExisting(ctx, mapping)
	if rerr != nil {
		if isAuthorizationError(rerr) {
			r.handleAuthz(ctx, mapping, rerr, now)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("resolve namespace %q ownership: %w", mapping.Spec.Namespace, rerr)
	}

	conflict := func(msg string) (ctrl.Result, error) {
		r.Metrics.incConflict("namespacemapping")
		r.emit(mapping, corev1.EventTypeWarning, EventNamespaceMappingConflict, "NamespaceMapping "+mapping.Name+": "+msg)
		if serr := setStatus(v1alpha1.NamespaceMappingStatusConflict, metav1.ConditionFalse, ReasonConflict, msg); serr != nil {
			return ctrl.Result{}, serr
		}
		r.refreshMappingGauge(ctx)
		return ctrl.Result{}, nil
	}
	activate := func(status v1alpha1.NamespaceMappingStatusType, reason, msg string) (ctrl.Result, error) {
		if serr := setStatus(status, metav1.ConditionTrue, reason, msg); serr != nil {
			return ctrl.Result{}, serr
		}
		if oldStatus != string(status) {
			r.emit(mapping, corev1.EventTypeNormal, reason, "NamespaceMapping "+mapping.Name+": "+msg)
		}
		r.refreshMappingGauge(ctx)
		return ctrl.Result{}, nil
	}

	switch mapping.Spec.MappingType {
	case v1alpha1.NamespaceMappingTypeOwned:
		if existingFound && existingOwned && existingTenant != "" && existingTenant != mapping.Spec.TenantId {
			return conflict(fmt.Sprintf("namespace %q is already owned by tenant %q; ownership unchanged", mapping.Spec.Namespace, existingTenant))
		}
		if r.Index != nil {
			if ierr := r.Index.RegisterOwned(mapping.Spec.TenantId, mapping.Spec.Namespace); ierr != nil {
				return conflict(fmt.Sprintf("namespace %q ownership conflict: %v", mapping.Spec.Namespace, ierr))
			}
			r.Index.RegisterMappingName(mapping.Name, mapping.Spec.Namespace)
			r.Metrics.setIndexSize(r.Index.Len())
		}
		return activate(v1alpha1.NamespaceMappingStatusActive, ReasonActive,
			fmt.Sprintf("namespace %q owned by tenant %q", mapping.Spec.Namespace, mapping.Spec.TenantId))
	default:
		if existingFound && existingTenant != mapping.Spec.TenantId {
			if existingOwned {
				return conflict(fmt.Sprintf("namespace %q is owned by tenant %q; owned membership takes precedence over mapped claim by tenant %q", mapping.Spec.Namespace, existingTenant, mapping.Spec.TenantId))
			}
			return conflict(fmt.Sprintf("namespace %q is already mapped to tenant %q; first mapping wins", mapping.Spec.Namespace, existingTenant))
		}
		if existingFound && existingOwned && existingTenant == mapping.Spec.TenantId {
			if r.Index != nil {
				_ = r.Index.RegisterOwned(mapping.Spec.TenantId, mapping.Spec.Namespace)
				r.Index.RegisterMappingName(mapping.Name, mapping.Spec.Namespace)
				r.Metrics.setIndexSize(r.Index.Len())
			}
			return activate(v1alpha1.NamespaceMappingStatusActive, ReasonOwnedPrecedence,
				fmt.Sprintf("namespace %q is owned by tenant %q; owned membership takes precedence over mapping", mapping.Spec.Namespace, mapping.Spec.TenantId))
		}
		if r.Index != nil {
			if ierr := r.Index.RegisterMapped(mapping.Spec.TenantId, mapping.Spec.Namespace); ierr != nil {
				return conflict(fmt.Sprintf("namespace %q mapping conflict: %v", mapping.Spec.Namespace, ierr))
			}
			r.Index.RegisterMappingName(mapping.Name, mapping.Spec.Namespace)
			r.Metrics.setIndexSize(r.Index.Len())
		}
		return activate(v1alpha1.NamespaceMappingStatusActive, ReasonMapped,
			fmt.Sprintf("namespace %q mapped to tenant %q; existing workloads are not recreated", mapping.Spec.Namespace, mapping.Spec.TenantId))
	}
}

func (r *NamespaceMappingReconciler) resolveExisting(ctx context.Context, mapping *v1alpha1.NamespaceMapping) (string, bool, bool, error) {
	if r.Index != nil {
		if tenant, owned, ok := r.Index.Resolve(mapping.Spec.Namespace); ok {
			return tenant, owned, true, nil
		}
	}
	tenants := &v1alpha1.TenantList{}
	if err := r.Client.List(ctx, tenants); err != nil {
		return "", false, false, err
	}
	sort.Slice(tenants.Items, func(i, j int) bool { return tenants.Items[i].Name < tenants.Items[j].Name })
	for i := range tenants.Items {
		t := &tenants.Items[i]
		for _, ns := range t.Spec.Namespaces {
			if ns == mapping.Spec.Namespace {
				return t.Name, true, true, nil
			}
		}
	}
	mappings := &v1alpha1.NamespaceMappingList{}
	if err := r.Client.List(ctx, mappings); err != nil {
		return "", false, false, err
	}
	sort.Slice(mappings.Items, func(i, j int) bool {
		if !mappings.Items[i].CreationTimestamp.Equal(&mappings.Items[j].CreationTimestamp) {
			return mappings.Items[i].CreationTimestamp.Before(&mappings.Items[j].CreationTimestamp)
		}
		return mappings.Items[i].Name < mappings.Items[j].Name
	})
	for i := range mappings.Items {
		m := &mappings.Items[i]
		if m.Name == mapping.Name || m.Spec.Namespace != mapping.Spec.Namespace {
			continue
		}
		if m.Status.Status == string(v1alpha1.NamespaceMappingStatusConflict) {
			continue
		}
		return m.Spec.TenantId, m.Spec.MappingType == v1alpha1.NamespaceMappingTypeOwned || m.Spec.OwnedByTenant, true, nil
	}
	return "", false, false, nil
}

func (r *NamespaceMappingReconciler) refreshMappingGauge(ctx context.Context) {
	if r.Metrics == nil || r.Metrics.NamespaceMappingsTotal == nil {
		return
	}
	list := &v1alpha1.NamespaceMappingList{}
	if err := r.Client.List(ctx, list); err != nil {
		return
	}
	counts := map[[2]string]int{}
	for i := range list.Items {
		mtype := string(list.Items[i].Spec.MappingType)
		if mtype == "" {
			mtype = "unknown"
		}
		status := list.Items[i].Status.Status
		if status == "" {
			status = "Pending"
		}
		counts[[2]string{mtype, status}]++
	}
	for _, mtype := range []string{string(v1alpha1.NamespaceMappingTypeOwned), string(v1alpha1.NamespaceMappingTypeMapped), "unknown"} {
		for _, status := range []string{string(v1alpha1.NamespaceMappingStatusPending), string(v1alpha1.NamespaceMappingStatusActive), string(v1alpha1.NamespaceMappingStatusConflict)} {
			r.Metrics.NamespaceMappingsTotal.WithLabelValues(mtype, status).Set(float64(counts[[2]string{mtype, status}]))
		}
	}
}

// SetupWithManager registers the NamespaceMapping controller.
func (r *NamespaceMappingReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("tenancy-namespacemapping")
	}
	if r.Clock == nil {
		r.Clock = ports.RealClock{}
	}
	if r.Metrics == nil {
		r.Metrics = DefaultMetrics()
	}
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("tenancy-namespacemapping")
	}
	return ctrl.NewControllerManagedBy(mgr).Named("tenancy-namespacemapping").For(&v1alpha1.NamespaceMapping{}).Complete(r)
}

// EbpfAgentPolicyReconciler validates EbpfAgentPolicy objects (US5.5 policy
// portion). Disabled policies validate as inactive; enabled policies require
// dedicated ServiceAccount, minimal privileges, isolation from operator RBAC
// and hardening evidence. U11 owns DaemonSet deployment.
type EbpfAgentPolicyReconciler struct {
	client.Client
	Recorder record.EventRecorder
	Clock    ports.Clock
	Metrics  *Metrics
	Log      logr.Logger
}

func (r *EbpfAgentPolicyReconciler) clock() ports.Clock {
	if r.Clock == nil {
		return ports.RealClock{}
	}
	return r.Clock
}

func (r *EbpfAgentPolicyReconciler) emit(obj runtime.Object, eventType, reason, message string) {
	if r.Recorder == nil {
		return
	}
	r.Recorder.Event(obj, eventType, reason, observability.Redact(message))
}

// Reconcile reconciles one EbpfAgentPolicy.
func (r *EbpfAgentPolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (res ctrl.Result, err error) {
	start := time.Now()
	clock := r.clock()
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic recovered in EbpfAgentPolicy reconcile: %v", observability.Redact(fmt.Sprint(rec)))
		}
		r.Metrics.recordReconcile("tenancy-ebpfagentpolicy", err, time.Since(start).Seconds())
	}()
	policy := &v1alpha1.EbpfAgentPolicy{}
	if getErr := r.Client.Get(ctx, req.NamespacedName, policy); getErr != nil {
		if apierrors.IsNotFound(getErr) {
			return ctrl.Result{}, nil
		}
		if isAuthorizationError(getErr) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get EbpfAgentPolicy %s: %w", req.Name, getErr)
	}
	if !policy.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	now := clock.Now().UTC()
	updateErr := func(uerr error, action string) (ctrl.Result, error) {
		if isAuthorizationError(uerr) {
			r.emit(policy, corev1.EventTypeWarning, v1alpha1.ReasonAuthorizationFailed, "EbpfAgentPolicy "+policy.Name+" status update denied by Kubernetes RBAC; no indefinite retry")
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("%s EbpfAgentPolicy %s status: %w", action, policy.Name, uerr)
	}
	if verr := ValidateEbpfAgentPolicySpec(policy.Spec); verr != nil {
		msg := "eBPF agent policy validation failed: " + verr.Error() + "; correct the policy and retry; disabled/default policies are unaffected"
		policy.Status.Validated = false
		policy.Status.ObservedGeneration = policy.Generation
		conds, _ := v1alpha1.SetCondition(policy.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed, observability.Redact(msg), now))
		policy.Status.Conditions = conds
		r.Metrics.incEbpfValidationFailure()
		r.emit(policy, corev1.EventTypeWarning, v1alpha1.ReasonValidationFailed, "EbpfAgentPolicy "+policy.Name+": "+msg)
		if uerr := r.Client.Status().Update(ctx, policy); uerr != nil {
			return updateErr(uerr, "update")
		}
		return ctrl.Result{}, nil
	}
	policy.Status.Validated = true
	policy.Status.ObservedGeneration = policy.Generation
	reason := ReasonDisabled
	msg := "eBPF agent policy valid: agent disabled (default); no agent is deployed and operator/monitoring/admission are unaffected"
	if policy.Spec.Enabled {
		reason = ReasonValidated
		msg = "eBPF agent policy validated: dedicated ServiceAccount, minimal privileges, isolated from operator RBAC and image hardening evidence recorded; U11 owns the DaemonSet"
	}
	conds, _ := v1alpha1.SetCondition(policy.Status.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionTrue, reason, msg, now))
	policy.Status.Conditions = conds
	if uerr := r.Client.Status().Update(ctx, policy); uerr != nil {
		return updateErr(uerr, "update")
	}
	return ctrl.Result{}, nil
}

// SetupWithManager registers the EbpfAgentPolicy controller.
func (r *EbpfAgentPolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("tenancy-ebpfagentpolicy")
	}
	if r.Clock == nil {
		r.Clock = ports.RealClock{}
	}
	if r.Metrics == nil {
		r.Metrics = DefaultMetrics()
	}
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("tenancy-ebpfagentpolicy")
	}
	return ctrl.NewControllerManagedBy(mgr).Named("tenancy-ebpfagentpolicy").For(&v1alpha1.EbpfAgentPolicy{}).Complete(r)
}

func hasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func removeString(list []string, want string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		if s != want {
			out = append(out, s)
		}
	}
	return out
}
