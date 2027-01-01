package monitoring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	crcontroller "sigs.k8s.io/controller-runtime/pkg/controller"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	corecontroller "monitoring.platform.io/operator-core/internal/controller"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Finalizer and reasons.
const (
	StackFinalizer = "monitoring.platform.io/monitoring-stack-finalizer"

	ReasonOwnershipConflict = "OwnershipConflict"
	ReasonAttachPending     = "Pending"

	// StackResyncInterval is the bounded resync period for child readiness,
	// credential rotation (90 days) and catalog drift checks.
	StackResyncInterval = 5 * time.Minute
	// attachPendingStaleAfter re-queues attach validation if a prior queued
	// attempt appears stale (for example after a manager restart).
	attachPendingStaleAfter = 30 * time.Second
)

type jobState struct {
	at         time.Time
	generation int64
}

// ErrUnownedObject is returned when an existing object lacks both U3
// ownership markers (app.kubernetes.io/managed-by=operator-core-u3 and
// monitoring.platform.io/stack=<stack>); the controller refuses to mutate it.
var ErrUnownedObject = errors.New("object missing U3 ownership markers")

// ExternalJobRunner is implemented by Executor; kept small for tests.
type ExternalJobSubmitter interface {
	Submit(job ExternalJob) bool
}

// MonitoringStackReconciler reconciles MonitoringStacks in managed and attach
// modes.
type MonitoringStackReconciler struct {
	client.Client
	DirectClient      client.Client
	Recorder          record.EventRecorder
	Clock             ports.Clock
	Metrics           *Metrics
	Log               logr.Logger
	Renderer          *StackRenderer
	AttachValidator   *AttachValidator
	Alerting          *AlertingManager
	Catalog           *CatalogReconciler
	Executor          *Executor
	CertManager       StackCertManager
	CacheReady        CacheSyncChecker
	SecretReader      SecretReader
	DiscoveryReader   client.Reader
	SettingsProvider  func(ctx context.Context) (OperatorSettings, error)
	Settings          OperatorSettings
	TenancyCAProvider func(ctx context.Context) ([]byte, error)
	readySince        map[string]time.Time

	jobMu    sync.Mutex
	jobState map[string]jobState
}

// shouldSubmitJob rate-limits identical executor jobs (resync interval) and
// records the generation they were submitted for.
func (r *MonitoringStackReconciler) shouldSubmitJob(key string, generation int64, now time.Time) bool {
	r.jobMu.Lock()
	defer r.jobMu.Unlock()
	if r.jobState == nil {
		r.jobState = map[string]jobState{}
	}
	if st, ok := r.jobState[key]; ok && st.generation == generation && now.Sub(st.at) < StackResyncInterval {
		return false
	}
	r.jobState[key] = jobState{at: now, generation: generation}
	return true
}

func (r *MonitoringStackReconciler) clock() ports.Clock {
	if r.Clock == nil {
		return ports.RealClock{}
	}
	return r.Clock
}

func (r *MonitoringStackReconciler) emit(obj runtime.Object, eventType, reason, message string) {
	if r.Recorder == nil || obj == nil {
		return
	}
	r.Recorder.Event(obj, eventType, reason, observability.Redact(message))
}

func (r *MonitoringStackReconciler) secretClient() client.Client {
	if r.DirectClient != nil {
		return r.DirectClient
	}
	return r.Client
}

func (r *MonitoringStackReconciler) secretReader() SecretReader {
	if r.SecretReader != nil {
		return r.SecretReader
	}
	reader := r.DirectClient
	if reader == nil {
		reader = r.Client
	}
	return ClientSecretReader{Reader: reader}
}

func (r *MonitoringStackReconciler) currentSettings(ctx context.Context) OperatorSettings {
	if r.SettingsProvider != nil {
		if s, err := r.SettingsProvider(ctx); err == nil {
			return s
		}
	}
	if r.Renderer != nil && len(r.Renderer.Settings.Images) > 0 {
		return r.Renderer.Settings
	}
	if len(r.Settings.Images) > 0 {
		return r.Settings
	}
	return DefaultOperatorSettings()
}

func (r *MonitoringStackReconciler) rendererFor(settings OperatorSettings) *StackRenderer {
	if r.Renderer != nil && len(r.Renderer.Settings.Images) > 0 {
		cp := *r.Renderer
		if cp.CertManager == nil {
			cp.CertManager = r.CertManager
		}
		if cp.CertManager == nil {
			cp.CertManager = ReferenceOnlyStackCertManager{}
		}
		return &cp
	}
	renderer := NewStackRenderer(settings)
	if r.CertManager != nil {
		renderer.CertManager = r.CertManager
	}
	return renderer
}

func isAuthzError(err error) bool {
	return apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) || corecontroller.ClassifyError(err) == corecontroller.ClassAuthorization
}

// Reconcile reconciles one MonitoringStack.
func (r *MonitoringStackReconciler) Reconcile(ctx context.Context, req ctrl.Request) (res ctrl.Result, err error) {
	start := time.Now()
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic recovered in MonitoringStack reconcile: %v", observability.Redact(fmt.Sprint(rec)))
		}
		r.Metrics.RecordReconcile("monitoring-stack", err, time.Since(start).Seconds())
		if r.Log.GetSink() != nil {
			fields := []interface{}{"component", "monitoring", "controller", "monitoring-stack", "stack", req.Name, "namespace", req.Namespace, "durationMs", time.Since(start).Milliseconds()}
			if err != nil {
				r.Log.Error(err, "reconcile outcome", append(fields, "errorKind", corecontroller.ClassifyError(err).String())...)
			} else {
				r.Log.Info("reconcile outcome", fields...)
			}
		}
	}()

	stack := &v1alpha1.MonitoringStack{}
	if getErr := r.Client.Get(ctx, req.NamespacedName, stack); getErr != nil {
		if apierrors.IsNotFound(getErr) {
			return ctrl.Result{}, nil
		}
		if isAuthzError(getErr) {
			if r.Log.GetSink() != nil {
				r.Log.Error(getErr, "forbidden reading MonitoringStack; terminal until RBAC changes", "stack", req.Name)
			}
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get MonitoringStack %s/%s: %w", req.Namespace, req.Name, getErr)
	}
	now := r.clock().Now().UTC()
	oldStatus := *stack.Status.DeepCopy()
	oldPhase := stack.Status.Phase

	if !stack.DeletionTimestamp.IsZero() {
		if hasFinalizer(stack.Finalizers, StackFinalizer) {
			stack.Finalizers = removeFinalizer(stack.Finalizers, StackFinalizer)
			if uerr := r.Client.Update(ctx, stack); uerr != nil {
				if isAuthzError(uerr) {
					return ctrl.Result{}, nil
				}
				return ctrl.Result{}, fmt.Errorf("remove finalizer from MonitoringStack %s/%s: %w", stack.Namespace, stack.Name, uerr)
			}
		}
		return ctrl.Result{}, nil
	}
	if !hasFinalizer(stack.Finalizers, StackFinalizer) {
		stack.Finalizers = append(stack.Finalizers, StackFinalizer)
		if uerr := r.Client.Update(ctx, stack); uerr != nil {
			if isAuthzError(uerr) {
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, fmt.Errorf("add finalizer to MonitoringStack %s/%s: %w", stack.Namespace, stack.Name, uerr)
		}
	}

	if verr := ValidateMonitoringStackSpec(stack.Spec); verr != nil {
		r.terminalFailed(ctx, stack, now, ReasonValidationFailed, "validation failed: "+observability.Redact(verr.Error())+"; correct the MonitoringStack spec and retry", EventStackFailed)
		return ctrl.Result{}, r.writeStatus(ctx, stack, oldStatus)
	}
	settings := r.currentSettings(ctx)
	var phaseErr error
	var requeue ctrl.Result
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
		requeue, phaseErr = r.reconcileManaged(ctx, stack, settings, now, oldPhase)
	} else {
		requeue, phaseErr = r.reconcileAttach(ctx, stack, settings, now, oldPhase)
	}
	stack.Status.ObservedGeneration = stack.Generation
	werr := r.writeStatus(ctx, stack, oldStatus)
	if werr != nil {
		return ctrl.Result{}, werr
	}
	if phaseErr != nil {
		return ctrl.Result{}, phaseErr
	}
	if requeue.RequeueAfter == 0 && !requeue.Requeue && stack.Status.Phase != "Failed" {
		requeue.RequeueAfter = StackResyncInterval
	}
	return requeue, nil
}

func hasFinalizer(list []string, want string) bool {
	for _, f := range list {
		if f == want {
			return true
		}
	}
	return false
}

