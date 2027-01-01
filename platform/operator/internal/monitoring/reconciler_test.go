package monitoring

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

func reconcileReq(stack *v1alpha1.MonitoringStack) ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Namespace: stack.Namespace, Name: stack.Name}}
}

func getStack(t *testing.T, cl client.Client, ns, name string) *v1alpha1.MonitoringStack {
	t.Helper()
	stack := &v1alpha1.MonitoringStack{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, stack); err != nil {
		t.Fatalf("get stack %s/%s: %v", ns, name, err)
	}
	return stack
}

func conditionReason(stack *v1alpha1.MonitoringStack, condType string) (metav1.ConditionStatus, string) {
	for _, c := range stack.Status.Conditions {
		if c.Type == condType {
			return c.Status, c.Reason
		}
	}
	return "", ""
}

func TestReconcileManagedLifecycleAndReady(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-a", "ns-a")
	cl := newFakeClient(stack)
	rec := testRecorder()
	r := newTestReconciler(cl, rec, DefaultOperatorSettings())
	firstRes, err := r.Reconcile(ctx, reconcileReq(stack))
	if err != nil {
		t.Fatalf("initial reconcile: %v", err)
	}
	if firstRes.RequeueAfter != StackResyncInterval {
		t.Fatalf("reconcile must schedule bounded resync %v, got %+v", StackResyncInterval, firstRes)
	}
	got := getStack(t, cl, "ns-a", "stack-a")
	if !hasFinalizer(got.Finalizers, StackFinalizer) {
		t.Fatal("finalizer not added")
	}
	if got.Status.Phase != "Pending" || got.Status.ObservedGeneration != 1 {
		t.Fatalf("initial status wrong: %+v", got.Status)
	}
	if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonPending {
		t.Fatalf("Ready condition wrong: %s %s", status, reason)
	}
	if status, reason := conditionReason(got, "ComponentGrafana"); status != metav1.ConditionFalse || reason != ReasonComponentUnavailable {
		t.Fatalf("ComponentGrafana condition wrong: %s %s", status, reason)
	}
	if status, reason := conditionReason(got, "ComponentTenantProxy"); status != metav1.ConditionFalse || reason != ReasonComponentUnavailable {
		t.Fatalf("ComponentTenantProxy condition wrong: %s %s", status, reason)
	}
	if status, _ := conditionReason(got, ConditionCertificates); status != metav1.ConditionTrue {
		t.Fatalf("Certificates condition wrong: %s", status)
	}
	if status, reason := conditionReason(got, ConditionProxyIngressConfigured); status != metav1.ConditionTrue {
		t.Fatalf("ProxyIngressConfigured condition wrong: %s %s", status, reason)
	}
	// Children deployed: separate StatefulSets for Prometheus/Grafana/Loki/Tempo/Alertmanager.
	stsList := &appsv1.StatefulSetList{}
	if err := cl.List(ctx, stsList, client.InNamespace("ns-a")); err != nil || len(stsList.Items) != 5 {
		t.Fatalf("statefulsets = %d err=%v", len(stsList.Items), err)
	}
	depList := &appsv1.DeploymentList{}
	if err := cl.List(ctx, depList, client.InNamespace("ns-a")); err != nil || len(depList.Items) != 1 {
		t.Fatalf("deployments = %d err=%v", len(depList.Items), err)
	}
	svcList := &corev1.ServiceList{}
	if err := cl.List(ctx, svcList, client.InNamespace("ns-a")); err != nil || len(svcList.Items) != 6 {
		t.Fatalf("services = %d err=%v", len(svcList.Items), err)
	}
	// Credential secrets created with ownership labels and no secret material in status.
	adminSecret := &corev1.Secret{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: GrafanaAdminSecretName("stack-a")}, adminSecret); err != nil {
		t.Fatalf("grafana admin secret missing: %v", err)
	}
	if len(adminSecret.Data[GrafanaAdminPasswordKey]) == 0 || adminSecret.Labels[LabelManagedBy] != ManagedByValue {
		t.Fatal("grafana admin secret wrong")
	}
	tokenSecret := &corev1.Secret{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: TenantProxyTokenSecretName("stack-a")}, tokenSecret); err != nil {
		t.Fatalf("tenant proxy token secret missing: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%+v", got.Status), string(adminSecret.Data[GrafanaAdminPasswordKey])) {
		t.Fatal("secret value leaked into status")
	}
	// Mark children ready -> stack becomes Ready.
	markStackReadyChildren(t, cl, "ns-a")
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	got = getStack(t, cl, "ns-a", "stack-a")
	if got.Status.Phase != "Ready" {
		t.Fatalf("phase = %q, conditions=%+v", got.Status.Phase, got.Status.Conditions)
	}
	if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionTrue || reason != ReasonReconciled {
		t.Fatalf("Ready condition wrong: %s %s", status, reason)
	}
	if got.Status.ReadyReplicas == 0 || !strings.Contains(got.Status.GrafanaEndpoint, "monitoring-stack-stack-a-grafana") ||
		!strings.Contains(got.Status.PrometheusEndpoint, "monitoring-stack-stack-a-prometheus") ||
		got.Status.LokiEndpoint == "" || got.Status.TempoEndpoint == "" {
		t.Fatalf("status endpoints/replicas wrong: %+v", got.Status)
	}
	events := drainEvents(rec)
	if !hasEvent(events, EventStackReady) {
		t.Fatalf("StackReady event missing: %v", events)
	}
	// Idempotent reconcile updates nothing and keeps Ready.
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("third reconcile: %v", err)
	}
	// Grafana admin credential rotation annotates the Grafana StatefulSet restart.
	r.Clock = fixedClock{now: time.Date(2027, 4, 15, 0, 0, 0, 0, time.UTC)}
	oldPassword := string(adminSecret.Data[GrafanaAdminPasswordKey])
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("rotation reconcile: %v", err)
	}
	rotatedSecret := &corev1.Secret{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: GrafanaAdminSecretName("stack-a")}, rotatedSecret); err != nil {
		t.Fatalf("get rotated secret: %v", err)
	}
	if string(rotatedSecret.Data[GrafanaAdminPasswordKey]) == oldPassword {
		t.Fatal("grafana admin password must rotate after 90 days")
	}
	grafanaSTS := &appsv1.StatefulSet{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: ComponentServiceName("stack-a", ComponentGrafana)}, grafanaSTS); err != nil {
		t.Fatalf("get grafana sts: %v", err)
	}
	if grafanaSTS.Spec.Template.Annotations[AnnotationRestartedAt] == "" {
		t.Fatal("grafana StatefulSet should be restarted on admin credential rotation")
	}
	if grafanaSTS.Spec.Template.Annotations[AnnotationRestartedAt] != rotatedSecret.Annotations[AnnotationCredentialRotatedAt] {
		t.Fatal("restart annotation must be derived from the Secret rotated-at timestamp")
	}
	// The annotation is deterministic: a subsequent reconcile with the same
	// Secret state must not update (roll out) the StatefulSet again.
	rvAfterRotation := grafanaSTS.ResourceVersion
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("post-rotation reconcile: %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: ComponentServiceName("stack-a", ComponentGrafana)}, grafanaSTS); err != nil {
		t.Fatalf("re-get grafana sts: %v", err)
	}
	if grafanaSTS.ResourceVersion != rvAfterRotation {
		t.Fatal("restart annotation must be stable across reconciles (unexpected rollout)")
	}
}

