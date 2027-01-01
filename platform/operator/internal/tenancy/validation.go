// Package tenancy implements U2 TenancyManager: Tenant validation,
// namespace ownership/mapping precedence, RBAC permission sets and bindings,
// quota/rate-limit enforcement state, admission validation for tenancy CRDs,
// the Contract 8/22/26 tenant-scope API and the Tenant/NamespaceMapping/
// EbpfAgentPolicy controllers.
package tenancy

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// Default telemetry retention days when a Tenant does not set retention.
const (
	DefaultMetricsRetentionDays int32 = 90
	DefaultLogsRetentionDays    int32 = 30
	DefaultTracesRetentionDays  int32 = 30
)

// RetentionValues holds effective per-signal telemetry retention in days.
type RetentionValues struct {
	MetricsDays int32
	LogsDays    int32
	TracesDays  int32
}

// RetentionOrDefault resolves per-tenant retention, applying documented
// defaults (Contract 26: metrics 90, logs 30, traces 30).
func RetentionOrDefault(spec *v1alpha1.TenantRetentionPolicy) RetentionValues {
	out := RetentionValues{
		MetricsDays: DefaultMetricsRetentionDays,
		LogsDays:    DefaultLogsRetentionDays,
		TracesDays:  DefaultTracesRetentionDays,
	}
	if spec == nil {
		return out
	}
	if spec.MetricsDays != nil {
		out.MetricsDays = *spec.MetricsDays
	}
	if spec.LogsDays != nil {
		out.LogsDays = *spec.LogsDays
	}
	if spec.TracesDays != nil {
		out.TracesDays = *spec.TracesDays
	}
	return out
}

// ValidateTenantSpec validates a Tenant spec (BR1.1, BR1.2, BR3.3, BR4.3,
// BR7.2). Errors are actionable and never contain secret material.
func ValidateTenantSpec(spec v1alpha1.TenantSpec) error {
	if len(spec.Namespaces) == 0 {
		return fmt.Errorf("spec.namespaces must contain at least one namespace")
	}
	seen := make(map[string]struct{}, len(spec.Namespaces))
	for _, ns := range spec.Namespaces {
		if strings.TrimSpace(ns) == "" {
			return fmt.Errorf("spec.namespaces entries must be non-empty")
		}
		if _, dup := seen[ns]; dup {
			return fmt.Errorf("spec.namespaces contains duplicate namespace %q", ns)
		}
		seen[ns] = struct{}{}
	}
	if spec.MonitoringScope != "" && spec.MonitoringScope != "tenant" && spec.MonitoringScope != "cluster" {
		return fmt.Errorf("spec.monitoringScope must be tenant or cluster, got %q", spec.MonitoringScope)
	}
	if spec.Quotas != nil {
		if err := validateQuantity("spec.quotas.cpu", spec.Quotas.CPU); err != nil {
			return err
		}
		if err := validateQuantity("spec.quotas.memory", spec.Quotas.Memory); err != nil {
			return err
		}
		if err := validateQuantity("spec.quotas.storage", spec.Quotas.Storage); err != nil {
			return err
		}
		if spec.Quotas.Pods != nil && *spec.Quotas.Pods < 0 {
			return fmt.Errorf("spec.quotas.pods must be non-negative, got %d", *spec.Quotas.Pods)
		}
	}
	if spec.RateLimits != nil {
		rl := spec.RateLimits
		if rl.RequestsPerMinute != nil && *rl.RequestsPerMinute < 0 {
			return fmt.Errorf("spec.rateLimits.requestsPerMinute must be non-negative, got %d", *rl.RequestsPerMinute)
		}
		if err := validateQuantity("spec.rateLimits.ingestBytesPerDay", rl.IngestBytesPerDay); err != nil {
			return err
		}
		if rl.CardinalityLimit != nil && *rl.CardinalityLimit < 0 {
			return fmt.Errorf("spec.rateLimits.cardinalityLimit must be non-negative, got %d", *rl.CardinalityLimit)
		}
		if rl.QueryConcurrencyLimit != nil && *rl.QueryConcurrencyLimit < 0 {
			return fmt.Errorf("spec.rateLimits.queryConcurrencyLimit must be non-negative, got %d", *rl.QueryConcurrencyLimit)
		}
	}
	if spec.Retention != nil {
		if spec.Retention.MetricsDays != nil && *spec.Retention.MetricsDays < 1 {
			return fmt.Errorf("spec.retention.metricsDays must be at least 1 day, got %d", *spec.Retention.MetricsDays)
		}
		if spec.Retention.LogsDays != nil && *spec.Retention.LogsDays < 1 {
			return fmt.Errorf("spec.retention.logsDays must be at least 1 day, got %d", *spec.Retention.LogsDays)
		}
		if spec.Retention.TracesDays != nil && *spec.Retention.TracesDays < 1 {
			return fmt.Errorf("spec.retention.tracesDays must be at least 1 day, got %d", *spec.Retention.TracesDays)
		}
	}
	for i, class := range spec.DataClassification {
		if strings.TrimSpace(class) == "" {
			return fmt.Errorf("spec.dataClassification[%d] must be non-empty", i)
		}
	}
	if spec.DeletionRequested && strings.TrimSpace(spec.DeletionDecisionRef) == "" {
		return fmt.Errorf("spec.deletionDecisionRef is required when spec.deletionRequested is true: explicit deletion needs a pre-existing immutable AuditDecisionRecord")
	}
	for i, binding := range spec.RbacBindings {
		switch binding.Role {
		case v1alpha1.TenantRoleViewer, v1alpha1.TenantRoleOperator, v1alpha1.TenantRoleAdmin:
		default:
			return fmt.Errorf("spec.rbacBindings[%d].role must be viewer, operator or admin, got %q", i, binding.Role)
		}
		if len(binding.Subjects) == 0 {
			return fmt.Errorf("spec.rbacBindings[%d].subjects must contain at least one subject", i)
		}
		for j, subject := range binding.Subjects {
			switch subject.Kind {
			case v1alpha1.TenantSubjectKind("User"), v1alpha1.TenantSubjectKind("Group"), v1alpha1.TenantSubjectKind("ServiceAccount"):
			default:
				return fmt.Errorf("spec.rbacBindings[%d].subjects[%d].kind must be User, Group or ServiceAccount, got %q", i, j, subject.Kind)
			}
			if strings.TrimSpace(subject.Name) == "" {
				return fmt.Errorf("spec.rbacBindings[%d].subjects[%d].name must be non-empty", i, j)
			}
		}
	}
	return nil
}

