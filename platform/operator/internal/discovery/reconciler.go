package discovery

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/controller"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// SnapshotName is the singleton DiscoverySnapshot name.
const SnapshotName = "cluster"

// Reconciler performs watch-driven discovery and writes DiscoverySnapshot
// status. Watches enqueue reconciles immediately; RequeueAfter implements the
// periodic full resync.
type Reconciler struct {
	client.Client
	Recorder     record.EventRecorder
	Clock        ports.Clock
	Metrics      *observability.Metrics
	Log          logr.Logger
	SnapshotName string
	IDGenerator  func() string
}

// Reconcile lists cluster resources, builds a DiscoverySnapshot and records
// conditions/events. Unknown CNI/CSI components never fail discovery.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	start := time.Now()
	clock := r.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	metrics := r.Metrics
	if metrics == nil {
		metrics = observability.DefaultMetrics()
	}
	name := r.SnapshotName
	if name == "" {
		name = SnapshotName
	}
	if req.Name != "" {
		name = req.Name
	}
	defer func() {
		metrics.DiscoverySyncDuration.Observe(time.Since(start).Seconds())
	}()

	snapshot := &v1alpha1.DiscoverySnapshot{}
	err := r.Client.Get(ctx, types.NamespacedName{Name: name}, snapshot)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get DiscoverySnapshot %s: %w", name, err)
		}
		snapshot = &v1alpha1.DiscoverySnapshot{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "DiscoverySnapshot"},
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       v1alpha1.DiscoverySnapshotSpec{FullResyncIntervalSeconds: v1alpha1.DefaultFullResyncSeconds},
		}
		if err := r.Client.Create(ctx, snapshot); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				return ctrl.Result{}, fmt.Errorf("create DiscoverySnapshot %s: %w", name, err)
			}
			if getErr := r.Client.Get(ctx, types.NamespacedName{Name: name}, snapshot); getErr != nil {
				return ctrl.Result{}, fmt.Errorf("re-read DiscoverySnapshot %s: %w", name, getErr)
			}
		}
	}

	resync := snapshot.Spec.EffectiveResyncSeconds()
	if snapshot.Spec.FullResyncIntervalSeconds < 0 {
		reason := fmt.Sprintf("fullResyncIntervalSeconds %d is invalid; defaulting to %d", snapshot.Spec.FullResyncIntervalSeconds, v1alpha1.DefaultFullResyncSeconds)
		r.setFailure(ctx, snapshot, "InvalidResyncInterval", reason, clock.Now())
		return ctrl.Result{}, nil
	}

	resources, err := r.listResources(ctx)
	if err != nil {
		reasonCode := controller.ClassifyError(err)
		wrapped := fmt.Errorf("discovery list resources: %w", err)
		if r.Log.GetSink() != nil {
			r.Log.Error(wrapped, "discovery failed", "errorKind", reasonCode.String(), "namespace", req.Namespace, "name", req.Name)
		}
		r.setFailure(ctx, snapshot, "DiscoveryFailed", observability.Redact(wrapped.Error())+"; check operator RBAC and API server availability and retry", clock.Now())
		metrics.DiscoveryUnknownComponents.Set(0)
		if controller.IsTerminal(err) {
			// Authorization/validation failures stop indefinite retry (BR7.3).
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, wrapped
	}

	agg := NewAggregator()
	for _, res := range resources {
		agg.Upsert(res)
	}
	snapshotID := ""
	if r.IDGenerator != nil {
		snapshotID = r.IDGenerator()
	} else {
		snapshotID = observability.NewID("snap")
	}
	status := agg.BuildSnapshot(clock.Now(), resync, snapshotID)
	status.ObservedGeneration = snapshot.Generation
	status.FullResyncIntervalSeconds = resync
	snapshot.Status = status
	if err := r.Client.Status().Update(ctx, snapshot); err != nil {
		return ctrl.Result{}, fmt.Errorf("update DiscoverySnapshot %s status: %w", name, err)
	}
	counts := map[string]int{}
	for _, res := range status.Resources {
		counts[res.Kind]++
	}
	for kind, count := range counts {
		metrics.DiscoveryResources.WithLabelValues(kind).Set(float64(count))
	}
	metrics.DiscoveryUnknownComponents.Set(float64(len(status.UnknownComponents)))
	if r.Recorder != nil {
		r.Recorder.Eventf(snapshot, corev1.EventTypeNormal, v1alpha1.ReasonDiscoverySucceeded,
			"discovered %d resources and %d components within the 30s discovery window (%d unknown components reported unsupported)",
			len(status.Resources), len(status.Components), len(status.UnknownComponents))
	}
	return ctrl.Result{RequeueAfter: time.Duration(resync) * time.Second}, nil
}

