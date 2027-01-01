package tenancy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	admissionv1 "k8s.io/api/admission/v1"
	appsv1 "k8s.io/api/apps/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/admission"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func bddClock() *ports.FakeClock {
	return ports.NewFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
}

func bddClient(objs ...client.Object) client.Client {
	return ctrlfake.NewClientBuilder().
		WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.Tenant{}, &v1alpha1.NamespaceMapping{}, &v1alpha1.EbpfAgentPolicy{}, &v1alpha1.AuditDecisionRecord{}).
		WithObjects(objs...).
		Build()
}

func bddFreshMetrics() *Metrics {
	return NewMetrics(prometheus.NewRegistry())
}

func bddMap(t *testing.T, obj interface{}) map[string]interface{} {
	if t != nil {
		t.Helper()
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		if t != nil {
			t.Fatalf("marshal object: %v", err)
		}
		panic(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		if t != nil {
			t.Fatalf("unmarshal object map: %v", err)
		}
		panic(err)
	}
	return m
}

func bddTenant(name string, namespaces ...string) *v1alpha1.Tenant {
	return &v1alpha1.Tenant{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Tenant"},
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			UID:        types.UID("uid-" + name),
			Generation: 1,
		},
		Spec: v1alpha1.TenantSpec{Namespaces: namespaces},
	}
}

func bddValidDecisionRecord(name string) *v1alpha1.AuditDecisionRecord {
	return &v1alpha1.AuditDecisionRecord{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "AuditDecisionRecord"},
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			UID:  types.UID("uid-adr-" + name),
		},
		Spec: v1alpha1.AuditDecisionRecordSpec{
			DecisionId:      name,
			DecisionType:    v1alpha1.DecisionUninstallDelete,
			Actor:           "tenant-admin",
			Reason:          "tenant requested explicit data deletion with retention applied",
			Consequences:    "tenant scope erasure handed to compliance mapper",
			RequestedAt:     metav1.NewTime(time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)),
			Outcome:         v1alpha1.AuditOutcomeApproved,
			Immutable:       true,
			ReplicaId:       "replica-1",
			SegmentSequence: 1,
			PreviousDigest:  "genesis",
			Digest:          "digest-1",
		},
	}
}

func bddAdmissionRequestFor(t *testing.T, op admissionv1.Operation, obj interface{}, name string) *admissionv1.AdmissionRequest {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("marshal admission object: %v", err)
	}
	var kind, resource string
	switch obj.(type) {
	case *v1alpha1.Tenant:
		kind, resource = "Tenant", "tenants"
	case *v1alpha1.NamespaceMapping:
		kind, resource = "NamespaceMapping", "namespacemappings"
	case *v1alpha1.EbpfAgentPolicy:
		kind, resource = "EbpfAgentPolicy", "ebpfagentpolicies"
	default:
		t.Fatalf("unsupported admission object %T", obj)
	}
	return &admissionv1.AdmissionRequest{
		UID:       types.UID("req-" + name),
		Kind:      metav1.GroupVersionKind{Group: "monitoring.platform.io", Version: "v1alpha1", Kind: kind},
		Resource:  metav1.GroupVersionResource{Group: "monitoring.platform.io", Version: "v1alpha1", Resource: resource},
		Name:      name,
		Operation: op,
		Object:    runtime.RawExtension{Raw: raw},
		UserInfo:  authenticationv1.UserInfo{Username: "tenant-admin"},
	}
}

func bddHandler(cl client.Reader) (*admission.Handler, *testutil.FakeAuditStore) {
	eval := NewResourceAdmissionEvaluator(ports.DenyAllEvaluator{}, cl)
	audit := &testutil.FakeAuditStore{}
	h := admission.NewHandler(admission.Options{
		Metrics: observability.NewMetrics(prometheus.NewRegistry()),
		Clock:   bddClock(),
	}, eval, audit)
	return h, audit
}

type bddAuditHook struct {
	calls []auditCall
}

type auditCall struct {
	tenantId, subject string
	role              v1alpha1.TenantRole
	action            Action
	allowed           bool
	reason            string
}

func (h *bddAuditHook) RecordAuthorization(_ context.Context, tenantId, subject string, role v1alpha1.TenantRole, action Action, allowed bool, reason string) {
	h.calls = append(h.calls, auditCall{tenantId: tenantId, subject: subject, role: role, action: action, allowed: allowed, reason: reason})
}

type bddHandoff struct {
	requests []ErasureRequest
	err      error
}

func (h *bddHandoff) Handoff(_ context.Context, req ErasureRequest) error {
	h.requests = append(h.requests, req)
	return h.err
}

type bddScopeProvider struct {
	status   *TenancyStatusResponse
	owner    *NamespaceOwnershipResponse
	scope    *TenantScopeResponse
	ownerErr error
	scopeErr error
}

func (p *bddScopeProvider) TenancyStatus(context.Context) (*TenancyStatusResponse, error) {
	return p.status, nil
}
func (p *bddScopeProvider) NamespaceOwnership(context.Context, string) (*NamespaceOwnershipResponse, error) {
	return p.owner, p.ownerErr
}
func (p *bddScopeProvider) TenantScope(context.Context, string) (*TenantScopeResponse, error) {
	return p.scope, p.scopeErr
}

