package monitoring

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/controller"
)

// Component names and ports (RD-5, infrastructure design).
const (
	ComponentPrometheus   = "prometheus"
	ComponentLoki         = "loki"
	ComponentTempo        = "tempo"
	ComponentGrafana      = "grafana"
	ComponentAlertmanager = "alertmanager"
	ComponentTenantProxy  = "tenant-proxy"

	PortGrafana     int32 = 3000
	PortBackendTLS  int32 = 8446
	PortProxy       int32 = 8447
	PortProxySvc    int32 = 443
	PortOTelGRPC    int32 = 4317
	PortOTelHTTP    int32 = 4318
	PortTenancyAPIP int32 = 8445
)

// ErrMimirObjectStoreMissing is the terminal prerequisite failure when
// spec.prometheus.backend=mimir and mimir.objectStore is not configured.
var ErrMimirObjectStoreMissing = errors.New("mimir backend requires mimir.objectStore configuration")

// RenderedStack is the deterministic set of objects U3 renders for a stack.
type RenderedStack struct {
	StackName                     string
	Namespace                     string
	Mode                          string
	StatefulSets                  []*appsv1.StatefulSet
	Deployments                   []*appsv1.Deployment
	Services                      []*corev1.Service
	ServiceAccounts               []*corev1.ServiceAccount
	ConfigMaps                    []*corev1.ConfigMap
	Secrets                       []*corev1.Secret
	PodDisruptionBudgets          []*policyv1.PodDisruptionBudget
	NetworkPolicies               []*networkingv1.NetworkPolicy
	Roles                         []*rbacv1.Role
	RoleBindings                  []*rbacv1.RoleBinding
	Endpoints                     map[string]string
	ProxyIngressConfigured        bool
	AlertReceiverEgressConfigured bool
	Components                    []string
	ManagedBackends               map[string]string
}

// StackRenderer renders hardened managed-stack and attach-mode children.
// U3 never issues certificates; it references Secrets owned by U1
// StackCertManager (RD-5).
type StackRenderer struct {
	Settings    OperatorSettings
	CertManager StackCertManager
	// TenancyCAPEM is the operator CA bundle trusted for tenancy-manager
	// (Contract 22/26) scope calls from TenantQueryProxy.
	TenancyCAPEM []byte
}

// TenancyCAConfigMapName returns the per-stack ConfigMap carrying the
// operator CA bundle mounted into TenantQueryProxy for tenancy-manager TLS.
func TenancyCAConfigMapName(stackName string) string {
	return fmt.Sprintf("monitoring-stack-%s-tenancy-ca", stackName)
}

// NewStackRenderer builds a renderer with default air-gap-safe settings.
func NewStackRenderer(settings OperatorSettings) *StackRenderer {
	if settings.Images == nil {
		def := DefaultOperatorSettings()
		if len(settings.ServiceCIDRs) == 0 {
			settings.ServiceCIDRs = def.ServiceCIDRs
		}
		if len(settings.ControlPlaneCIDRs) == 0 {
			settings.ControlPlaneCIDRs = def.ControlPlaneCIDRs
		}
		settings.Images = def.Images
	}
	return &StackRenderer{Settings: settings, CertManager: ReferenceOnlyStackCertManager{}}
}

// Render validates the stack spec and renders its child objects.
func (r *StackRenderer) Render(ctx context.Context, stack *v1alpha1.MonitoringStack) (*RenderedStack, error) {
	if r == nil || stack == nil {
		return nil, fmt.Errorf("stack renderer and stack are required")
	}
	if err := ValidateMonitoringStackSpec(stack.Spec); err != nil {
		return nil, controller.ValidationError("%v", err)
	}
	settings := r.Settings
	if len(settings.Images) == 0 {
		settings = DefaultOperatorSettings()
	}
	renderer := *r
	renderer.Settings = settings
	if backend := stack.Spec.EffectivePrometheusBackend(); backend == v1alpha1.PrometheusBackendMimir && !settings.MimirObjectStore {
		return nil, ErrMimirObjectStoreMissing
	}
	out := &RenderedStack{
		StackName:                     stack.Name,
		Namespace:                     stack.Namespace,
		Mode:                          string(stack.Spec.Mode),
		Endpoints:                     map[string]string{},
		ProxyIngressConfigured:        true,
		AlertReceiverEgressConfigured: true,
		ManagedBackends:               map[string]string{},
	}
	if renderer.CertManager == nil {
		renderer.CertManager = ReferenceOnlyStackCertManager{}
	}
	if _, err := renderer.CertManager.EnsureStackCertificates(ctx, stack.Name, stack.Namespace, ownerRefs(stack)); err != nil {
		return nil, fmt.Errorf("ensure stack certificates references: %w", err)
	}
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
		renderer.renderManaged(stack, out)
	} else {
		renderer.renderAttach(stack, out)
	}
	renderer.renderProxy(stack, out)
	sort.Slice(out.Services, func(i, j int) bool { return out.Services[i].Name < out.Services[j].Name })
	sort.Slice(out.ServiceAccounts, func(i, j int) bool { return out.ServiceAccounts[i].Name < out.ServiceAccounts[j].Name })
	return out, nil
}

func ownerRefs(stack *v1alpha1.MonitoringStack) []metav1.OwnerReference {
	if stack == nil {
		return nil
	}
	return OwnerReferenceFor(stack.Name, stack.UID)
}

func labelsFor(stackName, component string) map[string]string {
	name := ComponentServiceName(stackName, component)
	if component == ComponentTenantProxy {
		// The tenancy-manager NetworkPolicy admits TenantQueryProxy pods by
		// this stable label across namespaces so no namespace label is needed.
		name = "monitoring-tenant-proxy"
	}
	return map[string]string{
		LabelManagedBy:           ManagedByValue,
		LabelStack:               stackName,
		LabelComponent:           component,
		"app.kubernetes.io/name": name,
	}
}

func rendererObjectMeta(stack *v1alpha1.MonitoringStack, name, component string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:            name,
		Namespace:       stack.Namespace,
		Labels:          labelsFor(stack.Name, component),
		OwnerReferences: ownerRefs(stack),
	}
}

func hardeningPodSecurityContext() *corev1.PodSecurityContext {
	nonRoot := true
	runAsUser := int64(65532)
	runAsGroup := int64(65532)
	fsGroup := int64(65532)
	seccomp := corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
	return &corev1.PodSecurityContext{
		RunAsNonRoot:   &nonRoot,
		RunAsUser:      &runAsUser,
		RunAsGroup:     &runAsGroup,
		FSGroup:        &fsGroup,
		SeccompProfile: &seccomp,
	}
}

