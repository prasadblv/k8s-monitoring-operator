package monitoring

import (
	"context"
	"errors"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func findStatefulSet(rendered *RenderedStack, component string) *appsv1.StatefulSet {
	for _, sts := range rendered.StatefulSets {
		if sts.Labels[LabelComponent] == component {
			return sts
		}
	}
	return nil
}

func findDeployment(rendered *RenderedStack, component string) *appsv1.Deployment {
	for _, d := range rendered.Deployments {
		if d.Labels[LabelComponent] == component {
			return d
		}
	}
	return nil
}

func findService(rendered *RenderedStack, name string) *corev1.Service {
	for _, s := range rendered.Services {
		if s.Name == name {
			return s
		}
	}
	return nil
}

func findNetworkPolicy(rendered *RenderedStack, name string) *networkingv1.NetworkPolicy {
	for _, np := range rendered.NetworkPolicies {
		if np.Name == name {
			return np
		}
	}
	return nil
}

func findConfigMap(rendered *RenderedStack, name string) *corev1.ConfigMap {
	for _, cm := range rendered.ConfigMaps {
		if cm.Name == name {
			return cm
		}
	}
	return nil
}

func TestRenderManagedHardenedStack(t *testing.T) {
	settings := DefaultOperatorSettings()
	settings.OperatorNamespace = "monitoring-system"
	settings.StorageClassName = "fast-ssd"
	renderer := NewStackRenderer(settings)
	renderer.TenancyCAPEM = []byte("TENANCY-CA-PEM")
	stack := managedStack("stack-a", "tenant-a")
	stack.Spec.Prometheus = &v1alpha1.PrometheusComponent{RetentionDays: testInt32(7)}
	rendered, err := renderer.Render(context.Background(), stack)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if rendered.Mode != "managed" || len(rendered.StatefulSets) != 5 {
		t.Fatalf("expected 5 managed statefulsets, got %d (mode %s)", len(rendered.StatefulSets), rendered.Mode)
	}
	for _, comp := range []string{ComponentGrafana, ComponentPrometheus, ComponentLoki, ComponentTempo, ComponentAlertmanager} {
		sts := findStatefulSet(rendered, comp)
		if sts == nil {
			t.Fatalf("statefulset for %s missing", comp)
		}
		if sts.Name != ComponentServiceName("stack-a", comp) || sts.Namespace != "tenant-a" {
			t.Fatalf("statefulset naming wrong: %s/%s", sts.Namespace, sts.Name)
		}
		if sts.Labels[LabelManagedBy] != ManagedByValue || sts.Labels[LabelStack] != "stack-a" {
			t.Fatalf("statefulset ownership labels missing: %+v", sts.Labels)
		}
		if len(sts.OwnerReferences) == 0 || sts.OwnerReferences[0].Kind != "MonitoringStack" {
			t.Fatalf("statefulset owner refs missing: %+v", sts.OwnerReferences)
		}
		if sts.Spec.Replicas == nil || *sts.Spec.Replicas < 2 {
			t.Fatalf("%s replicas must be >=2", comp)
		}
		if sts.Spec.ServiceName != sts.Name {
			t.Fatalf("%s serviceName mismatch", comp)
		}
		if len(sts.Spec.VolumeClaimTemplates) != 1 {
			t.Fatalf("%s must declare a volumeClaimTemplate", comp)
		}
		pvc := sts.Spec.VolumeClaimTemplates[0]
		if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != "fast-ssd" {
			t.Fatalf("%s storageClassName not applied: %+v", comp, pvc.Spec.StorageClassName)
		}
		if pvc.Spec.Resources.Requests.Storage().Sign() <= 0 {
			t.Fatalf("%s storage request missing", comp)
		}
		// Hardening.
		podSpec := sts.Spec.Template.Spec
		if podSpec.SecurityContext == nil || podSpec.SecurityContext.RunAsNonRoot == nil || !*podSpec.SecurityContext.RunAsNonRoot {
			t.Fatalf("%s pod runAsNonRoot missing", comp)
		}
		if podSpec.SecurityContext.SeccompProfile == nil || podSpec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
			t.Fatalf("%s pod seccomp profile missing", comp)
		}
		if podSpec.AutomountServiceAccountToken == nil || *podSpec.AutomountServiceAccountToken {
			t.Fatalf("%s component SA token must not automount", comp)
		}
		c := podSpec.Containers[0]
		if !strings.Contains(c.Image, "@sha256:") || strings.Contains(c.Image, ":latest") {
			t.Fatalf("%s image must be digest pinned: %q", comp, c.Image)
		}
		if c.SecurityContext == nil || c.SecurityContext.ReadOnlyRootFilesystem == nil || !*c.SecurityContext.ReadOnlyRootFilesystem ||
			c.SecurityContext.AllowPrivilegeEscalation == nil || *c.SecurityContext.AllowPrivilegeEscalation ||
			c.SecurityContext.RunAsNonRoot == nil || !*c.SecurityContext.RunAsNonRoot ||
			c.SecurityContext.Capabilities == nil || len(c.SecurityContext.Capabilities.Drop) != 1 || c.SecurityContext.Capabilities.Drop[0] != "ALL" {
			t.Fatalf("%s container hardening wrong: %+v", comp, c.SecurityContext)
		}
		if c.LivenessProbe == nil || c.ReadinessProbe == nil {
			t.Fatalf("%s probes missing", comp)
		}
		if len(c.Resources.Requests) == 0 || len(c.Resources.Limits) == 0 {
			t.Fatalf("%s requests/limits missing", comp)
		}
		if sts.Spec.Template.Spec.Affinity == nil || sts.Spec.Template.Spec.Affinity.PodAntiAffinity == nil {
			t.Fatalf("%s anti-affinity missing", comp)
		}
		// Every statefulset mounts its own TLS Secret.
		foundTLS := false
		for _, v := range podSpec.Volumes {
			if v.Secret != nil && v.Secret.SecretName == ComponentTLSSecretName("stack-a", comp) {
				foundTLS = true
			}
		}
		if !foundTLS {
			t.Fatalf("%s TLS secret volume missing", comp)
		}
		// PDB present.
		foundPDB := false
		for _, pdb := range rendered.PodDisruptionBudgets {
			if pdb.Name == sts.Name {
				foundPDB = true
			}
		}
		if !foundPDB {
			t.Fatalf("%s PDB missing", comp)
		}
	}
	// Grafana separate AGPL workload: admin password from Secret file, no
	// K8s RBAC binding, dedicated SA with automount false.
	grafana := findStatefulSet(rendered, ComponentGrafana)
	if grafana == nil {
		t.Fatal("grafana statefulset missing")
	}
	envFound := false
	for _, e := range grafana.Spec.Template.Spec.Containers[0].Env {
		if e.Name == "GF_SECURITY_ADMIN_PASSWORD__FILE" && e.Value == "/etc/grafana-admin/admin-password" {
			envFound = true
		}
	}
	if !envFound {
		t.Fatal("Grafana admin password file env missing")
	}
	if findStatefulSet(rendered, "alertmanager") == nil {
		t.Fatal("alertmanager statefulset missing")
	}
	// Prometheus retention arg and proportional storage (7 days -> 59Gi).
	prom := findStatefulSet(rendered, ComponentPrometheus)
	argsJoined := strings.Join(prom.Spec.Template.Spec.Containers[0].Args, " ")
	if !strings.Contains(argsJoined, "--storage.tsdb.retention.time=7d") {
		t.Fatalf("prometheus retention arg missing: %q", argsJoined)
	}
	if !strings.Contains(argsJoined, "--web.enable-lifecycle") {
		t.Fatalf("prometheus reload lifecycle endpoint not enabled: %q", argsJoined)
	}
	amArgs := strings.Join(findStatefulSet(rendered, ComponentAlertmanager).Spec.Template.Spec.Containers[0].Args, " ")
	if !strings.Contains(amArgs, "--web.enable-lifecycle") {
		t.Fatalf("alertmanager reload lifecycle endpoint not enabled: %q", amArgs)
	}
	if got := prom.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests.Storage().String(); got != "59Gi" {
		t.Fatalf("prometheus 7-day storage = %s, want 59Gi", got)
	}
	if prom.Spec.Template.Spec.Containers[0].Ports[0].ContainerPort != PortBackendTLS {
		t.Fatalf("prometheus port = %d", prom.Spec.Template.Spec.Containers[0].Ports[0].ContainerPort)
	}
	// Services and endpoint publication.
	for _, comp := range []string{ComponentGrafana, ComponentPrometheus, ComponentLoki, ComponentTempo, ComponentAlertmanager} {
		svc := findService(rendered, ComponentServiceName("stack-a", comp))
		if svc == nil {
			t.Fatalf("service for %s missing", comp)
		}
		if svc.Spec.Type != corev1.ServiceTypeClusterIP {
			t.Fatalf("service %s must be ClusterIP", comp)
		}
	}
	for _, comp := range []string{ComponentGrafana, ComponentPrometheus, ComponentLoki, ComponentTempo} {
		if !strings.HasPrefix(rendered.Endpoints[comp], "https://monitoring-stack-stack-a-"+comp+".tenant-a.svc.cluster.local") {
			t.Fatalf("endpoint for %s wrong: %q", comp, rendered.Endpoints[comp])
		}
	}
	// Proxy deployment and service.
	proxy := findDeployment(rendered, ComponentTenantProxy)
	if proxy == nil {
		t.Fatal("tenant proxy deployment missing")
	}
	if proxy.Labels["app.kubernetes.io/name"] != "monitoring-tenant-proxy" ||
		proxy.Spec.Template.Labels["app.kubernetes.io/name"] != "monitoring-tenant-proxy" {
		t.Fatalf("proxy pods must carry app.kubernetes.io/name=monitoring-tenant-proxy for tenancy-manager NetworkPolicy admission: %+v", proxy.Labels)
	}
	if proxy.Spec.Replicas == nil || *proxy.Spec.Replicas != 2 {
		t.Fatalf("proxy replicas = %v", proxy.Spec.Replicas)
	}
	if proxy.Spec.Template.Spec.AutomountServiceAccountToken == nil || !*proxy.Spec.Template.Spec.AutomountServiceAccountToken {
		t.Fatal("proxy service account token must automount for Kubernetes API reads")
	}
	proxyArgs := strings.Join(proxy.Spec.Template.Spec.Containers[0].Args, " ")
	for _, want := range []string{"--mode=tenant-query-proxy", "--proxy-listen-address=:8447", "--proxy-config=/etc/proxy/config.yaml", "--proxy-tenancy-ca-file=/etc/proxy/tenancy-ca/ca.crt"} {
		if !strings.Contains(proxyArgs, want) {
			t.Fatalf("proxy args missing %q: %q", want, proxyArgs)
		}
	}
	tenancyCA := findConfigMap(rendered, TenancyCAConfigMapName("stack-a"))
	if tenancyCA == nil || tenancyCA.Data["ca.crt"] != "TENANCY-CA-PEM" {
		t.Fatalf("tenancy CA ConfigMap wrong: %+v", tenancyCA)
	}
	foundTenancyVol, foundTenancyMount := false, false
	for _, v := range proxy.Spec.Template.Spec.Volumes {
		if v.Name == "tenancy-ca" && v.ConfigMap != nil && v.ConfigMap.Name == TenancyCAConfigMapName("stack-a") {
			foundTenancyVol = true
		}
	}
	for _, m := range proxy.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.Name == "tenancy-ca" && m.MountPath == "/etc/proxy/tenancy-ca" {
			foundTenancyMount = true
		}
	}
	if !foundTenancyVol || !foundTenancyMount {
		t.Fatalf("tenancy CA ConfigMap must be mounted into the proxy (vol=%v mount=%v)", foundTenancyVol, foundTenancyMount)
	}
	for _, forbidden := range []string{"--proxy-stack-name", "--proxy-stack-namespace", "--proxy-mode"} {
		if strings.Contains(proxyArgs, forbidden) {
			t.Fatalf("proxy args reference undefined flag %q: %q", forbidden, proxyArgs)
		}
	}
	proxySvc := findService(rendered, ComponentServiceName("stack-a", ComponentTenantProxy))
	if proxySvc == nil {
		t.Fatal("proxy service missing")
	}
	if len(proxySvc.Spec.Ports) != 1 || proxySvc.Spec.Ports[0].Port != 443 || proxySvc.Spec.Ports[0].TargetPort.IntVal != 8447 {
		t.Fatalf("proxy service ports wrong: %+v", proxySvc.Spec.Ports)
	}
	// Proxy RBAC: namespaced token Role + two RoleBindings.
	if len(rendered.Roles) != 1 || rendered.Roles[0].Rules[0].ResourceNames[0] != TenantProxyTokenSecretName("stack-a") {
		t.Fatalf("proxy Role wrong: %+v", rendered.Roles)
	}
	if len(rendered.RoleBindings) != 2 {
		t.Fatalf("expected 2 proxy RoleBindings, got %d", len(rendered.RoleBindings))
	}
	for _, rb := range rendered.RoleBindings {
		for _, subj := range rb.Subjects {
			if subj.Name != ComponentServiceName("stack-a", ComponentTenantProxy) {
				t.Fatalf("RoleBinding subject wrong: %+v", subj)
			}
		}
	}
	// Grafana has no Kubernetes RBAC subject.
	for _, rb := range rendered.RoleBindings {
		for _, subj := range rb.Subjects {
			if subj.Name == ComponentServiceName("stack-a", ComponentGrafana) {
				t.Fatal("Grafana must receive no Kubernetes RBAC")
			}
		}
	}
	// Proxy config ConfigMap contains a single config.yaml key (mounted at
	// /etc/proxy/config.yaml) with backend URLs and no secret values.
	cm := findConfigMap(rendered, ComponentServiceName("stack-a", ComponentTenantProxy)+"-config")
	if cm == nil {
		t.Fatal("proxy config ConfigMap missing")
	}
	if len(cm.Data) != 1 || cm.Data["config.yaml"] == "" {
		t.Fatalf("proxy config ConfigMap must have a single config.yaml key: %+v", cm.Data)
	}
	if !strings.Contains(cm.Data["config.yaml"], "backend.prometheus:") || !strings.Contains(cm.Data["config.yaml"], TenantProxyTokenSecretName("stack-a")) {
		t.Fatalf("proxy config content wrong: %s", cm.Data["config.yaml"])
	}
	// Network policies: default deny, grafana allow, backends allow, proxy allow.
	if len(rendered.NetworkPolicies) < 4 {
		t.Fatalf("expected >=4 network policies, got %d", len(rendered.NetworkPolicies))
	}
	if !rendered.ProxyIngressConfigured {
		t.Fatal("managed proxy ingress should be configured from stack Grafana pods")
	}
	proxyNP := findNetworkPolicy(rendered, ComponentServiceName("stack-a", ComponentTenantProxy)+"-allow")
	if proxyNP == nil || len(proxyNP.Spec.Ingress) != 1 {
		t.Fatalf("proxy NetworkPolicy ingress missing: %+v", proxyNP)
	}
	ingressPeer := proxyNP.Spec.Ingress[0].From[0]
	if ingressPeer.PodSelector == nil || ingressPeer.PodSelector.MatchLabels[LabelComponent] != ComponentGrafana {
		t.Fatalf("managed proxy ingress must come from stack Grafana pods: %+v", ingressPeer)
	}
	// No 0.0.0.0/0 anywhere.
	for _, np := range rendered.NetworkPolicies {
		for _, eg := range np.Spec.Egress {
			for _, peer := range eg.To {
				if peer.IPBlock != nil && (peer.IPBlock.CIDR == "0.0.0.0/0" || peer.IPBlock.CIDR == "") {
					t.Fatalf("network policy %s has wildcard egress", np.Name)
				}
			}
		}
	}
	// Default deny and backends policy selectors.
	if deny := findNetworkPolicy(rendered, ComponentServiceName("stack-a", "default-deny")); deny == nil || len(deny.Spec.Ingress) != 0 || len(deny.Spec.Egress) != 0 {
		t.Fatalf("default-deny policy wrong: %+v", deny)
	}
	if backendsNP := findNetworkPolicy(rendered, ComponentServiceName("stack-a", ComponentPrometheus)+"-backends"); backendsNP == nil {
		t.Fatal("backends NetworkPolicy missing")
	}
	// Credentials Secrets rendering attaches ownership labels/owner refs.
	adminSec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: GrafanaAdminSecretName("stack-a")}, Data: map[string][]byte{"admin-password": []byte("x")}}
	outSecrets := renderer.RenderSecrets(stack, adminSec, nil)
	if len(outSecrets) != 1 || outSecrets[0].Labels[LabelManagedBy] != ManagedByValue || outSecrets[0].Namespace != "tenant-a" || len(outSecrets[0].OwnerReferences) == 0 {
		t.Fatalf("RenderSecrets output wrong: %+v", outSecrets)
	}
}

