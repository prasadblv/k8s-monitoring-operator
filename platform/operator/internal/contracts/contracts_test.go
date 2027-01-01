package contracts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "config", "crd", "bases")); err != nil {
		t.Fatalf("repo root %s missing config/crd/bases: %v", root, err)
	}
	return root
}

func crdProps(t *testing.T, plural string) map[string]interface{} {
	t.Helper()
	path := filepath.Join(repoRoot(t), "config", "crd", "bases", "monitoring.platform.io_"+plural+".yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc map[string]interface{}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	spec := asMap(doc["spec"])
	versions := asSlice(spec["versions"])
	v := asMap(versions[0])
	schema := asMap(v["schema"])
	openAPI := asMap(schema["openAPIV3Schema"])
	props := asMap(openAPI["properties"])
	return props
}

func asMap(v interface{}) map[string]interface{} {
	m, _ := v.(map[string]interface{})
	return m
}

func asSlice(v interface{}) []interface{} {
	s, _ := v.([]interface{})
	return s
}

func strSlice(v interface{}) []string {
	var out []string
	for _, item := range asSlice(v) {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func specProps(t *testing.T, plural string) map[string]interface{} {
	t.Helper()
	return asMap(asMap(crdProps(t, plural)["spec"])["properties"])
}

func statusProps(t *testing.T, plural string) map[string]interface{} {
	t.Helper()
	return asMap(asMap(crdProps(t, plural)["status"])["properties"])
}

func requireEnum(t *testing.T, props map[string]interface{}, field string, want []string) {
	t.Helper()
	got := strSlice(asMap(props[field])["enum"])
	if len(got) != len(want) {
		t.Fatalf("%s enum = %v, want %v", field, got, want)
	}
	for _, w := range want {
		if !contains(got, w) {
			t.Fatalf("%s enum %v missing %q", field, got, w)
		}
	}
}

func TestTenantCRDMatchesContract1(t *testing.T) {
	spec := specProps(t, "tenants")
	required := strSlice(asMap(crdProps(t, "tenants")["spec"])["required"])
	_ = required
	namespaces := asMap(spec["namespaces"])
	if asMap(namespaces)["type"] != "array" || asMap(namespaces)["minItems"] != float64(1) {
		t.Fatalf("namespaces must be a non-empty array: %+v", namespaces)
	}
	// uniqueItems removed from CRD schema (K8s 1.38+ rejects it); uniqueness enforced by admission webhook
	if _, has := namespaces["uniqueItems"]; has {
		t.Fatalf("namespaces must not have uniqueItems in CRD schema (enforced by webhook): %+v", namespaces)
	}
	// description should mention webhook enforcement
	desc, _ := namespaces["description"].(string)
	if !strings.Contains(desc, "webhook") {
		t.Fatalf("namespaces description must mention webhook enforcement: %q", desc)
	}
	requireEnum(t, spec, "monitoringScope", []string{"tenant", "cluster"})
	if asMap(spec["monitoringScope"])["default"] != "tenant" {
		t.Fatalf("monitoringScope default must be tenant: %v", asMap(spec["monitoringScope"])["default"])
	}
	quotas := asMap(asMap(spec["quotas"])["properties"])
	if asMap(quotas["pods"])["minimum"] != float64(0) {
		t.Fatalf("quotas.pods minimum must be 0: %+v", quotas["pods"])
	}
	bindings := asMap(asMap(spec["rbacBindings"])["items"])
	bprops := asMap(bindings["properties"])
	requireEnum(t, bprops, "role", []string{"viewer", "operator", "admin"})
	subjects := asMap(asMap(bprops["subjects"])["items"])
	requireEnum(t, asMap(subjects["properties"]), "kind", []string{"User", "Group", "ServiceAccount"})
	status := statusProps(t, "tenants")
	requireEnum(t, status, "phase", []string{"Active", "Suspended", "Deleting", "Failed"})
	conditions := asMap(status["conditions"])
	items := asMap(conditions["items"])
	req := strSlice(items["required"])
	if !contains(req, "type") || !contains(req, "status") {
		t.Fatalf("Tenant conditions must require type/status: %v", req)
	}
	if _, has := asMap(items["properties"])["observedGeneration"]; has {
		t.Fatal("shared condition shape must not include observedGeneration")
	}
}

func TestMonitoringStackCRDMatchesContract2(t *testing.T) {
	spec := specProps(t, "monitoringstacks")
	requireEnum(t, spec, "mode", []string{"managed", "attach"})
	grafana := asMap(asMap(spec["grafana"])["properties"])
	if asMap(grafana["enabled"])["default"] != true {
		t.Fatalf("grafana.enabled must default true: %+v", grafana["enabled"])
	}
	prom := asMap(asMap(spec["prometheus"])["properties"])
	if asMap(prom["enabled"])["default"] != true {
		t.Fatalf("prometheus.enabled must default true: %+v", prom["enabled"])
	}
	if asMap(prom["retentionDays"])["minimum"] != float64(1) {
		t.Fatalf("prometheus.retentionDays minimum must be 1: %+v", prom["retentionDays"])
	}
	for _, field := range []string{"loki", "tempo"} {
		props := asMap(asMap(spec[field])["properties"])
		if asMap(props["enabled"])["default"] != true {
			t.Fatalf("%s.enabled must default true: %+v", field, props["enabled"])
		}
	}
	alerts := asMap(spec["alertingRules"])
	if alerts["type"] != "array" || alerts["x-kubernetes-preserve-unknown-fields"] != true {
		t.Fatalf("alertingRules must preserve unknown object fields: %+v", alerts)
	}
	status := statusProps(t, "monitoringstacks")
	requireEnum(t, status, "phase", []string{"Pending", "Ready", "Degraded", "Failed"})
	// Grafana is never linked in binary: no field implies in-process Grafana.
	if _, has := spec["grafanaBinary"]; has {
		t.Fatal("MonitoringStack must never expose an in-process Grafana binary field")
	}
	// Contract 2 amendment C2-A2: prometheus.backend enum prometheus|mimir,
	// default prometheus.
	requireEnum(t, prom, "backend", []string{"prometheus", "mimir"})
	if asMap(prom["backend"])["default"] != "prometheus" {
		t.Fatalf("prometheus.backend must default prometheus: %+v", prom["backend"])
	}
	// Contract 2 amendment C2-A1: credentialSecretRef SecretReference
	// {name,key} on grafana/prometheus/loki/tempo; name fixed to
	// monitoring-stack-credentials and key limited to component keys.
	componentProps := map[string]map[string]interface{}{
		"grafana":    grafana,
		"prometheus": prom,
		"loki":       asMap(asMap(spec["loki"])["properties"]),
		"tempo":      asMap(asMap(spec["tempo"])["properties"]),
	}
	for component, props := range componentProps {
		ref := asMap(asMap(props["credentialSecretRef"])["properties"])
		if ref == nil {
			t.Fatalf("%s.credentialSecretRef missing (C2-A1)", component)
		}
		if len(ref) != 2 {
			t.Fatalf("%s.credentialSecretRef must expose name and key only: %+v", component, ref)
		}
		if got := strSlice(asMap(ref["name"])["enum"]); len(got) != 1 || got[0] != "monitoring-stack-credentials" {
			t.Fatalf("%s.credentialSecretRef.name must be fixed to monitoring-stack-credentials, got %v", component, got)
		}
		if got := strSlice(asMap(ref["key"])["enum"]); len(got) != 4 {
			t.Fatalf("%s.credentialSecretRef.key enum wrong: %v", component, got)
		}
		if !contains(strSlice(asMap(props["credentialSecretRef"])["required"]), "name") {
			t.Fatalf("%s.credentialSecretRef must require name", component)
		}
	}
	if v1alpha1.MonitoringStackCredentialSecretName != "monitoring-stack-credentials" {
		t.Fatalf("credential secret constant changed: %q", v1alpha1.MonitoringStackCredentialSecretName)
	}
	if v1alpha1.PrometheusBackendMimir != "mimir" || v1alpha1.PrometheusBackendPrometheus != "prometheus" {
		t.Fatal("prometheus backend constants changed")
	}
}

func TestOTelCollectorCRDMatchesContract3(t *testing.T) {
	spec := specProps(t, "otelcollectors")
	requireEnum(t, spec, "mode", []string{"daemonset", "deployment", "sidecar"})
	for _, field := range []string{"receivers", "exporters"} {
		arr := asMap(spec[field])
		if arr["type"] != "array" || arr["minItems"] != float64(1) {
			t.Fatalf("%s must require minItems 1: %+v", field, arr)
		}
	}
	card := asMap(asMap(spec["cardinalityLimits"])["properties"])
	if asMap(card["maxSeriesPerTenant"])["minimum"] != float64(1) || asMap(card["maxLabelCardinality"])["minimum"] != float64(1) {
		t.Fatalf("cardinality limits minimums must be 1: %+v", card)
	}
	sampling := asMap(asMap(spec["traceSampling"])["properties"])
	requireEnum(t, sampling, "strategy", []string{"head", "tail", "always_on", "always_off"})
	if asMap(sampling["percentage"])["minimum"] != float64(0) || asMap(sampling["percentage"])["maximum"] != float64(100) {
		t.Fatalf("traceSampling.percentage range wrong: %+v", sampling["percentage"])
	}
	streaming := asMap(asMap(spec["streaming"])["properties"])
	requireEnum(t, streaming, "backend", []string{"kafka", "kinesis", "none"})
	if asMap(streaming["backend"])["default"] != "none" {
		t.Fatalf("streaming.backend must default none: %+v", streaming["backend"])
	}
	batch := asMap(asMap(spec["batch"])["properties"])
	if asMap(batch["enabled"])["default"] != true {
		t.Fatalf("batch.enabled must default true: %+v", batch["enabled"])
	}
	tenancy := asMap(asMap(spec["tenancy"])["properties"])
	if asMap(tenancy["enrichTenantId"])["default"] != true {
		t.Fatalf("tenancy.enrichTenantId must default true: %+v", tenancy["enrichTenantId"])
	}
	status := statusProps(t, "otelcollectors")
	requireEnum(t, status, "phase", []string{"Pending", "Ready", "Degraded", "Failed"})
	// Contract 3 amendment C3-A2/A3 optional fields.
	for _, field := range []string{"relabelingRules", "downsampling", "retentionTiers", "workloadSelector"} {
		if _, ok := spec[field]; !ok {
			t.Fatalf("C3-A2 field %q missing from OTelCollector spec", field)
		}
	}
	if asMap(card["overflowAction"])["default"] != "drop" {
		t.Fatalf("cardinalityLimits.overflowAction default must be drop: %+v", card["overflowAction"])
	}
	requireEnum(t, card, "overflowAction", []string{"sample", "drop", "aggregate"})
	if asMap(card["tenantIsolation"])["default"] != true {
		t.Fatalf("cardinalityLimits.tenantIsolation must default true: %+v", card["tenantIsolation"])
	}
	if _, ok := sampling["correlationKeys"]; !ok {
		t.Fatal("traceSampling.correlationKeys missing (C3-A2)")
	}
	if _, ok := streaming["adapterId"]; !ok {
		t.Fatal("streaming.adapterId missing (C3-A2)")
	}
	if _, ok := streaming["credentialSecretRef"]; !ok {
		t.Fatal("streaming.credentialSecretRef missing (C3-A2)")
	}
	if _, ok := batch["backendProfile"]; !ok {
		t.Fatal("batch.backendProfile missing (C3-A3)")
	}
}

func TestInstrumentationCRDMatchesContract3A1(t *testing.T) {
	spec := specProps(t, "instrumentations")
	requireEnum(t, spec, "language", []string{"java", "python", "go", "rust"})
	if asMap(spec["enabled"])["default"] != true {
		t.Fatalf("instrumentation enabled must default true: %+v", spec["enabled"])
	}
	required := strSlice(asMap(crdProps(t, "instrumentations")["spec"])["required"])
	for _, field := range []string{"selector", "language"} {
		if !contains(required, field) {
			t.Fatalf("Instrumentation required missing %s: %v", field, required)
		}
	}
	if _, ok := spec["image"]; !ok {
		t.Fatal("Instrumentation.image field missing")
	}
	if _, ok := spec["collectorEndpoint"]; !ok {
		t.Fatal("Instrumentation.collectorEndpoint field missing")
	}
	status := statusProps(t, "instrumentations")
	requireEnum(t, status, "phase", []string{"Pending", "Applied", "Unsupported", "Failed", "Unchanged"})
}

func TestBatchJobCRDMatchesContract3A4(t *testing.T) {
	spec := specProps(t, "batchjobs")
	required := strSlice(asMap(crdProps(t, "batchjobs")["spec"])["required"])
	for _, field := range []string{"backend", "query"} {
		if !contains(required, field) {
			t.Fatalf("BatchJob required missing %s: %v", field, required)
		}
	}
	backend := asMap(asMap(spec["backend"])["properties"])
	if asMap(backend["backend"])["default"] != "oss-default" {
		t.Fatalf("BatchJob backend default must be oss-default: %+v", backend["backend"])
	}
	requireEnum(t, backend, "backend", []string{"oss-default", "mimir", "prometheus", "clickhouse", "s3", "minio"})
	status := statusProps(t, "batchjobs")
	requireEnum(t, status, "state", []string{"Pending", "Running", "Succeeded", "Failed", "Retrying"})
}

func TestOTelPipelineStatusContract10Shape(t *testing.T) {
	resp := v1alpha1.OTelPipelineStatusResponse{
		PipelineStatus: "Degraded",
		Collectors:     []v1alpha1.CollectorStatusEntry{{Name: "c", Mode: "daemonset", Ready: false}},
		IngestionMetrics: v1alpha1.IngestionMetrics{
			EventsPerSecond: 1, BytesPerSecond: 2, DroppedSpans: 3,
		},
		Adapters: []v1alpha1.AdapterStatus{{Name: "portworx", Type: "csi", Status: "Unsupported"}},
		Conditions: []v1alpha1.OperatorCondition{
			v1alpha1.NewCondition("Ready", "False", "Degraded", "degraded", time.Now()),
		},
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal Contract 10: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"pipelineStatus", "collectors", "ingestionMetrics", "adapters", "conditions"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("Contract 10 field %q missing", key)
		}
	}
	metrics := asMap(decoded["ingestionMetrics"])
	for _, key := range []string{"eventsPerSecond", "bytesPerSecond", "droppedSpans"} {
		if _, ok := metrics[key]; !ok {
			t.Fatalf("Contract 10 ingestionMetrics field %q missing", key)
		}
	}
	adapters := asSlice(decoded["adapters"])
	if len(adapters) != 1 || asMap(adapters[0])["status"] != "Unsupported" {
		t.Fatalf("C10-A1 adapters shape wrong: %v", adapters)
	}
}

func TestVulnerabilityGatePolicyCRDMatchesContract6(t *testing.T) {
	props := crdProps(t, "vulnerabilitygatepolicies")
	specSchema := asMap(props["spec"])
	spec := asMap(specSchema["properties"])
	requireEnum(t, spec, "maxSeverity", []string{"CRITICAL", "HIGH", "MEDIUM", "LOW", "INFO"})
	fc := asMap(spec["failClosed"])
	if fc["default"] != true {
		t.Fatalf("failClosed must default true: %+v", fc)
	}
	if enum := asSlice(fc["enum"]); len(enum) != 1 || enum[0] != true {
		t.Fatalf("failClosed must be const true via enum [true], got %v", enum)
	}
	if !contains(strSlice(specSchema["required"]), "failClosed") {
		t.Fatalf("failClosed must be required: %v", specSchema["required"])
	}
	if asMap(spec["blockUnsigned"])["default"] != true || asMap(spec["scanOnAdmission"])["default"] != true {
		t.Fatalf("blockUnsigned/scanOnAdmission must default true")
	}
	if asMap(spec["cacheTtlSeconds"])["minimum"] != float64(0) {
		t.Fatalf("cacheTtlSeconds minimum must be 0: %+v", spec["cacheTtlSeconds"])
	}
	bypass := asMap(asMap(spec["emergencyBypass"])["properties"])
	for _, field := range []string{"enabled", "approvedBy", "expiresAt", "reason"} {
		if _, ok := bypass[field]; !ok {
			t.Fatalf("emergencyBypass missing %s: %+v", field, bypass)
		}
	}
	if len(asSlice(specSchema["x-kubernetes-validations"])) == 0 {
		t.Fatal("failClosed must be enforced by CEL validation")
	}
	status := statusProps(t, "vulnerabilitygatepolicies")
	requireEnum(t, status, "phase", []string{"Active", "Invalid", "Failed"})
	if !v1alpha1.FailClosedPolicyConst {
		t.Fatal("Go failClosed constant must be true")
	}
}

func TestAdmissionWebhookRegistrationContract4(t *testing.T) {
	spec := specProps(t, "admissionwebhookregistrations")
	if asMap(spec["path"])["default"] != "/api/v1/admission/validate" {
		t.Fatalf("path default wrong: %+v", spec["path"])
	}
	requireEnum(t, spec, "failurePolicy", []string{"Fail"})
	if asMap(spec["failurePolicy"])["default"] != "Fail" {
		t.Fatalf("failurePolicy default must be Fail: %+v", spec["failurePolicy"])
	}
	timeout := asMap(spec["timeoutSeconds"])
	if timeout["default"] != float64(10) || timeout["minimum"] != float64(1) || timeout["maximum"] != float64(30) {
		t.Fatalf("timeoutSeconds bounds wrong: %+v", timeout)
	}
	replicas := asMap(spec["replicas"])
	if replicas["default"] != float64(2) || replicas["minimum"] != float64(2) {
		t.Fatalf("replicas bounds wrong: %+v", replicas)
	}
	required := strSlice(asMap(crdProps(t, "admissionwebhookregistrations")["spec"])["required"])
	for _, field := range []string{"name", "path", "failurePolicy", "timeoutSeconds", "replicas", "caBundleRef"} {
		if !contains(required, field) {
			t.Fatalf("AdmissionWebhookRegistration required missing %s: %v", field, required)
		}
	}
	if v1alpha1.AdmissionPath != "/api/v1/admission/validate" || v1alpha1.OperatorStatusPath != "/api/v1/operator/status" {
		t.Fatal("Contract 4/7 paths changed")
	}
}

func TestOperatorStatusContract7Shape(t *testing.T) {
	status := v1alpha1.OperatorStatus{
		OperatorStatus: "Ready",
		CrdObjects: v1alpha1.CRDObjects{
			Tenants:                   []map[string]interface{}{},
			MonitoringStacks:          []map[string]interface{}{},
			OtelCollectors:            []map[string]interface{}{},
			SecurityPolicies:          []map[string]interface{}{},
			VulnerabilityGatePolicies: []map[string]interface{}{},
		},
		Clusters:   []v1alpha1.ClusterStatus{},
		Workloads:  []v1alpha1.WorkloadStatus{},
		Conditions: []v1alpha1.OperatorCondition{},
	}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"operatorStatus", "crdObjects", "clusters", "workloads", "conditions"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("Contract 7 required field %q missing", key)
		}
	}
	crdObjects := asMap(decoded["crdObjects"])
	for _, key := range []string{"tenants", "monitoringStacks", "otelCollectors", "securityPolicies", "vulnerabilityGatePolicies"} {
		if _, ok := crdObjects[key]; !ok {
			t.Fatalf("crdObjects field %q missing", key)
		}
	}
	wl, err := json.Marshal(v1alpha1.WorkloadStatus{
		ClusterId: "c", TenantId: "t", Namespace: "n", Name: "w", Pod: "p",
		Replicas: "1", Ready: "1/1", CPU: "1m", Mem: "1Mi", Risk: "low",
	})
	if err != nil {
		t.Fatalf("marshal workload: %v", err)
	}
	var wlMap map[string]interface{}
	_ = json.Unmarshal(wl, &wlMap)
	for _, key := range []string{"clusterId", "tenantId", "namespace", "name", "pod", "replicas", "ready", "cpu", "mem", "risk"} {
		if _, ok := wlMap[key]; !ok {
			t.Fatalf("WorkloadStatus missing %q", key)
		}
	}
	// No secret-looking fields in the read-only status shape.
	for key := range decoded {
		lower := strings.ToLower(key)
		for _, bad := range []string{"secret", "token", "password", "kubeconfig"} {
			if strings.Contains(lower, bad) {
				t.Fatalf("status shape must never expose %q", key)
			}
		}
	}
}