func (r *Reconciler) setFailure(ctx context.Context, snapshot *v1alpha1.DiscoverySnapshot, reason, message string, now time.Time) {
	conds := append([]v1alpha1.OperatorCondition(nil), snapshot.Status.Conditions...)
	conds, _ = v1alpha1.SetCondition(conds, v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, reason, observability.Redact(message), now))
	if !IsFresh(now, snapshot.Status.ObservedAt.Time) && !snapshot.Status.ObservedAt.IsZero() {
		conds, _ = v1alpha1.SetCondition(conds, v1alpha1.NewCondition(v1alpha1.ConditionDiscovery, metav1.ConditionFalse, v1alpha1.ReasonDiscoveryStale,
			"last successful discovery is older than the 30s discovery window", now))
	}
	snapshot.Status.Conditions = conds
	snapshot.Status.ObservedGeneration = snapshot.Generation
	if snapshot.UID != "" || snapshot.CreationTimestamp.IsZero() {
		if err := r.Client.Status().Update(ctx, snapshot); err != nil && r.Log.GetSink() != nil {
			r.Log.Error(err, "failed to record discovery failure condition", "name", snapshot.Name)
		}
	}
	if r.Recorder != nil {
		r.Recorder.Eventf(snapshot, corev1.EventTypeWarning, reason, "%s", observability.Redact(message))
	}
}

