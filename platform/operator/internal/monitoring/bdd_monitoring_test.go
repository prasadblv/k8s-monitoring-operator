package monitoring

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Behavior-driven scenarios for US2.1-US2.4 and the Contract 9/security gates
// implemented by U3 MonitoringStackManager.

func TestBDD_US2_1_ManagedStackDeploysSeparateComponents(t *testing.T) {
	t.Run("Given a managed MonitoringStack When reconciled Then Grafana and backends deploy separately and report health", func(t *testing.T) {
		ctx := context.Background()
		stack := managedStack("bdd-stack", "tenant-a")
		cl := newFakeClient(stack)
		rec := testRecorder()
		r := newTestReconciler(cl, rec, DefaultOperatorSettings())
		if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
			t.Fatalf("reconcile failed: %v", err)
		}
		rendered, err := NewStackRenderer(DefaultOperatorSettings()).Render(ctx, stack)
		if err != nil {
			t.Fatalf("render: %v", err)
		}
		// Grafana is a separate StatefulSet/Service/ServiceAccount, never an
		// in-process Grafana binary or a shared workload.
		grafana := findStatefulSet(rendered, ComponentGrafana)
		if grafana == nil || grafana.Name != "monitoring-stack-bdd-stack-grafana" {
			t.Fatalf("Grafana not deployed as separate workload: %+v", grafana)
		}
		if grafana.Spec.Template.Spec.AutomountServiceAccountToken == nil || *grafana.Spec.Template.Spec.AutomountServiceAccountToken {
			t.Fatal("Grafana must not automount a Kubernetes service account token")
		}
		for _, rb := range rendered.RoleBindings {
			for _, s := range rb.Subjects {
				if s.Name == "monitoring-stack-bdd-stack-grafana" {
					t.Fatal("Grafana must receive no Kubernetes RBAC")
				}
			}
		}
		for _, comp := range []string{ComponentPrometheus, ComponentLoki, ComponentTempo, ComponentAlertmanager} {
			if findStatefulSet(rendered, comp) == nil {
				t.Fatalf("%s must be deployed as its own StatefulSet", comp)
			}
		}
		if findDeployment(rendered, ComponentTenantProxy) == nil {
			t.Fatal("TenantQueryProxy deployment missing")
		}
		// Health is reported per component in conditions and becomes Ready.
		got := getStack(t, cl, "tenant-a", "bdd-stack")
		if status, reason := conditionReason(got, ConditionReady); status != metav1.ConditionFalse || reason != ReasonPending {
			t.Fatalf("pending health condition wrong: %s %s", status, reason)
		}
		markStackReadyChildren(t, cl, "tenant-a")
		if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
			t.Fatalf("ready reconcile: %v", err)
		}
		got = getStack(t, cl, "tenant-a", "bdd-stack")
		if got.Status.Phase != "Ready" {
			t.Fatalf("stack should be Ready with healthy components, got %q", got.Status.Phase)
		}
		for _, comp := range []string{ComponentGrafana, ComponentPrometheus, ComponentLoki, ComponentTempo, ComponentAlertmanager, ComponentTenantProxy} {
			if status, reason := conditionReason(got, "Component"+pascalComponent(comp)); status != metav1.ConditionTrue || reason != ReasonComponentReady {
				t.Fatalf("%s component health not reported: %s %s", comp, status, reason)
			}
		}
		if got.Status.GrafanaEndpoint == "" || got.Status.PrometheusEndpoint == "" || got.Status.LokiEndpoint == "" || got.Status.TempoEndpoint == "" {
			t.Fatalf("endpoints missing: %+v", got.Status)
		}
		if !hasEvent(drainEvents(rec), EventStackReady) {
			t.Fatal("StackReady event missing")
		}
	})
}

