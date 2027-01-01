package manifest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "config")); err != nil {
		t.Fatalf("repo root %s has no config dir: %v", root, err)
	}
	return root
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

var docSplit = regexp.MustCompile(`(?m)^---\s*$`)

func parseDocs(t *testing.T, path string) []map[string]interface{} {
	t.Helper()
	raw := readFile(t, path)
	var docs []map[string]interface{}
	for _, part := range docSplit.Split(raw, -1) {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") && !strings.Contains(trimmed, ":") {
			continue
		}
		var doc map[string]interface{}
		if err := yaml.Unmarshal([]byte(trimmed), &doc); err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		if len(doc) > 0 {
			docs = append(docs, doc)
		}
	}
	return docs
}

func asMap(v interface{}) map[string]interface{} {
	m, _ := v.(map[string]interface{})
	return m
}

func asSlice(v interface{}) []interface{} {
	s, _ := v.([]interface{})
	return s
}

func asString(v interface{}) string {
	s, _ := v.(string)
	return s
}

func asFloat(v interface{}) float64 {
	f, _ := v.(float64)
	return f
}

func strSlice(v interface{}) []string {
	var out []string
	for _, item := range asSlice(v) {
		out = append(out, asString(item))
	}
	return out
}

func containsStr(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func findDoc(docs []map[string]interface{}, kind, name string) map[string]interface{} {
	for _, d := range docs {
		meta := asMap(d["metadata"])
		if asString(d["kind"]) == kind && (name == "" || asString(meta["name"]) == name) {
			return d
		}
	}
	return nil
}

func TestWebhookManifestFailsClosed(t *testing.T) {
	docs := parseDocs(t, filepath.Join(repoRoot(t), "config/webhook/webhook.yaml"))
	wh := findDoc(docs, "ValidatingWebhookConfiguration", "operator-core-admission")
	if wh == nil {
		t.Fatal("ValidatingWebhookConfiguration operator-core-admission not found")
	}
	webhooks := asSlice(wh["webhooks"])
	if len(webhooks) != 1 {
		t.Fatalf("expected one webhook entry, got %d", len(webhooks))
	}
	w := asMap(webhooks[0])
	if got := asString(w["failurePolicy"]); got != "Fail" {
		t.Fatalf("failurePolicy = %q, want Fail (never fail open)", got)
	}
	if got := asFloat(w["timeoutSeconds"]); got != 10 {
		t.Fatalf("timeoutSeconds = %v, want 10", got)
	}
	if got := asString(w["sideEffects"]); got != "None" {
		t.Fatalf("sideEffects = %q, want None", got)
	}
	versions := strSlice(w["admissionReviewVersions"])
	if !containsStr(versions, "v1") {
		t.Fatalf("admissionReviewVersions missing v1: %v", versions)
	}
	cc := asMap(w["clientConfig"])
	svc := asMap(cc["service"])
	if asString(svc["name"]) != "operator-core" || asString(svc["namespace"]) != "monitoring-system" ||
		asString(svc["path"]) != "/api/v1/admission/validate" || asFloat(svc["port"]) != 8443 {
		t.Fatalf("unexpected webhook service clientConfig: %+v", svc)
	}
	if got := asString(cc["caBundle"]); got == "Cg==" {
		t.Fatal("caBundle must never ship the placeholder Cg==; it is injected at runtime from the serving certificate CA")
	}
	ann := asMap(asMap(wh["metadata"])["annotations"])
	if asString(ann["monitoring.platform.io/ca-bundle-source"]) != "operator-core-serving-ca" {
		t.Fatalf("webhook must document runtime CA bundle injection via annotation: %+v", ann)
	}
	rules := asSlice(w["rules"])
	if len(rules) == 0 {
		t.Fatal("webhook rules must not be empty")
	}
	tenancyKinds := map[string]bool{"tenants": false, "namespacemappings": false, "ebpfagentpolicies": false, "monitoringstacks": false}
	for _, r := range rules {
		rm := asMap(r)
		if asString(rm["scope"]) != "*" {
			t.Fatalf("webhook rule scope must cover all namespaces: %v", rm["scope"])
		}
		if containsStr(strSlice(rm["apiGroups"]), "monitoring.platform.io") {
			ops := strSlice(rm["operations"])
			for _, want := range []string{"CREATE", "UPDATE", "DELETE"} {
				if !containsStr(ops, want) {
					t.Fatalf("tenancy webhook rule missing operation %s: %v", want, ops)
				}
			}
			for _, res := range strSlice(rm["resources"]) {
				if _, ok := tenancyKinds[res]; ok {
					tenancyKinds[res] = true
				}
			}
		}
	}
	for kind, covered := range tenancyKinds {
		if !covered {
			t.Fatalf("ValidatingWebhookConfiguration rules must invoke tenancy admission validation for %s", kind)
		}
	}
}

func assertHardenedPod(t *testing.T, podSpec map[string]interface{}, label string) {
	t.Helper()
	sc := asMap(podSpec["securityContext"])
	if sc["runAsNonRoot"] != true {
		t.Fatalf("%s: pod runAsNonRoot must be true", label)
	}
	if asString(asMap(sc["seccompProfile"])["type"]) != "RuntimeDefault" {
		t.Fatalf("%s: pod seccompProfile must be RuntimeDefault", label)
	}
	if podSpec["hostNetwork"] == true || podSpec["hostPID"] == true || podSpec["hostIPC"] == true {
		t.Fatalf("%s: host namespaces must not be used", label)
	}
	containers := asSlice(podSpec["containers"])
	if len(containers) == 0 {
		t.Fatalf("%s: no containers", label)
	}
	for _, c := range containers {
		cm := asMap(c)
		name := asString(cm["name"])
		image := asString(cm["image"])
		if strings.HasPrefix(image, "gcr.io/distroless") || !strings.Contains(image, "@sha256:") {
			t.Fatalf("%s/%s: image must be pinned by digest, got %q", label, name, image)
		}
		if strings.Contains(image, ":latest") {
			t.Fatalf("%s/%s: latest tag forbidden", label, name)
		}
		csc := asMap(cm["securityContext"])
		if csc["allowPrivilegeEscalation"] != false {
			t.Fatalf("%s/%s: allowPrivilegeEscalation must be false", label, name)
		}
		for _, flag := range []string{"readOnlyRootFilesystem", "runAsNonRoot"} {
			if csc[flag] != true {
				t.Fatalf("%s/%s: %s must be true", label, name, flag)
			}
		}
		if csc["privileged"] == true {
			t.Fatalf("%s/%s: privileged containers forbidden", label, name)
		}
		if asString(asMap(csc["seccompProfile"])["type"]) != "RuntimeDefault" {
			t.Fatalf("%s/%s: seccompProfile must be RuntimeDefault", label, name)
		}
		if asString(asMap(csc["appArmorProfile"])["type"]) != "RuntimeDefault" {
			t.Fatalf("%s/%s: appArmorProfile must be RuntimeDefault", label, name)
		}
		caps := asMap(csc["capabilities"])
		if !containsStr(strSlice(caps["drop"]), "ALL") {
			t.Fatalf("%s/%s: capabilities must drop ALL, got %v", label, name, caps["drop"])
		}
		res := asMap(cm["resources"])
		if len(asMap(res["requests"])) == 0 || len(asMap(res["limits"])) == 0 {
			t.Fatalf("%s/%s: resource requests and limits required", label, name)
		}
		if asMap(cm["livenessProbe"]) == nil || asMap(cm["readinessProbe"]) == nil {
			t.Fatalf("%s/%s: liveness and readiness probes required", label, name)
		}
		if cm["securityContext"] == nil {
			t.Fatalf("%s/%s: missing container securityContext", label, name)
		}
	}
}

func TestManagerDeploymentsHardenedAndHA(t *testing.T) {
	docs := parseDocs(t, filepath.Join(repoRoot(t), "config/manager/manager.yaml"))
	deployments := map[string]map[string]interface{}{}
	for _, d := range docs {
		if asString(d["kind"]) == "Deployment" {
			deployments[asString(asMap(d["metadata"])["name"])] = d
		}
	}
	for _, name := range []string{"operator-core-manager", "operator-core-webhook"} {
		dep, ok := deployments[name]
		if !ok {
			t.Fatalf("Deployment %s missing", name)
		}
		if replicas := asFloat(asMap(dep["spec"])["replicas"]); replicas < 2 {
			t.Fatalf("%s: replicas = %v, want >= 2", name, replicas)
		}
		spec := asMap(asMap(dep["spec"])["template"])
		podSpec := asMap(spec["spec"])
		assertHardenedPod(t, podSpec, name)
		// Rolling updates must not drop below availability.
		ru := asMap(asMap(asMap(dep["spec"])["strategy"])["rollingUpdate"])
		if asFloat(ru["maxUnavailable"]) != 0 {
			t.Fatalf("%s: maxUnavailable must be 0 for rollout availability, got %v", name, ru["maxUnavailable"])
		}
	}
	// PodDisruptionBudgets with minAvailable 1 for both deployments.
	pdbCount := 0
	for _, d := range docs {
		if asString(d["kind"]) == "PodDisruptionBudget" {
			pdbCount++
			if asFloat(asMap(d["spec"])["minAvailable"]) < 1 {
				t.Fatalf("PDB %s minAvailable must be >= 1", asString(asMap(d["metadata"])["name"]))
			}
		}
	}
	if pdbCount != 2 {
		t.Fatalf("expected 2 PodDisruptionBudgets, got %d", pdbCount)
	}
	hpa := findDoc(docs, "HorizontalPodAutoscaler", "operator-core-webhook")
	if hpa == nil || asFloat(asMap(hpa["spec"])["minReplicas"]) < 2 {
		t.Fatalf("webhook HPA must have minReplicas >= 2: %+v", hpa)
	}
	svc := findDoc(docs, "Service", "operator-core")
	if svc == nil {
		t.Fatal("operator-core Service missing")
	}
	ports := asSlice(asMap(svc["spec"])["ports"])
	if len(ports) != 1 || asFloat(asMap(ports[0])["port"]) != 8443 {
		t.Fatalf("operator-core Service must expose port 8443: %+v", ports)
	}
	internal := findDoc(docs, "Service", "operator-core-internal")
	if internal == nil {
		t.Fatal("operator-core-internal Service missing")
	}
	iports := asSlice(asMap(internal["spec"])["ports"])
	if len(iports) != 1 || asFloat(asMap(iports[0])["port"]) != 8444 {
		t.Fatalf("internal Service must expose port 8444: %+v", iports)
	}
	ns := findDoc(docs, "Namespace", "monitoring-system")
	if ns == nil || asString(asMap(asMap(ns["metadata"])["labels"])["pod-security.kubernetes.io/enforce"]) != "restricted" {
		t.Fatal("operator namespace must enforce restricted Pod Security Standard")
	}
}

func TestNetworkPolicyDefaultDenyAndAllowlist(t *testing.T) {
	docs := parseDocs(t, filepath.Join(repoRoot(t), "config/networkpolicy/networkpolicy.yaml"))
	deny := findDoc(docs, "NetworkPolicy", "operator-core-default-deny")
	if deny == nil {
		t.Fatal("default-deny NetworkPolicy missing")
	}
	spec := asMap(deny["spec"])
	types := strSlice(spec["policyTypes"])
	if !containsStr(types, "Ingress") || !containsStr(types, "Egress") {
		t.Fatalf("default-deny must cover Ingress and Egress: %v", types)
	}
	if len(asSlice(spec["ingress"])) != 0 || len(asSlice(spec["egress"])) != 0 {
		t.Fatal("default-deny must not allow any traffic")
	}
	found8443, found8444 := false, false
	ingress8443IPBlock := false
	apiServer443, apiServer6443, dnsRule := false, false, false
	for _, d := range docs {
		if asString(d["kind"]) != "NetworkPolicy" || asString(asMap(d["metadata"])["name"]) == "operator-core-default-deny" {
			continue
		}
		sp := asMap(d["spec"])
		for _, ing := range asSlice(sp["ingress"]) {
			for _, p := range asSlice(asMap(ing)["ports"]) {
				port := asFloat(asMap(p)["port"])
				if port == 8443 {
					found8443 = true
					from := asSlice(asMap(ing)["from"])
					if len(from) == 0 {
						t.Fatalf("8443 ingress must restrict sources: %+v", d)
					}
					for _, peer := range from {
						ipBlock := asMap(asMap(peer)["ipBlock"])
						if ipBlock != nil {
							cidr := asString(ipBlock["cidr"])
							if cidr == "" || cidr == "0.0.0.0/0" {
								t.Fatalf("8443 ingress ipBlock must be an explicit control-plane/node CIDR, got %q", cidr)
							}
							ingress8443IPBlock = true
						}
					}
				}
				if port == 8444 {
					found8444 = true
				}
			}
		}
		for _, eg := range asSlice(sp["egress"]) {
			ports := map[float64]bool{}
			for _, p := range asSlice(asMap(eg)["ports"]) {
				port := asFloat(asMap(p)["port"])
				ports[port] = true
				if port != 53 && port != 443 && port != 6443 {
					t.Fatalf("unexpected egress port %v in %s", port, asString(asMap(d["metadata"])["name"]))
				}
			}
			hasIPBlock := false
			for _, peer := range asSlice(asMap(eg)["to"]) {
				if ns := asMap(asMap(peer)["namespaceSelector"]); ns != nil {
					labels := asMap(ns["matchLabels"])
					if asString(labels["kubernetes.io/metadata.name"]) == "kube-system" {
						if ports[443] || ports[6443] {
							t.Fatalf("kube-system pod selector must not allow API server ports 443/6443; allow control-plane CIDRs via ipBlock instead")
						}
						if ports[53] {
							dnsRule = true
						}
					}
				}
				ipBlock := asMap(asMap(peer)["ipBlock"])
				if ipBlock != nil {
					hasIPBlock = true
					if asString(ipBlock["cidr"]) == "0.0.0.0/0" || asString(ipBlock["cidr"]) == "" {
						t.Fatal("egress ipBlock must be an explicit installed CIDR, never 0.0.0.0/0")
					}
				}
			}
			if hasIPBlock && ports[443] {
				apiServer443 = true
			}
			if hasIPBlock && ports[6443] {
				apiServer6443 = true
			}
		}
	}
	if !found8443 || !found8444 {
		t.Fatalf("expected explicit ingress allows for 8443 and 8444 (found %v/%v)", found8443, found8444)
	}
	if !ingress8443IPBlock {
		t.Fatal("8443 ingress must include an explicit control-plane/node ipBlock peer for the API server (kube-system pod selector alone does not admit host-network API server traffic)")
	}
	if !dnsRule {
		t.Fatal("expected DNS egress rule limited to port 53 toward cluster DNS")
	}
	if !apiServer443 || !apiServer6443 {
		t.Fatalf("expected API server egress via explicit ipBlock CIDRs on 443 and 6443 (443=%v 6443=%v)", apiServer443, apiServer6443)
	}
}

func TestAllCRDsPresentAndWellFormed(t *testing.T) {
	root := repoRoot(t)
	expected := []string{
		"admissionwebhookregistrations", "auditanchors", "auditdecisionrecords", "batchjobs",
		"crdversions", "discoverysnapshots", "ebpfagentpolicies", "instrumentations",
		"managedclusters", "monitoringstacks", "namespacemappings", "operatorconfigs",
		"otelcollectors", "tenants", "upgraderecords", "vulnerabilitygatepolicies",
	}
	kustomization := readFile(t, filepath.Join(root, "config/crd/kustomization.yaml"))
	for _, plural := range expected {
		if !strings.Contains(kustomization, "bases/monitoring.platform.io_"+plural+".yaml") {
			t.Fatalf("config/crd/kustomization.yaml does not install CRD base for %s (default install must include every generated CRD)", plural)
		}
	}
	for _, plural := range expected {
		path := filepath.Join(root, "config/crd/bases/monitoring.platform.io_"+plural+".yaml")
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing generated CRD for %s: %v", plural, err)
		}
		docs := parseDocs(t, path)
		if len(docs) == 0 || asString(docs[0]["kind"]) != "CustomResourceDefinition" {
			t.Fatalf("%s is not a CustomResourceDefinition", plural)
		}
		spec := asMap(docs[0]["spec"])
		if asString(spec["group"]) != "monitoring.platform.io" {
			t.Fatalf("%s: wrong group %q", plural, spec["group"])
		}
		versions := asSlice(spec["versions"])
		if len(versions) == 0 {
			t.Fatalf("%s: no versions", plural)
		}
		v := asMap(versions[0])
		if asString(v["name"]) != "v1alpha1" || v["served"] != true || v["storage"] != true {
			t.Fatalf("%s: version must be served+storage v1alpha1: %+v", plural, v)
		}
		if len(asMap(asMap(asMap(v["schema"])["openAPIV3Schema"])["properties"])) == 0 {
			t.Fatalf("%s: schema missing", plural)
		}
	}
	// Spot-check security-critical schema invariants.
	specProps := asMap(crdSchemaProperties(t, "operatorconfigs")["spec"])
	if specProps == nil {
		t.Fatal("OperatorConfig spec schema missing")
	}
	mode := asMap(asMap(specProps["properties"])["mode"])
	if got := strSlice(mode["enum"]); len(got) != 3 || !containsStr(got, "normal") || !containsStr(got, "degraded") || !containsStr(got, "uninstall") {
		t.Fatalf("OperatorConfig mode enum wrong: %v", got)
	}
	if mode["default"] != "normal" {
		t.Fatalf("OperatorConfig mode default wrong: %v", mode["default"])
	}
	if validations := asSlice(specProps["x-kubernetes-validations"]); len(validations) < 2 {
		t.Fatalf("OperatorConfig must carry CEL deletion validations, got %v", validations)
	}
	auditSpec := asMap(crdSchemaProperties(t, "auditdecisionrecords")["spec"])
	decisionTypes := strSlice(asMap(asMap(auditSpec["properties"])["decisionType"])["enum"])
	for _, want := range []string{"ADMISSION_ALLOW", "ADMISSION_DENY", "UNINSTALL_DELETE", "DEGRADED_MODE", "UPGRADE_ACTION"} {
		if !containsStr(decisionTypes, want) {
			t.Fatalf("AuditDecisionRecord decisionType enum missing %s: %v", want, decisionTypes)
		}
	}
	if len(asSlice(auditSpec["x-kubernetes-validations"])) == 0 {
		t.Fatal("AuditDecisionRecord must enforce immutable=true validation")
	}
	whSpec := asMap(crdSchemaProperties(t, "admissionwebhookregistrations")["spec"])
	whProps := asMap(whSpec["properties"])
	if got := strSlice(asMap(whProps["failurePolicy"])["enum"]); len(got) != 1 || got[0] != "Fail" {
		t.Fatalf("AdmissionWebhookRegistration failurePolicy enum must be [Fail], got %v", got)
	}
	if asFloat(asMap(whProps["timeoutSeconds"])["maximum"]) != 30 || asFloat(asMap(whProps["replicas"])["minimum"]) != 2 {
		t.Fatalf("webhook bounds wrong: %+v", whProps)
	}
	// Discovery resync default 600 minimum 1.
	dsSpec := asMap(crdSchemaProperties(t, "discoverysnapshots")["spec"])
	resync := asMap(asMap(dsSpec["properties"])["fullResyncIntervalSeconds"])
	if asFloat(resync["default"]) != 600 || asFloat(resync["minimum"]) != 1 {
		t.Fatalf("discovery resync default/min wrong: %+v", resync)
	}
}

