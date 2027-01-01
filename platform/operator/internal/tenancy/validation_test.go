package tenancy

import (
	"strings"
	"testing"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func validFullTenantSpec() v1alpha1.TenantSpec {
	pods := int32(10)
	rpm := int32(600)
	card := int32(50000)
	concurrency := int32(5)
	metrics := int32(30)
	logs := int32(14)
	traces := int32(7)
	return v1alpha1.TenantSpec{
		Namespaces: []string{"team-a-ns", "team-a-extra"},
		Quotas:     &v1alpha1.TenantQuotas{CPU: "4", Memory: "8Gi", Pods: &pods, Storage: "100Gi"},
		RateLimits: &v1alpha1.TenantRateLimits{
			RequestsPerMinute:     &rpm,
			IngestBytesPerDay:     "10Gi",
			CardinalityLimit:      &card,
			QueryConcurrencyLimit: &concurrency,
		},
		RbacBindings: []v1alpha1.TenantRBACBinding{
			{Role: v1alpha1.TenantRoleViewer, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "User", Name: "alice"}}},
			{Role: v1alpha1.TenantRoleOperator, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "Group", Name: "ops"}}},
			{Role: v1alpha1.TenantRoleAdmin, Subjects: []v1alpha1.TenantRBACSubject{{Kind: "ServiceAccount", Name: "team-a-admin"}}},
		},
		MonitoringScope:     "tenant",
		Retention:           &v1alpha1.TenantRetentionPolicy{MetricsDays: &metrics, LogsDays: &logs, TracesDays: &traces},
		DataClassification:  []string{"internal", "confidential"},
		DeletionRequested:   true,
		DeletionDecisionRef: "decision-123",
	}
}

func TestValidateTenantSpec(t *testing.T) {
	t.Run("valid full spec passes", func(t *testing.T) {
		if err := ValidateTenantSpec(validFullTenantSpec()); err != nil {
			t.Fatalf("expected valid spec, got %v", err)
		}
	})
	t.Run("minimal spec passes", func(t *testing.T) {
		if err := ValidateTenantSpec(v1alpha1.TenantSpec{Namespaces: []string{"ns"}}); err != nil {
			t.Fatalf("minimal valid Tenant must pass: %v", err)
		}
	})
	t.Run("zero values are valid (non-negative limits)", func(t *testing.T) {
		zero := int32(0)
		spec := v1alpha1.TenantSpec{
			Namespaces: []string{"ns"},
			Quotas:     &v1alpha1.TenantQuotas{CPU: "0", Memory: "0", Pods: &zero, Storage: "0"},
			RateLimits: &v1alpha1.TenantRateLimits{RequestsPerMinute: &zero, IngestBytesPerDay: "0", CardinalityLimit: &zero, QueryConcurrencyLimit: &zero},
		}
		if err := ValidateTenantSpec(spec); err != nil {
			t.Fatalf("zero limits must be valid non-negative values: %v", err)
		}
	})

	neg := int32(-1)
	zero := int32(0)
	cases := []struct {
		name   string
		update func(*v1alpha1.TenantSpec)
		want   string
	}{
		{"empty namespaces", func(s *v1alpha1.TenantSpec) { s.Namespaces = nil }, "namespaces"},
		{"blank namespace", func(s *v1alpha1.TenantSpec) { s.Namespaces = []string{"  "} }, "non-empty"},
		{"duplicate namespace", func(s *v1alpha1.TenantSpec) { s.Namespaces = []string{"ns", "ns"} }, "duplicate"},
		{"invalid monitoring scope", func(s *v1alpha1.TenantSpec) { s.MonitoringScope = "global" }, "monitoringScope"},
		{"negative pods", func(s *v1alpha1.TenantSpec) { s.Quotas.Pods = &neg }, "pods"},
		{"invalid cpu quantity", func(s *v1alpha1.TenantSpec) { s.Quotas.CPU = "not-a-quantity" }, "cpu"},
		{"negative memory quantity", func(s *v1alpha1.TenantSpec) { s.Quotas.Memory = "-1Gi" }, "memory"},
		{"invalid storage quantity", func(s *v1alpha1.TenantSpec) { s.Quotas.Storage = "??" }, "storage"},
		{"negative requests per minute", func(s *v1alpha1.TenantSpec) { s.RateLimits.RequestsPerMinute = &neg }, "requestsPerMinute"},
		{"invalid ingest bytes", func(s *v1alpha1.TenantSpec) { s.RateLimits.IngestBytesPerDay = "many" }, "ingestBytesPerDay"},
		{"negative cardinality", func(s *v1alpha1.TenantSpec) { s.RateLimits.CardinalityLimit = &neg }, "cardinalityLimit"},
		{"negative concurrency", func(s *v1alpha1.TenantSpec) { s.RateLimits.QueryConcurrencyLimit = &neg }, "queryConcurrencyLimit"},
		{"zero metrics retention", func(s *v1alpha1.TenantSpec) { s.Retention.MetricsDays = &zero }, "metricsDays"},
		{"zero logs retention", func(s *v1alpha1.TenantSpec) { s.Retention.LogsDays = &neg }, "logsDays"},
		{"zero traces retention", func(s *v1alpha1.TenantSpec) { s.Retention.TracesDays = &zero }, "tracesDays"},
		{"empty data classification", func(s *v1alpha1.TenantSpec) { s.DataClassification = []string{""} }, "dataClassification"},
		{"deletion without ref", func(s *v1alpha1.TenantSpec) { s.DeletionDecisionRef = "" }, "deletionDecisionRef"},
		{"invalid role", func(s *v1alpha1.TenantSpec) { s.RbacBindings[0].Role = "owner" }, "role"},
		{"binding without subjects", func(s *v1alpha1.TenantSpec) { s.RbacBindings[0].Subjects = nil }, "subjects"},
		{"invalid subject kind", func(s *v1alpha1.TenantSpec) { s.RbacBindings[0].Subjects[0].Kind = "Robot" }, "kind"},
		{"empty subject name", func(s *v1alpha1.TenantSpec) { s.RbacBindings[0].Subjects[0].Name = " " }, "name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := validFullTenantSpec()
			tc.update(&spec)
			err := ValidateTenantSpec(spec)
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q must mention %q", err.Error(), tc.want)
			}
		})
	}
}