func TestBDD_US2_2_AttachValidationNoFallback(t *testing.T) {
	t.Run("Given an existing stack When attach validation succeeds Then no duplicate workloads deploy", func(t *testing.T) {
		ctx := context.Background()
		srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
		creds := attachCredentialSecret("tenant-a", caPEM, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l", "tempo": "t"})
		settings := DefaultOperatorSettings()
		settings.AttachGrafanaCIDRs = []string{"10.20.0.0/16"}
		settings.AttachEndpointCIDRs = []string{"10.0.0.0/8"}
		stack := attachStackWithURL("bdd-attach", "tenant-a", srv.URL)
		cl := newFakeClient(stack, creds)
		r := newTestReconciler(cl, testRecorder(), settings)
		if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
			t.Fatalf("attach reconcile: %v", err)
		}
		got := getStack(t, cl, "tenant-a", "bdd-attach")
		if got.Status.Phase != "Ready" {
			t.Fatalf("attach should be Ready, got %q (%+v)", got.Status.Phase, got.Status.Conditions)
		}
		stsList := &appsv1.StatefulSetList{}
		_ = cl.List(ctx, stsList, client.InNamespace("tenant-a"))
		if len(stsList.Items) != 0 {
			t.Fatalf("attach mode deployed duplicate stack components: %d", len(stsList.Items))
		}
		depList := &appsv1.DeploymentList{}
		_ = cl.List(ctx, depList, client.InNamespace("tenant-a"))
		if len(depList.Items) != 1 || depList.Items[0].Labels[LabelComponent] != ComponentTenantProxy {
			t.Fatalf("attach must deploy only TenantQueryProxy, got %d deployments", len(depList.Items))
		}
	})
	t.Run("Given invalid attach credentials When reconciled Then phase is Failed with no fallback stack", func(t *testing.T) {
		ctx := context.Background()
		srv, _ := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) })
		stack := attachStackWithURL("bdd-attach-bad", "tenant-a", srv.URL)
		cl := newFakeClient(stack) // no monitoring-stack-credentials Secret
		rec := testRecorder()
		r := newTestReconciler(cl, rec, DefaultOperatorSettings())
		if _, err := r.Reconcile(ctx, reconcileReq(stack)); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := getStack(t, cl, "tenant-a", "bdd-attach-bad")
		if got.Status.Phase != "Failed" {
			t.Fatalf("invalid attach should be Failed, got %q", got.Status.Phase)
		}
		if status, _ := conditionReason(got, ConditionReady); status != metav1.ConditionFalse {
			t.Fatal("failed attach must not report Ready")
		}
		stsList := &appsv1.StatefulSetList{}
		_ = cl.List(ctx, stsList, client.InNamespace("tenant-a"))
		if len(stsList.Items) != 0 {
			t.Fatal("fallback managed stack must never be deployed on attach failure")
		}
		if !hasEvent(drainEvents(rec), EventAuthenticationFailed) {
			t.Fatal("AuthenticationFailed event missing")
		}
	})
}

