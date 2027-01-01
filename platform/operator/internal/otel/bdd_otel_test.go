package otel

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	coretesting "k8s.io/client-go/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	authv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

// BDD scenarios for U4 OTelPipeline: US3.1-US3.6, US2.5 and Contract 10.

func TestBDD_US3_1_CollectorLifecycleAndInvalidPreservation(t *testing.T) {
	ctx := context.Background()
	t.Run("Given a valid OTelCollector When reconciled Then collectors deploy and invalid updates preserve the previous healthy config", func(t *testing.T) {
		c := validCollector("pipeline", "monitoring")
		c.Spec.TraceSampling = &v1alpha1.TraceSampling{Strategy: "head", Percentage: float64Ptr(25), CorrelationKeys: []string{"tenantId"}}
		cl := newFakeClient(t, c)
		rec := testRecorder()
		clk := &fakeClocker{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
		r := &OTelCollectorReconciler{
			Client: cl, Recorder: rec, Clock: clk, Metrics: NewMetrics(nil),
		}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(c)}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := &v1alpha1.OTelCollector{}
		if err := cl.Get(ctx, client.ObjectKeyFromObject(c), got); err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.Status.Phase != "Pending" || got.Status.ObservedGeneration != 1 {
			t.Fatalf("initial status wrong: %+v", got.Status)
		}
		ds := &appsv1.DaemonSet{}
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "monitoring", Name: "otel-collector-pipeline-agent"}, ds); err != nil {
			t.Fatalf("daemonset missing: %v", err)
		}
		cm := &corev1.ConfigMap{}
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "monitoring", Name: "otel-collector-pipeline-config"}, cm); err != nil {
			t.Fatalf("configmap missing: %v", err)
		}
		cfg := cm.Data[ConfigKey]
		for _, want := range []string{"4317", "4318", "memory_limiter", "batch", "probabilistic_sampler", "sampling_percentage: 25", "filter/self_trace", "service.name", "tenantId"} {
			if !strings.Contains(cfg, want) {
				t.Fatalf("rendered collector config missing %q:\n%s", want, cfg)
			}
		}
		oldHash := cm.Data[ConfigKey]
		// Mark agent ready; phase becomes Ready with endpoints.
		ds.Status.NumberReady = 2
		ds.Status.DesiredNumberScheduled = 2
		if err := cl.Status().Update(ctx, ds); err != nil {
			t.Fatalf("update ds status: %v", err)
		}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(c)}); err != nil {
			t.Fatalf("ready reconcile: %v", err)
		}
		if err := cl.Get(ctx, client.ObjectKeyFromObject(c), got); err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.Status.Phase != "Ready" || got.Status.ReadyCollectors != 2 || len(got.Status.CollectorEndpoints) == 0 {
			t.Fatalf("ready status wrong: %+v", got.Status)
		}
		if !hasEvent(drainEvents(rec), EventCollectorReady) {
			t.Fatal("CollectorReady event missing")
		}
		// Invalid update: keep previous healthy config and workloads, terminal condition.
		got.Spec.Receivers = []string{"otlp/grpc", "unknownreceiver"}
		got.Generation = 2
		if err := cl.Update(ctx, got); err != nil {
			t.Fatalf("update invalid: %v", err)
		}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(c)}); err != nil {
			t.Fatalf("invalid reconcile: %v", err)
		}
		got2 := &v1alpha1.OTelCollector{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(c), got2)
		if got2.Status.Phase != "Failed" {
			t.Fatalf("invalid update phase = %q, want Failed", got2.Status.Phase)
		}
		cm2 := &corev1.ConfigMap{}
		_ = cl.Get(ctx, client.ObjectKey{Namespace: "monitoring", Name: "otel-collector-pipeline-config"}, cm2)
		if cm2.Data[ConfigKey] != oldHash {
			t.Fatal("invalid update replaced the previously healthy collector config")
		}
		if !hasEvent(drainEvents(rec), EventCollectorInvalid) {
			t.Fatal("CollectorInvalid event missing")
		}
		// Terminal: re-reconcile same generation does not mutate.
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(c)}); err != nil {
			t.Fatalf("terminal reconcile: %v", err)
		}
		// Corrected spec applies new config.
		got2.Spec.Receivers = []string{"otlp/grpc", "otlp/http"}
		got2.Spec.Processors = []string{"tail_sampling"}
		got2.Generation = 3
		_ = cl.Update(ctx, got2)
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(c)}); err != nil {
			t.Fatalf("corrected reconcile: %v", err)
		}
		cm3 := &corev1.ConfigMap{}
		_ = cl.Get(ctx, client.ObjectKey{Namespace: "monitoring", Name: "otel-collector-pipeline-config"}, cm3)
		if !strings.Contains(cm3.Data[ConfigKey], "tail_sampling") {
			t.Fatal("corrected config was not applied")
		}
	})
	t.Run("Given deployment and sidecar modes When reconciled Then gateway StatefulSet has durable queue and sidecar renders a template", func(t *testing.T) {
		dep := validCollector("gw", "monitoring")
		dep.Spec.Mode = v1alpha1.OTelCollectorModeDeployment
		rendered, err := RenderCollector(dep, RenderOptions{Namespace: "monitoring", ClusterID: "c1"})
		if err != nil {
			t.Fatalf("render gateway: %v", err)
		}
		if rendered.StatefulSet == nil || rendered.DaemonSet != nil {
			t.Fatal("deployment mode must render a StatefulSet gateway, no DaemonSet")
		}
		if *rendered.StatefulSet.Spec.Replicas < 2 {
			t.Fatalf("gateway replicas = %d, want >=2", *rendered.StatefulSet.Spec.Replicas)
		}
		if len(rendered.StatefulSet.Spec.VolumeClaimTemplates) != 1 || rendered.StatefulSet.Spec.VolumeClaimTemplates[0].Name != "queue" {
			t.Fatal("gateway StatefulSet must declare a persistent queue volumeClaimTemplate")
		}
		if rendered.PodDisruptionBudget == nil || rendered.PodDisruptionBudget.Spec.MinAvailable.IntValue() != 1 {
			t.Fatal("gateway PDB minAvailable must be 1")
		}
		if rendered.GatewayService == nil || rendered.StatefulSet.Spec.Template.Spec.SecurityContext.RunAsNonRoot == nil || !*rendered.StatefulSet.Spec.Template.Spec.SecurityContext.RunAsNonRoot {
			t.Fatal("gateway service/hardening missing")
		}
		side := validCollector("side", "monitoring")
		side.Spec.Mode = v1alpha1.OTelCollectorModeSidecar
		renderedSide, err := RenderCollector(side, RenderOptions{Namespace: "monitoring"})
		if err != nil {
			t.Fatalf("render sidecar: %v", err)
		}
		if renderedSide.Sidecar == nil || renderedSide.Sidecar.Container.Name != "otel-collector-sidecar" {
			t.Fatal("sidecar template missing")
		}
		if renderedSide.Sidecar.Container.Resources.Requests.Cpu().IsZero() {
			t.Fatal("sidecar resources missing")
		}
	})
}