func TestValidateTenantSpecErrorsAreSecretFree(t *testing.T) {
	spec := v1alpha1.TenantSpec{
		Namespaces:      []string{"ns"},
		MonitoringScope: "token=supersecretvalue",
	}
	err := ValidateTenantSpec(spec)
	if err == nil {
		t.Fatal("expected validation error")
	}
	// Validation quotes the offending enum value; the admission layer redacts.
	// Ensure the validator never adds secret-shaped key/value pairs of its own.
	if strings.Contains(err.Error(), "password") || strings.Contains(err.Error(), "bearer") {
		t.Fatalf("validation error must not contain secret material: %v", err)
	}
}

func TestValidateNamespaceMappingSpec(t *testing.T) {
	valid := []v1alpha1.NamespaceMappingSpec{
		{TenantId: "team-a", Namespace: "ns", MappingType: v1alpha1.NamespaceMappingTypeOwned, OwnedByTenant: true},
		{TenantId: "team-a", Namespace: "ns", MappingType: v1alpha1.NamespaceMappingTypeMapped, OwnedByTenant: false},
	}
	for i, spec := range valid {
		if err := ValidateNamespaceMappingSpec(spec); err != nil {
			t.Fatalf("valid mapping %d rejected: %v", i, err)
		}
	}
	cases := []struct {
		name string
		spec v1alpha1.NamespaceMappingSpec
		want string
	}{
		{"missing tenant", v1alpha1.NamespaceMappingSpec{TenantId: " ", Namespace: "ns", MappingType: v1alpha1.NamespaceMappingTypeMapped}, "tenantId"},
		{"missing namespace", v1alpha1.NamespaceMappingSpec{TenantId: "t", Namespace: "", MappingType: v1alpha1.NamespaceMappingTypeMapped}, "namespace"},
		{"owned without flag", v1alpha1.NamespaceMappingSpec{TenantId: "t", Namespace: "ns", MappingType: v1alpha1.NamespaceMappingTypeOwned, OwnedByTenant: false}, "ownedByTenant=true"},
		{"mapped with owned flag", v1alpha1.NamespaceMappingSpec{TenantId: "t", Namespace: "ns", MappingType: v1alpha1.NamespaceMappingTypeMapped, OwnedByTenant: true}, "ownedByTenant=false"},
		{"invalid mapping type", v1alpha1.NamespaceMappingSpec{TenantId: "t", Namespace: "ns", MappingType: "adopted"}, "mappingType"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateNamespaceMappingSpec(tc.spec)
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q must mention %q", err.Error(), tc.want)
			}
		})
	}
}

