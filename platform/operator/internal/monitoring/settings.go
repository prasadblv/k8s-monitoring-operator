package monitoring

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// DefaultStackConfigMapName is the operator ConfigMap carrying U3 stack
// settings. The documented keys are:
//   - stack.attachEndpointCIDRs / stack.attachEndpointNamespaces
//   - stack.attachGrafanaCIDRs / stack.attachGrafanaNamespaces /
//     stack.attachGrafanaNamespaceLabel
//   - stack.alertReceiverCIDRs / stack.alertReceiverNamespaces (Alertmanager
//     receiver egress allowlist; fail-closed when receiver routes exist and no
//     allowlist is configured)
//   - mimir.objectStore (non-empty enables the Mimir backend prerequisite;
//     optional s3://<bucket> shorthand) plus mimir.objectStore.endpoint,
//     .bucket, .region, .insecure, .credentialsSecret, .accessKeyIdKey,
//     .secretAccessKeyKey rendered into mimir.yaml
//   - stack.storageClassName
//   - stack.images.<component> (digest-pinned image overrides)
const DefaultStackConfigMapName = "operator-stack-config"

// OperatorSettings holds U3 operator-wide rendering and attach configuration.
type OperatorSettings struct {
	OperatorNamespace                 string
	StorageClassName                  string
	Images                            map[string]string
	MimirObjectStore                  bool
	MimirObjectStoreEndpoint          string
	MimirObjectStoreBucket            string
	MimirObjectStoreRegion            string
	MimirObjectStoreInsecure          bool
	MimirObjectStoreCredentialsSecret string
	MimirObjectStoreAccessKeyKey      string
	MimirObjectStoreSecretKeyKey      string
	AttachEndpointCIDRs               []string
	AttachEndpointNamespaces          []string
	AttachGrafanaCIDRs                []string
	AttachGrafanaNamespaces           []string
	AttachGrafanaNSSel                bool
	AlertReceiverCIDRs                []string
	AlertReceiverNamespaces           []string
	ServiceCIDRs                      []string
	ControlPlaneCIDRs                 []string
}

// DefaultOperatorSettings returns the air-gap-safe default settings: pinned
// local-mirror images, explicit control-plane/service CIDRs mirroring the
// static NetworkPolicies, and fail-closed attach configuration (no attach
// egress/ingress allowlist until configured).
func DefaultOperatorSettings() OperatorSettings {
	return OperatorSettings{
		Images:            defaultImages(),
		ServiceCIDRs:      []string{"10.96.0.0/12"},
		ControlPlaneCIDRs: []string{"172.31.0.0/16"},
	}
}

func defaultImages() map[string]string {
	return map[string]string{
		"grafana":       "registry.local/mirror/grafana@sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"prometheus":    "registry.local/mirror/prometheus@sha256:2222222222222222222222222222222222222222222222222222222222222222",
		"mimir":         "registry.local/mirror/mimir@sha256:3333333333333333333333333333333333333333333333333333333333333333",
		"loki":          "registry.local/mirror/loki@sha256:4444444444444444444444444444444444444444444444444444444444444444",
		"tempo":         "registry.local/mirror/tempo@sha256:5555555555555555555555555555555555555555555555555555555555555555",
		"alertmanager":  "registry.local/mirror/alertmanager@sha256:6666666666666666666666666666666666666666666666666666666666666666",
		"operator-core": "registry.local/platform/operator-core@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

func (s OperatorSettings) image(component string) string {
	if s.Images != nil {
		if img := strings.TrimSpace(s.Images[component]); img != "" {
			return img
		}
	}
	return defaultImages()[component]
}

// DefaultStackConfigMap returns an empty settings ConfigMap skeleton for the
// install manifests.
func LoadOperatorSettings(ctx context.Context, reader client.Reader, namespace, name string) (OperatorSettings, error) {
	settings := DefaultOperatorSettings()
	if reader == nil {
		return settings, nil
	}
	if name == "" {
		name = DefaultStackConfigMapName
	}
	cm := &corev1.ConfigMap{}
	err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, cm)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return settings, nil
		}
		return settings, fmt.Errorf("read operator stack settings ConfigMap %s/%s: %w", namespace, name, err)
	}
	applySettingsConfigMap(&settings, cm.Data)
	return settings, nil
}

func applySettingsConfigMap(settings *OperatorSettings, data map[string]string) {
	if v := strings.TrimSpace(data["mimir.objectStore"]); v != "" {
		settings.MimirObjectStore = true
		if strings.HasPrefix(v, "s3://") && settings.MimirObjectStoreBucket == "" {
			settings.MimirObjectStoreBucket = strings.TrimPrefix(v, "s3://")
		}
	}
	if v := strings.TrimSpace(data["mimir.objectStore.endpoint"]); v != "" {
		settings.MimirObjectStoreEndpoint = v
	}
	if v := strings.TrimSpace(data["mimir.objectStore.bucket"]); v != "" {
		settings.MimirObjectStoreBucket = v
	}
	if v := strings.TrimSpace(data["mimir.objectStore.region"]); v != "" {
		settings.MimirObjectStoreRegion = v
	}
	if v := strings.ToLower(strings.TrimSpace(data["mimir.objectStore.insecure"])); v == "true" || v == "1" {
		settings.MimirObjectStoreInsecure = true
	}
	if v := strings.TrimSpace(data["mimir.objectStore.credentialsSecret"]); v != "" {
		settings.MimirObjectStoreCredentialsSecret = v
	}
	if v := strings.TrimSpace(data["mimir.objectStore.accessKeyIdKey"]); v != "" {
		settings.MimirObjectStoreAccessKeyKey = v
	}
	if v := strings.TrimSpace(data["mimir.objectStore.secretAccessKeyKey"]); v != "" {
		settings.MimirObjectStoreSecretKeyKey = v
	}
	if v := strings.TrimSpace(data["stack.storageClassName"]); v != "" {
		settings.StorageClassName = v
	}
	settings.AttachEndpointCIDRs = splitList(data["stack.attachEndpointCIDRs"])
	settings.AttachEndpointNamespaces = splitList(data["stack.attachEndpointNamespaces"])
	settings.AttachGrafanaCIDRs = splitList(data["stack.attachGrafanaCIDRs"])
	settings.AttachGrafanaNamespaces = splitList(data["stack.attachGrafanaNamespaces"])
	settings.AlertReceiverCIDRs = splitList(data["stack.alertReceiverCIDRs"])
	settings.AlertReceiverNamespaces = splitList(data["stack.alertReceiverNamespaces"])
	if v := strings.ToLower(strings.TrimSpace(data["stack.attachGrafanaNamespaceLabel"])); v == "true" || v == "1" {
		settings.AttachGrafanaNSSel = true
	}
	if cidrs := splitList(data["stack.serviceCIDRs"]); len(cidrs) > 0 {
		settings.ServiceCIDRs = cidrs
	}
	if cidrs := splitList(data["stack.controlPlaneCIDRs"]); len(cidrs) > 0 {
		settings.ControlPlaneCIDRs = cidrs
	}
	if settings.Images == nil {
		settings.Images = defaultImages()
	}
	for k, v := range data {
		if strings.HasPrefix(k, "stack.images.") {
			component := strings.TrimPrefix(k, "stack.images.")
			if img := strings.TrimSpace(v); img != "" {
				settings.Images[component] = img
			}
		}
	}
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