func hardeningContainerSecurityContext() *corev1.SecurityContext {
	trueVal := true
	falseVal := false
	seccomp := corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
	appArmor := corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeRuntimeDefault}
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: &falseVal,
		Privileged:               &falseVal,
		ReadOnlyRootFilesystem:   &trueVal,
		RunAsNonRoot:             &trueVal,
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile:           &seccomp,
		AppArmorProfile:          &appArmor,
	}
}

func quantities(reqCPU, reqMem, limCPU, limMem string) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    parseQty(reqCPU),
			corev1.ResourceMemory: parseQty(reqMem),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    parseQty(limCPU),
			corev1.ResourceMemory: parseQty(limMem),
		},
	}
}

func parseQty(s string) resource.Quantity {
	q, err := resource.ParseQuantity(s)
	if err != nil {
		return resource.Quantity{}
	}
	return q
}

func boolPtr(b bool) *bool { return &b }

func int32Ptr(v int32) *int32 { return &v }

func componentResources(component string) corev1.ResourceRequirements {
	switch component {
	case ComponentGrafana:
		return quantities("100m", "128Mi", "500m", "512Mi")
	case ComponentPrometheus:
		return quantities("500m", "1Gi", "2", "4Gi")
	case ComponentLoki:
		return quantities("250m", "512Mi", "1", "1Gi")
	case ComponentTempo:
		return quantities("250m", "512Mi", "1", "1Gi")
	case ComponentAlertmanager:
		return quantities("50m", "64Mi", "200m", "256Mi")
	case ComponentTenantProxy:
		return quantities("50m", "64Mi", "200m", "256Mi")
	}
	return quantities("100m", "128Mi", "500m", "512Mi")
}

func componentReplicas(component string, backend v1alpha1.PrometheusBackend) int32 {
	if component == ComponentPrometheus && backend == v1alpha1.PrometheusBackendMimir {
		return 3
	}
	if component == ComponentTenantProxy {
		return 2
	}
	return 2
}

func componentStorage(component string, retentionDays int32) string {
	switch component {
	case ComponentGrafana:
		return "10Gi"
	case ComponentPrometheus:
		gi := (250*retentionDays + 29) / 30
		if gi < 1 {
			gi = 1
		}
		return fmt.Sprintf("%dGi", gi)
	case ComponentLoki:
		return "100Gi"
	case ComponentTempo:
		return "100Gi"
	case ComponentAlertmanager:
		return "5Gi"
	}
	return "10Gi"
}

// PrometheusStorageQuantity returns the Prometheus slot PVC size for the
// retention days (250Gi at the 30-day baseline, reduced proportionally, min 1Gi).
func PrometheusStorageQuantity(retentionDays int32) resource.Quantity {
	if retentionDays < 1 {
		retentionDays = 1
	}
	gi := (250*retentionDays + 29) / 30
	if gi < 1 {
		gi = 1
	}
	return parseQty(fmt.Sprintf("%dGi", gi))
}

func (r *StackRenderer) managedComponents(stack *v1alpha1.MonitoringStack) []string {
	var components []string
	if stack.Spec.GrafanaEnabled() {
		components = append(components, ComponentGrafana)
	}
	if stack.Spec.PrometheusEnabled() {
		components = append(components, ComponentPrometheus)
	}
	if stack.Spec.LokiEnabled() {
		components = append(components, ComponentLoki)
	}
	if stack.Spec.TempoEnabled() {
		components = append(components, ComponentTempo)
	}
	components = append(components, ComponentAlertmanager)
	return components
}