func TestRenderMimirBackendRequiresObjectStore(t *testing.T) {
	stack := managedStack("stack-mimir", "ns")
	stack.Spec.Prometheus = &v1alpha1.PrometheusComponent{Backend: v1alpha1.PrometheusBackendMimir}
	settings := DefaultOperatorSettings()
	settings.MimirObjectStore = false
	renderer := NewStackRenderer(settings)
	if _, err := renderer.Render(context.Background(), stack); !errors.Is(err, ErrMimirObjectStoreMissing) {
		t.Fatalf("mimir without object store error = %v", err)
	}
	settings.MimirObjectStore = true
	renderer = NewStackRenderer(settings)
	rendered, err := renderer.Render(context.Background(), stack)
	if err != nil {
		t.Fatalf("mimir with object store: %v", err)
	}
	slot := findStatefulSet(rendered, ComponentPrometheus)
	if slot == nil {
		t.Fatal("prometheus/mimir slot missing")
	}
	if slot.Name != ComponentServiceName("stack-mimir", ComponentPrometheus) {
		t.Fatalf("mimir slot must keep component name prometheus: %s", slot.Name)
	}
	if !strings.Contains(slot.Spec.Template.Spec.Containers[0].Image, "mimir") {
		t.Fatalf("expected mimir image, got %q", slot.Spec.Template.Spec.Containers[0].Image)
	}
	if slot.Spec.Replicas == nil || *slot.Spec.Replicas != 3 {
		t.Fatalf("mimir replicas = %v, want 3", slot.Spec.Replicas)
	}
	if got := slot.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests.Storage().String(); got != "200Gi" {
		t.Fatalf("mimir storage = %s, want 200Gi", got)
	}
	mimirArgs := strings.Join(slot.Spec.Template.Spec.Containers[0].Args, " ")
	if !strings.Contains(mimirArgs, "--target=all") {
		t.Fatalf("mimir args must run query/rule capable topology: %v", slot.Spec.Template.Spec.Containers[0].Args)
	}
	mimirCfg := findConfigMap(rendered, ComponentServiceName("stack-mimir", ComponentPrometheus)+"-config")
	if mimirCfg == nil {
		t.Fatal("mimir config ConfigMap missing")
	}
	cfg := mimirCfg.Data["mimir.yaml"]
	for _, want := range []string{"target: all", "ruler:", "backend: s3", "bucket_name:", "endpoint:", "region:"} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("mimir.yaml missing %q:\n%s", want, cfg)
		}
	}
}