func validateQuantity(field, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return fmt.Errorf("%s is not a valid quantity: %v", field, err)
	}
	if q.Sign() < 0 {
		return fmt.Errorf("%s must be non-negative, got %q", field, raw)
	}
	return nil
}

// ValidateNamespaceMappingSpec validates a NamespaceMapping spec (BR2.1-BR2.3).
func ValidateNamespaceMappingSpec(spec v1alpha1.NamespaceMappingSpec) error {
	if strings.TrimSpace(spec.TenantId) == "" {
		return fmt.Errorf("spec.tenantId is required")
	}
	if strings.TrimSpace(spec.Namespace) == "" {
		return fmt.Errorf("spec.namespace is required")
	}
	switch spec.MappingType {
	case v1alpha1.NamespaceMappingTypeOwned:
		if !spec.OwnedByTenant {
			return fmt.Errorf("mappingType=owned requires ownedByTenant=true")
		}
	case v1alpha1.NamespaceMappingTypeMapped:
		if spec.OwnedByTenant {
			return fmt.Errorf("mappingType=mapped requires ownedByTenant=false so existing workload ownership stays untouched")
		}
	default:
		return fmt.Errorf("spec.mappingType must be owned or mapped, got %q", spec.MappingType)
	}
	return nil
}

// operatorServiceAccounts are ServiceAccounts belonging to the operator
// itself; the eBPF agent must never share them (BR8.1).
var operatorServiceAccounts = map[string]struct{}{
	"operator-core-manager": {},
	"operator-core-webhook": {},
	"default":               {},
}

// ValidateEbpfAgentPolicySpec validates an EbpfAgentPolicy (BR8.1-BR8.3).
// A disabled policy is always valid and inactive: enabling the agent is
// explicit and disabled policies never require deployment evidence.
func ValidateEbpfAgentPolicySpec(spec v1alpha1.EbpfAgentPolicySpec) error {
	if !spec.Enabled {
		return nil
	}
	sa := strings.TrimSpace(spec.ServiceAccountName)
	if sa == "" {
		return fmt.Errorf("spec.serviceAccountName is required when the eBPF agent is enabled: use a dedicated ServiceAccount")
	}
	if _, reserved := operatorServiceAccounts[sa]; reserved || strings.HasPrefix(sa, "operator-core-") {
		return fmt.Errorf("spec.serviceAccountName %q must be a dedicated eBPF agent ServiceAccount, not an operator ServiceAccount", sa)
	}
	if !spec.IsolatedFromOperatorRBACOrDefault() {
		return fmt.Errorf("spec.isolatedFromOperatorRBAC must be true: the eBPF agent must be isolated from operator RBAC")
	}
	if len(spec.MinimalPrivileges) == 0 {
		return fmt.Errorf("spec.minimalPrivileges must list only the minimal capabilities required by the eBPF agent")
	}
	for i, priv := range spec.MinimalPrivileges {
		p := strings.TrimSpace(priv)
		if p == "" {
			return fmt.Errorf("spec.minimalPrivileges[%d] must be non-empty", i)
		}
		lower := strings.ToLower(p)
		if lower == "*" || lower == "all" || lower == "cluster-admin" || lower == "wildcard" || strings.Contains(lower, "cluster-admin") {
			return fmt.Errorf("spec.minimalPrivileges[%d] %q is not a minimal privilege: wildcard/cluster-admin privileges are forbidden", i, priv)
		}
	}
	if !spec.ImageHardeningValidated {
		return fmt.Errorf("spec.imageHardeningValidated must be true when enabled: image hardening must be validated by a security test")
	}
	if strings.TrimSpace(spec.SecurityTestRef) == "" {
		return fmt.Errorf("spec.securityTestRef is required when enabled: reference the passing security-test evidence")
	}
	return nil
}

// ValidateDeletionDecision verifies that an AuditDecisionRecord is a valid,
// immutable record that can authorize explicit tenant data deletion (BR3.3).
func ValidateDeletionDecision(rec *v1alpha1.AuditDecisionRecord) error {
	if rec == nil {
		return fmt.Errorf("audit decision record is missing")
	}
	if err := rec.Spec.Validate(); err != nil {
		return fmt.Errorf("audit decision record is invalid: %v", err)
	}
	if !rec.Spec.Immutable {
		return fmt.Errorf("audit decision record must be immutable")
	}
	return nil
}