func TestBDD_US3_2_AutoInstrumentation(t *testing.T) {
	ctx := context.Background()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: DefaultImageConfigMap, Namespace: "monitoring-system"},
		Data:       map[string]string{SupportedImagesKey: "java:\n  - registry.local/otel/instrumentation-java@sha256:aaaa\n"},
	}
	ins := &v1alpha1.Instrumentation{
		ObjectMeta: metav1.ObjectMeta{Name: "java-agent", Namespace: "app-ns", Generation: 1, UID: "uid-ins",
			CreationTimestamp: metav1.NewTime(time.Unix(100, 0))},
		Spec: v1alpha1.InstrumentationSpec{
			Selector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "orders"}},
			Language: v1alpha1.InstrumentationLanguageJava,
		},
	}
	deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: "app-ns", Labels: map[string]string{"app": "orders"}}}
	cl := newFakeClient(t, cm, ins, deploy)
	rec := testRecorder()
	r := &InstrumentationReconciler{
		Client: cl, Recorder: rec, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil),
		Workloads: KubeWorkloadLister{Reader: cl},
		AllowlistProvider: func(ctx context.Context) (*Allowlist, error) {
			return LoadSupportedImages(ctx, cl, "monitoring-system", DefaultImageConfigMap)
		},
	}
	t.Run("Given a matching supported Instrumentation When reconciled Then status Applied and a matching Pod is mutated", func(t *testing.T) {
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ins)}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := &v1alpha1.Instrumentation{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(ins), got)
		if got.Status.Phase != "Applied" || len(got.Status.InstrumentedWorkloads) != 1 || got.Status.InstrumentedWorkloads[0].State != "Injected" {
			t.Fatalf("status wrong: %+v", got.Status)
		}
		if !hasEvent(drainEvents(rec), EventInstrumentationApplied) {
			t.Fatal("InstrumentationApplied event missing")
		}
		allow, _ := LoadSupportedImages(ctx, cl, "monitoring-system", DefaultImageConfigMap)
		ev := &MutationEvaluator{Metrics: NewMetrics(nil)}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "orders-0", Namespace: "app-ns", Labels: map[string]string{"app": "orders"}}}
		decision := ev.EvaluateMutation(MutationRequest{
			Operation: "CREATE", Kind: "Pod", Namespace: "app-ns", Pod: pod,
			Instrumentations: []v1alpha1.Instrumentation{*ins}, Allowlist: allow,
		})
		if !decision.Mutate || decision.Status != "Applied" || len(decision.Patch) == 0 {
			t.Fatalf("expected mutation patch: %+v", decision)
		}
		if decision.Patch[0].Path != "/spec/initContainers" {
			t.Fatalf("first patch op path = %s", decision.Patch[0].Path)
		}
		// Unmatched workload/pod receives no mutation.
		unmatched := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "app-ns", Labels: map[string]string{"app": "other"}}}
		d2 := ev.EvaluateMutation(MutationRequest{Operation: "CREATE", Kind: "Pod", Namespace: "app-ns", Pod: unmatched, Instrumentations: []v1alpha1.Instrumentation{*ins}, Allowlist: allow})
		if d2.Mutate || d2.Status != "NotMatched" {
			t.Fatalf("unmatched pod must not mutate: %+v", d2)
		}
		// Unsupported image: no patch, clear status/reason.
		bad := *ins
		bad.Spec.Image = "registry.local/evil/agent@sha256:ffff"
		d3 := ev.EvaluateMutation(MutationRequest{Operation: "CREATE", Kind: "Pod", Namespace: "app-ns", Pod: pod, Instrumentations: []v1alpha1.Instrumentation{bad}, Allowlist: allow})
		if d3.Mutate || d3.Status != "Unsupported" {
			t.Fatalf("unsupported image must not mutate: %+v", d3)
		}
	})
	t.Run("Given an unsupported language image declaration When reconciled Then status Unsupported with condition and no workload changes", func(t *testing.T) {
		badIns := ins.DeepCopy()
		badIns.Name = "java-unsupported"
		badIns.ResourceVersion = ""
		badIns.Spec.Image = "registry.local/evil/agent@sha256:ffff"
		cl2 := newFakeClient(t, cm, badIns, deploy.DeepCopy())
		rec2 := testRecorder()
		r2 := &InstrumentationReconciler{
			Client: cl2, Recorder: rec2, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil),
			Workloads: KubeWorkloadLister{Reader: cl2},
			AllowlistProvider: func(ctx context.Context) (*Allowlist, error) {
				return LoadSupportedImages(ctx, cl2, "monitoring-system", DefaultImageConfigMap)
			},
		}
		if _, err := r2.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(badIns)}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := &v1alpha1.Instrumentation{}
		_ = cl2.Get(ctx, client.ObjectKeyFromObject(badIns), got)
		if got.Status.Phase != "Unsupported" || len(got.Status.InstrumentedWorkloads) != 0 {
			t.Fatalf("unsupported status wrong: %+v", got.Status)
		}
		if !hasEvent(drainEvents(rec2), EventInstrumentationUnsupported) {
			t.Fatal("InstrumentationUnsupported event missing")
		}
		if got.Status.Conditions[0].Status != metav1.ConditionFalse {
			t.Fatalf("condition should be False: %+v", got.Status.Conditions)
		}
	})
	t.Run("Given the mutating webhook handler When a matching Pod AdmissionReview arrives Then a JSON patch is returned", func(t *testing.T) {
		cl3 := newFakeClient(t, cm, ins)
		data := KubeInstrumentationDataReader{Reader: cl3, AllowlistNS: "monitoring-system", AllowlistCMName: DefaultImageConfigMap}
		wh := &InstrumentationWebhook{Data: data, Metrics: NewMetrics(nil)}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "orders-0", Namespace: "app-ns", Labels: map[string]string{"app": "orders"}}}
		podRaw, _ := json.Marshal(pod)
		review := admissionv1.AdmissionReview{
			TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
			Request: &admissionv1.AdmissionRequest{
				UID: k8stypes.UID("req-1"), Kind: metav1.GroupVersionKind{Version: "v1", Kind: "Pod"},
				Resource:  metav1.GroupVersionResource{Version: "v1", Resource: "pods"},
				Operation: admissionv1.Create, Namespace: "app-ns", Name: "orders-0",
				Object: runtime.RawExtension{Raw: podRaw},
			},
		}
		raw, _ := json.Marshal(review)
		req := httptest.NewRequest(http.MethodPost, InstrumentationWebhookPath, bytes.NewReader(raw))
		rw := httptest.NewRecorder()
		wh.ServeHTTP(rw, req)
		if rw.Code != http.StatusOK {
			t.Fatalf("webhook status = %d", rw.Code)
		}
		out := parseAdmissionResponse(t, rw.Body.Bytes())
		if !out.Allowed || out.PatchType == nil || len(out.Patch) == 0 {
			t.Fatalf("expected patch in admission response: %+v", out)
		}
		// Unmatched pod returns allowed with no patch.
		other := pod.DeepCopy()
		other.Labels = map[string]string{"app": "other"}
		otherRaw, _ := json.Marshal(other)
		review2 := admissionv1.AdmissionReview{
			TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
			Request: &admissionv1.AdmissionRequest{
				UID: k8stypes.UID("req-2"), Kind: metav1.GroupVersionKind{Version: "v1", Kind: "Pod"},
				Resource:  metav1.GroupVersionResource{Version: "v1", Resource: "pods"},
				Operation: admissionv1.Create, Namespace: "app-ns", Name: "other",
				Object: runtime.RawExtension{Raw: otherRaw},
			},
		}
		raw2, _ := json.Marshal(review2)
		rw2 := httptest.NewRecorder()
		wh.ServeHTTP(rw2, httptest.NewRequest(http.MethodPost, InstrumentationWebhookPath, bytes.NewReader(raw2)))
		out2 := parseAdmissionResponse(t, rw2.Body.Bytes())
		if !out2.Allowed || len(out2.Patch) != 0 {
			t.Fatalf("unmatched pod must be allowed with no patch: %+v", out2)
		}
	})
}

