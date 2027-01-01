package discovery

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"monitoring.platform.io/operator-core/internal/monitoring"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func TestAggregatorUpsertChangeDelete(t *testing.T) {
	a := NewAggregator()
	node := v1alpha1.DiscoveredResource{Kind: v1alpha1.ResourceKindNode, Name: "node-1", Status: "Ready"}
	if !a.Upsert(node) {
		t.Fatal("first upsert must change the set")
	}
	if a.Upsert(node) {
		t.Fatal("identical upsert must report no change")
	}
	if a.Version() != 1 {
		t.Fatalf("expected version 1, got %d", a.Version())
	}
	changed := node
	changed.Status = "NotReady"
	if !a.Upsert(changed) {
		t.Fatal("changed resource must report change")
	}
	got := a.Resources()
	if len(got) != 1 || got[0].Status != "NotReady" {
		t.Fatalf("unexpected resources: %+v", got)
	}
	if a.Version() != 2 {
		t.Fatalf("expected version 2, got %d", a.Version())
	}
	if !a.Delete(v1alpha1.ResourceKindNode, "", "node-1") {
		t.Fatal("delete must report removal")
	}
	if a.Delete(v1alpha1.ResourceKindNode, "", "node-1") {
		t.Fatal("deleting a missing resource must report false")
	}
	if len(a.Resources()) != 0 {
		t.Fatal("resource should be removed")
	}
	// Labels are copied; mutating the input does not mutate the aggregator.
	labelled := v1alpha1.DiscoveredResource{
		Kind: v1alpha1.ResourceKindPod, Namespace: "default", Name: "p1", Status: "Running",
		Labels: map[string]string{"a": "b"},
	}
	a.Upsert(labelled)
	labelled.Labels["a"] = "mutated"
	if r := a.Resources(); len(r) != 1 || r[0].Labels["a"] != "b" {
		t.Fatalf("labels must be copied on upsert: %+v", r)
	}
	// Resources are sorted deterministically.
	a.Upsert(v1alpha1.DiscoveredResource{Kind: v1alpha1.ResourceKindNamespace, Name: "ns-a", Status: "Active"})
	a.Upsert(v1alpha1.DiscoveredResource{Kind: v1alpha1.ResourceKindNamespace, Name: "ns-0", Status: "Active"})
	res := a.Resources()
	if len(res) != 3 || res[0].Kind != v1alpha1.ResourceKindNamespace || res[0].Name != "ns-0" {
		t.Fatalf("resources not sorted deterministically: %+v", res)
	}
}

func TestAggregatorBuildSnapshotDefaultsAndConditions(t *testing.T) {
	a := NewAggregator()
	for _, r := range testutil.DiscoveryFixtureResources() {
		a.Upsert(r)
	}
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	status := a.BuildSnapshot(now, 0, "snap-1")
	if status.FullResyncIntervalSeconds != v1alpha1.DefaultFullResyncSeconds {
		t.Fatalf("resync default must be 600, got %d", status.FullResyncIntervalSeconds)
	}
	if status.SnapshotId != "snap-1" || !status.ObservedAt.Time.Equal(now) {
		t.Fatalf("unexpected snapshot metadata: %+v", status)
	}
	if len(status.Resources) != 9 {
		t.Fatalf("expected 9 resources, got %d", len(status.Resources))
	}
	if len(status.Components) != 3 {
		t.Fatalf("expected 3 known components, got %+v", status.Components)
	}
	if len(status.UnknownComponents) != 2 {
		t.Fatalf("expected 2 unknown components, got %+v", status.UnknownComponents)
	}
	var ready, discovery bool
	for _, c := range status.Conditions {
		if c.Type == v1alpha1.ConditionReady && c.Status == metav1.ConditionTrue && c.Reason == v1alpha1.ReasonDiscoverySucceeded {
			ready = true
			if !strings.Contains(c.Message, "within the 30s discovery window") || !strings.Contains(c.Message, "unsupported") {
				t.Fatalf("message should state discovery window and unsupported components: %q", c.Message)
			}
		}
		if c.Type == v1alpha1.ConditionDiscovery && c.Status == metav1.ConditionTrue {
			discovery = true
		}
	}
	if !ready || !discovery {
		t.Fatalf("expected Ready and Discovery conditions True, got %+v", status.Conditions)
	}
	custom := a.BuildSnapshot(now, 120, "snap-2")
	if custom.FullResyncIntervalSeconds != 120 {
		t.Fatalf("configured resync must be honored, got %d", custom.FullResyncIntervalSeconds)
	}
}