func TestRenderAlertmanagerNetworkPolicies(t *testing.T) {
	settings := DefaultOperatorSettings()
	settings.AlertReceiverCIDRs = []string{"203.0.113.10/32"}
	settings.AlertReceiverNamespaces = []string{"alert-relays"}
	stack := managedStack("stack-a", "tenant-a")
	stack.Spec.AlertingRules = rawExtensions(amJSONValid)
	rendered, err := NewStackRenderer(settings).Render(context.Background(), stack)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !rendered.AlertReceiverEgressConfigured {
		t.Fatal("alert receiver egress should be configured")
	}
	amNP := findNetworkPolicy(rendered, ComponentServiceName("stack-a", ComponentAlertmanager)+"-allow")
	if amNP == nil {
		t.Fatal("Alertmanager NetworkPolicy missing")
	}
	ingressOK := false
	for _, ing := range amNP.Spec.Ingress {
		for _, from := range ing.From {
			if from.PodSelector != nil && from.PodSelector.MatchLabels[LabelComponent] == ComponentPrometheus {
				for _, p := range ing.Ports {
					if p.Port != nil && p.Port.IntVal == PortBackendTLS {
						ingressOK = true
					}
				}
			}
		}
	}
	if !ingressOK {
		t.Fatalf("Alertmanager must allow ingress from stack Prometheus on %d: %+v", PortBackendTLS, amNP.Spec.Ingress)
	}
	managerNS := settings.OperatorNamespace
	if managerNS == "" {
		managerNS = "monitoring-system"
	}
	managerReloadOK := false
	for _, ing := range amNP.Spec.Ingress {
		portOK := false
		for _, p := range ing.Ports {
			if p.Port != nil && p.Port.IntVal == PortBackendTLS {
				portOK = true
			}
		}
		if !portOK {
			continue
		}
		for _, from := range ing.From {
			if from.NamespaceSelector == nil || from.PodSelector == nil {
				continue
			}
			if from.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != managerNS {
				continue
			}
			if from.PodSelector.MatchLabels["app.kubernetes.io/name"] != "operator-core" ||
				from.PodSelector.MatchLabels["app.kubernetes.io/component"] != "manager" {
				continue
			}
			managerReloadOK = true
		}
	}
	if !managerReloadOK {
		t.Fatalf("Alertmanager must allow ingress from the operator manager pod on %d for reload: %+v", PortBackendTLS, amNP.Spec.Ingress)
	}
	dnsOK, receiverCIDROK, receiverNSOK := false, false, false
	for _, eg := range amNP.Spec.Egress {
		for _, to := range eg.To {
			if to.NamespaceSelector != nil && to.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] == "kube-system" {
				for _, p := range eg.Ports {
					if p.Port != nil && p.Port.IntVal == 53 {
						dnsOK = true
					}
				}
			}
			if to.IPBlock != nil && to.IPBlock.CIDR == "203.0.113.10/32" {
				receiverCIDROK = true
			}
			if to.NamespaceSelector != nil && to.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] == "alert-relays" {
				receiverNSOK = true
			}
		}
	}
	if !dnsOK || !receiverCIDROK || !receiverNSOK {
		t.Fatalf("Alertmanager egress missing DNS or receivers (dns=%v cidr=%v ns=%v): %+v", dnsOK, receiverCIDROK, receiverNSOK, amNP.Spec.Egress)
	}
	backendsNP := findNetworkPolicy(rendered, ComponentServiceName("stack-a", ComponentPrometheus)+"-backends")
	if backendsNP == nil {
		t.Fatal("backends NetworkPolicy missing")
	}
	promToAM := false
	for _, eg := range backendsNP.Spec.Egress {
		for _, to := range eg.To {
			if to.PodSelector != nil && to.PodSelector.MatchLabels[LabelComponent] == ComponentAlertmanager {
				for _, p := range eg.Ports {
					if p.Port != nil && p.Port.IntVal == PortBackendTLS {
						promToAM = true
					}
				}
			}
		}
	}
	if !promToAM {
		t.Fatalf("Prometheus egress to Alertmanager %d missing: %+v", PortBackendTLS, backendsNP.Spec.Egress)
	}
	collectorIngressOK := false
	for _, ing := range backendsNP.Spec.Ingress {
		portOK := false
		for _, p := range ing.Ports {
			if p.Port != nil && p.Port.IntVal == PortBackendTLS {
				portOK = true
			}
		}
		if !portOK {
			continue
		}
		for _, from := range ing.From {
			if from.NamespaceSelector == nil || len(from.NamespaceSelector.MatchLabels) != 0 || from.PodSelector == nil {
				continue
			}
			if from.PodSelector.MatchLabels["app.kubernetes.io/name"] == "otel-collector" {
				collectorIngressOK = true
			}
		}
	}
	if !collectorIngressOK {
		t.Fatalf("backends NetworkPolicy must allow U4 OTel collector pods from any namespace on %d: %+v", PortBackendTLS, backendsNP.Spec.Ingress)
	}
	// Fail-closed: without receiver allowlists the condition flags it.
	unconfigured, err := NewStackRenderer(DefaultOperatorSettings()).Render(context.Background(), stack)
	if err != nil {
		t.Fatalf("Render fail-closed: %v", err)
	}
	if unconfigured.AlertReceiverEgressConfigured {
		t.Fatal("Alertmanager receiver egress must report unconfigured without allowlists")
	}
}