func TestReconcileManagedMimirPrerequisite(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-mimir", "ns-a")
	stack.Spec.Prometheus = &v1alpha1.PrometheusComponent{Backend: v1alpha1.PrometheusBackendMimir}
	cl := newFakeClient(stack)
	rec := testRecorder()
	r := newTestReconciler(cl, rec, DefaultOperatorSettings())
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("mimir reconcile: %v", err)
	}
	got := getStack(t, cl, "ns-a", "stack-mimir")
	if got.Status.Phase != "Failed" {
		t.Fatalf("phase = %q", got.Status.Phase)
	}
	if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonMimirObjectStoreMissing {
		t.Fatalf("condition wrong: %s %s", status, reason)
	}
	events := drainEvents(rec)
	if !hasEvent(events, EventStackFailed) {
		t.Fatalf("StackFailed event missing: %v", events)
	}
	stsList := &appsv1.StatefulSetList{}
	_ = cl.List(ctx, stsList, client.InNamespace("ns-a"))
	if len(stsList.Items) != 0 {
		t.Fatalf("mimir prerequisite failure must not deploy workloads, got %d", len(stsList.Items))
	}
	// With object store configured, Mimir slot is rendered.
	settings := DefaultOperatorSettings()
	settings.MimirObjectStore = true
	stack2 := managedStack("stack-mimir", "ns-a")
	stack2.Spec.Prometheus = &v1alpha1.PrometheusComponent{Backend: v1alpha1.PrometheusBackendMimir}
	cl2 := newFakeClient(stack2)
	r2 := newTestReconciler(cl2, testRecorder(), settings)
	if _, err := r2.Reconcile(ctx, reconcileReq(stack2)); err != nil {
		t.Fatalf("mimir configured reconcile: %v", err)
	}
	mimirSTS := &appsv1.StatefulSet{}
	if err := cl2.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: ComponentServiceName("stack-mimir", ComponentPrometheus)}, mimirSTS); err != nil {
		t.Fatalf("mimir statefulset missing: %v", err)
	}
	if *mimirSTS.Spec.Replicas != 3 || !strings.Contains(mimirSTS.Spec.Template.Spec.Containers[0].Image, "mimir") {
		t.Fatalf("mimir slot wrong: replicas=%v image=%s", mimirSTS.Spec.Replicas, mimirSTS.Spec.Template.Spec.Containers[0].Image)
	}
}

func TestReconcileOwnershipGuardRefusesUnownedObject(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-a", "ns-a")
	unowned := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: ComponentServiceName("stack-a", ComponentGrafana), Namespace: "ns-a"},
		Spec:       appsv1.StatefulSetSpec{Replicas: testInt32(9)},
	}
	cl := newFakeClient(stack, unowned)
	rec := testRecorder()
	r := newTestReconciler(cl, rec, DefaultOperatorSettings())
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := getStack(t, cl, "ns-a", "stack-a")
	if got.Status.Phase != "Failed" {
		t.Fatalf("phase = %q", got.Status.Phase)
	}
	if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonOwnershipConflict {
		t.Fatalf("ownership condition wrong: %s %s", status, reason)
	}
	events := drainEvents(rec)
	if !hasEvent(events, EventStackFailed) {
		t.Fatalf("StackFailed event missing: %v", events)
	}
	// Unmarked object must remain untouched.
	check := &appsv1.StatefulSet{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: unowned.Name}, check); err != nil {
		t.Fatalf("get unowned: %v", err)
	}
	if check.Spec.Replicas == nil || *check.Spec.Replicas != 9 || isOwnedObject(check, "stack-a") {
		t.Fatalf("unowned object was modified: %+v", check.Spec)
	}
}

type forbiddenStatusWriter struct{ client.StatusWriter }

func (forbiddenStatusWriter) Update(context.Context, client.Object, ...client.SubResourceUpdateOption) error {
	return apierrors.NewForbidden(schema.GroupResource{Group: "monitoring.platform.io", Resource: "monitoringstacks"}, "stack-a", errors.New("denied"))
}

type forbiddenStatusClient struct{ client.Client }

func (f forbiddenStatusClient) Status() client.StatusWriter {
	return forbiddenStatusWriter{StatusWriter: f.Client.Status()}
}

func TestReconcileForbiddenStatusIsTerminal(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-a", "ns-a")
	base := newFakeClient(stack)
	cl := forbiddenStatusClient{Client: base}
	rec := testRecorder()
	r := newTestReconciler(cl, rec, DefaultOperatorSettings())
	// Status updates fail with Forbidden: reconcile must not retry (nil error)
	// and emits AuthorizationFailed.
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("forbidden status update should be terminal, got error: %v", err)
	}
	events := drainEvents(rec)
	if !hasEvent(events, ReasonAuthorizationFailed) {
		t.Fatalf("AuthorizationFailed event missing: %v", events)
	}
	// Get forbidden is also terminal.
	r2 := newTestReconciler(forbiddenGetClient{Client: base}, testRecorder(), DefaultOperatorSettings())
	if _, err := r2.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("forbidden get should be terminal, got %v", err)
	}
}

type forbiddenGetClient struct{ client.Client }