func (r *StackRenderer) renderManaged(stack *v1alpha1.MonitoringStack, out *RenderedStack) {
	components := r.managedComponents(stack)
	out.Components = components
	backend := stack.Spec.EffectivePrometheusBackend()
	retention := stack.Spec.EffectiveRetentionDays()
	owner := ownerRefs(stack)

	amConfigs := alertmanagerConfigs(stack.Spec.AlertingRules)
	if len(amConfigs) > 0 && len(r.Settings.AlertReceiverCIDRs) == 0 && len(r.Settings.AlertReceiverNamespaces) == 0 {
		out.AlertReceiverEgressConfigured = false
	}
	amCredentialSecrets := alertmanagerCredentialSecretNames(amConfigs)
	for _, component := range components {
		imageKey := component
		if component == ComponentPrometheus && backend == v1alpha1.PrometheusBackendMimir {
			imageKey = "mimir"
		}
		image := r.Settings.image(imageKey)
		port := PortBackendTLS
		probePath := "/-/ready"
		args := []string{}
		env := []corev1.EnvVar{}
		mounts := []corev1.VolumeMount{}
		volumes := []corev1.Volume{}
		automount := false
		dataPath := "/data"

		tlsSecret := ComponentTLSSecretName(stack.Name, component)
		tlsMount := corev1.VolumeMount{Name: "tls", MountPath: "/etc/tls", ReadOnly: true}
		tlsVolume := corev1.Volume{Name: "tls", VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: tlsSecret},
		}}

		switch component {
		case ComponentGrafana:
			port = PortGrafana
			probePath = "/api/health"
			dataPath = "/var/lib/grafana"
			adminSecret := GrafanaAdminSecretName(stack.Name)
			args = []string{"--homepath=/usr/share/grafana"}
			env = []corev1.EnvVar{
				{Name: "GF_SECURITY_ADMIN_PASSWORD__FILE", Value: "/etc/grafana-admin/admin-password"},
				{Name: "GF_SERVER_PROTOCOL", Value: "https"},
				{Name: "GF_SERVER_HTTP_PORT", Value: strconv.Itoa(int(port))},
				{Name: "GF_SERVER_CERT_FILE", Value: "/etc/tls/tls.crt"},
				{Name: "GF_SERVER_CERT_KEY", Value: "/etc/tls/tls.key"},
			}
			mounts = append(mounts, tlsMount,
				corev1.VolumeMount{Name: "grafana-admin", MountPath: "/etc/grafana-admin", ReadOnly: true})
			volumes = append(volumes, tlsVolume, corev1.Volume{
				Name: "grafana-admin",
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{SecretName: adminSecret},
				},
			})
		case ComponentPrometheus:
			cfgName := ComponentServiceName(stack.Name, ComponentPrometheus) + "-config"
			if backend == v1alpha1.PrometheusBackendMimir {
				args = []string{
					"--target=all",
					"--config.file=/etc/mimir/mimir.yaml",
				}
				if r.Settings.MimirObjectStoreCredentialsSecret != "" {
					accessKey := r.Settings.MimirObjectStoreAccessKeyKey
					if accessKey == "" {
						accessKey = "access-key-id"
					}
					secretKey := r.Settings.MimirObjectStoreSecretKeyKey
					if secretKey == "" {
						secretKey = "secret-access-key"
					}
					args = append(args, "--config.expand-env=true")
					env = append(env,
						corev1.EnvVar{Name: "MIMIR_S3_ACCESS_KEY_ID", ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: r.Settings.MimirObjectStoreCredentialsSecret}, Key: accessKey},
						}},
						corev1.EnvVar{Name: "MIMIR_S3_SECRET_ACCESS_KEY", ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: r.Settings.MimirObjectStoreCredentialsSecret}, Key: secretKey},
						}},
					)
				}
				mounts = append(mounts, tlsMount,
					corev1.VolumeMount{Name: "config", MountPath: "/etc/mimir", ReadOnly: true},
					corev1.VolumeMount{Name: "rules", MountPath: "/etc/mimir/rules", ReadOnly: true})
				volumes = append(volumes, tlsVolume,
					corev1.Volume{
						Name: "config", VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{Name: cfgName},
								Items:                []corev1.KeyToPath{{Key: "mimir.yaml", Path: "mimir.yaml"}},
							},
						},
					},
					corev1.Volume{
						Name: "rules", VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{Name: RulesConfigMapName(stack.Name)},
								Optional:             boolPtr(true),
							},
						},
					},
				)
				probePath = "/ready"
			} else {
				args = []string{
					fmt.Sprintf("--storage.tsdb.retention.time=%dd", retention),
					"--web.listen-address=:8446",
					"--storage.tsdb.path=/data",
					"--config.file=/etc/prometheus/prometheus.yml",
					"--web.config.file=/etc/prometheus/web-config.yml",
					"--web.enable-lifecycle",
				}
				mounts = append(mounts, tlsMount,
					corev1.VolumeMount{Name: "config", MountPath: "/etc/prometheus", ReadOnly: true},
					corev1.VolumeMount{Name: "rules", MountPath: "/etc/prometheus/rules", ReadOnly: true})
				volumes = append(volumes, tlsVolume,
					corev1.Volume{Name: "config", VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: cfgName},
						},
					}},
					corev1.Volume{Name: "rules", VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: RulesConfigMapName(stack.Name)},
							Optional:             boolPtr(true),
						},
					}},
				)
				probePath = "/-/ready"
			}
		case ComponentLoki:
			cfgName := ComponentServiceName(stack.Name, ComponentLoki) + "-config"
			args = []string{"--config.file=/etc/loki/loki.yaml"}
			mounts = append(mounts, tlsMount,
				corev1.VolumeMount{Name: "config", MountPath: "/etc/loki", ReadOnly: true})
			volumes = append(volumes, tlsVolume, corev1.Volume{
				Name: "config", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: cfgName},
						Items:                []corev1.KeyToPath{{Key: "loki.yaml", Path: "loki.yaml"}},
					},
				},
			})
			probePath = "/ready"
		case ComponentTempo:
			cfgName := ComponentServiceName(stack.Name, ComponentTempo) + "-config"
			args = []string{"--config.file=/etc/tempo/tempo.yaml"}
			mounts = append(mounts, tlsMount,
				corev1.VolumeMount{Name: "config", MountPath: "/etc/tempo", ReadOnly: true})
			volumes = append(volumes, tlsVolume, corev1.Volume{
				Name: "config", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: cfgName},
						Items:                []corev1.KeyToPath{{Key: "tempo.yaml", Path: "tempo.yaml"}},
					},
				},
			})
			probePath = "/ready"
		case ComponentAlertmanager:
			args = []string{
				"--config.file=/etc/alertmanager/config/alertmanager.yaml",
				"--web.config.file=/etc/alertmanager/web/web-config.yml",
				"--web.listen-address=:8446",
				"--storage.path=/data",
				"--web.enable-lifecycle",
			}
			mounts = append(mounts, tlsMount,
				corev1.VolumeMount{Name: "alertmanager-config", MountPath: "/etc/alertmanager/config", ReadOnly: true},
				corev1.VolumeMount{Name: "alertmanager-web", MountPath: "/etc/alertmanager/web", ReadOnly: true})
			volumes = append(volumes, tlsVolume,
				corev1.Volume{Name: "alertmanager-config", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: AlertmanagerConfigMapName(stack.Name)},
						Items:                []corev1.KeyToPath{{Key: AlertmanagerConfigDataKey, Path: "alertmanager.yaml"}},
						Optional:             boolPtr(true),
					},
				}},
				corev1.Volume{Name: "alertmanager-web", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: ComponentServiceName(stack.Name, ComponentAlertmanager) + "-web-config"},
						Items:                []corev1.KeyToPath{{Key: "web-config.yml", Path: "web-config.yml"}},
					},
				}},
			)
			for _, secName := range amCredentialSecrets {
				volName := "am-secret-" + secName
				volumes = append(volumes, corev1.Volume{
					Name: volName,
					VolumeSource: corev1.VolumeSource{
						Secret: &corev1.SecretVolumeSource{SecretName: secName},
					},
				})
				mounts = append(mounts, corev1.VolumeMount{
					Name: volName, MountPath: "/etc/alertmanager/secrets/" + secName, ReadOnly: true,
				})
			}
			probePath = "/-/ready"
		}
		mounts = append(mounts, corev1.VolumeMount{Name: "data", MountPath: dataPath})

		storage := componentStorage(component, retention)
		if component == ComponentPrometheus && backend == v1alpha1.PrometheusBackendMimir {
			storage = "200Gi"
		}
		sts := r.renderStatefulSet(stack, component, image, componentReplicas(component, backend), port, probePath, args, env, mounts, volumes, storage)
		out.StatefulSets = append(out.StatefulSets, sts)
		out.Services = append(out.Services, r.renderComponentService(stack, component, port))
		out.ServiceAccounts = append(out.ServiceAccounts, &corev1.ServiceAccount{
			TypeMeta:                     metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"},
			ObjectMeta:                   rendererObjectMeta(stack, ComponentServiceName(stack.Name, component), component),
			AutomountServiceAccountToken: boolPtr(automount),
		})
		out.PodDisruptionBudgets = append(out.PodDisruptionBudgets, renderPDB(stack, component))
		out.Endpoints[component] = fmt.Sprintf("https://%s.%s.svc.cluster.local:%d", ComponentServiceName(stack.Name, component), stack.Namespace, port)
	}
	out.ConfigMaps = append(out.ConfigMaps, renderComponentConfigMaps(stack, backend, components, r.Settings)...)
	// Alertmanager endpoint is internal; managed backend URLs for the proxy.
	out.ManagedBackends[ComponentPrometheus] = out.Endpoints[ComponentPrometheus]
	out.ManagedBackends[ComponentLoki] = out.Endpoints[ComponentLoki]
	out.ManagedBackends[ComponentTempo] = out.Endpoints[ComponentTempo]
	out.NetworkPolicies = append(out.NetworkPolicies, r.renderNetworkPolicies(stack, components, out, owner)...)
}