func TestRenderAttachRendersProxyOnly(t *testing.T) {
	stack := attachStackWithURL("stack-attach", "ns-attach", "https://backend.internal")
	settings := DefaultOperatorSettings()
	renderer := NewStackRenderer(settings)
	rendered, err := renderer.Render(context.Background(), stack)
	if err != nil {
		t.Fatalf("Render attach: %v", err)
	}
	if len(rendered.StatefulSets) != 0 {
		t.Fatalf("attach mode must not render managed statefulsets, got %d", len(rendered.StatefulSets))
	}
	if len(rendered.Deployments) != 1 || rendered.Deployments[0].Labels[LabelComponent] != ComponentTenantProxy {
		t.Fatalf("attach mode must render only TenantQueryProxy deployment: %+v", rendered.Deployments)
	}
	if len(rendered.Services) != 1 || rendered.Services[0].Name != ComponentServiceName("stack-attach", ComponentTenantProxy) {
		t.Fatalf("attach mode must render only proxy service: %+v", rendered.Services)
	}
	if rendered.Endpoints[ComponentGrafana] != stack.Spec.Grafana.Endpoint ||
		rendered.Endpoints[ComponentPrometheus] != stack.Spec.Prometheus.Endpoint ||
		rendered.Endpoints[ComponentLoki] != stack.Spec.Loki.Endpoint ||
		rendered.Endpoints[ComponentTempo] != stack.Spec.Tempo.Endpoint {
		t.Fatalf("attach endpoints not copied: %+v", rendered.Endpoints)
	}
	if rendered.ProxyIngressConfigured {
		t.Fatal("attach proxy ingress must be unconfigured without attach Grafana source config")
	}
	proxyNP := findNetworkPolicy(rendered, ComponentServiceName("stack-attach", ComponentTenantProxy)+"-allow")
	if proxyNP == nil || len(proxyNP.Spec.Ingress) != 0 {
		t.Fatalf("unconfigured attach proxy must have no ingress rule: %+v", proxyNP)
	}
	proxy := rendered.Deployments[0]
	args := strings.Join(proxy.Spec.Template.Spec.Containers[0].Args, " ")
	if !strings.Contains(args, "--proxy-config=/etc/proxy/config.yaml") {
		t.Fatalf("proxy args missing config path: %q", args)
	}
	cm := findConfigMap(rendered, ComponentServiceName("stack-attach", ComponentTenantProxy)+"-config")
	if cm == nil || len(cm.Data) != 1 {
		t.Fatalf("attach proxy config ConfigMap wrong: %+v", cm)
	}
	cfgYAML := cm.Data["config.yaml"]
	for _, want := range []string{`mode: "attach"`, stack.Spec.Prometheus.Endpoint, `attachCA: "/etc/attach-ca/ca.crt"`} {
		if !strings.Contains(cfgYAML, want) {
			t.Fatalf("attach proxy config missing %q:\n%s", want, cfgYAML)
		}
	}
	foundAttachCA := false
	for _, v := range proxy.Spec.Template.Spec.Volumes {
		if v.Name == "attach-ca" && v.Secret != nil && v.Secret.SecretName == v1alpha1.MonitoringStackCredentialSecretName && v.Secret.Optional != nil && *v.Secret.Optional {
			foundAttachCA = true
		}
	}
	if !foundAttachCA {
		t.Fatal("attach proxy must mount optional attach CA Secret")
	}
	// No proxy->backend managed egress rule in attach mode.
	if len(proxyNP.Spec.Egress) == 0 {
		t.Fatal("proxy egress baseline (DNS/API/tenancy) missing")
	}
}

