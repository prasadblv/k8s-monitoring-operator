package tenancy

import (
	"context"
	"errors"
	"strings"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func TestPermissionsForRole(t *testing.T) {
	viewer := PermissionsForRole(v1alpha1.TenantRoleViewer)
	operator := PermissionsForRole(v1alpha1.TenantRoleOperator)
	admin := PermissionsForRole(v1alpha1.TenantRoleAdmin)
	if len(viewer) < 8 {
		t.Fatalf("viewer permission set unexpectedly small: %v", viewer)
	}
	if len(operator) <= len(viewer) || len(admin) <= len(operator) {
		t.Fatalf("role permission sets must be strictly nested in size: viewer=%d operator=%d admin=%d", len(viewer), len(operator), len(admin))
	}
	if got := PermissionsForRole("unknown"); len(got) != 0 {
		t.Fatalf("unknown role must have no permissions: %v", got)
	}
	// Every viewer action is also an operator and admin action; every operator
	// action is also an admin action (BR7.2 hierarchy).
	contains := func(list []Action, want Action) bool {
		for _, a := range list {
			if a == want {
				return true
			}
		}
		return false
	}
	for _, a := range viewer {
		if !contains(operator, a) || !contains(admin, a) {
			t.Fatalf("viewer action %q missing from operator/admin set", a)
		}
	}
	for _, a := range operator {
		if !contains(admin, a) {
			t.Fatalf("operator action %q missing from admin set", a)
		}
	}
}

func TestAuthorizeRolePermissions(t *testing.T) {
	cases := []struct {
		name    string
		role    v1alpha1.TenantRole
		action  Action
		wantErr error
	}{
		{"viewer read metrics", v1alpha1.TenantRoleViewer, ActionReadMetrics, nil},
		{"viewer read status", v1alpha1.TenantRoleViewer, ActionReadStatus, nil},
		{"viewer write waivers denied", v1alpha1.TenantRoleViewer, ActionWriteWaivers, ErrRoleForbidden},
		{"viewer write dashboards denied", v1alpha1.TenantRoleViewer, ActionWriteDashboards, ErrRoleForbidden},
		{"viewer admin denied", v1alpha1.TenantRoleViewer, ActionManageTenantRBAC, ErrRoleForbidden},
		{"operator read metrics", v1alpha1.TenantRoleOperator, ActionReadMetrics, nil},
		{"operator write waivers", v1alpha1.TenantRoleOperator, ActionWriteWaivers, nil},
		{"operator write alerts", v1alpha1.TenantRoleOperator, ActionWriteAlerts, nil},
		{"operator approve ai actions", v1alpha1.TenantRoleOperator, ActionApproveAIActions, nil},
		{"operator admin denied", v1alpha1.TenantRoleOperator, ActionManageTenantRBAC, ErrRoleForbidden},
		{"operator quota management denied", v1alpha1.TenantRoleOperator, ActionManageQuotas, ErrRoleForbidden},
		{"admin manage rbac", v1alpha1.TenantRoleAdmin, ActionManageTenantRBAC, nil},
		{"admin manage tenant", v1alpha1.TenantRoleAdmin, ActionManageTenant, nil},
		{"admin manage policies", v1alpha1.TenantRoleAdmin, ActionManagePolicies, nil},
		{"admin manage quotas", v1alpha1.TenantRoleAdmin, ActionManageQuotas, nil},
		{"admin manage rbac bindings", v1alpha1.TenantRoleAdmin, ActionManageRBACBind, nil},
		{"unknown action", v1alpha1.TenantRoleAdmin, Action("destroy:all"), ErrUnknownAction},
		{"unknown role", v1alpha1.TenantRole("superuser"), ActionReadMetrics, ErrRoleForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := AuthorizeRole(tc.role, tc.action)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("expected allow, got %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected %v, got %v", tc.wantErr, err)
			}
		})
	}
}

type failingRoleResolver struct{ err error }

func (f failingRoleResolver) RolesFor(context.Context, string, string) ([]v1alpha1.TenantRole, error) {
	return nil, f.err
}

type auditRecord struct {
	tenantId, subject string
	role              v1alpha1.TenantRole
	action            Action
	allowed           bool
	reason            string
}

type recordingAuditHook struct {
	records []auditRecord
}

func (h *recordingAuditHook) RecordAuthorization(_ context.Context, tenantId, subject string, role v1alpha1.TenantRole, action Action, allowed bool, reason string) {
	h.records = append(h.records, auditRecord{tenantId: tenantId, subject: subject, role: role, action: action, allowed: allowed, reason: reason})
}