func (f forbiddenGetClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return apierrors.NewForbidden(schema.GroupResource{Group: "monitoring.platform.io", Resource: "monitoringstacks"}, key.Name, errors.New("denied"))
}

func TestReconcileManagedAlertingPreservation(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-a", "ns-a")
	stack.Spec.AlertingRules = []runtime.RawExtension{{Raw: []byte(ruleJSONValid)}, {Raw: []byte(amJSONValid)}}
	cl := newFakeClient(stack)
	rec := testRecorder()
	r := newTestReconciler(cl, rec, DefaultOperatorSettings())
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("reconcile valid alerting: %v", err)
	}
	rulesCM := &corev1.ConfigMap{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: RulesConfigMapName("stack-a")}, rulesCM); err != nil {
		t.Fatalf("rules ConfigMap missing: %v", err)
	}
	prevRules := rulesCM.Data["tenant-a.yaml"]
	amCM := &corev1.ConfigMap{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: AlertmanagerConfigMapName("stack-a")}, amCM); err != nil {
		t.Fatalf("alertmanager ConfigMap missing: %v", err)
	}
	prevAM := amCM.Data[AlertmanagerConfigDataKey]
	if !strings.Contains(prevRules, "HighErrors") || !strings.Contains(prevAM, `tenantId="tenant-a"`) {
		t.Fatal("initial alerting ConfigMaps wrong")
	}
	// Replace with invalid rule/config: terminal rejection preserving ConfigMaps.
	got := getStack(t, cl, "ns-a", "stack-a")
	invalidRule := `{"ruleId":"r1","tenantId":"tenant-a","spec":{"groups":[{"name":"g","rules":[{"alert":"Bad","expr":"sum(up"}]}]}}`
	got.Spec.AlertingRules = []runtime.RawExtension{{Raw: []byte(invalidRule)}}
	if err := cl.Update(ctx, got); err != nil {
		t.Fatalf("update stack invalid rule: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcileReq(got)); err != nil {
		t.Fatalf("reconcile invalid rule: %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: RulesConfigMapName("stack-a")}, rulesCM); err != nil {
		t.Fatalf("re-get rules: %v", err)
	}
	if rulesCM.Data["tenant-a.yaml"] != prevRules {
		t.Fatal("previous rules ConfigMap must be preserved on invalid rule")
	}
	got = getStack(t, cl, "ns-a", "stack-a")
	if status, reason := conditionReason(got, ConditionAlerting); status != metav1.ConditionFalse || reason != ReasonAlertRuleInvalid {
		t.Fatalf("Alerting condition wrong: %s %s", status, reason)
	}
	events := drainEvents(rec)
	if !hasEvent(events, EventAlertRuleInvalid) || !hasEvent(events, EventAlertRuleApplied) {
		t.Fatalf("alerting events missing: %v", events)
	}
	// Invalid Alertmanager config preserves the previous Alertmanager ConfigMap.
	got.Spec.AlertingRules = []runtime.RawExtension{{Raw: []byte(amJSONInvalid)}}
	if err := cl.Update(ctx, got); err != nil {
		t.Fatalf("update stack invalid am: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcileReq(got)); err != nil {
		t.Fatalf("reconcile invalid am: %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: AlertmanagerConfigMapName("stack-a")}, amCM); err != nil {
		t.Fatalf("re-get am: %v", err)
	}
	if amCM.Data[AlertmanagerConfigDataKey] != prevAM {
		t.Fatal("previous Alertmanager ConfigMap must be preserved on invalid config")
	}
	events = drainEvents(rec)
	if !hasEvent(events, EventAlertmanagerConfigFail) {
		t.Fatalf("AlertmanagerConfigFailed event missing: %v", events)
	}
}

func TestReconcileAttachModes(t *testing.T) {
	ctx := context.Background()
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	creds := attachCredentialSecret("ns-a", caPEM, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l", "tempo": "t"})
	settings := DefaultOperatorSettings()
	settings.AttachGrafanaCIDRs = []string{"10.20.0.0/16"}
	settings.AttachEndpointCIDRs = []string{"10.0.0.0/8"}

	t.Run("valid attach renders proxy only and reaches Ready", func(t *testing.T) {
		stack := attachStackWithURL("stack-attach", "ns-a", srv.URL)
		cl := newFakeClient(stack, creds.DeepCopy())
		rec := testRecorder()
		r := newTestReconciler(cl, rec, settings)
		if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
			t.Fatalf("attach reconcile: %v", err)
		}
		got := getStack(t, cl, "ns-a", "stack-attach")
		if got.Status.Phase != "Ready" {
			t.Fatalf("phase = %q conditions=%+v", got.Status.Phase, got.Status.Conditions)
		}
		if got.Status.PrometheusEndpoint != stack.Spec.Prometheus.Endpoint || got.Status.GrafanaEndpoint != stack.Spec.Grafana.Endpoint {
			t.Fatalf("attach endpoints not copied: %+v", got.Status)
		}
		if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionTrue || reason != ReasonAttachReady {
			t.Fatalf("Ready condition wrong: %s %s", status, reason)
		}
		if status, reason := conditionReason(got, ConditionProxyIngressConfigured); status != metav1.ConditionTrue {
			t.Fatalf("ProxyIngressConfigured wrong: %s %s", status, reason)
		}
		stsList := &appsv1.StatefulSetList{}
		_ = cl.List(ctx, stsList, client.InNamespace("ns-a"))
		if len(stsList.Items) != 0 {
			t.Fatalf("attach must not deploy managed statefulsets, got %d", len(stsList.Items))
		}
		depList := &appsv1.DeploymentList{}
		_ = cl.List(ctx, depList, client.InNamespace("ns-a"))
		if len(depList.Items) != 1 || depList.Items[0].Labels[LabelComponent] != ComponentTenantProxy {
			t.Fatalf("attach must render only proxy deployment: %d", len(depList.Items))
		}
		// Proxy network policy has default-deny plus proxy allow, with ingress from attach CIDR.
		npList := &networkingv1.NetworkPolicyList{}
		_ = cl.List(ctx, npList, client.InNamespace("ns-a"))
		if len(npList.Items) != 2 {
			t.Fatalf("expected 2 network policies in attach mode, got %d", len(npList.Items))
		}
		events := drainEvents(rec)
		if !hasEvent(events, EventAttachmentValidated) {
			t.Fatalf("AttachmentValidated event missing: %v", events)
		}
	})

	t.Run("attach no fallback and terminal condition on missing credentials", func(t *testing.T) {
		stack := attachStackWithURL("stack-attach-bad", "ns-a", srv.URL)
		cl := newFakeClient(stack)
		rec := testRecorder()
		r := newTestReconciler(cl, rec, settings)
		if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
			t.Fatalf("attach invalid reconcile: %v", err)
		}
		got := getStack(t, cl, "ns-a", "stack-attach-bad")
		if got.Status.Phase != "Failed" {
			t.Fatalf("phase = %q", got.Status.Phase)
		}
		if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonSecretUnavailable {
			t.Fatalf("condition wrong: %s %s", status, reason)
		}
		stsList := &appsv1.StatefulSetList{}
		_ = cl.List(ctx, stsList, client.InNamespace("ns-a"))
		if len(stsList.Items) != 0 {
			t.Fatalf("failed attach must not deploy fallback stack, got %d statefulsets", len(stsList.Items))
		}
		events := drainEvents(rec)
		if !hasEvent(events, EventAuthenticationFailed) {
			t.Fatalf("AuthenticationFailed event missing: %v", events)
		}
	})

	t.Run("attach auth rejected terminal", func(t *testing.T) {
		rejectSrv, rejectCA := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
		rejectCreds := attachCredentialSecret("ns-a", rejectCA, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l", "tempo": "t"})
		stack := attachStackWithURL("stack-attach-auth", "ns-a", rejectSrv.URL)
		cl := newFakeClient(stack, rejectCreds)
		r := newTestReconciler(cl, testRecorder(), settings)
		if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
			t.Fatalf("attach auth reconcile: %v", err)
		}
		got := getStack(t, cl, "ns-a", "stack-attach-auth")
		if got.Status.Phase != "Failed" {
			t.Fatalf("phase = %q", got.Status.Phase)
		}
		if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonAuthenticationFailed {
			t.Fatalf("condition wrong: %s %s", status, reason)
		}
	})

	t.Run("proxy ingress unconfigured degrades fail closed", func(t *testing.T) {
		stack := attachStackWithURL("stack-attach-np", "ns-a", srv.URL)
		cl := newFakeClient(stack, creds.DeepCopy())
		r := newTestReconciler(cl, testRecorder(), DefaultOperatorSettings())
		if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
			t.Fatalf("attach unconfigured reconcile: %v", err)
		}
		got := getStack(t, cl, "ns-a", "stack-attach-np")
		if got.Status.Phase != "Degraded" {
			t.Fatalf("phase = %q", got.Status.Phase)
		}
		if status, reason := conditionReason(got, ConditionProxyIngressConfigured); status != metav1.ConditionFalse || reason != ReasonProxyIngressUnconfigured {
			t.Fatalf("proxy ingress condition wrong: %s %s", status, reason)
		}
		if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonProxyIngressUnconfigured {
			t.Fatalf("Ready condition wrong: %s %s", status, reason)
		}
	})
}

func TestReconcileManagedToAttachPrunesChildren(t *testing.T) {
	ctx := context.Background()
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	creds := attachCredentialSecret("ns-a", caPEM, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l", "tempo": "t"})
	settings := DefaultOperatorSettings()
	settings.AttachGrafanaCIDRs = []string{"10.20.0.0/16"}
	settings.AttachEndpointCIDRs = []string{"10.0.0.0/8"}
	stack := managedStack("stack-switch", "ns-a")
	cl := newFakeClient(stack, creds)
	r := newTestReconciler(cl, testRecorder(), settings)
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("managed reconcile: %v", err)
	}
	stsList := &appsv1.StatefulSetList{}
	_ = cl.List(ctx, stsList, client.InNamespace("ns-a"))
	if len(stsList.Items) != 5 {
		t.Fatalf("expected 5 managed statefulsets, got %d", len(stsList.Items))
	}
	got := getStack(t, cl, "ns-a", "stack-switch")
	attachSpec := attachStackWithURL("stack-switch", "ns-a", srv.URL).Spec
	got.Spec = attachSpec
	got.Generation = 2
	if err := cl.Update(ctx, got); err != nil {
		t.Fatalf("switch to attach: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcileReq(got)); err != nil {
		t.Fatalf("attach reconcile after switch: %v", err)
	}
	// All managed StatefulSets/Services/etc are pruned; only proxy children remain.
	_ = cl.List(ctx, stsList, client.InNamespace("ns-a"))
	if len(stsList.Items) != 0 {
		t.Fatalf("managed statefulsets not pruned: %d", len(stsList.Items))
	}
	depList := &appsv1.DeploymentList{}
	_ = cl.List(ctx, depList, client.InNamespace("ns-a"))
	if len(depList.Items) != 1 {
		t.Fatalf("expected only proxy deployment after switch, got %d", len(depList.Items))
	}
	svcList := &corev1.ServiceList{}
	_ = cl.List(ctx, svcList, client.InNamespace("ns-a"))
	if len(svcList.Items) != 1 || svcList.Items[0].Labels[LabelComponent] != ComponentTenantProxy {
		t.Fatalf("expected only proxy service after switch, got %d", len(svcList.Items))
	}
	pdbList := &policyv1.PodDisruptionBudgetList{}
	_ = cl.List(ctx, pdbList, client.InNamespace("ns-a"))
	if len(pdbList.Items) != 1 {
		t.Fatalf("expected only proxy PDB after switch, got %d", len(pdbList.Items))
	}
	saList := &corev1.ServiceAccountList{}
	_ = cl.List(ctx, saList, client.InNamespace("ns-a"))
	if len(saList.Items) != 1 {
		t.Fatalf("expected only proxy SA after switch, got %d", len(saList.Items))
	}
	roleList := &rbacv1.RoleList{}
	_ = cl.List(ctx, roleList, client.InNamespace("ns-a"))
	if len(roleList.Items) != 1 {
		t.Fatalf("expected only proxy Role after switch, got %d", len(roleList.Items))
	}
	rbList := &rbacv1.RoleBindingList{}
	_ = cl.List(ctx, rbList, client.InNamespace("ns-a"))
	if len(rbList.Items) != 2 {
		t.Fatalf("expected 2 proxy RoleBindings after switch, got %d", len(rbList.Items))
	}
	got = getStack(t, cl, "ns-a", "stack-switch")
	if got.Status.Phase != "Ready" || got.Status.ObservedGeneration != 2 {
		t.Fatalf("switched stack status wrong: %+v", got.Status)
	}
}

func TestReconcileAttachExecutorPathAndQueueSaturation(t *testing.T) {
	ctx := context.Background()
	var probes atomic.Int32
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		probes.Add(1)
		w.WriteHeader(200)
	})
	creds := attachCredentialSecret("ns-a", caPEM, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l", "tempo": "t"})
	settings := DefaultOperatorSettings()
	settings.AttachGrafanaCIDRs = []string{"10.20.0.0/16"}
	settings.AttachEndpointCIDRs = []string{"10.0.0.0/8"}
	stack := attachStackWithURL("stack-async", "ns-a", srv.URL)
	cl := newFakeClient(stack, creds)
	rec := testRecorder()
	r := newTestReconciler(cl, rec, settings)
	exec := NewExecutor(ExecutorOptions{Metrics: testMetrics(), Log: testLogger(), OnSaturated: r.HandleExternalQueueSaturated})
	r.Executor = exec
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = exec.Start(runCtx) }()
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("attach reconcile with executor: %v", err)
	}
	got := getStack(t, cl, "ns-a", "stack-async")
	if got.Status.Phase != "Pending" {
		t.Fatalf("expected Pending while attach validation queued, got %q", got.Status.Phase)
	}
	if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonPending {
		t.Fatalf("condition wrong: %s %s", status, reason)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		got = getStack(t, cl, "ns-a", "stack-async")
		if got.Status.Phase == "Ready" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("attach validation job did not update status: phase=%q conditions=%+v", got.Status.Phase, got.Status.Conditions)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Re-reconciling after the validation job completed must keep the current
	// Ready phase stable and must not re-probe external endpoints or flip back
	// to Pending.
	probesAfterReady := probes.Load()
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("second reconcile after Ready: %v", err)
	}
	got = getStack(t, cl, "ns-a", "stack-async")
	if got.Status.Phase != "Ready" {
		t.Fatalf("re-reconcile flapped phase to %q, want Ready", got.Status.Phase)
	}
	if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionTrue || reason != ReasonAttachReady {
		t.Fatalf("Ready condition flipped: %s %s", status, reason)
	}
	if probes.Load() != probesAfterReady {
		t.Fatalf("re-reconcile re-probed external endpoints: %d -> %d", probesAfterReady, probes.Load())
	}
	// Queue saturation handler sets Degraded condition/event.
	r.HandleExternalQueueSaturated(ExternalJob{Namespace: "ns-a", StackName: "stack-async", JobType: JobTypeAttachValidation}, 3)
	got = getStack(t, cl, "ns-a", "stack-async")
	if got.Status.Phase != "Degraded" {
		t.Fatalf("saturation phase = %q", got.Status.Phase)
	}
	if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonExternalQueueSaturated {
		t.Fatalf("saturation condition wrong: %s %s", status, reason)
	}
	events := drainEvents(rec)
	if !hasEvent(events, EventExternalQueueSaturated) {
		t.Fatalf("ExternalQueueSaturated event missing: %v", events)
	}
	cancel()
}

