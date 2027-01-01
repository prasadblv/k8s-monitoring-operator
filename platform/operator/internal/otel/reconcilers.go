package otel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	corecontroller "monitoring.platform.io/operator-core/internal/controller"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Controller constants.
const (
	CollectorFinalizer = "monitoring.platform.io/otelcollector-finalizer"
	BatchJobFinalizer  = "monitoring.platform.io/batchjob-finalizer"
	OtelResyncInterval = 5 * time.Minute

	EventCollectorReady             = "CollectorReady"
	EventCollectorDegraded          = "CollectorDegraded"
	EventCollectorInvalid           = "CollectorInvalid"
	EventInstrumentationApplied     = "InstrumentationApplied"
	EventInstrumentationUnsupported = "InstrumentationUnsupported"
	EventAdapterFailed              = "AdapterFailed"
	EventAdapterUnsupported         = "AdapterUnsupported"
	EventStreamBufferDegraded       = "StreamBufferDegraded"
	EventBatchJobSucceeded          = "BatchJobSucceeded"
	EventBatchJobFailed             = "BatchJobFailed"
	EventStatusAPITooManyPipelines  = "StatusAPITooManyPipelines"
	EventCertUnavailable            = "CertUnavailable"
	EventBufferSaturated            = "BufferSaturated"
)

// ErrUnownedObject is returned when an existing object lacks both U4
// ownership markers; the controller refuses to mutate it.
var ErrUnownedObject = errors.New("object missing U4 ownership markers")

func clockOf(c ports.Clock) ports.Clock {
	if c == nil {
		return ports.RealClock{}
	}
	return c
}

func emitEvent(rec record.EventRecorder, obj runtime.Object, eventType, reason, message string) {
	if rec == nil || obj == nil {
		return
	}
	rec.Event(obj, eventType, reason, observability.Redact(message))
}

// isTerminalAuthError reports Forbidden/Unauthorized API errors which are
// terminal authorization failures: they must set a Failed condition and stop
// retrying instead of being returned to controller-runtime for endless retry.
func isTerminalAuthError(err error) bool {
	if err == nil {
		return false
	}
	return apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) ||
		corecontroller.ClassifyError(err) == corecontroller.ClassAuthorization
}

func authErrorMessage(err error) string {
	msg := observability.Redact(err.Error())
	if len(msg) > MaxConditionMessage {
		msg = msg[:MaxConditionMessage]
	}
	return msg
}

func logAuthTerminal(log logr.Logger, kind, name string, err error) {
	if log.GetSink() != nil {
		log.Error(err, "reconciliation forbidden by Kubernetes RBAC; terminal until permissions change", "kind", kind, "name", name)
	}
}

// getExisting returns an empty object of the same concrete type as desired.
func getExisting(desired client.Object) client.Object {
	switch desired.(type) {
	case *corev1.ConfigMap:
		return &corev1.ConfigMap{}
	case *corev1.ServiceAccount:
		return &corev1.ServiceAccount{}
	case *corev1.Service:
		return &corev1.Service{}
	case *appsv1.DaemonSet:
		return &appsv1.DaemonSet{}
	case *appsv1.StatefulSet:
		return &appsv1.StatefulSet{}
	case *policyv1.PodDisruptionBudget:
		return &policyv1.PodDisruptionBudget{}
	case *networkingv1.NetworkPolicy:
		return &networkingv1.NetworkPolicy{}
	default:
		return nil
	}
}

// applyOwned creates or updates a desired owned object after checking the
// owner/label guard. Unmarked existing objects are refused.
func applyOwned(ctx context.Context, c client.Client, desired client.Object, collector string) (string, error) {
	existing := getExisting(desired)
	if existing == nil {
		return "", fmt.Errorf("unsupported object type %T", desired)
	}
	err := c.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	switch {
	case apierrors.IsNotFound(err):
		if err := c.Create(ctx, desired); err != nil {
			return "", err
		}
		return "created", nil
	case err != nil:
		return "", err
	}
	// Ownership guard: existing object must carry U4 managed-by and collector
	// label before the controller mutates it.
	if collector != "" {
		if !HasOwnershipMarkers(existing.GetLabels(), collector) {
			return "", fmt.Errorf("%w: %s/%s", ErrUnownedObject, desired.GetNamespace(), desired.GetName())
		}
	}
	desired.SetResourceVersion(existing.GetResourceVersion())
	if svc, ok := desired.(*corev1.Service); ok {
		if old, ok := existing.(*corev1.Service); ok {
			svc.Spec.ClusterIP = old.Spec.ClusterIP
			svc.Spec.ClusterIPs = old.Spec.ClusterIPs
		}
	}
	// Preserve existing annotations that other actors may own.
	if existing.GetAnnotations() != nil {
		ann := desired.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		for k, v := range existing.GetAnnotations() {
			if _, ok := ann[k]; !ok {
				ann[k] = v
			}
		}
		desired.SetAnnotations(ann)
	}
	if err := c.Update(ctx, desired); err != nil {
		return "", err
	}
	return "updated", nil
}

