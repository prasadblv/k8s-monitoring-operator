package monitoring

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"monitoring.platform.io/operator-core/internal/controller"
	"monitoring.platform.io/operator-core/internal/observability"
)

// ErrDiscoveryUnavailable indicates U3's read-only informer cache is not
// synced or the API denied discovery reads (DiscoveryUnavailable condition).
var ErrDiscoveryUnavailable = errors.New("discovery unavailable")

// PodCacheTransform is the U3 metadata-only pod informer transform (PD-3):
// it keeps only ObjectMeta, spec.nodeName and status.phase and drops every
// other spec/status field (containers, volumes, env, resources,
// securityContext, conditions, addresses, ...). Remaining quantitative signals
// come from Prometheus queries, never from a full Pod cache.
func PodCacheTransform(obj interface{}) (interface{}, error) {
	pod, ok := obj.(*corev1.Pod)
	if !ok || pod == nil {
		return obj, nil
	}
	out := &corev1.Pod{
		TypeMeta:   pod.TypeMeta,
		ObjectMeta: *pod.ObjectMeta.DeepCopy(),
		Spec: corev1.PodSpec{
			NodeName: pod.Spec.NodeName,
		},
		Status: corev1.PodStatus{
			Phase: pod.Status.Phase,
		},
	}
	return out, nil
}

// MetadataOnlyTransform retains TypeMeta/ObjectMeta for Nodes and Namespaces
// plus the fields U1 discovery reads: the NodeReady condition on Nodes and
// Status.Phase on Namespaces. All other status/spec blobs are dropped to keep
// the cache memory bounded (PD-3).
func MetadataOnlyTransform(obj interface{}) (interface{}, error) {
	switch o := obj.(type) {
	case *corev1.Node:
		if o == nil {
			return obj, nil
		}
		out := &corev1.Node{TypeMeta: o.TypeMeta, ObjectMeta: *o.ObjectMeta.DeepCopy()}
		for _, c := range o.Status.Conditions {
			if c.Type == corev1.NodeReady {
				out.Status.Conditions = append(out.Status.Conditions, corev1.NodeCondition{
					Type: c.Type, Status: c.Status, Reason: c.Reason, Message: c.Message,
				})
				break
			}
		}
		return out, nil
	case *corev1.Namespace:
		if o == nil {
			return obj, nil
		}
		return &corev1.Namespace{
			TypeMeta:   o.TypeMeta,
			ObjectMeta: *o.ObjectMeta.DeepCopy(),
			Status:     corev1.NamespaceStatus{Phase: o.Status.Phase},
		}, nil
	default:
		return obj, nil
	}
}

// WorkloadCacheTransform retains metadata plus replica/readyReplica counts for
// Deployments, StatefulSets and DaemonSets (PD-3).
func WorkloadCacheTransform(obj interface{}) (interface{}, error) {
	switch o := obj.(type) {
	case *appsv1.Deployment:
		if o == nil {
			return obj, nil
		}
		return &appsv1.Deployment{
			TypeMeta:   o.TypeMeta,
			ObjectMeta: *o.ObjectMeta.DeepCopy(),
			Spec:       appsv1.DeploymentSpec{Replicas: o.Spec.Replicas},
			Status:     appsv1.DeploymentStatus{ReadyReplicas: o.Status.ReadyReplicas, Replicas: o.Status.Replicas},
		}, nil
	case *appsv1.StatefulSet:
		if o == nil {
			return obj, nil
		}
		return &appsv1.StatefulSet{
			TypeMeta:   o.TypeMeta,
			ObjectMeta: *o.ObjectMeta.DeepCopy(),
			Spec:       appsv1.StatefulSetSpec{Replicas: o.Spec.Replicas},
			Status:     appsv1.StatefulSetStatus{ReadyReplicas: o.Status.ReadyReplicas, Replicas: o.Status.Replicas},
		}, nil
	case *appsv1.DaemonSet:
		if o == nil {
			return obj, nil
		}
		return &appsv1.DaemonSet{
			TypeMeta:   o.TypeMeta,
			ObjectMeta: *o.ObjectMeta.DeepCopy(),
			Status:     appsv1.DaemonSetStatus{NumberReady: o.Status.NumberReady, DesiredNumberScheduled: o.Status.DesiredNumberScheduled},
		}, nil
	default:
		return obj, nil
	}
}

// CacheSyncChecker waits for the shared informer cache to sync.
type CacheSyncChecker interface {
	WaitForCacheSync(ctx context.Context) bool
}

// CacheReadyChecker gates discovery on a bounded WaitForCacheSync call and
// records cache sync duration (PD-5, SCD-4).
type CacheReadyChecker struct {
	Cache   CacheSyncChecker
	Timeout time.Duration
	Metrics *Metrics
}