type bddAuthorizer struct {
	principals map[string]Principal
}

func (a *bddAuthorizer) Authorize(_ context.Context, r *http.Request, targetTenantId string) (Principal, error) {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return Principal{}, ErrUnauthenticated
	}
	token := strings.TrimPrefix(auth, "Bearer ")
	p, ok := a.principals[token]
	if !ok {
		return Principal{}, ErrForbiddenScope
	}
	return p, nil
}

// Scenario: US4.1 / BR1.2 — invalid Tenant creation is rejected fail-closed
// with a recorded audit decision and creates no partial state.
func TestBDD_TenantAdmissionRejectsInvalidTenantAndAudits(t *testing.T) {
	cl := bddClient()
	h, audit := bddHandler(cl)

	invalid := bddTenant("team-invalid") // empty namespaces
	resp := h.HandleAdmission(context.Background(), bddAdmissionRequestFor(t, admissionv1.Create, invalid, invalid.Name))
	if resp.Allowed {
		t.Fatal("invalid Tenant with empty namespaces must be denied fail-closed")
	}
	if resp.Result == nil || resp.Result.Code != 403 {
		t.Fatalf("unexpected deny result: %+v", resp.Result)
	}
	entries := audit.Recorded()
	if len(entries) != 1 || entries[0].DecisionType != string(v1alpha1.DecisionAdmissionDeny) || entries[0].Outcome != string(v1alpha1.AuditOutcomeRejected) {
		t.Fatalf("mandatory ADMISSION_DENY audit record missing: %+v", entries)
	}
	if entries[0].Reason == "" || entries[0].Reason == "Denied by policy" {
		t.Fatalf("audit reason must explain validation failure, got %q", entries[0].Reason)
	}
	if !strings.Contains(entries[0].Reason, "namespaces") {
		t.Fatalf("reason must name the invalid field, got %q", entries[0].Reason)
	}
	var tenants v1alpha1.TenantList
	if err := cl.List(context.Background(), &tenants); err != nil {
		t.Fatalf("list tenants: %v", err)
	}
	if len(tenants.Items) != 0 {
		t.Fatalf("denied Tenant must not create partial state, found %d tenants", len(tenants.Items))
	}
	var mappings v1alpha1.NamespaceMappingList
	if err := cl.List(context.Background(), &mappings); err != nil {
		t.Fatalf("list mappings: %v", err)
	}
	if len(mappings.Items) != 0 {
		t.Fatalf("denied Tenant must not create namespace mappings, found %d", len(mappings.Items))
	}

	valid := bddTenant("team-a", "team-a-ns")
	resp = h.HandleAdmission(context.Background(), bddAdmissionRequestFor(t, admissionv1.Create, valid, valid.Name))
	if !resp.Allowed {
		t.Fatalf("valid Tenant must be admitted, got deny: %+v", resp.Result)
	}
	entries = audit.Recorded()
	if len(entries) != 2 || entries[1].DecisionType != string(v1alpha1.DecisionAdmissionAllow) {
		t.Fatalf("valid Tenant must record ADMISSION_ALLOW, got %+v", entries)
	}

	// A second Tenant claiming the same namespace is rejected (BR2.2).
	h2, _ := bddHandler(bddClient(valid))
	conflict := bddTenant("team-b", "team-a-ns")
	resp = h2.HandleAdmission(context.Background(), bddAdmissionRequestFor(t, admissionv1.Create, conflict, conflict.Name))
	if resp.Allowed {
		t.Fatal("Tenant claiming a namespace already owned by another Tenant must be denied")
	}
	if resp.Result == nil || !strings.Contains(resp.Result.Message, "namespace") {
		t.Fatalf("denial must explain namespace ownership conflict: %+v", resp.Result)
	}
}