func TestDetectComponentsKnownAndUnknown(t *testing.T) {
	known, unknown := DetectComponents(testutil.DiscoveryFixtureResources())
	names := map[string]v1alpha1.DiscoveredComponent{}
	for _, c := range known {
		names[c.Name] = c
	}
	for _, want := range []struct{ name, typ string }{
		{"calico", "CNI"}, {"cilium", "CNI"}, {"rook-ceph", "CSI"},
	} {
		c, ok := names[want.name]
		if !ok {
			t.Fatalf("expected known component %s, got %+v", want.name, known)
		}
		if !c.Detected || !c.Supported || c.Type != want.typ {
			t.Fatalf("known component %s misclassified: %+v", want.name, c)
		}
	}
	unknownByName := map[string]v1alpha1.DiscoveredComponent{}
	for _, c := range unknown {
		unknownByName[c.Name] = c
	}
	for _, want := range []struct{ name, typ string }{{"acme-cni", "CNI"}, {"vendor-csi", "CSI"}} {
		c, ok := unknownByName[want.name]
		if !ok {
			t.Fatalf("expected unknown component %s, got %+v", want.name, unknown)
		}
		if !c.Detected || c.Supported || c.Type != want.typ || !strings.Contains(c.StatusMessage, "unsupported") {
			t.Fatalf("unknown component %s must be detected/unsupported: %+v", want.name, c)
		}
	}
	// Empty resources produce no components and no error.
	k, u := DetectComponents(nil)
	if len(k) != 0 || len(u) != 0 {
		t.Fatalf("expected no components for empty resources: %+v %+v", k, u)
	}
	// Unknown CNI detection from a storage class provisioner.
	_, u2 := DetectComponents([]v1alpha1.DiscoveredResource{{
		Kind: v1alpha1.ResourceKindStorageClass, Name: "other", Status: "vendor.example/csi-driver",
		Labels: map[string]string{"provisioner": "vendor.example/csi-driver"},
	}})
	if len(u2) != 1 || u2[0].Type != "CSI" || u2[0].Supported {
		t.Fatalf("unknown CSI provisioner must be reported unsupported: %+v", u2)
	}
}

func TestDiscoveryFreshnessWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if !IsFresh(now, now.Add(-30*time.Second)) {
		t.Fatal("30s old snapshot is within the discovery window")
	}
	if IsFresh(now, now.Add(-31*time.Second)) {
		t.Fatal("31s old snapshot is stale")
	}
	if IsFresh(now, time.Time{}) {
		t.Fatal("zero observedAt is not fresh")
	}
	if !IsFresh(now, now.Add(5*time.Second)) {
		t.Fatal("slightly future timestamp within window is fresh")
	}
}

func TestMonitoringCacheTransformsPreserveDiscoveryFields(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-transformed"},
		Status: corev1.NodeStatus{
			NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.30.0"},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "ns-transformed"},
		Spec:       corev1.NamespaceSpec{Finalizers: []corev1.FinalizerName{"kubernetes"}},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
	}
	transformedNode, err := monitoring.MetadataOnlyTransform(node)
	if err != nil {
		t.Fatalf("node transform: %v", err)
	}
	transformedNS, err := monitoring.MetadataOnlyTransform(ns)
	if err != nil {
		t.Fatalf("namespace transform: %v", err)
	}
	// U1 discovery lists through the shared manager cache (transformed objects).
	ready := int32(2)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "web"},
		Spec:       appsv1.DeploymentSpec{Replicas: &ready},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: ready},
	}
	transformedDep, err := monitoring.WorkloadCacheTransform(dep)
	if err != nil {
		t.Fatalf("deployment transform: %v", err)
	}
	cl := newDiscoveryClient(t, transformedNode.(client.Object), transformedNS.(client.Object), transformedDep.(client.Object))
	r := &Reconciler{Client: cl}
	resources, err := r.listResources(context.Background())
	if err != nil {
		t.Fatalf("listResources: %v", err)
	}
	statusByKey := map[string]string{}
	for _, res := range resources {
		statusByKey[string(res.Kind)+"/"+res.Name] = res.Status
	}
	if got := statusByKey[string(v1alpha1.ResourceKindNode)+"/node-transformed"]; got != "Ready" {
		t.Fatalf("transformed Node lost NodeReady condition: status=%q resources=%+v", got, resources)
	}
	if got := statusByKey[string(v1alpha1.ResourceKindNamespace)+"/ns-transformed"]; got != string(corev1.NamespaceActive) {
		t.Fatalf("transformed Namespace lost status.phase: status=%q", got)
	}
	if got := statusByKey[string(v1alpha1.ResourceKindDeployment)+"/web"]; got != "2/2 ready" {
		t.Fatalf("transformed Deployment lost replica counts: status=%q", got)
	}
}