func TestRenderAttachConfiguredIngressAndEgress(t *testing.T) {
	stack := attachStackWithURL("stack-attach", "ns-attach", "https://backend.internal:9443")
	settings := DefaultOperatorSettings()
	settings.AttachGrafanaCIDRs = []string{"10.20.0.0/16"}
	settings.AttachEndpointCIDRs = []string{"10.30.0.0/16"}
	settings.AttachEndpointNamespaces = []string{"shared-monitoring"}
	renderer := NewStackRenderer(settings)
	rendered, err := renderer.Render(context.Background(), stack)
	if err != nil {
		t.Fatalf("Render attach configured: %v", err)
	}
	if !rendered.ProxyIngressConfigured {
		t.Fatal("proxy ingress should be configured with AttachGrafanaCIDRs")
	}
	proxyNP := findNetworkPolicy(rendered, ComponentServiceName("stack-attach", ComponentTenantProxy)+"-allow")
	if proxyNP == nil || len(proxyNP.Spec.Ingress) != 1 {
		t.Fatalf("configured proxy ingress missing: %+v", proxyNP)
	}
	peer := proxyNP.Spec.Ingress[0].From[0]
	if peer.IPBlock == nil || peer.IPBlock.CIDR != "10.20.0.0/16" {
		t.Fatalf("attach ingress ipBlock wrong: %+v", peer)
	}
	// Egress includes attach endpoint CIDR and namespace on validated port 9443.
	foundCIDR, foundNS := false, false
	for _, eg := range proxyNP.Spec.Egress {
		for _, p := range eg.Ports {
			if p.Port == nil || p.Port.IntVal != 9443 {
				continue
			}
			for _, to := range eg.To {
				if to.IPBlock != nil && to.IPBlock.CIDR == "10.30.0.0/16" {
					foundCIDR = true
				}
				if to.NamespaceSelector != nil && to.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] == "shared-monitoring" {
					foundNS = true
				}
			}
		}
	}
	if !foundCIDR || !foundNS {
		t.Fatalf("attach endpoint egress rules missing (cidr=%v ns=%v)", foundCIDR, foundNS)
	}
	// Namespace-label selector and namespaces list also configure ingress.
	for _, tc := range []OperatorSettings{
		func() OperatorSettings {
			s := DefaultOperatorSettings()
			s.AttachGrafanaNamespaces = []string{"grafana-ns"}
			return s
		}(),
		func() OperatorSettings { s := DefaultOperatorSettings(); s.AttachGrafanaNSSel = true; return s }(),
	} {
		r := NewStackRenderer(tc)
		out, rerr := r.Render(context.Background(), stack)
		if rerr != nil || !out.ProxyIngressConfigured {
			t.Fatalf("attach ingress should be configured: err=%v configured=%v", rerr, out.ProxyIngressConfigured)
		}
	}
}