// Wait blocks until the cache syncs or Timeout elapses, returning
// ErrDiscoveryUnavailable on failure. A nil cache fails closed.
func (c *CacheReadyChecker) Wait(ctx context.Context) error {
	if c == nil || c.Cache == nil {
		return fmt.Errorf("%w: informer cache is not configured", ErrDiscoveryUnavailable)
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	ok := c.Cache.WaitForCacheSync(ctx)
	elapsed := time.Since(start).Seconds()
	c.Metrics.ObserveCacheSync(elapsed)
	if !ok {
		return fmt.Errorf("%w: informer cache did not sync within %s", ErrDiscoveryUnavailable, timeout)
	}
	return nil
}

// WorkloadRef is an observed workload with replica counts.
type WorkloadRef struct {
	Namespace     string
	Name          string
	Replicas      int32
	ReadyReplicas int32
}

// PodRef is an observed pod from the metadata-only cache.
type PodRef struct {
	Namespace string
	Name      string
	Node      string
	Phase     string
}

// ServiceRef is an observed Service.
type ServiceRef struct {
	Namespace string
	Name      string
}

// DiscoverySnapshot is the observed cluster resource state that drives starter
// dashboards (no U1 discovery contract dependency).
type DiscoverySnapshot struct {
	Nodes        []string
	Namespaces   []string
	Deployments  []WorkloadRef
	StatefulSets []WorkloadRef
	DaemonSets   []WorkloadRef
	Pods         []PodRef
	Services     []ServiceRef
}

func (s DiscoverySnapshot) HasNodes() bool { return len(s.Nodes) > 0 }

func (s DiscoverySnapshot) HasWorkloads() bool {
	return len(s.Deployments)+len(s.StatefulSets)+len(s.DaemonSets) > 0
}

// BuildDiscoverySnapshot reads observed cluster resources through the
// read-only cache reader. A Forbidden/Unauthorized read is terminal and mapped
// to ErrDiscoveryUnavailable so the stack reports DiscoveryUnavailable.
func BuildDiscoverySnapshot(ctx context.Context, reader client.Reader) (DiscoverySnapshot, error) {
	if reader == nil {
		return DiscoverySnapshot{}, fmt.Errorf("%w: discovery reader is not configured", ErrDiscoveryUnavailable)
	}
	var snap DiscoverySnapshot
	nodes := &corev1.NodeList{}
	if err := reader.List(ctx, nodes); err != nil {
		return DiscoverySnapshot{}, discoveryErr("list nodes", err)
	}
	for i := range nodes.Items {
		snap.Nodes = append(snap.Nodes, nodes.Items[i].Name)
	}
	namespaces := &corev1.NamespaceList{}
	if err := reader.List(ctx, namespaces); err != nil {
		return DiscoverySnapshot{}, discoveryErr("list namespaces", err)
	}
	for i := range namespaces.Items {
		snap.Namespaces = append(snap.Namespaces, namespaces.Items[i].Name)
	}
	deployments := &appsv1.DeploymentList{}
	if err := reader.List(ctx, deployments); err != nil {
		return DiscoverySnapshot{}, discoveryErr("list deployments", err)
	}
	for i := range deployments.Items {
		d := &deployments.Items[i]
		snap.Deployments = append(snap.Deployments, WorkloadRef{
			Namespace: d.Namespace, Name: d.Name,
			Replicas: desiredReplicas(d.Spec.Replicas), ReadyReplicas: d.Status.ReadyReplicas,
		})
	}
	statefulSets := &appsv1.StatefulSetList{}
	if err := reader.List(ctx, statefulSets); err != nil {
		return DiscoverySnapshot{}, discoveryErr("list statefulsets", err)
	}
	for i := range statefulSets.Items {
		s := &statefulSets.Items[i]
		snap.StatefulSets = append(snap.StatefulSets, WorkloadRef{
			Namespace: s.Namespace, Name: s.Name,
			Replicas: desiredReplicas(s.Spec.Replicas), ReadyReplicas: s.Status.ReadyReplicas,
		})
	}
	daemonSets := &appsv1.DaemonSetList{}
	if err := reader.List(ctx, daemonSets); err != nil {
		return DiscoverySnapshot{}, discoveryErr("list daemonsets", err)
	}
	for i := range daemonSets.Items {
		d := &daemonSets.Items[i]
		snap.DaemonSets = append(snap.DaemonSets, WorkloadRef{
			Namespace: d.Namespace, Name: d.Name,
			Replicas: d.Status.DesiredNumberScheduled, ReadyReplicas: d.Status.NumberReady,
		})
	}
	pods := &corev1.PodList{}
	if err := reader.List(ctx, pods); err != nil {
		return DiscoverySnapshot{}, discoveryErr("list pods", err)
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		snap.Pods = append(snap.Pods, PodRef{Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, Phase: string(p.Status.Phase)})
	}
	services := &corev1.ServiceList{}
	if err := reader.List(ctx, services); err != nil {
		return DiscoverySnapshot{}, discoveryErr("list services", err)
	}
	for i := range services.Items {
		s := &services.Items[i]
		snap.Services = append(snap.Services, ServiceRef{Namespace: s.Namespace, Name: s.Name})
	}
	sortSnapshot(&snap)
	return snap, nil
}

func desiredReplicas(replicas *int32) int32 {
	if replicas == nil {
		return 1
	}
	return *replicas
}

func discoveryErr(action string, err error) error {
	if controller.IsTerminal(err) || apierrorsIsForbiddenOrUnauthorized(err) {
		return fmt.Errorf("%w: %s denied: %s", ErrDiscoveryUnavailable, action, observability.Redact(err.Error()))
	}
	return fmt.Errorf("%s: %w", action, err)
}

func apierrorsIsForbiddenOrUnauthorized(err error) bool {
	return controller.ClassifyError(err) == controller.ClassAuthorization
}

func sortSnapshot(s *DiscoverySnapshot) {
	sort.Strings(s.Nodes)
	sort.Strings(s.Namespaces)
	sort.Slice(s.Pods, func(i, j int) bool {
		if s.Pods[i].Namespace == s.Pods[j].Namespace {
			return s.Pods[i].Name < s.Pods[j].Name
		}
		return s.Pods[i].Namespace < s.Pods[j].Namespace
	})
	sort.Slice(s.Services, func(i, j int) bool {
		if s.Services[i].Namespace == s.Services[j].Namespace {
			return s.Services[i].Name < s.Services[j].Name
		}
		return s.Services[i].Namespace < s.Services[j].Namespace
	})
}

// StarterDashboards generates ≤9 starter dashboards for observed resources:
// cluster, node, namespace, workload, service, pod, container, control-plane
// and pipeline-health (BR3.1, SCD-4). It returns nil when no node has been
// observed (discovery not ready; no false starter catalog).
func StarterDashboards(snapshot DiscoverySnapshot) []Dashboard {
	return starterForTenant(snapshot, "")
}

// TenantStarterDashboards generates the tenant-scoped starter variant bound to
// the server-side tenant datasource tenant-<tenantId>-prometheus in folder
// tenant-<tenantId> (BR3.3). Combined starter set stays <= 20 dashboards.
func TenantStarterDashboards(snapshot DiscoverySnapshot, tenantId string) []Dashboard {
	if !ValidTenantId(tenantId) {
		return nil
	}
	return starterForTenant(snapshot, tenantId)
}

func starterForTenant(snapshot DiscoverySnapshot, tenantId string) []Dashboard {
	if !snapshot.HasNodes() {
		return nil
	}
	levels := []string{"cluster", "node"}
	if len(snapshot.Namespaces) > 0 {
		levels = append(levels, "namespace")
	}
	if snapshot.HasWorkloads() {
		levels = append(levels, "workload")
	}
	if len(snapshot.Services) > 0 {
		levels = append(levels, "service")
	}
	if len(snapshot.Pods) > 0 {
		levels = append(levels, "pod", "container")
	}
	levels = append(levels, "control-plane", "pipeline-health")
	out := make([]Dashboard, 0, len(levels))
	for _, level := range levels {
		id := level
		title := starterTitle(level)
		folder := StarterFolder("")
		datasource := "prometheus"
		if tenantId != "" {
			id = fmt.Sprintf("tenant-%s-%s", tenantId, level)
			title = fmt.Sprintf("Tenant %s — %s", tenantId, title)
			folder = StarterFolder(tenantId)
			datasource = fmt.Sprintf("tenant-%s-prometheus", tenantId)
		}
		out = append(out, Dashboard{
			DashboardId:    id,
			UID:            id,
			Title:          title,
			HierarchyLevel: level,
			TenantId:       tenantId,
			Folder:         folder,
			Datasource:     datasource,
			Starter:        true,
			DriftStatus:    "InSync",
			Variables:      starterVariables(snapshot),
		})
	}
	return out
}

func starterVariables(snapshot DiscoverySnapshot) []DashboardVariable {
	vars := []DashboardVariable{
		{Name: "cluster", Values: []string{"cluster"}},
	}
	if len(snapshot.Namespaces) > 0 {
		vars = append(vars, DashboardVariable{Name: "namespace", Values: append([]string(nil), snapshot.Namespaces...)})
	}
	if snapshot.HasWorkloads() {
		var workloads []string
		for _, w := range snapshot.Deployments {
			workloads = append(workloads, w.Namespace+"/"+w.Name)
		}
		for _, w := range snapshot.StatefulSets {
			workloads = append(workloads, w.Namespace+"/"+w.Name)
		}
		for _, w := range snapshot.DaemonSets {
			workloads = append(workloads, w.Namespace+"/"+w.Name)
		}
		sort.Strings(workloads)
		vars = append(vars, DashboardVariable{Name: "workload", Values: workloads})
	}
	if len(snapshot.Pods) > 0 {
		pods := make([]string, 0, len(snapshot.Pods))
		for _, p := range snapshot.Pods {
			pods = append(pods, p.Namespace+"/"+p.Name)
		}
		vars = append(vars, DashboardVariable{Name: "pod", Values: pods})
	}
	return vars
}

// ensure metav1 import is used for future object builders in this package.
var _ = metav1.Now