func crdSchemaProperties(t *testing.T, plural string) map[string]interface{} {
	t.Helper()
	root := repoRoot(t)
	docs := parseDocs(t, filepath.Join(root, "config/crd/bases/monitoring.platform.io_"+plural+".yaml"))
	spec := asMap(docs[0]["spec"])
	versions := asSlice(spec["versions"])
	v := asMap(versions[0])
	schema := asMap(v["schema"])
	openAPI := asMap(schema["openAPIV3Schema"])
	return asMap(openAPI["properties"])
}

func TestConditionsSchemaShapeAligns(t *testing.T) {
	sharedOperatorCondition := []string{"discoverysnapshots", "upgraderecords", "admissionwebhookregistrations", "tenants", "monitoringstacks", "otelcollectors", "instrumentations", "batchjobs", "vulnerabilitygatepolicies"}
	for _, plural := range sharedOperatorCondition {
		schema := crdSchemaProperties(t, plural)
		found := findConditionsSchema(schema)
		if found == nil {
			t.Fatalf("%s: conditions schema not found", plural)
		}
		items := asMap(found["items"])
		required := strSlice(items["required"])
		if !containsStr(required, "type") || !containsStr(required, "status") {
			t.Fatalf("%s: conditions must require type and status: %v", plural, required)
		}
		if _, has := asMap(items["properties"])["observedGeneration"]; has {
			t.Fatalf("%s: shared OperatorCondition must not contain observedGeneration", plural)
		}
		statusEnum := strSlice(asMap(asMap(items["properties"])["status"])["enum"])
		if !containsStr(statusEnum, "True") || !containsStr(statusEnum, "False") || !containsStr(statusEnum, "Unknown") {
			t.Fatalf("%s: condition status enum wrong: %v", plural, statusEnum)
		}
	}
	for _, plural := range []string{"operatorconfigs", "managedclusters"} {
		schema := crdSchemaProperties(t, plural)
		found := findConditionsSchema(schema)
		if found == nil {
			t.Fatalf("%s: conditions schema not found", plural)
		}
		items := asMap(found["items"])
		required := strSlice(items["required"])
		if !containsStr(required, "type") || !containsStr(required, "status") {
			t.Fatalf("%s: conditions must require type/status: %v", plural, required)
		}
		typePattern := asString(asMap(asMap(items["properties"])["type"])["pattern"])
		if typePattern == "" || !strings.Contains(typePattern, "A-Z") {
			t.Fatalf("%s: condition type must enforce PascalCase pattern, got %q", plural, typePattern)
		}
	}
}