func (r *StackRenderer) renderAttach(stack *v1alpha1.MonitoringStack, out *RenderedStack) {
	out.Components = []string{ComponentTenantProxy}
	// Attach mode renders no Grafana/Prometheus/Loki/Tempo/Alertmanager
	// workloads and never deploys a fallback stack (BR2.1/BR2.2).
	if stack.Spec.GrafanaEnabled() && stack.Spec.Grafana != nil && stack.Spec.Grafana.Endpoint != "" {
		out.Endpoints[ComponentGrafana] = stack.Spec.Grafana.Endpoint
	}
	if stack.Spec.PrometheusEnabled() && stack.Spec.Prometheus != nil && stack.Spec.Prometheus.Endpoint != "" {
		out.Endpoints[ComponentPrometheus] = stack.Spec.Prometheus.Endpoint
		out.ManagedBackends[ComponentPrometheus] = stack.Spec.Prometheus.Endpoint
	}
	if stack.Spec.LokiEnabled() && stack.Spec.Loki != nil && stack.Spec.Loki.Endpoint != "" {
		out.Endpoints[ComponentLoki] = stack.Spec.Loki.Endpoint
		out.ManagedBackends[ComponentLoki] = stack.Spec.Loki.Endpoint
	}
	if stack.Spec.TempoEnabled() && stack.Spec.Tempo != nil && stack.Spec.Tempo.Endpoint != "" {
		out.Endpoints[ComponentTempo] = stack.Spec.Tempo.Endpoint
		out.ManagedBackends[ComponentTempo] = stack.Spec.Tempo.Endpoint
	}
}

// AlertmanagerWebConfigMapName returns the per-stack Alertmanager web TLS
// config ConfigMap name.
func AlertmanagerWebConfigMapName(stackName string) string {
	return ComponentServiceName(stackName, ComponentAlertmanager) + "-web-config"
}

func alertmanagerConfigs(raw []runtime.RawExtension) []AlertmanagerConfig {
	_, configs, err := ParseAlertingInputs(raw)
	if err != nil {
		return nil
	}
	return configs
}