// Scenario: US4.2 / BR2.2-BR2.3 — owned membership wins over mapping, first
// mapping wins, conflicts are rejected and reported without overwriting.
func TestBDD_NamespaceMappingConflictPrecedence(t *testing.T) {
	idx := NewIndex()
	if err := idx.RegisterOwned("tenant-a", "shared-ns"); err != nil {
		t.Fatalf("register owned: %v", err)
	}
	if err := idx.RegisterMapped("tenant-b", "shared-ns"); !errors.Is(err, ErrNamespaceOwned) {
		t.Fatalf("mapping namespace owned by another tenant must fail with ErrNamespaceOwned, got %v", err)
	}
	if tenant, owned, ok := idx.Resolve("shared-ns"); !ok || tenant != "tenant-a" || !owned {
		t.Fatalf("owned precedence must keep tenant-a, got tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}
	if err := idx.RegisterMapped("tenant-a", "existing-ns"); err != nil {
		t.Fatalf("first mapping: %v", err)
	}
	if err := idx.RegisterMapped("tenant-b", "existing-ns"); !errors.Is(err, ErrNamespaceAlreadyMapped) {
		t.Fatalf("second mapping must fail with ErrNamespaceAlreadyMapped, got %v", err)
	}
	if tenant, owned, ok := idx.Resolve("existing-ns"); !ok || tenant != "tenant-a" || owned {
		t.Fatalf("first mapping must win, got tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}

	// Admission rejects a NamespaceMapping claiming an owned namespace.
	tenantA := bddTenant("tenant-a", "shared-ns")
	tenantB := bddTenant("tenant-b", "tenant-b-ns")
	h, _ := bddHandler(bddClient(tenantA, tenantB))
	mapping := &v1alpha1.NamespaceMapping{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NamespaceMapping"},
		ObjectMeta: metav1.ObjectMeta{Name: "mapping-b", Generation: 1},
		Spec: v1alpha1.NamespaceMappingSpec{
			TenantId: "tenant-b", Namespace: "shared-ns",
			MappingType: v1alpha1.NamespaceMappingTypeMapped, OwnedByTenant: false,
		},
	}
	resp := h.HandleAdmission(context.Background(), bddAdmissionRequestFor(t, admissionv1.Create, mapping, mapping.Name))
	if resp.Allowed {
		t.Fatal("NamespaceMapping claiming an owned namespace must be denied")
	}
	if !strings.Contains(resp.Result.Message, "owned") && !strings.Contains(resp.Result.Message, "namespace") {
		t.Fatalf("denial must explain ownership conflict: %+v", resp.Result)
	}

	// Reconciler reports conflict on the mapping object without indexing it.
	idx2 := NewIndex()
	_ = idx2.RegisterMapped("tenant-a", "existing-ns")
	cl := bddClient(tenantA, tenantB, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "grab-ns"}}, &v1alpha1.NamespaceMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "mapping-b", Generation: 1},
		Spec: v1alpha1.NamespaceMappingSpec{
			TenantId: "tenant-a", Namespace: "grab-ns",
			MappingType: v1alpha1.NamespaceMappingTypeMapped, OwnedByTenant: false,
		},
	}, &v1alpha1.NamespaceMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "grab-ns", Generation: 1},
		Spec: v1alpha1.NamespaceMappingSpec{
			TenantId: "tenant-b", Namespace: "grab-ns",
			MappingType: v1alpha1.NamespaceMappingTypeMapped, OwnedByTenant: false,
		},
	})
	rec, events := testutil.FakeRecorder()
	r := &NamespaceMappingReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: bddFreshMetrics(), Index: idx2}
	if _, err := r.Reconcile(context.Background(), ctrlRequest("grab-ns")); err != nil {
		t.Fatalf("reconcile mapping: %v", err)
	}
	got := &v1alpha1.NamespaceMapping{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "grab-ns"}, got); err != nil {
		t.Fatalf("get mapping: %v", err)
	}
	if got.Status.Status != string(v1alpha1.NamespaceMappingStatusConflict) {
		t.Fatalf("competing mapping must be status Conflict, got %q (%s)", got.Status.Status, got.Status.Message)
	}
	if !testutil.HasEvent(events)("NamespaceMappingConflict") {
		t.Fatalf("expected NamespaceMappingConflict event")
	}
	if tenant, _, ok := idx2.Resolve("grab-ns"); ok && tenant != "tenant-a" {
		t.Fatalf("conflict must not overwrite first mapping, got %q", tenant)
	}
}

