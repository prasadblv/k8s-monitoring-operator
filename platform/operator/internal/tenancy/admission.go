package tenancy

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// PolicyTenancyValidation identifies tenancy admission decisions in audit
// records and responses.
const PolicyTenancyValidation = "TenancyValidation"

// ResourceAdmissionEvaluator validates Tenant, NamespaceMapping and
// EbpfAgentPolicy create/update requests and delegates every other resource to
// the next evaluator (default ports.DenyAllEvaluator). It implements
// ports.DecisionEvaluator; U1's admission Handler keeps ownership of the
// fail-closed budget and the mandatory AuditDecisionRecord write.
type ResourceAdmissionEvaluator struct {
	Next   ports.DecisionEvaluator
	Reader client.Reader
}

// NewResourceAdmissionEvaluator wraps next with tenancy CRD validation. When
// next is nil, non-tenancy resources delegate to ports.DenyAllEvaluator.
func NewResourceAdmissionEvaluator(next ports.DecisionEvaluator, reader client.Reader) *ResourceAdmissionEvaluator {
	if next == nil {
		next = ports.DenyAllEvaluator{}
	}
	return &ResourceAdmissionEvaluator{Next: next, Reader: reader}
}

// BypassDecisionCache implements ports.CacheBypassEvaluator. Tenancy
// admission decisions depend on live Tenant/NamespaceMapping/AuditDecisionRecord
// state, so they are never served from or written into the admission cache.
func (e *ResourceAdmissionEvaluator) BypassDecisionCache(req ports.EvaluationRequest) bool {
	return tenancyKindOf(req.Object, req.OldObject) != ""
}

// Evaluate implements ports.DecisionEvaluator.
func (e *ResourceAdmissionEvaluator) Evaluate(ctx context.Context, req ports.EvaluationRequest) (ports.EvaluationResult, error) {
	kind := tenancyKindOf(req.Object, req.OldObject)
	switch kind {
	case "Tenant":
		return e.evaluateTenant(ctx, req)
	case "NamespaceMapping":
		return e.evaluateNamespaceMapping(ctx, req)
	case "EbpfAgentPolicy":
		return e.evaluateEbpfAgentPolicy(ctx, req)
	default:
		next := e.Next
		if next == nil {
			next = ports.DenyAllEvaluator{}
		}
		return next.Evaluate(ctx, req)
	}
}

func tenancyKindOf(obj, old map[string]interface{}) string {
	for _, m := range []map[string]interface{}{obj, old} {
		if m == nil {
			continue
		}
		kind, _ := m["kind"].(string)
		if kind == "" {
			continue
		}
		apiVersion, _ := m["apiVersion"].(string)
		if apiVersion == "" || strings.HasPrefix(apiVersion, v1alpha1.GroupVersion.Group+"/") {
			switch kind {
			case "Tenant", "NamespaceMapping", "EbpfAgentPolicy":
				return kind
			}
		}
	}
	return ""
}