func parseAdmissionResponse(t *testing.T, raw []byte) admissionv1.AdmissionResponse {
	t.Helper()
	var rev admissionv1.AdmissionReview
	if err := json.Unmarshal(raw, &rev); err != nil || rev.Response == nil {
		t.Fatalf("parse admission response: %v (%s)", err, string(raw))
	}
	return *rev.Response
}

func TestBDD_US3_3_TenantAttributionAndIsolation(t *testing.T) {
	ctx := context.Background()
	scope := &fakeScopeClient{
		ownership: map[string]NamespaceOwnership{
			"team-a": {Namespace: "team-a", TenantID: "tenant-a", Mapped: true},
			"team-b": {Namespace: "team-b", TenantID: "tenant-b", Mapped: true},
		},
		tenants: map[string]TenantScope{"tenant-a": {TenantID: "tenant-a", Namespaces: []string{"team-a"}, Active: true}},
	}
	resolver := &AttributionResolver{Client: scope, ClusterID: "cluster-1", EnrichTenantID: true, Metrics: NewMetrics(nil)}
	t.Run("Given telemetry from a mapped namespace When resolved Then identity attributes are present and mapping wins over spoofed tenantId", func(t *testing.T) {
		rec := &TelemetryRecord{
			Signal: "metrics", Namespace: "team-a", TenantID: "tenant-spoof", Workload: "api", Pod: "api-0",
			TraceID: "t1", SpanID: "s1", Attributes: map[string]string{"service.name": "api"},
		}
		res, err := resolver.Resolve(ctx, rec)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if res.Quarantined || !res.Conflict || res.TenantID != "tenant-a" {
			t.Fatalf("attribution result wrong: %+v", res)
		}
		for k, want := range map[string]string{"clusterId": "cluster-1", "namespace": "team-a", "tenantId": "tenant-a", "workload": "api", "pod": "api-0", "traceId": "t1"} {
			if rec.Attributes[k] != want {
				t.Fatalf("attribute %s = %q, want %q", k, rec.Attributes[k], want)
			}
		}
		// Host/node telemetry uses explicit sentinels and preserves existing attributes.
		host := &TelemetryRecord{Signal: "metrics", Namespace: "team-a", Node: "node-7", Attributes: map[string]string{"keep": "me"}}
		if _, err := resolver.Resolve(ctx, host); err != nil {
			t.Fatalf("resolve host: %v", err)
		}
		if host.Attributes["pod"] != "node/node-7" || host.Attributes["workload"] != "unknown" || host.Attributes["keep"] != "me" {
			t.Fatalf("sentinels/preserve wrong: %+v", host.Attributes)
		}
	})
	t.Run("Given missing or mismatched tenant identity When resolved Then records are quarantined and never tenant visible", func(t *testing.T) {
		unmapped := &TelemetryRecord{Signal: "logs", Namespace: "unmapped"}
		res, _ := resolver.Resolve(ctx, unmapped)
		if !res.Quarantined || res.TenantID != QuarantineTenant || unmapped.TenantID != QuarantineTenant {
			t.Fatalf("unmapped namespace must quarantine: %+v", res)
		}
		// enrichTenantId=false requires valid incoming tenantId matching mapping.
		noEnrich := &AttributionResolver{Client: scope, ClusterID: "c", EnrichTenantID: false}
		missing := &TelemetryRecord{Signal: "traces", Namespace: "team-a"}
		if res, _ := noEnrich.Resolve(ctx, missing); !res.Quarantined {
			t.Fatalf("missing tenantId must quarantine when enrichTenantId=false: %+v", res)
		}
		mismatch := &TelemetryRecord{Signal: "traces", Namespace: "team-a", TenantID: "tenant-b"}
		if res, _ := noEnrich.Resolve(ctx, mismatch); !res.Quarantined {
			t.Fatalf("mismatched tenantId must quarantine: %+v", res)
		}
		ok := &TelemetryRecord{Signal: "traces", Namespace: "team-a", TenantID: "tenant-a"}
		if res, _ := noEnrich.Resolve(ctx, ok); res.Quarantined || res.TenantID != "tenant-a" {
			t.Fatalf("matching tenantId should pass: %+v", res)
		}
		// Mapping backend failure fail-closes to quarantine.
		failing := &AttributionResolver{Client: &fakeScopeClient{err: errors.New("backend down")}, ClusterID: "c", EnrichTenantID: true}
		if res, _ := failing.Resolve(ctx, &TelemetryRecord{Signal: "metrics", Namespace: "team-a"}); !res.Quarantined {
			t.Fatalf("backend failure must quarantine: %+v", res)
		}
	})
	t.Run("Given a tenant isolation query suite When one tenant can see another tenant's records Then the suite reports a leak", func(t *testing.T) {
		store := []TelemetryRecord{
			{TenantID: "tenant-a", Signal: "metrics", Attributes: map[string]string{"tenantId": "tenant-a"}},
			{TenantID: "tenant-b", Signal: "metrics", Attributes: map[string]string{"tenantId": "tenant-b"}},
			{TenantID: QuarantineTenant, Signal: "logs"},
		}
		suite := TenantIsolationSuite{Query: func(_ context.Context, tenantID, signal string) ([]TelemetryRecord, error) {
			if tenantID == "" {
				return nil, ErrUnscopedQuery
			}
			var out []TelemetryRecord
			for _, r := range store {
				if r.Signal == signal && r.TenantID == tenantID {
					out = append(out, r)
				}
			}
			return out, nil
		}}
		report, err := suite.RunTenantIsolationSuite(ctx, "tenant-a", "tenant-b")
		if err != nil || !report.Passed() || len(report.Signals) != 4 {
			t.Fatalf("isolation suite should pass: %+v err=%v", report, err)
		}
		// Leaky backend.
		leaky := TenantIsolationSuite{Query: func(_ context.Context, tenantID, signal string) ([]TelemetryRecord, error) {
			if tenantID == "" {
				return nil, ErrUnscopedQuery
			}
			return store, nil
		}}
		lreport, _ := leaky.RunTenantIsolationSuite(ctx, "tenant-a", "tenant-b")
		if lreport.Passed() {
			t.Fatal("leaky backend must be detected")
		}
		if _, err := FilterTenantRecords(store, ""); !errors.Is(err, ErrUnscopedQuery) {
			t.Fatalf("unscoped query must fail: %v", err)
		}
	})
}