// Scenario: US4.3 / BR3.1-BR3.3 — suspend retains data; default delete retains
// namespaces/workloads/telemetry; explicit deletion requires an immutable
// audited record and hands erasure to U14.
func TestBDD_SuspendAndDeletionRetentionSemantics(t *testing.T) {
	clock := bddClock()
	suspended := bddTenant("team-a", "team-a-ns")
	suspended.Spec.Suspended = true
	suspended.Finalizers = []string{Finalizer}
	cl := bddClient(suspended)
	metrics := bddFreshMetrics()
	enf := NewEnforcer(clock, nil)
	r := &TenantReconciler{Client: cl, Recorder: nil, Clock: clock, Metrics: metrics, Index: NewIndex(), Enforcer: enf}
	if _, err := r.Reconcile(context.Background(), ctrlRequest("team-a")); err != nil {
		t.Fatalf("reconcile suspended: %v", err)
	}
	got := &v1alpha1.Tenant{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "team-a"}, got); err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	if got.Status.Phase != v1alpha1.TenantPhaseSuspended {
		t.Fatalf("phase must be Suspended, got %q", got.Status.Phase)
	}
	if err := enf.AllowRequest("team-a"); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("suspended tenant requests must be denied, got %v", err)
	}

	// Default delete: finalizer removed, namespaces/workloads/telemetry retained,
	// only U2-owned management objects deleted.
	tenant := bddTenant("team-del", "team-del-ns")
	tenant.Finalizers = []string{Finalizer}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-del-ns"}}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team-del-ns"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "registry.local/app@sha256:abc"}}},
			},
		},
	}
	mapping := &v1alpha1.NamespaceMapping{
		ObjectMeta: metav1.ObjectMeta{Name: OwnedMappingName("team-del-ns"), Labels: map[string]string{LabelTenant: "team-del", LabelManagedBy: ManagedByValue}},
		Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "team-del", Namespace: "team-del-ns", MappingType: v1alpha1.NamespaceMappingTypeOwned, OwnedByTenant: true},
	}
	rb := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: RoleBindingName("team-del", v1alpha1.TenantRoleViewer), Namespace: "team-del-ns", Labels: map[string]string{LabelTenant: "team-del", LabelManagedBy: ManagedByValue}},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
		Subjects:   []rbacv1.Subject{{Kind: "User", Name: "viewer"}},
	}
	quota := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: QuotaName, Namespace: "team-del-ns", Labels: map[string]string{LabelTenant: "team-del", LabelManagedBy: ManagedByValue}},
		Spec:       corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{}},
	}
	cl2 := bddClient(tenant, ns, dep, mapping, rb, quota)
	r2 := &TenantReconciler{Client: cl2, Clock: clock, Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(clock, nil)}
	if err := cl2.Delete(context.Background(), tenant); err != nil {
		t.Fatalf("delete tenant: %v", err)
	}
	deleting := &v1alpha1.Tenant{}
	if err := cl2.Get(context.Background(), types.NamespacedName{Name: "team-del"}, deleting); err != nil {
		t.Fatalf("get deleting tenant: %v", err)
	}
	if deleting.DeletionTimestamp.IsZero() {
		t.Fatal("fake client must set deletionTimestamp with finalizer present")
	}
	if _, err := r2.Reconcile(context.Background(), ctrlRequest("team-del")); err != nil {
		t.Fatalf("reconcile default delete: %v", err)
	}
	if err := cl2.Get(context.Background(), types.NamespacedName{Name: "team-del"}, &v1alpha1.Tenant{}); !apierrors.IsNotFound(err) {
		t.Fatalf("tenant should be gone after finalizer removal, got %v", err)
	}
	if err := cl2.Get(context.Background(), types.NamespacedName{Name: "team-del-ns"}, &corev1.Namespace{}); err != nil {
		t.Fatalf("default delete must retain namespace: %v", err)
	}
	if err := cl2.Get(context.Background(), types.NamespacedName{Namespace: "team-del-ns", Name: "web"}, &appsv1.Deployment{}); err != nil {
		t.Fatalf("default delete must retain workloads: %v", err)
	}
	if err := cl2.Get(context.Background(), types.NamespacedName{Name: OwnedMappingName("team-del-ns")}, &v1alpha1.NamespaceMapping{}); !apierrors.IsNotFound(err) {
		t.Fatalf("default delete must remove U2-owned NamespaceMapping, got %v", err)
	}
	if err := cl2.Get(context.Background(), types.NamespacedName{Namespace: "team-del-ns", Name: RoleBindingName("team-del", v1alpha1.TenantRoleViewer)}, &rbacv1.RoleBinding{}); !apierrors.IsNotFound(err) {
		t.Fatalf("default delete must remove U2-owned RoleBinding, got %v", err)
	}
	if err := cl2.Get(context.Background(), types.NamespacedName{Namespace: "team-del-ns", Name: QuotaName}, &corev1.ResourceQuota{}); !apierrors.IsNotFound(err) {
		t.Fatalf("default delete must remove U2-owned ResourceQuota, got %v", err)
	}

	// Explicit deletion refused without an immutable audit record.
	explicit := bddTenant("team-x", "team-x-ns")
	explicit.Spec.DeletionRequested = true
	explicit.Spec.DeletionDecisionRef = "missing-decision"
	cl3 := bddClient(explicit, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-x-ns"}})
	handoff := &bddHandoff{}
	r3 := &TenantReconciler{Client: cl3, Clock: clock, Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(clock, nil), ErasureHandoff: handoff}
	if _, err := r3.Reconcile(context.Background(), ctrlRequest("team-x")); err != nil {
		t.Fatalf("reconcile explicit delete without record: %v", err)
	}
	gotX := &v1alpha1.Tenant{}
	if err := cl3.Get(context.Background(), types.NamespacedName{Name: "team-x"}, gotX); err != nil {
		t.Fatalf("get tenant x: %v", err)
	}
	if gotX.Status.DeletionStatus != v1alpha1.DeletionStatusFailed {
		t.Fatalf("explicit deletion without record must fail, got %q", gotX.Status.DeletionStatus)
	}
	if len(handoff.requests) != 0 {
		t.Fatalf("erasure handoff must not run without valid record")
	}
	if err := cl3.Get(context.Background(), types.NamespacedName{Name: "team-x-ns"}, &corev1.Namespace{}); err != nil {
		t.Fatalf("refused deletion must retain namespaces: %v", err)
	}

	// Admission refuses deletion without valid immutable record.
	h, _ := bddHandler(bddClient(explicit))
	resp := h.HandleAdmission(context.Background(), bddAdmissionRequestFor(t, admissionv1.Update, explicit, explicit.Name))
	if resp.Allowed {
		t.Fatal("admission must refuse explicit deletion without existing immutable AuditDecisionRecord")
	}

	// Explicit deletion with valid immutable record completes, hands erasure and
	// deletes only U2-owned objects.
	record := bddValidDecisionRecord("del-decision")
	explicit2 := bddTenant("team-y", "team-y-ns")
	explicit2.Spec.DeletionRequested = true
	explicit2.Spec.DeletionDecisionRef = "del-decision"
	explicit2.Spec.Retention = &v1alpha1.TenantRetentionPolicy{}
	ownedRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: RoleBindingName("team-y", v1alpha1.TenantRoleViewer), Namespace: "team-y-ns", Labels: map[string]string{LabelTenant: "team-y", LabelManagedBy: ManagedByValue}},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
		Subjects:   []rbacv1.Subject{{Kind: "User", Name: "viewer"}},
	}
	cl4 := bddClient(record, explicit2, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-y-ns"}}, ownedRB)
	handoff2 := &bddHandoff{}
	r4 := &TenantReconciler{Client: cl4, Recorder: nil, Clock: clock, Metrics: bddFreshMetrics(), Index: NewIndex(), Enforcer: NewEnforcer(clock, nil), ErasureHandoff: handoff2}
	if _, err := r4.Reconcile(context.Background(), ctrlRequest("team-y")); err != nil {
		t.Fatalf("reconcile explicit delete with record: %v", err)
	}
	gotY := &v1alpha1.Tenant{}
	if err := cl4.Get(context.Background(), types.NamespacedName{Name: "team-y"}, gotY); err != nil {
		t.Fatalf("get tenant y: %v", err)
	}
	if gotY.Status.DeletionStatus != v1alpha1.DeletionStatusCompleted || gotY.Status.DeletionDecisionId != "del-decision" {
		t.Fatalf("expected Completed/deletion decision id, got %+v", gotY.Status)
	}
	if len(handoff2.requests) != 1 {
		t.Fatalf("erasure handoff must be called once with tenant scope, got %d", len(handoff2.requests))
	}
	if handoff2.requests[0].TenantId != "team-y" || handoff2.requests[0].Retention.MetricsDays != 90 || handoff2.requests[0].Retention.LogsDays != 30 || handoff2.requests[0].Retention.TracesDays != 30 {
		t.Fatalf("erasure handoff must carry tenant scope with default retention: %+v", handoff2.requests[0])
	}
	if err := cl4.Get(context.Background(), types.NamespacedName{Namespace: "team-y-ns", Name: RoleBindingName("team-y", v1alpha1.TenantRoleViewer)}, &rbacv1.RoleBinding{}); !apierrors.IsNotFound(err) {
		t.Fatalf("explicit deletion must delete U2-owned RoleBinding, got %v", err)
	}
	if err := cl4.Get(context.Background(), types.NamespacedName{Name: "team-y-ns"}, &corev1.Namespace{}); err != nil {
		t.Fatalf("explicit deletion must not delete namespaces (U14 owns data scope): %v", err)
	}

	// Admission allows explicit deletion with the valid immutable record.
	h2, _ := bddHandler(bddClient(record, explicit2))
	resp = h2.HandleAdmission(context.Background(), bddAdmissionRequestFor(t, admissionv1.Update, explicit2, explicit2.Name))
	if !resp.Allowed {
		t.Fatalf("admission must allow explicit deletion with valid immutable record, got %+v", resp.Result)
	}
}