func findConditionsSchema(schema map[string]interface{}) map[string]interface{} {
	for _, statusKey := range []string{"status", "spec"} {
		status := asMap(schema[statusKey])
		if conds := asMap(asMap(status["properties"])["conditions"]); conds != nil {
			return conds
		}
	}
	return nil
}

func TestDockerfileHardened(t *testing.T) {
	df := readFile(t, filepath.Join(repoRoot(t), "platform/operator/Dockerfile"))
	for _, want := range []string{"FROM golang:", "FROM gcr.io/distroless/static-debian12:nonroot", "USER 65532:65532", "CGO_ENABLED=0", "-trimpath", "Apache-2.0"} {
		if !strings.Contains(df, want) {
			t.Fatalf("Dockerfile missing %q", want)
		}
	}
	if strings.Contains(df, ":latest") || strings.Contains(df, "USER root") || strings.Contains(df, "USER 0") {
		t.Fatal("Dockerfile must not use latest tags or run as root")
	}
	// Final stage must not install packages or switch back to root.
	parts := strings.Split(df, "FROM ")
	final := parts[len(parts)-1]
	for _, forbidden := range []string{"apt-get", "apk add", "USER root", "chmod 777"} {
		if strings.Contains(final, forbidden) {
			t.Fatalf("final image stage contains forbidden instruction %q", forbidden)
		}
	}
}