func removeFinalizer(list []string, want string) []string {
	out := list[:0]
	for _, f := range list {
		if f != want {
			out = append(out, f)
		}
	}
	return out
}

func (r *MonitoringStackReconciler) writeStatus(ctx context.Context, stack *v1alpha1.MonitoringStack, oldStatus v1alpha1.MonitoringStackStatus) error {
	if reflect.DeepEqual(oldStatus, stack.Status) {
		return nil
	}
	if err := r.Client.Status().Update(ctx, stack); err != nil {
		if isAuthzError(err) {
			msg := "status update denied by Kubernetes RBAC: " + observability.Redact(err.Error()) + "; check docs/rbac-matrix.md; no indefinite retry"
			r.emit(stack, corev1.EventTypeWarning, ReasonAuthorizationFailed, "MonitoringStack "+stack.Name+": "+msg)
			if r.Log.GetSink() != nil {
				r.Log.Error(err, "forbidden updating MonitoringStack status; terminal", "stack", stack.Name)
			}
			return nil
		}
		return fmt.Errorf("update MonitoringStack %s/%s status: %w", stack.Namespace, stack.Name, err)
	}
	return nil
}

func setCondition(stack *v1alpha1.MonitoringStack, condType string, status metav1.ConditionStatus, reason, message string, now time.Time) {
	stack.Status.Conditions, _ = v1alpha1.SetCondition(stack.Status.Conditions, v1alpha1.NewCondition(condType, status, reason, observability.Redact(message), now))
}

func (r *MonitoringStackReconciler) terminalFailed(ctx context.Context, stack *v1alpha1.MonitoringStack, now time.Time, reason, message, eventReason string) {
	stack.Status.Phase = "Failed"
	stack.Status.ObservedGeneration = stack.Generation
	setCondition(stack, ConditionReady, metav1.ConditionFalse, reason, message, now)
	r.emit(stack, corev1.EventTypeWarning, eventReason, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": "+message)
	r.Metrics.SetPhase("Failed", 1)
}

func (r *MonitoringStackReconciler) handleApplyError(ctx context.Context, stack *v1alpha1.MonitoringStack, now time.Time, err error) (bool, error) {
	if err == nil {
		return false, nil
	}
	switch {
	case errors.Is(err, ErrUnownedObject):
		msg := "refusing to modify an existing object that lacks U3 ownership markers (app.kubernetes.io/managed-by=operator-core-u3, monitoring.platform.io/stack=" + stack.Name + "): " + observability.Redact(err.Error())
		r.terminalFailed(ctx, stack, now, ReasonOwnershipConflict, msg, EventStackFailed)
		return true, nil
	case isAuthzError(err):
		msg := "Kubernetes RBAC denied a MonitoringStack reconcile action: " + observability.Redact(err.Error()) + "; check the least-privilege matrix in docs/rbac-matrix.md; no indefinite retry"
		r.terminalFailed(ctx, stack, now, ReasonAuthorizationFailed, msg, EventStackFailed)
		return true, nil
	case corecontroller.IsTerminal(err):
		r.terminalFailed(ctx, stack, now, ReasonValidationFailed, observability.Redact(err.Error()), EventStackFailed)
		return true, nil
	default:
		return false, err
	}
}

// ---------------------------------------------------------------------------
// Managed mode
// ---------------------------------------------------------------------------

// alertingConfigHash combines the applied rules/Alertmanager ConfigMap hashes
// deterministically for the Mimir rollout annotation.
func (r *MonitoringStackReconciler) alertingConfigHash(ctx context.Context, stack *v1alpha1.MonitoringStack) string {
	h := sha256.New()
	items := []struct {
		name string
		ann  string
	}{
		{RulesConfigMapName(stack.Name), AnnotationAppliedRuleHash},
		{AlertmanagerConfigMapName(stack.Name), AnnotationAppliedAMConfigHash},
	}
	for _, item := range items {
		cm := &corev1.ConfigMap{}
		if err := r.Client.Get(ctx, types.NamespacedName{Namespace: stack.Namespace, Name: item.name}, cm); err != nil {
			continue
		}
		hash := ""
		if cm.Annotations != nil {
			hash = cm.Annotations[item.ann]
		}
		if hash == "" {
			hash = hashConfigMapData(cm.Data)
		}
		h.Write([]byte(item.name))
		h.Write([]byte{0})
		h.Write([]byte(hash))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func stampMimirAlertingConfigHash(rendered *RenderedStack, hash string) {
	for _, sts := range rendered.StatefulSets {
		if sts.Labels[LabelComponent] != ComponentPrometheus {
			continue
		}
		if sts.Spec.Template.Annotations == nil {
			sts.Spec.Template.Annotations = map[string]string{}
		}
		sts.Spec.Template.Annotations[AnnotationAlertingConfigHash] = hash
	}
}

func (r *MonitoringStackReconciler) prepareTenancyCA(ctx context.Context, renderer *StackRenderer) error {
	if r.TenancyCAProvider == nil {
		return nil
	}
	pem, err := r.TenancyCAProvider(ctx)
	if err != nil {
		return fmt.Errorf("load operator tenancy CA bundle: %w", err)
	}
	renderer.TenancyCAPEM = pem
	return nil
}

func (r *MonitoringStackReconciler) reconcileManaged(ctx context.Context, stack *v1alpha1.MonitoringStack, settings OperatorSettings, now time.Time, oldPhase string) (ctrl.Result, error) {
	renderer := r.rendererFor(settings)
	if err := r.prepareTenancyCA(ctx, renderer); err != nil {
		return ctrl.Result{}, err
	}
	secretCl := r.secretClient()
	owner := ownerRefs(stack)

	existingAdmin, gerr := getSecretObject(ctx, secretCl, stack.Namespace, GrafanaAdminSecretName(stack.Name))
	if gerr != nil {
		return ctrl.Result{}, gerr
	}
	adminSec, _, err := EnsureGrafanaAdminSecret(stack.Namespace, stack.Name, existingAdmin, now, owner)
	if err != nil {
		return ctrl.Result{}, err
	}
	existingToken, terr := getSecretObject(ctx, secretCl, stack.Namespace, TenantProxyTokenSecretName(stack.Name))
	if terr != nil {
		return ctrl.Result{}, terr
	}
	tokenSec, _, err := EnsureTenantProxyTokenSecret(stack.Namespace, stack.Name, existingToken, now, owner)
	if err != nil {
		return ctrl.Result{}, err
	}

	rendered, err := renderer.Render(ctx, stack)
	if err != nil {
		if errors.Is(err, ErrMimirObjectStoreMissing) {
			r.terminalFailed(ctx, stack, now, ReasonMimirObjectStoreMissing, "spec.prometheus.backend=mimir requires the external object store configured in operator ConfigMap mimir.objectStore; no Mimir workload was deployed", EventStackFailed)
			return ctrl.Result{}, nil
		}
		if handled, herr := r.handleApplyError(ctx, stack, now, err); handled {
			return ctrl.Result{}, herr
		}
		return ctrl.Result{}, err
	}
	applyRestartAnnotation(rendered.StatefulSets, ComponentGrafana, adminSec.Annotations[AnnotationCredentialRotatedAt])
	applyRestartAnnotationDeployments(rendered.Deployments, ComponentTenantProxy, tokenSec.Annotations[AnnotationCredentialRotatedAt])
	if stack.Spec.EffectivePrometheusBackend() == v1alpha1.PrometheusBackendMimir {
		// Mimir loads rule files/config at startup (no HTTP lifecycle reload);
		// a deterministic ConfigMap-hash annotation triggers one rollout when
		// applied alerting config changes and stays stable otherwise.
		stampMimirAlertingConfigHash(rendered, r.alertingConfigHash(ctx, stack))
	}
	rendered.Secrets = renderer.RenderSecrets(stack, adminSec, tokenSec)

	if aerr := r.applyRendered(ctx, stack, rendered); aerr != nil {
		if handled, herr := r.handleApplyError(ctx, stack, now, aerr); handled {
			return ctrl.Result{}, herr
		}
		return ctrl.Result{}, aerr
	}
	if perr := r.pruneStale(ctx, stack, rendered); perr != nil {
		if handled, herr := r.handleApplyError(ctx, stack, now, perr); handled {
			return ctrl.Result{}, herr
		}
		return ctrl.Result{}, perr
	}
	ReportCertificateExpiry(ctx, stack, r.secretReader(), r.Metrics, now)
	readyMap, readyReplicas := r.componentReadiness(ctx, stack, rendered)
	allReady := true
	for _, comp := range append(append([]string{}, rendered.Components...), ComponentTenantProxy) {
		ready := readyMap[comp]
		if !ready {
			allReady = false
		}
		condType := "Component" + pascalComponent(comp)
		status := metav1.ConditionFalse
		reason := ReasonComponentUnavailable
		msg := fmt.Sprintf("component %s is not ready", comp)
		if ready {
			status = metav1.ConditionTrue
			reason = ReasonComponentReady
			msg = fmt.Sprintf("component %s is ready", comp)
		}
		setCondition(stack, condType, status, reason, msg, now)
		r.Metrics.SetComponentReady(comp, ready)
	}
	stack.Status.ReadyReplicas = readyReplicas
	applyEndpoints(&stack.Status, rendered.Endpoints, stack.Spec.Mode)
	setCondition(stack, ConditionCertificates, metav1.ConditionTrue, ReasonCertificatesReferenced, "per-stack TLS Secrets ensured by the stack certificate manager are mounted by stack components", now)

	alertDegraded := false
	if r.Alerting != nil {
		ares, aerr := r.Alerting.Apply(ctx, stack, stack.Spec.AlertingRules)
		if aerr != nil {
			if handled, herr := r.handleApplyError(ctx, stack, now, aerr); handled {
				return ctrl.Result{}, herr
			}
			setCondition(stack, ConditionAlerting, metav1.ConditionFalse, EventAlertmanagerConfigFail, "alerting apply failed: "+observability.Redact(aerr.Error()), now)
			alertDegraded = true
		} else if ares.ValidationStatus == "Invalid" {
			setCondition(stack, ConditionAlerting, metav1.ConditionFalse, ReasonAlertRuleInvalid, "alerting configuration rejected: "+ares.ValidationError+" (previous rules preserved)", now)
			alertDegraded = true
		} else {
			setCondition(stack, ConditionAlerting, metav1.ConditionTrue, ReasonReconciled, "tenant alerting configuration validated and applied", now)
		}
	}

	proxyConfigured := rendered.ProxyIngressConfigured
	if proxyConfigured {
		setCondition(stack, ConditionProxyIngressConfigured, metav1.ConditionTrue, ReasonReconciled, "TenantQueryProxy ingress source is configured", now)
	} else {
		setCondition(stack, ConditionProxyIngressConfigured, metav1.ConditionFalse, ReasonProxyIngressUnconfigured, "no attach Grafana ingress source is configured (stack.attachGrafanaCIDRs/namespaces); proxy ingress is empty and tenant datasources fail closed", now)
	}
	if rendered.AlertReceiverEgressConfigured {
		setCondition(stack, ConditionAlertReceiverEgressConfigured, metav1.ConditionTrue, ReasonReconciled, "Alertmanager receiver egress is configured or no receiver routes are declared", now)
	} else {
		setCondition(stack, ConditionAlertReceiverEgressConfigured, metav1.ConditionFalse, ReasonAlertReceiverEgressUnconfigured, "Alertmanager receiver routes are declared but no receiver egress allowlist is configured (stack.alertReceiverCIDRs/namespaces); alert delivery fails closed", now)
	}

	newPhase := "Ready"
	switch {
	case !proxyConfigured:
		newPhase = "Degraded"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonProxyIngressUnconfigured, "TenantQueryProxy ingress is unconfigured; stack is degraded fail-closed", now)
	case !allReady:
		if oldPhase == "Ready" {
			newPhase = "Degraded"
		} else {
			newPhase = "Pending"
		}
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonPending, "waiting for stack components to become ready", now)
	case alertDegraded:
		newPhase = "Degraded"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonAlertRuleInvalid, "stack components are ready but the alerting configuration was rejected; previous rules preserved", now)
	default:
		setCondition(stack, ConditionReady, metav1.ConditionTrue, ReasonReconciled, "managed stack reconciled: components ready and endpoints published", now)
	}
	stack.Status.Phase = newPhase
	r.Metrics.SetPhase(newPhase, 1)
	if oldPhase != newPhase {
		switch newPhase {
		case "Ready":
			r.emit(stack, corev1.EventTypeNormal, EventStackReady, "MonitoringStack "+stack.Namespace+"/"+stack.Name+" is Ready")
		case "Degraded":
			r.emit(stack, corev1.EventTypeWarning, EventStackDegraded, "MonitoringStack "+stack.Namespace+"/"+stack.Name+" is Degraded")
		case "Failed":
			r.emit(stack, corev1.EventTypeWarning, EventStackFailed, "MonitoringStack "+stack.Namespace+"/"+stack.Name+" Failed")
		}
	}

	if allReady && proxyConfigured && !alertDegraded {
		if perr := r.reconcileProvisioning(ctx, stack, settings, now); perr != nil {
			return ctrl.Result{}, perr
		}
	}
	return ctrl.Result{}, nil
}