// Scenario: US4.7 / BR7.1-BR7.3 — viewer denied writes, operator/admin
// permissions, audited decisions, role changes effective next request.
func TestBDD_RBACViewerOperatorAdminAndAudit(t *testing.T) {
	ctx := context.Background()
	resolver := NewStaticRoleResolver()
	_ = resolver.SetRole("tenant-a", "alice", v1alpha1.TenantRoleViewer)
	_ = resolver.SetRole("tenant-a", "olivia", v1alpha1.TenantRoleOperator)
	_ = resolver.SetRole("tenant-a", "adam", v1alpha1.TenantRoleAdmin)
	hook := &bddAuditHook{}
	authz := NewAuthorizer(resolver, hook)

	if err := authz.Authorize(ctx, "tenant-a", "alice", ActionReadMetrics); err != nil {
		t.Fatalf("viewer read must be allowed: %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "alice", ActionWriteWaivers); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("viewer write must be denied with clear authorization error, got %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "olivia", ActionWriteWaivers); err != nil {
		t.Fatalf("operator operational write must be allowed: %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "olivia", ActionManageTenantRBAC); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("operator must not manage tenant RBAC, got %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "adam", ActionManageTenantRBAC); err != nil {
		t.Fatalf("admin tenant RBAC management must be allowed: %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "nobody", ActionReadMetrics); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("unmapped subject must be denied fail-closed, got %v", err)
	}
	if len(hook.calls) < 5 {
		t.Fatalf("every authorization decision must be audited, got %d calls", len(hook.calls))
	}
	last := hook.calls[len(hook.calls)-1]
	if last.allowed || last.action != ActionReadMetrics || last.subject != "nobody" {
		t.Fatalf("audit hook must record denied decision: %+v", last)
	}

	// Role updates take effect on the next request (no stale cache).
	_ = resolver.SetRole("tenant-a", "alice", v1alpha1.TenantRoleAdmin)
	if err := authz.Authorize(ctx, "tenant-a", "alice", ActionManageTenantRBAC); err != nil {
		t.Fatalf("updated role must take effect on next request: %v", err)
	}

	// RoleBinding builder uses built-in ClusterRoles scoped to namespaces, never cluster-admin.
	for _, tc := range []struct {
		role v1alpha1.TenantRole
		want string
	}{
		{v1alpha1.TenantRoleViewer, "view"},
		{v1alpha1.TenantRoleOperator, "edit"},
		{v1alpha1.TenantRoleAdmin, "admin"},
	} {
		rb, err := RoleBindingForTenant("tenant-a", "team-a-ns", v1alpha1.TenantRBACBinding{
			Role:     tc.role,
			Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "subject"}},
		})
		if err != nil {
			t.Fatalf("build role binding %s: %v", tc.role, err)
		}
		if rb.RoleRef.Kind != "ClusterRole" || rb.RoleRef.Name != tc.want {
			t.Fatalf("role %s must reference built-in ClusterRole %q, got %+v", tc.role, tc.want, rb.RoleRef)
		}
		if rb.Namespace != "team-a-ns" {
			t.Fatalf("RoleBinding must be namespace-scoped, got %q", rb.Namespace)
		}
		if rb.RoleRef.Name == "cluster-admin" {
			t.Fatal("no tenant binding may grant cluster-admin")
		}
	}
}

// Scenario: US4.5 / BR5.1-BR5.2 — unscoped and cross-tenant queries are denied;
// scope API enforces tenant isolation and fail-closed auth.
func TestBDD_TenantIsolationScopeGuardAndAPI(t *testing.T) {
	idx := NewIndex()
	if err := idx.SetTenantOwned("tenant-a", []string{"ns-a"}); err != nil {
		t.Fatalf("set owned a: %v", err)
	}
	if err := idx.SetTenantOwned("tenant-b", []string{"ns-b"}); err != nil {
		t.Fatalf("set owned b: %v", err)
	}
	if err := idx.CheckQueryScope("", "tenant-a"); !errors.Is(err, ErrTenantScopeRequired) {
		t.Fatalf("unscoped query must be rejected, got %v", err)
	}
	if err := idx.CheckQueryScope("", ""); !errors.Is(err, ErrTenantScopeRequired) {
		t.Fatalf("missing scope must be rejected, got %v", err)
	}
	if err := idx.CheckQueryScope("tenant-a", "tenant-b"); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("cross-tenant query must be rejected, got %v", err)
	}
	if err := idx.CheckQueryScope("tenant-a", "tenant-a"); err != nil {
		t.Fatalf("same-tenant query must be allowed: %v", err)
	}
	if tenant, err := idx.TenantScope("ns-a"); err != nil || tenant != "tenant-a" {
		t.Fatalf("namespace scope resolution failed: tenant=%q err=%v", tenant, err)
	}
	if _, err := idx.TenantScope("unmapped"); !errors.Is(err, ErrTenantScopeRequired) {
		t.Fatalf("unmapped namespace must be denied fail-closed, got %v", err)
	}

	provider := &bddScopeProvider{
		status: &TenancyStatusResponse{
			TenantStatus: "Ready",
			Tenants: []TenantStatusSummary{
				{Name: "tenant-a", Namespaces: []string{"ns-a"}},
				{Name: "tenant-b", Namespaces: []string{"ns-b"}},
			},
			NamespaceMappings: []NamespaceMappingSummary{
				{Namespace: "ns-a", TenantId: "tenant-a"},
				{Namespace: "ns-b", TenantId: "tenant-b"},
			},
			Conditions: []v1alpha1.OperatorCondition{},
		},
		owner: &NamespaceOwnershipResponse{Namespace: "ns-a", TenantId: "tenant-a", Owned: true, Quotas: map[string]interface{}{"pods": float64(10)}},
		scope: &TenantScopeResponse{
			TenantId:           "tenant-a",
			Namespaces:         []string{"ns-a"},
			Retention:          RetentionScope{MetricsDays: 30, LogsDays: 7, TracesDays: 7},
			Deletion:           DeletionScope{Requested: false, Status: v1alpha1.DeletionStatusNotRequested},
			DataClassification: []string{"internal"},
		},
	}
	authz := &bddAuthorizer{principals: map[string]Principal{
		"alice": {Subject: "alice", Tenants: []string{"tenant-a"}},
	}}
	api := NewScopeAPI(provider, authz, bddFreshMetrics())
	mux := api.Handler()

	do := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("/api/v1/tenancy/tenants/tenant-a/scope", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing credentials must be 401, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/v1/tenancy/tenants/tenant-a/scope", "unknown"); rec.Code != http.StatusForbidden {
		t.Fatalf("unknown credentials must be 403, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/v1/tenancy/tenants/tenant-b/scope", "alice"); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant A must not read tenant B scope, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/v1/tenancy/tenants/tenant-a/scope", "alice"); rec.Code != http.StatusOK {
		t.Fatalf("tenant A own scope must be 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	rec := do("/api/v1/tenancy/status", "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("status endpoint must be 200 for allowed tenant, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "tenant-b") {
		t.Fatalf("status response leaked tenant B to tenant A: %s", rec.Body.String())
	}
	if rec := do("/api/v1/tenancy/namespaces/ns-a/ownership", "alice"); rec.Code != http.StatusOK {
		t.Fatalf("ownership endpoint must be 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/v1/tenancy/tenants/%20/scope", "alice"); rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
		t.Fatalf("invalid tenant id must be 400/404, got %d", rec.Code)
	}
	if rec := do("/api/v1/tenancy/tenants/tenant-a/scope", "alice"); rec.Code == http.StatusOK && rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("responses must carry X-Request-Id")
	}
}

// Scenario: US4.4 / BR4.1-BR4.3 — per-tenant quota/rate enforcement with
// noisy-neighbour isolation and recovery.
func TestBDD_QuotaAndRateLimitEnforcementIsolation(t *testing.T) {
	clock := bddClock()
	enf := NewEnforcer(clock, nil)
	enf.SetQuota("tenant-a", &v1alpha1.TenantQuotas{Pods: int32Ptr(2)})
	enf.SetQuota("tenant-b", &v1alpha1.TenantQuotas{Pods: int32Ptr(10)})

	if err := enf.CheckQuota("tenant-a", ResourceUsage{Pods: 3}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("tenant A over quota must be rejected, got %v", err)
	}
	if got := enf.QuotaStatus("tenant-a"); got != v1alpha1.EnforcementStatusExceeded {
		t.Fatalf("tenant A quota status must be Exceeded, got %q", got)
	}
	if err := enf.CheckQuota("tenant-b", ResourceUsage{Pods: 5}); err != nil {
		t.Fatalf("tenant B must remain unaffected by tenant A breach: %v", err)
	}
	if got := enf.QuotaStatus("tenant-b"); got != v1alpha1.EnforcementStatusEnforced {
		t.Fatalf("tenant B quota status must be Enforced, got %q", got)
	}
	if err := enf.CheckQuota("tenant-a", ResourceUsage{Pods: 1}); err != nil {
		t.Fatalf("within-limits usage must recover: %v", err)
	}
	if got := enf.QuotaStatus("tenant-a"); got != v1alpha1.EnforcementStatusEnforced {
		t.Fatalf("tenant A quota status must return to Enforced, got %q", got)
	}

	enf.SetRateLimits("tenant-a", &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(60)})
	enf.SetRateLimits("tenant-b", &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(60)})
	for i := 0; i < 60; i++ {
		if err := enf.AllowRequest("tenant-a"); err != nil {
			t.Fatalf("request %d within limit: %v", i, err)
		}
	}
	if err := enf.AllowRequest("tenant-a"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("tenant A exceeding requests must be throttled, got %v", err)
	}
	if got := enf.RateLimitStatus("tenant-a"); got != v1alpha1.EnforcementStatusThrottled {
		t.Fatalf("tenant A rate status must be Throttled, got %q", got)
	}
	if err := enf.AllowRequest("tenant-b"); err != nil {
		t.Fatalf("tenant B must remain unaffected by tenant A throttle: %v", err)
	}
	clock.Advance(time.Second)
	if err := enf.AllowRequest("tenant-a"); err != nil {
		t.Fatalf("tenant A bucket must recover over time: %v", err)
	}
	if got := enf.RateLimitStatus("tenant-a"); got != v1alpha1.EnforcementStatusEnforced {
		t.Fatalf("tenant A rate status must recover to Enforced, got %q", got)
	}
}