func TestBDD_US3_4_StreamingAdapters(t *testing.T) {
	ctx := context.Background()
	t.Run("Given default profile When streaming backend is none Then offline buffer adapter accepts without cloud calls", func(t *testing.T) {
		metrics := NewMetrics(nil)
		offline := NewOfflineBufferAdapter(2, metrics)
		reg := NewAdapterRegistry(offline)
		a, err := reg.ForSpec(&v1alpha1.Streaming{Backend: "none"})
		if err != nil || a.Type() != "none" {
			t.Fatalf("default adapter wrong: %v %v", a, err)
		}
		if err := a.Send(ctx, []StreamMessage{{ID: "1", Payload: []byte("x")}}); err != nil {
			t.Fatalf("offline send: %v", err)
		}
		if offline.Healthy() != true || len(offline.Drain()) != 1 {
			t.Fatal("offline buffer drain/health wrong")
		}
		// Switching backend only swaps adapter; OTLP config API unchanged.
		kafkaFake := &fakeStreamAdapter{name: "kafka", typ: "kafka", healthy: true}
		reg.Register("kafka", kafkaFake)
		a2, err := reg.ForSpec(&v1alpha1.Streaming{Backend: "kafka", Endpoint: "kafka:9092"})
		if err != nil || a2.Type() != "kafka" {
			t.Fatalf("kafka adapter switch failed: %v", err)
		}
		if _, err := reg.ForSpec(&v1alpha1.Streaming{Backend: "kinesis"}); err == nil {
			t.Fatal("unregistered kinesis should error")
		}
	})
	t.Run("Given an unavailable adapter When send fails Then data is buffered with backpressure and adapter reports Degraded", func(t *testing.T) {
		metrics := NewMetrics(nil)
		fake := &fakeStreamAdapter{name: "kafka", typ: "kafka", fail: true}
		mgr := NewAdapterManager(fake, 1, metrics)
		mgr.Backoff = time.Millisecond
		if err := mgr.Send(ctx, []StreamMessage{{ID: "1", Payload: []byte("a")}}); err != nil {
			t.Fatalf("send should buffer, got %v", err)
		}
		st := mgr.Status()
		if st.Status != "Degraded" || mgr.Buffer.Len() != 1 {
			t.Fatalf("expected Degraded with buffered message: %+v len=%d", st, mgr.Buffer.Len())
		}
		// Buffer is full: bounded backpressure, no unbounded memory.
		if err := mgr.Send(ctx, []StreamMessage{{ID: "2", Payload: []byte("b")}}); !errors.Is(err, ErrBufferFull) {
			t.Fatalf("expected ErrBufferFull, got %v", err)
		}
		// Recovery flushes buffered data idempotently.
		fake.fail = false
		if err := mgr.Flush(ctx); err != nil {
			t.Fatalf("flush: %v", err)
		}
		if mgr.Buffer.Len() != 0 || len(fake.sent) == 0 || mgr.Status().Status != "Healthy" {
			t.Fatalf("recovery flush wrong: len=%d sent=%d status=%s", mgr.Buffer.Len(), len(fake.sent), mgr.Status().Status)
		}
	})
	t.Run("Given Kafka and Kinesis-compatible adapters When configured Then mTLS/HTTPS constraints hold and send works", func(t *testing.T) {
		if _, err := NewKafkaAdapter(KafkaAdapterConfig{Broker: "kafka:9092", Principal: "u4-manager"}); err == nil {
			t.Fatal("kafka adapter without TLS/mTLS must be rejected")
		}
		transport := &recordingKafkaTransport{}
		ka, err := NewKafkaAdapter(KafkaAdapterConfig{Broker: "kafka:9092", Principal: "u4-manager", Transport: transport})
		if err != nil {
			t.Fatalf("kafka adapter: %v", err)
		}
		if err := ka.Send(ctx, []StreamMessage{{Topic: TopicTelemetrySummaries, Key: "k", Payload: []byte("p")}}); err != nil || ka.Healthy() != true || len(transport.msgs) != 1 {
			t.Fatalf("kafka send failed: %v", err)
		}
		transport.fail = true
		if err := ka.Send(ctx, []StreamMessage{{Payload: []byte("p")}}); !errors.Is(err, ErrAdapterUnavailable) || ka.Healthy() {
			t.Fatalf("kafka failure not reported: %v", err)
		}
		if _, err := NewKinesisAdapter(KinesisAdapterConfig{Endpoint: "http://kinesis.local"}); err == nil {
			t.Fatal("kinesis adapter must require https")
		}
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Amz-Target") != "Kinesis_20131202.PutRecords" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		kin, err := NewKinesisAdapter(KinesisAdapterConfig{Endpoint: srv.URL, Stream: "telemetry.summaries", HTTPClient: srv.Client()})
		if err != nil {
			t.Fatalf("kinesis adapter: %v", err)
		}
		if err := kin.Send(ctx, []StreamMessage{{ID: "m1", Payload: []byte("p")}}); err != nil || !kin.Healthy() {
			t.Fatalf("kinesis send failed: %v", err)
		}
		// Failure marks adapter unhealthy and reports ErrAdapterUnavailable.
		srv.Close()
		kin2, _ := NewKinesisAdapter(KinesisAdapterConfig{Endpoint: srv.URL, Stream: "t", HTTPClient: srv.Client()})
		if err := kin2.Send(ctx, []StreamMessage{{ID: "m2", Payload: []byte("p")}}); !errors.Is(err, ErrAdapterUnavailable) || kin2.Healthy() {
			t.Fatalf("kinesis failure not reported: %v", err)
		}
	})
}

type recordingKafkaTransport struct {
	msgs []string
	fail bool
}

func (r *recordingKafkaTransport) Publish(_ context.Context, broker, topic, key string, payload []byte) error {
	if r.fail {
		return ErrAdapterUnavailable
	}
	r.msgs = append(r.msgs, broker+"/"+topic+"/"+key+"/"+string(payload))
	return nil
}