func pascalComponent(component string) string {
	switch component {
	case ComponentTenantProxy:
		return "TenantProxy"
	case ComponentPrometheus:
		return "Prometheus"
	case ComponentLoki:
		return "Loki"
	case ComponentTempo:
		return "Tempo"
	case ComponentGrafana:
		return "Grafana"
	case ComponentAlertmanager:
		return "Alertmanager"
	}
	if component == "" {
		return ""
	}
	return strings.ToUpper(component[:1]) + component[1:]
}

func applyEndpoints(status *v1alpha1.MonitoringStackStatus, endpoints map[string]string, mode v1alpha1.MonitoringStackMode) {
	if mode == v1alpha1.MonitoringStackModeAttach {
		status.GrafanaEndpoint = endpoints[ComponentGrafana]
		status.PrometheusEndpoint = endpoints[ComponentPrometheus]
		status.LokiEndpoint = endpoints[ComponentLoki]
		status.TempoEndpoint = endpoints[ComponentTempo]
		return
	}
	if v, ok := endpoints[ComponentGrafana]; ok {
		status.GrafanaEndpoint = v
	}
	if v, ok := endpoints[ComponentPrometheus]; ok {
		status.PrometheusEndpoint = v
	}
	if v, ok := endpoints[ComponentLoki]; ok {
		status.LokiEndpoint = v
	}
	if v, ok := endpoints[ComponentTempo]; ok {
		status.TempoEndpoint = v
	}
}

func (r *MonitoringStackReconciler) componentReadiness(ctx context.Context, stack *v1alpha1.MonitoringStack, rendered *RenderedStack) (map[string]bool, int32) {
	ready := map[string]bool{}
	var total int32
	for _, sts := range rendered.StatefulSets {
		comp := sts.Labels[LabelComponent]
		cur := &appsv1.StatefulSet{}
		desired := int32(1)
		if sts.Spec.Replicas != nil {
			desired = *sts.Spec.Replicas
		}
		ok := false
		if err := r.Client.Get(ctx, types.NamespacedName{Namespace: sts.Namespace, Name: sts.Name}, cur); err == nil {
			total += cur.Status.ReadyReplicas
			ok = cur.Status.ReadyReplicas >= desired
		}
		ready[comp] = ok
	}
	for _, dep := range rendered.Deployments {
		comp := dep.Labels[LabelComponent]
		cur := &appsv1.Deployment{}
		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}
		ok := false
		if err := r.Client.Get(ctx, types.NamespacedName{Namespace: dep.Namespace, Name: dep.Name}, cur); err == nil {
			total += cur.Status.ReadyReplicas
			ok = cur.Status.ReadyReplicas >= desired
		}
		ready[comp] = ok
	}
	return ready, total
}

// ---------------------------------------------------------------------------
// Attach mode
// ---------------------------------------------------------------------------