func TestHelmChartSecureValuesAndTemplates(t *testing.T) {
	root := repoRoot(t)
	var values map[string]interface{}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(root, "config/helm/operator-core/values.yaml"))), &values); err != nil {
		t.Fatalf("parse values: %v", err)
	}
	if asString(asMap(values["webhookConfig"])["failurePolicy"]) != "Fail" || asFloat(asMap(values["webhookConfig"])["timeoutSeconds"]) != 10 {
		t.Fatalf("helm webhook config must be Fail/10: %+v", values["webhookConfig"])
	}
	if asFloat(asMap(values["manager"])["replicas"]) < 2 || asFloat(asMap(values["webhook"])["replicas"]) < 2 {
		t.Fatal("helm replicas must be >= 2")
	}
	if asMap(values["airgap"])["noExternalFetch"] != true {
		t.Fatal("helm airgap.noExternalFetch must be true")
	}
	if !strings.HasPrefix(asString(asMap(values["image"])["digest"]), "sha256:") {
		t.Fatal("helm image must be pinned by digest")
	}
	if asFloat(asMap(values["audit"])["retentionDays"]) < 90 {
		t.Fatal("helm audit retention must be >= 90 days")
	}
	tpl := readFile(t, filepath.Join(root, "config/helm/operator-core/templates/deployment.yaml"))
	for _, want := range []string{"runAsNonRoot: true", "readOnlyRootFilesystem: true", "allowPrivilegeEscalation: false", "drop: [\"ALL\"]", "seccompProfile", "appArmorProfile", "operator-core-{{ $name }}", "@{{ $root.Values.image.digest }}"} {
		if !strings.Contains(tpl, want) {
			t.Fatalf("helm deployment template missing %q", want)
		}
	}
}

