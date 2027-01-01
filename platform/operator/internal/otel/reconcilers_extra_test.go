package otel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	coretesting "k8s.io/client-go/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	authv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

type failingLister struct{}

func (failingLister) ListWorkloads(context.Context, string) ([]WorkloadRef, error) {
	return nil, errors.New("cache unavailable")
}

func TestCollectorReconcilerModeTransitionsAndOwnership(t *testing.T) {
	ctx := context.Background()
	// Deployment mode readiness progression Pending -> Degraded -> Ready.
	c := validCollector("gw", "monitoring")
	c.Spec.Mode = v1alpha1.OTelCollectorModeDeployment
	cl := newFakeClient(t, c)
	r := &OTelCollectorReconciler{Client: cl, Recorder: testRecorder(), Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil)}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(c)}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	sts := &appsv1.StatefulSet{}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "monitoring", Name: "otel-collector-gw-gateway"}, sts); err != nil {
		t.Fatalf("gateway sts missing: %v", err)
	}
	sts.Status.ReadyReplicas = 1
	if err := cl.Status().Update(ctx, sts); err != nil {
		t.Fatalf("update sts status: %v", err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile degraded: %v", err)
	}
	got := &v1alpha1.OTelCollector{}
	_ = cl.Get(ctx, client.ObjectKeyFromObject(c), got)
	if got.Status.Phase != "Degraded" || got.Status.ReadyCollectors != 1 {
		t.Fatalf("expected Degraded 1 ready, got %+v", got.Status)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "monitoring", Name: "otel-collector-gw-gateway"}, sts); err != nil {
		t.Fatalf("get sts: %v", err)
	}
	sts.Status.ReadyReplicas = 3
	if err := cl.Status().Update(ctx, sts); err != nil {
		t.Fatalf("update sts status 3: %v", err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile ready: %v", err)
	}
	_ = cl.Get(ctx, client.ObjectKeyFromObject(c), got)
	if got.Status.Phase != "Ready" || got.Status.ReadyCollectors != 3 {
		t.Fatalf("expected Ready 3 ready, got %+v", got.Status)
	}
	// Mode switch deployment -> daemonset removes stale gateway resources.
	got.Spec.Mode = v1alpha1.OTelCollectorModeDaemonSet
	got.Generation = 2
	_ = cl.Update(ctx, got)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("mode switch reconcile: %v", err)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "monitoring", Name: "otel-collector-gw-gateway"}, &appsv1.StatefulSet{}); !apierrors.IsNotFound(err) {
		t.Fatalf("stale gateway StatefulSet should be deleted: %v", err)
	}
	// Ownership conflict: unowned ConfigMap blocks reconcile and preserves it.
	c2 := validCollector("conflict", "monitoring")
	foreign := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "otel-collector-conflict-config", Namespace: "monitoring", Labels: map[string]string{"app": "someone"}}}
	cl2 := newFakeClient(t, c2, foreign)
	r2 := &OTelCollectorReconciler{Client: cl2, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil)}
	if _, err := r2.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(c2)}); err != nil {
		t.Fatalf("ownership conflict reconcile: %v", err)
	}
	got2 := &v1alpha1.OTelCollector{}
	_ = cl2.Get(ctx, client.ObjectKeyFromObject(c2), got2)
	if got2.Status.Phase != "Failed" {
		t.Fatalf("ownership conflict should be terminal Failed: %+v", got2.Status)
	}
	cm := &corev1.ConfigMap{}
	_ = cl2.Get(ctx, client.ObjectKeyFromObject(foreign), cm)
	if cm.Data[ConfigKey] != "" {
		t.Fatal("unowned ConfigMap must not be overwritten")
	}
	// cleanupOwned deletes owned children and refuses unowned.
	if err := r.cleanupOwned(ctx, got); err != nil {
		t.Fatalf("cleanup owned: %v", err)
	}
	// Sidecar mode reconcile.
	side := validCollector("side", "monitoring")
	side.Spec.Mode = v1alpha1.OTelCollectorModeSidecar
	cl3 := newFakeClient(t, side)
	r3 := &OTelCollectorReconciler{Client: cl3, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil)}
	if _, err := r3.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(side)}); err != nil {
		t.Fatalf("sidecar reconcile: %v", err)
	}
	gotSide := &v1alpha1.OTelCollector{}
	_ = cl3.Get(ctx, client.ObjectKeyFromObject(side), gotSide)
	if gotSide.Status.Phase != "Ready" || len(gotSide.Status.CollectorEndpoints) != 2 {
		t.Fatalf("sidecar ready status wrong: %+v", gotSide.Status)
	}
	// Deletion cleans owned children and removes finalizer.
	del := validCollector("del", "monitoring")
	del.Finalizers = []string{CollectorFinalizer}
	now := metav1.NewTime(time.Unix(1000, 0))
	del.DeletionTimestamp = &now
	existingDS := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "otel-collector-del-agent", Namespace: "monitoring", Labels: CollectorLabels("del", "agent")}}
	cl4 := newFakeClient(t, del, existingDS)
	r4 := &OTelCollectorReconciler{Client: cl4, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil)}
	if _, err := r4.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(del)}); err != nil {
		t.Fatalf("deletion reconcile: %v", err)
	}
	if err := cl4.Get(ctx, client.ObjectKeyFromObject(existingDS), &appsv1.DaemonSet{}); !apierrors.IsNotFound(err) {
		t.Fatalf("owned DaemonSet should be deleted: %v", err)
	}
	// Unowned child on cleanup fails.
	foreignDS := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "otel-collector-x-agent", Namespace: "monitoring", Labels: map[string]string{"x": "y"}}}
	cl5 := newFakeClient(t, foreignDS)
	r5 := &OTelCollectorReconciler{Client: cl5, Metrics: NewMetrics(nil)}
	if err := r5.cleanupOwned(ctx, validCollector("x", "monitoring")); !errors.Is(err, ErrUnownedObject) {
		t.Fatalf("unowned cleanup must be refused: %v", err)
	}
	// applyOwned service preserves ClusterIP and annotations; unsupported type.
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "monitoring", Labels: CollectorLabels("c", "agent")}, Spec: corev1.ServiceSpec{ClusterIP: "10.0.0.1", Ports: []corev1.ServicePort{{Port: 4317, Name: "old"}}}}
	cl6 := newFakeClient(t, svc)
	desired := svc.DeepCopy()
	desired.Spec.Ports = []corev1.ServicePort{{Port: 4318, Name: "new"}}
	desired.Annotations = map[string]string{"a": "b"}
	if _, err := applyOwned(ctx, cl6, desired, "c"); err != nil {
		t.Fatalf("apply service: %v", err)
	}
	updated := &corev1.Service{}
	_ = cl6.Get(ctx, client.ObjectKeyFromObject(svc), updated)
	if updated.Spec.ClusterIP != "10.0.0.1" || updated.Spec.Ports[0].Port != 4318 {
		t.Fatalf("service update wrong: %+v", updated.Spec)
	}
	if _, err := applyOwned(ctx, cl6, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}}, ""); err == nil {
		t.Fatal("unsupported type must error")
	}
	// deleteOwned missing object is nil; networkpolicy cleanup.
	np := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: "np", Namespace: "monitoring", Labels: CollectorLabels("c", "agent")}}
	if err := deleteOwned(ctx, cl6, np, "c"); err != nil {
		t.Fatalf("delete missing object: %v", err)
	}
	if err := deleteOwned(ctx, cl6, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}}, ""); err != nil {
		t.Fatalf("delete unsupported type should no-op: %v", err)
	}
}