func TestReconcileAttachResyncResubmitsProvisioning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	creds := attachCredentialSecret("ns-a", caPEM, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l", "tempo": "t"})
	settings := DefaultOperatorSettings()
	settings.AttachGrafanaCIDRs = []string{"10.20.0.0/16"}
	settings.AttachEndpointCIDRs = []string{"10.0.0.0/8"}
	stack := attachStackWithURL("stack-resync", "ns-a", srv.URL)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	stack.Status.ObservedGeneration = stack.Generation
	stack.Status.Phase = "Ready"
	stack.Status.Conditions = []v1alpha1.OperatorCondition{
		v1alpha1.NewCondition(ConditionReady, metav1.ConditionTrue, ReasonAttachReady, "attachment validated", now),
	}
	cl := newFakeClient(stack, creds)
	r := newTestReconciler(cl, testRecorder(), settings)
	clock := ports.NewFakeClock(now)
	r.Clock = clock
	fake := newFakeGrafanaClient()
	r.Catalog = &CatalogReconciler{Client: fake, Metrics: testMetrics(), Recorder: testRecorder()}
	r.CacheReady = &fakeCacheSync{synced: true}
	exec := NewExecutor(ExecutorOptions{QueueCapacity: 8, Metrics: testMetrics(), Log: testLogger()})
	r.Executor = exec
	go func() { _ = exec.Start(ctx) }()
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("settled attach reconcile: %v", err)
	}
	if err := exec.WaitIdle(ctx); err != nil {
		t.Fatalf("wait idle after first reconcile: %v", err)
	}
	fake.mu.Lock()
	first := fake.upserts
	fake.mu.Unlock()
	if first == 0 {
		t.Fatal("settled attach reconcile did not submit provisioning job ahead of validation early return")
	}
	got := getStack(t, cl, "ns-a", "stack-resync")
	if got.Status.Phase != "Ready" {
		t.Fatalf("attach phase after drift recheck = %q, want Ready", got.Status.Phase)
	}
	// Simulate external Grafana drift, then advance past the bounded resync
	// interval and confirm provisioning is submitted again even though
	// validation is already settled.
	fake.mu.Lock()
	fake.datasources = map[string]GrafanaDatasource{}
	fake.mu.Unlock()
	clock.Advance(StackResyncInterval + time.Second)
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("resync attach reconcile: %v", err)
	}
	if err := exec.WaitIdle(ctx); err != nil {
		t.Fatalf("wait idle after resync reconcile: %v", err)
	}
	fake.mu.Lock()
	second := fake.upserts
	fake.mu.Unlock()
	if second <= first {
		t.Fatalf("attach resync did not resubmit provisioning job (upserts %d -> %d)", first, second)
	}
}