func (r *MonitoringStackReconciler) reconcileAttach(ctx context.Context, stack *v1alpha1.MonitoringStack, settings OperatorSettings, now time.Time, oldPhase string) (ctrl.Result, error) {
	renderer := r.rendererFor(settings)
	if err := r.prepareTenancyCA(ctx, renderer); err != nil {
		return ctrl.Result{}, err
	}
	secretCl := r.secretClient()
	existingToken, terr := getSecretObject(ctx, secretCl, stack.Namespace, TenantProxyTokenSecretName(stack.Name))
	if terr != nil {
		return ctrl.Result{}, terr
	}
	tokenSec, _, err := EnsureTenantProxyTokenSecret(stack.Namespace, stack.Name, existingToken, now, ownerRefs(stack))
	if err != nil {
		return ctrl.Result{}, err
	}
	rendered, err := renderer.Render(ctx, stack)
	if err != nil {
		if handled, herr := r.handleApplyError(ctx, stack, now, err); handled {
			return ctrl.Result{}, herr
		}
		return ctrl.Result{}, err
	}
	applyRestartAnnotationDeployments(rendered.Deployments, ComponentTenantProxy, tokenSec.Annotations[AnnotationCredentialRotatedAt])
	rendered.Secrets = renderer.RenderSecrets(stack, tokenSec)
	if aerr := r.applyRendered(ctx, stack, rendered); aerr != nil {
		if handled, herr := r.handleApplyError(ctx, stack, now, aerr); handled {
			return ctrl.Result{}, herr
		}
		return ctrl.Result{}, aerr
	}
	if perr := r.pruneStale(ctx, stack, rendered); perr != nil {
		if handled, herr := r.handleApplyError(ctx, stack, now, perr); handled {
			return ctrl.Result{}, herr
		}
		return ctrl.Result{}, perr
	}
	ReportCertificateExpiry(ctx, stack, r.secretReader(), r.Metrics, now)
	if !rendered.ProxyIngressConfigured {
		setCondition(stack, ConditionProxyIngressConfigured, metav1.ConditionFalse, ReasonProxyIngressUnconfigured, "no attach Grafana ingress source is configured; proxy ingress is empty and tenant datasources fail closed", now)
	} else {
		setCondition(stack, ConditionProxyIngressConfigured, metav1.ConditionTrue, ReasonReconciled, "TenantQueryProxy ingress source is configured", now)
	}

	if r.Executor != nil {
		if r.Catalog != nil {
			// Submit the provisioning drift re-check ahead of the settled
			// validation early return; shouldSubmitJob throttles it to the
			// bounded resync interval for attach stacks too.
			if perr := r.reconcileProvisioning(ctx, stack, settings, now); perr != nil {
				return ctrl.Result{}, perr
			}
		}
		if !attachValidationNeeded(stack, now) {
			// Current generation already has a validation result (Ready,
			// Degraded or Failed) or an in-flight job; never flap back to
			// Pending or re-probe external endpoints on re-reconcile.
			return ctrl.Result{}, nil
		}
		attachNamespace, attachName := stack.Namespace, stack.Name
		job := ExternalJob{
			Key:       attachJobKey(attachNamespace, attachName),
			Namespace: attachNamespace,
			StackName: attachName,
			JobType:   JobTypeAttachValidation,
			Timeout:   DefaultAttachTotalTimeout + time.Second,
			Fn: func(jctx context.Context) error {
				return r.runAttachValidationJob(jctx, attachNamespace, attachName)
			},
		}
		accepted := r.Executor.Submit(job)
		stack.Status.Phase = "Pending"
		if accepted {
			setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonPending, "attach validation queued on the external I/O executor", now)
		} else {
			setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonExternalQueueSaturated, "external I/O queue is saturated; attach validation will be retried with backoff", now)
			r.emit(stack, corev1.EventTypeWarning, EventExternalQueueSaturated, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": external I/O queue saturated")
		}
		r.Metrics.SetPhase("Pending", 1)
		return ctrl.Result{}, nil
	}

	result := r.ValidateAttach(ctx, stack)
	if result.Valid {
		applyAttachEndpoints(&stack.Status, stack.Spec)
		r.emit(stack, corev1.EventTypeNormal, EventAttachmentValidated, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": "+result.Message)
		if !rendered.ProxyIngressConfigured {
			stack.Status.Phase = "Degraded"
			setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonProxyIngressUnconfigured, "attachment validated but TenantQueryProxy ingress is unconfigured (stack.attachGrafanaCIDRs/namespaces); tenant datasources fail closed", now)
			r.emit(stack, corev1.EventTypeWarning, EventStackDegraded, "MonitoringStack "+stack.Namespace+"/"+stack.Name+" is Degraded: ProxyIngressUnconfigured")
			r.Metrics.SetPhase("Degraded", 1)
		} else {
			stack.Status.Phase = "Ready"
			setCondition(stack, ConditionReady, metav1.ConditionTrue, ReasonAttachReady, result.Message, now)
			r.Metrics.SetPhase("Ready", 1)
		}
		if r.Alerting != nil {
			ares, aerr := r.Alerting.Apply(ctx, stack, stack.Spec.AlertingRules)
			if aerr != nil {
				if handled, herr := r.handleApplyError(ctx, stack, now, aerr); handled {
					return ctrl.Result{}, herr
				}
				return ctrl.Result{}, aerr
			}
			if ares.ValidationStatus == "Invalid" {
				setCondition(stack, ConditionAlerting, metav1.ConditionFalse, ReasonAlertRuleInvalid, "alerting configuration rejected: "+ares.ValidationError+" (previous rules preserved)", now)
			} else {
				setCondition(stack, ConditionAlerting, metav1.ConditionTrue, ReasonReconciled, "tenant alerting configuration validated and applied", now)
			}
		}
		if r.Catalog != nil {
			if perr := r.reconcileProvisioning(ctx, stack, settings, now); perr != nil {
				return ctrl.Result{}, perr
			}
		}
		return ctrl.Result{}, nil
	}
	// Terminal attach failure: no fallback managed stack is deployed.
	stack.Status.Phase = "Failed"
	setCondition(stack, ConditionReady, metav1.ConditionFalse, result.Reason, result.Message, now)
	eventReason := attachEventReason(result.Reason)
	r.emit(stack, corev1.EventTypeWarning, eventReason, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": "+result.Message)
	r.Metrics.SetPhase("Failed", 1)
	return ctrl.Result{}, nil
}

// attachValidationNeeded reports whether attach validation must be scheduled
// for the current generation. A completed result for the same generation is
// terminal until the spec changes (generation bump) or a queued attempt went
// stale/unsaturated.
func attachValidationNeeded(stack *v1alpha1.MonitoringStack, now time.Time) bool {
	if stack.Status.ObservedGeneration != stack.Generation {
		return true
	}
	if stack.Status.Phase == "" {
		return true
	}
	for _, c := range stack.Status.Conditions {
		if c.Type != ConditionReady {
			continue
		}
		if c.Reason == ReasonExternalQueueSaturated {
			return true
		}
		if stack.Status.Phase == "Pending" && c.Reason == ReasonPending {
			if c.LastTransitionTime.IsZero() || now.Sub(c.LastTransitionTime.Time) >= attachPendingStaleAfter {
				return true
			}
		}
	}
	if stack.Status.Phase == "Pending" {
		// A freshly queued job is still in flight; only the executor result
		// should move the stack out of Pending.
		for _, c := range stack.Status.Conditions {
			if c.Type == ConditionReady && c.Reason == ReasonPending && !c.LastTransitionTime.IsZero() && now.Sub(c.LastTransitionTime.Time) < attachPendingStaleAfter {
				return false
			}
		}
		return true
	}
	return false
}

func proxyIngressConfigured(stack *v1alpha1.MonitoringStack, settings OperatorSettings) bool {
	if stack != nil && stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
		return true
	}
	return len(settings.AttachGrafanaCIDRs) > 0 || len(settings.AttachGrafanaNamespaces) > 0 || settings.AttachGrafanaNSSel
}

func attachEventReason(reason string) string {
	switch reason {
	case ReasonAttachUnreachable:
		return EventAttachmentUnreachable
	case ReasonAttachInvalid, ReasonTLSRequired:
		return EventAttachmentInvalid
	default:
		return EventAuthenticationFailed
	}
}

func applyAttachEndpoints(status *v1alpha1.MonitoringStackStatus, spec v1alpha1.MonitoringStackSpec) {
	if spec.GrafanaEnabled() && spec.Grafana != nil {
		status.GrafanaEndpoint = spec.Grafana.Endpoint
	}
	if spec.PrometheusEnabled() && spec.Prometheus != nil {
		status.PrometheusEndpoint = spec.Prometheus.Endpoint
	}
	if spec.LokiEnabled() && spec.Loki != nil {
		status.LokiEndpoint = spec.Loki.Endpoint
	}
	if spec.TempoEnabled() && spec.Tempo != nil {
		status.TempoEndpoint = spec.Tempo.Endpoint
	}
}

func attachJobKey(namespace, stackName string) string {
	return fmt.Sprintf("%s/%s/%s", namespace, stackName, JobTypeAttachValidation)
}

// ValidateAttach runs attach validation with the configured validator, using a
// fail-closed default when none is wired.
func (r *MonitoringStackReconciler) ValidateAttach(ctx context.Context, stack *v1alpha1.MonitoringStack) AttachValidationResult {
	validator := r.AttachValidator
	if validator == nil {
		validator = &AttachValidator{Secrets: r.secretReader(), Clock: r.clock(), Metrics: r.Metrics}
	}
	if validator.Secrets == nil {
		validator.Secrets = r.secretReader()
	}
	if validator.Metrics == nil {
		validator.Metrics = r.Metrics
	}
	if validator.Clock == nil {
		validator.Clock = r.clock()
	}
	return validator.Validate(ctx, AttachValidationRequest{Namespace: stack.Namespace, StackName: stack.Name, Spec: stack.Spec})
}

