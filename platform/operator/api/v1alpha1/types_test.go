package v1alpha1

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestOperatorConfigSpecValidate(t *testing.T) {
	tests := []struct {
		name    string
		spec    OperatorConfigSpec
		wantErr bool
	}{
		{"normal mode valid", OperatorConfigSpec{Mode: OperatorConfigModeNormal}, false},
		{"degraded mode valid", OperatorConfigSpec{Mode: OperatorConfigModeDegraded}, false},
		{"uninstall retain valid", OperatorConfigSpec{Mode: OperatorConfigModeUninstall}, false},
		{"invalid mode rejected", OperatorConfigSpec{Mode: "purge"}, true},
		{"empty mode rejected", OperatorConfigSpec{}, true},
		{"deletion requires uninstall mode", OperatorConfigSpec{Mode: OperatorConfigModeDegraded, DeletionRequested: true, DeletionReason: "r", DeletionConsequencesAcknowledged: true}, true},
		{"deletion requires reason", OperatorConfigSpec{Mode: OperatorConfigModeUninstall, DeletionRequested: true, DeletionConsequencesAcknowledged: true}, true},
		{"deletion requires consequences ack", OperatorConfigSpec{Mode: OperatorConfigModeUninstall, DeletionRequested: true, DeletionReason: "r"}, true},
		{"explicit deletion valid", OperatorConfigSpec{Mode: OperatorConfigModeUninstall, DeletionRequested: true, DeletionReason: "decommission", DeletionConsequencesAcknowledged: true}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.spec.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestOperatorConfigPaused(t *testing.T) {
	if (OperatorConfigSpec{Mode: OperatorConfigModeNormal}).Paused() {
		t.Fatal("normal mode must not pause reconciliation")
	}
	if !(OperatorConfigSpec{Mode: OperatorConfigModeDegraded}).Paused() {
		t.Fatal("degraded mode must pause reconciliation")
	}
	if !(OperatorConfigSpec{Mode: OperatorConfigModeUninstall}).Paused() {
		t.Fatal("uninstall mode must pause reconciliation")
	}
}

func TestManagedClusterSpecValidate(t *testing.T) {
	base := ManagedClusterSpec{
		ClusterId:             "cluster-001",
		KubernetesVersion:     "1.30.0",
		OperatorVersion:       "0.1.0-alpha.1",
		AggregationApiVersion: "monitoring.platform.io/v1alpha1",
	}
	tests := []struct {
		name    string
		mutate  func(*ManagedClusterSpec)
		wantErr bool
	}{
		{"valid", func(s *ManagedClusterSpec) {}, false},
		{"valid v prefix", func(s *ManagedClusterSpec) { s.KubernetesVersion = "v1.27.3" }, false},
		{"min supported 1.27", func(s *ManagedClusterSpec) { s.KubernetesVersion = "1.27.0" }, false},
		{"unsupported 1.26", func(s *ManagedClusterSpec) { s.KubernetesVersion = "1.26.9" }, true},
		{"missing cluster id", func(s *ManagedClusterSpec) { s.ClusterId = "" }, true},
		{"invalid cluster id characters", func(s *ManagedClusterSpec) { s.ClusterId = "bad id!" }, true},
		{"non semantic kubernetes version", func(s *ManagedClusterSpec) { s.KubernetesVersion = "1.30" }, true},
		{"non semantic operator version", func(s *ManagedClusterSpec) { s.OperatorVersion = "latest" }, true},
		{"missing aggregation api version", func(s *ManagedClusterSpec) { s.AggregationApiVersion = "" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := base
			tt.mutate(&spec)
			err := spec.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateKubernetesVersion(t *testing.T) {
	if err := ValidateKubernetesVersion(""); err == nil {
		t.Fatal("empty version must be rejected")
	}
	if err := ValidateKubernetesVersion("1.26.0"); err == nil {
		t.Fatal("1.26 must be rejected as unsupported")
	}
	if err := ValidateKubernetesVersion("2.0.0"); err != nil {
		t.Fatalf("2.0.0 should be accepted: %v", err)
	}
}

func TestOperatorConditionHelpers(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	c := NewCondition("Ready", metav1.ConditionTrue, "Reconciled", "all good", now)
	if !c.IsTrue() || c.Type != "Ready" || c.Message != "all good" {
		t.Fatalf("unexpected condition: %+v", c)
	}
	if !c.Equal(NewCondition("Ready", metav1.ConditionTrue, "Reconciled", "all good", now.Add(time.Hour))) {
		t.Fatal("Equal must ignore transition time")
	}
	if c.Equal(NewCondition("Ready", metav1.ConditionFalse, "Reconciled", "all good", now)) {
		t.Fatal("Equal must distinguish status")
	}
	conds := []OperatorCondition{}
	conds, changed := SetCondition(conds, c)
	if !changed || len(conds) != 1 {
		t.Fatal("SetCondition must append a new condition")
	}
	later := now.Add(time.Hour)
	conds, changed = SetCondition(conds, NewCondition("Ready", metav1.ConditionTrue, "StillReady", "updated", later))
	if changed {
		t.Fatal("same-status update must not report status transition")
	}
	if !conds[0].LastTransitionTime.Equal(&metav1.Time{Time: now}) {
		t.Fatalf("transition time must be preserved on same-status update, got %v", conds[0].LastTransitionTime)
	}
	if conds[0].Reason != "StillReady" || conds[0].Message != "updated" {
		t.Fatal("reason/message must be updated")
	}
	conds, changed = SetCondition(conds, NewCondition("Ready", metav1.ConditionFalse, "Degraded", "paused", later))
	if !changed || conds[0].Status != metav1.ConditionFalse {
		t.Fatal("status transition must be recorded")
	}
}

func TestCRDVersionValidation(t *testing.T) {
	valid := CRDVersionSpec{
		Group:             GroupName,
		Version:           "v1alpha1",
		Kind:              "Tenant",
		Served:            true,
		Storage:           true,
		SchemaFingerprint: "sha256:abc",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid entry rejected: %v", err)
	}
	ends := metav1.NewTime(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	tests := []struct {
		name    string
		mutate  func(*CRDVersionSpec)
		wantErr bool
	}{
		{"wrong group", func(s *CRDVersionSpec) { s.Group = "other.io" }, true},
		{"empty version", func(s *CRDVersionSpec) { s.Version = "" }, true},
		{"non pascal kind", func(s *CRDVersionSpec) { s.Kind = "tenant" }, true},
		{"neither served nor storage", func(s *CRDVersionSpec) { s.Served = false; s.Storage = false }, true},
		{"deprecated without end", func(s *CRDVersionSpec) { s.Deprecated = true }, true},
		{"deprecated with end", func(s *CRDVersionSpec) { s.Deprecated = true; s.DeprecationEndsAt = &ends }, false},
		{"missing fingerprint", func(s *CRDVersionSpec) { s.SchemaFingerprint = "" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := valid
			tt.mutate(&spec)
			if err := spec.Validate(); (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestCRDVersionRegistryExactlyOneStorage(t *testing.T) {
	mk := func(name, kind string, storage bool) CRDVersion {
		return CRDVersion{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: CRDVersionSpec{
				Group: GroupName, Version: "v1alpha1", Kind: kind,
				Served: true, Storage: storage, SchemaFingerprint: "sha256:abc",
			},
		}
	}
	if err := ValidateCRDVersionRegistry([]CRDVersion{mk("a", "Tenant", true), mk("b", "Tenant", false)}); err != nil {
		t.Fatalf("single storage should pass: %v", err)
	}
	if err := ValidateCRDVersionRegistry([]CRDVersion{mk("a", "Tenant", true), mk("b", "Tenant", true)}); err == nil {
		t.Fatal("two storage versions for one kind must fail")
	}
	if err := ValidateCRDVersionRegistry([]CRDVersion{mk("a", "Tenant", false)}); err == nil {
		t.Fatal("zero storage versions for a kind must fail")
	}
	bad := mk("bad", "tenant", true)
	if err := ValidateCRDVersionRegistry([]CRDVersion{bad}); err == nil {
		t.Fatal("invalid entry must fail registry validation")
	}
}

func TestDiscoverySnapshotDefaultsAndFreshness(t *testing.T) {
	if (DiscoverySnapshotSpec{}).EffectiveResyncSeconds() != DefaultFullResyncSeconds {
		t.Fatal("zero resync must default to 600 seconds")
	}
	if (DiscoverySnapshotSpec{FullResyncIntervalSeconds: 120}).EffectiveResyncSeconds() != 120 {
		t.Fatal("configured resync must be honored")
	}
	if err := (DiscoverySnapshotSpec{}).Validate(); err == nil {
		t.Fatal("zero resync interval must be rejected by Validate")
	}
	if err := (DiscoverySnapshotSpec{FullResyncIntervalSeconds: 600}).Validate(); err != nil {
		t.Fatalf("valid interval rejected: %v", err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := DiscoverySnapshotStatus{ObservedAt: metav1.NewTime(now.Add(-10 * time.Second))}
	if !fresh.Fresh(now) {
		t.Fatal("snapshot 10s old must be fresh")
	}
	stale := DiscoverySnapshotStatus{ObservedAt: metav1.NewTime(now.Add(-31 * time.Second))}
	if stale.Fresh(now) {
		t.Fatal("snapshot 31s old must be stale (30s discovery window)")
	}
	if (DiscoverySnapshotStatus{}).Fresh(now) {
		t.Fatal("zero observedAt must not be fresh")
	}
}

func TestAdmissionWebhookRegistrationValidate(t *testing.T) {
	valid := AdmissionWebhookRegistrationSpec{
		Name:           "operator-core-admission",
		Path:           AdmissionPath,
		FailurePolicy:  AdmissionFailurePolicyFail,
		TimeoutSeconds: DefaultWebhookTimeout,
		Replicas:       3,
		CaBundleRef:    "operator-webhook-tls",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid registration rejected: %v", err)
	}
	tests := []struct {
		name    string
		mutate  func(*AdmissionWebhookRegistrationSpec)
		wantErr bool
	}{
		{"missing name", func(s *AdmissionWebhookRegistrationSpec) { s.Name = "" }, true},
		{"wrong path", func(s *AdmissionWebhookRegistrationSpec) { s.Path = "/other" }, true},
		{"fail open rejected", func(s *AdmissionWebhookRegistrationSpec) { s.FailurePolicy = "Ignore" }, true},
		{"timeout too high", func(s *AdmissionWebhookRegistrationSpec) { s.TimeoutSeconds = 31 }, true},
		{"timeout zero", func(s *AdmissionWebhookRegistrationSpec) { s.TimeoutSeconds = 0 }, true},
		{"single replica rejected", func(s *AdmissionWebhookRegistrationSpec) { s.Replicas = 1 }, true},
		{"missing ca bundle ref", func(s *AdmissionWebhookRegistrationSpec) { s.CaBundleRef = "" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := valid
			tt.mutate(&spec)
			if err := spec.Validate(); (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
	if !FailClosed {
		t.Fatal("FailClosed must be true")
	}
	if MaxWebhookTimeout != 30 || MinWebhookReplicas != 2 {
		t.Fatal("webhook safety constants changed")
	}
}

func TestAdmissionReviewValidate(t *testing.T) {
	valid := AdmissionReview{
		APIVersion: "admission.k8s.io/v1",
		Kind:       "AdmissionReview",
		RequestUid: "uid-1",
		Operation:  AdmissionOperationCreate,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid review rejected: %v", err)
	}
	bad := []AdmissionReview{
		{APIVersion: "v1", Kind: "AdmissionReview", RequestUid: "u", Operation: AdmissionOperationCreate},
		{APIVersion: "admission.k8s.io/v1", Kind: "Pod", RequestUid: "u", Operation: AdmissionOperationCreate},
		{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview", Operation: AdmissionOperationCreate},
		{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview", RequestUid: "u", Operation: "PATCH"},
	}
	for i, r := range bad {
		if err := r.Validate(); err == nil {
			t.Fatalf("case %d: invalid review must be rejected", i)
		}
	}
}

func TestAuditDecisionRecordValidate(t *testing.T) {
	valid := AuditDecisionRecordSpec{
		DecisionId:      "adm-1",
		DecisionType:    DecisionAdmissionAllow,
		Actor:           "system:serviceaccount:default:deployer",
		Reason:          "no vulnerabilities above threshold",
		Consequences:    "workload admitted",
		RequestedAt:     metav1.Now(),
		Outcome:         AuditOutcomeApproved,
		Immutable:       true,
		ReplicaId:       "replica-1",
		SegmentSequence: 1,
		PreviousDigest:  "prev",
		Digest:          "digest",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid audit record rejected: %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*AuditDecisionRecordSpec)
	}{
		{"missing decision id", func(s *AuditDecisionRecordSpec) { s.DecisionId = "" }},
		{"bad decision type", func(s *AuditDecisionRecordSpec) { s.DecisionType = "ADMISSION_MAYBE" }},
		{"missing actor", func(s *AuditDecisionRecordSpec) { s.Actor = "" }},
		{"missing reason", func(s *AuditDecisionRecordSpec) { s.Reason = "" }},
		{"missing consequences", func(s *AuditDecisionRecordSpec) { s.Consequences = "" }},
		{"mutable record rejected", func(s *AuditDecisionRecordSpec) { s.Immutable = false }},
		{"missing replica", func(s *AuditDecisionRecordSpec) { s.ReplicaId = "" }},
		{"zero sequence", func(s *AuditDecisionRecordSpec) { s.SegmentSequence = 0 }},
		{"missing digest", func(s *AuditDecisionRecordSpec) { s.Digest = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := valid
			tt.mutate(&spec)
			if err := spec.Validate(); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestAuditAnchorCanonicalPayload(t *testing.T) {
	spec := AuditAnchorSpec{
		AnchorId:        "anchor-1",
		ReplicaId:       "replica-1",
		SegmentSequence: 2,
		HeadDigest:      "head-digest",
		SignedBy:        "leader-1",
		SignedAt:        metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
	}
	first := spec.CanonicalAnchorPayload()
	if first == "" || !strings.Contains(first, "anchor-1") || !strings.Contains(first, "head-digest") {
		t.Fatalf("unexpected canonical payload: %s", first)
	}
	if first != spec.CanonicalAnchorPayload() {
		t.Fatal("canonical payload must be deterministic")
	}
	changed := spec
	changed.HeadDigest = "other"
	if changed.CanonicalAnchorPayload() == first {
		t.Fatal("canonical payload must change when head digest changes")
	}
}

func TestUpgradeRecordValidation(t *testing.T) {
	valid := UpgradeRecordSpec{UpgradeId: "u-1", FromVersion: "0.1.0-alpha.1", ToVersion: "0.2.0-alpha.1"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid upgrade record rejected: %v", err)
	}
	bad := []UpgradeRecordSpec{
		{FromVersion: "1.0.0", ToVersion: "1.1.0"},
		{UpgradeId: "u-1", FromVersion: "nope", ToVersion: "1.1.0"},
		{UpgradeId: "u-1", FromVersion: "1.0.0", ToVersion: "nope"},
		{UpgradeId: "u-1", FromVersion: "1.0.0"},
	}
	for i, s := range bad {
		if err := s.Validate(); err == nil {
			t.Fatalf("case %d: invalid upgrade spec must fail", i)
		}
	}
	if !UpgradePhaseCompleted.Terminal() || !UpgradePhaseFailed.Terminal() {
		t.Fatal("Completed and Failed must be terminal")
	}
	if UpgradePhasePending.Terminal() || UpgradePhaseValidating.Terminal() || UpgradePhaseApplying.Terminal() || UpgradePhaseSmokeCheck.Terminal() {
		t.Fatal("in-progress phases must not be terminal")
	}
}

func TestBuildManifestRefValidate(t *testing.T) {
	valid := BuildManifestRef{
		Repository:          "registry.local/platform/operator-core",
		Digest:              "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Version:             "0.1.0-alpha.1",
		SbomRef:             "oci://example/sbom",
		SignatureRef:        "oci://example/sig",
		CrdManifestsRef:     "config/crd/bases",
		RbacManifestsRef:    "config/rbac/role.yaml",
		WebhookManifestsRef: "config/webhook/webhook.yaml",
		License:             "Apache-2.0",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid manifest ref rejected: %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*BuildManifestRef)
	}{
		{"missing repository", func(b *BuildManifestRef) { b.Repository = "" }},
		{"missing digest", func(b *BuildManifestRef) { b.Digest = "" }},
		{"non sha256 digest", func(b *BuildManifestRef) { b.Digest = "md5:abc" }},
		{"latest version", func(b *BuildManifestRef) { b.Version = "latest" }},
		{"empty version", func(b *BuildManifestRef) { b.Version = "" }},
		{"wrong license", func(b *BuildManifestRef) { b.License = "AGPL-3.0" }},
		{"missing crd ref", func(b *BuildManifestRef) { b.CrdManifestsRef = "" }},
		{"missing rbac ref", func(b *BuildManifestRef) { b.RbacManifestsRef = "" }},
		{"missing webhook ref", func(b *BuildManifestRef) { b.WebhookManifestsRef = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref := valid
			tt.mutate(&ref)
			if err := ref.Validate(); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestVulnerabilityGatePolicyFailClosedConst(t *testing.T) {
	if !FailClosedPolicyConst {
		t.Fatal("VulnerabilityGatePolicy failClosed constant must be true")
	}
	policy := VulnerabilityGatePolicySpec{MaxSeverity: "HIGH", FailClosed: true}
	if !policy.FailClosed {
		t.Fatal("failClosed must be true")
	}
}

func TestOperatorStatusJSONShape(t *testing.T) {
	status := OperatorStatus{
		OperatorVersion:       "0.1.0-alpha.1",
		OperatorStatus:        "Ready",
		Leader:                true,
		ObservedGeneration:    1,
		ClusterId:             "cluster-1",
		AggregationAPIVersion: AggregationAPIVersion,
		CrdObjects: CRDObjects{
			Tenants:                   []map[string]interface{}{},
			MonitoringStacks:          []map[string]interface{}{},
			OtelCollectors:            []map[string]interface{}{},
			SecurityPolicies:          []map[string]interface{}{},
			VulnerabilityGatePolicies: []map[string]interface{}{},
		},
		Clusters:   []ClusterStatus{{ClusterId: "cluster-1", Name: "cluster", Status: "Ready"}},
		Workloads:  []WorkloadStatus{},
		Conditions: []OperatorCondition{},
	}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal OperatorStatus: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal OperatorStatus: %v", err)
	}
	for _, key := range []string{"operatorStatus", "crdObjects", "clusters", "workloads", "conditions"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("Contract 7 required key %q missing from JSON", key)
		}
	}
	if decoded["clusterId"] != "cluster-1" {
		t.Fatalf("clusterId not exposed: %v", decoded["clusterId"])
	}
}

func TestDeepCopyIndependence(t *testing.T) {
	cfg := &OperatorConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "operator-config"},
		Spec:       OperatorConfigSpec{Mode: OperatorConfigModeNormal},
		Status: OperatorConfigStatus{
			Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Reconciled", Message: "ok"}},
		},
	}
	clone := cfg.DeepCopy()
	clone.Status.Conditions[0].Message = "changed"
	clone.Spec.Mode = OperatorConfigModeDegraded
	if cfg.Status.Conditions[0].Message != "ok" || cfg.Spec.Mode != OperatorConfigModeNormal {
		t.Fatal("DeepCopy must produce independent copies")
	}
	mc := &ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Spec:       ManagedClusterSpec{ClusterId: "c1", Labels: map[string]string{"a": "b"}},
		Status:     ManagedClusterStatus{Labels: map[string]string{"a": "b"}},
	}
	mcClone := mc.DeepCopy()
	mcClone.Spec.Labels["a"] = "changed"
	mcClone.Status.Labels["a"] = "changed"
	if mc.Spec.Labels["a"] != "b" || mc.Status.Labels["a"] != "b" {
		t.Fatal("ManagedCluster DeepCopy must copy maps")
	}
	list := (&OperatorConfigList{Items: []OperatorConfig{*cfg}}).DeepCopy()
	if len(list.Items) != 1 || list.Items[0].Name != "operator-config" {
		t.Fatal("list DeepCopy failed")
	}
}