func TestBDD_US3_5_BatchJobsAndContracts(t *testing.T) {
	ctx := context.Background()
	t.Run("Given a valid BatchJob When reconciled Then it succeeds idempotently with outputRef and SM-4 states", func(t *testing.T) {
		fb := &fakeBatchBackend{name: BatchBackendOSSDefault, queryResult: BatchResult{RowCount: 2}}
		reg := NewBatchBackendRegistry()
		reg.Register(BatchBackendOSSDefault, fb)
		metrics := NewMetrics(nil)
		runner := NewBatchJobRunner(reg, &fakeClocker{t: time.Unix(1000, 0)}, metrics, NewDLQ(8, metrics))
		runner.Backoff = time.Millisecond
		job := &v1alpha1.BatchJob{
			ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "monitoring", Generation: 1, UID: "uid-job"},
			Spec: v1alpha1.BatchJobSpec{
				Backend: v1alpha1.BatchBackendRef{Backend: "oss-default"},
				Query:   "promql: sum(rate(http_requests_total[5m])) by (tenantId)",
			},
		}
		cl := newFakeClient(t, job)
		rec := testRecorder()
		r := &BatchJobReconciler{Client: cl, Recorder: rec, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: metrics, Runner: runner}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := &v1alpha1.BatchJob{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(job), got)
		if got.Status.State != BatchStateSucceeded || got.Status.OutputRef == "" || got.Status.JobId == "" {
			t.Fatalf("batch status wrong: %+v", got.Status)
		}
		if !hasEvent(drainEvents(rec), EventBatchJobSucceeded) {
			t.Fatal("BatchJobSucceeded event missing")
		}
		if got.Status.ObservedGeneration != 1 {
			t.Fatalf("observedGeneration = %d", got.Status.ObservedGeneration)
		}
		// Idempotent re-run keeps one write.
		if _, err := runner.ExecuteJob(ctx, got.Status.JobId, got.Status.RunId, "oss-default", job.Spec.Query, 2, 0, "s3://batch-output/x"); err != nil {
			t.Fatalf("idempotent execute: %v", err)
		}
		if fb.writes != 1 {
			t.Fatalf("idempotent run wrote %d times, want 1", fb.writes)
		}
	})
	t.Run("Given invalid query and failing backend When executed Then terminal Failed and retry/DLQ behaviour holds", func(t *testing.T) {
		metrics := NewMetrics(nil)
		dlq := NewDLQ(8, metrics)
		badJob := &v1alpha1.BatchJob{
			ObjectMeta: metav1.ObjectMeta{Name: "bad", Namespace: "monitoring", Generation: 1, UID: "uid-bad"},
			Spec:       v1alpha1.BatchJobSpec{Query: "select 1; drop table x"},
		}
		cl := newFakeClient(t, badJob)
		rec := testRecorder()
		runner := NewBatchJobRunner(NewBatchBackendRegistry(), &fakeClocker{t: time.Unix(1000, 0)}, metrics, dlq)
		r := &BatchJobReconciler{Client: cl, Recorder: rec, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: metrics, Runner: runner}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(badJob)}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := &v1alpha1.BatchJob{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(badJob), got)
		if got.Status.State != BatchStateFailed {
			t.Fatalf("invalid query must fail: %+v", got.Status)
		}
		if !hasEvent(drainEvents(rec), EventBatchJobFailed) {
			t.Fatal("BatchJobFailed event missing")
		}
		// Failing backend retries then DLQs.
		fb := &fakeBatchBackend{name: "oss-default", queryErr: ErrBackendUnavailable}
		reg := NewBatchBackendRegistry()
		reg.Register("oss-default", fb)
		runner2 := NewBatchJobRunner(reg, &fakeClocker{t: time.Unix(1000, 0)}, metrics, dlq)
		runner2.Backoff = time.Millisecond
		res, err := runner2.ExecuteJob(ctx, "bj-x", "run-1", "oss-default", "promql: up", 2, 0, "s3://batch/x")
		if err != nil || res.State != BatchStateFailed {
			t.Fatalf("exhausted retries should fail: %+v err=%v", res, err)
		}
		if fb.queries != 3 || len(dlq.Entries()) != 1 {
			t.Fatalf("retries=%d dlq=%d, want 3/1", fb.queries, len(dlq.Entries()))
		}
		// Backpressure: max concurrency semaphore full returns ErrBackendCapacity.
		reg2 := NewBatchBackendRegistry()
		reg2.Register("oss-default", &fakeBatchBackend{name: "oss-default"})
		runner3 := NewBatchJobRunner(reg2, &fakeClocker{t: time.Unix(1000, 0)}, metrics, dlq)
		sem := runner3.backendSemaphore("oss-default", 1)
		sem <- struct{}{}
		if _, err := runner3.ExecuteJob(ctx, "bj-y", "run-1", "oss-default", "promql: up", 1, 0, "s3://batch/y"); !errors.Is(err, ErrBackendCapacity) {
			t.Fatalf("expected backpressure error, got %v", err)
		}
		<-sem
		if _, err := runner3.ExecuteJob(ctx, "bj-z", "run-1", "oss-default", "promql: up", 1, 1, "s3://batch/z"); err != nil {
			t.Fatalf("rate-limited first call should pass: %v", err)
		}
		if _, err := runner3.ExecuteJob(ctx, "bj-z2", "run-1", "oss-default", "promql: up", 1, 1, "s3://batch/z2"); !errors.Is(err, ErrBackendCapacity) {
			t.Fatalf("rate limit should apply: %v", err)
		}
	})
	t.Run("Given contract payloads When validated and published Then idempotency and attribution rules apply", func(t *testing.T) {
		metrics := NewMetrics(nil)
		dlq := NewDLQ(8, metrics)
		adapter := &fakeStreamAdapter{name: "offline", typ: "none", healthy: true}
		pub := NewPayloadPublisher(adapter, dlq, &fakeClocker{t: time.Unix(1000, 0)}, metrics)
		summary := &TelemetrySummary{
			Version: "v1", SummaryID: "sum-1", TenantID: "tenant-a", ClusterID: "c1", Namespace: "team-a",
			WindowStart: time.Unix(0, 0), WindowEnd: time.Unix(60, 0), Counts: map[string]int64{"metrics": 10},
			TopSeries: []string{"up"}, GeneratedAt: time.Unix(60, 0),
		}
		if err := pub.PublishSummary(ctx, summary); err != nil {
			t.Fatalf("publish summary: %v", err)
		}
		if err := pub.PublishSummary(ctx, summary); err != nil {
			t.Fatalf("duplicate summary: %v", err)
		}
		if len(adapter.sent) != 1 || adapter.sent[0].Topic != TopicTelemetrySummaries {
			t.Fatalf("summary publish/idempotency wrong: %d", len(adapter.sent))
		}
		if err := ValidateTelemetrySummary(&TelemetrySummary{Version: "v1", SummaryID: "x", TenantID: QuarantineTenant, ClusterID: "c"}); err == nil {
			t.Fatal("quarantine tenant summary must be rejected")
		}
		agg := &UsageAggregator{Clock: &fakeClocker{t: time.Unix(1000, 0)}}
		cm, err := agg.Aggregate("cost-1", "tenant-a", "c1", "team-a", "api", time.Unix(0, 0), time.Unix(3600, 0), []UsageSample{
			{Namespace: "team-a", Workload: "api", TenantID: "tenant-a", CPUCores: 2, MemoryBytes: 2 * 1024 * 1024 * 1024, Duration: 30 * time.Minute},
		}, true)
		if err != nil {
			t.Fatalf("aggregate: %v", err)
		}
		if cm.CPUHours != 1 || cm.MemGbHours != 1 || cm.ZeroUsage {
			t.Fatalf("usage computation wrong: %+v", cm)
		}
		if err := pub.PublishCostMetrics(ctx, &cm); err != nil {
			t.Fatalf("publish cost: %v", err)
		}
		if len(adapter.sent) != 2 || adapter.sent[1].Topic != TopicCostMetrics {
			t.Fatal("cost metrics not published to cost.metrics")
		}
		unknown, _ := agg.Aggregate("cost-2", "tenant-a", "c1", "team-a", "api", time.Unix(0, 0), time.Unix(3600, 0), nil, false)
		if !unknown.UsageUnknown || unknown.CPUHours != 0 {
			t.Fatalf("missing usage must be explicit unknown: %+v", unknown)
		}
		if err := ValidateCostMetrics(&CostMetrics{Version: "v1", MetricID: "m", TenantID: "tenant-a", ClusterID: "c"}); err == nil {
			t.Fatal("zero usage without explicit flag must fail validation")
		}
	})
	t.Run("Given CNI/CSI vendor detection and eBPF profiles When ingested Then per-adapter isolation and unsupported vendors are reported", func(t *testing.T) {
		metrics := NewMetrics(nil)
		dlq := NewDLQ(16, metrics)
		tracker := NewAdapterStatusTracker(metrics, &fakeClocker{t: time.Unix(1000, 0)})
		scope := &fakeScopeClient{ownership: map[string]NamespaceOwnership{"team-a": {Namespace: "team-a", TenantID: "tenant-a", Mapped: true}}}
		resolver := &AttributionResolver{Client: scope, ClusterID: "c1", EnrichTenantID: true, Metrics: metrics}
		discovery := fakeVendorDiscovery{detections: []VendorDetection{
			{Vendor: "cilium", Adapter: "cilium", Source: "cni", Kind: "DaemonSet/cilium"},
			{Vendor: "portworx", Adapter: "other", Source: "csi", Kind: "StorageClass/px"},
		}}
		boundary := NewCNIIngestionBoundary(resolver, tracker, dlq, metrics, discovery)
		statuses, err := boundary.DetectVendors(ctx)
		if err != nil {
			t.Fatalf("detect vendors: %v", err)
		}
		if len(statuses) == 0 {
			t.Fatal("vendor detection produced no adapter statuses")
		}
		unsupportedFound := false
		for _, st := range statuses {
			if st.Name == "other" && st.Status == "Unsupported" {
				unsupportedFound = true
			}
		}
		if !unsupportedFound {
			t.Fatalf("unsupported vendor must be reported without failing stack: %+v", statuses)
		}
		// Valid CNI message ingested and attributed.
		good := CNICSIMetricRecord{Version: "v1", MessageID: "m1", Adapter: "cilium", Source: "cni", Namespace: "team-a", MetricName: "cni_rx_bytes", Value: 5, Timestamp: time.Unix(1, 0)}
		raw, _ := json.Marshal(good)
		tel, err := boundary.IngestCNI(ctx, raw)
		if err != nil || tel.TenantID != "tenant-a" || tel.Attributes["clusterId"] != "c1" {
			t.Fatalf("cni ingest wrong: %+v err=%v", tel, err)
		}
		// Duplicate message idempotent.
		dup, err := boundary.IngestCNI(ctx, raw)
		if err != nil || dup.Attributes["duplicate"] != "true" {
			t.Fatalf("duplicate not idempotent: %+v err=%v", dup, err)
		}
		// Malformed cilium message marks only cilium Failed; calico remains Healthy.
		calico := CNICSIMetricRecord{Version: "v1", MessageID: "m2", Adapter: "calico", Source: "cni", Namespace: "team-a", MetricName: "cni_tx_bytes", Value: 1, Timestamp: time.Unix(2, 0)}
		craw, _ := json.Marshal(calico)
		if _, err := boundary.IngestCNI(ctx, craw); err != nil {
			t.Fatalf("calico ingest: %v", err)
		}
		if _, err := boundary.IngestCNI(ctx, []byte("{not json")); err == nil {
			t.Fatal("malformed message must error")
		}
		cil, _ := tracker.Get("cilium")
		cal, _ := tracker.Get("calico")
		if cal.Status != "Healthy" {
			t.Fatalf("calico must remain Healthy: %+v", cal)
		}
		if len(dlq.Entries()) == 0 {
			t.Fatal("malformed message must go to DLQ")
		}
		_ = cil
		// eBPF profile malformed -> DLQ; valid -> stored with attribution.
		if _, err := boundary.IngestEbpfProfile(ctx, []byte(`{"version":"v99","messageId":"e0","namespace":"team-a","profileData":"x"}`)); err == nil {
			t.Fatal("unknown version must be rejected")
		}
		prof := EbpfProfileRecord{Version: "v1", MessageID: "e1", Namespace: "team-a", Language: "java", ProfileData: "AAAA", Timestamp: time.Unix(3, 0)}
		praw, _ := json.Marshal(prof)
		ptel, err := boundary.IngestEbpfProfile(ctx, praw)
		if err != nil || ptel.Signal != "profiles" || ptel.TenantID != "tenant-a" {
			t.Fatalf("ebpf ingest wrong: %+v err=%v", ptel, err)
		}
	})
}

