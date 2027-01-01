// Package discovery implements watch-driven cluster auto-discovery: nodes,
// namespaces, workloads, services, storage classes and CNI/CSI component
// signatures, with a 30-second discovery window and periodic full resync
// (default 600 seconds).
package discovery

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// Known supported component signatures (BR2.3).
var KnownSignatures = []struct {
	Match   []string
	Name    string
	Type    string
	Message string
}{
	{Match: []string{"calico"}, Name: "calico", Type: v1alpha1.ComponentTypeCNI, Message: "Calico CNI detected (supported)"},
	{Match: []string{"cilium", "tetragon"}, Name: "cilium", Type: v1alpha1.ComponentTypeCNI, Message: "Cilium/Tetragon CNI detected (supported)"},
	{Match: []string{"rook-ceph", "ceph-csi", "cephfs", "rbd"}, Name: "rook-ceph", Type: v1alpha1.ComponentTypeCSI, Message: "Rook/Ceph CSI detected (supported)"},
}

// Aggregator maintains the current observed resources and builds
// DiscoverySnapshot status. It applies add/change/delete watch events
// incrementally.
type Aggregator struct {
	mu        sync.RWMutex
	resources map[string]v1alpha1.DiscoveredResource
	version   int64
}

// NewAggregator returns an empty Aggregator.
func NewAggregator() *Aggregator {
	return &Aggregator{resources: map[string]v1alpha1.DiscoveredResource{}}
}

func resourceKey(kind, namespace, name string) string {
	return kind + "|" + namespace + "|" + name
}

// Upsert applies an add or change event; it reports whether the resource set
// changed.
func (a *Aggregator) Upsert(res v1alpha1.DiscoveredResource) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := resourceKey(res.Kind, res.Namespace, res.Name)
	if existing, ok := a.resources[key]; ok && resourceEqual(existing, res) {
		return false
	}
	a.resources[key] = cloneResource(res)
	a.version++
	return true
}

// Delete applies a delete event; it reports whether a resource was removed.
func (a *Aggregator) Delete(kind, namespace, name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := resourceKey(kind, namespace, name)
	if _, ok := a.resources[key]; !ok {
		return false
	}
	delete(a.resources, key)
	a.version++
	return true
}

// Version increments on every add/change/delete.
func (a *Aggregator) Version() int64 {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.version
}