func (r *Reconciler) listResources(ctx context.Context) ([]v1alpha1.DiscoveredResource, error) {
	var out []v1alpha1.DiscoveredResource

	nodes := &corev1.NodeList{}
	if err := r.Client.List(ctx, nodes); err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	for i := range nodes.Items {
		n := &nodes.Items[i]
		out = append(out, v1alpha1.DiscoveredResource{
			Kind:   v1alpha1.ResourceKindNode,
			Name:   n.Name,
			Status: nodeStatus(n),
			Labels: copyLabels(n.Labels),
		})
	}

	namespaces := &corev1.NamespaceList{}
	if err := r.Client.List(ctx, namespaces); err != nil {
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	for i := range namespaces.Items {
		ns := &namespaces.Items[i]
		out = append(out, v1alpha1.DiscoveredResource{
			Kind:   v1alpha1.ResourceKindNamespace,
			Name:   ns.Name,
			Status: string(ns.Status.Phase),
			Labels: copyLabels(ns.Labels),
		})
	}

	deployments := &appsv1.DeploymentList{}
	if err := r.Client.List(ctx, deployments); err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}
	for i := range deployments.Items {
		d := &deployments.Items[i]
		desired := int32(1)
		if d.Spec.Replicas != nil {
			desired = *d.Spec.Replicas
		}
		out = append(out, v1alpha1.DiscoveredResource{
			Kind:          v1alpha1.ResourceKindDeployment,
			Namespace:     d.Namespace,
			Name:          d.Name,
			Status:        fmt.Sprintf("%d/%d ready", d.Status.ReadyReplicas, desired),
			StatusMessage: fmt.Sprintf("deployment %s/%s ready replicas %d of %d", d.Namespace, d.Name, d.Status.ReadyReplicas, desired),
			Labels:        copyLabels(d.Labels),
		})
	}

	statefulSets := &appsv1.StatefulSetList{}
	if err := r.Client.List(ctx, statefulSets); err != nil {
		return nil, fmt.Errorf("list statefulsets: %w", err)
	}
	for i := range statefulSets.Items {
		s := &statefulSets.Items[i]
		desired := int32(1)
		if s.Spec.Replicas != nil {
			desired = *s.Spec.Replicas
		}
		out = append(out, v1alpha1.DiscoveredResource{
			Kind:      v1alpha1.ResourceKindStatefulSet,
			Namespace: s.Namespace,
			Name:      s.Name,
			Status:    fmt.Sprintf("%d/%d ready", s.Status.ReadyReplicas, desired),
			Labels:    copyLabels(s.Labels),
		})
	}

	daemonSets := &appsv1.DaemonSetList{}
	if err := r.Client.List(ctx, daemonSets); err != nil {
		return nil, fmt.Errorf("list daemonsets: %w", err)
	}
	for i := range daemonSets.Items {
		ds := &daemonSets.Items[i]
		out = append(out, v1alpha1.DiscoveredResource{
			Kind:      v1alpha1.ResourceKindDaemonSet,
			Namespace: ds.Namespace,
			Name:      ds.Name,
			Status:    fmt.Sprintf("%d/%d ready", ds.Status.NumberReady, ds.Status.DesiredNumberScheduled),
			Labels:    copyLabels(ds.Labels),
		})
	}

	pods := &corev1.PodList{}
	if err := r.Client.List(ctx, pods); err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		out = append(out, v1alpha1.DiscoveredResource{
			Kind:      v1alpha1.ResourceKindPod,
			Namespace: p.Namespace,
			Name:      p.Name,
			Status:    string(p.Status.Phase),
			Labels:    copyLabels(p.Labels),
		})
	}

	services := &corev1.ServiceList{}
	if err := r.Client.List(ctx, services); err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}
	for i := range services.Items {
		svc := &services.Items[i]
		out = append(out, v1alpha1.DiscoveredResource{
			Kind:      v1alpha1.ResourceKindService,
			Namespace: svc.Namespace,
			Name:      svc.Name,
			Status:    string(svc.Spec.Type),
			Labels:    copyLabels(svc.Labels),
		})
	}

	storageClasses := &storagev1.StorageClassList{}
	if err := r.Client.List(ctx, storageClasses); err != nil {
		return nil, fmt.Errorf("list storageclasses: %w", err)
	}
	for i := range storageClasses.Items {
		sc := &storageClasses.Items[i]
		labels := copyLabels(sc.Labels)
		if labels == nil {
			labels = map[string]string{}
		}
		labels["provisioner"] = sc.Provisioner
		out = append(out, v1alpha1.DiscoveredResource{
			Kind:   v1alpha1.ResourceKindStorageClass,
			Name:   sc.Name,
			Status: sc.Provisioner,
			Labels: labels,
		})
	}
	return out, nil
}

func nodeStatus(n *corev1.Node) string {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			if c.Status == corev1.ConditionTrue {
				return "Ready"
			}
			return "NotReady"
		}
	}
	return "Unknown"
}

func copyLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// SetupWithManager registers watches on every discovered resource type so
// add/change/delete events trigger an immediate snapshot update (BR2.2).
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.SnapshotName == "" {
		r.SnapshotName = SnapshotName
	}
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("operator-core-discovery")
	}
	if r.Clock == nil {
		r.Clock = ports.RealClock{}
	}
	if r.Metrics == nil {
		r.Metrics = observability.DefaultMetrics()
	}
	if r.Log.GetSink() == nil {
		r.Log = mgr.GetLogger().WithName("discovery")
	}
	mapToSnapshot := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: r.SnapshotName}}}
	})
	return ctrl.NewControllerManagedBy(mgr).
		Named("discovery").
		For(&v1alpha1.DiscoverySnapshot{}).
		Watches(&corev1.Node{}, mapToSnapshot).
		Watches(&corev1.Namespace{}, mapToSnapshot).
		Watches(&appsv1.Deployment{}, mapToSnapshot).
		Watches(&appsv1.StatefulSet{}, mapToSnapshot).
		Watches(&appsv1.DaemonSet{}, mapToSnapshot).
		Watches(&corev1.Pod{}, mapToSnapshot).
		Watches(&corev1.Service{}, mapToSnapshot).
		Watches(&storagev1.StorageClass{}, mapToSnapshot).
		Complete(r)
}