func TestRenderValidationAndCertificateErrors(t *testing.T) {
	renderer := NewStackRenderer(DefaultOperatorSettings())
	bad := managedStack("s", "ns")
	bad.Spec.Mode = "bogus"
	if _, err := renderer.Render(context.Background(), bad); err == nil {
		t.Fatal("invalid mode must fail render")
	}
	if _, err := (*StackRenderer)(nil).Render(context.Background(), managedStack("s", "ns")); err == nil {
		t.Fatal("nil renderer must fail")
	}
	if _, err := renderer.Render(context.Background(), nil); err == nil {
		t.Fatal("nil stack must fail")
	}
	renderer.CertManager = failingCertManager{}
	if _, err := renderer.Render(context.Background(), managedStack("s", "ns")); err == nil || !strings.Contains(err.Error(), "cert boom") {
		t.Fatalf("certificate manager failure = %v", err)
	}
	if _, err := (ReferenceOnlyStackCertManager{}).EnsureStackCertificates(context.Background(), "", "ns", nil); err == nil {
		t.Fatal("empty stack name must fail cert references")
	}
	// Default settings are applied when Images nil.
	r2 := NewStackRenderer(OperatorSettings{})
	if _, err := r2.Render(context.Background(), managedStack("s", "ns")); err != nil {
		t.Fatalf("render with empty settings: %v", err)
	}
}

type failingCertManager struct{}

func (failingCertManager) EnsureStackCertificates(context.Context, string, string, []metav1.OwnerReference) ([]CertificateReference, error) {
	return nil, errors.New("cert boom")
}