func TestBDD_US2_3_DashboardsIsolationAndDrift(t *testing.T) {
	t.Run("Given observed cluster resources When starters are generated Then dashboards cover the hierarchy without over-scoping tenants", func(t *testing.T) {
		cl := newFakeClient(
			&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}},
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-a"}},
			&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "ns-a"}, Spec: corev1.PodSpec{NodeName: "node-1"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc", Namespace: "ns-a"}},
		)
		snap, err := BuildDiscoverySnapshot(context.Background(), cl)
		if err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		starters := StarterDashboards(snap)
		if len(starters) == 0 || len(starters) > 20 {
			t.Fatalf("starter dashboards count = %d", len(starters))
		}
		levels := map[string]bool{}
		for _, d := range starters {
			levels[d.HierarchyLevel] = true
		}
		for _, want := range []string{"node", "cluster", "namespace", "pod", "container", "control-plane", "pipeline-health"} {
			if !levels[want] {
				t.Fatalf("starter dashboard level %q missing", want)
			}
		}
		// Tenant-scoped dashboards are bound to tenant datasource/folder.
		tenantDash := TenantStarterDashboards(snap, "tenant-a")
		if len(tenantDash) == 0 {
			t.Fatal("tenant starter dashboards missing")
		}
		for _, d := range tenantDash {
			if d.Folder != "tenant-tenant-a" || !strings.HasPrefix(d.Datasource, "tenant-tenant-a-") {
				t.Fatalf("tenant dashboard leaked scope: %+v", d)
			}
		}
		// Cross-tenant dashboard datasource references are rejected at validation.
		if _, err := ParseDashboardCatalog([]string{`{"dashboardId":"bad","title":"Bad","hierarchyLevel":"tenant","tenantId":"tenant-a","datasource":"tenant-tenant-b-prometheus"}`}); err == nil {
			t.Fatal("cross-tenant dashboard datasource reference must be rejected")
		}
		// Tenant datasources route through the server-side TenantQueryProxy.
		datasources := TenantDatasources("bdd-stack", "tenant-a", map[string][]string{"tenant-a": {"prometheus"}}, "tok", nil)
		if len(datasources) != 1 || datasources[0].Name != "tenant-tenant-a-prometheus" ||
			datasources[0].URL != "https://monitoring-stack-bdd-stack-tenant-proxy.tenant-a.svc.cluster.local/tenants/tenant-a/prometheus" {
			t.Fatalf("tenant datasource wrong: %+v", datasources)
		}
		if !strings.HasPrefix(datasources[0].SecureJSONData["httpHeaderValue1"], "Bearer ") {
			t.Fatal("tenant datasource must use the per-stack bearer token")
		}
	})
	t.Run("Given a provisioned catalog When Grafana is manually edited Then drift is detected and reconciled", func(t *testing.T) {
		ctx := context.Background()
		stack := managedStack("bdd-stack", "tenant-a")
		client := newFakeGrafanaClient()
		rec := &CatalogReconciler{Client: client, Metrics: testMetrics(), Recorder: testRecorder()}
		desired := DesiredCatalog{
			Datasources: TenantDatasources("bdd-stack", "tenant-a", map[string][]string{"tenant-a": {"prometheus"}}, "tok", nil),
			Dashboards:  []GrafanaDashboard{ToGrafanaDashboard(Dashboard{DashboardId: "d1", UID: "d1", Title: "D1", HierarchyLevel: "cluster", Datasource: "prometheus"})},
		}
		res, err := rec.Reconcile(ctx, stack, desired)
		if err != nil || !res.DriftDetected || res.DriftStatus != "InSync" {
			t.Fatalf("initial provision result wrong: %+v err=%v", res, err)
		}
		// Manual edit changes live state -> drift reported and reconciled.
		edited := client.dashboards["d1"]
		edited.Hash = "manual-edit"
		client.dashboards["d1"] = edited
		res, err = rec.Reconcile(ctx, stack, desired)
		if err != nil || !res.DriftDetected || res.Applied != 1 || res.DriftStatus != "InSync" {
			t.Fatalf("drift reconcile wrong: %+v err=%v", res, err)
		}
	})
}