// Scenario: US5.5 / BR8.1-BR8.3 — eBPF agent policy disabled by default,
// enabled requires dedicated SA, minimal privileges, isolation and hardening.
func TestBDD_EbpfAgentPolicyValidation(t *testing.T) {
	disabled := &v1alpha1.EbpfAgentPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 1},
	}
	if err := ValidateEbpfAgentPolicySpec(disabled.Spec); err != nil {
		t.Fatalf("disabled default policy must validate: %v", err)
	}
	cl := bddClient(disabled)
	metrics := bddFreshMetrics()
	r := &EbpfAgentPolicyReconciler{Client: cl, Clock: bddClock(), Metrics: metrics}
	if _, err := r.Reconcile(context.Background(), ctrlRequest("default")); err != nil {
		t.Fatalf("reconcile disabled policy: %v", err)
	}
	got := &v1alpha1.EbpfAgentPolicy{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "default"}, got); err != nil {
		t.Fatalf("get policy: %v", err)
	}
	if !got.Status.Validated {
		t.Fatalf("disabled policy is valid and inactive; conditions=%+v", got.Status.Conditions)
	}

	badCases := []*v1alpha1.EbpfAgentPolicySpec{
		{Enabled: true}, // no service account, no hardening
		{Enabled: true, ServiceAccountName: "operator-core-manager", MinimalPrivileges: []string{"CAP_BPF"}, IsolatedFromOperatorRBAC: boolPtr(true), ImageHardeningValidated: true, SecurityTestRef: "test://x"},
		{Enabled: true, ServiceAccountName: "ebpf-agent", MinimalPrivileges: []string{"*"}, IsolatedFromOperatorRBAC: boolPtr(true), ImageHardeningValidated: true, SecurityTestRef: "test://x"},
		{Enabled: true, ServiceAccountName: "ebpf-agent", MinimalPrivileges: []string{"CAP_BPF"}, IsolatedFromOperatorRBAC: boolPtr(false), ImageHardeningValidated: true, SecurityTestRef: "test://x"},
		{Enabled: true, ServiceAccountName: "ebpf-agent", MinimalPrivileges: []string{"CAP_BPF"}, IsolatedFromOperatorRBAC: boolPtr(true), ImageHardeningValidated: false, SecurityTestRef: "test://x"},
	}
	for i, spec := range badCases {
		if err := ValidateEbpfAgentPolicySpec(*spec); err == nil {
			t.Fatalf("bad case %d must fail validation: %+v", i, spec)
		}
		policy := &v1alpha1.EbpfAgentPolicy{ObjectMeta: metav1.ObjectMeta{Name: "bad", Generation: int64(i + 2)}, Spec: *spec}
		clBad := bddClient(policy)
		m := bddFreshMetrics()
		rec := &EbpfAgentPolicyReconciler{Client: clBad, Clock: bddClock(), Metrics: m}
		if _, err := rec.Reconcile(context.Background(), ctrlRequest("bad")); err != nil {
			t.Fatalf("reconcile bad policy: %v", err)
		}
		out := &v1alpha1.EbpfAgentPolicy{}
		if err := clBad.Get(context.Background(), types.NamespacedName{Name: "bad"}, out); err != nil {
			t.Fatalf("get bad policy: %v", err)
		}
		if out.Status.Validated {
			t.Fatalf("bad case %d must not be Validated", i)
		}
		if !hasCondition(out.Status.Conditions, ConditionReady, metav1.ConditionFalse) {
			t.Fatalf("bad case %d must set Ready=False condition: %+v", i, out.Status.Conditions)
		}
	}

	validSpec := &v1alpha1.EbpfAgentPolicySpec{
		Enabled:                  true,
		ServiceAccountName:       "ebpf-agent",
		MinimalPrivileges:        []string{"CAP_BPF", "CAP_PERFMON"},
		IsolatedFromOperatorRBAC: boolPtr(true),
		ImageHardeningValidated:  true,
		SecurityTestRef:          "security-test://ebpf/hardening-2026",
	}
	if err := ValidateEbpfAgentPolicySpec(*validSpec); err != nil {
		t.Fatalf("valid enabled policy must validate: %v", err)
	}
	validPolicy := &v1alpha1.EbpfAgentPolicy{ObjectMeta: metav1.ObjectMeta{Name: "enabled", Generation: 1}, Spec: *validSpec}
	clValid := bddClient(validPolicy)
	mValid := bddFreshMetrics()
	recValid := &EbpfAgentPolicyReconciler{Client: clValid, Clock: bddClock(), Metrics: mValid}
	if _, err := recValid.Reconcile(context.Background(), ctrlRequest("enabled")); err != nil {
		t.Fatalf("reconcile valid enabled policy: %v", err)
	}
	out := &v1alpha1.EbpfAgentPolicy{}
	if err := clValid.Get(context.Background(), types.NamespacedName{Name: "enabled"}, out); err != nil {
		t.Fatalf("get enabled policy: %v", err)
	}
	if !out.Status.Validated || !hasCondition(out.Status.Conditions, ConditionReady, metav1.ConditionTrue) {
		t.Fatalf("valid enabled policy must be Validated with Ready=True: %+v", out.Status)
	}
}