func newDiscoveryClient(t *testing.T, objs ...client.Object) client.WithWatch {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.DiscoverySnapshot{}, &v1alpha1.ManagedCluster{}).
		WithObjects(objs...).
		Build()
}

func seedClusterObjects() []client.Object {
	desired := int32(2)
	ready := int32(2)
	return []client.Object{
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}, Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-2"}, Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}},
		}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive}},
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "web"},
			Spec:       appsv1.DeploymentSpec{Replicas: &desired},
			Status:     appsv1.DeploymentStatus{ReadyReplicas: ready},
		},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "db"},
			Spec:       appsv1.StatefulSetSpec{Replicas: &desired},
			Status:     appsv1.StatefulSetStatus{ReadyReplicas: 1},
		},
		&appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "calico-node", Labels: map[string]string{"k8s-app": "calico-node"}},
			Status:     appsv1.DaemonSetStatus{DesiredNumberScheduled: 2, NumberReady: 2},
		},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cilium-abc"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "vendor", Name: "acme-cni-agent"}, Status: corev1.PodStatus{Phase: corev1.PodPending}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "web"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP}},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fast"}, Provisioner: "rook-ceph.rbd.csi.ceph.com"},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "other"}, Provisioner: "vendor.example/csi-driver"},
	}
}

func findCondition(conds []v1alpha1.OperatorCondition, condType string) *v1alpha1.OperatorCondition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}

func TestDiscoveryReconcileBuildsSnapshotAndEvents(t *testing.T) {
	objs := seedClusterObjects()
	cl := newDiscoveryClient(t, objs...)
	rec, events := testutil.FakeRecorder()
	clock := ports.NewFakeClock(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	r := &Reconciler{
		Client:      cl,
		Recorder:    rec,
		Clock:       clock,
		Metrics:     observabilityMetrics(),
		IDGenerator: func() string { return "snap-fixed" },
	}
	res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: SnapshotName}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.RequeueAfter != time.Duration(v1alpha1.DefaultFullResyncSeconds)*time.Second {
		t.Fatalf("expected default 600s resync requeue, got %v", res.RequeueAfter)
	}
	snap := &v1alpha1.DiscoverySnapshot{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: SnapshotName}, snap); err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	status := snap.Status
	if status.SnapshotId != "snap-fixed" || !status.ObservedAt.Time.Equal(clock.Now()) {
		t.Fatalf("unexpected snapshot metadata: %+v", status)
	}
	if len(status.Resources) != 11 {
		t.Fatalf("expected 11 discovered resources, got %d", len(status.Resources))
	}
	// calico + cilium from pods/daemonsets, rook-ceph from storage class.
	if len(status.Components) != 3 {
		t.Fatalf("expected 3 known components, got %+v", status.Components)
	}
	// acme-cni pod and vendor storage class provisioner are unsupported.
	if len(status.UnknownComponents) != 2 {
		t.Fatalf("expected 2 unknown components, got %+v", status.UnknownComponents)
	}
	ready := findCondition(status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != v1alpha1.ReasonDiscoverySucceeded {
		t.Fatalf("expected Ready=True DiscoverySucceeded, got %+v", status.Conditions)
	}
	if snap.Status.ObservedGeneration != snap.Generation {
		t.Fatalf("observedGeneration not updated: %d", snap.Status.ObservedGeneration)
	}
	evts := testutil.DrainEvents(events)
	if len(evts) == 0 || !strings.Contains(strings.Join(evts, "\n"), "DiscoverySucceeded") {
		t.Fatalf("expected DiscoverySucceeded event, got %v", evts)
	}
	// Node statuses mapped.
	foundNode := map[string]string{}
	for _, res := range status.Resources {
		if res.Kind == v1alpha1.ResourceKindNode {
			foundNode[res.Name] = res.Status
		}
	}
	if foundNode["node-1"] != "Ready" || foundNode["node-2"] != "NotReady" {
		t.Fatalf("node statuses not mapped: %+v", foundNode)
	}
}

