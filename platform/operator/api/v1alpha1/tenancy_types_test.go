package v1alpha1

import (
	"encoding/json"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestTenantExtensionFieldsRoundTrip(t *testing.T) {
	metricsDays := int32(30)
	logsDays := int32(7)
	tracesDays := int32(7)
	card := int32(100000)
	conc := int32(8)
	rpm := int32(120)
	pods := int32(40)
	tenant := Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
		Spec: TenantSpec{
			Namespaces: []string{"team-a-ns"},
			Quotas:     &TenantQuotas{CPU: "4", Memory: "8Gi", Pods: &pods, Storage: "20Gi"},
			RateLimits: &TenantRateLimits{
				RequestsPerMinute:     &rpm,
				IngestBytesPerDay:     "1Gi",
				CardinalityLimit:      &card,
				QueryConcurrencyLimit: &conc,
			},
			Retention: &TenantRetentionPolicy{
				MetricsDays: &metricsDays,
				LogsDays:    &logsDays,
				TracesDays:  &tracesDays,
			},
			DataClassification:  []string{"internal", "confidential"},
			DeletionRequested:   true,
			DeletionDecisionRef: "decision-1",
			Suspended:           true,
		},
		Status: TenantStatus{
			TenantId:                   "team-a",
			Phase:                      TenantPhaseActive,
			ObservedGeneration:         3,
			Namespaces:                 []string{"team-a-ns"},
			QuotaEnforcementStatus:     EnforcementStatusEnforced,
			RateLimitEnforcementStatus: EnforcementStatusThrottled,
			DeletionStatus:             DeletionStatusInProgress,
			DeletionDecisionId:         "decision-1",
		},
	}
	raw, err := json.Marshal(tenant)
	if err != nil {
		t.Fatalf("marshal tenant: %v", err)
	}
	var decoded Tenant
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal tenant: %v", err)
	}
	if decoded.Spec.Retention == nil || *decoded.Spec.Retention.MetricsDays != 30 || *decoded.Spec.Retention.LogsDays != 7 || *decoded.Spec.Retention.TracesDays != 7 {
		t.Fatalf("retention did not round-trip: %+v", decoded.Spec.Retention)
	}
	if decoded.Spec.RateLimits == nil || decoded.Spec.RateLimits.CardinalityLimit == nil || *decoded.Spec.RateLimits.CardinalityLimit != 100000 ||
		decoded.Spec.RateLimits.QueryConcurrencyLimit == nil || *decoded.Spec.RateLimits.QueryConcurrencyLimit != 8 {
		t.Fatalf("CR-1 rate limit fields did not round-trip: %+v", decoded.Spec.RateLimits)
	}
	if !decoded.Spec.DeletionRequested || decoded.Spec.DeletionDecisionRef != "decision-1" || !decoded.Spec.Suspended {
		t.Fatalf("CR-2/CR-4 fields did not round-trip: %+v", decoded.Spec)
	}
	if len(decoded.Spec.DataClassification) != 2 || decoded.Spec.DataClassification[1] != "confidential" {
		t.Fatalf("dataClassification did not round-trip: %+v", decoded.Spec.DataClassification)
	}
	if decoded.Status.QuotaEnforcementStatus != EnforcementStatusEnforced ||
		decoded.Status.RateLimitEnforcementStatus != EnforcementStatusThrottled ||
		decoded.Status.DeletionStatus != DeletionStatusInProgress || decoded.Status.DeletionDecisionId != "decision-1" {
		t.Fatalf("extended status fields did not round-trip: %+v", decoded.Status)
	}
}

func TestTenantStatusConstants(t *testing.T) {
	cases := []struct {
		got, want string
	}{
		{TenantPhaseActive, "Active"},
		{TenantPhaseSuspended, "Suspended"},
		{TenantPhaseDeleting, "Deleting"},
		{TenantPhaseFailed, "Failed"},
		{EnforcementStatusPending, "Pending"},
		{EnforcementStatusEnforced, "Enforced"},
		{EnforcementStatusExceeded, "Exceeded"},
		{EnforcementStatusThrottled, "Throttled"},
		{DeletionStatusNotRequested, "NotRequested"},
		{DeletionStatusRequested, "Requested"},
		{DeletionStatusInProgress, "InProgress"},
		{DeletionStatusCompleted, "Completed"},
		{DeletionStatusFailed, "Failed"},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Fatalf("constant = %q, want %q", tc.got, tc.want)
		}
	}
}