func TestBDD_US2_4_AlertingRulesAndRouting(t *testing.T) {
	t.Run("Given valid tenant rules and routes When applied Then labels and matchers align and invalid updates preserve prior state", func(t *testing.T) {
		ctx := context.Background()
		stack := managedStack("bdd-stack", "tenant-a")
		cl := newFakeClient(stack)
		manager, _ := newAlertingManager(cl)
		rec := manager.Recorder.(*record.FakeRecorder)
		res, err := manager.Apply(ctx, stack, []runtime.RawExtension{{Raw: []byte(ruleJSONValid)}, {Raw: []byte(amJSONValid)}})
		if err != nil || res.ValidationStatus != "Valid" {
			t.Fatalf("valid apply: %+v err=%v", res, err)
		}
		rulesCM := &corev1.ConfigMap{}
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "tenant-a", Name: RulesConfigMapName("bdd-stack")}, rulesCM); err != nil {
			t.Fatalf("rules cm: %v", err)
		}
		ruleYAML := rulesCM.Data["tenant-a.yaml"]
		if !strings.Contains(ruleYAML, "tenantId: tenant-a") || !strings.Contains(ruleYAML, "managed_by: monitoring-platform-u3") {
			t.Fatalf("rule canonical label missing: %s", ruleYAML)
		}
		amCM := &corev1.ConfigMap{}
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "tenant-a", Name: AlertmanagerConfigMapName("bdd-stack")}, amCM); err != nil {
			t.Fatalf("alertmanager cm: %v", err)
		}
		routeYAML := amCM.Data[AlertmanagerConfigDataKey]
		if !strings.Contains(routeYAML, `tenantId="tenant-a"`) || !strings.Contains(routeYAML, "tenant-tenant-a-ops") || !strings.Contains(routeYAML, "continue: false") {
			t.Fatalf("route matcher/receiver missing: %s", routeYAML)
		}
		// Invalid update is terminal and preserves previous rules.
		prevHash := res.AppliedRuleHash
		invalid := `{"ruleId":"r1","tenantId":"tenant-a","spec":{"groups":[{"name":"g","rules":[{"alert":"Broken","expr":"up =="}]}]}}`
		res2, err := manager.Apply(ctx, stack, []runtime.RawExtension{{Raw: []byte(invalid)}})
		if err != nil || res2.ValidationStatus != "Invalid" || res2.AppliedRuleHash != prevHash {
			t.Fatalf("invalid apply result: %+v err=%v", res2, err)
		}
		rulesAfter := &corev1.ConfigMap{}
		_ = cl.Get(ctx, client.ObjectKey{Namespace: "tenant-a", Name: RulesConfigMapName("bdd-stack")}, rulesAfter)
		if rulesAfter.Data["tenant-a.yaml"] != ruleYAML {
			t.Fatal("invalid rule update modified the active rules")
		}
		if !hasEvent(drainEvents(rec), EventAlertRuleInvalid) {
			t.Fatal("AlertRuleInvalid event missing")
		}
	})
}

func TestBDD_Contract9StatusAPISecurityAndBounds(t *testing.T) {
	t.Run("Given the status API When called without/with denied auth or too many stacks Then it fails closed", func(t *testing.T) {
		okResp := &MonitoringStatusResponse{StackStatus: "Ready", Stacks: []StatusStackEntry{{Name: "s", Mode: "managed", Ready: true}}}
		api := NewStatusAPI(&fakeStatusProvider{resp: okResp}, &fakeStatusAuthorizer{err: ErrStatusUnauthenticated}, testMetrics())
		rec := httptest.NewRecorder()
		api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, StatusAPIPath, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
		}
		api = NewStatusAPI(&fakeStatusProvider{resp: okResp}, &fakeStatusAuthorizer{err: ErrStatusForbidden}, testMetrics())
		rec = httptest.NewRecorder()
		api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, StatusAPIPath, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("forbidden status = %d, want 403", rec.Code)
		}
		api = NewStatusAPI(&fakeStatusProvider{err: ErrTooManyStacks}, &fakeStatusAuthorizer{user: "u"}, testMetrics())
		rec = httptest.NewRecorder()
		api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, StatusAPIPath, nil))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "TooManyStacks") {
			t.Fatalf("too many stacks response = %d %s", rec.Code, rec.Body.String())
		}
		// TLS certificate refuses to serve before a valid certificate is issued.
		certMgr, err := NewStatusCertManager(newFakeClient(), "monitoring-system", nil, false, nil)
		if err != nil {
			t.Fatalf("cert manager: %v", err)
		}
		if _, err := certMgr.GetCertificate(nil); err == nil {
			t.Fatal("status API must refuse plaintext/missing certificate (fail closed)")
		}
		bundle, err := certMgr.Ensure(context.Background())
		if err != nil {
			t.Fatalf("ensure status cert: %v", err)
		}
		for _, san := range []string{"monitoring-stack-manager.monitoring-system.svc", "monitoring-stack-manager.monitoring-system.svc.cluster.local"} {
			found := false
			for _, got := range bundle.DNSNames {
				if got == san {
					found = true
				}
			}
			if !found {
				t.Fatalf("status cert SAN %q missing: %v", san, bundle.DNSNames)
			}
		}
	})
}

