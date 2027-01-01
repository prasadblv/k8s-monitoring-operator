package controller

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

// CRDObjectLister supplies typed collections for Contract 7 crdObjects.
type CRDObjectLister interface {
	ListCRDObjects(ctx context.Context) (v1alpha1.CRDObjects, error)
}

// StatusProjector builds the read-only Contract 7 OperatorStatus from
// ManagedCluster, DiscoverySnapshot, CRD objects and the operator's readiness.
// It performs reads only — it never writes to this or any other cluster.
type StatusProjector struct {
	Client                client.Client
	ClusterID             string
	AggregationAPIVersion string
	OperatorVersion       string
	Leader                func() bool
	Clock                 ports.Clock
	CRDObjects            CRDObjectLister
}

// GetOperatorStatus implements admission.StatusProvider.
func (p *StatusProjector) GetOperatorStatus(ctx context.Context) (*v1alpha1.OperatorStatus, error) {
	if p.Client == nil {
		return nil, fmt.Errorf("status projector has no client")
	}
	clusterList := &v1alpha1.ManagedClusterList{}
	if err := p.Client.List(ctx, clusterList); err != nil {
		return nil, fmt.Errorf("list ManagedCluster: %w", err)
	}
	mc := selectManagedCluster(clusterList.Items)

	status := &v1alpha1.OperatorStatus{
		OperatorVersion:       p.OperatorVersion,
		OperatorStatus:        "Pending",
		Leader:                p.Leader != nil && p.Leader(),
		ObservedGeneration:    0,
		ClusterId:             p.ClusterID,
		AggregationAPIVersion: p.AggregationAPIVersion,
		CrdObjects:            emptyCRDObjects(),
		Clusters:              []v1alpha1.ClusterStatus{},
		Workloads:             []v1alpha1.WorkloadStatus{},
		Conditions:            []v1alpha1.OperatorCondition{},
	}
	if status.ClusterId == "" {
		status.ClusterId = "unknown"
	}
	for i := range clusterList.Items {
		item := &clusterList.Items[i]
		status.Clusters = append(status.Clusters, v1alpha1.ClusterStatus{
			ClusterId:             item.Spec.ClusterId,
			Name:                  item.Name,
			Status:                displayStatus(item.Status.Status),
			AggregationAPIVersion: item.Spec.AggregationApiVersion,
		})
	}
	if mc != nil {
		status.OperatorStatus = displayStatus(mc.Status.Status)
		status.ObservedGeneration = mc.Status.ObservedGeneration
		if mc.Spec.ClusterId != "" {
			status.ClusterId = mc.Spec.ClusterId
		}
		if mc.Spec.AggregationApiVersion != "" {
			status.AggregationAPIVersion = mc.Spec.AggregationApiVersion
		}
		if mc.Spec.OperatorVersion != "" {
			status.OperatorVersion = mc.Spec.OperatorVersion
		}
		if len(mc.Status.Conditions) > 0 {
			status.Conditions = toOperatorConditions(mc.Status.Conditions)
		}
	}
	if status.OperatorVersion == "" {
		status.OperatorVersion = "unknown"
	}
	if status.AggregationAPIVersion == "" {
		status.AggregationAPIVersion = v1alpha1.AggregationAPIVersion
	}

	// Workloads from the latest DiscoverySnapshot (read-only).
	snaps := &v1alpha1.DiscoverySnapshotList{}
	if err := p.Client.List(ctx, snaps); err == nil {
		latest := latestSnapshot(snaps.Items)
		if latest != nil {
			status.Workloads = workloadsFromSnapshot(status.ClusterId, latest)
		}
	}

	var crd v1alpha1.CRDObjects
	var err error
	if p.CRDObjects != nil {
		crd, err = p.CRDObjects.ListCRDObjects(ctx)
	} else {
		crd, err = NewDefaultCRDObjectLister(p.Client).ListCRDObjects(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("list CRD objects: %w", err)
	}
	status.CrdObjects = normalizeCRDObjects(crd)
	return status, nil
}

func selectManagedCluster(items []v1alpha1.ManagedCluster) *v1alpha1.ManagedCluster {
	for i := range items {
		if items[i].Name == v1alpha1.ManagedClusterDefaultName {
			return &items[i]
		}
	}
	if len(items) > 0 {
		return &items[0]
	}
	return nil
}

func latestSnapshot(items []v1alpha1.DiscoverySnapshot) *v1alpha1.DiscoverySnapshot {
	if len(items) == 0 {
		return nil
	}
	best := &items[0]
	for i := range items {
		if items[i].Status.ObservedAt.After(best.Status.ObservedAt.Time) {
			best = &items[i]
		}
	}
	return best
}

func workloadsFromSnapshot(clusterID string, snap *v1alpha1.DiscoverySnapshot) []v1alpha1.WorkloadStatus {
	out := []v1alpha1.WorkloadStatus{}
	for _, res := range snap.Status.Resources {
		switch res.Kind {
		case v1alpha1.ResourceKindDeployment, v1alpha1.ResourceKindStatefulSet, v1alpha1.ResourceKindDaemonSet, v1alpha1.ResourceKindPod:
		default:
			continue
		}
		tenant := ""
		cpu, mem, risk, replicas := "unknown", "unknown", "unknown", "unknown"
		if res.Labels != nil {
			if v := res.Labels["monitoring.platform.io/tenant"]; v != "" {
				tenant = v
			}
			if v := res.Labels["monitoring.platform.io/cpu"]; v != "" {
				cpu = v
			}
			if v := res.Labels["monitoring.platform.io/memory"]; v != "" {
				mem = v
			}
			if v := res.Labels["monitoring.platform.io/risk"]; v != "" {
				risk = v
			}
			if v := res.Labels["monitoring.platform.io/replicas"]; v != "" {
				replicas = v
			}
		}
		pod := ""
		if res.Kind == v1alpha1.ResourceKindPod {
			pod = res.Name
		}
		out = append(out, v1alpha1.WorkloadStatus{
			ClusterId: clusterID,
			TenantId:  tenant,
			Namespace: res.Namespace,
			Name:      res.Name,
			Pod:       pod,
			Replicas:  replicas,
			Ready:     res.Status,
			CPU:       cpu,
			Mem:       mem,
			Risk:      risk,
		})
	}
	return out
}

func emptyCRDObjects() v1alpha1.CRDObjects {
	return v1alpha1.CRDObjects{
		Tenants:                   []map[string]interface{}{},
		MonitoringStacks:          []map[string]interface{}{},
		OtelCollectors:            []map[string]interface{}{},
		SecurityPolicies:          []map[string]interface{}{},
		VulnerabilityGatePolicies: []map[string]interface{}{},
	}
}

func normalizeCRDObjects(in v1alpha1.CRDObjects) v1alpha1.CRDObjects {
	out := in
	if out.Tenants == nil {
		out.Tenants = []map[string]interface{}{}
	}
	if out.MonitoringStacks == nil {
		out.MonitoringStacks = []map[string]interface{}{}
	}
	if out.OtelCollectors == nil {
		out.OtelCollectors = []map[string]interface{}{}
	}
	if out.SecurityPolicies == nil {
		out.SecurityPolicies = []map[string]interface{}{}
	}
	if out.VulnerabilityGatePolicies == nil {
		out.VulnerabilityGatePolicies = []map[string]interface{}{}
	}
	return out
}

// DefaultCRDObjectLister lists platform CRD objects read-only. Missing
// optional CRDs (for example SecurityPolicy owned by U5) return empty
// collections rather than failing the status projection.
type DefaultCRDObjectLister struct {
	Client client.Client
}

// NewDefaultCRDObjectLister builds the default lister.
func NewDefaultCRDObjectLister(c client.Client) *DefaultCRDObjectLister {
	return &DefaultCRDObjectLister{Client: c}
}

// ListCRDObjects lists read-only summaries of platform CRDs.
func (l *DefaultCRDObjectLister) ListCRDObjects(ctx context.Context) (v1alpha1.CRDObjects, error) {
	out := emptyCRDObjects()
	tenants := &v1alpha1.TenantList{}
	if err := l.Client.List(ctx, tenants); err != nil {
		if !isOptionalListError(err) {
			return out, fmt.Errorf("list tenants: %w", err)
		}
	} else {
		for i := range tenants.Items {
			t := &tenants.Items[i]
			out.Tenants = append(out.Tenants, map[string]interface{}{
				"name":               t.Name,
				"phase":              t.Status.Phase,
				"observedGeneration": t.Status.ObservedGeneration,
			})
		}
	}
	stacks := &v1alpha1.MonitoringStackList{}
	if err := l.Client.List(ctx, stacks); err != nil {
		if !isOptionalListError(err) {
			return out, fmt.Errorf("list monitoringStacks: %w", err)
		}
	} else {
		for i := range stacks.Items {
			s := &stacks.Items[i]
			out.MonitoringStacks = append(out.MonitoringStacks, map[string]interface{}{
				"name":      s.Name,
				"namespace": s.Namespace,
				"phase":     s.Status.Phase,
			})
		}
	}
	collectors := &v1alpha1.OTelCollectorList{}
	if err := l.Client.List(ctx, collectors); err != nil {
		if !isOptionalListError(err) {
			return out, fmt.Errorf("list otelCollectors: %w", err)
		}
	} else {
		for i := range collectors.Items {
			c := &collectors.Items[i]
			out.OtelCollectors = append(out.OtelCollectors, map[string]interface{}{
				"name":      c.Name,
				"namespace": c.Namespace,
				"phase":     c.Status.Phase,
			})
		}
	}
	policies := &v1alpha1.VulnerabilityGatePolicyList{}
	if err := l.Client.List(ctx, policies); err != nil {
		if !isOptionalListError(err) {
			return out, fmt.Errorf("list vulnerabilityGatePolicies: %w", err)
		}
	} else {
		for i := range policies.Items {
			p := &policies.Items[i]
			out.VulnerabilityGatePolicies = append(out.VulnerabilityGatePolicies, map[string]interface{}{
				"name":     p.Name,
				"phase":    p.Status.Phase,
				"severity": p.Spec.MaxSeverity,
			})
		}
	}
	// SecurityPolicy is owned by U5 and may not be installed.
	secList := &unstructured.UnstructuredList{}
	secList.SetGroupVersionKind(schema.GroupVersionKind{Group: v1alpha1.GroupName, Version: "v1alpha1", Kind: "SecurityPolicyList"})
	if err := l.Client.List(ctx, secList); err == nil {
		for i := range secList.Items {
			item := secList.Items[i]
			out.SecurityPolicies = append(out.SecurityPolicies, map[string]interface{}{
				"name":      item.GetName(),
				"namespace": item.GetNamespace(),
			})
		}
	} else if !isOptionalListError(err) {
		return out, fmt.Errorf("list securityPolicies: %w", err)
	}
	return out, nil
}

// isOptionalListError reports whether a list failure means the CRD is not
// installed (owned by another unit, for example SecurityPolicy). Forbidden is
// deliberately NOT optional: an authorization failure on a CRD this unit owns
// or is granted must surface explicitly (BR3.3/BR7.3), never come back as a
// silently empty collection.
func isOptionalListError(err error) bool {
	return apimeta.IsNoMatchError(err) || apierrors.IsNotFound(err)
}

func toOperatorConditions(in []metav1.Condition) []v1alpha1.OperatorCondition {
	out := make([]v1alpha1.OperatorCondition, 0, len(in))
	for _, c := range in {
		out = append(out, v1alpha1.OperatorCondition{
			Type:               c.Type,
			Status:             c.Status,
			Reason:             c.Reason,
			Message:            c.Message,
			LastTransitionTime: c.LastTransitionTime,
		})
	}
	return out
}
