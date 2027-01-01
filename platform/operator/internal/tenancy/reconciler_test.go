package tenancy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func fullTenant(name string, namespaces ...string) *v1alpha1.Tenant {
	return &v1alpha1.Tenant{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Tenant"},
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name), Generation: 1},
		Spec: v1alpha1.TenantSpec{
			Namespaces: namespaces,
			Quotas: &v1alpha1.TenantQuotas{
				CPU: "2", Memory: "2Gi", Pods: int32Ptr(5), Storage: "10Gi",
			},
			RateLimits: &v1alpha1.TenantRateLimits{
				RequestsPerMinute:     int32Ptr(60),
				IngestBytesPerDay:     "1Mi",
				CardinalityLimit:      int32Ptr(1000),
				QueryConcurrencyLimit: int32Ptr(2),
			},
			RbacBindings: []v1alpha1.TenantRBACBinding{
				{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "alice"}}},
				{Role: v1alpha1.TenantRoleOperator, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "Group", Name: "ops"}}},
				{Role: v1alpha1.TenantRoleAdmin, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "ServiceAccount", Name: "team-admin"}}},
			},
			Retention: &v1alpha1.TenantRetentionPolicy{
				MetricsDays: int32Ptr(30), LogsDays: int32Ptr(14), TracesDays: int32Ptr(7),
			},
			DataClassification: []string{"internal"},
		},
	}
}

func newTenantReconciler(cl client.Client, clock *time.Time) (*TenantReconciler, *Index, *Enforcer, chan string) {
	rec, events := testutil.FakeRecorder()
	_ = clock
	fixed := bddClock()
	idx := NewIndex()
	enf := NewEnforcer(fixed, nil)
	return &TenantReconciler{
		Client:   cl,
		Recorder: rec,
		Clock:    fixed,
		Metrics:  bddFreshMetrics(),
		Index:    idx,
		Enforcer: enf,
	}, idx, enf, events
}

func TestTenantReconcilerActiveHappyPath(t *testing.T) {
	ctx := context.Background()
	tenant := fullTenant("team-a", "ns-a", "ns-b")
	cl := bddClient(tenant)
	r, idx, enf, events := newTenantReconciler(cl, nil)
	if _, err := r.Reconcile(ctx, ctrlRequest("team-a")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := &v1alpha1.Tenant{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "team-a"}, got); err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	if !hasString(got.Finalizers, Finalizer) {
		t.Fatalf("finalizer must be added: %v", got.Finalizers)
	}
	if got.Status.Phase != v1alpha1.TenantPhaseActive || got.Status.TenantId != "team-a" || got.Status.ObservedGeneration != 1 {
		t.Fatalf("status phase/identity wrong: %+v", got.Status)
	}
	if got.Status.QuotaEnforcementStatus != v1alpha1.EnforcementStatusEnforced || got.Status.RateLimitEnforcementStatus != v1alpha1.EnforcementStatusEnforced {
		t.Fatalf("enforcement statuses wrong: %+v", got.Status)
	}
	if got.Status.DeletionStatus != v1alpha1.DeletionStatusNotRequested {
		t.Fatalf("deletion status wrong: %q", got.Status.DeletionStatus)
	}
	if !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionTrue) {
		t.Fatalf("Ready=True condition missing: %+v", got.Status.Conditions)
	}
	if !hasCondition(got.Status.Conditions, ConditionSuspended, metav1.ConditionFalse) {
		t.Fatalf("Suspended=False condition missing: %+v", got.Status.Conditions)
	}
	if len(got.Status.Namespaces) != 2 {
		t.Fatalf("namespaces not mirrored: %v", got.Status.Namespaces)
	}

	// Owned NamespaceMapping records created and Active.
	for _, ns := range []string{"ns-a", "ns-b"} {
		m := &v1alpha1.NamespaceMapping{}
		if err := cl.Get(ctx, types.NamespacedName{Name: OwnedMappingName(ns)}, m); err != nil {
			t.Fatalf("owned mapping for %s missing: %v", ns, err)
		}
		if m.Spec.TenantId != "team-a" || m.Spec.Namespace != ns || m.Spec.MappingType != v1alpha1.NamespaceMappingTypeOwned || !m.Spec.OwnedByTenant {
			t.Fatalf("mapping spec wrong: %+v", m.Spec)
		}
		if m.Status.Status != string(v1alpha1.NamespaceMappingStatusActive) {
			t.Fatalf("mapping status = %q, want Active", m.Status.Status)
		}
		if m.Labels[LabelTenant] != "team-a" || m.Labels[LabelManagedBy] != ManagedByValue {
			t.Fatalf("mapping labels wrong: %+v", m.Labels)
		}
		if tenant, owned, ok := idx.Resolve(ns); !ok || tenant != "team-a" || !owned {
			t.Fatalf("index resolution wrong for %s: tenant=%q owned=%v ok=%v", ns, tenant, owned, ok)
		}
	}

	// RoleBindings: one per role per namespace with built-in role refs.
	rbList := &rbacv1.RoleBindingList{}
	if err := cl.List(ctx, rbList, client.MatchingLabels{LabelTenant: "team-a", LabelManagedBy: ManagedByValue}); err != nil {
		t.Fatalf("list rolebindings: %v", err)
	}
	if len(rbList.Items) != 6 {
		t.Fatalf("expected 6 RoleBindings (3 roles x 2 namespaces), got %d", len(rbList.Items))
	}
	expectedRoles := map[string]string{"viewer": "view", "operator": "edit", "admin": "admin"}
	for i := range rbList.Items {
		rb := &rbList.Items[i]
		role := rb.Labels[LabelRole]
		if rb.RoleRef.Kind != "ClusterRole" || rb.RoleRef.Name != expectedRoles[role] {
			t.Fatalf("RoleBinding roleRef wrong: %+v", rb.RoleRef)
		}
		if rb.Namespace != "ns-a" && rb.Namespace != "ns-b" {
			t.Fatalf("RoleBinding namespace scoped wrong: %q", rb.Namespace)
		}
		if len(rb.Subjects) == 0 {
			t.Fatalf("RoleBinding missing subjects: %+v", rb)
		}
		if rb.RoleRef.Name == "cluster-admin" {
			t.Fatal("cluster-admin forbidden")
		}
	}

	// ResourceQuota and LimitRange reconciled per namespace.
	for _, ns := range []string{"ns-a", "ns-b"} {
		rq := &corev1.ResourceQuota{}
		if err := cl.Get(ctx, types.NamespacedName{Namespace: ns, Name: QuotaName}, rq); err != nil {
			t.Fatalf("ResourceQuota missing in %s: %v", ns, err)
		}
		if rq.Spec.Hard.Cpu().Cmp(resource.MustParse("2")) != 0 || rq.Spec.Hard.Memory().Cmp(resource.MustParse("2Gi")) != 0 || rq.Spec.Hard.Pods().Value() != 5 {
			t.Fatalf("ResourceQuota hard limits wrong: %v", rq.Spec.Hard)
		}
		if _, ok := rq.Spec.Hard[corev1.ResourceStorage]; !ok {
			t.Fatalf("ResourceQuota storage limit missing: %v", rq.Spec.Hard)
		}
		lr := &corev1.LimitRange{}
		if err := cl.Get(ctx, types.NamespacedName{Namespace: ns, Name: LimitRangeName}, lr); err != nil {
			t.Fatalf("LimitRange missing in %s: %v", ns, err)
		}
		if len(lr.Spec.Limits) != 1 || lr.Spec.Limits[0].Type != corev1.LimitTypeContainer || len(lr.Spec.Limits[0].Max) != 2 {
			t.Fatalf("LimitRange spec wrong: %+v", lr.Spec)
		}
	}

	// Enforcer configured from tenant spec.
	if err := enf.CheckQuota("team-a", ResourceUsage{Pods: 6}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("enforcer quota must reflect tenant spec: %v", err)
	}
	if err := enf.AllowRequest("team-a"); err != nil {
		t.Fatalf("enforcer rate limit must allow within limit: %v", err)
	}
	hasEvent := testutil.HasEvent(events)
	if !hasEvent("TenantReady") || !hasEvent("RBACBindingUpdated") {
		t.Fatalf("expected TenantReady and RBACBindingUpdated events")
	}
}