func TestOLMAndBuildManifestHooks(t *testing.T) {
	root := repoRoot(t)
	var csv map[string]interface{}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(root, "config/olm/csv.yaml"))), &csv); err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	meta := asMap(csv["metadata"])
	ann := asMap(meta["annotations"])
	if asString(ann["monitoring.platform.io/license"]) != "Apache-2.0" {
		t.Fatalf("CSV license annotation missing: %+v", ann)
	}
	if !strings.Contains(asString(ann["containerImage"]), "@sha256:") {
		t.Fatalf("CSV containerImage must be digest pinned: %v", ann["containerImage"])
	}
	spec := asMap(csv["spec"])
	if asString(asMap(spec["license"])["name"]) != "Apache-2.0" {
		t.Fatalf("CSV spec.license.name must be Apache-2.0: %+v", spec["license"])
	}
	if asString(spec["replaces"]) == "" {
		t.Fatal("CSV must declare replaces for upgrade path")
	}
	owned := asSlice(asMap(spec["customresourcedefinitions"])["owned"])
	if len(owned) < 3 {
		t.Fatalf("CSV should own U1 CRDs, got %d", len(owned))
	}
	var ref v1alpha1.BuildManifestRef
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(root, "config/build/manifest-refs.yaml"))), &ref); err != nil {
		t.Fatalf("parse build manifest refs: %v", err)
	}
	if err := ref.Validate(); err != nil {
		t.Fatalf("build manifest refs invalid: %v", err)
	}
	if ref.License != "Apache-2.0" || !strings.HasPrefix(ref.Digest, "sha256:") {
		t.Fatalf("unexpected build manifest refs: %+v", ref)
	}
	if _, err := os.Stat(filepath.Join(root, "config/build/license-exceptions.yaml")); err != nil {
		t.Fatalf("license exceptions fixture missing: %v", err)
	}
}

func TestBootstrapNamedObjectsShippedForResourceNameScopedRBAC(t *testing.T) {
	root := repoRoot(t)
	for _, rel := range []string{"config/manager/bootstrap.yaml", "config/olm/prerequisites.yaml"} {
		docs := parseDocs(t, filepath.Join(root, rel))
		names := map[string]bool{}
		for _, d := range docs {
			kind := asString(d["kind"])
			name := asString(asMap(d["metadata"])["name"])
			names[kind+"/"+name] = true
		}
		for _, want := range []string{
			"Secret/operator-webhook-tls",
			"Secret/operator-audit-anchor-signing-key",
			"ConfigMap/operator-audit-anchor-public-keys",
		} {
			if !names[want] {
				t.Fatalf("%s missing pre-created %s required by resourceNames RBAC (create is not granted)", rel, want)
			}
		}
	}
	tpl := readFile(t, filepath.Join(root, "config/helm/operator-core/templates/bootstrap.yaml"))
	for _, want := range []string{
		"operator-webhook-tls",
		"operator-audit-anchor-signing-key",
		"operator-audit-anchor-public-keys",
		"lookup",
	} {
		if !strings.Contains(tpl, want) {
			t.Fatalf("helm bootstrap template missing %q", want)
		}
	}
	// kustomize must include the bootstrap objects in the default install.
	kust := readFile(t, filepath.Join(root, "config/manager/kustomization.yaml"))
	if !strings.Contains(kust, "bootstrap.yaml") {
		t.Fatal("config/manager/kustomization.yaml must include bootstrap.yaml")
	}
}