// deleteOwned deletes an owned child if present; refuses unowned objects.
func deleteOwned(ctx context.Context, c client.Client, obj client.Object, collector string) error {
	existing := getExisting(obj)
	if existing == nil {
		return nil
	}
	err := c.Get(ctx, client.ObjectKeyFromObject(obj), existing)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if collector != "" && !HasOwnershipMarkers(existing.GetLabels(), collector) {
		return fmt.Errorf("%w: %s/%s", ErrUnownedObject, obj.GetNamespace(), obj.GetName())
	}
	if err := c.Delete(ctx, existing); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// CollectorOptionsProvider supplies render options from operator settings.
type CollectorOptionsProvider func(ctx context.Context, c *v1alpha1.OTelCollector) RenderOptions

// OTelCollectorReconciler reconciles OTelCollector CRs into owned collector
// workloads, ConfigMaps, Services and NetworkPolicies.
type OTelCollectorReconciler struct {
	client.Client
	DirectClient client.Client
	Recorder     record.EventRecorder
	Clock        ports.Clock
	Metrics      *Metrics
	Log          logr.Logger
	Options      CollectorOptionsProvider
}

// SetupWithManager registers the controller and child watches. Secrets are
// deliberately not watched (no list/watch RBAC).
func (r *OTelCollectorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.OTelCollector{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&appsv1.DaemonSet{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Owns(&policyv1.PodDisruptionBudget{}).
		Complete(r)
}

func (r *OTelCollectorReconciler) clock() ports.Clock { return clockOf(r.Clock) }

// Reconcile implements the collector lifecycle (SM-1).
func (r *OTelCollectorReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	start := time.Now()
	resultLabel := "success"
	defer func() {
		r.Metrics.ObserveReconcile("collector", resultLabel, time.Since(start).Seconds())
	}()
	collector := &v1alpha1.OTelCollector{}
	if err := r.Get(ctx, req.NamespacedName, collector); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		if isTerminalAuthError(err) {
			logAuthTerminal(r.Log, "OTelCollector", req.Name, err)
			emitEvent(r.Recorder, &v1alpha1.OTelCollector{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: req.Namespace}},
				corev1.EventTypeWarning, EventCollectorInvalid, "authorization failed: "+authErrorMessage(err))
			resultLabel = "error"
			return ctrl.Result{}, nil
		}
		resultLabel = "error"
		return ctrl.Result{}, err
	}
	// Deletion handling: clean owned children then remove the finalizer.
	if !collector.DeletionTimestamp.IsZero() {
		if containsFinalizer(collector.Finalizers, CollectorFinalizer) {
			if err := r.cleanupOwned(ctx, collector); err != nil {
				resultLabel = "error"
				if isTerminalAuthError(err) {
					logAuthTerminal(r.Log, "OTelCollector", collector.Name, err)
					emitEvent(r.Recorder, collector, corev1.EventTypeWarning, EventCollectorInvalid, "authorization failed: "+authErrorMessage(err))
					return ctrl.Result{}, nil
				}
				emitEvent(r.Recorder, collector, corev1.EventTypeWarning, EventCollectorDegraded, "cleanup refused: "+err.Error())
				return ctrl.Result{}, err
			}
			collector.Finalizers = removeFinalizer(collector.Finalizers, CollectorFinalizer)
			if err := r.Update(ctx, collector); err != nil {
				resultLabel = "error"
				if isTerminalAuthError(err) {
					logAuthTerminal(r.Log, "OTelCollector", collector.Name, err)
					emitEvent(r.Recorder, collector, corev1.EventTypeWarning, EventCollectorInvalid, "authorization failed: "+authErrorMessage(err))
					return ctrl.Result{}, nil
				}
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}
	if !containsFinalizer(collector.Finalizers, CollectorFinalizer) {
		collector.Finalizers = append(collector.Finalizers, CollectorFinalizer)
		if err := r.Update(ctx, collector); err != nil {
			resultLabel = "error"
			if isTerminalAuthError(err) {
				r.markCollectorAuthFailed(ctx, collector, err)
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, err
		}
	}
	// Terminal invalid status for the current generation: keep previous
	// healthy config untouched and stop retrying until spec changes.
	if collector.Status.Phase == "Failed" && collector.Status.ObservedGeneration == collector.Generation {
		return ctrl.Result{}, nil
	}
	if err := ValidateOTelCollectorSpec(&collector.Spec); err != nil {
		r.markCollectorInvalid(ctx, collector, err)
		return ctrl.Result{}, nil
	}
	opts := RenderOptions{}
	if r.Options != nil {
		opts = r.Options(ctx, collector)
	}
	if opts.Namespace == "" {
		opts.Namespace = collector.Namespace
	}
	rendered, err := RenderCollector(collector, opts)
	if err != nil {
		r.markCollectorInvalid(ctx, collector, err)
		return ctrl.Result{}, nil
	}
	// Preserve previous healthy config on ownership conflict.
	for _, obj := range rendered.OwnedObjects() {
		co, ok := obj.(client.Object)
		if !ok {
			continue
		}
		if _, err := applyOwned(ctx, r.Client, co, collector.Name); err != nil {
			if errors.Is(err, ErrUnownedObject) {
				r.markCollectorInvalid(ctx, collector, err)
				return ctrl.Result{}, nil
			}
			if isTerminalAuthError(err) {
				r.markCollectorAuthFailed(ctx, collector, err)
				return ctrl.Result{}, nil
			}
			resultLabel = "error"
			return ctrl.Result{}, err
		}
	}
	// Delete stale workloads from a previous mode if owned by this collector.
	if err := r.cleanupStaleMode(ctx, collector, rendered); err != nil {
		if errors.Is(err, ErrUnownedObject) {
			r.markCollectorInvalid(ctx, collector, err)
			return ctrl.Result{}, nil
		}
		if isTerminalAuthError(err) {
			r.markCollectorAuthFailed(ctx, collector, err)
			return ctrl.Result{}, nil
		}
		resultLabel = "error"
		return ctrl.Result{}, err
	}
	phase, ready, desired, endpoints, rerr := r.computeReadiness(ctx, collector, rendered)
	if rerr != nil && isTerminalAuthError(rerr) {
		r.markCollectorAuthFailed(ctx, collector, rerr)
		return ctrl.Result{}, nil
	}
	conds := []v1alpha1.OperatorCondition{
		v1alpha1.NewCondition("Validated", metav1.ConditionTrue, "Valid", "collector spec and rendered config are valid", r.clock().Now().UTC()),
	}
	condStatus := metav1.ConditionFalse
	reason := "Pending"
	if phase == "Ready" {
		condStatus = metav1.ConditionTrue
		reason = "Ready"
	} else if phase == "Degraded" {
		reason = "Degraded"
	}
	conds, _ = v1alpha1.SetCondition(conds, v1alpha1.NewCondition("Ready", condStatus, reason, fmt.Sprintf("%d/%d collectors ready", ready, desired), r.clock().Now().UTC()))
	collector.Status.Phase = phase
	collector.Status.ObservedGeneration = collector.Generation
	collector.Status.ReadyCollectors = ready
	collector.Status.CollectorEndpoints = endpoints
	collector.Status.Conditions = conds
	if err := r.Status().Update(ctx, collector); err != nil {
		resultLabel = "error"
		if isTerminalAuthError(err) {
			logAuthTerminal(r.Log, "OTelCollector", collector.Name, err)
			emitEvent(r.Recorder, collector, corev1.EventTypeWarning, EventCollectorInvalid, "authorization failed updating status: "+authErrorMessage(err))
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	component := "agent"
	switch collector.Spec.Mode {
	case v1alpha1.OTelCollectorModeDeployment:
		component = "gateway"
	case v1alpha1.OTelCollectorModeSidecar:
		component = "sidecar"
	}
	r.Metrics.SetCollectorReady(string(collector.Spec.Mode), component, phase == "Ready")
	switch phase {
	case "Ready":
		emitEvent(r.Recorder, collector, corev1.EventTypeNormal, EventCollectorReady, "collector pipeline ready")
	case "Degraded", "Pending":
		emitEvent(r.Recorder, collector, corev1.EventTypeWarning, EventCollectorDegraded, fmt.Sprintf("%d/%d collectors ready", ready, desired))
	}
	if phase == "Degraded" || phase == "Pending" {
		resultLabel = "requeue"
		return ctrl.Result{RequeueAfter: OtelResyncInterval}, nil
	}
	return ctrl.Result{RequeueAfter: OtelResyncInterval}, nil
}

func (r *OTelCollectorReconciler) markCollectorInvalid(ctx context.Context, collector *v1alpha1.OTelCollector, err error) {
	msg := observability.Redact(err.Error())
	if len(msg) > MaxConditionMessage {
		msg = msg[:MaxConditionMessage]
	}
	conds := []v1alpha1.OperatorCondition{
		v1alpha1.NewCondition("Validated", metav1.ConditionFalse, "InvalidConfig", msg, r.clock().Now().UTC()),
	}
	conds, _ = v1alpha1.SetCondition(conds, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "InvalidConfig", "previous healthy collector config preserved", r.clock().Now().UTC()))
	collector.Status.Phase = "Failed"
	collector.Status.ObservedGeneration = collector.Generation
	collector.Status.Conditions = conds
	_ = r.Status().Update(ctx, collector)
	emitEvent(r.Recorder, collector, corev1.EventTypeWarning, EventCollectorInvalid, msg)
	r.Metrics.ObserveReconcile("collector", "error", 0)
	r.Metrics.SetCollectorReady(string(collector.Spec.Mode), "agent", false)
}

// markCollectorAuthFailed records a terminal Failed condition and Event for a
// Forbidden/Unauthorized API error and prevents retry until generation changes.
func (r *OTelCollectorReconciler) markCollectorAuthFailed(ctx context.Context, collector *v1alpha1.OTelCollector, err error) {
	msg := authErrorMessage(err)
	conds := []v1alpha1.OperatorCondition{
		v1alpha1.NewCondition("Validated", metav1.ConditionFalse, "AuthorizationFailed", msg, r.clock().Now().UTC()),
	}
	conds, _ = v1alpha1.SetCondition(conds, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "AuthorizationFailed",
		"reconcile is forbidden by Kubernetes RBAC; terminal until permissions change", r.clock().Now().UTC()))
	collector.Status.Phase = "Failed"
	collector.Status.ObservedGeneration = collector.Generation
	collector.Status.Conditions = conds
	_ = r.Status().Update(ctx, collector)
	emitEvent(r.Recorder, collector, corev1.EventTypeWarning, EventCollectorInvalid, "authorization failed: "+msg)
	r.Metrics.SetCollectorReady(string(collector.Spec.Mode), "agent", false)
	logAuthTerminal(r.Log, "OTelCollector", collector.Name, err)
}

func (r *OTelCollectorReconciler) cleanupOwned(ctx context.Context, collector *v1alpha1.OTelCollector) error {
	for _, obj := range ownedCollectorObjectsForCleanup(collector) {
		if err := deleteOwned(ctx, r.Client, obj, collector.Name); err != nil {
			return err
		}
	}
	return nil
}

func ownedCollectorObjectsForCleanup(c *v1alpha1.OTelCollector) []client.Object {
	names := CollectorResourceNames(c.Name, c.Name)
	ns := c.Namespace
	return []client.Object{
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: names["daemonset"], Namespace: ns}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: names["statefulset"], Namespace: ns}},
		&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: names["pdb"], Namespace: ns}},
		&networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: names["networkpolicy"], Namespace: ns}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: names["service"], Namespace: ns}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: names["gatewayService"], Namespace: ns}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: names["configmap"], Namespace: ns}},
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: names["serviceaccount"], Namespace: ns}},
	}
}