func TestTenantReconcilerValidationFailureCreatesNoPartialState(t *testing.T) {
	ctx := context.Background()
	tenant := fullTenant("team-bad")
	tenant.Spec.Namespaces = nil
	cl := bddClient(tenant)
	r, _, _, events := newTenantReconciler(cl, nil)
	if _, err := r.Reconcile(ctx, ctrlRequest("team-bad")); err != nil {
		t.Fatalf("validation failure is terminal, got err: %v", err)
	}
	got := &v1alpha1.Tenant{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "team-bad"}, got); err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	if got.Status.Phase != v1alpha1.TenantPhaseFailed || !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
		t.Fatalf("validation failure status wrong: %+v", got.Status)
	}
	if !testutil.HasEvent(events)("TenantValidationFailed") {
		t.Fatal("expected TenantValidationFailed event")
	}
	mappings := &v1alpha1.NamespaceMappingList{}
	if err := cl.List(ctx, mappings); err != nil || len(mappings.Items) != 0 {
		t.Fatalf("no mappings may be created for invalid Tenant: %v %+v", err, mappings.Items)
	}
	rbList := &rbacv1.RoleBindingList{}
	if err := cl.List(ctx, rbList); err != nil || len(rbList.Items) != 0 {
		t.Fatalf("no RoleBindings may be created for invalid Tenant: %v %+v", err, rbList.Items)
	}
	rqList := &corev1.ResourceQuotaList{}
	if err := cl.List(ctx, rqList); err != nil || len(rqList.Items) != 0 {
		t.Fatalf("no ResourceQuota may be created for invalid Tenant: %v", err)
	}
}

func TestTenantReconcilerOwnershipConflict(t *testing.T) {
	ctx := context.Background()
	tenantA := fullTenant("tenant-a", "shared-ns")
	tenantB := fullTenant("tenant-b", "shared-ns")
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)
	cl := bddClient(tenantA, tenantB)
	rec, events := testutil.FakeRecorder()
	r := &TenantReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: metrics, Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil)}
	if _, err := r.Reconcile(ctx, ctrlRequest("tenant-b")); err != nil {
		t.Fatalf("conflict must be terminal, got err: %v", err)
	}
	got := &v1alpha1.Tenant{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "tenant-b"}, got); err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	if got.Status.Phase != v1alpha1.TenantPhaseFailed {
		t.Fatalf("conflict phase = %q, want Failed", got.Status.Phase)
	}
	if !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
		t.Fatalf("conflict condition missing: %+v", got.Status.Conditions)
	}
	if !testutil.HasEvent(events)("NamespaceMappingConflict") {
		t.Fatal("expected NamespaceMappingConflict event")
	}
	families := gatherNames(t, reg)
	assertLabelSample(t, families[MetricConflictsTotal], map[string]string{"kind": "tenant"}, 1)
	mapping := &v1alpha1.NamespaceMapping{}
	if err := cl.Get(ctx, types.NamespacedName{Name: OwnedMappingName("shared-ns")}, mapping); !apierrors.IsNotFound(err) {
		t.Fatalf("conflict must not create owned mapping: %v", err)
	}

	// Conflict through an owned NamespaceMapping record of another tenant.
	ownedMapping := &v1alpha1.NamespaceMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "other-owned", Labels: ownedLabels("tenant-c", "owned")},
		Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "tenant-c", Namespace: "owned-ns", MappingType: v1alpha1.NamespaceMappingTypeOwned, OwnedByTenant: true},
		Status:     v1alpha1.NamespaceMappingStatus{Status: string(v1alpha1.NamespaceMappingStatusActive)},
	}
	tenantD := fullTenant("tenant-d", "owned-ns")
	cl2 := bddClient(ownedMapping, tenantD)
	r2, _, _, _ := newTenantReconciler(cl2, nil)
	if _, err := r2.Reconcile(ctx, ctrlRequest("tenant-d")); err != nil {
		t.Fatalf("mapping conflict terminal: %v", err)
	}
	gotD := &v1alpha1.Tenant{}
	if err := cl2.Get(ctx, types.NamespacedName{Name: "tenant-d"}, gotD); err != nil {
		t.Fatalf("get tenant d: %v", err)
	}
	if gotD.Status.Phase != v1alpha1.TenantPhaseFailed {
		t.Fatalf("mapping-based ownership conflict must fail tenant: %+v", gotD.Status)
	}
}

type terminalMappingClient struct {
	client.Client
}

func (c *terminalMappingClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if _, ok := obj.(*v1alpha1.NamespaceMapping); ok {
		return errors.New("unexpected mapping creation")
	}
	return c.Client.Create(ctx, obj, opts...)
}

func TestTenantReconcilerTerminalMappingValidationError(t *testing.T) {
	ctx := context.Background()
	tenant := fullTenant("team-x", "ns-x")
	// Existing conflicting mapping is marked Conflict so the pre-check skips it,
	// but reconcileOwnedMappings finds the deterministic name owned by another tenant.
	otherMapping := &v1alpha1.NamespaceMapping{
		ObjectMeta: metav1.ObjectMeta{Name: OwnedMappingName("ns-x")},
		Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "other", Namespace: "ns-x", MappingType: v1alpha1.NamespaceMappingTypeOwned, OwnedByTenant: true},
		Status:     v1alpha1.NamespaceMappingStatus{Status: string(v1alpha1.NamespaceMappingStatusConflict)},
	}
	cl := bddClient(tenant, otherMapping)
	r, _, _, events := newTenantReconciler(cl, nil)
	if _, err := r.Reconcile(ctx, ctrlRequest("team-x")); err != nil {
		t.Fatalf("terminal ownership validation error must not requeue: %v", err)
	}
	got := &v1alpha1.Tenant{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "team-x"}, got); err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	if got.Status.Phase != v1alpha1.TenantPhaseFailed || !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
		t.Fatalf("terminal mapping error must record Failed condition: %+v", got.Status)
	}
	if !testutil.HasEvent(events)("NamespaceMappingConflict") {
		t.Fatal("expected ownership conflict event")
	}
}