func alertmanagerCredentialSecretNames(configs []AlertmanagerConfig) []string {
	set := map[string]bool{}
	for _, cfg := range configs {
		if cfg.CredentialSecretRef != nil && strings.TrimSpace(cfg.CredentialSecretRef.Name) != "" {
			set[cfg.CredentialSecretRef.Name] = true
		}
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func prometheusConfigYAML(stackName, namespace string) string {
	return fmt.Sprintf(`global:
  scrape_interval: 30s
rule_files:
  - /etc/prometheus/rules/*.yaml
alerting:
  alertmanagers:
    - scheme: https
      tls_config:
        ca_file: /etc/tls/ca.crt
        cert_file: /etc/tls/tls.crt
        key_file: /etc/tls/tls.key
      static_configs:
        - targets:
            - "monitoring-stack-%s-alertmanager.%s.svc.cluster.local:8446"
scrape_configs: []
`, stackName, namespace)
}

const webTLSConfigYAML = `tls_server_config:
  cert_file: /etc/tls/tls.crt
  key_file: /etc/tls/tls.key
`

func mimirObjectStoreConfig(settings OperatorSettings, stackName string) (endpoint, bucket, region string, insecure bool) {
	endpoint = settings.MimirObjectStoreEndpoint
	if endpoint == "" {
		endpoint = "s3.amazonaws.com"
	}
	bucket = settings.MimirObjectStoreBucket
	if bucket == "" {
		bucket = ComponentServiceName(stackName, ComponentPrometheus)
	}
	region = settings.MimirObjectStoreRegion
	if region == "" {
		region = "us-east-1"
	}
	return endpoint, bucket, region, settings.MimirObjectStoreInsecure
}

func mimirConfigYAML(settings OperatorSettings, stackName string) string {
	endpoint, bucket, region, insecure := mimirObjectStoreConfig(settings, stackName)
	s3 := fmt.Sprintf(`    s3:
      endpoint: %q
      bucket_name: %q
      region: %q
      insecure: %t`, endpoint, bucket, region, insecure)
	if settings.MimirObjectStoreCredentialsSecret != "" {
		s3 += `
      access_key_id: "${MIMIR_S3_ACCESS_KEY_ID}"
      secret_access_key: "${MIMIR_S3_SECRET_ACCESS_KEY}"`
	}
	return fmt.Sprintf(`target: all
multitenancy_enabled: false
server:
  http_listen_port: 8446
  grpc_listen_port: 9095
  http_tls_config:
    cert_file: /etc/tls/tls.crt
    key_file: /etc/tls/tls.key
common:
  storage:
    backend: s3
%s
blocks_storage:
  tsdb:
    dir: /data/tsdb
ruler:
  rule_path: /data/ruler
  rule_files:
    - /etc/mimir/rules/*.yaml
ingester:
  ring:
    replication_factor: 3
    num_tokens: 512
    kvstore:
      store: memberlist
distributor:
  ring:
    kvstore:
      store: memberlist
`, s3)
}

const lokiConfigYAML = `auth_enabled: false
server:
  http_listen_port: 8446
  http_tls_config:
    cert_file: /etc/tls/tls.crt
    key_file: /etc/tls/tls.key
common:
  path_prefix: /data/loki
  storage:
    filesystem:
      chunks_directory: /data/loki/chunks
      rules_directory: /data/loki/rules
  replication_factor: 1
  ring:
    kvstore:
      store: inmemory
schema_config:
  configs:
    - from: 2024-01-01
      store: tsdb
      object_store: filesystem
      schema: v13
      index:
        prefix: index_
        period: 24h
`

const tempoConfigYAML = `server:
  http_listen_port: 8446
  http_tls_config:
    cert_file: /etc/tls/tls.crt
    key_file: /etc/tls/tls.key
storage:
  trace:
    backend: local
    local:
      path: /data/tempo
`

func renderComponentConfigMaps(stack *v1alpha1.MonitoringStack, backend v1alpha1.PrometheusBackend, components []string, settings OperatorSettings) []*corev1.ConfigMap {
	owner := ownerRefs(stack)
	var out []*corev1.ConfigMap
	for _, component := range components {
		switch component {
		case ComponentPrometheus:
			name := ComponentServiceName(stack.Name, ComponentPrometheus) + "-config"
			data := map[string]string{"web-config.yml": webTLSConfigYAML}
			if backend == v1alpha1.PrometheusBackendMimir {
				data["mimir.yaml"] = mimirConfigYAML(settings, stack.Name)
			} else {
				data["prometheus.yml"] = prometheusConfigYAML(stack.Name, stack.Namespace)
			}
			out = append(out, &corev1.ConfigMap{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
				ObjectMeta: metav1.ObjectMeta{
					Name: name, Namespace: stack.Namespace,
					Labels: labelsFor(stack.Name, ComponentPrometheus), OwnerReferences: owner,
				},
				Data: data,
			})
		case ComponentLoki:
			out = append(out, &corev1.ConfigMap{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
				ObjectMeta: metav1.ObjectMeta{
					Name: ComponentServiceName(stack.Name, ComponentLoki) + "-config", Namespace: stack.Namespace,
					Labels: labelsFor(stack.Name, ComponentLoki), OwnerReferences: owner,
				},
				Data: map[string]string{"loki.yaml": lokiConfigYAML},
			})
		case ComponentTempo:
			out = append(out, &corev1.ConfigMap{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
				ObjectMeta: metav1.ObjectMeta{
					Name: ComponentServiceName(stack.Name, ComponentTempo) + "-config", Namespace: stack.Namespace,
					Labels: labelsFor(stack.Name, ComponentTempo), OwnerReferences: owner,
				},
				Data: map[string]string{"tempo.yaml": tempoConfigYAML},
			})
		case ComponentAlertmanager:
			out = append(out, &corev1.ConfigMap{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
				ObjectMeta: metav1.ObjectMeta{
					Name: AlertmanagerWebConfigMapName(stack.Name), Namespace: stack.Namespace,
					Labels: labelsFor(stack.Name, ComponentAlertmanager), OwnerReferences: owner,
				},
				Data: map[string]string{"web-config.yml": webTLSConfigYAML},
			})
		}
	}
	return out
}

func (r *StackRenderer) renderStatefulSet(stack *v1alpha1.MonitoringStack, component, image string, replicas, port int32, probePath string, args []string, env []corev1.EnvVar, mounts []corev1.VolumeMount, volumes []corev1.Volume, storage string) *appsv1.StatefulSet {
	name := ComponentServiceName(stack.Name, component)
	storageClass := r.Settings.StorageClassName
	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Labels: labelsFor(stack.Name, component)},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: parseQty(storage)},
			},
		},
	}
	if storageClass != "" {
		pvc.Spec.StorageClassName = &storageClass
	}
	labels := labelsFor(stack.Name, component)
	return &appsv1.StatefulSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       stack.Namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs(stack),
		},
		Spec: appsv1.StatefulSetSpec{
			ServiceName:          name,
			Replicas:             int32Ptr(replicas),
			RevisionHistoryLimit: int32Ptr(5),
			Selector:             &metav1.LabelSelector{MatchLabels: labels},
			UpdateStrategy: appsv1.StatefulSetUpdateStrategy{
				Type: appsv1.RollingUpdateStatefulSetStrategyType,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					ServiceAccountName:           name,
					AutomountServiceAccountToken: boolPtr(false),
					SecurityContext:              hardeningPodSecurityContext(),
					Affinity:                     antiAffinity(labels),
					Containers: []corev1.Container{{
						Name:            component,
						Image:           image,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Args:            args,
						Env:             env,
						Ports:           []corev1.ContainerPort{{Name: "https", ContainerPort: port, Protocol: corev1.ProtocolTCP}},
						SecurityContext: hardeningContainerSecurityContext(),
						Resources:       componentResources(component),
						VolumeMounts:    mounts,
						LivenessProbe:   httpsProbe(probePath, port),
						ReadinessProbe:  httpsProbe(probePath, port),
					}},
					Volumes: volumes,
				},
			},
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{pvc},
		},
	}
}

func httpsProbe(path string, port int32) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromInt32(port), Scheme: corev1.URISchemeHTTPS},
		},
		InitialDelaySeconds: 5,
		PeriodSeconds:       10,
		TimeoutSeconds:      3,
		FailureThreshold:    3,
	}
}

func antiAffinity(labels map[string]string) *corev1.Affinity {
	return &corev1.Affinity{
		PodAntiAffinity: &corev1.PodAntiAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
				Weight: 100,
				PodAffinityTerm: corev1.PodAffinityTerm{
					TopologyKey:   "kubernetes.io/hostname",
					LabelSelector: &metav1.LabelSelector{MatchLabels: labels},
				},
			}},
		},
	}
}

func (r *StackRenderer) renderComponentService(stack *v1alpha1.MonitoringStack, component string, port int32) *corev1.Service {
	name := ComponentServiceName(stack.Name, component)
	labels := labelsFor(stack.Name, component)
	return &corev1.Service{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       stack.Namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs(stack),
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: labels,
			Ports: []corev1.ServicePort{{
				Name:       "https",
				Port:       port,
				TargetPort: intstr.FromInt32(port),
				Protocol:   corev1.ProtocolTCP,
			}},
		},
	}
}

func renderPDB(stack *v1alpha1.MonitoringStack, component string) *policyv1.PodDisruptionBudget {
	name := ComponentServiceName(stack.Name, component)
	labels := labelsFor(stack.Name, component)
	minAvailable := intstr.FromInt(1)
	return &policyv1.PodDisruptionBudget{
		TypeMeta: metav1.TypeMeta{APIVersion: "policy/v1", Kind: "PodDisruptionBudget"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       stack.Namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs(stack),
		},
		Spec: policyv1.PodDisruptionBudgetSpec{
			MinAvailable: &minAvailable,
			Selector:     &metav1.LabelSelector{MatchLabels: labels},
		},
	}
}