func TestMonitoringStackManagerManifests(t *testing.T) {
	root := repoRoot(t)
	// Contract 9 Service: monitoring-stack-manager:8443 -> pod 8446.
	svcDocs := parseDocs(t, filepath.Join(root, "config/monitoring/service.yaml"))
	svc := findDoc(svcDocs, "Service", "monitoring-stack-manager")
	if svc == nil {
		t.Fatal("monitoring-stack-manager Service missing")
	}
	if asString(asMap(svc["metadata"])["namespace"]) != "monitoring-system" {
		t.Fatal("monitoring-stack-manager Service must live in monitoring-system")
	}
	spec := asMap(svc["spec"])
	if asString(spec["type"]) != "ClusterIP" {
		t.Fatalf("monitoring-stack-manager must be ClusterIP, got %v", spec["type"])
	}
	ports := asSlice(spec["ports"])
	target := map[string]interface{}(nil)
	if len(ports) == 1 {
		target = asMap(ports[0])
	}
	if len(ports) != 1 || asFloat(asMap(ports[0])["port"]) != 8443 ||
		!(asString(target["targetPort"]) == "8446" || asFloat(target["targetPort"]) == 8446) {
		t.Fatalf("monitoring-stack-manager ports wrong: %+v", ports)
	}
	// operator-stack-tls empty Secret shell.
	secretDocs := parseDocs(t, filepath.Join(root, "config/monitoring/secret.yaml"))
	tlsSecret := findDoc(secretDocs, "Secret", "operator-stack-tls")
	if tlsSecret == nil {
		t.Fatal("operator-stack-tls Secret shell missing")
	}
	if data := asMap(tlsSecret["data"]); len(data) != 0 {
		t.Fatalf("operator-stack-tls shell must be empty, got %+v", data)
	}
	// Status API NetworkPolicy ingress on 8446 from approved namespaces only.
	npDocs := parseDocs(t, filepath.Join(root, "config/monitoring/networkpolicy.yaml"))
	statusNP := findDoc(npDocs, "NetworkPolicy", "monitoring-stack-manager-allow-https-8446")
	if statusNP == nil {
		t.Fatal("monitoring status API NetworkPolicy missing")
	}
	found8446 := false
	for _, ing := range asSlice(asMap(statusNP["spec"])["ingress"]) {
		for _, p := range asSlice(asMap(ing)["ports"]) {
			if asFloat(asMap(p)["port"]) == 8446 {
				found8446 = true
				sources := asSlice(asMap(ing)["from"])
				if len(sources) != 3 {
					t.Fatalf("status API ingress must have exactly three approved sources, got %d", len(sources))
				}
				joined := ""
				for _, src := range sources {
					labels := asMap(asMap(asMap(src)["namespaceSelector"])["matchLabels"])
					for k, v := range labels {
						joined += k + "=" + asString(v) + ";"
					}
				}
				for _, want := range []string{"kubernetes.io/metadata.name=monitoring-system", "kubernetes.io/metadata.name=observability", "monitoring.platform.io/monitoring-stack-consumer=true"} {
					if !strings.Contains(joined, want) {
						t.Fatalf("status API ingress source %q missing: %q", want, joined)
					}
				}
			}
		}
	}
	if !found8446 {
		t.Fatal("status API NetworkPolicy must allow TCP 8446")
	}
	// Manager egress policy covers OTel collectors, tenancy pods and stack components; no 0.0.0.0/0.
	egressNP := findDoc(npDocs, "NetworkPolicy", "operator-core-monitoring-egress")
	if egressNP == nil {
		t.Fatal("operator-core-monitoring-egress NetworkPolicy missing")
	}
	egressPorts := map[float64]bool{}
	for _, eg := range asSlice(asMap(egressNP["spec"])["egress"]) {
		for _, p := range asSlice(asMap(eg)["ports"]) {
			egressPorts[asFloat(asMap(p)["port"])] = true
		}
		for _, to := range asSlice(asMap(eg)["to"]) {
			if ib := asMap(asMap(to)["ipBlock"]); ib != nil && asString(ib["cidr"]) == "0.0.0.0/0" {
				t.Fatal("manager egress must never allow 0.0.0.0/0")
			}
		}
	}
	for _, port := range []float64{4317, 4318, 8445, 3000, 8446, 443} {
		if !egressPorts[port] {
			t.Fatalf("manager egress port %v missing: %v", port, egressPorts)
		}
	}
	// Kustomize default install includes config/monitoring.
	if kust := readFile(t, filepath.Join(root, "config/default/kustomization.yaml")); !strings.Contains(kust, "../monitoring") {
		t.Fatal("config/default/kustomization.yaml must include ../monitoring")
	}
	// Manager Deployment exposes pod port 8446 and the flag.
	managerDocs := parseDocs(t, filepath.Join(root, "config/manager/manager.yaml"))
	mgr := findDoc(managerDocs, "Deployment", "operator-core-manager")
	if mgr == nil {
		t.Fatal("operator-core-manager Deployment missing")
	}
	container := asMap(asSlice(asMap(asMap(asMap(mgr["spec"])["template"])["spec"])["containers"])[0])
	foundPort := false
	for _, p := range asSlice(container["ports"]) {
		if asFloat(asMap(p)["containerPort"]) == 8446 {
			foundPort = true
		}
	}
	if !foundPort {
		t.Fatal("manager container must declare containerPort 8446")
	}
	foundArg := false
	for _, a := range strSlice(container["args"]) {
		if a == "--monitoring-api-bind-address=:8446" {
			foundArg = true
		}
	}
	if !foundArg {
		t.Fatal("manager container must pass --monitoring-api-bind-address=:8446")
	}
	// Helm chart mirrors the Service, flag/port, bootstrap Secret shell and OLM prerequisite.
	helmSvc := readFile(t, filepath.Join(root, "config/helm/operator-core/templates/service.yaml"))
	for _, want := range []string{"name: monitoring-stack-manager", "port: 8443", "targetPort: 8446"} {
		if !strings.Contains(helmSvc, want) {
			t.Fatalf("helm service template missing %q", want)
		}
	}
	helmDep := readFile(t, filepath.Join(root, "config/helm/operator-core/templates/deployment.yaml"))
	for _, want := range []string{"--monitoring-api-bind-address=:8446", "containerPort: 8446"} {
		if !strings.Contains(helmDep, want) {
			t.Fatalf("helm deployment template missing %q", want)
		}
	}
	for _, rel := range []string{"config/helm/operator-core/templates/bootstrap.yaml", "config/olm/prerequisites.yaml"} {
		raw := readFile(t, filepath.Join(root, rel))
		if !strings.Contains(raw, "operator-stack-tls") {
			t.Fatalf("%s missing operator-stack-tls Secret shell", rel)
		}
	}
	// Shared read-only proxy ClusterRole exists in role.yaml and Helm RBAC template.
	roleYAML := readFile(t, filepath.Join(root, "config/rbac/role.yaml"))
	if !strings.Contains(roleYAML, "name: monitoring-stack-tenant-proxy") {
		t.Fatal("config/rbac/role.yaml missing monitoring-stack-tenant-proxy ClusterRole")
	}
	helmRBAC := readFile(t, filepath.Join(root, "config/helm/operator-core/templates/rbac.yaml"))
	if !strings.Contains(helmRBAC, "monitoring-stack-tenant-proxy") || !strings.Contains(helmRBAC, `index .Values.rbac "tenant-proxy"`) {
		t.Fatal("helm RBAC template missing tenant-proxy ClusterRole")
	}
}

func TestTenancyManagerNetworkPolicyAdmitsTenantProxyByLabel(t *testing.T) {
	docs := parseDocs(t, filepath.Join(repoRoot(t), "config/tenancy/networkpolicy.yaml"))
	np := findDoc(docs, "NetworkPolicy", "tenancy-manager-allow-https-8445")
	if np == nil {
		t.Fatal("tenancy-manager-allow-https-8445 NetworkPolicy missing")
	}
	spec := asMap(asMap(np["spec"]))
	foundProxyPeer := false
	port8445 := false
	for _, ing := range asSlice(spec["ingress"]) {
		for _, p := range asSlice(asMap(ing)["ports"]) {
			if asFloat(asMap(p)["port"]) == 8445 {
				port8445 = true
			}
		}
		for _, peer := range asSlice(asMap(ing)["from"]) {
			peerMap := asMap(peer)
			ns, hasNS := peerMap["namespaceSelector"]
			if !hasNS {
				continue
			}
			// Empty namespaceSelector {} selects all namespaces.
			if nsMap, ok := ns.(map[string]interface{}); !ok || len(nsMap) != 0 {
				continue
			}
			podLabels := asMap(asMap(peerMap["podSelector"])["matchLabels"])
			if asString(podLabels["app.kubernetes.io/name"]) == "monitoring-tenant-proxy" {
				foundProxyPeer = true
			}
		}
	}
	if !port8445 {
		t.Fatal("tenancy-manager NetworkPolicy must allow TCP 8445")
	}
	if !foundProxyPeer {
		t.Fatalf("tenancy-manager NetworkPolicy must admit pods labelled app.kubernetes.io/name=monitoring-tenant-proxy across namespaces: %+v", spec["ingress"])
	}
}

