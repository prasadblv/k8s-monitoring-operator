package tenancy

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
)

// Action is a tenant-scoped permission action checked against viewer/operator/
// admin permission sets (BR7.2).
type Action string

// Tenant permission actions.
const (
	ActionReadTelemetry  Action = "read:telemetry"
	ActionReadMetrics    Action = "read:metrics"
	ActionReadLogs       Action = "read:logs"
	ActionReadTraces     Action = "read:traces"
	ActionReadProfiles   Action = "read:profiles"
	ActionReadGateDecis  Action = "read:gate-decisions"
	ActionReadWaivers    Action = "read:waivers"
	ActionReadDashboards Action = "read:dashboards"
	ActionReadStatus     Action = "read:status"

	ActionWriteWaivers     Action = "write:waivers"
	ActionWriteDashboards  Action = "write:dashboards"
	ActionWriteAlerts      Action = "write:alerts"
	ActionApproveAIActions Action = "approve:ai-actions"

	ActionManageTenantRBAC Action = "manage:tenant-rbac"
	ActionManagePolicies   Action = "manage:policies"
	ActionManageQuotas     Action = "manage:quotas"
	ActionManageRBACBind   Action = "manage:rbac-bindings"
	ActionManageTenant     Action = "manage:tenant"
)

// Var rolePermissionSets documents the permission matrices in
// docs/rbac-matrix.md and docs/tenancy.md: viewer is read-only; operator adds
// operational writes; admin adds tenant/RBAC/policy/quota/binding management;
// no role grants cluster-admin.
var rolePermissionSets = map[v1alpha1.TenantRole]map[Action]struct{}{
	v1alpha1.TenantRoleViewer: actionSet(
		ActionReadTelemetry, ActionReadMetrics, ActionReadLogs, ActionReadTraces,
		ActionReadProfiles, ActionReadGateDecis, ActionReadWaivers, ActionReadDashboards, ActionReadStatus,
	),
	v1alpha1.TenantRoleOperator: actionSet(
		ActionReadTelemetry, ActionReadMetrics, ActionReadLogs, ActionReadTraces,
		ActionReadProfiles, ActionReadGateDecis, ActionReadWaivers, ActionReadDashboards, ActionReadStatus,
		ActionWriteWaivers, ActionWriteDashboards, ActionWriteAlerts, ActionApproveAIActions,
	),
	v1alpha1.TenantRoleAdmin: actionSet(
		ActionReadTelemetry, ActionReadMetrics, ActionReadLogs, ActionReadTraces,
		ActionReadProfiles, ActionReadGateDecis, ActionReadWaivers, ActionReadDashboards, ActionReadStatus,
		ActionWriteWaivers, ActionWriteDashboards, ActionWriteAlerts, ActionApproveAIActions,
		ActionManageTenantRBAC, ActionManagePolicies, ActionManageQuotas, ActionManageRBACBind, ActionManageTenant,
	),
}

var allActions = func() map[Action]struct{} {
	set := map[Action]struct{}{}
	for _, actions := range rolePermissionSets {
		for a := range actions {
			set[a] = struct{}{}
		}
	}
	return set
}()

func actionSet(actions ...Action) map[Action]struct{} {
	set := make(map[Action]struct{}, len(actions))
	for _, a := range actions {
		set[a] = struct{}{}
	}
	return set
}

// Authorization sentinel errors.
var (
	// ErrRoleForbidden is returned when the tenant role cannot perform the action.
	ErrRoleForbidden = errors.New("authorization denied")
	// ErrUnknownAction is returned for an action outside the documented sets.
	ErrUnknownAction = errors.New("unknown tenancy action")
)

