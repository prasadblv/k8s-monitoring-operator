package monitoring

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"monitoring.platform.io/operator-core/internal/controller"
)

func TestPodCacheTransformRetainsOnlyAllowedFields(t *testing.T) {
	pod := &corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-1", Namespace: "app", UID: types.UID("uid-1"),
			Labels: map[string]string{"app": "web"}, Annotations: map[string]string{"note": "x"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web"}},
		},
		Spec: corev1.PodSpec{
			NodeName:    "node-1",
			Containers:  []corev1.Container{{Name: "c", Image: "img", Env: []corev1.EnvVar{{Name: "SECRET", Value: "v"}}, Resources: corev1.ResourceRequirements{}}},
			Volumes:     []corev1.Volume{{Name: "v"}},
			HostNetwork: true,
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			PodIP:      "10.0.0.1",
			HostIP:     "10.0.0.2",
			Message:    "msg",
			Reason:     "reason",
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	outIface, err := PodCacheTransform(pod)
	if err != nil {
		t.Fatalf("transform error: %v", err)
	}
	out, ok := outIface.(*corev1.Pod)
	if !ok {
		t.Fatalf("transform returned %T", outIface)
	}
	if out.Name != "web-1" || out.Namespace != "app" || out.UID != "uid-1" || out.Labels["app"] != "web" || out.Annotations["note"] != "x" {
		t.Fatalf("ObjectMeta not retained: %+v", out.ObjectMeta)
	}
	if len(out.OwnerReferences) != 1 || out.OwnerReferences[0].Name != "web" {
		t.Fatalf("ownerReferences not retained: %+v", out.OwnerReferences)
	}
	if out.Spec.NodeName != "node-1" {
		t.Fatalf("spec.nodeName not retained: %q", out.Spec.NodeName)
	}
	if out.Status.Phase != corev1.PodRunning {
		t.Fatalf("status.phase not retained: %q", out.Status.Phase)
	}
	if len(out.Spec.Containers) != 0 || len(out.Spec.Volumes) != 0 || out.Spec.HostNetwork {
		t.Fatalf("dropped pod spec fields were retained: %+v", out.Spec)
	}
	if out.Status.PodIP != "" || out.Status.HostIP != "" || out.Status.Message != "" || len(out.Status.Conditions) != 0 {
		t.Fatalf("dropped pod status fields were retained: %+v", out.Status)
	}
	// Idempotent and safe for non-pod objects.
	again, _ := PodCacheTransform(out)
	if again.(*corev1.Pod).Spec.NodeName != "node-1" {
		t.Fatal("transform must be idempotent")
	}
	if nonPod, err := PodCacheTransform("not-a-pod"); err != nil || nonPod != "not-a-pod" {
		t.Fatal("non-pod input should pass through")
	}
}

func TestMetadataAndWorkloadTransforms(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Labels: map[string]string{"zone": "a"}},
		Status: corev1.NodeStatus{
			NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.30"},
			Conditions: []corev1.NodeCondition{
				{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
				{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionFalse},
			},
		},
	}
	outNode, err := MetadataOnlyTransform(node)
	if err != nil {
		t.Fatalf("node transform: %v", err)
	}
	if outNode.(*corev1.Node).Status.NodeInfo.KubeletVersion != "" {
		t.Fatal("node status info must be dropped")
	}
	if got := outNode.(*corev1.Node).Status.Conditions; len(got) != 1 || got[0].Type != corev1.NodeReady || got[0].Status != corev1.ConditionTrue {
		t.Fatalf("node Ready condition must be retained for U1 discovery: %+v", got)
	}
	if outNode.(*corev1.Node).Labels["zone"] != "a" {
		t.Fatal("node labels must be retained")
	}
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "ns1"},
		Spec:       corev1.NamespaceSpec{Finalizers: []corev1.FinalizerName{"x"}},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
	}
	outNS, _ := MetadataOnlyTransform(ns)
	if len(outNS.(*corev1.Namespace).Spec.Finalizers) != 0 {
		t.Fatal("namespace spec must be dropped")
	}
	if outNS.(*corev1.Namespace).Status.Phase != corev1.NamespaceActive {
		t.Fatalf("namespace status.phase must be retained for U1 discovery: %q", outNS.(*corev1.Namespace).Status.Phase)
	}
	if other, _ := MetadataOnlyTransform("x"); other != "x" {
		t.Fatal("unknown kind should pass through")
	}

	reps := int32(2)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "d1"},
		Spec:       appsv1.DeploymentSpec{Replicas: &reps, Paused: true},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1, Replicas: 2},
	}
	outDep, _ := WorkloadCacheTransform(dep)
	gotDep := outDep.(*appsv1.Deployment)
	if *gotDep.Spec.Replicas != 2 || gotDep.Status.ReadyReplicas != 1 || gotDep.Spec.Paused {
		t.Fatalf("deployment transform wrong: %+v", gotDep)
	}
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "s1"}, Spec: appsv1.StatefulSetSpec{Replicas: &reps, ServiceName: "svc"}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 2, Replicas: 2}}
	outSts, _ := WorkloadCacheTransform(sts)
	if outSts.(*appsv1.StatefulSet).Spec.ServiceName != "" || outSts.(*appsv1.StatefulSet).Status.ReadyReplicas != 2 {
		t.Fatal("statefulset transform wrong")
	}
	ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "ds1"}, Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{}}, Status: appsv1.DaemonSetStatus{NumberReady: 3, DesiredNumberScheduled: 3}}
	outDs, _ := WorkloadCacheTransform(ds)
	if outDs.(*appsv1.DaemonSet).Status.NumberReady != 3 || outDs.(*appsv1.DaemonSet).Spec.Selector != nil {
		t.Fatal("daemonset transform wrong")
	}
	if other, _ := WorkloadCacheTransform("x"); other != "x" {
		t.Fatal("unknown workload should pass through")
	}
	// nil pointers are tolerated.
	var nilDep *appsv1.Deployment
	if v, err := WorkloadCacheTransform(nilDep); err != nil {
		t.Fatalf("nil deployment should be tolerated: %v", err)
	} else if got, ok := v.(*appsv1.Deployment); !ok || got != nil {
		t.Fatal("nil deployment transform should return nil pointer")
	}
}