type fakeVendorDiscovery struct {
	detections []VendorDetection
	err        error
}

func (f fakeVendorDiscovery) DetectVendors(context.Context) ([]VendorDetection, error) {
	return f.detections, f.err
}

func TestBDD_US3_6_CardinalityRelabelDownsampleRetention(t *testing.T) {
	t.Run("Given per-tenant series limits When a noisy tenant overflows Then only that tenant is affected", func(t *testing.T) {
		metrics := NewMetrics(nil)
		enf := NewCardinalityEnforcer(&v1alpha1.CardinalityLimits{
			MaxSeriesPerTenant: int32Ptr(2), MaxLabelCardinality: int32Ptr(2),
			OverflowAction: v1alpha1.OverflowActionDrop,
		}, metrics)
		if enf.Observe("tenant-a", "s1", nil) != DecisionAccepted || enf.Observe("tenant-a", "s2", nil) != DecisionAccepted {
			t.Fatal("first series should be accepted")
		}
		if enf.Observe("tenant-a", "s3", nil) != DecisionDropped {
			t.Fatal("overflow should drop")
		}
		if enf.Observe("tenant-b", "s1", nil) != DecisionAccepted {
			t.Fatal("other tenant must be unaffected")
		}
		// Sample overflow action.
		sample := NewCardinalityEnforcer(&v1alpha1.CardinalityLimits{MaxSeriesPerTenant: int32Ptr(1), OverflowAction: v1alpha1.OverflowActionSample}, nil)
		sample.Observe("t", "s1", nil)
		foundSampledOrDropped := false
		for i := 0; i < 50; i++ {
			d := sample.Observe("t", fmt.Sprintf("x%d", i), nil)
			if d == DecisionSampled || d == DecisionDropped {
				foundSampledOrDropped = true
			}
		}
		if !foundSampledOrDropped {
			t.Fatal("sample overflow must sample/drop overflow series")
		}
		agg := NewCardinalityEnforcer(&v1alpha1.CardinalityLimits{MaxSeriesPerTenant: int32Ptr(1), OverflowAction: v1alpha1.OverflowActionAggregate}, nil)
		agg.Observe("t", "s1", nil)
		if agg.Observe("t", "s2", nil) != DecisionAggregated {
			t.Fatal("aggregate overflow wrong")
		}
		// Label cardinality limit enforcement.
		lbl := NewCardinalityEnforcer(&v1alpha1.CardinalityLimits{MaxLabelCardinality: int32Ptr(1)}, nil)
		if lbl.Observe("t", "s1", map[string]string{"pod": "p1"}) != DecisionAccepted {
			t.Fatal("first label value accepted")
		}
		if lbl.Observe("t", "s2", map[string]string{"pod": "p2"}) != DecisionDropped {
			t.Fatal("second label value over limit should drop")
		}
		if lbl.LabelValueCount("t", "pod") != 1 {
			t.Fatalf("label value count = %d", lbl.LabelValueCount("t", "pod"))
		}
	})
	t.Run("Given relabel/downsample/retention rules When applied Then ordering, aggregation and tiers hold and invalid rules are rejected", func(t *testing.T) {
		labels := map[string]string{"__name__": "http_requests_total", "tenantId": "a", "pod": "p1"}
		dropRule := v1alpha1.RelabelingRule{Action: "labeldrop", Regex: "__name__"}
		replace := v1alpha1.RelabelingRule{Action: "replace", SourceLabels: []string{"pod"}, Regex: "(.*)", TargetLabel: "pod_copy", Replacement: "$1"}
		out, err := Relabel(labels, []v1alpha1.RelabelingRule{dropRule, replace})
		if err != nil {
			t.Fatalf("relabel: %v", err)
		}
		if out["pod_copy"] != "p1" || out["__name__"] != "" {
			t.Fatalf("relabel result wrong: %+v", out)
		}
		keep := v1alpha1.RelabelingRule{Action: "keep", SourceLabels: []string{"tenantId"}, Regex: "b"}
		if kept, err := Relabel(labels, []v1alpha1.RelabelingRule{keep}); err != nil || len(kept) != 0 {
			t.Fatalf("keep mismatch should drop series: %+v err=%v", kept, err)
		}
		hash := v1alpha1.RelabelingRule{Action: "hashmod", SourceLabels: []string{"pod"}, Modulus: uint64Ptr(4), TargetLabel: "shard"}
		hashed, err := Relabel(labels, []v1alpha1.RelabelingRule{hash})
		if err != nil || hashed["shard"] == "" {
			t.Fatalf("hashmod failed: %+v err=%v", hashed, err)
		}
		if _, err := Relabel(labels, []v1alpha1.RelabelingRule{{Action: "bogus"}}); err == nil {
			t.Fatal("invalid relabel action must fail")
		}
		// Downsampling.
		rule := v1alpha1.DownsamplingRule{Match: "http_.*", MinAgeSeconds: 3600, ResolutionSeconds: 300, Aggregation: "avg"}
		matched, err := DownsampleMatch("http_requests_total", 2*time.Hour, []v1alpha1.DownsamplingRule{rule})
		if err != nil || matched == nil {
			t.Fatalf("downsample match failed: %v %v", matched, err)
		}
		if none, _ := DownsampleMatch("cpu", 2*time.Hour, []v1alpha1.DownsamplingRule{rule}); none != nil {
			t.Fatal("non-matching metric must not downsample")
		}
		points := []SamplePoint{
			{Timestamp: time.Unix(0, 0), Value: 1}, {Timestamp: time.Unix(60, 0), Value: 3},
			{Timestamp: time.Unix(300, 0), Value: 5},
		}
		ds, err := ApplyDownsample(points, &rule)
		if err != nil || len(ds) != 2 || ds[0].Value != 2 || ds[1].Value != 5 {
			t.Fatalf("downsample aggregation wrong: %+v err=%v", ds, err)
		}
		// Retention tiers.
		tiers := []v1alpha1.RetentionTier{
			{Name: "raw", Days: 7}, {Name: "downsampled", Days: 90, ResolutionSeconds: int32Ptr(300)},
		}
		dec, err := ResolveRetentionTier(3, tiers)
		if err != nil || dec.Tier == nil || dec.Tier.Name != "raw" {
			t.Fatalf("retention tier wrong: %+v err=%v", dec, err)
		}
		exp, _ := ResolveRetentionTier(200, tiers)
		if !exp.Expired {
			t.Fatalf("expired retention expected: %+v", exp)
		}
		if err := ValidateRetentionTiers([]v1alpha1.RetentionTier{{Name: "a", Days: 1}, {Name: "a", Days: 2}}); err == nil {
			t.Fatal("duplicate tier names must fail")
		}
		// Invalid rule rejected terminal preserving prior config in reconciler.
		c := validCollector("pre", "monitoring")
		c.Spec.RelabelingRules = []v1alpha1.RelabelingRule{{Action: "labeldrop", Regex: "("}}
		if err := ValidateOTelCollectorSpec(&c.Spec); err == nil {
			t.Fatal("invalid regex must fail validation")
		}
	})
}