func (r *MonitoringStackReconciler) runAttachValidationJob(ctx context.Context, namespace, name string) error {
	stack := &v1alpha1.MonitoringStack{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, stack); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get MonitoringStack %s/%s for attach validation: %w", namespace, name, err)
	}
	if stack.Spec.Mode != v1alpha1.MonitoringStackModeAttach {
		return nil
	}
	oldStatus := *stack.Status.DeepCopy()
	oldPhase := stack.Status.Phase
	now := r.clock().Now().UTC()
	result := r.ValidateAttach(ctx, stack)
	if err := r.applyAttachResult(ctx, stack, result, now, oldPhase); err != nil {
		return err
	}
	return r.writeStatus(ctx, stack, oldStatus)
}

func (r *MonitoringStackReconciler) applyAttachResult(ctx context.Context, stack *v1alpha1.MonitoringStack, result AttachValidationResult, now time.Time, oldPhase string) error {
	stack.Status.ObservedGeneration = stack.Generation
	if result.Valid {
		applyAttachEndpoints(&stack.Status, stack.Spec)
		if oldPhase != "Ready" && oldPhase != "Degraded" {
			r.emit(stack, corev1.EventTypeNormal, EventAttachmentValidated, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": "+result.Message)
		}
		settings := r.currentSettings(ctx)
		if !proxyIngressConfigured(stack, settings) {
			stack.Status.Phase = "Degraded"
			setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonProxyIngressUnconfigured, "attachment validated but TenantQueryProxy ingress is unconfigured; tenant datasources fail closed", now)
			if oldPhase != "Degraded" {
				r.emit(stack, corev1.EventTypeWarning, EventStackDegraded, "MonitoringStack "+stack.Namespace+"/"+stack.Name+" is Degraded: ProxyIngressUnconfigured")
			}
			r.Metrics.SetPhase("Degraded", 1)
		} else {
			stack.Status.Phase = "Ready"
			setCondition(stack, ConditionReady, metav1.ConditionTrue, ReasonAttachReady, result.Message, now)
			r.Metrics.SetPhase("Ready", 1)
		}
		if r.Alerting != nil {
			ares, aerr := r.Alerting.Apply(ctx, stack, stack.Spec.AlertingRules)
			if aerr != nil {
				return r.handleAttachAlertError(ctx, stack, now, aerr)
			}
			if ares.ValidationStatus == "Invalid" {
				setCondition(stack, ConditionAlerting, metav1.ConditionFalse, ReasonAlertRuleInvalid, "alerting configuration rejected: "+ares.ValidationError+" (previous rules preserved)", now)
			} else {
				setCondition(stack, ConditionAlerting, metav1.ConditionTrue, ReasonReconciled, "tenant alerting configuration validated and applied", now)
			}
		}
		if r.Catalog != nil {
			settings := r.currentSettings(ctx)
			if perr := r.reconcileProvisioning(ctx, stack, settings, now); perr != nil {
				return perr
			}
		}
		return nil
	}
	stack.Status.Phase = "Failed"
	setCondition(stack, ConditionReady, metav1.ConditionFalse, result.Reason, result.Message, now)
	if oldPhase != "Failed" {
		r.emit(stack, corev1.EventTypeWarning, attachEventReason(result.Reason), "MonitoringStack "+stack.Namespace+"/"+stack.Name+": "+result.Message)
	}
	r.Metrics.SetPhase("Failed", 1)
	return nil
}

func (r *MonitoringStackReconciler) handleAttachAlertError(ctx context.Context, stack *v1alpha1.MonitoringStack, now time.Time, aerr error) error {
	if handled, herr := r.handleApplyError(ctx, stack, now, aerr); handled {
		return herr
	}
	setCondition(stack, ConditionAlerting, metav1.ConditionFalse, EventAlertmanagerConfigFail, "alerting apply failed: "+observability.Redact(aerr.Error()), now)
	return nil
}

// ---------------------------------------------------------------------------
// Provisioning (discovery + starter dashboards + tenant datasources)
// ---------------------------------------------------------------------------

func (r *MonitoringStackReconciler) reconcileProvisioning(ctx context.Context, stack *v1alpha1.MonitoringStack, settings OperatorSettings, now time.Time) error {
	if r.Catalog == nil {
		return nil
	}
	if r.Executor != nil {
		stackNamespace, stackName := stack.Namespace, stack.Name
		provKey := fmt.Sprintf("%s/%s/%s", stackNamespace, stackName, JobTypeGrafanaProvisioning)
		if r.shouldSubmitJob(provKey, stack.Generation, now) {
			job := ExternalJob{
				Key:       provKey,
				Namespace: stackNamespace,
				StackName: stackName,
				JobType:   JobTypeGrafanaProvisioning,
				Timeout:   2 * time.Minute,
				Fn: func(jctx context.Context) error {
					return r.runGrafanaProvisioningJob(jctx, stackNamespace, stackName)
				},
			}
			_ = r.Executor.Submit(job)
		}
		if stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
			healthKey := fmt.Sprintf("%s/%s/%s", stackNamespace, stackName, JobTypeComponentHealth)
			if r.shouldSubmitJob(healthKey, stack.Generation, now) {
				hjob := ExternalJob{
					Key:       healthKey,
					Namespace: stackNamespace,
					StackName: stackName,
					JobType:   JobTypeComponentHealth,
					Timeout:   30 * time.Second,
					Fn: func(jctx context.Context) error {
						return r.runComponentHealthJob(jctx, stackNamespace, stackName)
					},
				}
				_ = r.Executor.Submit(hjob)
			}
		}
		return nil
	}
	return r.reconcileProvisioningInline(ctx, stack, settings, now)
}

func (r *MonitoringStackReconciler) runGrafanaProvisioningJob(ctx context.Context, namespace, name string) error {
	stack := &v1alpha1.MonitoringStack{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, stack); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get MonitoringStack %s/%s for Grafana provisioning: %w", namespace, name, err)
	}
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeAttach && stack.Status.Phase != "Ready" && stack.Status.Phase != "Degraded" {
		return nil
	}
	oldStatus := *stack.Status.DeepCopy()
	now := r.clock().Now().UTC()
	err := r.reconcileProvisioningInline(ctx, stack, r.currentSettings(ctx), now)
	if werr := r.writeStatus(ctx, stack, oldStatus); werr != nil {
		return werr
	}
	return err
}

func (r *MonitoringStackReconciler) runComponentHealthJob(ctx context.Context, namespace, name string) error {
	stack := &v1alpha1.MonitoringStack{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, stack); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get MonitoringStack %s/%s for component health: %w", namespace, name, err)
	}
	if stack.Spec.Mode != v1alpha1.MonitoringStackModeManaged {
		return nil
	}
	oldStatus := *stack.Status.DeepCopy()
	oldPhase := stack.Status.Phase
	now := r.clock().Now().UTC()
	readyMap := map[string]bool{}
	var total int32
	stsList := &appsv1.StatefulSetList{}
	if err := r.Client.List(ctx, stsList, client.InNamespace(namespace), client.MatchingLabels{LabelManagedBy: ManagedByValue, LabelStack: name}); err != nil {
		return fmt.Errorf("list managed StatefulSets for component health: %w", err)
	}
	for i := range stsList.Items {
		sts := &stsList.Items[i]
		comp := sts.Labels[LabelComponent]
		desired := int32(1)
		if sts.Spec.Replicas != nil {
			desired = *sts.Spec.Replicas
		}
		total += sts.Status.ReadyReplicas
		readyMap[comp] = sts.Status.ReadyReplicas >= desired
	}
	depList := &appsv1.DeploymentList{}
	if err := r.Client.List(ctx, depList, client.InNamespace(namespace), client.MatchingLabels{LabelManagedBy: ManagedByValue, LabelStack: name}); err != nil {
		return fmt.Errorf("list managed Deployments for component health: %w", err)
	}
	for i := range depList.Items {
		dep := &depList.Items[i]
		comp := dep.Labels[LabelComponent]
		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}
		total += dep.Status.ReadyReplicas
		readyMap[comp] = dep.Status.ReadyReplicas >= desired
	}
	if len(readyMap) == 0 {
		return nil
	}
	allReady := true
	names := make([]string, 0, len(readyMap))
	for comp := range readyMap {
		names = append(names, comp)
	}
	sort.Strings(names)
	for _, comp := range names {
		ready := readyMap[comp]
		if !ready {
			allReady = false
		}
		status := metav1.ConditionFalse
		reason := ReasonComponentUnavailable
		msg := fmt.Sprintf("component %s is not ready", comp)
		if ready {
			status = metav1.ConditionTrue
			reason = ReasonComponentReady
			msg = fmt.Sprintf("component %s is ready", comp)
		}
		setCondition(stack, "Component"+pascalComponent(comp), status, reason, msg, now)
		r.Metrics.SetComponentReady(comp, ready)
	}
	stack.Status.ReadyReplicas = total
	switch {
	case allReady:
		stack.Status.Phase = "Ready"
		setCondition(stack, ConditionReady, metav1.ConditionTrue, ReasonReconciled, "managed stack components are ready (health poll)", now)
	case oldPhase == "Ready":
		stack.Status.Phase = "Degraded"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonComponentUnavailable, "one or more stack components are not ready", now)
	default:
		stack.Status.Phase = "Pending"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonPending, "waiting for stack components to become ready", now)
	}
	if oldPhase != stack.Status.Phase {
		if stack.Status.Phase == "Ready" {
			r.emit(stack, corev1.EventTypeNormal, EventStackReady, "MonitoringStack "+stack.Namespace+"/"+stack.Name+" is Ready")
		} else if stack.Status.Phase == "Degraded" {
			r.emit(stack, corev1.EventTypeWarning, EventStackDegraded, "MonitoringStack "+stack.Namespace+"/"+stack.Name+" is Degraded")
		}
	}
	return r.writeStatus(ctx, stack, oldStatus)
}