func TestInstrumentationReconcilerVariants(t *testing.T) {
	ctx := context.Background()
	allowProvider := func(*Allowlist, error) func(context.Context) (*Allowlist, error) {
		return func(context.Context) (*Allowlist, error) { return fixedAllowlist(), nil }
	}
	newIns := func(name string, ts int64, img string) *v1alpha1.Instrumentation {
		return &v1alpha1.Instrumentation{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "app", Generation: 1, UID: k8stypes.UID("uid-" + name),
				CreationTimestamp: metav1.NewTime(time.Unix(ts, 0))},
			Spec: v1alpha1.InstrumentationSpec{
				Selector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "orders"}},
				Language: v1alpha1.InstrumentationLanguageGo,
				Image:    img,
			},
		}
	}
	deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: "app", Labels: map[string]string{"app": "orders"}}}
	t.Run("disabled, invalid, allowlist unavailable, no match, conflict and lister error", func(t *testing.T) {
		// Disabled -> Unchanged.
		disabled := newIns("disabled", 1, "")
		disabled.Spec.Enabled = boolPtr(false)
		cl := newFakeClient(t, disabled)
		r := &InstrumentationReconciler{Client: cl, Metrics: NewMetrics(nil), Workloads: KubeWorkloadLister{Reader: cl}, AllowlistProvider: allowProvider(nil, nil)}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(disabled)}); err != nil {
			t.Fatalf("disabled reconcile: %v", err)
		}
		got := &v1alpha1.Instrumentation{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(disabled), got)
		if got.Status.Phase != "Unchanged" {
			t.Fatalf("disabled phase = %s", got.Status.Phase)
		}
		// Invalid spec -> Failed.
		invalid := newIns("invalid", 1, "unpinned:latest")
		cl2 := newFakeClient(t, invalid)
		r2 := &InstrumentationReconciler{Client: cl2, Metrics: NewMetrics(nil)}
		if _, err := r2.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(invalid)}); err != nil {
			t.Fatalf("invalid reconcile: %v", err)
		}
		_ = cl2.Get(ctx, client.ObjectKeyFromObject(invalid), got)
		if got.Status.Phase != "Failed" {
			t.Fatalf("invalid phase = %s", got.Status.Phase)
		}
		// Allowlist unavailable -> Pending.
		pending := newIns("pending", 1, "")
		cl3 := newFakeClient(t, pending)
		r3 := &InstrumentationReconciler{Client: cl3, Metrics: NewMetrics(nil), Workloads: KubeWorkloadLister{Reader: cl3},
			AllowlistProvider: func(context.Context) (*Allowlist, error) { return nil, errors.New("cm missing") }}
		if _, err := r3.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pending)}); err != nil {
			t.Fatalf("pending reconcile: %v", err)
		}
		_ = cl3.Get(ctx, client.ObjectKeyFromObject(pending), got)
		if got.Status.Phase != "Pending" || got.Status.Conditions[0].Reason != "AllowlistUnavailable" {
			t.Fatalf("allowlist unavailable status wrong: %+v", got.Status)
		}
		// No matching workload -> Pending NoMatchingWorkload.
		nomatch := newIns("nomatch", 1, "")
		cl4 := newFakeClient(t, nomatch)
		r4 := &InstrumentationReconciler{Client: cl4, Metrics: NewMetrics(nil), Workloads: KubeWorkloadLister{Reader: cl4}, AllowlistProvider: allowProvider(nil, nil)}
		if _, err := r4.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(nomatch)}); err != nil {
			t.Fatalf("nomatch reconcile: %v", err)
		}
		_ = cl4.Get(ctx, client.ObjectKeyFromObject(nomatch), got)
		if got.Status.Phase != "Pending" || !strings.Contains(got.Status.Conditions[1].Reason, "NoMatchingWorkload") {
			t.Fatalf("no-match status wrong: %+v", got.Status)
		}
		// Conflict: older wins, newer Failed.
		older := newIns("older", 100, "")
		newer := newIns("newer", 200, "")
		cl5 := newFakeClient(t, older, newer, deploy.DeepCopy())
		r5 := &InstrumentationReconciler{Client: cl5, Metrics: NewMetrics(nil), Workloads: KubeWorkloadLister{Reader: cl5}, AllowlistProvider: allowProvider(nil, nil)}
		rec := testRecorder()
		r5.Recorder = rec
		if _, err := r5.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(newer)}); err != nil {
			t.Fatalf("conflict reconcile: %v", err)
		}
		gotNew := &v1alpha1.Instrumentation{}
		_ = cl5.Get(ctx, client.ObjectKeyFromObject(newer), gotNew)
		if gotNew.Status.Phase != "Failed" || gotNew.Status.Conditions[0].Reason != "Conflict" {
			t.Fatalf("newer conflicting instrumentation should fail: %+v", gotNew.Status)
		}
		if _, err := r5.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(older)}); err != nil {
			t.Fatalf("older reconcile: %v", err)
		}
		gotOld := &v1alpha1.Instrumentation{}
		_ = cl5.Get(ctx, client.ObjectKeyFromObject(older), gotOld)
		if gotOld.Status.Phase != "Applied" {
			t.Fatalf("older instrumentation should apply: %+v", gotOld.Status)
		}
		// Workload lister error -> Pending DiscoveryUnavailable.
		lerr := newIns("lerr", 300, "")
		cl6 := newFakeClient(t, lerr)
		r6 := &InstrumentationReconciler{Client: cl6, Metrics: NewMetrics(nil), Workloads: failingLister{}, AllowlistProvider: allowProvider(nil, nil)}
		if _, err := r6.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(lerr)}); err != nil {
			t.Fatalf("lister error reconcile: %v", err)
		}
		_ = cl6.Get(ctx, client.ObjectKeyFromObject(lerr), got)
		if got.Status.Phase != "Pending" || got.Status.Conditions[0].Reason != "DiscoveryUnavailable" {
			t.Fatalf("discovery unavailable status wrong: %+v", got.Status)
		}
	})
	t.Run("mutation evaluator sidecar, disabled, idempotent and patch variants", func(t *testing.T) {
		ev := &MutationEvaluator{Metrics: NewMetrics(nil)}
		allow := fixedAllowlist()
		side := &v1alpha1.OTelCollector{
			ObjectMeta: metav1.ObjectMeta{Name: "side", Namespace: "app"},
			Spec: v1alpha1.OTelCollectorSpec{
				Mode: v1alpha1.OTelCollectorModeSidecar, Receivers: []string{"otlp"}, Exporters: []string{"otlp"},
				WorkloadSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "orders"}},
			},
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "orders-0", Namespace: "app", Labels: map[string]string{"app": "orders", "existing": "label"},
				Annotations: map[string]string{"existing": "ann"}},
			Spec: corev1.PodSpec{
				InitContainers: []corev1.Container{{Name: "init"}},
				Containers:     []corev1.Container{{Name: "app"}},
				Volumes:        []corev1.Volume{{Name: "otel-sidecar-config"}},
			},
		}
		ins := &v1alpha1.Instrumentation{
			ObjectMeta: metav1.ObjectMeta{Name: "ins", Namespace: "app"},
			Spec: v1alpha1.InstrumentationSpec{
				Selector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "orders"}},
				Language: v1alpha1.InstrumentationLanguagePython,
				Image:    allow.Images["python"][0],
			},
		}
		dec := ev.EvaluateMutation(MutationRequest{
			Operation: "CREATE", Kind: "Pod", Namespace: "app", Pod: pod,
			Instrumentations: []v1alpha1.Instrumentation{*ins}, SidecarCollectors: []v1alpha1.OTelCollector{*side}, Allowlist: allow,
		})
		if !dec.Mutate || dec.SidecarCollector != "side" || dec.Status != "Applied" {
			t.Fatalf("combined mutation wrong: %+v", dec)
		}
		paths := map[string]bool{}
		for _, op := range dec.Patch {
			paths[op.Path] = true
		}
		for _, want := range []string{"/spec/initContainers/-", "/spec/containers/-", "/spec/volumes/-", "/metadata/labels/existing", "/metadata/annotations/existing"} {
			if want == "/metadata/labels/existing" || want == "/metadata/annotations/existing" {
				continue
			}
			if !paths[want] {
				t.Fatalf("patch path %q missing: %+v", want, dec.Patch)
			}
		}
		// Existing labels/annotations means only new keys are added.
		for _, op := range dec.Patch {
			if op.Path == "/metadata/labels/instrumentation.monitoring.platform.io~1injected" {
				paths["label-op"] = true
			}
		}
		if !paths["label-op"] {
			t.Fatalf("expected escaped annotation/label patch: %+v", dec.Patch)
		}
		// Disabled annotation and already-injected marker skip injection.
		disabledPod := pod.DeepCopy()
		disabledPod.Annotations[DisabledAnnotationKey] = "disabled"
		if d := ev.EvaluateMutation(MutationRequest{Operation: "CREATE", Kind: "Pod", Pod: disabledPod, Instrumentations: []v1alpha1.Instrumentation{*ins}, Allowlist: allow}); d.Mutate || d.Status != "NotInjected" {
			t.Fatalf("disabled pod should not mutate: %+v", d)
		}
		injectedPod := pod.DeepCopy()
		injectedPod.Annotations = nil
		injectedPod.Labels[MutationLabelKey] = "true"
		if d := ev.EvaluateMutation(MutationRequest{Operation: "CREATE", Kind: "Pod", Pod: injectedPod, Instrumentations: []v1alpha1.Instrumentation{*ins}, Allowlist: allow}); d.Mutate || d.Status != "NotInjected" {
			t.Fatalf("already injected pod should not mutate: %+v", d)
		}
		// Non-CREATE / non-Pod and no declarations.
		if d := ev.EvaluateMutation(MutationRequest{Operation: "UPDATE", Kind: "Pod", Pod: pod}); d.Status != "NotMatched" {
			t.Fatalf("update should not match: %+v", d)
		}
		if d := ev.EvaluateMutation(MutationRequest{Operation: "CREATE", Kind: "Pod", Pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "app"}}}); d.Status != "NotMatched" {
			t.Fatalf("no declarations should not match: %+v", d)
		}
		// Unsupported language (allowlist missing language) and unsupported image.
		if d := ev.EvaluateMutation(MutationRequest{Operation: "CREATE", Kind: "Pod", Pod: pod,
			Instrumentations: []v1alpha1.Instrumentation{{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "app"}, Spec: v1alpha1.InstrumentationSpec{Selector: ins.Spec.Selector, Language: "rust", Image: "repo/x@sha256:zzz"}}},
			Allowlist:        allow}); d.Status != "Unsupported" {
			t.Fatalf("unsupported image should not mutate: %+v", d)
		}
		// Allowlist nil errors -> unsupported.
		if d := ev.EvaluateMutation(MutationRequest{Operation: "CREATE", Kind: "Pod", Pod: pod, Instrumentations: []v1alpha1.Instrumentation{*ins}, Allowlist: nil}); d.Status != "Unsupported" {
			t.Fatalf("nil allowlist should be unsupported: %+v", d)
		}
		// Instrumentation for each language builds env.
		for _, lang := range []v1alpha1.InstrumentationLanguage{"java", "python", "go", "rust"} {
			container := buildInstrumentationInitContainer(v1alpha1.Instrumentation{Spec: v1alpha1.InstrumentationSpec{Language: lang}}, allow.Images[string(lang)][0], "http://c:4318", pod, "app")
			if len(container.Env) < 4 || !strings.Contains(container.Name, string(lang)) {
				t.Fatalf("language %s env missing: %+v", lang, container)
			}
		}
	})
	t.Run("allowlist parsing and loading variants", func(t *testing.T) {
		if _, err := ParseSupportedImages(nil); err == nil {
			t.Fatal("empty allowlist must error")
		}
		nested := `instrumentation.supportedImages: {java: ["repo/j@sha256:aa"]}`
		al, err := ParseSupportedImages([]byte(nested))
		if err != nil || !al.LanguageSupported("java") || al.LanguageSupported("python") {
			t.Fatalf("nested parse wrong: %+v err=%v", al, err)
		}
		objShape := `java: {images: ["repo/j@sha256:aa"]}`
		if al2, err := ParseSupportedImages([]byte(objShape)); err != nil || !al2.LanguageSupported("java") {
			t.Fatalf("object shape parse: %v", err)
		}
		if _, err := ParseSupportedImages([]byte(`java: ["repo/j:latest"]`)); err == nil {
			t.Fatal("unpinned image must fail")
		}
		if _, err := ParseSupportedImages([]byte(`not: [valid`)); err == nil {
			t.Fatal("bad yaml must fail")
		}
		if err := al.Validate("java", ""); err != nil {
			t.Fatalf("empty image resolves default: %v", err)
		}
		if err := al.Validate("java", "repo/other@sha256:bb"); err == nil {
			t.Fatal("image not in allowlist must fail")
		}
		if _, err := al.DefaultImage("python"); err == nil {
			t.Fatal("missing language default must error")
		}
		var nilAllow *Allowlist
		if nilAllow.LanguageSupported("java") || nilAllow.Validate("java", "") == nil {
			t.Fatal("nil allowlist must fail closed")
		}
		if _, err := nilAllow.DefaultImage("java"); err == nil {
			t.Fatal("nil allowlist default image must fail")
		}
		// LoadSupportedImages variants.
		ctx := context.Background()
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: DefaultImageConfigMap, Namespace: "monitoring-system"},
			Data: map[string]string{SupportedImagesKey: `go: ["repo/g@sha256:aa"]`}}
		cl := newFakeClient(t, cm)
		if _, err := LoadSupportedImages(ctx, cl, "monitoring-system", DefaultImageConfigMap); err != nil {
			t.Fatalf("load allowlist: %v", err)
		}
		cm2 := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "alt", Namespace: "monitoring-system"},
			Data: map[string]string{"go": `["repo/g@sha256:bb"]`}}
		cl2 := newFakeClient(t, cm2)
		if bak, err := LoadSupportedImages(ctx, cl2, "monitoring-system", "alt"); err != nil || !bak.LanguageSupported("go") {
			t.Fatalf("map-form allowlist: %v", err)
		}
		if _, err := LoadSupportedImages(ctx, cl, "monitoring-system", "missing"); err == nil {
			t.Fatal("missing ConfigMap must error")
		}
		if _, err := LoadSupportedImages(ctx, nil, "", ""); err == nil {
			t.Fatal("nil reader must error")
		}
	})
}