func TestReconcileManagedPrometheusDisabledCatalogValid(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-noprom", "ns-a")
	disabled := false
	stack.Spec.Prometheus = &v1alpha1.PrometheusComponent{Enabled: &disabled}
	cl := newFakeClient(
		stack,
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "app"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "app"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	r := newTestReconciler(cl, testRecorder(), DefaultOperatorSettings())
	fake := newFakeGrafanaClient()
	r.Catalog = &CatalogReconciler{Client: fake, Metrics: testMetrics(), Recorder: testRecorder()}
	r.CacheReady = &fakeCacheSync{synced: true}
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("initial reconcile: %v", err)
	}
	stsList := &appsv1.StatefulSetList{}
	if err := cl.List(ctx, stsList, client.InNamespace("ns-a")); err != nil {
		t.Fatalf("list statefulsets: %v", err)
	}
	for i := range stsList.Items {
		if stsList.Items[i].Labels[LabelComponent] == ComponentPrometheus {
			t.Fatal("prometheus StatefulSet must not be rendered when prometheus.enabled=false")
		}
	}
	markStackReadyChildren(t, cl, "ns-a")
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("ready reconcile: %v", err)
	}
	got := getStack(t, cl, "ns-a", "stack-noprom")
	if got.Status.Phase != "Ready" {
		t.Fatalf("phase = %q, conditions=%+v", got.Status.Phase, got.Status.Conditions)
	}
	if status, reason := conditionReason(got, ConditionGrafanaProvisioning); status != metav1.ConditionTrue {
		t.Fatalf("GrafanaProvisioning = %s %s", status, reason)
	}
	fake.mu.Lock()
	_, hasPrometheus := fake.datasources["prometheus"]
	_, hasLoki := fake.datasources["loki"]
	_, hasTempo := fake.datasources["tempo"]
	fake.mu.Unlock()
	if hasPrometheus {
		t.Fatal("prometheus datasource must not be provisioned when prometheus.enabled=false")
	}
	if !hasLoki || !hasTempo {
		t.Fatalf("enabled loki/tempo datasources missing: %+v", fake.datasources)
	}
}