func TestBuildManifestContract28(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "config", "build", "manifest-refs.yaml"))
	if err != nil {
		t.Fatalf("read manifest refs: %v", err)
	}
	var ref v1alpha1.BuildManifestRef
	if err := yaml.Unmarshal(raw, &ref); err != nil {
		t.Fatalf("parse manifest refs: %v", err)
	}
	if err := ref.Validate(); err != nil {
		t.Fatalf("manifest refs invalid: %v", err)
	}
	if ref.Repository == "" || ref.Version == "" || ref.SbomRef == "" || ref.SignatureRef == "" ||
		ref.CrdManifestsRef == "" || ref.RbacManifestsRef == "" || ref.WebhookManifestsRef == "" || ref.License != "Apache-2.0" {
		t.Fatalf("contract 28 fields missing: %+v", ref)
	}
	// U1-provided manifest refs must point at real repository files.
	root := repoRoot(t)
	for _, rel := range []string{ref.CrdManifestsRef, ref.RbacManifestsRef, ref.WebhookManifestsRef} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("manifest ref %q does not exist: %v", rel, err)
		}
	}
}

func TestAllNamedEntitiesPresentInGoTypes(t *testing.T) {
	// Each entity from entities.md has a corresponding Go type (compile-time
	// references keep this honest).
	var (
		_ = v1alpha1.ManagedCluster{}
		_ = v1alpha1.OperatorConfig{}
		_ = v1alpha1.OperatorCondition{}
		_ = v1alpha1.CRDVersion{}
		_ = v1alpha1.DiscoverySnapshot{}
		_ = v1alpha1.DiscoveredResource{}
		_ = v1alpha1.DiscoveredComponent{}
		_ = v1alpha1.AdmissionWebhookRegistration{}
		_ = v1alpha1.AdmissionReview{}
		_ = v1alpha1.OperatorStatus{}
		_ = v1alpha1.UpgradeRecord{}
		_ = v1alpha1.AuditDecisionRecord{}
		_ = v1alpha1.AuditAnchor{}
		_ = v1alpha1.BuildManifestRef{}
		_ = v1alpha1.Tenant{}
		_ = v1alpha1.MonitoringStack{}
		_ = v1alpha1.OTelCollector{}
		_ = v1alpha1.VulnerabilityGatePolicy{}
	)
}