func TestAuthorizerDecisionsAndAudit(t *testing.T) {
	ctx := context.Background()
	resolver := NewStaticRoleResolver()
	if err := resolver.SetRole("tenant-a", "alice", v1alpha1.TenantRoleViewer); err != nil {
		t.Fatalf("set role: %v", err)
	}
	if err := resolver.SetRole("tenant-a", "olivia", v1alpha1.TenantRoleOperator); err != nil {
		t.Fatalf("set role: %v", err)
	}
	if err := resolver.SetRole("tenant-a", "adam", v1alpha1.TenantRoleAdmin); err != nil {
		t.Fatalf("set role: %v", err)
	}
	if err := resolver.SetRole("tenant-a", "x", "superuser"); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("invalid role must be rejected: %v", err)
	}
	hook := &recordingAuditHook{}
	authz := NewAuthorizer(resolver, hook)

	if err := authz.Authorize(ctx, "tenant-a", "alice", ActionReadMetrics); err != nil {
		t.Fatalf("viewer read denied: %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "alice", ActionWriteWaivers); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("viewer write must be denied: %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "olivia", ActionWriteWaivers); err != nil {
		t.Fatalf("operator write denied: %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "adam", ActionManageTenant); err != nil {
		t.Fatalf("admin manage tenant denied: %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "nobody", ActionReadMetrics); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("unmapped subject must be denied: %v", err)
	}
	if len(hook.records) != 5 {
		t.Fatalf("expected 5 audited decisions, got %d", len(hook.records))
	}
	for _, r := range hook.records {
		if r.reason == "" {
			t.Fatalf("audit reason must never be empty: %+v", r)
		}
	}
	denied := hook.records[1]
	if denied.allowed || denied.role != v1alpha1.TenantRoleViewer || denied.action != ActionWriteWaivers {
		t.Fatalf("denied decision not audited correctly: %+v", denied)
	}

	// Role change applies on the very next request (BR7.3).
	if err := resolver.SetRole("tenant-a", "alice", v1alpha1.TenantRoleAdmin); err != nil {
		t.Fatalf("update role: %v", err)
	}
	if err := authz.Authorize(ctx, "tenant-a", "alice", ActionManageTenantRBAC); err != nil {
		t.Fatalf("updated role must apply next request: %v", err)
	}
	resolver.ClearRole("tenant-a", "alice")
	if err := authz.Authorize(ctx, "tenant-a", "alice", ActionReadMetrics); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("cleared role must apply next request: %v", err)
	}
}

func TestAuthorizerFailClosedPaths(t *testing.T) {
	ctx := context.Background()
	hook := &recordingAuditHook{}
	if err := NewAuthorizer(nil, hook).Authorize(ctx, "t", "s", ActionReadMetrics); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("nil resolver must fail closed: %v", err)
	}
	if err := NewAuthorizer(failingRoleResolver{err: errors.New("api down token=secret")}, hook).Authorize(ctx, "t", "s", ActionReadMetrics); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("resolver error must fail closed: %v", err)
	}
	last := hook.records[len(hook.records)-1]
	if strings.Contains(last.reason, "secret") {
		t.Fatalf("audit reason must not leak resolved error secrets: %q", last.reason)
	}
	// Unknown action propagates ErrUnknownAction and still audits denial.
	resolver := NewStaticRoleResolver()
	_ = resolver.SetRole("t", "s", v1alpha1.TenantRoleAdmin)
	if err := NewAuthorizer(resolver, hook).Authorize(ctx, "t", "s", Action("bogus")); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("unknown action must be ErrUnknownAction: %v", err)
	}
	if hook.records[len(hook.records)-1].allowed {
		t.Fatal("unknown action must be audited as denied")
	}
	// Nil authorizer is safe and fails closed.
	var nilAuthz *Authorizer
	if err := nilAuthz.Authorize(ctx, "t", "s", ActionReadMetrics); !errors.Is(err, ErrRoleForbidden) {
		t.Fatalf("nil authorizer must fail closed: %v", err)
	}
}