func (r *MonitoringStackReconciler) reconcileProvisioningInline(ctx context.Context, stack *v1alpha1.MonitoringStack, settings OperatorSettings, now time.Time) error {
	if r.Catalog == nil {
		return nil
	}
	if r.CacheReady != nil {
		start := time.Now()
		if err := (&CacheReadyChecker{Cache: r.CacheReady, Metrics: r.Metrics}).Wait(ctx); err != nil {
			setCondition(stack, ConditionDiscovery, metav1.ConditionFalse, ReasonDiscoveryUnavailable, "informer cache did not sync or discovery was denied: "+observability.Redact(err.Error()), now)
			stack.Status.Phase = "Degraded"
			setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonDiscoveryUnavailable, "starter dashboard discovery unavailable; stack degraded", now)
			r.emit(stack, corev1.EventTypeWarning, EventStackDegraded, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": discovery unavailable: "+observability.Redact(err.Error()))
			r.Metrics.SetPhase("Degraded", 1)
			r.Metrics.ObserveCacheSync(time.Since(start).Seconds())
			return nil
		}
	}
	reader := r.DiscoveryReader
	if reader == nil {
		reader = r.Client
	}
	snapshot, err := BuildDiscoverySnapshot(ctx, reader)
	if err != nil {
		setCondition(stack, ConditionDiscovery, metav1.ConditionFalse, ReasonDiscoveryUnavailable, "cluster discovery unavailable: "+observability.Redact(err.Error()), now)
		stack.Status.Phase = "Degraded"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonDiscoveryUnavailable, "starter dashboard discovery unavailable; stack degraded", now)
		r.emit(stack, corev1.EventTypeWarning, EventStackDegraded, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": discovery unavailable")
		r.Metrics.SetPhase("Degraded", 1)
		return nil
	}
	r.Metrics.SetCacheSize("nodes", len(snapshot.Nodes))
	r.Metrics.SetCacheSize("namespaces", len(snapshot.Namespaces))
	r.Metrics.SetCacheSize("pods", len(snapshot.Pods))
	setCondition(stack, ConditionDiscovery, metav1.ConditionTrue, ReasonReconciled, fmt.Sprintf("informer cache synced: observed %d nodes, %d namespaces, %d pods", len(snapshot.Nodes), len(snapshot.Namespaces), len(snapshot.Pods)), now)

	catalogDashboards, err := ParseDashboardCatalog(stack.Spec.Dashboards)
	if err != nil {
		setCondition(stack, ConditionGrafanaProvisioning, metav1.ConditionFalse, ReasonCatalogInvalid, "dashboard catalog rejected: "+observability.Redact(err.Error())+"; previous dashboards unchanged", now)
		stack.Status.Phase = "Degraded"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonCatalogInvalid, "invalid dashboard catalog rejected; previous dashboards unchanged", now)
		r.emit(stack, corev1.EventTypeWarning, EventGrafanaProvisioning, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": dashboard catalog rejected: "+observability.Redact(err.Error()))
		r.Metrics.SetPhase("Degraded", 1)
		return nil
	}
	var starters []Dashboard
	if stack.Spec.PrometheusEnabled() {
		// Starter dashboards query Prometheus; when the Prometheus/Mimir slot
		// is disabled they are not emitted so the catalog stays valid.
		starters = StarterDashboards(snapshot)
	}
	dashboards := append([]Dashboard{}, starters...)
	tenantSet := map[string]bool{}
	if tid := strings.TrimSpace(stack.Spec.TenantScope); tid != "" && ValidTenantId(tid) {
		tenantSet[tid] = true
		if stack.Spec.PrometheusEnabled() {
			dashboards = append(dashboards, TenantStarterDashboards(snapshot, tid)...)
		}
	}
	dashboards = append(dashboards, catalogDashboards...)
	for _, d := range catalogDashboards {
		if d.TenantId != "" {
			tenantSet[d.TenantId] = true
		}
	}
	token, caPEM, serr := r.provisioningSecrets(ctx, stack, settings)
	if serr != nil {
		setCondition(stack, ConditionGrafanaProvisioning, metav1.ConditionFalse, ReasonSecretUnavailable, "Grafana provisioning credentials unavailable: "+observability.Redact(serr.Error()), now)
		stack.Status.Phase = "Degraded"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonGrafanaProvisioning, "Grafana provisioning credentials unavailable", now)
		r.emit(stack, corev1.EventTypeWarning, EventGrafanaProvisioning, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": provisioning credentials unavailable")
		r.Metrics.SetPhase("Degraded", 1)
		return nil
	}
	enabledTenantBackends := make([]string, 0, 3)
	if stack.Spec.PrometheusEnabled() {
		enabledTenantBackends = append(enabledTenantBackends, ComponentPrometheus)
	}
	if stack.Spec.LokiEnabled() {
		enabledTenantBackends = append(enabledTenantBackends, ComponentLoki)
	}
	if stack.Spec.TempoEnabled() {
		enabledTenantBackends = append(enabledTenantBackends, ComponentTempo)
	}
	tenantBackends := map[string][]string{}
	for t := range tenantSet {
		tenantBackends[t] = append([]string(nil), enabledTenantBackends...)
	}
	defaultBackends := map[string]string{}
	attachTokens := map[string]string{}
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
		if stack.Spec.PrometheusEnabled() {
			defaultBackends[ComponentPrometheus] = fmt.Sprintf("https://%s.%s.svc.cluster.local:%d", ComponentServiceName(stack.Name, ComponentPrometheus), stack.Namespace, PortBackendTLS)
		}
		if stack.Spec.LokiEnabled() {
			defaultBackends[ComponentLoki] = fmt.Sprintf("https://%s.%s.svc.cluster.local:%d", ComponentServiceName(stack.Name, ComponentLoki), stack.Namespace, PortBackendTLS)
		}
		if stack.Spec.TempoEnabled() {
			defaultBackends[ComponentTempo] = fmt.Sprintf("https://%s.%s.svc.cluster.local:%d", ComponentServiceName(stack.Name, ComponentTempo), stack.Namespace, PortBackendTLS)
		}
	} else {
		if stack.Spec.PrometheusEnabled() && stack.Spec.Prometheus != nil {
			defaultBackends[ComponentPrometheus] = stack.Spec.Prometheus.Endpoint
		}
		if stack.Spec.LokiEnabled() && stack.Spec.Loki != nil {
			defaultBackends[ComponentLoki] = stack.Spec.Loki.Endpoint
		}
		if stack.Spec.TempoEnabled() && stack.Spec.Tempo != nil {
			defaultBackends[ComponentTempo] = stack.Spec.Tempo.Endpoint
		}
		if credSec, cerr := r.secretReader().GetSecret(ctx, stack.Namespace, v1alpha1.MonitoringStackCredentialSecretName); cerr == nil && credSec != nil {
			for _, backend := range []string{ComponentPrometheus, ComponentLoki, ComponentTempo} {
				if key := strings.TrimSpace(string(credSec.Data[backend])); key != "" {
					attachTokens[backend] = key
				}
			}
		}
	}
	datasources := append(DefaultDatasources(stack.Name, stack.Namespace, defaultBackends, caPEM, attachTokens),
		TenantDatasources(stack.Name, stack.Namespace, tenantBackends, token, caPEM)...)
	desired := BuildDesiredCatalog(dashboards, datasources)
	if missing := MissingDatasourceRefs(desired); len(missing) > 0 {
		msg := "dashboard catalog references unprovisioned datasource(s): " + strings.Join(missing, ", ") + "; previous dashboards unchanged"
		setCondition(stack, ConditionGrafanaProvisioning, metav1.ConditionFalse, ReasonCatalogInvalid, msg, now)
		stack.Status.Phase = "Degraded"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonCatalogInvalid, msg, now)
		r.emit(stack, corev1.EventTypeWarning, EventGrafanaProvisioning, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": "+msg)
		r.Metrics.SetPhase("Degraded", 1)
		return nil
	}
	start := time.Now()
	res, rerr := r.Catalog.Reconcile(ctx, stack, desired)
	if rerr != nil {
		setCondition(stack, ConditionGrafanaProvisioning, metav1.ConditionFalse, ReasonGrafanaProvisioning, "Grafana provisioning failed: "+observability.Redact(rerr.Error()), now)
		stack.Status.Phase = "Degraded"
		setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonGrafanaProvisioning, "Grafana provisioning failed; retrying with backoff", now)
		r.emit(stack, corev1.EventTypeWarning, EventGrafanaProvisioning, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": Grafana provisioning failed: "+observability.Redact(rerr.Error()))
		r.Metrics.SetPhase("Degraded", 1)
		return fmt.Errorf("Grafana catalog reconcile: %w", rerr)
	}
	setCondition(stack, ConditionGrafanaProvisioning, metav1.ConditionTrue, ReasonReconciled, fmt.Sprintf("Grafana catalog reconciled: drift=%v applied=%d removed=%d", res.DriftDetected, res.Applied, res.Deleted), now)
	if len(starters) > 0 {
		r.Metrics.ObserveStarterDashboard(time.Since(start).Seconds())
	}
	return nil
}