func TestTenantReconcilerSuspendAndResume(t *testing.T) {
	ctx := context.Background()
	tenant := fullTenant("team-s", "ns-s")
	tenant.Spec.Suspended = true
	tenant.Finalizers = []string{Finalizer}
	cl := bddClient(tenant)
	r, _, enf, events := newTenantReconciler(cl, nil)
	if _, err := r.Reconcile(ctx, ctrlRequest("team-s")); err != nil {
		t.Fatalf("reconcile suspended: %v", err)
	}
	got := &v1alpha1.Tenant{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "team-s"}, got); err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	if got.Status.Phase != v1alpha1.TenantPhaseSuspended || !hasCondition(got.Status.Conditions, ConditionSuspended, metav1.ConditionTrue) {
		t.Fatalf("suspend status wrong: %+v", got.Status)
	}
	if got.Status.QuotaEnforcementStatus != v1alpha1.EnforcementStatusPending || got.Status.RateLimitEnforcementStatus != v1alpha1.EnforcementStatusPending {
		t.Fatalf("suspended tenant statuses must default Pending: %+v", got.Status)
	}
	if err := enf.AllowRequest("team-s"); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("suspended tenant enforcer must deny: %v", err)
	}
	if !testutil.HasEvent(events)("TenantSuspended") {
		t.Fatal("expected TenantSuspended event")
	}

	got.Spec.Suspended = false
	got.Generation = 2
	if err := cl.Update(ctx, got); err != nil {
		t.Fatalf("update resume: %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrlRequest("team-s")); err != nil {
		t.Fatalf("reconcile resume: %v", err)
	}
	resumed := &v1alpha1.Tenant{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "team-s"}, resumed); err != nil {
		t.Fatalf("get resumed: %v", err)
	}
	if resumed.Status.Phase != v1alpha1.TenantPhaseActive || !hasCondition(resumed.Status.Conditions, ConditionSuspended, metav1.ConditionFalse) {
		t.Fatalf("resume status wrong: %+v", resumed.Status)
	}
	if err := enf.AllowRequest("team-s"); err != nil {
		t.Fatalf("resumed tenant enforcer must allow: %v", err)
	}
}

func TestTenantReconcilerQuotaRateUpdatesAndCleanup(t *testing.T) {
	ctx := context.Background()
	tenant := fullTenant("team-u", "ns-a", "ns-b")
	cl := bddClient(tenant)
	r, _, enf, events := newTenantReconciler(cl, nil)
	if _, err := r.Reconcile(ctx, ctrlRequest("team-u")); err != nil {
		t.Fatalf("initial reconcile: %v", err)
	}
	eventsCh := testutil.DrainEvents(events)

	// Update quotas and rate limits.
	updated := &v1alpha1.Tenant{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "team-u"}, updated); err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	updated.Generation = 2
	updated.Spec.Quotas = &v1alpha1.TenantQuotas{CPU: "4", Pods: int32Ptr(9)}
	updated.Spec.RateLimits = &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(120)}
	if err := cl.Update(ctx, updated); err != nil {
		t.Fatalf("update tenant: %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrlRequest("team-u")); err != nil {
		t.Fatalf("reconcile update: %v", err)
	}
	rq := &corev1.ResourceQuota{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: QuotaName}, rq); err != nil {
		t.Fatalf("get quota: %v", err)
	}
	if rq.Spec.Hard.Cpu().Cmp(resource.MustParse("4")) != 0 || rq.Spec.Hard.Pods().Value() != 9 {
		t.Fatalf("ResourceQuota not updated: %v", rq.Spec.Hard)
	}
	if _, ok := rq.Spec.Hard[corev1.ResourceMemory]; ok {
		t.Fatalf("removed memory quota must not remain: %v", rq.Spec.Hard)
	}
	updateEvents := testutil.DrainEvents(events)
	joinedEvents := strings.Join(updateEvents, "\n")
	if !strings.Contains(joinedEvents, "QuotaUpdated") || !strings.Contains(joinedEvents, "RateLimitUpdated") {
		t.Fatalf("quota/rate update events missing; update events=%v initial events=%v", updateEvents, eventsCh)
	}
	if err := enf.AllowRequest("team-u"); err != nil {
		t.Fatalf("rate enforcer must use updated limits: %v", err)
	}

	// Remove namespace ns-b and clear quotas: stale U2 objects are cleaned up.
	updated2 := &v1alpha1.Tenant{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "team-u"}, updated2); err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	updated2.Generation = 3
	updated2.Spec.Namespaces = []string{"ns-a"}
	updated2.Spec.Quotas = nil
	if err := cl.Update(ctx, updated2); err != nil {
		t.Fatalf("update tenant: %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrlRequest("team-u")); err != nil {
		t.Fatalf("reconcile cleanup: %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Name: OwnedMappingName("ns-b")}, &v1alpha1.NamespaceMapping{}); !apierrors.IsNotFound(err) {
		t.Fatalf("stale mapping for removed namespace must be deleted: %v", err)
	}
	rbList := &rbacv1.RoleBindingList{}
	_ = cl.List(ctx, rbList, client.InNamespace("ns-b"))
	if len(rbList.Items) != 0 {
		t.Fatalf("stale RoleBindings for removed namespace must be deleted: %+v", rbList.Items)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: QuotaName}, &corev1.ResourceQuota{}); !apierrors.IsNotFound(err) {
		t.Fatalf("cleared quota must delete owned ResourceQuota: %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-a", Name: LimitRangeName}, &corev1.LimitRange{}); !apierrors.IsNotFound(err) {
		t.Fatalf("cleared quota must delete owned LimitRange: %v", err)
	}
	got := &v1alpha1.Tenant{}
	_ = cl.Get(ctx, types.NamespacedName{Name: "team-u"}, got)
	if got.Status.ObservedGeneration != 3 {
		t.Fatalf("observedGeneration not updated: %d", got.Status.ObservedGeneration)
	}
}