// Scenario: US4.6 / BR6.3 — a controller action denied by Kubernetes RBAC
// (Forbidden) is terminal, recorded as condition/Event and not retried.
func TestBDD_ForbiddenReconcileIsTerminal(t *testing.T) {
	tenant := bddTenant("team-forbidden", "team-forbidden-ns")
	tenant.Finalizers = []string{Finalizer}
	base := bddClient(tenant)
	cl := &forbiddenClient{Client: base}
	rec, events := testutil.FakeRecorder()
	metrics := bddFreshMetrics()
	r := &TenantReconciler{Client: cl, Recorder: rec, Clock: bddClock(), Metrics: metrics, Index: NewIndex(), Enforcer: NewEnforcer(bddClock(), nil)}
	res, err := r.Reconcile(context.Background(), ctrlRequest("team-forbidden"))
	if err != nil {
		t.Fatalf("Forbidden must be terminal (no error => no endless retry), got %v", err)
	}
	if res.Requeue || res.RequeueAfter > 0 {
		t.Fatalf("Forbidden must not requeue: %+v", res)
	}
	if !testutil.HasEvent(events)("AuthorizationFailed") {
		t.Fatalf("expected AuthorizationFailed event for terminal forbidden")
	}
}

func ctrlRequest(name string) ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Name: name}}
}