func decodeAdmissionObject(m map[string]interface{}, out interface{}) error {
	if m == nil {
		return fmt.Errorf("object is missing")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("object could not be encoded: %v", err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("object could not be decoded: %v", err)
	}
	return nil
}

func allowResult(reason string) ports.EvaluationResult {
	return ports.EvaluationResult{Allowed: true, Reason: reason, PolicyId: PolicyTenancyValidation}
}

func denyResult(reason string) ports.EvaluationResult {
	return ports.EvaluationResult{Allowed: false, Reason: observability.Redact(reason), PolicyId: PolicyTenancyValidation}
}

func (e *ResourceAdmissionEvaluator) evaluateTenant(ctx context.Context, req ports.EvaluationRequest) (ports.EvaluationResult, error) {
	op := strings.ToUpper(req.Operation)
	if op == "DELETE" {
		return allowResult("Tenant deletion admitted: default deletion retains namespaces, workloads and telemetry; explicit deletion requires spec.deletionRequested with an immutable AuditDecisionRecord"), nil
	}
	tenant := &v1alpha1.Tenant{}
	if err := decodeAdmissionObject(req.Object, tenant); err != nil {
		return denyResult("invalid Tenant admission request: " + err.Error()), nil
	}
	if tenant.Name == "" {
		tenant.Name = req.Name
	}
	if strings.TrimSpace(tenant.Name) == "" {
		return denyResult("invalid Tenant: metadata.name is required"), nil
	}
	if err := ValidateTenantSpec(tenant.Spec); err != nil {
		return denyResult("invalid Tenant: " + err.Error()), nil
	}
	if e.Reader == nil {
		return ports.EvaluationResult{}, fmt.Errorf("%w: tenancy admission validation has no Kubernetes reader", ports.ErrEvaluatorUnavailable)
	}
	// Namespace ownership conflicts against existing Tenants and owned mappings (BR2.2).
	conflict, err := e.tenantNamespaceConflict(ctx, tenant)
	if err != nil {
		return ports.EvaluationResult{}, fmt.Errorf("check namespace ownership: %w", err)
	}
	if conflict != "" {
		return denyResult(conflict), nil
	}
	if tenant.Spec.DeletionRequested {
		ref := strings.TrimSpace(tenant.Spec.DeletionDecisionRef)
		rec, lookupErr := e.lookupDecisionRecord(ctx, ref)
		if lookupErr != nil {
			if apierrors.IsNotFound(lookupErr) {
				return denyResult(fmt.Sprintf("explicit deletion rejected: deletionDecisionRef %q does not reference an existing immutable AuditDecisionRecord", ref)), nil
			}
			return ports.EvaluationResult{}, fmt.Errorf("verify deletionDecisionRef %q (fail closed): %w", ref, lookupErr)
		}
		if verr := ValidateDeletionDecision(rec); verr != nil {
			return denyResult(fmt.Sprintf("explicit deletion rejected: deletionDecisionRef %q is not a valid immutable AuditDecisionRecord: %v", ref, verr)), nil
		}
	}
	return allowResult("Tenant spec validated: namespaces, quotas, rate limits, retention and RBAC bindings are valid"), nil
}

func (e *ResourceAdmissionEvaluator) tenantNamespaceConflict(ctx context.Context, tenant *v1alpha1.Tenant) (string, error) {
	namespaces := map[string]struct{}{}
	for _, ns := range tenant.Spec.Namespaces {
		namespaces[ns] = struct{}{}
	}
	tenants := &v1alpha1.TenantList{}
	if err := e.Reader.List(ctx, tenants); err != nil {
		return "", err
	}
	for i := range tenants.Items {
		other := &tenants.Items[i]
		if other.Name == tenant.Name {
			continue
		}
		for _, ns := range other.Spec.Namespaces {
			if _, claimed := namespaces[ns]; claimed {
				return fmt.Sprintf("namespace %q is already owned by tenant %q; a namespace owned by one Tenant cannot be claimed by another Tenant", ns, other.Name), nil
			}
		}
	}
	mappings := &v1alpha1.NamespaceMappingList{}
	if err := e.Reader.List(ctx, mappings); err != nil {
		return "", err
	}
	for i := range mappings.Items {
		m := &mappings.Items[i]
		if m.Spec.TenantId == tenant.Name {
			continue
		}
		if _, claimed := namespaces[m.Spec.Namespace]; !claimed {
			continue
		}
		if m.Spec.MappingType == v1alpha1.NamespaceMappingTypeOwned {
			return fmt.Sprintf("namespace %q is already owned by tenant %q via NamespaceMapping %q", m.Spec.Namespace, m.Spec.TenantId, m.Name), nil
		}
	}
	return "", nil
}

func (e *ResourceAdmissionEvaluator) lookupDecisionRecord(ctx context.Context, ref string) (*v1alpha1.AuditDecisionRecord, error) {
	if ref == "" {
		return nil, apierrors.NewNotFound(v1alpha1.GroupVersion.WithResource("auditdecisionrecords").GroupResource(), ref)
	}
	rec := &v1alpha1.AuditDecisionRecord{}
	err := e.Reader.Get(ctx, client.ObjectKey{Name: ref}, rec)
	if err == nil {
		return rec, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, err
	}
	list := &v1alpha1.AuditDecisionRecordList{}
	if lerr := e.Reader.List(ctx, list); lerr != nil {
		return nil, lerr
	}
	for i := range list.Items {
		if list.Items[i].Spec.DecisionId == ref {
			return &list.Items[i], nil
		}
	}
	return nil, err
}

func (e *ResourceAdmissionEvaluator) evaluateNamespaceMapping(ctx context.Context, req ports.EvaluationRequest) (ports.EvaluationResult, error) {
	op := strings.ToUpper(req.Operation)
	if op == "DELETE" {
		return allowResult("NamespaceMapping deletion admitted: mapping object removed; workloads and telemetry are untouched"), nil
	}
	mapping := &v1alpha1.NamespaceMapping{}
	if err := decodeAdmissionObject(req.Object, mapping); err != nil {
		return denyResult("invalid NamespaceMapping admission request: " + err.Error()), nil
	}
	if mapping.Name == "" {
		mapping.Name = req.Name
	}
	if err := ValidateNamespaceMappingSpec(mapping.Spec); err != nil {
		return denyResult("invalid NamespaceMapping: " + err.Error()), nil
	}
	if e.Reader == nil {
		return ports.EvaluationResult{}, fmt.Errorf("%w: tenancy admission validation has no Kubernetes reader", ports.ErrEvaluatorUnavailable)
	}
	tenant := &v1alpha1.Tenant{}
	if err := e.Reader.Get(ctx, client.ObjectKey{Name: mapping.Spec.TenantId}, tenant); err != nil {
		if apierrors.IsNotFound(err) {
			return denyResult(fmt.Sprintf("NamespaceMapping rejected: tenant %q does not exist", mapping.Spec.TenantId)), nil
		}
		return ports.EvaluationResult{}, fmt.Errorf("verify tenant %q for NamespaceMapping (fail closed): %w", mapping.Spec.TenantId, err)
	}
	// A namespace owned by another Tenant (spec.namespaces) cannot be claimed.
	tenants := &v1alpha1.TenantList{}
	if err := e.Reader.List(ctx, tenants); err != nil {
		return ports.EvaluationResult{}, fmt.Errorf("list tenants for namespace conflict check: %w", err)
	}
	for i := range tenants.Items {
		other := &tenants.Items[i]
		if other.Name == mapping.Spec.TenantId {
			continue
		}
		for _, ns := range other.Spec.Namespaces {
			if ns == mapping.Spec.Namespace {
				return denyResult(fmt.Sprintf("namespace %q is already owned by tenant %q; claim by tenant %q rejected", mapping.Spec.Namespace, other.Name, mapping.Spec.TenantId)), nil
			}
		}
	}
	mappings := &v1alpha1.NamespaceMappingList{}
	if err := e.Reader.List(ctx, mappings); err != nil {
		return ports.EvaluationResult{}, fmt.Errorf("list namespace mappings for conflict check: %w", err)
	}
	for i := range mappings.Items {
		existing := &mappings.Items[i]
		if existing.Name == mapping.Name || existing.Spec.Namespace != mapping.Spec.Namespace {
			continue
		}
		if existing.Spec.TenantId == mapping.Spec.TenantId {
			continue
		}
		if existing.Spec.MappingType == v1alpha1.NamespaceMappingTypeOwned {
			return denyResult(fmt.Sprintf("namespace %q is already owned by tenant %q; owned membership takes precedence", mapping.Spec.Namespace, existing.Spec.TenantId)), nil
		}
		if mapping.Spec.MappingType == v1alpha1.NamespaceMappingTypeMapped {
			return denyResult(fmt.Sprintf("namespace %q is already mapped to tenant %q; first mapping wins", mapping.Spec.Namespace, existing.Spec.TenantId)), nil
		}
		// Owned mapping takes precedence over an existing mapped claim.
	}
	if mapping.Spec.MappingType == v1alpha1.NamespaceMappingTypeOwned {
		return allowResult(fmt.Sprintf("owned NamespaceMapping validated for tenant %q; owned membership takes precedence over mapped claims", mapping.Spec.TenantId)), nil
	}
	return allowResult(fmt.Sprintf("mapped NamespaceMapping validated for tenant %q; existing workloads are not recreated", mapping.Spec.TenantId)), nil
}

func (e *ResourceAdmissionEvaluator) evaluateEbpfAgentPolicy(_ context.Context, req ports.EvaluationRequest) (ports.EvaluationResult, error) {
	op := strings.ToUpper(req.Operation)
	if op == "DELETE" {
		return allowResult("EbpfAgentPolicy deletion admitted: the eBPF agent stays disabled when no enabling policy remains"), nil
	}
	policy := &v1alpha1.EbpfAgentPolicy{}
	if err := decodeAdmissionObject(req.Object, policy); err != nil {
		return denyResult("invalid EbpfAgentPolicy admission request: " + err.Error()), nil
	}
	if err := ValidateEbpfAgentPolicySpec(policy.Spec); err != nil {
		return denyResult("invalid EbpfAgentPolicy: " + err.Error()), nil
	}
	if policy.Spec.Enabled {
		return allowResult("EbpfAgentPolicy validated: dedicated ServiceAccount, minimal privileges, isolated from operator RBAC and hardening evidence recorded"), nil
	}
	return allowResult("EbpfAgentPolicy validated: eBPF agent disabled (disabled by default; no agent is deployed)"), nil
}