func TestTenantReconcilerExplicitDeletion(t *testing.T) {
	ctx := context.Background()
	record := bddValidDecisionRecord("decision-ok")
	decisionByID := bddValidDecisionRecord("named-record")
	decisionByID.Spec.DecisionId = "decision-by-id"
	mutable := bddValidDecisionRecord("decision-mutable")
	mutable.Spec.Immutable = false

	t.Run("valid record by name completes and hands off", func(t *testing.T) {
		tenant := fullTenant("team-del", "ns-del")
		tenant.Spec.DeletionRequested = true
		tenant.Spec.DeletionDecisionRef = "decision-ok"
		tenant.Finalizers = []string{Finalizer}
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-del"}}
		ownedMapping := &v1alpha1.NamespaceMapping{
			ObjectMeta: metav1.ObjectMeta{Name: OwnedMappingName("ns-del"), Labels: ownedLabels("team-del", "owned")},
			Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "team-del", Namespace: "ns-del", MappingType: v1alpha1.NamespaceMappingTypeOwned, OwnedByTenant: true},
		}
		ownedRB := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: RoleBindingName("team-del", v1alpha1.TenantRoleViewer), Namespace: "ns-del", Labels: ownedLabels("team-del", "viewer")},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
			Subjects:   []rbacv1.Subject{{Kind: "User", Name: "alice"}},
		}
		cl := bddClient(record, tenant, ns, ownedMapping, ownedRB)
		handoff := &bddHandoff{}
		rec, events := testutil.FakeRecorder()
		metrics := bddFreshMetrics()
		r := &TenantReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: metrics, Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil), ErasureHandoff: handoff}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-del")); err != nil {
			t.Fatalf("explicit delete: %v", err)
		}
		got := &v1alpha1.Tenant{}
		if err := cl.Get(ctx, types.NamespacedName{Name: "team-del"}, got); err != nil {
			t.Fatalf("get tenant: %v", err)
		}
		if got.Status.DeletionStatus != v1alpha1.DeletionStatusCompleted || got.Status.DeletionDecisionId != "decision-ok" {
			t.Fatalf("deletion status wrong: %+v", got.Status)
		}
		if got.Status.Phase != v1alpha1.TenantPhaseDeleting || !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
			t.Fatalf("deleting phase/condition wrong: %+v", got.Status)
		}
		if len(handoff.requests) != 1 {
			t.Fatalf("erasure handoff must run once, got %d", len(handoff.requests))
		}
		req := handoff.requests[0]
		if req.TenantId != "team-del" || len(req.Namespaces) != 1 || req.Namespaces[0] != "ns-del" || req.Retention.MetricsDays != 30 || req.Retention.LogsDays != 14 || req.Retention.TracesDays != 7 || req.DeletionDecisionRef != "decision-ok" {
			t.Fatalf("erasure handoff request wrong: %+v", req)
		}
		if len(req.DataClassification) != 1 || req.DataClassification[0] != "internal" {
			t.Fatalf("erasure handoff data classification missing: %+v", req)
		}
		if !testutil.HasEvent(events)("DeletionRecorded") {
			t.Fatal("expected DeletionRecorded event")
		}
		// U2-owned objects deleted, Namespace retained.
		if err := cl.Get(ctx, types.NamespacedName{Name: OwnedMappingName("ns-del")}, &v1alpha1.NamespaceMapping{}); !apierrors.IsNotFound(err) {
			t.Fatalf("owned mapping must be deleted: %v", err)
		}
		if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns-del", Name: RoleBindingName("team-del", v1alpha1.TenantRoleViewer)}, &rbacv1.RoleBinding{}); !apierrors.IsNotFound(err) {
			t.Fatalf("owned rolebinding must be deleted: %v", err)
		}
		if err := cl.Get(ctx, types.NamespacedName{Name: "ns-del"}, &corev1.Namespace{}); err != nil {
			t.Fatalf("namespace must be retained: %v", err)
		}
		// Idempotent: a second reconcile does not repeat the erasure handoff.
		if _, err := r.Reconcile(ctx, ctrlRequest("team-del")); err != nil {
			t.Fatalf("second reconcile: %v", err)
		}
		if len(handoff.requests) != 1 {
			t.Fatalf("erasure handoff must not repeat after completion, got %d", len(handoff.requests))
		}
	})

	t.Run("record found by decisionId completes", func(t *testing.T) {
		tenant := fullTenant("team-id", "ns-id")
		tenant.Spec.DeletionRequested = true
		tenant.Spec.DeletionDecisionRef = "decision-by-id"
		tenant.Finalizers = []string{Finalizer}
		cl := bddClient(decisionByID, tenant)
		handoff := &bddHandoff{}
		r := &TenantReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil), ErasureHandoff: handoff}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-id")); err != nil {
			t.Fatalf("explicit delete by decision id: %v", err)
		}
		got := &v1alpha1.Tenant{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "team-id"}, got)
		if got.Status.DeletionStatus != v1alpha1.DeletionStatusCompleted || len(handoff.requests) != 1 {
			t.Fatalf("decisionId lookup deletion failed: %+v handoff=%d", got.Status, len(handoff.requests))
		}
	})

	t.Run("missing record rejects deletion and retains data", func(t *testing.T) {
		tenant := fullTenant("team-no", "ns-no")
		tenant.Spec.DeletionRequested = true
		tenant.Spec.DeletionDecisionRef = "missing-decision"
		tenant.Finalizers = []string{Finalizer}
		cl := bddClient(tenant, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-no"}})
		handoff := &bddHandoff{}
		rec, events := testutil.FakeRecorder()
		r := &TenantReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil), ErasureHandoff: handoff}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-no")); err != nil {
			t.Fatalf("missing record is terminal rejection: %v", err)
		}
		got := &v1alpha1.Tenant{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "team-no"}, got)
		if got.Status.DeletionStatus != v1alpha1.DeletionStatusFailed || got.Status.DeletionDecisionId != "missing-decision" {
			t.Fatalf("deletion must be marked Failed: %+v", got.Status)
		}
		if !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
			t.Fatalf("DeletionRejected condition missing: %+v", got.Status.Conditions)
		}
		if len(handoff.requests) != 0 {
			t.Fatal("handoff must not run on rejected deletion")
		}
		if err := cl.Get(ctx, types.NamespacedName{Name: "ns-no"}, &corev1.Namespace{}); err != nil {
			t.Fatalf("namespace must be retained on rejected deletion: %v", err)
		}
		hasEvent := testutil.HasEvent(events)
		if !hasEvent("DeletionRejected") || !hasEvent("DeletionFailed") {
			t.Fatal("expected DeletionRejected and DeletionFailed events")
		}
	})

	t.Run("mutable record rejects deletion", func(t *testing.T) {
		tenant := fullTenant("team-mut", "ns-mut")
		tenant.Spec.DeletionRequested = true
		tenant.Spec.DeletionDecisionRef = "decision-mutable"
		tenant.Finalizers = []string{Finalizer}
		cl := bddClient(mutable, tenant)
		handoff := &bddHandoff{}
		r := &TenantReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil), ErasureHandoff: handoff}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-mut")); err != nil {
			t.Fatalf("mutable record rejection terminal: %v", err)
		}
		got := &v1alpha1.Tenant{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "team-mut"}, got)
		if got.Status.DeletionStatus != v1alpha1.DeletionStatusFailed || len(handoff.requests) != 0 {
			t.Fatalf("mutable record must reject deletion: %+v", got.Status)
		}
	})

	t.Run("handoff failure records Failed and retries", func(t *testing.T) {
		tenant := fullTenant("team-err", "ns-err")
		tenant.Spec.DeletionRequested = true
		tenant.Spec.DeletionDecisionRef = "decision-ok"
		tenant.Finalizers = []string{Finalizer}
		cl := bddClient(record, tenant, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-err"}})
		handoff := &bddHandoff{err: errors.New("compliance mapper unavailable")}
		rec, events := testutil.FakeRecorder()
		r := &TenantReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil), ErasureHandoff: handoff}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-err")); err == nil {
			t.Fatal("handoff failure must return error for retry")
		}
		got := &v1alpha1.Tenant{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "team-err"}, got)
		if got.Status.DeletionStatus != v1alpha1.DeletionStatusFailed {
			t.Fatalf("handoff failure must mark Failed: %+v", got.Status)
		}
		if !testutil.HasEvent(events)("DeletionFailed") {
			t.Fatal("expected DeletionFailed event")
		}
		if err := cl.Get(ctx, types.NamespacedName{Name: "ns-err"}, &corev1.Namespace{}); err != nil {
			t.Fatalf("handoff failure must retain namespace: %v", err)
		}
	})
}