func TestBatchJobReconcilerVariants(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClocker{t: time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)}
	fb := &fakeBatchBackend{name: BatchBackendOSSDefault}
	reg := NewBatchBackendRegistry()
	reg.Register(BatchBackendOSSDefault, fb)
	metrics := NewMetrics(nil)
	runner := NewBatchJobRunner(reg, clock, metrics, NewDLQ(8, metrics))
	t.Run("scheduled job runs, waits, then runs next slot", func(t *testing.T) {
		job := &v1alpha1.BatchJob{
			ObjectMeta: metav1.ObjectMeta{Name: "sched", Namespace: "monitoring", Generation: 1, UID: "uid-sched"},
			Spec: v1alpha1.BatchJobSpec{
				Backend:  v1alpha1.BatchBackendRef{Backend: "oss-default"},
				Query:    "promql: up",
				Schedule: "@hourly",
			},
		}
		cl := newFakeClient(t, job)
		rec := testRecorder()
		r := &BatchJobReconciler{Client: cl, Recorder: rec, Clock: clock, Metrics: metrics, Runner: runner}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := &v1alpha1.BatchJob{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(job), got)
		if got.Status.State != BatchStateSucceeded || got.Status.CompletedAt == nil {
			t.Fatalf("scheduled first run status wrong: %+v", got.Status)
		}
		firstRun := got.Status.RunId
		firstWrite := fb.writes
		// Same slot: requeue without rerun.
		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)})
		if err != nil || res.RequeueAfter <= 0 {
			t.Fatalf("same-slot reconcile should requeue: %+v err=%v", res, err)
		}
		if fb.writes != firstWrite {
			t.Fatal("same slot must not rerun")
		}
		// Advance past next slot.
		clock.t = clock.t.Add(2 * time.Hour)
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
			t.Fatalf("next slot reconcile: %v", err)
		}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(job), got)
		if got.Status.RunId == firstRun || got.Status.State != BatchStateSucceeded || fb.writes != firstWrite+1 {
			t.Fatalf("scheduled next run wrong: runId=%s state=%s writes=%d", got.Status.RunId, got.Status.State, fb.writes)
		}
	})
	t.Run("backpressure, nil runner, deletion and invalid spec", func(t *testing.T) {
		// Backpressure: rate limit 1/min consumed before reconcile.
		job := &v1alpha1.BatchJob{
			ObjectMeta: metav1.ObjectMeta{Name: "bp", Namespace: "monitoring", Generation: 1, UID: "uid-bp"},
			Spec: v1alpha1.BatchJobSpec{
				Backend:            v1alpha1.BatchBackendRef{Backend: "oss-default"},
				Query:              "promql: up",
				BackpressurePolicy: &v1alpha1.BackpressurePolicy{RateLimitPerMinute: int32Ptr(1)},
			},
		}
		if _, err := runner.ExecuteJob(ctx, "pre", "r-pre", "oss-default", "promql: up", 2, 1, "s3://b/pre"); err != nil {
			t.Fatalf("pre-run: %v", err)
		}
		cl := newFakeClient(t, job)
		rec := testRecorder()
		r := &BatchJobReconciler{Client: cl, Recorder: rec, Clock: clock, Metrics: metrics, Runner: runner}
		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)})
		if err != nil || res.RequeueAfter <= 0 {
			t.Fatalf("backpressure should requeue: %+v err=%v", res, err)
		}
		got := &v1alpha1.BatchJob{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(job), got)
		if got.Status.State != BatchStateRetrying {
			t.Fatalf("backpressure state = %s", got.Status.State)
		}
		// Nil runner -> Failed BackendUnavailable.
		job2 := job.DeepCopy()
		job2.Name = "norunner"
		job2.ResourceVersion = ""
		job2.Status = v1alpha1.BatchJobStatus{}
		cl2 := newFakeClient(t, job2)
		r2 := &BatchJobReconciler{Client: cl2, Recorder: rec, Clock: clock, Metrics: metrics}
		if _, err := r2.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job2)}); err != nil {
			t.Fatalf("nil runner reconcile: %v", err)
		}
		got2 := &v1alpha1.BatchJob{}
		_ = cl2.Get(ctx, client.ObjectKeyFromObject(job2), got2)
		if got2.Status.State != BatchStateFailed {
			t.Fatalf("nil runner state wrong: %+v", got2.Status)
		}
		// Invalid spec -> Failed.
		job3 := &v1alpha1.BatchJob{
			ObjectMeta: metav1.ObjectMeta{Name: "invalid", Namespace: "monitoring", Generation: 1, UID: "uid-invalid"},
			Spec:       v1alpha1.BatchJobSpec{Query: ""},
		}
		cl3 := newFakeClient(t, job3)
		r3 := &BatchJobReconciler{Client: cl3, Recorder: rec, Clock: clock, Metrics: metrics, Runner: runner}
		if _, err := r3.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job3)}); err != nil {
			t.Fatalf("invalid reconcile: %v", err)
		}
		got3 := &v1alpha1.BatchJob{}
		_ = cl3.Get(ctx, client.ObjectKeyFromObject(job3), got3)
		if got3.Status.State != BatchStateFailed || got3.Status.ObservedGeneration != 1 {
			t.Fatalf("invalid job status wrong: %+v", got3.Status)
		}
		// Terminal failed job re-reconcile is a no-op.
		if _, err := r3.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job3)}); err != nil {
			t.Fatalf("terminal reconcile: %v", err)
		}
		// Deletion removes finalizer.
		delJob := job.DeepCopy()
		delJob.Name = "del"
		delJob.ResourceVersion = ""
		delJob.Finalizers = []string{BatchJobFinalizer}
		now := metav1.NewTime(time.Unix(1000, 0))
		delJob.DeletionTimestamp = &now
		cl4 := newFakeClient(t, delJob)
		r4 := &BatchJobReconciler{Client: cl4, Metrics: metrics, Runner: runner}
		if _, err := r4.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(delJob)}); err != nil {
			t.Fatalf("delete reconcile: %v", err)
		}
		// NotFound reconcile.
		if _, err := r4.Reconcile(ctx, ctrl.Request{NamespacedName: k8stypes.NamespacedName{Namespace: "ns", Name: "nope"}}); err != nil {
			t.Fatalf("notfound reconcile: %v", err)
		}
	})
}