func int32Ptr(v int32) *int32 { return &v }

func boolPtr(v bool) *bool { return &v }

func hasCondition(conds []v1alpha1.OperatorCondition, condType string, status metav1.ConditionStatus) bool {
	for _, c := range conds {
		if c.Type == condType && c.Status == status {
			return true
		}
	}
	return false
}

// forbiddenClient makes every write return a Kubernetes Forbidden error.
type forbiddenClient struct {
	client.Client
}

func (f *forbiddenClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	return apierrors.NewForbidden(corev1.Resource("tenants"), obj.GetName(), errors.New("RBAC denied"))
}
func (f *forbiddenClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	return apierrors.NewForbidden(corev1.Resource("tenants"), obj.GetName(), errors.New("RBAC denied"))
}
func (f *forbiddenClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	return apierrors.NewForbidden(corev1.Resource("tenants"), obj.GetName(), errors.New("RBAC denied"))
}
func (f *forbiddenClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	return apierrors.NewForbidden(corev1.Resource("tenants"), obj.GetName(), errors.New("RBAC denied"))
}
func (f *forbiddenClient) Status() client.SubResourceWriter {
	return &forbiddenStatusWriter{SubResourceWriter: f.Client.Status()}
}

type forbiddenStatusWriter struct {
	client.SubResourceWriter
}

func (w *forbiddenStatusWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	return apierrors.NewForbidden(corev1.Resource("tenants"), obj.GetName(), errors.New("RBAC denied"))
}