func TestTenantReconcilerDeletionTimestamp(t *testing.T) {
	ctx := context.Background()
	t.Run("explicit deletion with valid record removes finalizer", func(t *testing.T) {
		record := bddValidDecisionRecord("decision-del")
		tenant := fullTenant("team-dt", "ns-dt")
		tenant.Spec.DeletionRequested = true
		tenant.Spec.DeletionDecisionRef = "decision-del"
		tenant.Finalizers = []string{Finalizer}
		cl := bddClient(record, tenant, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-dt"}})
		if err := cl.Delete(ctx, tenant); err != nil {
			t.Fatalf("delete tenant: %v", err)
		}
		handoff := &bddHandoff{}
		r := &TenantReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil), ErasureHandoff: handoff}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-dt")); err != nil {
			t.Fatalf("reconcile deleting: %v", err)
		}
		if err := cl.Get(ctx, types.NamespacedName{Name: "team-dt"}, &v1alpha1.Tenant{}); !apierrors.IsNotFound(err) {
			t.Fatalf("tenant must be removed after explicit deletion completes: %v", err)
		}
		if len(handoff.requests) != 1 {
			t.Fatalf("handoff must run once, got %d", len(handoff.requests))
		}
		if err := cl.Get(ctx, types.NamespacedName{Name: "ns-dt"}, &corev1.Namespace{}); err != nil {
			t.Fatalf("namespace retained: %v", err)
		}
	})
	t.Run("explicit deletion without record blocks finalizer removal", func(t *testing.T) {
		tenant := fullTenant("team-block", "ns-block")
		tenant.Spec.DeletionRequested = true
		tenant.Spec.DeletionDecisionRef = "missing"
		tenant.Finalizers = []string{Finalizer}
		cl := bddClient(tenant, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-block"}})
		if err := cl.Delete(ctx, tenant); err != nil {
			t.Fatalf("delete tenant: %v", err)
		}
		r := &TenantReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil), ErasureHandoff: &bddHandoff{}}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-block")); err != nil {
			t.Fatalf("reconcile blocked deletion: %v", err)
		}
		got := &v1alpha1.Tenant{}
		if err := cl.Get(ctx, types.NamespacedName{Name: "team-block"}, got); err != nil {
			t.Fatalf("tenant must remain while deletion is rejected: %v", err)
		}
		if !hasString(got.Finalizers, Finalizer) {
			t.Fatalf("finalizer must remain until audited deletion succeeds: %v", got.Finalizers)
		}
		if got.Status.DeletionStatus != v1alpha1.DeletionStatusFailed {
			t.Fatalf("deletion status must be Failed: %+v", got.Status)
		}
	})
	t.Run("deleting tenant without finalizer is a no-op", func(t *testing.T) {
		tenant := fullTenant("team-nf", "ns-nf")
		cl := bddClient(tenant)
		r := &TenantReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil)}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-nf")); err != nil {
			t.Fatalf("reconcile tenant without finalizer: %v", err)
		}
		// Now remove finalizer and delete; reconcile of a deleting object with no finalizer is a no-op.
		if err := cl.Delete(ctx, tenant); err != nil {
			// Fake client deletes immediately when no finalizer exists.
			t.Fatalf("delete tenant: %v", err)
		}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-nf")); err != nil {
			t.Fatalf("reconcile missing tenant: %v", err)
		}
	})
}

func TestTenantReconcilerForbiddenIsTerminal(t *testing.T) {
	ctx := context.Background()
	t.Run("forbidden read is terminal without error", func(t *testing.T) {
		base := bddClient(fullTenant("team-f", "ns-f"))
		cl := &forbiddenReadClient{Client: base}
		r, _, _, _ := newTenantReconciler(cl, nil)
		res, err := r.Reconcile(ctx, ctrlRequest("team-f"))
		if err != nil || res.Requeue || res.RequeueAfter > 0 {
			t.Fatalf("forbidden read must be terminal: res=%+v err=%v", res, err)
		}
	})
	t.Run("forbidden write records AuthorizationFailed event", func(t *testing.T) {
		tenant := fullTenant("team-fw", "ns-fw")
		tenant.Finalizers = []string{Finalizer}
		base := bddClient(tenant)
		cl := &forbiddenClient{Client: base}
		rec, events := testutil.FakeRecorder()
		r := &TenantReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil)}
		res, err := r.Reconcile(ctx, ctrlRequest("team-fw"))
		if err != nil || res.Requeue || res.RequeueAfter > 0 {
			t.Fatalf("forbidden write must be terminal: res=%+v err=%v", res, err)
		}
		if !testutil.HasEvent(events)("AuthorizationFailed") {
			t.Fatal("expected AuthorizationFailed event")
		}
	})
	t.Run("forbidden status update is terminal", func(t *testing.T) {
		tenant := fullTenant("team-fs")
		tenant.Spec.Namespaces = nil // validation failure needs status update
		base := bddClient(tenant)
		cl := &statusForbiddenClient{Client: base}
		rec, events := testutil.FakeRecorder()
		r := &TenantReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil)}
		if _, err := r.Reconcile(ctx, ctrlRequest("team-fs")); err != nil {
			t.Fatalf("forbidden status update must be terminal: %v", err)
		}
		if !testutil.HasEvent(events)("AuthorizationFailed") {
			t.Fatal("expected AuthorizationFailed event for forbidden status update")
		}
	})
}

type forbiddenReadClient struct {
	client.Client
}

func (c *forbiddenReadClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return apierrors.NewForbidden(schema.GroupResource{Group: v1alpha1.GroupVersion.Group, Resource: "tenants"}, key.Name, errors.New("forbidden"))
}

type statusForbiddenClient struct {
	client.Client
}

func (c *statusForbiddenClient) Status() client.SubResourceWriter {
	return &forbiddenStatusWriter{SubResourceWriter: c.Client.Status()}
}

func TestTenantReconcilerStatusUpdateTransientError(t *testing.T) {
	ctx := context.Background()
	tenant := fullTenant("team-st")
	tenant.Spec.Namespaces = nil
	base := bddClient(tenant)
	cl := &statusErrClient{Client: base}
	r := &TenantReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil)}
	if _, err := r.Reconcile(ctx, ctrlRequest("team-st")); err == nil {
		t.Fatal("transient status update failure must return error for retry")
	}
}

type statusErrClient struct {
	client.Client
}