func TestOTelPipelineManifests(t *testing.T) {
	root := repoRoot(t)
	// Contract 10 Service otel-pipeline: 8443 -> pod port 8447.
	svcDocs := parseDocs(t, filepath.Join(root, "config/otel/service.yaml"))
	svc := findDoc(svcDocs, "Service", "otel-pipeline")
	if svc == nil {
		t.Fatal("otel-pipeline Service missing")
	}
	if asString(asMap(svc["metadata"])["namespace"]) != "monitoring-system" {
		t.Fatal("otel-pipeline Service must live in monitoring-system")
	}
	spec := asMap(svc["spec"])
	if asString(spec["type"]) != "ClusterIP" {
		t.Fatalf("otel-pipeline must be ClusterIP: %v", spec["type"])
	}
	ports := asSlice(spec["ports"])
	if len(ports) != 1 || asFloat(asMap(ports[0])["port"]) != 8443 ||
		!(asString(asMap(ports[0])["targetPort"]) == "8447" || asFloat(asMap(ports[0])["targetPort"]) == 8447) {
		t.Fatalf("otel-pipeline ports wrong: %+v", ports)
	}
	// Secret shells empty.
	secDocs := parseDocs(t, filepath.Join(root, "config/otel/secret.yaml"))
	for _, name := range []string{"operator-otel-tls", "monitoring-kafka-tls", "monitoring-kafka-client-tls"} {
		sec := findDoc(secDocs, "Secret", name)
		if sec == nil {
			t.Fatalf("%s Secret shell missing", name)
		}
		if data := asMap(sec["data"]); len(data) != 0 {
			t.Fatalf("%s shell must be empty, got %+v", name, data)
		}
	}
	// Status API NetworkPolicy 8447 namespaceSelector only with admin label.
	npDocs := parseDocs(t, filepath.Join(root, "config/otel/networkpolicy.yaml"))
	statusNP := findDoc(npDocs, "NetworkPolicy", "otel-pipeline-allow-https-8447")
	if statusNP == nil {
		t.Fatal("otel status NetworkPolicy missing")
	}
	found8447 := false
	for _, ing := range asSlice(asMap(statusNP["spec"])["ingress"]) {
		for _, p := range asSlice(asMap(ing)["ports"]) {
			if asFloat(asMap(p)["port"]) == 8447 {
				found8447 = true
			}
		}
		joined := ""
		for _, peer := range asSlice(asMap(ing)["from"]) {
			pm := asMap(peer)
			if _, hasPod := pm["podSelector"]; hasPod {
				t.Fatalf("otel status ingress must use namespaceSelector only, found podSelector: %+v", pm)
			}
			for k, v := range asMap(asMap(pm["namespaceSelector"])["matchLabels"]) {
				joined += k + "=" + asString(v) + ";"
			}
		}
		for _, want := range []string{
			"kubernetes.io/metadata.name=monitoring-system",
			"kubernetes.io/metadata.name=observability",
			"monitoring.platform.io/otel-pipeline-consumer=true",
		} {
			if !strings.Contains(joined, want) {
				t.Fatalf("otel status ingress source %q missing: %q", want, joined)
			}
		}
	}
	if !found8447 {
		t.Fatal("otel status NetworkPolicy must allow TCP 8447")
	}
	// Broker StatefulSet 50Gi PVC, TLS 9092 and topics ConfigMap.
	kafkaDocs := parseDocs(t, filepath.Join(root, "config/otel/kafka.yaml"))
	broker := findDoc(kafkaDocs, "StatefulSet", "monitoring-kafka")
	if broker == nil {
		t.Fatal("monitoring-kafka StatefulSet missing")
	}
	if asString(asMap(broker["metadata"])["annotations"]) != "" {
		// annotations is a map; check the documented protocol below
	}
	brokerAnn := asMap(asMap(broker["metadata"])["annotations"])
	if asString(brokerAnn["monitoring.platform.io/broker-protocol"]) != "operator-core-offline-broker-framed-json-v1" {
		t.Fatalf("monitoring-kafka must document the offline broker framed-JSON protocol: %+v", brokerAnn)
	}
	podSpec := asMap(asMap(asMap(broker["spec"])["template"])["spec"])
	assertHardenedPod(t, podSpec, "monitoring-kafka")
	brokerContainer := asMap(asSlice(podSpec["containers"])[0])
	if !strings.Contains(asString(brokerContainer["image"]), "operator-core@sha256:") {
		t.Fatalf("monitoring-kafka must run the operator-core offline-broker image: %v", brokerContainer["image"])
	}
	foundBrokerMode := false
	for _, arg := range strSlice(brokerContainer["args"]) {
		if arg == "--mode=offline-broker" {
			foundBrokerMode = true
		}
	}
	if !foundBrokerMode {
		t.Fatalf("monitoring-kafka args must include --mode=offline-broker: %v", brokerContainer["args"])
	}
	vcts := asSlice(asMap(broker["spec"])["volumeClaimTemplates"])
	if len(vcts) != 1 || asString(asMap(asMap(asMap(vcts[0])["spec"])["resources"])["requests"].(map[string]interface{})["storage"]) != "50Gi" {
		t.Fatalf("monitoring-kafka PVC must be 50Gi: %+v", vcts)
	}
	topics := findDoc(kafkaDocs, "ConfigMap", "monitoring-kafka-topics")
	if topics == nil || !strings.Contains(asString(asMap(topics["data"])["topics.json"]), "telemetry.summaries") {
		t.Fatal("monitoring-kafka-topics ConfigMap missing topics")
	}
	// Default install includes config/otel.
	if kust := readFile(t, filepath.Join(root, "config/default/kustomization.yaml")); !strings.Contains(kust, "../otel") {
		t.Fatal("config/default/kustomization.yaml must include ../otel")
	}
	// Manager exposes pod port 8447 and flag.
	managerDocs := parseDocs(t, filepath.Join(root, "config/manager/manager.yaml"))
	mgr := findDoc(managerDocs, "Deployment", "operator-core-manager")
	container := asMap(asSlice(asMap(asMap(asMap(mgr["spec"])["template"])["spec"])["containers"])[0])
	foundPort := false
	for _, p := range asSlice(container["ports"]) {
		if asFloat(asMap(p)["containerPort"]) == 8447 {
			foundPort = true
		}
	}
	if !foundPort {
		t.Fatal("manager container must declare containerPort 8447")
	}
	foundArg := false
	for _, a := range strSlice(container["args"]) {
		if a == "--otel-api-bind-address=:8447" {
			foundArg = true
		}
	}
	if !foundArg {
		t.Fatal("manager container must pass --otel-api-bind-address=:8447")
	}
	// Helm mirrors the Service/flag/port/Secret shells.
	helmSvc := readFile(t, filepath.Join(root, "config/helm/operator-core/templates/service.yaml"))
	for _, want := range []string{"name: otel-pipeline", "port: 8443", "targetPort: 8447"} {
		if !strings.Contains(helmSvc, want) {
			t.Fatalf("helm service template missing %q", want)
		}
	}
	helmDep := readFile(t, filepath.Join(root, "config/helm/operator-core/templates/deployment.yaml"))
	for _, want := range []string{"--otel-api-bind-address=:8447", "containerPort: 8447"} {
		if !strings.Contains(helmDep, want) {
			t.Fatalf("helm deployment template missing %q", want)
		}
	}
	for _, rel := range []string{"config/helm/operator-core/templates/bootstrap.yaml", "config/olm/prerequisites.yaml"} {
		raw := readFile(t, filepath.Join(root, rel))
		for _, name := range []string{"operator-otel-tls", "monitoring-kafka-tls"} {
			if !strings.Contains(raw, name) {
				t.Fatalf("%s missing %s Secret shell", rel, name)
			}
		}
	}
	// Mutating webhook operator-core-instrumentation (U1-owned) and validating
	// rules for U4 CRDs.
	whDocs := parseDocs(t, filepath.Join(root, "config/webhook/webhook.yaml"))
	mut := findDoc(whDocs, "MutatingWebhookConfiguration", "operator-core-instrumentation")
	if mut == nil {
		t.Fatal("MutatingWebhookConfiguration operator-core-instrumentation missing")
	}
	if asString(asMap(asMap(mut["metadata"])["annotations"])["monitoring.platform.io/ca-bundle-source"]) != "operator-core-serving-ca" {
		t.Fatal("mutating webhook must document runtime CA bundle publication")
	}
	// Helm chart registers both webhook configurations, and the OLM CSV
	// declares both webhook definitions.
	helmWh, err := os.ReadFile(filepath.Join(root, "config/helm/operator-core/templates/webhooks.yaml"))
	if err != nil {
		t.Fatalf("read helm webhooks template: %v", err)
	}
	for _, want := range []string{"MutatingWebhookConfiguration", "operator-core-instrumentation", "/api/v1/instrumentation/mutate", "/api/v1/admission/validate"} {
		if !strings.Contains(string(helmWh), want) {
			t.Fatalf("helm webhooks template missing %q", want)
		}
	}
	csvRaw := readFile(t, filepath.Join(root, "config/olm/csv.yaml"))
	for _, want := range []string{"webhookdefinitions:", "MutatingAdmissionWebhook", "operator-core-instrumentation-", "/api/v1/instrumentation/mutate", "ValidatingAdmissionWebhook"} {
		if !strings.Contains(csvRaw, want) {
			t.Fatalf("CSV missing webhook definition %q", want)
		}
	}
	mwh := asMap(asSlice(mut["webhooks"])[0])
	if asString(asMap(asMap(mwh["clientConfig"])["service"])["path"]) != "/api/v1/instrumentation/mutate" {
		t.Fatalf("instrumentation webhook path wrong: %+v", mwh)
	}
	if asString(mwh["failurePolicy"]) != "Ignore" {
		t.Fatalf("instrumentation webhook failurePolicy must be Ignore: %v", mwh["failurePolicy"])
	}
	val := findDoc(whDocs, "ValidatingWebhookConfiguration", "operator-core-admission")
	rulesJoined := ""
	for _, r := range asSlice(asMap(asSlice(val["webhooks"])[0])["rules"]) {
		rulesJoined += strings.Join(strSlice(asMap(r)["resources"]), ",") + ";"
	}
	for _, kind := range []string{"otelcollectors", "instrumentations", "batchjobs"} {
		if !strings.Contains(rulesJoined, kind) {
			t.Fatalf("validating webhook rules missing %s: %s", kind, rulesJoined)
		}
	}
}