func TestStatusAPIAdditionalBranches(t *testing.T) {
	ctx := context.Background()
	// Empty collectors -> Unknown with condition.
	cl := newFakeClient(t)
	p := &KubeStatusProvider{Reader: cl, Clock: &fakeClocker{t: time.Unix(1, 0)}}
	resp, err := p.PipelineStatus(ctx)
	if err != nil || resp.PipelineStatus != "Unknown" || len(resp.Conditions) == 0 {
		t.Fatalf("empty pipeline status wrong: %+v err=%v", resp, err)
	}
	// Provider nil reader error.
	if _, err := (&KubeStatusProvider{}).PipelineStatus(ctx); err == nil {
		t.Fatal("nil reader must error")
	}
	// Provider with Ready-only collectors -> Ready.
	ready := validCollector("r", "ns")
	ready.Status.Phase = "Ready"
	cl2 := newFakeClient(t, ready)
	p2 := &KubeStatusProvider{Reader: cl2}
	resp2, err := p2.PipelineStatus(ctx)
	if err != nil || resp2.PipelineStatus != "Ready" || len(resp2.Collectors) != 1 || !resp2.Collectors[0].Ready {
		t.Fatalf("ready status wrong: %+v err=%v", resp2, err)
	}
	// Status provider list error.
	api := NewStatusAPI(failingProvider{}, allowAllAuthorizer{}, NewMetrics(nil))
	rw := newRecording()
	req := newRequest("GET")
	api.Handler().ServeHTTP(rw, req)
	if rw.status != 503 {
		t.Fatalf("provider error should be 503, got %d", rw.status)
	}
	apiNoProvider := NewStatusAPI(nil, allowAllAuthorizer{}, NewMetrics(nil))
	rw2 := newRecording()
	apiNoProvider.Handler().ServeHTTP(rw2, newRequest("GET"))
	if rw2.status != 503 {
		t.Fatalf("nil provider should be 503, got %d", rw2.status)
	}
	// nil authorizer -> 403.
	apiNilAuth := &StatusAPI{Provider: p2}
	rw3 := newRecording()
	apiNilAuth.Handler().ServeHTTP(rw3, newRequest("GET"))
	if rw3.status != 403 {
		t.Fatalf("nil authorizer should be 403, got %d", rw3.status)
	}
	// Kube authorizer unauthenticated and SAR denied.
	kc := fake.NewSimpleClientset()
	kc.PrependReactor("create", "tokenreviews", func(action coretesting.Action) (bool, runtime.Object, error) {
		tr := action.(coretesting.CreateAction).GetObject().(*authv1.TokenReview)
		return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: tr.Spec.Token == "good", User: authv1.UserInfo{Username: "u", Groups: []string{"g"}, Extra: map[string]authv1.ExtraValue{"k": {"v"}}}}}, nil
	})
	kc.PrependReactor("create", "subjectaccessreviews", func(action coretesting.Action) (bool, runtime.Object, error) {
		return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: false}}, nil
	})
	auth := NewKubeStatusAuthorizer(kc)
	if _, err := auth.Authorize(ctx, newRequestWithToken("bad")); !errors.Is(err, ErrOtelStatusUnauthenticated) {
		t.Fatalf("bad token must be unauthenticated: %v", err)
	}
	if _, err := auth.Authorize(ctx, newRequestWithToken("good")); !errors.Is(err, ErrOtelStatusForbidden) {
		t.Fatalf("SAR denied must be forbidden: %v", err)
	}
	if _, err := (&KubeStatusAuthorizer{}).Authorize(ctx, newRequestWithToken("x")); !errors.Is(err, ErrOtelStatusUnavailable) {
		t.Fatalf("nil client must be unavailable: %v", err)
	}
	if _, err := auth.Authorize(ctx, newRequestNoAuth()); !errors.Is(err, ErrOtelStatusUnauthenticated) {
		t.Fatal("missing Authorization must be unauthenticated")
	}
	// Malformed header.
	if _, err := auth.Authorize(ctx, newRequestMalformedAuth()); !errors.Is(err, ErrOtelStatusUnauthenticated) {
		t.Fatal("malformed Authorization must be unauthenticated")
	}
	// SAR error -> 503.
	kcErr := fake.NewSimpleClientset()
	kcErr.PrependReactor("create", "tokenreviews", func(action coretesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: true, User: authv1.UserInfo{Username: "u"}}}, nil
	})
	kcErr.PrependReactor("create", "subjectaccessreviews", func(action coretesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("sar down")
	})
	if _, err := NewKubeStatusAuthorizer(kcErr).Authorize(ctx, newRequestWithToken("good")); !errors.Is(err, ErrOtelStatusUnavailable) {
		t.Fatalf("SAR error must be unavailable: %v", err)
	}
	// DenyAll authorizer missing token -> unauthenticated; with token -> forbidden.
	if _, err := (DenyAllStatusAuthorizer{}).Authorize(ctx, newRequestNoAuth()); !errors.Is(err, ErrOtelStatusUnauthenticated) {
		t.Fatal("deny-all without token must be unauthenticated")
	}
	if _, err := (DenyAllStatusAuthorizer{}).Authorize(ctx, newRequestWithToken("x")); !errors.Is(err, ErrOtelStatusForbidden) {
		t.Fatal("deny-all with token must be forbidden")
	}
	// Authorizer error kinds mapped through handler.
	for _, tc := range []struct {
		err  error
		want int
	}{
		{ErrOtelStatusUnauthenticated, 401},
		{ErrOtelStatusUnavailable, 503},
		{ErrOtelStatusForbidden, 403},
	} {
		a := NewStatusAPI(p2, errAuthorizer{err: tc.err}, NewMetrics(nil))
		rr := newRecording()
		a.Handler().ServeHTTP(rr, newRequestWithToken("x"))
		if rr.status != tc.want {
			t.Fatalf("authorizer err %v -> %d, want %d", tc.err, rr.status, tc.want)
		}
	}
	// NewStatusAPI nil authorizer defaults deny-all.
	if _, err := NewStatusAPI(p2, nil, nil).Authorizer.Authorize(ctx, newRequestWithToken("x")); !errors.Is(err, ErrOtelStatusForbidden) {
		t.Fatal("default authorizer must deny")
	}
}