func (r *StackRenderer) renderProxy(stack *v1alpha1.MonitoringStack, out *RenderedStack) {
	stackName, namespace := stack.Name, stack.Namespace
	component := ComponentTenantProxy
	name := ComponentServiceName(stackName, component)
	labels := labelsFor(stackName, component)
	image := r.Settings.image("operator-core")
	tlsSecret := ComponentTLSSecretName(stackName, component)
	caSecret := StackCASecretName(stackName)
	tokenSecret := TenantProxyTokenSecretName(stackName)

	args := []string{
		"--mode=tenant-query-proxy",
		fmt.Sprintf("--proxy-listen-address=:%d", PortProxy),
		"--proxy-config=/etc/proxy/config.yaml",
		"--proxy-tenancy-ca-file=/etc/proxy/tenancy-ca/ca.crt",
	}
	tenancyCAName := TenancyCAConfigMapName(stackName)
	volumes := []corev1.Volume{
		{Name: "tls", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: tlsSecret}}},
		{Name: "proxy-config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: name + "-config"},
			Items:                []corev1.KeyToPath{{Key: "config.yaml", Path: "config.yaml"}},
		}}},
		{Name: "tenancy-ca", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: tenancyCAName},
			Items:                []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}},
		}}},
	}
	mounts := []corev1.VolumeMount{
		{Name: "tls", MountPath: "/etc/tls", ReadOnly: true},
		{Name: "proxy-config", MountPath: "/etc/proxy", ReadOnly: true},
		{Name: "tenancy-ca", MountPath: "/etc/proxy/tenancy-ca", ReadOnly: true},
	}
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeAttach {
		volumes = append(volumes, corev1.Volume{Name: "attach-ca", VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: v1alpha1.MonitoringStackCredentialSecretName,
				Items:      []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}},
				Optional:   boolPtr(true),
			},
		}})
		mounts = append(mounts, corev1.VolumeMount{Name: "attach-ca", MountPath: "/etc/attach-ca", ReadOnly: true})
	} else {
		volumes = append(volumes, corev1.Volume{Name: "stack-ca", VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: caSecret},
		}})
		mounts = append(mounts, corev1.VolumeMount{Name: "stack-ca", MountPath: "/etc/stack-ca", ReadOnly: true})
	}

	annotations := map[string]string{}
	deploy := &appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs(stack),
		},
		Spec: appsv1.DeploymentSpec{
			Replicas:             int32Ptr(componentReplicas(component, stack.Spec.EffectivePrometheusBackend())),
			RevisionHistoryLimit: int32Ptr(5),
			Selector:             &metav1.LabelSelector{MatchLabels: labels},
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RollingUpdateDeploymentStrategyType,
				RollingUpdate: &appsv1.RollingUpdateDeployment{
					MaxUnavailable: &intstr.IntOrString{Type: intstr.Int, IntVal: 0},
					MaxSurge:       &intstr.IntOrString{Type: intstr.Int, IntVal: 1},
				},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: annotations},
				Spec: corev1.PodSpec{
					ServiceAccountName:           name,
					AutomountServiceAccountToken: boolPtr(true),
					SecurityContext:              hardeningPodSecurityContext(),
					Affinity:                     antiAffinity(labels),
					Containers: []corev1.Container{{
						Name:            component,
						Image:           image,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Args:            args,
						Ports:           []corev1.ContainerPort{{Name: "https", ContainerPort: PortProxy, Protocol: corev1.ProtocolTCP}},
						SecurityContext: hardeningContainerSecurityContext(),
						Resources:       componentResources(component),
						VolumeMounts:    mounts,
						LivenessProbe:   httpsProbe("/healthz", PortProxy),
						ReadinessProbe:  httpsProbe("/readyz", PortProxy),
					}},
					Volumes: volumes,
				},
			},
		},
	}
	out.Deployments = append(out.Deployments, deploy)
	out.Services = append(out.Services, &corev1.Service{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs(stack),
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: labels,
			Ports: []corev1.ServicePort{{
				Name:       "https",
				Port:       PortProxySvc,
				TargetPort: intstr.FromInt32(PortProxy),
				Protocol:   corev1.ProtocolTCP,
			}},
		},
	})
	out.ServiceAccounts = append(out.ServiceAccounts, &corev1.ServiceAccount{
		TypeMeta:                     metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"},
		ObjectMeta:                   rendererObjectMeta(stack, name, component),
		AutomountServiceAccountToken: boolPtr(true),
	})
	out.PodDisruptionBudgets = append(out.PodDisruptionBudgets, renderPDB(stack, component))

	// Proxy config (non-secret endpoints and CA paths).
	cfgData := map[string]string{
		"mode":        string(stack.Spec.Mode),
		"stack":       stackName,
		"namespace":   namespace,
		"caSecret":    caSecret,
		"tokenSecret": tokenSecret,
	}
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeAttach {
		cfgData["attachCA"] = "/etc/attach-ca/ca.crt"
	} else {
		cfgData["stackCA"] = "/etc/stack-ca/ca.crt"
	}
	for backend, endpoint := range out.ManagedBackends {
		cfgData["backend."+backend] = endpoint
	}
	keys := make([]string, 0, len(cfgData))
	for k := range cfgData {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var cfgYAML strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&cfgYAML, "%s: %q\n", k, cfgData[k])
	}
	out.ConfigMaps = append(out.ConfigMaps, &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            name + "-config",
			Namespace:       namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs(stack),
		},
		Data: map[string]string{"config.yaml": cfgYAML.String()},
	}, &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            tenancyCAName,
			Namespace:       namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs(stack),
		},
		Data: map[string]string{"ca.crt": string(r.TenancyCAPEM)},
	})

	// Per-stack proxy RBAC: shared read-only ClusterRole binding + token Secret Role.
	out.Roles = append(out.Roles, &rbacv1.Role{
		TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            name + "-token",
			Namespace:       namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs(stack),
		},
		Rules: []rbacv1.PolicyRule{{
			APIGroups:     []string{""},
			Resources:     []string{"secrets"},
			ResourceNames: []string{tokenSecret},
			Verbs:         []string{"get"},
		}},
	})
	out.RoleBindings = append(out.RoleBindings,
		&rbacv1.RoleBinding{
			TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            name + "-token",
				Namespace:       namespace,
				Labels:          labels,
				OwnerReferences: ownerRefs(stack),
			},
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: name + "-token"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: namespace}},
		},
		&rbacv1.RoleBinding{
			TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            name,
				Namespace:       namespace,
				Labels:          labels,
				OwnerReferences: ownerRefs(stack),
			},
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "monitoring-stack-tenant-proxy"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: namespace}},
		},
	)

	proxyPolicy, configured := r.renderProxyNetworkPolicy(stack, out)
	out.NetworkPolicies = append(out.NetworkPolicies, proxyPolicy)
	if !configured {
		out.ProxyIngressConfigured = false
	}
	// Attach mode still gets a default-deny policy for the proxy.
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeAttach {
		out.NetworkPolicies = append(out.NetworkPolicies, renderDefaultDeny(stack))
	}
}