func (c *statusErrClient) Status() client.SubResourceWriter {
	return statusErrWriter{SubResourceWriter: c.Client.Status()}
}

type statusErrWriter struct {
	client.SubResourceWriter
}

func (w statusErrWriter) Update(context.Context, client.Object, ...client.SubResourceUpdateOption) error {
	return errors.New("transient api error")
}

func TestNamespaceMappingReconciler(t *testing.T) {
	ctx := context.Background()
	tenantA := fullTenant("tenant-a", "ns-a")
	tenantB := fullTenant("tenant-b", "ns-b")
	nsA := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-a"}}
	nsX := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-x"}}

	newMapping := func(name, tenant, ns string, mtype v1alpha1.NamespaceMappingType, owned bool) *v1alpha1.NamespaceMapping {
		return &v1alpha1.NamespaceMapping{
			ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 1},
			Spec:       v1alpha1.NamespaceMappingSpec{TenantId: tenant, Namespace: ns, MappingType: mtype, OwnedByTenant: owned},
		}
	}
	newRec := func(cl client.Client, idx *Index, metrics *Metrics) (*NamespaceMappingReconciler, chan string) {
		rec, events := testutil.FakeRecorder()
		if metrics == nil {
			metrics = bddFreshMetrics()
		}
		return &NamespaceMappingReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: metrics, Index: idx}, events
	}

	t.Run("mapped mapping becomes Active without touching workloads", func(t *testing.T) {
		m := newMapping("map-x", "tenant-b", "ns-x", v1alpha1.NamespaceMappingTypeMapped, false)
		cl := bddClient(tenantA, tenantB, nsX, m)
		idx := NewIndex()
		r, events := newRec(cl, idx, nil)
		if _, err := r.Reconcile(ctx, ctrlRequest("map-x")); err != nil {
			t.Fatalf("reconcile mapped: %v", err)
		}
		got := &v1alpha1.NamespaceMapping{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "map-x"}, got)
		if got.Status.Status != string(v1alpha1.NamespaceMappingStatusActive) || !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionTrue) {
			t.Fatalf("mapped status wrong: %+v", got.Status)
		}
		if tenant, owned, ok := idx.Resolve("ns-x"); !ok || tenant != "tenant-b" || owned {
			t.Fatalf("index must hold mapped resolution: tenant=%q owned=%v ok=%v", tenant, owned, ok)
		}
		if !testutil.HasEvent(events)("Mapped") {
			t.Fatal("expected Mapped event")
		}
		// Workloads/namespaces never mutated: namespace still exists and unchanged.
		if err := cl.Get(ctx, types.NamespacedName{Name: "ns-x"}, &corev1.Namespace{}); err != nil {
			t.Fatalf("namespace must not be modified: %v", err)
		}
	})

	t.Run("owned mapping becomes Active and index resolution owned", func(t *testing.T) {
		m := newMapping("owned-x", "tenant-a", "ns-x", v1alpha1.NamespaceMappingTypeOwned, true)
		cl := bddClient(tenantA, tenantB, nsX, m)
		idx := NewIndex()
		r, _ := newRec(cl, idx, nil)
		if _, err := r.Reconcile(ctx, ctrlRequest("owned-x")); err != nil {
			t.Fatalf("reconcile owned: %v", err)
		}
		got := &v1alpha1.NamespaceMapping{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "owned-x"}, got)
		if got.Status.Status != string(v1alpha1.NamespaceMappingStatusActive) {
			t.Fatalf("owned mapping must be Active: %+v", got.Status)
		}
		if tenant, owned, ok := idx.Resolve("ns-x"); !ok || tenant != "tenant-a" || !owned {
			t.Fatalf("index must hold owned resolution: tenant=%q owned=%v ok=%v", tenant, owned, ok)
		}
	})

	t.Run("mapped claim on tenant-owned namespace conflicts", func(t *testing.T) {
		m := newMapping("map-conflict", "tenant-b", "ns-a", v1alpha1.NamespaceMappingTypeMapped, false)
		cl := bddClient(tenantA, tenantB, nsA, m)
		idx := NewIndex()
		metrics := bddFreshMetrics()
		r, events := newRec(cl, idx, metrics)
		if _, err := r.Reconcile(ctx, ctrlRequest("map-conflict")); err != nil {
			t.Fatalf("reconcile conflict: %v", err)
		}
		got := &v1alpha1.NamespaceMapping{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "map-conflict"}, got)
		if got.Status.Status != string(v1alpha1.NamespaceMappingStatusConflict) || !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
			t.Fatalf("conflict status wrong: %+v", got.Status)
		}
		if tenant, owned, ok := idx.Resolve("ns-a"); ok && (tenant != "tenant-a" || !owned) {
			t.Fatalf("index must keep tenant-a ownership: tenant=%q owned=%v", tenant, owned)
		}
		if !testutil.HasEvent(events)("NamespaceMappingConflict") {
			t.Fatal("expected NamespaceMappingConflict event")
		}
		if metrics == nil {
			t.Fatal("metrics nil")
		}
	})

	t.Run("first mapping wins over later competing mapping", func(t *testing.T) {
		first := newMapping("first", "tenant-a", "ns-x", v1alpha1.NamespaceMappingTypeMapped, false)
		first.Status.Status = string(v1alpha1.NamespaceMappingStatusActive)
		second := newMapping("second", "tenant-b", "ns-x", v1alpha1.NamespaceMappingTypeMapped, false)
		cl := bddClient(tenantA, tenantB, nsX, first, second)
		idx := NewIndex()
		_ = idx.RegisterMapped("tenant-a", "ns-x")
		r, events := newRec(cl, idx, nil)
		if _, err := r.Reconcile(ctx, ctrlRequest("second")); err != nil {
			t.Fatalf("reconcile second mapping: %v", err)
		}
		got := &v1alpha1.NamespaceMapping{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "second"}, got)
		if got.Status.Status != string(v1alpha1.NamespaceMappingStatusConflict) {
			t.Fatalf("competing mapping must be Conflict: %+v", got.Status)
		}
		if tenant, _, _ := idx.Resolve("ns-x"); tenant != "tenant-a" {
			t.Fatalf("first mapping must remain winner, got %q", tenant)
		}
		if !testutil.HasEvent(events)("NamespaceMappingConflict") {
			t.Fatal("expected conflict event")
		}
	})

	t.Run("same tenant mapping over owned namespace reports OwnedPrecedence", func(t *testing.T) {
		m := newMapping("map-owned-same", "tenant-a", "ns-a", v1alpha1.NamespaceMappingTypeMapped, false)
		cl := bddClient(tenantA, nsA, m)
		idx := NewIndex()
		r, _ := newRec(cl, idx, nil)
		if _, err := r.Reconcile(ctx, ctrlRequest("map-owned-same")); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := &v1alpha1.NamespaceMapping{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "map-owned-same"}, got)
		if got.Status.Status != string(v1alpha1.NamespaceMappingStatusActive) {
			t.Fatalf("same-tenant mapping must be Active with owned precedence: %+v", got.Status)
		}
		if tenant, owned, ok := idx.Resolve("ns-a"); !ok || tenant != "tenant-a" || !owned {
			t.Fatalf("owned membership must keep precedence: tenant=%q owned=%v ok=%v", tenant, owned, ok)
		}
	})

	t.Run("owned mapping takes precedence over existing mapped claim", func(t *testing.T) {
		mapped := newMapping("mapped-first", "tenant-a", "ns-x", v1alpha1.NamespaceMappingTypeMapped, false)
		mapped.Status.Status = string(v1alpha1.NamespaceMappingStatusActive)
		owned := newMapping("owned-wins", "tenant-b", "ns-x", v1alpha1.NamespaceMappingTypeOwned, true)
		cl := bddClient(tenantA, tenantB, nsX, mapped, owned)
		idx := NewIndex()
		r, _ := newRec(cl, idx, nil)
		if _, err := r.Reconcile(ctx, ctrlRequest("owned-wins")); err != nil {
			t.Fatalf("reconcile owned over mapped: %v", err)
		}
		got := &v1alpha1.NamespaceMapping{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "owned-wins"}, got)
		if got.Status.Status != string(v1alpha1.NamespaceMappingStatusActive) {
			t.Fatalf("owned mapping must override mapped: %+v", got.Status)
		}
		if tenant, owned, ok := idx.Resolve("ns-x"); !ok || tenant != "tenant-b" || !owned {
			t.Fatalf("index must resolve owned winner: tenant=%q owned=%v ok=%v", tenant, owned, ok)
		}
	})

	t.Run("validation failures leave mapping Pending with condition", func(t *testing.T) {
		cases := []struct {
			name       string
			mapping    *v1alpha1.NamespaceMapping
			objects    []client.Object
			wantReason string
		}{
			{
				name:       "invalid spec",
				mapping:    newMapping("bad-spec", "tenant-a", "ns-a", v1alpha1.NamespaceMappingTypeOwned, false),
				objects:    []client.Object{tenantA, nsA},
				wantReason: "ownedByTenant",
			},
			{
				name:       "missing tenant",
				mapping:    newMapping("missing-tenant", "nope", "ns-a", v1alpha1.NamespaceMappingTypeMapped, false),
				objects:    []client.Object{nsA},
				wantReason: "does not exist",
			},
			{
				name:       "missing namespace",
				mapping:    newMapping("missing-ns", "tenant-a", "ns-missing", v1alpha1.NamespaceMappingTypeMapped, false),
				objects:    []client.Object{tenantA},
				wantReason: "does not exist",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				objs := append([]client.Object{tc.mapping}, tc.objects...)
				cl := bddClient(objs...)
				r, events := newRec(cl, NewIndex(), nil)
				if _, err := r.Reconcile(ctx, ctrlRequest(tc.mapping.Name)); err != nil {
					t.Fatalf("reconcile: %v", err)
				}
				got := &v1alpha1.NamespaceMapping{}
				_ = cl.Get(ctx, types.NamespacedName{Name: tc.mapping.Name}, got)
				if got.Status.Status != string(v1alpha1.NamespaceMappingStatusPending) || !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
					t.Fatalf("invalid mapping must be Pending with False condition: %+v", got.Status)
				}
				if !testutil.HasEvent(events)("ValidationFailed") {
					t.Fatal("expected ValidationFailed event")
				}
			})
		}
	})

	t.Run("not found and deletion unregister index mappings", func(t *testing.T) {
		cl := bddClient()
		idx := NewIndex()
		idx.RegisterMappingName("gone", "ns-gone")
		idx.RegisterMapped("tenant-a", "ns-gone")
		r, _ := newRec(cl, idx, nil)
		if _, err := r.Reconcile(ctx, ctrlRequest("gone")); err != nil {
			t.Fatalf("reconcile not found: %v", err)
		}
		if _, _, ok := idx.Resolve("ns-gone"); ok {
			t.Fatal("deleted mapping must be unregistered from index")
		}
	})
	t.Run("deletionTimestamp unregisters mapping and does not mutate workloads", func(t *testing.T) {
		m := newMapping("deleting", "tenant-a", "ns-a", v1alpha1.NamespaceMappingTypeMapped, false)
		m.Finalizers = []string{"keep-me"}
		cl := bddClient(tenantA, nsA, m)
		if err := cl.Delete(ctx, m); err != nil {
			t.Fatalf("delete mapping: %v", err)
		}
		idx := NewIndex()
		idx.RegisterMappingName("deleting", "ns-a")
		idx.RegisterMapped("tenant-a", "ns-a")
		r, _ := newRec(cl, idx, nil)
		if _, err := r.Reconcile(ctx, ctrlRequest("deleting")); err != nil {
			t.Fatalf("reconcile deleting mapping: %v", err)
		}
		if _, _, ok := idx.Resolve("ns-a"); ok {
			t.Fatal("deleting mapping must be unregistered")
		}
	})

	t.Run("live resolution without index detects first mapping", func(t *testing.T) {
		first := newMapping("first", "tenant-a", "ns-x", v1alpha1.NamespaceMappingTypeMapped, false)
		first.CreationTimestamp = metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		first.Status.Status = string(v1alpha1.NamespaceMappingStatusActive)
		second := newMapping("second", "tenant-b", "ns-x", v1alpha1.NamespaceMappingTypeMapped, false)
		second.CreationTimestamp = metav1.NewTime(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
		cl := bddClient(tenantA, tenantB, nsX, first, second)
		r := &NamespaceMappingReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics()}
		if _, err := r.Reconcile(ctx, ctrlRequest("second")); err != nil {
			t.Fatalf("reconcile without index: %v", err)
		}
		got := &v1alpha1.NamespaceMapping{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "second"}, got)
		if got.Status.Status != string(v1alpha1.NamespaceMappingStatusConflict) {
			t.Fatalf("live resolution must detect first mapping: %+v", got.Status)
		}
	})

	t.Run("forbidden status update is terminal", func(t *testing.T) {
		m := newMapping("forbidden-map", "tenant-a", "ns-a", v1alpha1.NamespaceMappingTypeMapped, false)
		base := bddClient(tenantA, nsA, m)
		cl := &statusForbiddenClient{Client: base}
		idx := NewIndex()
		rec, events := testutil.FakeRecorder()
		r := &NamespaceMappingReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: idx}
		if _, err := r.Reconcile(ctx, ctrlRequest("forbidden-map")); err != nil {
			t.Fatalf("forbidden status update must be terminal: %v", err)
		}
		if !testutil.HasEvent(events)("AuthorizationFailed") {
			t.Fatal("expected AuthorizationFailed event")
		}
	})

	t.Run("backend list failure returns error", func(t *testing.T) {
		m := newMapping("list-err", "tenant-a", "ns-a", v1alpha1.NamespaceMappingTypeMapped, false)
		base := bddClient(tenantA, nsA, m)
		cl := &listErrClient{Client: base}
		idx := NewIndex()
		r := &NamespaceMappingReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: idx}
		// Prime index miss so resolveExisting lists tenants -> error.
		if _, err := r.Reconcile(ctx, ctrlRequest("list-err")); err == nil {
			t.Fatal("list error must be returned for backoff")
		}
	})
}