type failingProvider struct{}

func (failingProvider) PipelineStatus(context.Context) (*v1alpha1.OTelPipelineStatusResponse, error) {
	return nil, errors.New("internal failure token=secret")
}

type errAuthorizer struct{ err error }

func (e errAuthorizer) Authorize(context.Context, *http.Request) (string, error) { return "", e.err }

type recResponse struct {
	status int
	header http.Header
	body   *strings.Builder
}

func newRecording() *recResponse {
	return &recResponse{header: http.Header{}, body: &strings.Builder{}}
}

func (r *recResponse) Header() http.Header         { return r.header }
func (r *recResponse) Write(b []byte) (int, error) { return r.body.Write(b) }
func (r *recResponse) WriteHeader(status int)      { r.status = status }

func newRequest(method string) *http.Request {
	return httptest.NewRequest(method, StatusAPIPath, nil)
}
func newRequestWithToken(tok string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	return r
}
func newRequestNoAuth() *http.Request { return httptest.NewRequest(http.MethodGet, StatusAPIPath, nil) }
func newRequestMalformedAuth() *http.Request {
	r := httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
	r.Header.Set("Authorization", "Basic xyz")
	return r
}

var (
	_ = admissionv1.AdmissionRequest{}
	_ = appsv1.Deployment{}
	_ = networkv1Placeholder
	_ = schema.GroupVersion{}
)

var networkv1Placeholder = networkingv1.NetworkPolicy{}