func (r *MonitoringStackReconciler) provisioningSecrets(ctx context.Context, stack *v1alpha1.MonitoringStack, settings OperatorSettings) (string, []byte, error) {
	reader := r.secretReader()
	tokenSec, err := reader.GetSecret(ctx, stack.Namespace, TenantProxyTokenSecretName(stack.Name))
	if err != nil {
		return "", nil, err
	}
	token := strings.TrimSpace(string(tokenSec.Data[TenantProxyTokenKey]))
	if token == "" {
		return "", nil, fmt.Errorf("tenant proxy token Secret %s is missing the token key", TenantProxyTokenSecretName(stack.Name))
	}
	var caPEM []byte
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
		if caSec, cerr := reader.GetSecret(ctx, stack.Namespace, StackCASecretName(stack.Name)); cerr == nil && caSec != nil {
			caPEM = append([]byte(nil), caSec.Data["ca.crt"]...)
		}
	} else {
		if credSec, cerr := reader.GetSecret(ctx, stack.Namespace, v1alpha1.MonitoringStackCredentialSecretName); cerr == nil && credSec != nil {
			caPEM = append([]byte(nil), credSec.Data["ca.crt"]...)
		}
	}
	return token, caPEM, nil
}

// HandleExternalQueueSaturated sets the ExternalQueueSaturated condition/Event
// after 3 consecutive executor drops.
func (r *MonitoringStackReconciler) HandleExternalQueueSaturated(job ExternalJob, _ int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stack := &v1alpha1.MonitoringStack{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: job.Namespace, Name: job.StackName}, stack); err != nil {
		return
	}
	now := r.clock().Now().UTC()
	oldStatus := *stack.Status.DeepCopy()
	if stack.Status.Phase != "Failed" {
		stack.Status.Phase = "Degraded"
	}
	setCondition(stack, ConditionReady, metav1.ConditionFalse, ReasonExternalQueueSaturated, "external I/O job queue is saturated; job "+job.JobType+" was dropped 3 times and will retry with backoff", now)
	stack.Status.ObservedGeneration = stack.Generation
	r.emit(stack, corev1.EventTypeWarning, EventExternalQueueSaturated, "MonitoringStack "+stack.Namespace+"/"+stack.Name+": external I/O queue saturated for job "+job.JobType)
	_ = r.writeStatus(ctx, stack, oldStatus)
}

func getSecretObject(ctx context.Context, c client.Client, namespace, name string) (*corev1.Secret, error) {
	sec := &corev1.Secret{}
	err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, sec)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get Secret %s/%s: %w", namespace, name, err)
	}
	return sec, nil
}

// applyRestartAnnotation sets the rollout annotation deterministically from
// the generated Secret's rotated-at timestamp. The desired pod template stays
// identical across reconciles until the Secret actually rotates.
func applyRestartAnnotation(stsList []*appsv1.StatefulSet, component, rotatedAt string) {
	if rotatedAt == "" {
		return
	}
	for _, sts := range stsList {
		if sts.Labels[LabelComponent] != component {
			continue
		}
		if sts.Spec.Template.Annotations == nil {
			sts.Spec.Template.Annotations = map[string]string{}
		}
		sts.Spec.Template.Annotations[AnnotationRestartedAt] = rotatedAt
	}
}

func applyRestartAnnotationDeployments(deps []*appsv1.Deployment, component, rotatedAt string) {
	if rotatedAt == "" {
		return
	}
	for _, dep := range deps {
		if dep.Labels[LabelComponent] != component {
			continue
		}
		if dep.Spec.Template.Annotations == nil {
			dep.Spec.Template.Annotations = map[string]string{}
		}
		dep.Spec.Template.Annotations[AnnotationRestartedAt] = rotatedAt
	}
}

// ---------------------------------------------------------------------------
// Apply / prune / ownership guard
// ---------------------------------------------------------------------------

func (r *MonitoringStackReconciler) applyRendered(ctx context.Context, stack *v1alpha1.MonitoringStack, rendered *RenderedStack) error {
	secretCl := r.secretClient()
	for _, s := range rendered.Secrets {
		if err := applyOwnedObjectWith(ctx, secretCl, stack, s); err != nil {
			return err
		}
	}
	var objs []client.Object
	for _, o := range rendered.ServiceAccounts {
		objs = append(objs, o)
	}
	for _, o := range rendered.ConfigMaps {
		objs = append(objs, o)
	}
	for _, o := range rendered.Services {
		objs = append(objs, o)
	}
	for _, o := range rendered.Roles {
		objs = append(objs, o)
	}
	for _, o := range rendered.RoleBindings {
		objs = append(objs, o)
	}
	for _, o := range rendered.StatefulSets {
		objs = append(objs, o)
	}
	for _, o := range rendered.Deployments {
		objs = append(objs, o)
	}
	for _, o := range rendered.PodDisruptionBudgets {
		objs = append(objs, o)
	}
	for _, o := range rendered.NetworkPolicies {
		objs = append(objs, o)
	}
	for _, obj := range objs {
		if err := applyOwnedObjectWith(ctx, r.Client, stack, obj); err != nil {
			return err
		}
	}
	return nil
}

func isOwnedObject(obj client.Object, stackName string) bool {
	labels := obj.GetLabels()
	if labels == nil {
		return false
	}
	return labels[LabelManagedBy] == ManagedByValue && labels[LabelStack] == stackName
}

func applyOwnedObjectWith(ctx context.Context, c client.Client, stack *v1alpha1.MonitoringStack, desired client.Object) error {
	key := client.ObjectKeyFromObject(desired)
	existing := desired.DeepCopyObject().(client.Object)
	if err := c.Get(ctx, key, existing); err != nil {
		if apierrors.IsNotFound(err) {
			if cerr := c.Create(ctx, desired); cerr != nil {
				if apierrors.IsAlreadyExists(cerr) {
					return nil
				}
				return fmt.Errorf("create %T %s: %w", desired, key, cerr)
			}
			return nil
		}
		return fmt.Errorf("get %T %s: %w", desired, key, err)
	}
	if !isOwnedObject(existing, stack.Name) {
		return fmt.Errorf("%w: %T %s/%s", ErrUnownedObject, existing, key.Namespace, key.Name)
	}
	if objectsSemanticallyEqual(desired, existing) {
		return nil
	}
	desired.SetResourceVersion(existing.GetResourceVersion())
	desired.SetUID(existing.GetUID())
	if err := c.Update(ctx, desired); err != nil {
		return fmt.Errorf("update %T %s: %w", desired, key, err)
	}
	return nil
}