func TestReconcileProvisioningSuccessAndFailures(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	newReadyReconciler := func(t *testing.T, stack *v1alpha1.MonitoringStack, extra ...client.Object) (*MonitoringStackReconciler, *fakeGrafanaClient, client.Client) {
		t.Helper()
		objs := append([]client.Object{
			stack,
			&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "app"}},
			&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "app"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app"}},
			&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app"}},
			&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: TenantProxyTokenSecretName(stack.Name), Namespace: stack.Namespace}, Data: map[string][]byte{TenantProxyTokenKey: []byte("proxy-token")}},
			&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: StackCASecretName(stack.Name), Namespace: stack.Namespace}, Data: map[string][]byte{"ca.crt": []byte("CA-CERT")}},
		}, extra...)
		cl := newFakeClient(objs...)
		r := newTestReconciler(cl, testRecorder(), DefaultOperatorSettings())
		fake := newFakeGrafanaClient()
		r.Catalog = &CatalogReconciler{Client: fake, Metrics: testMetrics(), Recorder: testRecorder()}
		r.CacheReady = &fakeCacheSync{synced: true}
		return r, fake, cl
	}
	stack := managedStack("stack-a", "ns-a")
	stack.Spec.TenantScope = "tenant-a"
	stack.Spec.Dashboards = []string{"cluster", `{"dashboardId":"d-tenant-b","title":"Tenant B","hierarchyLevel":"tenant","tenantId":"tenant-b","datasource":"tenant-tenant-b-prometheus"}`}
	_ = stack
	r, fake, _ := newReadyReconciler(t, stack)
	if err := r.reconcileProvisioning(ctx, stack, DefaultOperatorSettings(), now); err != nil {
		t.Fatalf("provisioning success: %v", err)
	}
	if status, _ := conditionReason(stack, ConditionDiscovery); status != metav1.ConditionTrue {
		t.Fatalf("Discovery condition = %s", status)
	}
	if status, _ := conditionReason(stack, ConditionGrafanaProvisioning); status != metav1.ConditionTrue {
		t.Fatalf("GrafanaProvisioning condition = %s", status)
	}
	if len(fake.datasources) != 9 {
		t.Fatalf("expected 3 default + 3 backends x 2 tenants datasources, got %d: %+v", len(fake.datasources), fake.datasources)
	}
	for _, want := range []string{"prometheus", "loki", "tempo"} {
		if _, ok := fake.datasources[want]; !ok {
			t.Fatalf("default starter datasource %q missing: %+v", want, fake.datasources)
		}
	}
	if _, ok := fake.datasources["tenant-tenant-a-prometheus"]; !ok {
		t.Fatal("tenant-a datasource missing")
	}
	if _, ok := fake.datasources["tenant-tenant-b-loki"]; !ok {
		t.Fatal("tenant-b datasource missing")
	}
	if len(fake.dashboards) == 0 || len(fake.dashboards) > 40 {
		t.Fatalf("unexpected dashboard count: %d", len(fake.dashboards))
	}
	if !fake.folders["tenant-tenant-a"] || !fake.folders["tenant-tenant-b"] {
		t.Fatalf("tenant folders not ensured: %+v", fake.folders)
	}

	t.Run("starter dashboards have datasources without tenant scope", func(t *testing.T) {
		stack := managedStack("stack-notenant", "ns-a")
		r2, fake2, _ := newReadyReconciler(t, stack)
		if err := r2.reconcileProvisioning(ctx, stack, DefaultOperatorSettings(), now); err != nil {
			t.Fatalf("provisioning without tenant: %v", err)
		}
		if status, reason := conditionReason(stack, ConditionGrafanaProvisioning); status != metav1.ConditionTrue {
			t.Fatalf("GrafanaProvisioning = %s %s", status, reason)
		}
		if _, ok := fake2.datasources["prometheus"]; !ok {
			t.Fatalf("starter dashboard datasource must be provisioned without tenants: %+v", fake2.datasources)
		}
		snapshot := DiscoverySnapshot{
			Nodes:      []string{"node-a"},
			Namespaces: []string{"app"},
		}
		desired := BuildDesiredCatalog(StarterDashboards(snapshot), DefaultDatasources("stack-notenant", "ns-a", map[string]string{ComponentPrometheus: "https://backend"}, nil, nil))
		if missing := MissingDatasourceRefs(desired); len(missing) > 0 {
			t.Fatalf("starter dashboards reference unprovisioned datasources: %v", missing)
		}
	})

	t.Run("cache sync failure degrades with DiscoveryUnavailable", func(t *testing.T) {
		stack := managedStack("stack-cache", "ns-a")
		r2, fake2, _ := newReadyReconciler(t, stack)
		r2.CacheReady = &fakeCacheSync{synced: false}
		if err := r2.reconcileProvisioning(ctx, stack, DefaultOperatorSettings(), now); err != nil {
			// CacheReady has a 30s default timeout; use a shorter timeout via direct checker? This branch returns nil.
			t.Fatalf("unexpected error: %v", err)
		}
		if status, reason := conditionReason(stack, ConditionDiscovery); status != metav1.ConditionFalse || reason != ReasonDiscoveryUnavailable {
			t.Fatalf("Discovery condition wrong: %s %s", status, reason)
		}
		if stack.Status.Phase != "Degraded" {
			t.Fatalf("phase = %q", stack.Status.Phase)
		}
		if fake2.upserts != 0 {
			t.Fatal("no provisioning when cache unsynced")
		}
	})

	t.Run("discovery read error degrades", func(t *testing.T) {
		stack := managedStack("stack-disc", "ns-a")
		r2, _, _ := newReadyReconciler(t, stack)
		r2.CacheReady = nil
		r2.DiscoveryReader = failingReader{err: errors.New("list pods failed")}
		if err := r2.reconcileProvisioning(ctx, stack, DefaultOperatorSettings(), now); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status, reason := conditionReason(stack, ConditionDiscovery); status != metav1.ConditionFalse || reason != ReasonDiscoveryUnavailable {
			t.Fatalf("Discovery condition wrong: %s %s", status, reason)
		}
	})

	t.Run("invalid catalog rejected preserving previous dashboards", func(t *testing.T) {
		stack := managedStack("stack-cat", "ns-a")
		stack.Spec.Dashboards = []string{`{"bad":"doc"}`}
		r2, fake2, _ := newReadyReconciler(t, stack)
		if err := r2.reconcileProvisioning(ctx, stack, DefaultOperatorSettings(), now); err != nil {
			t.Fatalf("invalid catalog should be terminal without error: %v", err)
		}
		if status, reason := conditionReason(stack, ConditionGrafanaProvisioning); status != metav1.ConditionFalse || reason != ReasonCatalogInvalid {
			t.Fatalf("GrafanaProvisioning condition wrong: %s %s", status, reason)
		}
		if stack.Status.Phase != "Degraded" {
			t.Fatalf("phase = %q", stack.Status.Phase)
		}
		if fake2.upserts != 0 {
			t.Fatal("Grafana must not be called for invalid catalog")
		}
	})

	t.Run("grafana failure returns error and degrades", func(t *testing.T) {
		stack := managedStack("stack-gf", "ns-a")
		r2, fake2, _ := newReadyReconciler(t, stack)
		fake2.listErr = errors.New("grafana down")
		if err := r2.reconcileProvisioning(ctx, stack, DefaultOperatorSettings(), now); err == nil {
			t.Fatal("expected provisioning error")
		}
		if status, reason := conditionReason(stack, ConditionGrafanaProvisioning); status != metav1.ConditionFalse || reason != ReasonGrafanaProvisioning {
			t.Fatalf("GrafanaProvisioning condition wrong: %s %s", status, reason)
		}
		if stack.Status.Phase != "Degraded" {
			t.Fatalf("phase = %q", stack.Status.Phase)
		}
	})

	t.Run("missing provisioning secrets degrades", func(t *testing.T) {
		stack := managedStack("stack-sec", "ns-a")
		cl := newFakeClient(stack, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}})
		r2 := newTestReconciler(cl, testRecorder(), DefaultOperatorSettings())
		fake2 := newFakeGrafanaClient()
		r2.Catalog = &CatalogReconciler{Client: fake2, Metrics: testMetrics()}
		if err := r2.reconcileProvisioning(ctx, stack, DefaultOperatorSettings(), now); err != nil {
			t.Fatalf("missing secret should not return error: %v", err)
		}
		if status, reason := conditionReason(stack, ConditionGrafanaProvisioning); status != metav1.ConditionFalse || reason != ReasonSecretUnavailable {
			t.Fatalf("GrafanaProvisioning condition wrong: %s %s", status, reason)
		}
		if fake2.upserts != 0 {
			t.Fatal("Grafana must not be called without provisioning secrets")
		}
	})

	t.Run("nil catalog is no-op", func(t *testing.T) {
		stack := managedStack("stack-nocat", "ns-a")
		r2 := newTestReconciler(newFakeClient(stack), testRecorder(), DefaultOperatorSettings())
		if err := r2.reconcileProvisioning(ctx, stack, DefaultOperatorSettings(), now); err != nil {
			t.Fatalf("nil catalog should be no-op: %v", err)
		}
	})
}