func (r *StackRenderer) renderNetworkPolicies(stack *v1alpha1.MonitoringStack, components []string, out *RenderedStack, owner []metav1.OwnerReference) []*networkingv1.NetworkPolicy {
	policies := []*networkingv1.NetworkPolicy{renderDefaultDeny(stack)}
	managerNS := r.Settings.OperatorNamespace
	if managerNS == "" {
		managerNS = "monitoring-system"
	}
	// Grafana ingress/egress policy.
	grafanaSel := labelsFor(stack.Name, ComponentGrafana)
	proxySel := labelsFor(stack.Name, ComponentTenantProxy)
	backends := backendComponents(components)
	grafanaPolicy := &networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            ComponentServiceName(stack.Name, ComponentGrafana) + "-allow",
			Namespace:       stack.Namespace,
			Labels:          labelsFor(stack.Name, ComponentGrafana),
			OwnerReferences: owner,
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: grafanaSel},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{
					{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": managerNS}},
						PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "operator-core", "app.kubernetes.io/component": "manager"}}},
					{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"monitoring.platform.io/dashboard-consumer": "true"}}},
				},
				Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortGrafana)},
			}},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				dnsEgressRule(),
				{
					To:    []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: proxySel}}},
					Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortProxy)},
				},
				{
					To:    []networkingv1.NetworkPolicyPeer{backendPeer(backends, stack.Name)},
					Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortBackendTLS)},
				},
			},
		},
	}
	policies = append(policies, grafanaPolicy)
	// Backends ingress from manager, grafana and proxy pods on 8446.
	if len(backends) > 0 {
		policies = append(policies, &networkingv1.NetworkPolicy{
			TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            ComponentServiceName(stack.Name, ComponentPrometheus) + "-backends",
				Namespace:       stack.Namespace,
				Labels:          labelsFor(stack.Name, "backends"),
				OwnerReferences: owner,
			},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
					Key: LabelComponent, Operator: metav1.LabelSelectorOpIn, Values: backends,
				}}, MatchLabels: map[string]string{LabelManagedBy: ManagedByValue, LabelStack: stack.Name}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{{
					From: []networkingv1.NetworkPolicyPeer{
						{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": managerNS}},
							PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "operator-core", "app.kubernetes.io/component": "manager"}}},
						{PodSelector: &metav1.LabelSelector{MatchLabels: labelsFor(stack.Name, ComponentGrafana)}},
						{PodSelector: &metav1.LabelSelector{MatchLabels: proxySel}},
						// U4 OTel collectors push telemetry from any namespace.
						{NamespaceSelector: &metav1.LabelSelector{},
							PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "otel-collector"}}},
					},
					Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortBackendTLS)},
				}},
				Egress: []networkingv1.NetworkPolicyEgressRule{
					dnsEgressRule(),
					// Prometheus/Mimir delivers alerts to the stack Alertmanager.
					{
						To:    []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: labelsFor(stack.Name, ComponentAlertmanager)}}},
						Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortBackendTLS)},
					},
				},
			},
		})
	}
	// Alertmanager: ingress from stack Prometheus on 8446; egress DNS plus
	// configured receiver destinations (fail-closed when none configured).
	amEgress := []networkingv1.NetworkPolicyEgressRule{dnsEgressRule()}
	receiverPeers := r.alertReceiverPeers(stack)
	if len(receiverPeers) > 0 {
		// Receiver ports vary (webhook/PagerDuty/Slack/email relays); allow
		// all ports only to the explicitly allowlisted receiver peers.
		amEgress = append(amEgress, networkingv1.NetworkPolicyEgressRule{
			To: receiverPeers,
		})
	}
	policies = append(policies, &networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            ComponentServiceName(stack.Name, ComponentAlertmanager) + "-allow",
			Namespace:       stack.Namespace,
			Labels:          labelsFor(stack.Name, ComponentAlertmanager),
			OwnerReferences: owner,
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: labelsFor(stack.Name, ComponentAlertmanager)},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{
					{PodSelector: &metav1.LabelSelector{MatchLabels: labelsFor(stack.Name, ComponentPrometheus)}},
					// Operator manager reloads Alertmanager config via
					// POST /-/reload over HTTPS on 8446.
					{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": managerNS}},
						PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "operator-core", "app.kubernetes.io/component": "manager"}}},
				},
				Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortBackendTLS)},
			}},
			Egress: amEgress,
		},
	})
	return policies
}

func (r *StackRenderer) alertReceiverPeers(stack *v1alpha1.MonitoringStack) []networkingv1.NetworkPolicyPeer {
	var peers []networkingv1.NetworkPolicyPeer
	for _, cidr := range r.Settings.AlertReceiverCIDRs {
		peers = append(peers, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr}})
	}
	for _, ns := range r.Settings.AlertReceiverNamespaces {
		nsCopy := ns
		peers = append(peers, networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": nsCopy}},
		})
	}
	_ = stack
	return peers
}