func TestDiscoveryReconcileCustomResync(t *testing.T) {
	snap := &v1alpha1.DiscoverySnapshot{
		ObjectMeta: metav1.ObjectMeta{Name: "custom"},
		Spec:       v1alpha1.DiscoverySnapshotSpec{FullResyncIntervalSeconds: 120},
	}
	cl := newDiscoveryClient(t, snap)
	r := &Reconciler{Client: cl, Clock: ports.NewFakeClock(time.Now()), Metrics: observabilityMetrics()}
	res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "custom"}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.RequeueAfter != 120*time.Second {
		t.Fatalf("expected 120s requeue, got %v", res.RequeueAfter)
	}
	got := &v1alpha1.DiscoverySnapshot{}
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "custom"}, got)
	if got.Status.FullResyncIntervalSeconds != 120 {
		t.Fatalf("status resync interval not 120: %d", got.Status.FullResyncIntervalSeconds)
	}
}

func TestDiscoveryReconcileNegativeResyncIsTerminal(t *testing.T) {
	snap := &v1alpha1.DiscoverySnapshot{
		ObjectMeta: metav1.ObjectMeta{Name: "bad"},
		Spec:       v1alpha1.DiscoverySnapshotSpec{FullResyncIntervalSeconds: -5},
	}
	cl := newDiscoveryClient(t, snap)
	rec, events := testutil.FakeRecorder()
	r := &Reconciler{Client: cl, Recorder: rec, Clock: ports.NewFakeClock(time.Now()), Metrics: observabilityMetrics()}
	res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "bad"}})
	if err != nil || res.RequeueAfter != 0 {
		t.Fatalf("invalid resync must not requeue: res=%v err=%v", res, err)
	}
	got := &v1alpha1.DiscoverySnapshot{}
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "bad"}, got)
	ready := findCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Reason != "InvalidResyncInterval" {
		t.Fatalf("expected InvalidResyncInterval condition, got %+v", got.Status.Conditions)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), "InvalidResyncInterval") {
		t.Fatal("expected event for invalid resync interval")
	}
}

func TestDiscoveryReconcileForbiddenIsTerminalAndRecordsCondition(t *testing.T) {
	base := newDiscoveryClient(t)
	cl := interceptor.NewClient(base, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			return apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "nodes", errors.New("rbac denied token=secretvalue"))
		},
	})
	rec, events := testutil.FakeRecorder()
	clock := ports.NewFakeClock(time.Now())
	r := &Reconciler{Client: cl, Recorder: rec, Clock: clock, Metrics: observabilityMetrics()}
	res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: SnapshotName}})
	if err != nil {
		t.Fatalf("forbidden discovery must not requeue indefinitely: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("forbidden discovery must not requeue: %v", res)
	}
	snap := &v1alpha1.DiscoverySnapshot{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: SnapshotName}, snap); err != nil {
		t.Fatalf("snapshot should exist: %v", err)
	}
	ready := findCondition(snap.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "DiscoveryFailed" {
		t.Fatalf("expected Ready=False DiscoveryFailed, got %+v", snap.Status.Conditions)
	}
	if strings.Contains(ready.Message, "secretvalue") || !strings.Contains(ready.Message, "REDACTED") {
		t.Fatalf("condition message must redact secrets: %q", ready.Message)
	}
	evts := strings.Join(testutil.DrainEvents(events), "\n")
	if !strings.Contains(evts, "DiscoveryFailed") || strings.Contains(evts, "secretvalue") {
		t.Fatalf("event must be recorded and redacted: %q", evts)
	}
}