func TestManagedProvisioningAndHealthSubmittedToExecutor(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-exec", "ns-a")
	stack.Spec.TenantScope = "tenant-a"
	cl := newFakeClient(
		stack,
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "app"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "app"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	r := newTestReconciler(cl, testRecorder(), DefaultOperatorSettings())
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("initial managed reconcile: %v", err)
	}
	markStackReadyChildren(t, cl, "ns-a")
	fake := newFakeGrafanaClient()
	r.Catalog = &CatalogReconciler{Client: fake, Metrics: testMetrics(), Recorder: testRecorder()}
	r.CacheReady = &fakeCacheSync{synced: true}
	exec := NewExecutor(ExecutorOptions{QueueCapacity: 8, Metrics: testMetrics(), Log: testLogger()})
	r.Executor = exec
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("ready reconcile with executor: %v", err)
	}
	// No synchronous Grafana HTTP I/O in the reconcile loop.
	if fake.upserts != 0 {
		t.Fatalf("Grafana provisioning ran synchronously during reconcile: upserts=%d", fake.upserts)
	}
	exec.mu.Lock()
	jobs := append([]ExternalJob{}, exec.queue...)
	exec.mu.Unlock()
	var provJob, healthJob *ExternalJob
	for i := range jobs {
		switch jobs[i].JobType {
		case JobTypeGrafanaProvisioning:
			j := jobs[i]
			provJob = &j
		case JobTypeComponentHealth:
			j := jobs[i]
			healthJob = &j
		}
	}
	if provJob == nil {
		t.Fatalf("expected grafana-provisioning executor job, queue=%+v", jobs)
	}
	if provJob.Key != "ns-a/stack-exec/"+JobTypeGrafanaProvisioning {
		t.Fatalf("provisioning dedup key = %q", provJob.Key)
	}
	if healthJob == nil || healthJob.Key != "ns-a/stack-exec/"+JobTypeComponentHealth {
		t.Fatalf("expected component-health executor job, queue=%+v", jobs)
	}
	if err := provJob.Fn(ctx); err != nil {
		t.Fatalf("run provisioning job: %v", err)
	}
	if fake.upserts == 0 {
		t.Fatal("provisioning job did not reconcile Grafana catalog")
	}
	got := getStack(t, cl, "ns-a", "stack-exec")
	if status, _ := conditionReason(got, ConditionGrafanaProvisioning); status != metav1.ConditionTrue {
		t.Fatalf("GrafanaProvisioning condition after job = %s", status)
	}
	if err := healthJob.Fn(ctx); err != nil {
		t.Fatalf("run component health job: %v", err)
	}
	got = getStack(t, cl, "ns-a", "stack-exec")
	if got.Status.Phase != "Ready" {
		t.Fatalf("phase after health job = %q", got.Status.Phase)
	}
	// Within the resync interval the same generation must not resubmit jobs.
	exec.mu.Lock()
	exec.queue = nil
	exec.mu.Unlock()
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("second ready reconcile: %v", err)
	}
	exec.mu.Lock()
	remaining := len(exec.queue)
	exec.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected no resubmission within resync interval, queued %d jobs", remaining)
	}
}