func TestManagedWorkloadsConsistentProbesPortsArgsMountsAndAlertingWiring(t *testing.T) {
	stack := managedStack("stack-a", "tenant-a")
	stack.Spec.AlertingRules = rawExtensions(amJSONValid)
	rendered, err := NewStackRenderer(DefaultOperatorSettings()).Render(context.Background(), stack)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	expectedProbe := map[string]string{
		ComponentGrafana: "/api/health", ComponentPrometheus: "/-/ready",
		ComponentLoki: "/ready", ComponentTempo: "/ready", ComponentAlertmanager: "/-/ready",
	}
	for _, sts := range rendered.StatefulSets {
		comp := sts.Labels[LabelComponent]
		c := sts.Spec.Template.Spec.Containers[0]
		// data volumeClaimTemplate is mounted into every managed container.
		hasDataClaim := false
		for _, pvc := range sts.Spec.VolumeClaimTemplates {
			if pvc.Name == "data" {
				hasDataClaim = true
			}
		}
		if !hasDataClaim {
			t.Fatalf("%s missing data volumeClaimTemplate", comp)
		}
		hasDataMount := false
		for _, m := range c.VolumeMounts {
			if m.Name == "data" && m.MountPath != "" && !m.ReadOnly {
				hasDataMount = true
			}
		}
		if !hasDataMount {
			t.Fatalf("%s must mount the data claim writable: %+v", comp, c.VolumeMounts)
		}
		// Probes must use HTTPS on the declared container port with the
		// component's readiness path.
		if c.LivenessProbe == nil || c.LivenessProbe.HTTPGet == nil || c.ReadinessProbe == nil || c.ReadinessProbe.HTTPGet == nil {
			t.Fatalf("%s probes missing", comp)
		}
		if c.LivenessProbe.HTTPGet.Scheme != corev1.URISchemeHTTPS || c.LivenessProbe.HTTPGet.Port.IntVal != c.Ports[0].ContainerPort {
			t.Fatalf("%s liveness probe inconsistent: %+v port %d", comp, c.LivenessProbe.HTTPGet, c.Ports[0].ContainerPort)
		}
		if c.LivenessProbe.HTTPGet.Path != expectedProbe[comp] {
			t.Fatalf("%s probe path = %q, want %q", comp, c.LivenessProbe.HTTPGet.Path, expectedProbe[comp])
		}
		// Every mounted volume must exist in the pod spec.
		vols := map[string]corev1.Volume{}
		for _, v := range sts.Spec.Template.Spec.Volumes {
			vols[v.Name] = v
		}
		for _, m := range c.VolumeMounts {
			if m.Name == "data" {
				continue
			}
			if _, ok := vols[m.Name]; !ok {
				t.Fatalf("%s mounts missing volume %q", comp, m.Name)
			}
		}
		// Every config/file path referenced by args must correspond to a
		// mounted config volume (tls/admin paths are covered by volumes too).
		argsJoined := strings.Join(c.Args, " ")
		switch comp {
		case ComponentGrafana:
			if v, ok := vols["grafana-admin"]; !ok || v.Secret == nil || v.Secret.SecretName != GrafanaAdminSecretName("stack-a") {
				t.Fatal("Grafana admin Secret volume missing")
			}
		case ComponentPrometheus:
			for _, want := range []string{"--config.file=/etc/prometheus/prometheus.yml", "--web.config.file=/etc/prometheus/web-config.yml", "--web.listen-address=:8446", "--storage.tsdb.path=/data", "--web.enable-lifecycle"} {
				if !strings.Contains(argsJoined, want) {
					t.Fatalf("prometheus args missing %q: %s", want, argsJoined)
				}
			}
			cfg := findConfigMap(rendered, ComponentServiceName("stack-a", ComponentPrometheus)+"-config")
			if cfg == nil || !strings.Contains(cfg.Data["prometheus.yml"], "/etc/prometheus/rules/*.yaml") ||
				!strings.Contains(cfg.Data["web-config.yml"], "/etc/tls/tls.crt") || !strings.Contains(cfg.Data["web-config.yml"], "/etc/tls/tls.key") {
				t.Fatalf("prometheus config ConfigMap incomplete: %+v", cfg)
			}
			rulesVol, ok := vols["rules"]
			if !ok || rulesVol.ConfigMap == nil || rulesVol.ConfigMap.Name != RulesConfigMapName("stack-a") {
				t.Fatalf("prometheus must mount rules ConfigMap: %+v", rulesVol)
			}
		case ComponentLoki:
			if !strings.Contains(argsJoined, "--config.file=/etc/loki/loki.yaml") {
				t.Fatalf("loki args = %s", argsJoined)
			}
			cfg := findConfigMap(rendered, ComponentServiceName("stack-a", ComponentLoki)+"-config")
			if cfg == nil || !strings.Contains(cfg.Data["loki.yaml"], "http_listen_port: 8446") || !strings.Contains(cfg.Data["loki.yaml"], "/etc/tls/tls.crt") {
				t.Fatalf("loki config incomplete: %+v", cfg)
			}
		case ComponentTempo:
			if !strings.Contains(argsJoined, "--config.file=/etc/tempo/tempo.yaml") {
				t.Fatalf("tempo args = %s", argsJoined)
			}
			cfg := findConfigMap(rendered, ComponentServiceName("stack-a", ComponentTempo)+"-config")
			if cfg == nil || !strings.Contains(cfg.Data["tempo.yaml"], "http_listen_port: 8446") || !strings.Contains(cfg.Data["tempo.yaml"], "/etc/tls/tls.key") {
				t.Fatalf("tempo config incomplete: %+v", cfg)
			}
		case ComponentAlertmanager:
			for _, want := range []string{"--config.file=/etc/alertmanager/config/alertmanager.yaml", "--web.config.file=/etc/alertmanager/web/web-config.yml", "--web.listen-address=:8446", "--storage.path=/data", "--web.enable-lifecycle"} {
				if !strings.Contains(argsJoined, want) {
					t.Fatalf("alertmanager args missing %q: %s", want, argsJoined)
				}
			}
			amVol, ok := vols["alertmanager-config"]
			if !ok || amVol.ConfigMap == nil || amVol.ConfigMap.Name != AlertmanagerConfigMapName("stack-a") {
				t.Fatalf("alertmanager must mount its config ConfigMap: %+v", amVol)
			}
			webVol, ok := vols["alertmanager-web"]
			webCfg := findConfigMap(rendered, AlertmanagerWebConfigMapName("stack-a"))
			if !ok || webVol.ConfigMap == nil || webVol.ConfigMap.Name != AlertmanagerWebConfigMapName("stack-a") || webCfg == nil || !strings.Contains(webCfg.Data["web-config.yml"], "/etc/tls/tls.crt") {
				t.Fatalf("alertmanager web config wiring wrong: %+v %+v", webVol, webCfg)
			}
			// Credential refs from AlertmanagerConfig are mounted at the path
			// referenced by the rendered Alertmanager config.
			secVol, ok := vols["am-secret-alertmanager-webhook"]
			if !ok || secVol.Secret == nil || secVol.Secret.SecretName != "alertmanager-webhook" {
				t.Fatalf("alertmanager credential secret volume missing: %+v", secVol)
			}
			foundMount := false
			for _, m := range c.VolumeMounts {
				if m.Name == "am-secret-alertmanager-webhook" && m.MountPath == "/etc/alertmanager/secrets/alertmanager-webhook" {
					foundMount = true
				}
			}
			if !foundMount {
				t.Fatal("alertmanager credential secret mount path wrong")
			}
		}
	}
	// Mimir backend config/probe consistency.
	mimirStack := managedStack("stack-mimir", "tenant-a")
	mimirStack.Spec.Prometheus = &v1alpha1.PrometheusComponent{Backend: v1alpha1.PrometheusBackendMimir}
	settings := DefaultOperatorSettings()
	settings.MimirObjectStore = true
	mimirRendered, err := NewStackRenderer(settings).Render(context.Background(), mimirStack)
	if err != nil {
		t.Fatalf("mimir render: %v", err)
	}
	mimir := findStatefulSet(mimirRendered, ComponentPrometheus)
	if mimir == nil {
		t.Fatal("mimir slot missing")
	}
	mimirArgs := strings.Join(mimir.Spec.Template.Spec.Containers[0].Args, " ")
	if !strings.Contains(mimirArgs, "--config.file=/etc/mimir/mimir.yaml") || !strings.Contains(mimirArgs, "--target=all") {
		t.Fatalf("mimir args = %s", mimirArgs)
	}
	if mimir.Spec.Template.Spec.Containers[0].ReadinessProbe.HTTPGet.Path != "/ready" {
		t.Fatal("mimir probe path wrong")
	}
	mimirCfg := findConfigMap(mimirRendered, ComponentServiceName("stack-mimir", ComponentPrometheus)+"-config")
	if mimirCfg == nil || !strings.Contains(mimirCfg.Data["mimir.yaml"], "http_listen_port: 8446") || !strings.Contains(mimirCfg.Data["mimir.yaml"], "/etc/tls/tls.crt") ||
		!strings.Contains(mimirCfg.Data["mimir.yaml"], "/etc/mimir/rules/*.yaml") || !strings.Contains(mimirCfg.Data["mimir.yaml"], "backend: s3") ||
		!strings.Contains(mimirCfg.Data["mimir.yaml"], "target: all") {
		t.Fatalf("mimir config incomplete: %+v", mimirCfg)
	}
	foundMimirRules := false
	for _, v := range mimir.Spec.Template.Spec.Volumes {
		if v.Name == "rules" && v.ConfigMap != nil && v.ConfigMap.Name == RulesConfigMapName("stack-mimir") {
			foundMimirRules = true
		}
	}
	if !foundMimirRules {
		t.Fatal("mimir slot must mount the rules ConfigMap")
	}
	foundMimirRulesMount := false
	for _, m := range mimir.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.Name == "rules" && m.MountPath == "/etc/mimir/rules" {
			foundMimirRulesMount = true
		}
	}
	if !foundMimirRulesMount {
		t.Fatal("mimir slot must mount rules at /etc/mimir/rules")
	}
	// Grafana mounts its data volume at /var/lib/grafana.
	grafana := findStatefulSet(rendered, ComponentGrafana)
	for _, m := range grafana.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.Name == "data" && m.MountPath != "/var/lib/grafana" {
			t.Fatalf("grafana data mount = %q", m.MountPath)
		}
	}
}