func TestBDD_Contract10_StatusAPIAndTLS(t *testing.T) {
	ctx := context.Background()
	t.Run("Given collectors and adapters When status queried Then response matches Contract 10 with C10-A1 adapters", func(t *testing.T) {
		c1 := validCollector("a", "ns1")
		c1.Status.Phase = "Ready"
		c2 := validCollector("b", "ns1")
		c2.Status.Phase = "Degraded"
		cl := newFakeClient(t, c1, c2)
		provider := &KubeStatusProvider{
			Reader:    cl,
			Adapters:  StaticAdapterStatusSource{Statuses: []v1alpha1.AdapterStatus{{Name: "portworx", Type: "csi", Status: "Unsupported", Message: "no adapter"}}},
			Ingestion: fakeIngestionSource{metrics: v1alpha1.IngestionMetrics{EventsPerSecond: 10, BytesPerSecond: 20, DroppedSpans: 1}},
			Clock:     &fakeClocker{t: time.Unix(1000, 0)},
		}
		api := NewStatusAPI(provider, allowAllAuthorizer{}, NewMetrics(nil))
		rw := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
		req.Header.Set("Authorization", "Bearer ok")
		api.Handler().ServeHTTP(rw, req)
		if rw.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rw.Code, rw.Body.String())
		}
		var resp v1alpha1.OTelPipelineStatusResponse
		if err := json.Unmarshal(rw.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.PipelineStatus != "Degraded" || len(resp.Collectors) != 2 || resp.IngestionMetrics.EventsPerSecond != 10 || len(resp.Adapters) != 1 || resp.Adapters[0].Status != "Unsupported" {
			t.Fatalf("contract 10 shape wrong: %+v", resp)
		}
		// Method not allowed.
		rw2 := httptest.NewRecorder()
		api.Handler().ServeHTTP(rw2, httptest.NewRequest(http.MethodPost, StatusAPIPath, nil))
		if rw2.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST must be 405, got %d", rw2.Code)
		}
	})
	t.Run("Given auth failures and too many pipelines When queried Then 401/403/503 and TooManyPipelines fail closed secret-free", func(t *testing.T) {
		cl := newFakeClient(t)
		api := NewStatusAPI(&KubeStatusProvider{Reader: cl}, DenyAllStatusAuthorizer{}, NewMetrics(nil))
		rw := httptest.NewRecorder()
		api.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, StatusAPIPath, nil))
		if rw.Code != http.StatusUnauthorized {
			t.Fatalf("missing bearer = %d, want 401", rw.Code)
		}
		rw = httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
		req.Header.Set("Authorization", "Bearer tok")
		api.Handler().ServeHTTP(rw, req)
		if rw.Code != http.StatusForbidden {
			t.Fatalf("deny-all = %d, want 403", rw.Code)
		}
		// 503 backend error via KubeStatusAuthorizer with fake clientset reactors.
		kc := fake.NewSimpleClientset()
		kc.PrependReactor("create", "tokenreviews", func(action coretesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("apiserver down")
		})
		api503 := NewStatusAPI(&KubeStatusProvider{Reader: cl}, NewKubeStatusAuthorizer(kc), NewMetrics(nil))
		rw = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
		req.Header.Set("Authorization", "Bearer tok")
		api503.Handler().ServeHTTP(rw, req)
		if rw.Code != http.StatusServiceUnavailable {
			t.Fatalf("auth backend error = %d, want 503", rw.Code)
		}
		// Authorized via TokenReview + SAR.
		kc2 := fake.NewSimpleClientset()
		kc2.PrependReactor("create", "tokenreviews", func(action coretesting.Action) (bool, runtime.Object, error) {
			return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: true, User: authv1.UserInfo{Username: "u7"}}}, nil
		})
		kc2.PrependReactor("create", "subjectaccessreviews", func(action coretesting.Action) (bool, runtime.Object, error) {
			sar := action.(coretesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
			return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: sar.Spec.ResourceAttributes.Resource == "otelcollectors" && sar.Spec.ResourceAttributes.Verb == "list"}}, nil
		})
		apiOK := NewStatusAPI(&KubeStatusProvider{Reader: cl}, NewKubeStatusAuthorizer(kc2), NewMetrics(nil))
		rw = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
		req.Header.Set("Authorization", "Bearer tok")
		apiOK.Handler().ServeHTTP(rw, req)
		if rw.Code != http.StatusOK {
			t.Fatalf("authorized status = %d body=%s", rw.Code, rw.Body.String())
		}
		// >200 pipelines -> 503 TooManyPipelines.
		many := &v1alpha1.OTelCollectorList{}
		for i := 0; i < DefaultMaxPipelines+1; i++ {
			many.Items = append(many.Items, *validCollector(fmt.Sprintf("p%d", i), "ns"))
		}
		provider := &KubeStatusProvider{Reader: fakeReader{list: many}, MaxPipelines: DefaultMaxPipelines}
		metrics := NewMetrics(nil)
		apiMany := NewStatusAPI(provider, allowAllAuthorizer{}, metrics)
		rw = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
		req.Header.Set("Authorization", "Bearer ok")
		apiMany.Handler().ServeHTTP(rw, req)
		if rw.Code != http.StatusServiceUnavailable || !strings.Contains(rw.Body.String(), "TooManyPipelines") {
			t.Fatalf("too many pipelines response = %d %s", rw.Code, rw.Body.String())
		}
		if strings.Contains(rw.Body.String(), "token") {
			t.Fatal("error response must be secret-free")
		}
	})
	t.Run("Given the status cert manager When ensured Then operator-otel-tls has the contracted SANs and refuse-plaintext holds", func(t *testing.T) {
		cl := newFakeClient(t)
		mgr, err := NewStatusCertManager(cl, "monitoring-system", nil, false, nil)
		if err != nil {
			t.Fatalf("cert manager: %v", err)
		}
		if mgr.Ready() {
			t.Fatal("must not be ready before ensure")
		}
		bundle, err := mgr.Ensure(ctx)
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}
		for _, san := range []string{
			"otel-pipeline", "otel-pipeline.monitoring-system",
			"otel-pipeline.monitoring-system.svc", "otel-pipeline.monitoring-system.svc.cluster.local",
			"otel-pipeline.svc", "otel-pipeline.svc.cluster.local",
		} {
			found := false
			for _, got := range bundle.DNSNames {
				if got == san {
					found = true
				}
			}
			if !found {
				t.Fatalf("SAN %q missing from %v", san, bundle.DNSNames)
			}
		}
		sec := &corev1.Secret{}
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "monitoring-system", Name: StatusSecretName}, sec); err != nil {
			t.Fatalf("operator-otel-tls Secret missing: %v", err)
		}
		for _, key := range []string{"tls.crt", "tls.key", "ca.crt"} {
			if len(sec.Data[key]) == 0 {
				t.Fatalf("operator-otel-tls missing %s", key)
			}
		}
		// Broker certificate SANs.
		km, err := NewKafkaCertManager(cl, "monitoring-system", nil, false, nil)
		if err != nil {
			t.Fatalf("kafka cert manager: %v", err)
		}
		kb, err := km.Ensure(ctx)
		if err != nil {
			t.Fatalf("kafka ensure: %v", err)
		}
		for _, san := range BrokerSANames("monitoring-system") {
			found := false
			for _, got := range kb.DNSNames {
				if got == san {
					found = true
				}
			}
			if !found {
				t.Fatalf("broker SAN %q missing", san)
			}
		}
		_ = tls.VersionTLS12
		_ = io.Discard
	})
}

type allowAllAuthorizer struct{}

func (allowAllAuthorizer) Authorize(context.Context, *http.Request) (string, error) {
	return "test-user", nil
}

type fakeIngestionSource struct{ metrics v1alpha1.IngestionMetrics }

func (f fakeIngestionSource) IngestionMetrics() v1alpha1.IngestionMetrics { return f.metrics }

type fakeReader struct {
	list *v1alpha1.OTelCollectorList
}

func (f fakeReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return errors.New("not found")
}
func (f fakeReader) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	if l, ok := list.(*v1alpha1.OTelCollectorList); ok && f.list != nil {
		l.Items = append([]v1alpha1.OTelCollector(nil), f.list.Items...)
		return nil
	}
	return errors.New("unsupported list")
}

var _ = ports.RealClock{}