func TestReconcilePruneSkipsUnownedLabelledObjects(t *testing.T) {
	ctx := context.Background()
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	creds := attachCredentialSecret("ns-a", caPEM, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l", "tempo": "t"})
	settings := DefaultOperatorSettings()
	settings.AttachGrafanaCIDRs = []string{"10.20.0.0/16"}
	settings.AttachEndpointCIDRs = []string{"10.0.0.0/8"}
	stack := managedStack("stack-prune", "ns-a")
	unownedWithStackLabel := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "user-svc", Namespace: "ns-a", Labels: map[string]string{LabelStack: "stack-prune"}},
	}
	unownedWithManagedLabel := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "user-cm", Namespace: "ns-a", Labels: map[string]string{LabelManagedBy: ManagedByValue}},
	}
	cl := newFakeClient(stack, creds, unownedWithStackLabel, unownedWithManagedLabel)
	r := newTestReconciler(cl, testRecorder(), settings)
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("managed reconcile: %v", err)
	}
	got := getStack(t, cl, "ns-a", "stack-prune")
	got.Spec = attachStackWithURL("stack-prune", "ns-a", srv.URL).Spec
	got.Generation = 2
	if err := cl.Update(ctx, got); err != nil {
		t.Fatalf("switch to attach: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcileReq(got)); err != nil {
		t.Fatalf("attach reconcile: %v", err)
	}
	got = getStack(t, cl, "ns-a", "stack-prune")
	if got.Status.Phase == "Failed" {
		t.Fatalf("unowned labelled objects must not fail the stack: %+v", got.Status.Conditions)
	}
	if got.Status.Phase != "Ready" {
		t.Fatalf("phase = %q", got.Status.Phase)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: "user-svc"}, &corev1.Service{}); err != nil {
		t.Fatalf("unowned labelled Service must be left untouched: %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: "user-cm"}, &corev1.ConfigMap{}); err != nil {
		t.Fatalf("unowned labelled ConfigMap must be left untouched: %v", err)
	}
	// Owned managed component Services were still pruned; only the proxy and
	// the user Service remain.
	svcList := &corev1.ServiceList{}
	_ = cl.List(ctx, svcList, client.InNamespace("ns-a"))
	if len(svcList.Items) != 2 {
		t.Fatalf("expected proxy + user service after prune, got %d", len(svcList.Items))
	}
}

func TestReconcileDeletionAndNotFound(t *testing.T) {
	ctx := context.Background()
	cl := newFakeClient()
	r := newTestReconciler(cl, testRecorder(), DefaultOperatorSettings())
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ns-a", Name: "missing"}}); err != nil {
		t.Fatalf("not found reconcile: %v", err)
	}
	// Deletion removes the finalizer when DeletionTimestamp is set.
	stack := managedStack("stack-del", "ns-a")
	stack.Finalizers = []string{StackFinalizer}
	if err := cl.Create(ctx, stack); err != nil {
		t.Fatalf("create stack: %v", err)
	}
	if err := cl.Delete(ctx, stack); err != nil {
		t.Fatalf("delete stack: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
		t.Fatalf("deletion reconcile: %v", err)
	}
	check := &v1alpha1.MonitoringStack{}
	err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: "stack-del"}, check)
	if err == nil && len(check.Finalizers) != 0 {
		t.Fatalf("finalizer not removed: %v", check.Finalizers)
	}
	// Removing a finalizer that is absent on a deleting object is a no-op.
	stack2 := managedStack("stack-del2", "ns-a")
	stack2.Finalizers = []string{"other"}
	if err := cl.Create(ctx, stack2); err != nil {
		t.Fatalf("create stack with other finalizer: %v", err)
	}
	if err := cl.Delete(ctx, stack2); err != nil {
		t.Fatalf("delete stack with other finalizer: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcileReq(stack2)); err != nil {
		t.Fatalf("deleting without matching finalizer: %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ns-a", Name: "missing2"}}); err != nil {
		t.Fatalf("missing reconcile: %v", err)
	}
	// Nil stack validation path is covered by terminalFailed helper.
	bad := managedStack("stack-bad", "ns-a")
	bad.Spec.Mode = "bogus"
	cl2 := newFakeClient(bad)
	rec := testRecorder()
	r2 := newTestReconciler(cl2, rec, DefaultOperatorSettings())
	if _, err := r2.Reconcile(ctx, reconcileReq(bad)); err != nil {
		t.Fatalf("invalid spec reconcile: %v", err)
	}
	got := getStack(t, cl2, "ns-a", "stack-bad")
	if got.Status.Phase != "Failed" {
		t.Fatalf("invalid spec phase = %q", got.Status.Phase)
	}
	if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonValidationFailed {
		t.Fatalf("invalid spec condition wrong: %s %s", status, reason)
	}
}