func TestPrometheusStorageQuantity(t *testing.T) {
	q30 := PrometheusStorageQuantity(30)
	if got := q30.String(); got != "250Gi" {
		t.Fatalf("30d storage = %s, want 250Gi", got)
	}
	q1 := PrometheusStorageQuantity(1)
	if got := q1.String(); got != "9Gi" {
		t.Fatalf("1d storage = %s, want 9Gi", got)
	}
	q0 := PrometheusStorageQuantity(0)
	if got := q0.String(); got != "9Gi" {
		t.Fatalf("0d storage must clamp to 1d, got %s", got)
	}
}

func TestLoadOperatorSettings(t *testing.T) {
	if _, err := LoadOperatorSettings(context.Background(), nil, "ns", ""); err != nil {
		t.Fatalf("nil reader should return defaults: %v", err)
	}
	cl := newFakeClient(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: DefaultStackConfigMapName, Namespace: "monitoring-system"},
		Data: map[string]string{
			"mimir.objectStore":                    "s3://mimir-bucket",
			"mimir.objectStore.endpoint":           "s3.internal.local",
			"mimir.objectStore.region":             "eu-west-1",
			"mimir.objectStore.insecure":           "true",
			"mimir.objectStore.credentialsSecret":  "mimir-s3-creds",
			"mimir.objectStore.accessKeyIdKey":     "ak",
			"mimir.objectStore.secretAccessKeyKey": "sk",
			"stack.storageClassName":               "fast",
			"stack.alertReceiverCIDRs":             "203.0.113.10/32",
			"stack.alertReceiverNamespaces":        "alert-relays,relay-2",
			"stack.attachEndpointCIDRs":            "10.0.0.0/8, 10.1.0.0/16",
			"stack.attachEndpointNamespaces":       "shared-a,shared-b",
			"stack.attachGrafanaCIDRs":             "10.2.0.0/16",
			"stack.attachGrafanaNamespaces":        "grafana-ns",
			"stack.attachGrafanaNamespaceLabel":    "true",
			"stack.serviceCIDRs":                   "10.96.0.0/12",
			"stack.controlPlaneCIDRs":              "172.31.0.0/16",
			"stack.images.prometheus":              "registry.local/prom@sha256:abc",
		},
	})
	settings, err := LoadOperatorSettings(context.Background(), cl, "monitoring-system", "")
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if !settings.MimirObjectStore || settings.StorageClassName != "fast" {
		t.Fatalf("settings not loaded: %+v", settings)
	}
	if len(settings.AttachEndpointCIDRs) != 2 || len(settings.AttachEndpointNamespaces) != 2 || len(settings.AttachGrafanaCIDRs) != 1 || len(settings.AttachGrafanaNamespaces) != 1 || !settings.AttachGrafanaNSSel {
		t.Fatalf("attach settings not parsed: %+v", settings)
	}
	if settings.MimirObjectStoreBucket != "mimir-bucket" || settings.MimirObjectStoreEndpoint != "s3.internal.local" || settings.MimirObjectStoreRegion != "eu-west-1" || !settings.MimirObjectStoreInsecure || settings.MimirObjectStoreCredentialsSecret != "mimir-s3-creds" || settings.MimirObjectStoreAccessKeyKey != "ak" || settings.MimirObjectStoreSecretKeyKey != "sk" {
		t.Fatalf("mimir object store settings not parsed: %+v", settings)
	}
	if len(settings.AlertReceiverCIDRs) != 1 || len(settings.AlertReceiverNamespaces) != 2 {
		t.Fatalf("alert receiver allowlist settings not parsed: %+v", settings)
	}
	if settings.Images["prometheus"] != "registry.local/prom@sha256:abc" {
		t.Fatalf("image override not applied: %+v", settings.Images)
	}
	if settings.image("unknown") != "" {
		t.Fatal("unknown component image should be empty")
	}
	// Missing ConfigMap -> defaults (fail-closed attach settings).
	empty := newFakeClient()
	settings, err = LoadOperatorSettings(context.Background(), empty, "monitoring-system", "")
	if err != nil {
		t.Fatalf("missing configmap should not error: %v", err)
	}
	if settings.MimirObjectStore || len(settings.AttachGrafanaCIDRs) != 0 || len(settings.Images) == 0 {
		t.Fatalf("defaults not applied: %+v", settings)
	}
	// Reader error surfaces.
	if _, err := LoadOperatorSettings(context.Background(), failingReader{err: errors.New("read denied")}, "monitoring-system", ""); err == nil {
		t.Fatal("reader error must surface")
	}
	// Direct applySettingsConfigMap with nil Images map.
	s := OperatorSettings{}
	applySettingsConfigMap(&s, map[string]string{"stack.images.loki": "img@sha256:x"})
	if s.Images["loki"] != "img@sha256:x" || s.image("loki") != "img@sha256:x" {
		t.Fatalf("applySettingsConfigMap image handling wrong: %+v", s)
	}
	if splitList(" , a, ,b ") == nil || len(splitList(" , a, ,b ")) != 2 {
		t.Fatal("splitList failed")
	}
	// Ensure owner helper tolerates empty UID.
	if OwnerReferenceFor("stack", types.UID("")) != nil {
		t.Fatal("owner reference requires UID")
	}
}