// PermissionsForRole returns the documented action set for a role.
func PermissionsForRole(role v1alpha1.TenantRole) []Action {
	set := rolePermissionSets[role]
	out := make([]Action, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// AuthorizeRole checks a single role against an action.
func AuthorizeRole(role v1alpha1.TenantRole, action Action) error {
	if _, ok := allActions[action]; !ok {
		return fmt.Errorf("%w: %q", ErrUnknownAction, action)
	}
	permissions, ok := rolePermissionSets[role]
	if !ok {
		return fmt.Errorf("%w: unknown tenant role %q", ErrRoleForbidden, role)
	}
	if _, allowed := permissions[action]; !allowed {
		return fmt.Errorf("%w: role %s is not permitted to perform %s", ErrRoleForbidden, role, action)
	}
	return nil
}

// AuthorizationAuditHook records every authorization decision (BR7.1).
type AuthorizationAuditHook interface {
	RecordAuthorization(ctx context.Context, tenantId, subject string, role v1alpha1.TenantRole, action Action, allowed bool, reason string)
}

// NoopAuthorizationAuditHook discards decisions; tests supply a recording hook.
type NoopAuthorizationAuditHook struct{}

// RecordAuthorization implements AuthorizationAuditHook.
func (NoopAuthorizationAuditHook) RecordAuthorization(context.Context, string, string, v1alpha1.TenantRole, Action, bool, string) {
}

// RoleResolver resolves the live roles for a subject in a tenant. Resolvers
// are consulted on every request so role updates take effect on the next
// request (BR7.3).
type RoleResolver interface {
	RolesFor(ctx context.Context, tenantId, subject string) ([]v1alpha1.TenantRole, error)
}

// StaticRoleResolver is an in-memory RoleResolver for tests and simple setups.
type StaticRoleResolver struct {
	mu    sync.RWMutex
	roles map[string]map[string]map[v1alpha1.TenantRole]struct{}
}

// NewStaticRoleResolver returns an empty resolver.
func NewStaticRoleResolver() *StaticRoleResolver {
	return &StaticRoleResolver{roles: map[string]map[string]map[v1alpha1.TenantRole]struct{}{}}
}

// SetRole replaces the role set for a subject in a tenant.
func (r *StaticRoleResolver) SetRole(tenantId, subject string, role v1alpha1.TenantRole) error {
	if _, ok := rolePermissionSets[role]; !ok {
		return fmt.Errorf("%w: unknown tenant role %q", ErrRoleForbidden, role)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.roles[tenantId] == nil {
		r.roles[tenantId] = map[string]map[v1alpha1.TenantRole]struct{}{}
	}
	r.roles[tenantId][subject] = map[v1alpha1.TenantRole]struct{}{role: {}}
	return nil
}

// ClearRole removes all roles for a subject in a tenant.
func (r *StaticRoleResolver) ClearRole(tenantId, subject string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if subjects, ok := r.roles[tenantId]; ok {
		delete(subjects, subject)
	}
}

// RolesFor implements RoleResolver.
func (r *StaticRoleResolver) RolesFor(_ context.Context, tenantId, subject string) ([]v1alpha1.TenantRole, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	set := r.roles[tenantId][subject]
	if len(set) == 0 {
		return nil, nil
	}
	out := make([]v1alpha1.TenantRole, 0, len(set))
	for role := range set {
		out = append(out, role)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

// KubeRoleResolver resolves roles from the Tenant RBAC bindings on every call
// (no cached stale permissions, BR7.3).
type KubeRoleResolver struct {
	Reader client.Reader
}

// RolesFor reads the Tenant fresh and collects roles whose subjects match the
// subject identity.
func (r *KubeRoleResolver) RolesFor(ctx context.Context, tenantId, subject string) ([]v1alpha1.TenantRole, error) {
	if r == nil || r.Reader == nil {
		return nil, fmt.Errorf("role resolver has no Kubernetes reader")
	}
	tenant := &v1alpha1.Tenant{}
	if err := r.Reader.Get(ctx, client.ObjectKey{Name: tenantId}, tenant); err != nil {
		return nil, err
	}
	seen := map[v1alpha1.TenantRole]struct{}{}
	for _, binding := range tenant.Spec.RbacBindings {
		for _, s := range binding.Subjects {
			if subjectMatches(s, subject) {
				if _, ok := rolePermissionSets[binding.Role]; ok {
					seen[binding.Role] = struct{}{}
				}
				break
			}
		}
	}
	out := make([]v1alpha1.TenantRole, 0, len(seen))
	for role := range seen {
		out = append(out, role)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func subjectMatches(s v1alpha1.TenantRBACSubject, subject string) bool {
	if s.Name == "" || subject == "" {
		return false
	}
	if s.Name == subject {
		return true
	}
	if s.Kind == v1alpha1.TenantSubjectKind("ServiceAccount") {
		// Kubernetes authenticates ServiceAccounts as
		// system:serviceaccount:<namespace>:<name>.
		if strings.HasSuffix(subject, ":"+s.Name) && strings.HasPrefix(subject, "system:serviceaccount:") {
			return true
		}
	}
	return false
}

// Authorizer evaluates a subject's permissions against the live role bindings
// and records every decision through the audit hook.
type Authorizer struct {
	Resolver RoleResolver
	Audit    AuthorizationAuditHook
}

// NewAuthorizer constructs an Authorizer with a fail-closed default audit hook
// when audit is nil.
func NewAuthorizer(resolver RoleResolver, audit AuthorizationAuditHook) *Authorizer {
	if audit == nil {
		audit = NoopAuthorizationAuditHook{}
	}
	return &Authorizer{Resolver: resolver, Audit: audit}
}

// Authorize checks whether subject may perform action in tenantId. It fails
// closed on resolver errors and on missing roles, and audits every decision.
func (a *Authorizer) Authorize(ctx context.Context, tenantId, subject string, action Action) error {
	var audit AuthorizationAuditHook = NoopAuthorizationAuditHook{}
	if a != nil && a.Audit != nil {
		audit = a.Audit
	}
	if a == nil || a.Resolver == nil {
		reason := "no role resolver configured; denied fail closed"
		audit.RecordAuthorization(ctx, tenantId, subject, "", action, false, reason)
		return fmt.Errorf("%w: %s", ErrRoleForbidden, reason)
	}
	roles, err := a.Resolver.RolesFor(ctx, tenantId, subject)
	if err != nil {
		reason := "role resolution failed; denied fail closed: " + observability.Redact(err.Error())
		audit.RecordAuthorization(ctx, tenantId, subject, "", action, false, reason)
		return fmt.Errorf("%w: %s", ErrRoleForbidden, reason)
	}
	if len(roles) == 0 {
		reason := fmt.Sprintf("subject has no role in tenant %q", tenantId)
		audit.RecordAuthorization(ctx, tenantId, subject, "", action, false, reason)
		return fmt.Errorf("%w: %s", ErrRoleForbidden, reason)
	}
	var lastErr error
	for _, role := range roles {
		if err := AuthorizeRole(role, action); err == nil {
			reason := fmt.Sprintf("role %s permits %s", role, action)
			audit.RecordAuthorization(ctx, tenantId, subject, role, action, true, reason)
			return nil
		} else {
			lastErr = err
		}
	}
	reason := ""
	if lastErr != nil {
		reason = lastErr.Error()
	}
	audit.RecordAuthorization(ctx, tenantId, subject, roles[0], action, false, reason)
	if errors.Is(lastErr, ErrUnknownAction) {
		return lastErr
	}
	return fmt.Errorf("%w: subject is not permitted to perform %s in tenant %q (roles: %s)", ErrRoleForbidden, action, tenantId, joinRoles(roles))
}

func joinRoles(roles []v1alpha1.TenantRole) string {
	parts := make([]string, 0, len(roles))
	for _, r := range roles {
		parts = append(parts, string(r))
	}
	return strings.Join(parts, ",")
}

// BuiltInClusterRole maps a tenant role to the built-in Kubernetes ClusterRole
// granted in namespace-scoped RoleBindings (never cluster-admin, BR6.1).
func BuiltInClusterRole(role v1alpha1.TenantRole) (string, error) {
	switch role {
	case v1alpha1.TenantRoleViewer:
		return "view", nil
	case v1alpha1.TenantRoleOperator:
		return "edit", nil
	case v1alpha1.TenantRoleAdmin:
		return "admin", nil
	default:
		return "", fmt.Errorf("unknown tenant role %q", role)
	}
}

// RoleBindingName returns the deterministic U2-owned RoleBinding name.
func RoleBindingName(tenantName string, role v1alpha1.TenantRole) string {
	return "tenant-" + tenantName + "-" + string(role)
}

// RoleBindingForTenant builds a namespace-scoped RoleBinding granting a
// tenant role via a built-in Kubernetes ClusterRole (view/edit/admin). It
// never builds a ClusterRoleBinding and never references cluster-admin.
func RoleBindingForTenant(tenantName, namespace string, binding v1alpha1.TenantRBACBinding) (*rbacv1.RoleBinding, error) {
	if strings.TrimSpace(tenantName) == "" || strings.TrimSpace(namespace) == "" {
		return nil, fmt.Errorf("tenant name and namespace are required to build a RoleBinding")
	}
	clusterRole, err := BuiltInClusterRole(binding.Role)
	if err != nil {
		return nil, err
	}
	if len(binding.Subjects) == 0 {
		return nil, fmt.Errorf("role %s binding for tenant %q must have at least one subject", binding.Role, tenantName)
	}
	subjects := make([]rbacv1.Subject, 0, len(binding.Subjects))
	for _, s := range binding.Subjects {
		if strings.TrimSpace(s.Name) == "" {
			return nil, fmt.Errorf("role %s binding for tenant %q has an empty subject name", binding.Role, tenantName)
		}
		subj := rbacv1.Subject{Name: s.Name}
		switch v1alpha1.TenantSubjectKind(strings.TrimSpace(string(s.Kind))) {
		case v1alpha1.TenantSubjectKind("User"):
			subj.Kind = rbacv1.UserKind
			subj.APIGroup = rbacv1.GroupName
		case v1alpha1.TenantSubjectKind("Group"):
			subj.Kind = rbacv1.GroupKind
			subj.APIGroup = rbacv1.GroupName
		case v1alpha1.TenantSubjectKind("ServiceAccount"):
			subj.Kind = rbacv1.ServiceAccountKind
			subj.Namespace = namespace
		default:
			return nil, fmt.Errorf("subject %q has unsupported kind %q", s.Name, s.Kind)
		}
		subjects = append(subjects, subj)
	}
	return &rbacv1.RoleBinding{
		TypeMeta: metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "RoleBinding"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      RoleBindingName(tenantName, binding.Role),
			Namespace: namespace,
			Labels: map[string]string{
				LabelTenant:    tenantName,
				LabelManagedBy: ManagedByValue,
				LabelRole:      string(binding.Role),
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     clusterRole,
		},
		Subjects: subjects,
	}, nil
}

// RoleBindingsForTenant builds one RoleBinding per role per namespace,
// merging subjects of duplicate role bindings in spec order.
func RoleBindingsForTenant(tenantName string, namespaces []string, bindings []v1alpha1.TenantRBACBinding) ([]*rbacv1.RoleBinding, error) {
	if len(bindings) == 0 {
		return nil, nil
	}
	byRole := map[v1alpha1.TenantRole]*v1alpha1.TenantRBACBinding{}
	for _, b := range bindings {
		if _, err := BuiltInClusterRole(b.Role); err != nil {
			return nil, err
		}
		existing, ok := byRole[b.Role]
		if !ok {
			cp := v1alpha1.TenantRBACBinding{Role: b.Role}
			cp.Subjects = append(cp.Subjects, b.Subjects...)
			byRole[b.Role] = &cp
			continue
		}
		existing.Subjects = append(existing.Subjects, b.Subjects...)
	}
	roles := make([]v1alpha1.TenantRole, 0, len(byRole))
	for role := range byRole {
		roles = append(roles, role)
	}
	sort.Slice(roles, func(i, j int) bool { return roles[i] < roles[j] })
	sortedNamespaces := append([]string(nil), namespaces...)
	sort.Strings(sortedNamespaces)
	var out []*rbacv1.RoleBinding
	for _, ns := range sortedNamespaces {
		for _, role := range roles {
			rb, err := RoleBindingForTenant(tenantName, ns, *byRole[role])
			if err != nil {
				return nil, err
			}
			// Deduplicate subjects.
			seen := map[string]struct{}{}
			unique := make([]rbacv1.Subject, 0, len(rb.Subjects))
			for _, s := range rb.Subjects {
				key := s.Kind + "|" + s.Name + "|" + s.Namespace
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				unique = append(unique, s)
			}
			rb.Subjects = unique
			out = append(out, rb)
		}
	}
	return out, nil
}
