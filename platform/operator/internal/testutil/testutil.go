// Package testutil provides builders, fakes and fixtures shared by U1 unit
// tests. Fixtures contain no secrets and every test owns its own data.
package testutil

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Scheme returns a runtime scheme with core Kubernetes and U1 types.
func Scheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	_ = v1alpha1.AddToScheme(s)
	return s
}

// Builder helpers for CRs.

// OperatorConfigBuilder builds OperatorConfig resources.
type OperatorConfigBuilder struct {
	cfg *v1alpha1.OperatorConfig
}

// NewOperatorConfig starts a builder with normal mode.
func NewOperatorConfig(name string) *OperatorConfigBuilder {
	return &OperatorConfigBuilder{cfg: &v1alpha1.OperatorConfig{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "OperatorConfig"},
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			UID:        types.UID("uid-" + name),
			Generation: 1,
		},
		Spec: v1alpha1.OperatorConfigSpec{Mode: v1alpha1.OperatorConfigModeNormal},
	}}
}

// Mode sets spec.mode.
func (b *OperatorConfigBuilder) Mode(m v1alpha1.OperatorConfigMode) *OperatorConfigBuilder {
	b.cfg.Spec.Mode = m
	return b
}

// Deletion requests explicit deletion with the given reason and acknowledgement.
func (b *OperatorConfigBuilder) Deletion(reason string, ack bool) *OperatorConfigBuilder {
	b.cfg.Spec.DeletionRequested = true
	b.cfg.Spec.DeletionReason = reason
	b.cfg.Spec.DeletionConsequencesAcknowledged = ack
	return b
}

// DecisionID sets spec.deletionDecisionId.
func (b *OperatorConfigBuilder) DecisionID(id string) *OperatorConfigBuilder {
	b.cfg.Spec.DeletionDecisionId = id
	return b
}

// Generation sets metadata.generation.
func (b *OperatorConfigBuilder) Generation(g int64) *OperatorConfigBuilder {
	b.cfg.Generation = g
	return b
}

// Actor sets the requester annotation.
func (b *OperatorConfigBuilder) Actor(actor string) *OperatorConfigBuilder {
	if b.cfg.Annotations == nil {
		b.cfg.Annotations = map[string]string{}
	}
	b.cfg.Annotations["monitoring.platform.io/requested-by"] = actor
	return b
}

// Build returns the OperatorConfig.
func (b *OperatorConfigBuilder) Build() *v1alpha1.OperatorConfig { return b.cfg }

// ManagedClusterBuilder builds ManagedCluster resources.
type ManagedClusterBuilder struct {
	mc *v1alpha1.ManagedCluster
}

// NewManagedCluster starts a valid builder.
func NewManagedCluster(name string) *ManagedClusterBuilder {
	return &ManagedClusterBuilder{mc: &v1alpha1.ManagedCluster{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "ManagedCluster"},
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			UID:        types.UID("uid-" + name),
			Generation: 1,
		},
		Spec: v1alpha1.ManagedClusterSpec{
			ClusterId:             "cluster-001",
			KubernetesVersion:     "1.30.0",
			OperatorVersion:       "0.1.0-alpha.1",
			AggregationApiVersion: v1alpha1.AggregationAPIVersion,
			Labels:                map[string]string{"region": "test"},
		},
	}}
}

// ClusterID sets spec.clusterId.
func (b *ManagedClusterBuilder) ClusterID(id string) *ManagedClusterBuilder {
	b.mc.Spec.ClusterId = id
	return b
}

// KubernetesVersion sets spec.kubernetesVersion.
func (b *ManagedClusterBuilder) KubernetesVersion(v string) *ManagedClusterBuilder {
	b.mc.Spec.KubernetesVersion = v
	return b
}

// OperatorVersion sets spec.operatorVersion.
func (b *ManagedClusterBuilder) OperatorVersion(v string) *ManagedClusterBuilder {
	b.mc.Spec.OperatorVersion = v
	return b
}

// Generation sets metadata.generation.
func (b *ManagedClusterBuilder) Generation(g int64) *ManagedClusterBuilder {
	b.mc.Generation = g
	return b
}

// Build returns the ManagedCluster.
func (b *ManagedClusterBuilder) Build() *v1alpha1.ManagedCluster { return b.mc }

// UpgradeRecordBuilder builds UpgradeRecord resources.
type UpgradeRecordBuilder struct {
	rec *v1alpha1.UpgradeRecord
}

// NewUpgradeRecord starts a Pending upgrade record.
func NewUpgradeRecord(name, from, to string) *UpgradeRecordBuilder {
	return &UpgradeRecordBuilder{rec: &v1alpha1.UpgradeRecord{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "UpgradeRecord"},
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			UID:        types.UID("uid-" + name),
			Generation: 1,
		},
		Spec:   v1alpha1.UpgradeRecordSpec{UpgradeId: "upg-" + name, FromVersion: from, ToVersion: to},
		Status: v1alpha1.UpgradeRecordStatus{Phase: v1alpha1.UpgradePhasePending, SmokeCheckResult: v1alpha1.SmokeCheckNotRun},
	}}
}

// Build returns the UpgradeRecord.
func (b *UpgradeRecordBuilder) Build() *v1alpha1.UpgradeRecord { return b.rec }