func TestCacheReadyChecker(t *testing.T) {
	if err := (&CacheReadyChecker{}).Wait(context.Background()); !errors.Is(err, ErrDiscoveryUnavailable) {
		t.Fatalf("nil cache should fail closed, got %v", err)
	}
	ok := &fakeCacheSync{synced: true}
	if err := (&CacheReadyChecker{Cache: ok, Metrics: testMetrics()}).Wait(context.Background()); err != nil {
		t.Fatalf("synced cache should pass: %v", err)
	}
	if ok.calls != 1 {
		t.Fatalf("wait calls = %d", ok.calls)
	}
	notSynced := &fakeCacheSync{synced: false}
	start := time.Now()
	err := (&CacheReadyChecker{Cache: notSynced, Timeout: 20 * time.Millisecond, Metrics: testMetrics()}).Wait(context.Background())
	if !errors.Is(err, ErrDiscoveryUnavailable) {
		t.Fatalf("unsynced cache error = %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("wait must be bounded by timeout")
	}
}

func TestBuildDiscoverySnapshot(t *testing.T) {
	if _, err := BuildDiscoverySnapshot(context.Background(), nil); !errors.Is(err, ErrDiscoveryUnavailable) {
		t.Fatalf("nil reader error = %v", err)
	}
	reps := int32(2)
	cl := newFakeClient(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-b"}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "app"}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app"}, Spec: appsv1.DeploymentSpec{Replicas: &reps}, Status: appsv1.DeploymentStatus{ReadyReplicas: 2}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "app"}, Spec: appsv1.StatefulSetSpec{Replicas: &reps}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 1}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "kube-system"}, Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 2, NumberReady: 2}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "app"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app"}},
	)
	snap, err := BuildDiscoverySnapshot(context.Background(), cl)
	if err != nil {
		t.Fatalf("snapshot error: %v", err)
	}
	if len(snap.Nodes) != 2 || snap.Nodes[0] != "node-a" {
		t.Fatalf("nodes not sorted: %v", snap.Nodes)
	}
	if len(snap.Deployments) != 1 || snap.Deployments[0].ReadyReplicas != 2 || len(snap.StatefulSets) != 1 || len(snap.DaemonSets) != 1 || len(snap.Pods) != 1 || snap.Pods[0].Node != "node-a" || len(snap.Services) != 1 {
		t.Fatalf("snapshot incomplete: %+v", snap)
	}
	if !snap.HasNodes() || !snap.HasWorkloads() {
		t.Fatal("snapshot helpers wrong")
	}
	// Forbidden error maps to DiscoveryUnavailable.
	_, err = BuildDiscoverySnapshot(context.Background(), failingReader{err: controller.Terminal(controller.ClassAuthorization, errors.New("forbidden"))})
	if !errors.Is(err, ErrDiscoveryUnavailable) {
		t.Fatalf("forbidden discovery error = %v", err)
	}
	_, err = BuildDiscoverySnapshot(context.Background(), failingReader{err: errors.New("boom")})
	if err == nil || errors.Is(err, ErrDiscoveryUnavailable) {
		t.Fatalf("transient discovery error = %v", err)
	}
}