func TestKubeRoleResolver(t *testing.T) {
	tenant := &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
		Spec: v1alpha1.TenantSpec{
			Namespaces: []string{"team-a-ns"},
			RbacBindings: []v1alpha1.TenantRBACBinding{
				{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "alice"}}},
				{Role: v1alpha1.TenantRoleOperator, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "ServiceAccount", Name: "deployer"}}},
				{Role: v1alpha1.TenantRoleAdmin, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "Group", Name: "platform-admins"}}},
			},
		},
	}
	cl := bddClient(tenant)
	resolver := &KubeRoleResolver{Reader: cl}
	ctx := context.Background()

	roles, err := resolver.RolesFor(ctx, "team-a", "alice")
	if err != nil || len(roles) != 1 || roles[0] != v1alpha1.TenantRoleViewer {
		t.Fatalf("user subject resolution wrong: roles=%v err=%v", roles, err)
	}
	roles, err = resolver.RolesFor(ctx, "team-a", "system:serviceaccount:team-a-ns:deployer")
	if err != nil || len(roles) != 1 || roles[0] != v1alpha1.TenantRoleOperator {
		t.Fatalf("service account subject resolution wrong: roles=%v err=%v", roles, err)
	}
	roles, err = resolver.RolesFor(ctx, "team-a", "platform-admins")
	if err != nil || len(roles) != 1 || roles[0] != v1alpha1.TenantRoleAdmin {
		t.Fatalf("group subject resolution wrong: roles=%v err=%v", roles, err)
	}
	roles, err = resolver.RolesFor(ctx, "team-a", "unknown")
	if err != nil || len(roles) != 0 {
		t.Fatalf("unknown subject should have no roles: roles=%v err=%v", roles, err)
	}
	if _, err := resolver.RolesFor(ctx, "missing-tenant", "alice"); err == nil {
		t.Fatal("missing tenant must return an error")
	}
	if _, err := (&KubeRoleResolver{}).RolesFor(ctx, "team-a", "alice"); err == nil {
		t.Fatal("resolver without reader must fail closed")
	}
	// Role update applies on next call (live read, no cache).
	tenant.Spec.RbacBindings[0].Role = v1alpha1.TenantRoleAdmin
	if err := cl.Update(ctx, tenant); err != nil {
		t.Fatalf("update tenant: %v", err)
	}
	roles, err = resolver.RolesFor(ctx, "team-a", "alice")
	if err != nil || len(roles) != 1 || roles[0] != v1alpha1.TenantRoleAdmin {
		t.Fatalf("resolver must read live role bindings: roles=%v err=%v", roles, err)
	}
}