// DiscoveryFixtureResources returns representative discovered resources
// including known Calico/Cilium/Rook-Ceph signatures and unknown CNI/CSI ones.
func DiscoveryFixtureResources() []v1alpha1.DiscoveredResource {
	return []v1alpha1.DiscoveredResource{
		{Kind: v1alpha1.ResourceKindNode, Name: "node-1", Status: "Ready"},
		{Kind: v1alpha1.ResourceKindNamespace, Name: "default", Status: "Active"},
		{Kind: v1alpha1.ResourceKindDeployment, Namespace: "app", Name: "web", Status: "1/1 ready"},
		{Kind: v1alpha1.ResourceKindDaemonSet, Namespace: "kube-system", Name: "calico-node", Status: "2/2 ready", Labels: map[string]string{"k8s-app": "calico-node"}},
		{Kind: v1alpha1.ResourceKindDeployment, Namespace: "kube-system", Name: "cilium-operator", Status: "1/1 ready"},
		{Kind: v1alpha1.ResourceKindDeployment, Namespace: "rook-ceph", Name: "rook-ceph-csi", Status: "1/1 ready"},
		{Kind: v1alpha1.ResourceKindStorageClass, Name: "fast", Status: "rook-ceph.rbd.csi.ceph.com", Labels: map[string]string{"provisioner": "rook-ceph.rbd.csi.ceph.com"}},
		{Kind: v1alpha1.ResourceKindCNIComponent, Name: "acme-cni", Status: "Running"},
		{Kind: v1alpha1.ResourceKindCSIComponent, Name: "vendor-csi", Status: "Running"},
	}
}

// AdmissionRequest builds a valid CREATE AdmissionRequest for a pod with an
// optional annotation/label free JSON object.
func AdmissionRequest(uid, ns, name, image string) *admissionv1.AdmissionRequest {
	obj := fmt.Sprintf(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":%q,"namespace":%q},"spec":{"containers":[{"name":"app","image":%q}]}}`, name, ns, image)
	dry := false
	return &admissionv1.AdmissionRequest{
		UID:       types.UID(uid),
		Kind:      metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"},
		Resource:  metav1.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"},
		Name:      name,
		Namespace: ns,
		Operation: admissionv1.Create,
		Object:    runtime.RawExtension{Raw: []byte(obj)},
		DryRun:    &dry,
		UserInfo: authenticationv1.UserInfo{
			Username: "system:serviceaccount:default:deployer",
			Groups:   []string{"system:serviceaccounts"},
		},
	}
}

// FakeEvaluator is a configurable ports.DecisionEvaluator.
type FakeEvaluator struct {
	mu      sync.Mutex
	Result  ports.EvaluationResult
	Err     error
	Delay   time.Duration
	Block   <-chan struct{}
	Panic   bool
	Calls   int64
	LastReq ports.EvaluationRequest
}

// NewAllowEvaluator returns an evaluator that allows with a reason.
func NewAllowEvaluator(reason string) *FakeEvaluator {
	return &FakeEvaluator{Result: ports.EvaluationResult{Allowed: true, Reason: reason, PolicyId: "policy-allow"}}
}

// NewDenyEvaluator returns an evaluator that denies with a reason.
func NewDenyEvaluator(reason string) *FakeEvaluator {
	return &FakeEvaluator{Result: ports.EvaluationResult{Allowed: false, Reason: reason, PolicyId: "policy-deny"}}
}

// Evaluate implements ports.DecisionEvaluator.
func (f *FakeEvaluator) Evaluate(ctx context.Context, req ports.EvaluationRequest) (ports.EvaluationResult, error) {
	atomic.AddInt64(&f.Calls, 1)
	f.mu.Lock()
	f.LastReq = req
	result, err, delay, block, doPanic := f.Result, f.Err, f.Delay, f.Block, f.Panic
	f.mu.Unlock()
	if doPanic {
		panic("evaluator boom")
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ports.EvaluationResult{}, ctx.Err()
		}
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ports.EvaluationResult{}, ctx.Err()
		}
	}
	return result, err
}

// FakeAuditStore is an in-memory ports.AuditStore that can fail on demand.
type FakeAuditStore struct {
	mu       sync.Mutex
	Entries  []ports.AuditEntry
	FailErr  error
	Delay    time.Duration
	FailOnce bool
	failed   bool
}

// Append records an entry unless a failure is configured.
func (f *FakeAuditStore) Append(ctx context.Context, e ports.AuditEntry) (ports.AuditReceipt, error) {
	f.mu.Lock()
	failErr, delay, failOnce, alreadyFailed := f.FailErr, f.Delay, f.FailOnce, f.failed
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ports.AuditReceipt{}, ctx.Err()
		}
	}
	if failErr != nil && (!failOnce || !alreadyFailed) {
		f.mu.Lock()
		f.failed = true
		f.mu.Unlock()
		return ports.AuditReceipt{}, failErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	seq := int64(len(f.Entries) + 1)
	f.Entries = append(f.Entries, e)
	return ports.AuditReceipt{DecisionId: e.DecisionId, ReplicaId: "fake-replica", SegmentSequence: seq}, nil
}

// Verify succeeds.
func (f *FakeAuditStore) Verify(context.Context) error { return nil }

// Recorded returns a copy of recorded entries.
func (f *FakeAuditStore) Recorded() []ports.AuditEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ports.AuditEntry, len(f.Entries))
	copy(out, f.Entries)
	return out
}

// FakeRecorder returns a recorder and a channel of formatted events.
func FakeRecorder() (*record.FakeRecorder, chan string) {
	fr := record.NewFakeRecorder(64)
	return fr, fr.Events
}

// DrainEvents returns currently buffered event strings.
func DrainEvents(events chan string) []string {
	var out []string
	for {
		select {
		case e := <-events:
			out = append(out, e)
		default:
			return out
		}
	}
}

// HasEvent reports whether any buffered event contains substr.
func HasEvent(events chan string) func(substr string) bool {
	collected := DrainEvents(events)
	return func(substr string) bool {
		for _, e := range collected {
			if contains(e, substr) {
				return true
			}
		}
		return false
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