type failingReader struct{ err error }

func (f failingReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return f.err
}
func (f failingReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return f.err
}

func TestStarterDashboards(t *testing.T) {
	if got := StarterDashboards(DiscoverySnapshot{}); len(got) != 0 {
		t.Fatalf("no nodes must yield no starter dashboards, got %d", len(got))
	}
	snap := DiscoverySnapshot{
		Nodes:       []string{"node-a", "node-b"},
		Namespaces:  []string{"app", "kube-system"},
		Deployments: []WorkloadRef{{Namespace: "app", Name: "web", Replicas: 2, ReadyReplicas: 2}},
		Pods:        []PodRef{{Namespace: "app", Name: "web-1", Node: "node-a", Phase: "Running"}},
		Services:    []ServiceRef{{Namespace: "app", Name: "web"}},
	}
	dashboards := StarterDashboards(snap)
	if len(dashboards) == 0 || len(dashboards) > 20 {
		t.Fatalf("starter dashboard count = %d", len(dashboards))
	}
	levels := map[string]bool{}
	for _, d := range dashboards {
		levels[d.HierarchyLevel] = true
		if !d.Starter || d.UID == "" || d.Folder == "" {
			t.Fatalf("starter dashboard fields missing: %+v", d)
		}
		if err := ValidateDashboard(&d); err != nil {
			t.Fatalf("starter dashboard invalid: %v", err)
		}
	}
	for _, want := range StarterHierarchyLevels {
		if !levels[want] {
			t.Fatalf("starter dashboard missing level %q: %v", want, levels)
		}
	}
	tenantDash := TenantStarterDashboards(snap, "tenant-a")
	if len(tenantDash) == 0 || len(dashboards)+len(tenantDash) > 20 {
		t.Fatalf("tenant + starter must stay <= 20, got %d+%d", len(dashboards), len(tenantDash))
	}
	for _, d := range tenantDash {
		if d.TenantId != "tenant-a" || d.Folder != "tenant-tenant-a" || d.Datasource != "tenant-tenant-a-prometheus" {
			t.Fatalf("tenant dashboard scoping wrong: %+v", d)
		}
		if !strings.HasPrefix(d.DashboardId, "tenant-tenant-a-") {
			t.Fatalf("tenant dashboard id = %q", d.DashboardId)
		}
	}
	if got := TenantStarterDashboards(snap, "bad tenant"); got != nil {
		t.Fatal("invalid tenant must not produce tenant dashboards")
	}
	// Only node observed -> smaller set still includes cluster/node/control-plane/pipeline-health.
	minimal := StarterDashboards(DiscoverySnapshot{Nodes: []string{"n1"}})
	if len(minimal) != 4 {
		t.Fatalf("minimal starter set count = %d", len(minimal))
	}
	if got := StarterFolder(""); got != "monitoring-stack" {
		t.Fatalf("default folder = %q", got)
	}
}