func TestDiscoveryReconcileTransientReturnsError(t *testing.T) {
	base := newDiscoveryClient(t)
	cl := interceptor.NewClient(base, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			return apierrors.NewConflict(schema.GroupResource{Resource: "nodes"}, "nodes", errors.New("conflict"))
		},
	})
	rec, _ := testutil.FakeRecorder()
	r := &Reconciler{Client: cl, Recorder: rec, Clock: ports.NewFakeClock(time.Now()), Metrics: observabilityMetrics()}
	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: SnapshotName}})
	if err == nil {
		t.Fatal("transient discovery failure must return an error for backoff requeue")
	}
	if !strings.Contains(err.Error(), "discovery list resources") {
		t.Fatalf("error must be wrapped with context: %v", err)
	}
}

func TestDiscoveryReconcileStaleConditionAfterFailure(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	old := metav1.NewTime(now.Add(-2 * time.Minute))
	snap := &v1alpha1.DiscoverySnapshot{
		ObjectMeta: metav1.ObjectMeta{Name: SnapshotName, Generation: 1},
		Status: v1alpha1.DiscoverySnapshotStatus{
			ObservedAt: old,
			Conditions: []v1alpha1.OperatorCondition{
				v1alpha1.NewCondition(v1alpha1.ConditionDiscovery, metav1.ConditionTrue, v1alpha1.ReasonDiscoverySucceeded, "old", old.Time),
			},
		},
	}
	base := fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.DiscoverySnapshot{}).
		WithObjects(snap).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				return apierrors.NewServiceUnavailable("apiserver unavailable")
			},
		}).Build()
	r := &Reconciler{Client: base, Clock: ports.NewFakeClock(now), Metrics: observabilityMetrics()}
	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: SnapshotName}})
	if err == nil {
		t.Fatal("service unavailable must be returned for retry")
	}
	got := &v1alpha1.DiscoverySnapshot{}
	_ = base.Get(context.Background(), types.NamespacedName{Name: SnapshotName}, got)
	disc := findCondition(got.Status.Conditions, v1alpha1.ConditionDiscovery)
	if disc == nil || disc.Status != metav1.ConditionFalse || disc.Reason != v1alpha1.ReasonDiscoveryStale {
		t.Fatalf("expected Discovery stale condition, got %+v", got.Status.Conditions)
	}
}

func TestDiscoveryReconcileUnknownComponentsDoNotFail(t *testing.T) {
	objs := []client.Object{
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "vendor", Name: "weird-cni-agent"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	}
	cl := newDiscoveryClient(t, objs...)
	r := &Reconciler{Client: cl, Clock: ports.NewFakeClock(time.Now()), Metrics: observabilityMetrics()}
	res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: SnapshotName}})
	if err != nil {
		t.Fatalf("unknown components must not fail discovery: %v", err)
	}
	if res.RequeueAfter == 0 {
		t.Fatal("successful discovery should schedule resync")
	}
	snap := &v1alpha1.DiscoverySnapshot{}
	_ = cl.Get(context.Background(), types.NamespacedName{Name: SnapshotName}, snap)
	if len(snap.Status.UnknownComponents) != 1 || len(snap.Status.Components) != 0 {
		t.Fatalf("unknown component not recorded correctly: known=%+v unknown=%+v", snap.Status.Components, snap.Status.UnknownComponents)
	}
	ready := findCondition(snap.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("discovery must remain Ready with unknown components: %+v", snap.Status.Conditions)
	}
}

func TestDiscoveryReconcileGetSnapshotError(t *testing.T) {
	base := newDiscoveryClient(t)
	cl := interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			return errors.New("connection refused")
		},
	})
	r := &Reconciler{Client: cl, Clock: ports.NewFakeClock(time.Now()), Metrics: observabilityMetrics()}
	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: SnapshotName}})
	if err == nil || !strings.Contains(err.Error(), "get DiscoverySnapshot") {
		t.Fatalf("expected wrapped get error, got %v", err)
	}
}

// observabilityMetrics returns an isolated metrics registry for tests.
func observabilityMetrics() *observability.Metrics {
	return observability.NewMetrics(prometheus.NewRegistry())
}