func TestNamespaceMappingTypesAndBaseDefaults(t *testing.T) {
	mapping := NamespaceMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "owned-team-a-ns"},
		Spec: NamespaceMappingSpec{
			TenantId:      "team-a",
			Namespace:     "team-a-ns",
			MappingType:   NamespaceMappingTypeOwned,
			OwnedByTenant: true,
		},
		Status: NamespaceMappingStatus{
			Status:             string(NamespaceMappingStatusActive),
			Message:            "namespace owned by tenant team-a",
			ObservedGeneration: 2,
			Conditions:         []OperatorCondition{{Type: ConditionReady, Status: metav1.ConditionTrue}},
		},
	}
	raw, err := json.Marshal(mapping)
	if err != nil {
		t.Fatalf("marshal mapping: %v", err)
	}
	if !strings.Contains(string(raw), `"mappingType":"owned"`) || !strings.Contains(string(raw), `"ownedByTenant":true`) {
		t.Fatalf("mapping JSON missing contract fields: %s", raw)
	}
	var decoded NamespaceMapping
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal mapping: %v", err)
	}
	cp := decoded.DeepCopy()
	if cp.Spec.Namespace != "team-a-ns" || cp.Status.Status != "Active" || len(cp.Status.Conditions) != 1 {
		t.Fatalf("mapping deepcopy lost fields: %+v", cp)
	}
	cp.Spec.Namespace = "changed"
	if decoded.Spec.Namespace != "team-a-ns" {
		t.Fatal("DeepCopy must be independent")
	}
	for _, status := range []NamespaceMappingStatusType{NamespaceMappingStatusPending, NamespaceMappingStatusActive, NamespaceMappingStatusConflict} {
		if status == "" {
			t.Fatal("mapping status constants must be set")
		}
	}
	if NamespaceMappingTypeMapped != "mapped" {
		t.Fatalf("mapping type mapped constant wrong: %q", NamespaceMappingTypeMapped)
	}
}

func TestEbpfAgentPolicyDefaultsAndDeepCopy(t *testing.T) {
	spec := EbpfAgentPolicySpec{}
	if !spec.IsolatedFromOperatorRBACOrDefault() {
		t.Fatal("isolatedFromOperatorRBAC must default true when unset")
	}
	f := false
	spec.IsolatedFromOperatorRBAC = &f
	if spec.IsolatedFromOperatorRBACOrDefault() {
		t.Fatal("explicit false must override the default")
	}
	tr := true
	policy := EbpfAgentPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec: EbpfAgentPolicySpec{
			Enabled:                  true,
			ServiceAccountName:       "ebpf-agent",
			MinimalPrivileges:        []string{"CAP_BPF", "CAP_PERFMON"},
			IsolatedFromOperatorRBAC: &tr,
			ImageHardeningValidated:  true,
			SecurityTestRef:          "security-test://ebpf/hardening",
		},
		Status: EbpfAgentPolicyStatus{
			Validated:          true,
			ObservedGeneration: 1,
			Conditions:         []OperatorCondition{{Type: ConditionReady, Status: metav1.ConditionTrue, Reason: "Validated"}},
		},
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatalf("marshal policy: %v", err)
	}
	for _, want := range []string{`"enabled":true`, `"serviceAccountName":"ebpf-agent"`, `"minimalPrivileges":["CAP_BPF","CAP_PERFMON"]`, `"imageHardeningValidated":true`, `"securityTestRef":"security-test://ebpf/hardening"`, `"validated":true`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("policy JSON missing %s: %s", want, raw)
		}
	}
	cp := policy.DeepCopy()
	cp.Spec.MinimalPrivileges[0] = "CHANGED"
	if policy.Spec.MinimalPrivileges[0] != "CAP_BPF" {
		t.Fatal("EbpfAgentPolicy DeepCopy must be independent")
	}
	list := EbpfAgentPolicyList{Items: []EbpfAgentPolicy{policy}}
	if len(list.DeepCopy().Items) != 1 {
		t.Fatal("EbpfAgentPolicyList DeepCopy failed")
	}
	mappingList := NamespaceMappingList{Items: []NamespaceMapping{{ObjectMeta: metav1.ObjectMeta{Name: "m"}}}}
	if len(mappingList.DeepCopy().Items) != 1 {
		t.Fatal("NamespaceMappingList DeepCopy failed")
	}
}

func TestTenancyTypesRegisteredInScheme(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	for _, obj := range []interface{}{
		&Tenant{}, &TenantList{},
		&NamespaceMapping{}, &NamespaceMappingList{},
		&EbpfAgentPolicy{}, &EbpfAgentPolicyList{},
	} {
		gvks, _, err := scheme.ObjectKinds(obj.(runtime.Object))
		if err != nil || len(gvks) == 0 {
			t.Fatalf("type %T not registered in scheme: gvks=%v err=%v", obj, gvks, err)
		}
		if gvks[0].Group != GroupVersion.Group {
			t.Fatalf("type %T registered in wrong group: %v", obj, gvks[0].Group)
		}
	}
}