type listErrClient struct {
	client.Client
}

func (c *listErrClient) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("list backend error")
}

func TestEbpfAgentPolicyReconciler(t *testing.T) {
	ctx := context.Background()
	t.Run("disabled policy validates as inactive", func(t *testing.T) {
		policy := &v1alpha1.EbpfAgentPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 1}}
		cl := bddClient(policy)
		reg := prometheus.NewRegistry()
		metrics := NewMetrics(reg)
		rec, events := testutil.FakeRecorder()
		r := &EbpfAgentPolicyReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: metrics}
		if _, err := r.Reconcile(ctx, ctrlRequest("default")); err != nil {
			t.Fatalf("reconcile disabled policy: %v", err)
		}
		got := &v1alpha1.EbpfAgentPolicy{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "default"}, got)
		if !got.Status.Validated || got.Status.ObservedGeneration != 1 {
			t.Fatalf("disabled policy must be validated: %+v", got.Status)
		}
		if !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionTrue) {
			t.Fatalf("disabled policy must have Ready=True: %+v", got.Status.Conditions)
		}
		if !strings.Contains(conditionMessage(got.Status.Conditions, ConditionReady), "disabled") {
			t.Fatalf("disabled condition message wrong: %+v", got.Status.Conditions)
		}
		if fam, ok := gatherNames(t, reg)[MetricEbpfPolicyValidationFailures]; ok {
			if got := fam.GetMetric()[0].GetCounter().GetValue(); got != 0 {
				t.Fatalf("disabled policy must not increment validation failure metric, got %v", got)
			}
		}
		_ = events
	})

	t.Run("enabled valid policy validates", func(t *testing.T) {
		policy := &v1alpha1.EbpfAgentPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "enabled", Generation: 2},
			Spec: v1alpha1.EbpfAgentPolicySpec{
				Enabled:                  true,
				ServiceAccountName:       "ebpf-agent",
				MinimalPrivileges:        []string{"CAP_BPF", "CAP_PERFMON"},
				IsolatedFromOperatorRBAC: boolPtr(true),
				ImageHardeningValidated:  true,
				SecurityTestRef:          "security-test://ebpf/hardening",
			},
		}
		cl := bddClient(policy)
		r := &EbpfAgentPolicyReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics()}
		if _, err := r.Reconcile(ctx, ctrlRequest("enabled")); err != nil {
			t.Fatalf("reconcile enabled policy: %v", err)
		}
		got := &v1alpha1.EbpfAgentPolicy{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "enabled"}, got)
		if !got.Status.Validated || !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionTrue) {
			t.Fatalf("valid enabled policy status wrong: %+v", got.Status)
		}
		if !strings.Contains(conditionMessage(got.Status.Conditions, ConditionReady), "ServiceAccount") {
			t.Fatalf("enabled condition message missing details: %+v", got.Status.Conditions)
		}
	})

	t.Run("enabled invalid policy fails validation and increments metric", func(t *testing.T) {
		policy := &v1alpha1.EbpfAgentPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "bad", Generation: 3},
			Spec:       v1alpha1.EbpfAgentPolicySpec{Enabled: true},
		}
		cl := bddClient(policy)
		reg := prometheus.NewRegistry()
		metrics := NewMetrics(reg)
		rec, events := testutil.FakeRecorder()
		r := &EbpfAgentPolicyReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: metrics}
		if _, err := r.Reconcile(ctx, ctrlRequest("bad")); err != nil {
			t.Fatalf("invalid policy is terminal: %v", err)
		}
		got := &v1alpha1.EbpfAgentPolicy{}
		_ = cl.Get(ctx, types.NamespacedName{Name: "bad"}, got)
		if got.Status.Validated || !hasCondition(got.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
			t.Fatalf("invalid policy status wrong: %+v", got.Status)
		}
		if !testutil.HasEvent(events)("ValidationFailed") {
			t.Fatal("expected ValidationFailed event")
		}
		assertLabelSample(t, gatherNames(t, reg)[MetricEbpfPolicyValidationFailures], map[string]string{}, 1)
	})

	t.Run("not found is no-op", func(t *testing.T) {
		cl := bddClient()
		r := &EbpfAgentPolicyReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics()}
		if _, err := r.Reconcile(ctx, ctrlRequest("missing")); err != nil {
			t.Fatalf("missing policy must be no-op: %v", err)
		}
	})

	t.Run("forbidden status update is terminal", func(t *testing.T) {
		policy := &v1alpha1.EbpfAgentPolicy{ObjectMeta: metav1.ObjectMeta{Name: "f", Generation: 1}}
		base := bddClient(policy)
		cl := &statusForbiddenClient{Client: base}
		rec, events := testutil.FakeRecorder()
		r := &EbpfAgentPolicyReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: bddFreshMetrics()}
		if _, err := r.Reconcile(ctx, ctrlRequest("f")); err != nil {
			t.Fatalf("forbidden status update must be terminal: %v", err)
		}
		if !testutil.HasEvent(events)("AuthorizationFailed") {
			t.Fatal("expected AuthorizationFailed event")
		}
	})

	t.Run("transient status update error is returned", func(t *testing.T) {
		policy := &v1alpha1.EbpfAgentPolicy{ObjectMeta: metav1.ObjectMeta{Name: "t", Generation: 1}}
		base := bddClient(policy)
		cl := &statusErrClient{Client: base}
		r := &EbpfAgentPolicyReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics()}
		if _, err := r.Reconcile(ctx, ctrlRequest("t")); err == nil {
			t.Fatal("transient status error must be returned for retry")
		}
	})

	t.Run("forbidden read is terminal", func(t *testing.T) {
		base := bddClient(&v1alpha1.EbpfAgentPolicy{ObjectMeta: metav1.ObjectMeta{Name: "r"}})
		cl := &forbiddenReadClient{Client: base}
		r := &EbpfAgentPolicyReconciler{Client: cl, Clock: bddClock(), Metrics: bddFreshMetrics()}
		if _, err := r.Reconcile(ctx, ctrlRequest("r")); err != nil {
			t.Fatalf("forbidden read must be terminal: %v", err)
		}
	})
}

func conditionMessage(conds []v1alpha1.OperatorCondition, condType string) string {
	for _, c := range conds {
		if c.Type == condType {
			return c.Message
		}
	}
	return ""
}

func TestLoggingErasureHandoff(t *testing.T) {
	h := LoggingErasureHandoff{}
	if err := h.Handoff(context.Background(), ErasureRequest{TenantId: "team-a", Retention: RetentionOrDefault(nil)}); err != nil {
		t.Fatalf("logging handoff must not fail: %v", err)
	}
	// Nil log sink is safe.
	h2 := LoggingErasureHandoff{Log: logr.Discard()}
	if err := h2.Handoff(context.Background(), ErasureRequest{TenantId: "team-a", DeletionDecisionRef: "d"}); err != nil {
		t.Fatalf("nil-sink logging handoff must not fail: %v", err)
	}
}