func (r *OTelCollectorReconciler) cleanupStaleMode(ctx context.Context, c *v1alpha1.OTelCollector, rendered *RenderedCollector) error {
	names := CollectorResourceNames(c.Name, c.Name)
	var stale []client.Object
	if rendered.DaemonSet == nil {
		stale = append(stale, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: names["daemonset"], Namespace: c.Namespace}})
	}
	if rendered.StatefulSet == nil {
		stale = append(stale,
			&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: names["statefulset"], Namespace: c.Namespace}},
			&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: names["pdb"], Namespace: c.Namespace}},
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: names["gatewayService"], Namespace: c.Namespace}})
	}
	for _, obj := range stale {
		if err := deleteOwned(ctx, r.Client, obj, c.Name); err != nil {
			return err
		}
	}
	return nil
}

func (r *OTelCollectorReconciler) computeReadiness(ctx context.Context, c *v1alpha1.OTelCollector, rendered *RenderedCollector) (phase string, ready, desired int32, endpoints []string, rerr error) {
	ns := c.Namespace
	names := CollectorResourceNames(c.Name, c.Name)
	switch c.Spec.Mode {
	case v1alpha1.OTelCollectorModeDaemonSet:
		ds := &appsv1.DaemonSet{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: names["daemonset"]}, ds); err == nil {
			desired = ds.Status.DesiredNumberScheduled
			ready = ds.Status.NumberReady
		} else if isTerminalAuthError(err) {
			return "", 0, 0, nil, err
		}
		if desired == 0 {
			desired = 1
		}
		endpoints = []string{
			fmt.Sprintf("%s.%s.svc.cluster.local:4317", names["service"], ns),
			fmt.Sprintf("%s.%s.svc.cluster.local:4318", names["service"], ns),
		}
	case v1alpha1.OTelCollectorModeDeployment:
		sts := &appsv1.StatefulSet{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: names["statefulset"]}, sts); err == nil {
			if sts.Spec.Replicas != nil {
				desired = *sts.Spec.Replicas
			}
			ready = sts.Status.ReadyReplicas
		} else if isTerminalAuthError(err) {
			return "", 0, 0, nil, err
		}
		if desired == 0 {
			desired = 3
			if rendered.StatefulSet.Spec.Replicas != nil {
				desired = *rendered.StatefulSet.Spec.Replicas
			}
		}
		endpoints = []string{
			fmt.Sprintf("%s.%s.svc.cluster.local:4317", names["gatewayService"], ns),
			fmt.Sprintf("%s.%s.svc.cluster.local:4318", names["gatewayService"], ns),
		}
	case v1alpha1.OTelCollectorModeSidecar:
		desired, ready = 1, 1
		endpoints = []string{"127.0.0.1:4317", "127.0.0.1:4318"}
	}
	switch {
	case desired > 0 && ready >= desired:
		return "Ready", ready, desired, endpoints, nil
	case ready > 0:
		return "Degraded", ready, desired, endpoints, nil
	default:
		return "Pending", ready, desired, endpoints, nil
	}
}