// Resources returns resources sorted deterministically by kind, namespace and name.
func (a *Aggregator) Resources() []v1alpha1.DiscoveredResource {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]v1alpha1.DiscoveredResource, 0, len(a.resources))
	for _, r := range a.resources {
		out = append(out, cloneResource(r))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// BuildSnapshot produces DiscoverySnapshotStatus from current resources.
// Unknown CNI/CSI components are reported unsupported and never fail discovery
// (BR2.3). resyncSeconds <= 0 defaults to 600.
func (a *Aggregator) BuildSnapshot(now time.Time, resyncSeconds int32, snapshotID string) v1alpha1.DiscoverySnapshotStatus {
	if resyncSeconds <= 0 {
		resyncSeconds = v1alpha1.DefaultFullResyncSeconds
	}
	resources := a.Resources()
	components, unknown := DetectComponents(resources)
	message := fmt.Sprintf("discovered %d resources and %d components within the 30s discovery window", len(resources), len(components))
	if len(unknown) > 0 {
		message += fmt.Sprintf("; %d unsupported CNI/CSI component(s) reported without failing discovery", len(unknown))
	}
	conditions := []v1alpha1.OperatorCondition{
		v1alpha1.NewCondition(v1alpha1.ConditionReady, metav1.ConditionTrue, v1alpha1.ReasonDiscoverySucceeded, message, now),
		v1alpha1.NewCondition(v1alpha1.ConditionDiscovery, metav1.ConditionTrue, v1alpha1.ReasonDiscoverySucceeded,
			fmt.Sprintf("%d resources, %d known components, %d unknown components", len(resources), len(components), len(unknown)), now),
	}
	return v1alpha1.DiscoverySnapshotStatus{
		SnapshotId:                snapshotID,
		ObservedAt:                metav1.NewTime(now.UTC()),
		FullResyncIntervalSeconds: resyncSeconds,
		Resources:                 resources,
		Components:                components,
		UnknownComponents:         unknown,
		Conditions:                conditions,
	}
}

// DetectComponents classifies CNI/CSI component candidates from discovered
// resources. Known signatures are marked detected+supported; anything else
// that looks like a CNI/CSI component is returned as detected+unsupported.
func DetectComponents(resources []v1alpha1.DiscoveredResource) (known []v1alpha1.DiscoveredComponent, unknown []v1alpha1.DiscoveredComponent) {
	seenKnown := map[string]bool{}
	seenUnknown := map[string]bool{}
	for _, res := range resources {
		candidates, detectedKnown := componentCandidates(res)
		for _, cand := range candidates {
			lower := strings.ToLower(cand)
			matched := false
			for _, sig := range KnownSignatures {
				if containsAny(lower, sig.Match) {
					matched = true
					if !seenKnown[sig.Name+sig.Type] {
						seenKnown[sig.Name+sig.Type] = true
						known = append(known, v1alpha1.DiscoveredComponent{
							Name:          sig.Name,
							Type:          sig.Type,
							Detected:      true,
							Supported:     true,
							StatusMessage: sig.Message,
						})
					}
					break
				}
			}
			if matched {
				continue
			}
			if detectedKnown || looksLikeComponent(res, cand) {
				compType := componentTypeFor(res, lower)
				name := strings.TrimSpace(cand)
				if name == "" {
					name = res.Name
				}
				if seenUnknown[compType+"/"+name] {
					continue
				}
				seenUnknown[compType+"/"+name] = true
				unknown = append(unknown, v1alpha1.DiscoveredComponent{
					Name:          name,
					Type:          compType,
					Detected:      true,
					Supported:     false,
					StatusMessage: fmt.Sprintf("unsupported %s component %q: reported as unknown without failing discovery", compType, name),
				})
			}
		}
	}
	sort.Slice(known, func(i, j int) bool {
		if known[i].Type != known[j].Type {
			return known[i].Type < known[j].Type
		}
		return known[i].Name < known[j].Name
	})
	sort.Slice(unknown, func(i, j int) bool {
		if unknown[i].Type != unknown[j].Type {
			return unknown[i].Type < unknown[j].Type
		}
		return unknown[i].Name < unknown[j].Name
	})
	return known, unknown
}

func componentCandidates(res v1alpha1.DiscoveredResource) ([]string, bool) {
	var out []string
	explicit := res.Kind == v1alpha1.ResourceKindCNIComponent || res.Kind == v1alpha1.ResourceKindCSIComponent
	if explicit {
		out = append(out, res.Name)
	}
	switch res.Kind {
	case v1alpha1.ResourceKindDaemonSet, v1alpha1.ResourceKindDeployment, v1alpha1.ResourceKindPod, v1alpha1.ResourceKindCNIComponent, v1alpha1.ResourceKindCSIComponent:
		out = append(out, res.Name)
		if res.Labels != nil {
			for _, key := range []string{"k8s-app", "app", "app.kubernetes.io/name", "app.kubernetes.io/component"} {
				if v := res.Labels[key]; v != "" {
					out = append(out, v)
				}
			}
		}
	case v1alpha1.ResourceKindStorageClass:
		if res.Labels != nil {
			if prov := res.Labels["provisioner"]; prov != "" {
				out = append(out, prov)
			}
		}
		// StorageClasses without a provisioner never imply a component.
	}
	return out, explicit
}

func looksLikeComponent(res v1alpha1.DiscoveredResource, candidate string) bool {
	lower := strings.ToLower(candidate)
	if res.Kind == v1alpha1.ResourceKindStorageClass {
		return strings.Contains(lower, "csi") || strings.Contains(lower, "cni")
	}
	if res.Kind == v1alpha1.ResourceKindNode || res.Kind == v1alpha1.ResourceKindNamespace ||
		res.Kind == v1alpha1.ResourceKindService || res.Kind == v1alpha1.ResourceKindPod {
		// Pods are inspected for CNI/CSI names as well.
		if res.Kind != v1alpha1.ResourceKindPod {
			return false
		}
	}
	if strings.Contains(lower, "cni") || strings.Contains(lower, "csi") {
		return true
	}
	return false
}

func componentTypeFor(res v1alpha1.DiscoveredResource, lower string) string {
	if res.Kind == v1alpha1.ResourceKindCSIComponent || strings.Contains(lower, "csi") {
		return v1alpha1.ComponentTypeCSI
	}
	if res.Kind == v1alpha1.ResourceKindCNIComponent || strings.Contains(lower, "cni") {
		return v1alpha1.ComponentTypeCNI
	}
	return v1alpha1.ComponentTypeCNI
}

func containsAny(s string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func resourceEqual(a, b v1alpha1.DiscoveredResource) bool {
	if a.Kind != b.Kind || a.Namespace != b.Namespace || a.Name != b.Name || a.Status != b.Status || a.StatusMessage != b.StatusMessage {
		return false
	}
	if len(a.Labels) != len(b.Labels) {
		return false
	}
	for k, v := range a.Labels {
		if b.Labels[k] != v {
			return false
		}
	}
	return true
}

func cloneResource(in v1alpha1.DiscoveredResource) v1alpha1.DiscoveredResource {
	out := in
	if in.Labels != nil {
		out.Labels = make(map[string]string, len(in.Labels))
		for k, v := range in.Labels {
			out.Labels[k] = v
		}
	}
	return out
}

// IsFresh reports whether observedAt is within the 30-second discovery window
// of now (BR2.1).
func IsFresh(now, observedAt time.Time) bool {
	if observedAt.IsZero() {
		return false
	}
	age := now.Sub(observedAt)
	return age >= -v1alpha1.DiscoveryWindow && age <= v1alpha1.DiscoveryWindow
}