func TestBDD_TenantQueryProxyEnforcement(t *testing.T) {
	t.Run("Given a tenant request When path or query targets another tenant Then proxy rejects it", func(t *testing.T) {
		proxy, _, _, _ := newProxyFixture(t, http.StatusOK)
		rec := proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/../tenant-b/api/v1/query?query=up", "Bearer proxy-token", "", "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("forged tenant path = %d, want 400", rec.Code)
		}
		rec = proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query="+url.QueryEscape(`up{tenantId="tenant-b"}`), "Bearer proxy-token", "", "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("cross-tenant query = %d, want 403", rec.Code)
		}
		rec = proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer forged", "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("forged token = %d, want 401", rec.Code)
		}
		rec = proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("valid tenant request = %d, want 200", rec.Code)
		}
	})
}

func TestBDD_SecurityCacheAndSecretBoundaries(t *testing.T) {
	t.Run("Given the metadata-only pod cache transform Then only ObjectMeta, nodeName and phase remain", func(t *testing.T) {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", Labels: map[string]string{"a": "b"}},
			Spec: corev1.PodSpec{
				NodeName:   "node-a",
				Containers: []corev1.Container{{Name: "c", Image: "img", Env: []corev1.EnvVar{{Name: "SECRET", Value: "s"}}}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.1"},
		}
		out, err := PodCacheTransform(pod)
		if err != nil {
			t.Fatalf("transform: %v", err)
		}
		got := out.(*corev1.Pod)
		if got.Name != "p" || got.Spec.NodeName != "node-a" || got.Status.Phase != corev1.PodRunning {
			t.Fatalf("retained fields wrong: %+v", got)
		}
		if len(got.Spec.Containers) != 0 || got.Status.PodIP != "" {
			t.Fatalf("transform retained dropped fields: %+v", got)
		}
	})
	t.Run("Given a rendered managed stack and rotated credentials Then hardening invariants hold and secrets never leak", func(t *testing.T) {
		ctx := context.Background()
		stack := managedStack("bdd-sec", "tenant-a")
		rendered, err := NewStackRenderer(DefaultOperatorSettings()).Render(ctx, stack)
		if err != nil {
			t.Fatalf("render: %v", err)
		}
		for _, sts := range rendered.StatefulSets {
			podSpec := sts.Spec.Template.Spec
			if podSpec.SecurityContext == nil || podSpec.SecurityContext.RunAsNonRoot == nil || !*podSpec.SecurityContext.RunAsNonRoot {
				t.Fatalf("%s pod not non-root", sts.Name)
			}
			c := podSpec.Containers[0]
			if c.SecurityContext == nil || c.SecurityContext.ReadOnlyRootFilesystem == nil || !*c.SecurityContext.ReadOnlyRootFilesystem {
				t.Fatalf("%s root filesystem not read-only", sts.Name)
			}
			if !strings.Contains(c.Image, "@sha256:") {
				t.Fatalf("%s image not pinned by digest: %q", sts.Name, c.Image)
			}
		}
		// Credential rotation changes the Secret and never exposes the value in
		// status/conditions/events.
		now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
		owner := OwnerReferenceFor("bdd-sec", types.UID("uid-bdd"))
		first, rotated, err := EnsureGrafanaAdminSecret("tenant-a", "bdd-sec", nil, now, owner)
		if err != nil || !rotated {
			t.Fatalf("first credential: rotated=%v err=%v", rotated, err)
		}
		password := string(first.Data[GrafanaAdminPasswordKey])
		second, rotated, err := EnsureGrafanaAdminSecret("tenant-a", "bdd-sec", first, now.Add(91*24*time.Hour), owner)
		if err != nil || !rotated || string(second.Data[GrafanaAdminPasswordKey]) == password {
			t.Fatalf("credential rotation failed: rotated=%v err=%v", rotated, err)
		}
		if strings.Contains(second.Annotations["rotated-at"], password) {
			t.Fatal("secret value leaked into annotations")
		}
		// ConfigMap/render code must never include secret material.
		cfg := rendered.ConfigMaps[0].Data
		for _, v := range cfg {
			if strings.Contains(v, password) {
				t.Fatal("secret value leaked into rendered ConfigMap")
			}
		}
	})
}