// InstrumentationReconciler reconciles Instrumentation declarations (SM-2).
type InstrumentationReconciler struct {
	client.Client
	Recorder          record.EventRecorder
	Clock             ports.Clock
	Metrics           *Metrics
	Log               logr.Logger
	Workloads         WorkloadLister
	AllowlistProvider func(ctx context.Context) (*Allowlist, error)
}

// SetupWithManager registers the Instrumentation controller.
func (r *InstrumentationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.Instrumentation{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Complete(r)
}

// Reconcile implements SM-2.
func (r *InstrumentationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	start := time.Now()
	resultLabel := "success"
	defer func() { r.Metrics.ObserveReconcile("instrumentation", resultLabel, time.Since(start).Seconds()) }()
	ins := &v1alpha1.Instrumentation{}
	if err := r.Get(ctx, req.NamespacedName, ins); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		if isTerminalAuthError(err) {
			logAuthTerminal(r.Log, "Instrumentation", req.Name, err)
			emitEvent(r.Recorder, &v1alpha1.Instrumentation{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: req.Namespace}},
				corev1.EventTypeWarning, EventInstrumentationUnsupported, "authorization failed: "+authErrorMessage(err))
			resultLabel = "error"
			return ctrl.Result{}, nil
		}
		resultLabel = "error"
		return ctrl.Result{}, err
	}
	now := clockOf(r.Clock).Now().UTC()
	if err := ValidateInstrumentationSpec(&ins.Spec); err != nil {
		msg := observability.Redact(err.Error())
		ins.Status.Phase = "Failed"
		ins.Status.ObservedGeneration = ins.Generation
		ins.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Validated", metav1.ConditionFalse, "InvalidConfig", msg, now))
		_ = r.Status().Update(ctx, ins)
		emitEvent(r.Recorder, ins, corev1.EventTypeWarning, EventInstrumentationUnsupported, msg)
		r.Metrics.IncInstrumentation(string(ins.Spec.Language), false)
		return ctrl.Result{}, nil
	}
	if !ins.Spec.EffectiveEnabled() {
		ins.Status.Phase = "Unchanged"
		ins.Status.ObservedGeneration = ins.Generation
		ins.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "Disabled", "instrumentation declaration is disabled", now))
		_ = r.Status().Update(ctx, ins)
		return ctrl.Result{}, nil
	}
	var allow *Allowlist
	var aerr error
	if r.AllowlistProvider != nil {
		allow, aerr = r.AllowlistProvider(ctx)
	}
	if aerr != nil || allow == nil {
		ins.Status.Phase = "Pending"
		ins.Status.ObservedGeneration = ins.Generation
		ins.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Supported", metav1.ConditionUnknown, "AllowlistUnavailable", "instrumentation image allowlist is unavailable; no workload mutated", now))
		_ = r.Status().Update(ctx, ins)
		return ctrl.Result{RequeueAfter: OtelResyncInterval}, nil
	}
	if supported, reason := EvaluateInstrumentation(ins, allow); !supported {
		ins.Status.Phase = "Unsupported"
		ins.Status.ObservedGeneration = ins.Generation
		ins.Status.InstrumentedWorkloads = nil
		ins.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Supported", metav1.ConditionFalse, "Unsupported", observability.Redact(reason), now))
		_ = r.Status().Update(ctx, ins)
		emitEvent(r.Recorder, ins, corev1.EventTypeWarning, EventInstrumentationUnsupported, reason)
		r.Metrics.IncInstrumentation(string(ins.Spec.Language), false)
		return ctrl.Result{}, nil
	}
	// Conflict detection with other Instrumentations in the same namespace.
	all := &v1alpha1.InstrumentationList{}
	if err := r.List(ctx, all); err != nil {
		if isTerminalAuthError(err) {
			r.markInstrumentationAuthFailed(ctx, ins, err)
			return ctrl.Result{}, nil
		}
		resultLabel = "error"
		return ctrl.Result{}, err
	}
	var sameNS []v1alpha1.Instrumentation
	for _, other := range all.Items {
		if other.Namespace == ins.Namespace {
			sameNS = append(sameNS, other)
		}
	}
	var workloads []WorkloadRef
	if r.Workloads != nil {
		var err error
		workloads, err = r.Workloads.ListWorkloads(ctx, ins.Namespace)
		if err != nil {
			if isTerminalAuthError(err) {
				r.markInstrumentationAuthFailed(ctx, ins, err)
				return ctrl.Result{}, nil
			}
			resultLabel = "error"
			ins.Status.Phase = "Pending"
			ins.Status.ObservedGeneration = ins.Generation
			ins.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionUnknown, "DiscoveryUnavailable", "workload discovery unavailable", now))
			_ = r.Status().Update(ctx, ins)
			return ctrl.Result{RequeueAfter: OtelResyncInterval}, nil
		}
	}
	_, conflicts := ResolveConflicts(sameNS, workloads)
	if reason, conflicted := conflicts[ins.Namespace+"/"+ins.Name]; conflicted {
		ins.Status.Phase = "Failed"
		ins.Status.ObservedGeneration = ins.Generation
		ins.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "Conflict", observability.Redact(reason), now))
		_ = r.Status().Update(ctx, ins)
		emitEvent(r.Recorder, ins, corev1.EventTypeWarning, EventInstrumentationUnsupported, reason)
		r.Metrics.IncInstrumentation(string(ins.Spec.Language), false)
		return ctrl.Result{}, nil
	}
	matched, err := MatchWorkloads(ins, workloads)
	if err != nil {
		if isTerminalAuthError(err) {
			r.markInstrumentationAuthFailed(ctx, ins, err)
			return ctrl.Result{}, nil
		}
		resultLabel = "error"
		return ctrl.Result{}, err
	}
	ins.Status.ObservedGeneration = ins.Generation
	if len(matched) == 0 {
		ins.Status.Phase = "Pending"
		ins.Status.InstrumentedWorkloads = nil
		ins.Status.Conditions, _ = v1alpha1.SetCondition(nil,
			v1alpha1.NewCondition("Supported", metav1.ConditionTrue, "Supported", "language and image are supported", now))
		ins.Status.Conditions, _ = v1alpha1.SetCondition(ins.Status.Conditions,
			v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "NoMatchingWorkload", "no workload matches the selector; no injection applied", now))
		_ = r.Status().Update(ctx, ins)
		r.Metrics.IncInstrumentation(string(ins.Spec.Language), true)
		return ctrl.Result{RequeueAfter: OtelResyncInterval}, nil
	}
	entries := make([]v1alpha1.InstrumentedWorkload, 0, len(matched))
	for _, w := range matched {
		entries = append(entries, v1alpha1.InstrumentedWorkload{
			Namespace: w.Namespace, Kind: w.Kind, Name: w.Name, State: "Injected",
			Reason: "supported language and pinned allowlisted image; Pod CREATE mutation applies hook",
		})
	}
	ins.Status.Phase = "Applied"
	ins.Status.InstrumentedWorkloads = entries
	ins.Status.Conditions, _ = v1alpha1.SetCondition(nil,
		v1alpha1.NewCondition("Supported", metav1.ConditionTrue, "Supported", "language and image are supported", now))
	ins.Status.Conditions, _ = v1alpha1.SetCondition(ins.Status.Conditions,
		v1alpha1.NewCondition("Ready", metav1.ConditionTrue, "Applied", fmt.Sprintf("%d matching workloads instrumented", len(entries)), now))
	if err := r.Status().Update(ctx, ins); err != nil {
		resultLabel = "error"
		if isTerminalAuthError(err) {
			logAuthTerminal(r.Log, "Instrumentation", ins.Name, err)
			emitEvent(r.Recorder, ins, corev1.EventTypeWarning, EventInstrumentationUnsupported, "authorization failed updating status: "+authErrorMessage(err))
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	emitEvent(r.Recorder, ins, corev1.EventTypeNormal, EventInstrumentationApplied, fmt.Sprintf("%d matching workloads instrumented", len(entries)))
	r.Metrics.IncInstrumentation(string(ins.Spec.Language), true)
	return ctrl.Result{RequeueAfter: OtelResyncInterval}, nil
}

// markInstrumentationAuthFailed records a terminal Failed condition/Event for
// a Forbidden/Unauthorized API error.
func (r *InstrumentationReconciler) markInstrumentationAuthFailed(ctx context.Context, ins *v1alpha1.Instrumentation, err error) {
	now := clockOf(r.Clock).Now().UTC()
	msg := authErrorMessage(err)
	ins.Status.Phase = "Failed"
	ins.Status.ObservedGeneration = ins.Generation
	ins.Status.Conditions, _ = v1alpha1.SetCondition(nil,
		v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "AuthorizationFailed",
			"reconcile is forbidden by Kubernetes RBAC: "+msg, now))
	_ = r.Status().Update(ctx, ins)
	emitEvent(r.Recorder, ins, corev1.EventTypeWarning, EventInstrumentationUnsupported, "authorization failed: "+msg)
	r.Metrics.IncInstrumentation(string(ins.Spec.Language), false)
	logAuthTerminal(r.Log, "Instrumentation", ins.Name, err)
}