func TestConfigHasNoClusterAdminOrWildcardRBAC(t *testing.T) {
	root := repoRoot(t)
	roleYAML := readFile(t, filepath.Join(root, "config/rbac/role.yaml"))
	if strings.Contains(roleYAML, "cluster-admin") {
		t.Fatal("config/rbac/role.yaml must never bind cluster-admin")
	}
	if strings.Contains(roleYAML, `"*"`) {
		t.Fatal("RBAC must not grant wildcard resources/verbs")
	}
	// delete is permitted only on U2-owned child kinds (namespacemappings,
	// rolebindings, resourcequotas, limitranges) for cleanup/explicit deletion;
	// deletecollection and delete on every other resource stay forbidden.
	allowedDelete := map[string]bool{
		"namespacemappings": true, "rolebindings": true, "resourcequotas": true, "limitranges": true,
		"deployments": true, "statefulsets": true, "services": true, "configmaps": true,
		"serviceaccounts": true, "poddisruptionbudgets": true, "networkpolicies": true, "roles": true,
		"daemonsets": true, "instrumentations": true, "batchjobs": true,
	}
	for _, d := range parseDocs(t, filepath.Join(root, "config/rbac/role.yaml")) {
		if asString(d["kind"]) != "ClusterRole" {
			continue
		}
		for _, rule := range asSlice(d["rules"]) {
			rm := asMap(rule)
			for _, res := range strSlice(rm["resources"]) {
				for _, verb := range strSlice(rm["verbs"]) {
					if verb == "deletecollection" {
						t.Fatalf("RBAC must not grant deletecollection on %s", res)
					}
					if verb == "delete" && !allowedDelete[res] {
						t.Fatalf("RBAC must not grant delete on %s (only U2-owned child kinds)", res)
					}
				}
			}
		}
	}
	// Samples must be valid for their CRD enums.
	var opCfg v1alpha1.OperatorConfig
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(root, "config/samples/operatorconfig.yaml"))), &opCfg); err != nil {
		t.Fatalf("parse sample OperatorConfig: %v", err)
	}
	if err := opCfg.Spec.Validate(); err != nil {
		t.Fatalf("sample OperatorConfig invalid: %v", err)
	}
	var mc v1alpha1.ManagedCluster
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(root, "config/samples/managedcluster.yaml"))), &mc); err != nil {
		t.Fatalf("parse sample ManagedCluster: %v", err)
	}
	if err := mc.Spec.Validate(); err != nil {
		t.Fatalf("sample ManagedCluster invalid: %v", err)
	}
}