func backendComponents(components []string) []string {
	allowed := map[string]bool{ComponentPrometheus: true, ComponentLoki: true, ComponentTempo: true}
	var out []string
	for _, c := range components {
		if allowed[c] {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

func renderDefaultDeny(stack *v1alpha1.MonitoringStack) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            ComponentServiceName(stack.Name, "default-deny"),
			Namespace:       stack.Namespace,
			Labels:          map[string]string{LabelManagedBy: ManagedByValue, LabelStack: stack.Name},
			OwnerReferences: ownerRefs(stack),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{LabelManagedBy: ManagedByValue, LabelStack: stack.Name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
		},
	}
}

func (r *StackRenderer) renderProxyNetworkPolicy(stack *v1alpha1.MonitoringStack, out *RenderedStack) (*networkingv1.NetworkPolicy, bool) {
	settings := r.Settings
	proxySel := labelsFor(stack.Name, ComponentTenantProxy)
	managerNS := settings.OperatorNamespace
	if managerNS == "" {
		managerNS = "monitoring-system"
	}
	configured := true
	var ingressPeers []networkingv1.NetworkPolicyPeer
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
		// Managed mode: only the stack Grafana pods may call the proxy.
		ingressPeers = append(ingressPeers, networkingv1.NetworkPolicyPeer{
			PodSelector: &metav1.LabelSelector{MatchLabels: labelsFor(stack.Name, ComponentGrafana)},
		})
	} else {
		if len(settings.AttachGrafanaCIDRs) == 0 && len(settings.AttachGrafanaNamespaces) == 0 && !settings.AttachGrafanaNSSel {
			configured = false
		}
		for _, cidr := range settings.AttachGrafanaCIDRs {
			ingressPeers = append(ingressPeers, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr}})
		}
		for _, ns := range settings.AttachGrafanaNamespaces {
			ingressPeers = append(ingressPeers, networkingv1.NetworkPolicyPeer{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": ns}},
			})
		}
		if settings.AttachGrafanaNSSel {
			ingressPeers = append(ingressPeers, networkingv1.NetworkPolicyPeer{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"monitoring.platform.io/attach-grafana-source": "true"}},
			})
		}
	}

	egress := []networkingv1.NetworkPolicyEgressRule{
		dnsEgressRule(),
		apiServerEgressRule(settings),
		{
			To: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": managerNS}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "operator-core", "app.kubernetes.io/component": "manager"}},
			}},
			Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortTenancyAPIP)},
		},
	}
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
		backends := backendComponents(r.managedComponents(stack))
		if len(backends) > 0 {
			egress = append(egress, networkingv1.NetworkPolicyEgressRule{
				To:    []networkingv1.NetworkPolicyPeer{backendPeer(backends, stack.Name)},
				Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortBackendTLS)},
			})
		}
	} else {
		// Attach endpoint egress uses the validated endpoint ports from spec.
		ports := attachEndpointPorts(stack.Spec)
		if len(settings.AttachEndpointCIDRs) > 0 && len(ports) > 0 {
			for _, cidr := range settings.AttachEndpointCIDRs {
				egress = append(egress, networkingv1.NetworkPolicyEgressRule{
					To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: cidr}}},
					Ports: ports,
				})
			}
		}
		for _, ns := range settings.AttachEndpointNamespaces {
			if len(ports) == 0 {
				break
			}
			egress = append(egress, networkingv1.NetworkPolicyEgressRule{
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": ns}},
				}},
				Ports: ports,
			})
		}
	}

	policy := &networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            ComponentServiceName(stack.Name, ComponentTenantProxy) + "-allow",
			Namespace:       stack.Namespace,
			Labels:          labelsFor(stack.Name, ComponentTenantProxy),
			OwnerReferences: ownerRefs(stack),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: proxySel},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Egress:      egress,
		},
	}
	if len(ingressPeers) > 0 && configured {
		policy.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
			From:  ingressPeers,
			Ports: []networkingv1.NetworkPolicyPort{tcpPort(PortProxy)},
		}}
	}
	return policy, configured
}

func tcpPort(port int32) networkingv1.NetworkPolicyPort {
	proto := corev1.ProtocolTCP
	p := intstr.FromInt32(port)
	return networkingv1.NetworkPolicyPort{Protocol: &proto, Port: &p}
}

func dnsEgressRule() networkingv1.NetworkPolicyEgressRule {
	udp := corev1.ProtocolUDP
	tcp := corev1.ProtocolTCP
	port53 := intstr.FromInt(53)
	return networkingv1.NetworkPolicyEgressRule{
		To: []networkingv1.NetworkPolicyPeer{{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}},
		}},
		Ports: []networkingv1.NetworkPolicyPort{
			{Protocol: &udp, Port: &port53},
			{Protocol: &tcp, Port: &port53},
		},
	}
}

func apiServerEgressRule(settings OperatorSettings) networkingv1.NetworkPolicyEgressRule {
	var peers []networkingv1.NetworkPolicyPeer
	for _, cidr := range settings.ServiceCIDRs {
		peers = append(peers, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr}})
	}
	for _, cidr := range settings.ControlPlaneCIDRs {
		peers = append(peers, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr}})
	}
	return networkingv1.NetworkPolicyEgressRule{
		To:    peers,
		Ports: []networkingv1.NetworkPolicyPort{tcpPort(443), tcpPort(6443)},
	}
}

func backendPeer(components []string, stackName string) networkingv1.NetworkPolicyPeer {
	return networkingv1.NetworkPolicyPeer{
		PodSelector: &metav1.LabelSelector{
			MatchLabels: map[string]string{LabelManagedBy: ManagedByValue, LabelStack: stackName},
			MatchExpressions: []metav1.LabelSelectorRequirement{{
				Key: LabelComponent, Operator: metav1.LabelSelectorOpIn, Values: components,
			}},
		},
	}
}

func attachEndpointPorts(spec v1alpha1.MonitoringStackSpec) []networkingv1.NetworkPolicyPort {
	seen := map[int32]bool{}
	var endpoints []string
	if spec.Prometheus != nil {
		endpoints = append(endpoints, spec.Prometheus.Endpoint)
	}
	if spec.Loki != nil {
		endpoints = append(endpoints, spec.Loki.Endpoint)
	}
	if spec.Tempo != nil {
		endpoints = append(endpoints, spec.Tempo.Endpoint)
	}
	for _, raw := range endpoints {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		port := int32(443)
		if p := u.Port(); p != "" {
			if n, perr := strconv.Atoi(p); perr == nil && n >= 1 && n <= 65535 {
				port = int32(n)
			}
		}
		seen[port] = true
	}
	var ports []int32
	for p := range seen {
		ports = append(ports, p)
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
	out := make([]networkingv1.NetworkPolicyPort, 0, len(ports))
	for _, p := range ports {
		out = append(out, tcpPort(p))
	}
	return out
}

// RenderSecrets sets stack ownership labels/ownerReferences on the generated
// credential Secrets (values are never logged or written to status).
func (r *StackRenderer) RenderSecrets(stack *v1alpha1.MonitoringStack, secrets ...*corev1.Secret) []*corev1.Secret {
	var out []*corev1.Secret
	for _, s := range secrets {
		if s == nil {
			continue
		}
		cp := s.DeepCopy()
		if cp.Namespace == "" {
			cp.Namespace = stack.Namespace
		}
		if cp.Labels == nil {
			cp.Labels = map[string]string{}
		}
		cp.Labels[LabelManagedBy] = ManagedByValue
		cp.Labels[LabelStack] = stack.Name
		if len(cp.OwnerReferences) == 0 {
			cp.OwnerReferences = ownerRefs(stack)
		}
		out = append(out, cp)
	}
	return out
}

// EnsureNamespaceFromStack is a small helper used by tests and reconciler.
func NamespacedName(stack *v1alpha1.MonitoringStack, name string) types.NamespacedName {
	return types.NamespacedName{Namespace: stack.Namespace, Name: name}
}