// BatchJobReconciler reconciles BatchJob CRs through SM-4.
type BatchJobReconciler struct {
	client.Client
	Recorder record.EventRecorder
	Clock    ports.Clock
	Metrics  *Metrics
	Log      logr.Logger
	Runner   *BatchJobRunner
}

// SetupWithManager registers the BatchJob controller.
func (r *BatchJobReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.BatchJob{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Complete(r)
}

func (r *BatchJobReconciler) clock() ports.Clock { return clockOf(r.Clock) }

// Reconcile implements SM-4.
func (r *BatchJobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	start := time.Now()
	resultLabel := "success"
	defer func() { r.Metrics.ObserveReconcile("batchjob", resultLabel, time.Since(start).Seconds()) }()
	job := &v1alpha1.BatchJob{}
	if err := r.Get(ctx, req.NamespacedName, job); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		if isTerminalAuthError(err) {
			logAuthTerminal(r.Log, "BatchJob", req.Name, err)
			emitEvent(r.Recorder, &v1alpha1.BatchJob{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: req.Namespace}},
				corev1.EventTypeWarning, EventBatchJobFailed, "authorization failed: "+authErrorMessage(err))
			resultLabel = "error"
			return ctrl.Result{}, nil
		}
		resultLabel = "error"
		return ctrl.Result{}, err
	}
	now := r.clock().Now().UTC()
	if !job.DeletionTimestamp.IsZero() {
		if containsFinalizer(job.Finalizers, BatchJobFinalizer) {
			job.Finalizers = removeFinalizer(job.Finalizers, BatchJobFinalizer)
			if err := r.Update(ctx, job); err != nil {
				resultLabel = "error"
				if isTerminalAuthError(err) {
					logAuthTerminal(r.Log, "BatchJob", job.Name, err)
					emitEvent(r.Recorder, job, corev1.EventTypeWarning, EventBatchJobFailed, "authorization failed: "+authErrorMessage(err))
					return ctrl.Result{}, nil
				}
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}
	if !containsFinalizer(job.Finalizers, BatchJobFinalizer) {
		job.Finalizers = append(job.Finalizers, BatchJobFinalizer)
		if err := r.Update(ctx, job); err != nil {
			resultLabel = "error"
			if isTerminalAuthError(err) {
				r.markBatchJobAuthFailed(ctx, job, err)
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, err
		}
	}
	if job.Status.State == BatchStateFailed && job.Status.ObservedGeneration == job.Generation {
		return ctrl.Result{}, nil
	}
	if err := ValidateBatchJobSpec(&job.Spec); err != nil {
		msg := observability.Redact(err.Error())
		job.Status.State = BatchStateFailed
		job.Status.ObservedGeneration = job.Generation
		job.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "InvalidSpec", msg, now))
		_ = r.Status().Update(ctx, job)
		emitEvent(r.Recorder, job, corev1.EventTypeWarning, EventBatchJobFailed, msg)
		r.Metrics.IncBatchJobState(BatchStateFailed)
		return ctrl.Result{}, nil
	}
	if job.Status.JobId == "" {
		job.Status.JobId = batchJobID(job)
	}
	// Scheduled next run after a completed run.
	if (job.Status.State == BatchStateSucceeded || job.Status.State == BatchStateFailed) && job.Spec.Schedule != "" {
		base := now
		if job.Status.CompletedAt != nil {
			base = job.Status.CompletedAt.Time
		}
		next, err := NextScheduledRun(job.Spec.Schedule, base)
		if err != nil {
			r.markBatchJobScheduleFailed(ctx, job, err, now)
			return ctrl.Result{}, nil
		}
		if !now.Before(next) {
			job.Status.State = BatchStatePending
			job.Status.RunId = fmt.Sprintf("run-%d-%d", job.Generation, next.Unix())
			job.Status.Attempts = 0
			// prior OutputRef is retained until the new run succeeds.
		} else {
			return ctrl.Result{RequeueAfter: positiveDelay(next.Sub(now))}, nil
		}
	}
	if job.Status.RunId == "" {
		job.Status.RunId = fmt.Sprintf("run-%d", job.Generation)
	}
	if job.Status.State == "" {
		job.Status.State = BatchStatePending
		r.Metrics.IncBatchJobState(BatchStatePending)
	}
	if r.Runner == nil {
		// No backend runner configured: surface an explicit failed state rather
		// than silently succeeding.
		job.Status.State = BatchStateFailed
		job.Status.ObservedGeneration = job.Generation
		job.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "BackendUnavailable", "no batch backend runner configured", now))
		_ = r.Status().Update(ctx, job)
		emitEvent(r.Recorder, job, corev1.EventTypeWarning, EventBatchJobFailed, "no batch backend runner configured")
		return ctrl.Result{}, nil
	}
	job.Status.State = BatchStateRunning
	started := metav1.NewTime(now)
	if job.Status.StartedAt == nil {
		job.Status.StartedAt = &started
	}
	maxConcurrent := int(job.Spec.BackpressurePolicy.EffectiveMaxConcurrent())
	rateLimit := 0
	if job.Spec.BackpressurePolicy != nil && job.Spec.BackpressurePolicy.RateLimitPerMinute != nil {
		rateLimit = int(*job.Spec.BackpressurePolicy.RateLimitPerMinute)
	}
	outputRef := fmt.Sprintf("s3://batch-output/%s/%s", job.Status.JobId, job.Status.RunId)
	backendRef := r.effectiveBackendRef(ctx, job)
	result, err := r.Runner.ExecuteJobWithRef(ctx, job.Status.JobId, job.Status.RunId, job.Namespace, &backendRef, job.Spec.Query, maxConcurrent, rateLimit, outputRef)
	if err != nil {
		if errors.Is(err, ErrBackendCapacity) {
			job.Status.State = BatchStateRetrying
			job.Status.ObservedGeneration = job.Generation
			job.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "Backpressure", observability.Redact(err.Error()), now))
			if uerr := r.Status().Update(ctx, job); uerr != nil {
				resultLabel = "error"
				if isTerminalAuthError(uerr) {
					logAuthTerminal(r.Log, "BatchJob", job.Name, uerr)
					emitEvent(r.Recorder, job, corev1.EventTypeWarning, EventBatchJobFailed, "authorization failed updating status: "+authErrorMessage(uerr))
					return ctrl.Result{}, nil
				}
				return ctrl.Result{}, uerr
			}
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		if isTerminalAuthError(err) {
			r.markBatchJobAuthFailed(ctx, job, err)
			return ctrl.Result{}, nil
		}
		resultLabel = "error"
		return ctrl.Result{}, err
	}
	job.Status.State = result.State
	job.Status.ObservedGeneration = job.Generation
	if int32(result.Attempts) > job.Status.Attempts {
		job.Status.Attempts = int32(result.Attempts)
	}
	switch result.State {
	case BatchStateSucceeded:
		if result.OutputRef != "" {
			job.Status.OutputRef = result.OutputRef
		}
		done := metav1.NewTime(r.clock().Now().UTC())
		job.Status.CompletedAt = &done
		job.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionTrue, "Succeeded", "batch job completed and output written", now))
		emitEvent(r.Recorder, job, corev1.EventTypeNormal, EventBatchJobSucceeded, "batch job succeeded")
	case BatchStateFailed:
		done := metav1.NewTime(r.clock().Now().UTC())
		job.Status.CompletedAt = &done
		job.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "Failed", observability.Redact(result.Error), now))
		emitEvent(r.Recorder, job, corev1.EventTypeWarning, EventBatchJobFailed, result.Error)
	case BatchStateRetrying:
		job.Status.Conditions, _ = v1alpha1.SetCondition(nil, v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "Retrying", observability.Redact(result.Error), now))
	}
	if err := r.Status().Update(ctx, job); err != nil {
		resultLabel = "error"
		if isTerminalAuthError(err) {
			logAuthTerminal(r.Log, "BatchJob", job.Name, err)
			emitEvent(r.Recorder, job, corev1.EventTypeWarning, EventBatchJobFailed, "authorization failed updating status: "+authErrorMessage(err))
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	if job.Status.State == BatchStateRetrying {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	if job.Spec.Schedule != "" && job.Status.State == BatchStateSucceeded {
		nowAfter := r.clock().Now().UTC()
		next, err := NextScheduledRun(job.Spec.Schedule, nowAfter)
		if err != nil {
			r.markBatchJobScheduleFailed(ctx, job, err, nowAfter)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{RequeueAfter: positiveDelay(next.Sub(nowAfter))}, nil
	}
	return ctrl.Result{}, nil
}

// effectiveBackendRef fills empty endpoint/credential fields on the job's
// backend ref from a same-namespace OTelCollector batch.backendProfile (C3-A3)
// when one matches the selected backend profile. Explicit per-job values win.
func (r *BatchJobReconciler) effectiveBackendRef(ctx context.Context, job *v1alpha1.BatchJob) v1alpha1.BatchBackendRef {
	ref := job.Spec.Backend
	if ref.Endpoint != "" || ref.CredentialSecretRef != nil {
		return ref
	}
	collectors := &v1alpha1.OTelCollectorList{}
	if err := r.List(ctx, collectors, client.InNamespace(job.Namespace)); err != nil {
		return ref
	}
	names := make([]string, 0, len(collectors.Items))
	byName := map[string]*v1alpha1.OTelCollector{}
	for i := range collectors.Items {
		c := &collectors.Items[i]
		names = append(names, c.Name)
		byName[c.Name] = c
	}
	// deterministic selection independent of list order
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		c := byName[name]
		if c.Spec.Batch == nil || c.Spec.Batch.BackendProfile == nil {
			continue
		}
		p := c.Spec.Batch.BackendProfile
		if p.EffectiveBackend() != ref.EffectiveBackend() {
			continue
		}
		if ref.Endpoint == "" {
			ref.Endpoint = p.Endpoint
		}
		if ref.CredentialSecretRef == nil {
			ref.CredentialSecretRef = p.CredentialSecretRef
		}
		return ref
	}
	return ref
}

// markBatchJobAuthFailed records a terminal Failed condition/Event for a
// Forbidden/Unauthorized API error and prevents retry until generation changes.
func (r *BatchJobReconciler) markBatchJobAuthFailed(ctx context.Context, job *v1alpha1.BatchJob, err error) {
	now := r.clock().Now().UTC()
	msg := authErrorMessage(err)
	job.Status.State = BatchStateFailed
	job.Status.ObservedGeneration = job.Generation
	job.Status.Conditions, _ = v1alpha1.SetCondition(nil,
		v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "AuthorizationFailed",
			"reconcile is forbidden by Kubernetes RBAC: "+msg, now))
	_ = r.Status().Update(ctx, job)
	emitEvent(r.Recorder, job, corev1.EventTypeWarning, EventBatchJobFailed, "authorization failed: "+msg)
	r.Metrics.IncBatchJobState(BatchStateFailed)
	logAuthTerminal(r.Log, "BatchJob", job.Name, err)
}

// markBatchJobScheduleFailed records a terminal Failed condition/Event when the
// schedule cannot be evaluated, avoiding a zero-time requeue hot loop.
func (r *BatchJobReconciler) markBatchJobScheduleFailed(ctx context.Context, job *v1alpha1.BatchJob, err error, now time.Time) {
	msg := authErrorMessage(err)
	job.Status.State = BatchStateFailed
	job.Status.ObservedGeneration = job.Generation
	job.Status.Conditions, _ = v1alpha1.SetCondition(nil,
		v1alpha1.NewCondition("Ready", metav1.ConditionFalse, "InvalidSchedule", msg, now))
	_ = r.Status().Update(ctx, job)
	emitEvent(r.Recorder, job, corev1.EventTypeWarning, EventBatchJobFailed, "invalid schedule: "+msg)
	r.Metrics.IncBatchJobState(BatchStateFailed)
}

func positiveDelay(d time.Duration) time.Duration {
	if d <= 0 {
		return time.Second
	}
	return d
}

func batchJobID(job *v1alpha1.BatchJob) string {
	sum := sha256.Sum256([]byte(job.Namespace + "/" + job.Name))
	return "bj-" + hex.EncodeToString(sum[:6])
}

func containsFinalizer(list []string, want string) bool {
	for _, f := range list {
		if f == want {
			return true
		}
	}
	return false
}

func removeFinalizer(list []string, want string) []string {
	out := make([]string, 0, len(list))
	for _, f := range list {
		if f != want {
			out = append(out, f)
		}
	}
	return out
}

// Interface assertions for compile-time safety.
var (
	_ client.Object  = (*corev1.ConfigMap)(nil)
	_ runtime.Object = (*v1alpha1.OTelCollector)(nil)
)