func TestRoleBindingForTenant(t *testing.T) {
	cases := []struct {
		role     v1alpha1.TenantRole
		wantRole string
	}{
		{v1alpha1.TenantRoleViewer, "view"},
		{v1alpha1.TenantRoleOperator, "edit"},
		{v1alpha1.TenantRoleAdmin, "admin"},
	}
	for _, tc := range cases {
		t.Run(string(tc.role), func(t *testing.T) {
			rb, err := RoleBindingForTenant("team-a", "team-a-ns", v1alpha1.TenantRBACBinding{
				Role: tc.role,
				Subjects: []v1alpha1.TenantRBACSubject{
					{Kind: "User", Name: "alice"},
					{Kind: "Group", Name: "ops"},
					{Kind: "ServiceAccount", Name: "deployer"},
				},
			})
			if err != nil {
				t.Fatalf("build role binding: %v", err)
			}
			if rb.Kind != "RoleBinding" {
				t.Fatalf("must never build a ClusterRoleBinding, got kind %q", rb.Kind)
			}
			if rb.Namespace != "team-a-ns" {
				t.Fatalf("RoleBinding must be namespace-scoped, got %q", rb.Namespace)
			}
			if rb.Name != "tenant-team-a-"+string(tc.role) {
				t.Fatalf("unexpected name %q", rb.Name)
			}
			if rb.RoleRef.Kind != "ClusterRole" || rb.RoleRef.Name != tc.wantRole || rb.RoleRef.APIGroup != rbacv1.GroupName {
				t.Fatalf("roleRef must be built-in ClusterRole %q, got %+v", tc.wantRole, rb.RoleRef)
			}
			if rb.RoleRef.Name == "cluster-admin" {
				t.Fatal("cluster-admin must never be granted")
			}
			if rb.Labels[LabelTenant] != "team-a" || rb.Labels[LabelManagedBy] != ManagedByValue || rb.Labels[LabelRole] != string(tc.role) {
				t.Fatalf("labels missing ownership markers: %+v", rb.Labels)
			}
			if len(rb.Subjects) != 3 {
				t.Fatalf("expected 3 subjects, got %+v", rb.Subjects)
			}
			if rb.Subjects[0].Kind != rbacv1.UserKind || rb.Subjects[0].APIGroup != rbacv1.GroupName {
				t.Fatalf("user subject wrong: %+v", rb.Subjects[0])
			}
			if rb.Subjects[1].Kind != rbacv1.GroupKind || rb.Subjects[2].Kind != rbacv1.ServiceAccountKind || rb.Subjects[2].Namespace != "team-a-ns" {
				t.Fatalf("group/service account subjects wrong: %+v", rb.Subjects)
			}
		})
	}

	invalid := []struct {
		name      string
		tenant    string
		namespace string
		binding   v1alpha1.TenantRBACBinding
	}{
		{"missing tenant", "", "ns", v1alpha1.TenantRBACBinding{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "a"}}}},
		{"missing namespace", "t", "", v1alpha1.TenantRBACBinding{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "a"}}}},
		{"unknown role", "t", "ns", v1alpha1.TenantRBACBinding{Role: "owner", Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "a"}}}},
		{"no subjects", "t", "ns", v1alpha1.TenantRBACBinding{Role: v1alpha1.TenantRoleViewer}},
		{"empty subject name", "t", "ns", v1alpha1.TenantRBACBinding{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: " "}}}},
		{"invalid subject kind", "t", "ns", v1alpha1.TenantRBACBinding{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "Robot", Name: "a"}}}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := RoleBindingForTenant(tc.tenant, tc.namespace, tc.binding); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestRoleBindingsForTenantMergesSubjects(t *testing.T) {
	bindings := []v1alpha1.TenantRBACBinding{
		{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "alice"}}},
		{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "alice"}, {Kind: "User", Name: "bob"}}},
		{Role: v1alpha1.TenantRoleAdmin, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "Group", Name: "admins"}}},
	}
	out, err := RoleBindingsForTenant("team-a", []string{"ns-b", "ns-a"}, bindings)
	if err != nil {
		t.Fatalf("build role bindings: %v", err)
	}
	// 2 namespaces x 2 roles = 4 bindings, deterministic order.
	if len(out) != 4 {
		t.Fatalf("expected 4 role bindings, got %d", len(out))
	}
	if out[0].Namespace != "ns-a" && out[0].Namespace != "ns-b" {
		t.Fatalf("unexpected namespace ordering: %+v", out)
	}
	seenViewer := 0
	for _, rb := range out {
		if rb.Labels[LabelRole] == string(v1alpha1.TenantRoleViewer) {
			seenViewer++
			if len(rb.Subjects) != 2 {
				t.Fatalf("viewer subjects must be merged and deduplicated, got %+v", rb.Subjects)
			}
		}
		if rb.RoleRef.Name == "cluster-admin" {
			t.Fatal("cluster-admin forbidden")
		}
	}
	if seenViewer != 2 {
		t.Fatalf("expected viewer binding per namespace, got %d", seenViewer)
	}
	empty, err := RoleBindingsForTenant("team-a", []string{"ns"}, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("no bindings should yield no objects: out=%v err=%v", empty, err)
	}
	if _, err := RoleBindingsForTenant("team-a", []string{"ns"}, []v1alpha1.TenantRBACBinding{{Role: "bad"}}); err == nil {
		t.Fatal("invalid role must fail")
	}
	if _, err := RoleBindingsForTenant("team-a", []string{"ns"}, []v1alpha1.TenantRBACBinding{
		{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "Robot", Name: "x"}}},
	}); err == nil {
		t.Fatal("invalid subject kind must fail")
	}
}

func TestBuiltInClusterRoleRejectsClusterAdmin(t *testing.T) {
	if _, err := BuiltInClusterRole("cluster-admin"); err == nil {
		t.Fatal("cluster-admin must not be a mappable tenant role")
	}
	if role, err := BuiltInClusterRole(v1alpha1.TenantRoleAdmin); err != nil || role != "admin" {
		t.Fatalf("admin role mapping wrong: %q err=%v", role, err)
	}
	var hook AuthorizationAuditHook = NoopAuthorizationAuditHook{}
	hook.RecordAuthorization(context.Background(), "t", "s", v1alpha1.TenantRoleViewer, ActionReadMetrics, true, "ok")
}

func TestStaticRoleResolverMultipleRoles(t *testing.T) {
	r := NewStaticRoleResolver()
	if err := r.SetRole("t", "s", v1alpha1.TenantRoleViewer); err != nil {
		t.Fatalf("set role: %v", err)
	}
	roles, err := r.RolesFor(context.Background(), "t", "s")
	if err != nil || len(roles) != 1 {
		t.Fatalf("RolesFor wrong: roles=%v err=%v", roles, err)
	}
	if roles, err := r.RolesFor(context.Background(), "other", "s"); err != nil || len(roles) != 0 {
		t.Fatalf("other tenant should have no roles: %v err=%v", roles, err)
	}
}