func objectsSemanticallyEqual(desired, existing client.Object) bool {
	if !reflect.DeepEqual(desired.GetLabels(), existing.GetLabels()) ||
		!reflect.DeepEqual(desired.GetOwnerReferences(), existing.GetOwnerReferences()) {
		return false
	}
	switch d := desired.(type) {
	case *appsv1.StatefulSet:
		e, ok := existing.(*appsv1.StatefulSet)
		return ok && reflect.DeepEqual(d.Spec, e.Spec)
	case *appsv1.Deployment:
		e, ok := existing.(*appsv1.Deployment)
		return ok && reflect.DeepEqual(d.Spec, e.Spec)
	case *corev1.Service:
		e, ok := existing.(*corev1.Service)
		return ok && reflect.DeepEqual(d.Spec, e.Spec)
	case *corev1.ServiceAccount:
		e, ok := existing.(*corev1.ServiceAccount)
		return ok && reflect.DeepEqual(d.AutomountServiceAccountToken, e.AutomountServiceAccountToken)
	case *corev1.ConfigMap:
		e, ok := existing.(*corev1.ConfigMap)
		return ok && reflect.DeepEqual(d.Data, e.Data) && reflect.DeepEqual(d.BinaryData, e.BinaryData) && reflect.DeepEqual(d.Annotations, e.Annotations)
	case *corev1.Secret:
		e, ok := existing.(*corev1.Secret)
		return ok && reflect.DeepEqual(d.Data, e.Data) && reflect.DeepEqual(d.StringData, e.StringData) && d.Type == e.Type && reflect.DeepEqual(d.Annotations, e.Annotations)
	case *policyv1.PodDisruptionBudget:
		e, ok := existing.(*policyv1.PodDisruptionBudget)
		return ok && reflect.DeepEqual(d.Spec, e.Spec)
	case *networkingv1.NetworkPolicy:
		e, ok := existing.(*networkingv1.NetworkPolicy)
		return ok && reflect.DeepEqual(d.Spec, e.Spec)
	case *rbacv1.Role:
		e, ok := existing.(*rbacv1.Role)
		return ok && reflect.DeepEqual(d.Rules, e.Rules)
	case *rbacv1.RoleBinding:
		e, ok := existing.(*rbacv1.RoleBinding)
		return ok && reflect.DeepEqual(d.RoleRef, e.RoleRef) && reflect.DeepEqual(d.Subjects, e.Subjects)
	}
	return false
}

func (r *MonitoringStackReconciler) pruneStale(ctx context.Context, stack *v1alpha1.MonitoringStack, rendered *RenderedStack) error {
	keep := map[string]map[string]bool{}
	add := func(kind, name string) {
		if keep[kind] == nil {
			keep[kind] = map[string]bool{}
		}
		keep[kind][name] = true
	}
	for _, o := range rendered.StatefulSets {
		add("StatefulSet", o.Name)
	}
	for _, o := range rendered.Deployments {
		add("Deployment", o.Name)
	}
	for _, o := range rendered.Services {
		add("Service", o.Name)
	}
	for _, o := range rendered.ServiceAccounts {
		add("ServiceAccount", o.Name)
	}
	for _, o := range rendered.ConfigMaps {
		add("ConfigMap", o.Name)
	}
	// Alerting ConfigMaps are owned by AlertingManager, not by the renderer;
	// keep them so prune never removes applied rules/routes.
	add("ConfigMap", RulesConfigMapName(stack.Name))
	add("ConfigMap", AlertmanagerConfigMapName(stack.Name))
	for _, o := range rendered.PodDisruptionBudgets {
		add("PodDisruptionBudget", o.Name)
	}
	for _, o := range rendered.NetworkPolicies {
		add("NetworkPolicy", o.Name)
	}
	for _, o := range rendered.Roles {
		add("Role", o.Name)
	}
	for _, o := range rendered.RoleBindings {
		add("RoleBinding", o.Name)
	}
	prune := func(kind string, list client.ObjectList, items func() []client.Object) error {
		// Narrow selector to both ownership markers so unowned objects with a
		// coincidental stack label are never listed or mutated.
		if err := r.Client.List(ctx, list, client.InNamespace(stack.Namespace), client.MatchingLabels{LabelManagedBy: ManagedByValue, LabelStack: stack.Name}); err != nil {
			return fmt.Errorf("list %s for prune: %w", kind, err)
		}
		for _, obj := range items() {
			if keep[kind][obj.GetName()] {
				continue
			}
			if !isOwnedObject(obj, stack.Name) {
				// Defensive: objects missing either marker are left untouched
				// and must never fail the stack.
				continue
			}
			if derr := r.Client.Delete(ctx, obj); derr != nil && !apierrors.IsNotFound(derr) {
				return fmt.Errorf("delete stale %s %s/%s: %w", kind, obj.GetNamespace(), obj.GetName(), derr)
			}
		}
		return nil
	}
	stsList := &appsv1.StatefulSetList{}
	if err := prune("StatefulSet", stsList, func() []client.Object {
		out := make([]client.Object, len(stsList.Items))
		for i := range stsList.Items {
			out[i] = &stsList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	depList := &appsv1.DeploymentList{}
	if err := prune("Deployment", depList, func() []client.Object {
		out := make([]client.Object, len(depList.Items))
		for i := range depList.Items {
			out[i] = &depList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	svcList := &corev1.ServiceList{}
	if err := prune("Service", svcList, func() []client.Object {
		out := make([]client.Object, len(svcList.Items))
		for i := range svcList.Items {
			out[i] = &svcList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	saList := &corev1.ServiceAccountList{}
	if err := prune("ServiceAccount", saList, func() []client.Object {
		out := make([]client.Object, len(saList.Items))
		for i := range saList.Items {
			out[i] = &saList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	cmList := &corev1.ConfigMapList{}
	if err := prune("ConfigMap", cmList, func() []client.Object {
		out := make([]client.Object, len(cmList.Items))
		for i := range cmList.Items {
			out[i] = &cmList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	pdbList := &policyv1.PodDisruptionBudgetList{}
	if err := prune("PodDisruptionBudget", pdbList, func() []client.Object {
		out := make([]client.Object, len(pdbList.Items))
		for i := range pdbList.Items {
			out[i] = &pdbList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	npList := &networkingv1.NetworkPolicyList{}
	if err := prune("NetworkPolicy", npList, func() []client.Object {
		out := make([]client.Object, len(npList.Items))
		for i := range npList.Items {
			out[i] = &npList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	roleList := &rbacv1.RoleList{}
	if err := prune("Role", roleList, func() []client.Object {
		out := make([]client.Object, len(roleList.Items))
		for i := range roleList.Items {
			out[i] = &roleList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	rbList := &rbacv1.RoleBindingList{}
	if err := prune("RoleBinding", rbList, func() []client.Object {
		out := make([]client.Object, len(rbList.Items))
		for i := range rbList.Items {
			out[i] = &rbList.Items[i]
		}
		return out
	}); err != nil {
		return err
	}
	return nil
}

// watchedChildObjects returns the rendered child kinds the controller watches
// via Owns. Secrets are intentionally excluded: the least-privilege manager
// RBAC grants no cluster-wide Secret list/watch, so Secret rotation and
// provisioning results are observed through the bounded resync and direct
// (uncached) Secret reads instead.
func watchedChildObjects() []client.Object {
	return []client.Object{
		&appsv1.StatefulSet{},
		&appsv1.Deployment{},
		&corev1.Service{},
		&corev1.ConfigMap{},
		&policyv1.PodDisruptionBudget{},
		&networkingv1.NetworkPolicy{},
		&rbacv1.Role{},
		&rbacv1.RoleBinding{},
	}
}

// SetupWithManager registers the MonitoringStack controller.
func (r *MonitoringStackReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("monitoring-stack")
	}
	if r.Clock == nil {
		r.Clock = ports.RealClock{}
	}
	if r.Metrics == nil {
		r.Metrics = DefaultMetrics()
	}
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("monitoring-stack")
	}
	b := ctrl.NewControllerManagedBy(mgr).
		Named("monitoring-stack").
		For(&v1alpha1.MonitoringStack{})
	for _, obj := range watchedChildObjects() {
		b = b.Owns(obj)
	}
	return b.WithOptions(crcontroller.Options{RateLimiter: corecontroller.NewRateLimiter()}).
		Complete(r)
}