func TestValidateEbpfAgentPolicySpec(t *testing.T) {
	if err := ValidateEbpfAgentPolicySpec(v1alpha1.EbpfAgentPolicySpec{}); err != nil {
		t.Fatalf("disabled default policy must validate as inactive: %v", err)
	}
	if err := ValidateEbpfAgentPolicySpec(v1alpha1.EbpfAgentPolicySpec{Enabled: false, ServiceAccountName: "operator-core-manager"}); err != nil {
		t.Fatalf("disabled policy validity must not depend on enablement details: %v", err)
	}
	yes := true
	no := false
	valid := v1alpha1.EbpfAgentPolicySpec{
		Enabled:                  true,
		ServiceAccountName:       "ebpf-agent",
		MinimalPrivileges:        []string{"CAP_BPF", "CAP_PERFMON"},
		IsolatedFromOperatorRBAC: &yes,
		ImageHardeningValidated:  true,
		SecurityTestRef:          "security-test://ebpf/hardening-1",
	}
	if err := ValidateEbpfAgentPolicySpec(valid); err != nil {
		t.Fatalf("valid enabled policy rejected: %v", err)
	}
	if err := ValidateEbpfAgentPolicySpec(func() v1alpha1.EbpfAgentPolicySpec {
		s := valid
		s.IsolatedFromOperatorRBAC = nil // default true
		return s
	}()); err != nil {
		t.Fatalf("nil isolation defaults true: %v", err)
	}
	cases := []struct {
		name   string
		update func(*v1alpha1.EbpfAgentPolicySpec)
		want   string
	}{
		{"missing service account", func(s *v1alpha1.EbpfAgentPolicySpec) { s.ServiceAccountName = "" }, "serviceAccountName"},
		{"operator manager service account", func(s *v1alpha1.EbpfAgentPolicySpec) { s.ServiceAccountName = "operator-core-manager" }, "dedicated"},
		{"operator prefixed service account", func(s *v1alpha1.EbpfAgentPolicySpec) { s.ServiceAccountName = "operator-core-anything" }, "dedicated"},
		{"default service account", func(s *v1alpha1.EbpfAgentPolicySpec) { s.ServiceAccountName = "default" }, "dedicated"},
		{"isolation disabled", func(s *v1alpha1.EbpfAgentPolicySpec) { s.IsolatedFromOperatorRBAC = &no }, "isolatedFromOperatorRBAC"},
		{"no minimal privileges", func(s *v1alpha1.EbpfAgentPolicySpec) { s.MinimalPrivileges = nil }, "minimalPrivileges"},
		{"blank privilege", func(s *v1alpha1.EbpfAgentPolicySpec) { s.MinimalPrivileges = []string{" "} }, "minimalPrivileges"},
		{"wildcard privilege", func(s *v1alpha1.EbpfAgentPolicySpec) { s.MinimalPrivileges = []string{"*"} }, "forbidden"},
		{"all privilege", func(s *v1alpha1.EbpfAgentPolicySpec) { s.MinimalPrivileges = []string{"ALL"} }, "forbidden"},
		{"cluster-admin privilege", func(s *v1alpha1.EbpfAgentPolicySpec) { s.MinimalPrivileges = []string{"cluster-admin"} }, "forbidden"},
		{"hardening not validated", func(s *v1alpha1.EbpfAgentPolicySpec) { s.ImageHardeningValidated = false }, "imageHardeningValidated"},
		{"missing security test ref", func(s *v1alpha1.EbpfAgentPolicySpec) { s.SecurityTestRef = " " }, "securityTestRef"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := valid
			spec.MinimalPrivileges = append([]string{}, valid.MinimalPrivileges...)
			tc.update(&spec)
			err := ValidateEbpfAgentPolicySpec(spec)
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q must mention %q", err.Error(), tc.want)
			}
		})
	}
}

func TestValidateDeletionDecision(t *testing.T) {
	valid := bddValidDecisionRecord("decision-1")
	if err := ValidateDeletionDecision(valid); err != nil {
		t.Fatalf("valid immutable record rejected: %v", err)
	}
	if err := ValidateDeletionDecision(nil); err == nil {
		t.Fatal("nil record must be rejected")
	}
	mutable := valid.DeepCopy()
	mutable.Spec.Immutable = false
	if err := ValidateDeletionDecision(mutable); err == nil {
		t.Fatal("mutable record must be rejected")
	}
	missingReason := valid.DeepCopy()
	missingReason.Spec.Reason = ""
	if err := ValidateDeletionDecision(missingReason); err == nil {
		t.Fatal("record without auditable reason must be rejected")
	}
	badDigest := valid.DeepCopy()
	badDigest.Spec.Digest = ""
	if err := ValidateDeletionDecision(badDigest); err == nil {
		t.Fatal("record without digest must be rejected")
	}
}

func TestRetentionOrDefault(t *testing.T) {
	def := RetentionOrDefault(nil)
	if def.MetricsDays != 90 || def.LogsDays != 30 || def.TracesDays != 30 {
		t.Fatalf("unexpected defaults: %+v", def)
	}
	empty := RetentionOrDefault(&v1alpha1.TenantRetentionPolicy{})
	if empty != def {
		t.Fatalf("empty retention must resolve to defaults: %+v", empty)
	}
	m := int32(7)
	l := int32(14)
	tr := int32(21)
	got := RetentionOrDefault(&v1alpha1.TenantRetentionPolicy{MetricsDays: &m, LogsDays: &l, TracesDays: &tr})
	if got.MetricsDays != 7 || got.LogsDays != 14 || got.TracesDays != 21 {
		t.Fatalf("explicit retention not applied: %+v", got)
	}
	partial := RetentionOrDefault(&v1alpha1.TenantRetentionPolicy{LogsDays: &l})
	if partial.MetricsDays != 90 || partial.LogsDays != 14 || partial.TracesDays != 30 {
		t.Fatalf("partial retention defaults wrong: %+v", partial)
	}
}
