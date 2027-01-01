package v1alpha1

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// MonitoringStack CRD schema (Contract 2). Namespaced.

// MonitoringStackMode is managed or attach.
// +kubebuilder:validation:Enum=managed;attach
type MonitoringStackMode string

const (
	MonitoringStackModeManaged MonitoringStackMode = "managed"
	MonitoringStackModeAttach  MonitoringStackMode = "attach"
)

// PrometheusBackend selects the Prometheus-slot backend (Contract 2 amendment
// C2-A2). The default is prometheus; mimir requires the external object store
// prerequisite documented in docs/stack-capacity.md.
// +kubebuilder:validation:Enum=prometheus;mimir
type PrometheusBackend string

const (
	PrometheusBackendPrometheus PrometheusBackend = "prometheus"
	PrometheusBackendMimir      PrometheusBackend = "mimir"
)

const (
	// MonitoringStackCredentialSecretName is the one fixed same-namespace
	// Secret accepted for attach-mode credentials (Contract 2 amendment C2-A1
	// refinement, SD-1). Component keys are grafana, prometheus, loki, tempo
	// plus optional ca.crt.
	MonitoringStackCredentialSecretName = "monitoring-stack-credentials"
	// DefaultPrometheusRetentionDays is the default retention when
	// spec.prometheus.retentionDays is unset (30-day baseline capacity).
	DefaultPrometheusRetentionDays int32 = 30
	// PrometheusRetentionMinimumDays is the minimum accepted retention.
	PrometheusRetentionMinimumDays int32 = 1
)

// SecretReference references a credential key in a same-namespace Kubernetes
// Secret (Contract 2 amendment C2-A1). No value is ever stored in spec or
// status. C2-A1 is refined so the only accepted Secret name is
// monitoring-stack-credentials and keys are the component names.
// +kubebuilder:object:generate=true
type SecretReference struct {
	// Name is the Secret metadata.name; it must be monitoring-stack-credentials.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Enum=monitoring-stack-credentials
	Name string `json:"name"`
	// Key is the optional data key within the Secret; it defaults to the
	// component name and may only name one of grafana, prometheus, loki, tempo.
	// +optional
	// +kubebuilder:validation:Enum=grafana;prometheus;loki;tempo
	Key string `json:"key,omitempty"`
}

// EffectiveKey returns the data key for component, defaulting to the component
// name when no explicit key is set.
func (r *SecretReference) EffectiveKey(component string) string {
	if r == nil || strings.TrimSpace(r.Key) == "" {
		return component
	}
	return r.Key
}

// ValidateSecretReference validates a component credential reference against
// the C2-A1 refinement: fixed Secret name and component-matching key.
func ValidateSecretReference(component string, ref *SecretReference) error {
	if ref == nil {
		return nil
	}
	if ref.Name != MonitoringStackCredentialSecretName {
		return fmt.Errorf("credentialSecretRef.name must be %q, got %q", MonitoringStackCredentialSecretName, ref.Name)
	}
	if k := strings.TrimSpace(ref.Key); k != "" && k != component {
		return fmt.Errorf("credentialSecretRef.key for %s must be %q, got %q", component, component, k)
	}
	return nil
}

// GrafanaComponent configures the separately deployed Grafana service. Grafana
// is AGPL and is never linked into the operator binary.
type GrafanaComponent struct {
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// +optional
	Version string `json:"version,omitempty"`
	// CredentialSecretRef references the attach-mode credential (C2-A1).
	// +optional
	CredentialSecretRef *SecretReference `json:"credentialSecretRef,omitempty"`
}

// PrometheusComponent configures Prometheus or the Mimir backend slot.
type PrometheusComponent struct {
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// Backend selects Prometheus or Mimir for this slot (C2-A2).
	// +kubebuilder:default=prometheus
	// +optional
	Backend PrometheusBackend `json:"backend,omitempty"`
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +optional
	RetentionDays *int32 `json:"retentionDays,omitempty"`
	// CredentialSecretRef references the attach-mode credential (C2-A1).
	// +optional
	CredentialSecretRef *SecretReference `json:"credentialSecretRef,omitempty"`
}

// LokiComponent configures Loki.
type LokiComponent struct {
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// CredentialSecretRef references the attach-mode credential (C2-A1).
	// +optional
	CredentialSecretRef *SecretReference `json:"credentialSecretRef,omitempty"`
}

// TempoComponent configures Tempo.
type TempoComponent struct {
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// CredentialSecretRef references the attach-mode credential (C2-A1).
	// +optional
	CredentialSecretRef *SecretReference `json:"credentialSecretRef,omitempty"`
}

// MonitoringStackSpec is the MonitoringStack CRD spec (Contract 2 plus C2-A1
// and C2-A2 amendments).
type MonitoringStackSpec struct {
	Mode MonitoringStackMode `json:"mode"`
	// Grafana is deployed only as a separate service.
	// +optional
	Grafana *GrafanaComponent `json:"grafana,omitempty"`
	// +optional
	Prometheus *PrometheusComponent `json:"prometheus,omitempty"`
	// +optional
	Loki *LokiComponent `json:"loki,omitempty"`
	// +optional
	Tempo *TempoComponent `json:"tempo,omitempty"`
	// +optional
	TenantScope string `json:"tenantScope,omitempty"`
	// +optional
	Dashboards []string `json:"dashboards,omitempty"`
	// AlertingRules are validated per tenant before apply.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	AlertingRules []runtime.RawExtension `json:"alertingRules,omitempty"`
}

// MonitoringStackStatus reports stack phase and endpoints.
type MonitoringStackStatus struct {
	// +kubebuilder:validation:Enum=Pending;Ready;Degraded;Failed
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	GrafanaEndpoint string `json:"grafanaEndpoint,omitempty"`
	// +optional
	PrometheusEndpoint string `json:"prometheusEndpoint,omitempty"`
	// +optional
	LokiEndpoint string `json:"lokiEndpoint,omitempty"`
	// +optional
	TempoEndpoint string `json:"tempoEndpoint,omitempty"`
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`
	// +optional
	Conditions []OperatorCondition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=ms
type MonitoringStack struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   MonitoringStackSpec   `json:"spec"`
	Status MonitoringStackStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type MonitoringStackList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MonitoringStack `json:"items"`
}

func init() {
	SchemeBuilder.Register(&MonitoringStack{}, &MonitoringStackList{})
}

// ComponentEnabled reports whether a component is enabled. Unset component
// structs and unset enabled flags default to true (Contract 2 defaults).
func ComponentEnabled(enabled *bool) bool {
	if enabled == nil {
		return true
	}
	return *enabled
}

// GrafanaEnabled reports whether Grafana is enabled.
func (s *MonitoringStackSpec) GrafanaEnabled() bool {
	if s == nil || s.Grafana == nil {
		return true
	}
	return ComponentEnabled(s.Grafana.Enabled)
}

// PrometheusEnabled reports whether the Prometheus/Mimir slot is enabled.
func (s *MonitoringStackSpec) PrometheusEnabled() bool {
	if s == nil || s.Prometheus == nil {
		return true
	}
	return ComponentEnabled(s.Prometheus.Enabled)
}

// LokiEnabled reports whether Loki is enabled.
func (s *MonitoringStackSpec) LokiEnabled() bool {
	if s == nil || s.Loki == nil {
		return true
	}
	return ComponentEnabled(s.Loki.Enabled)
}

// TempoEnabled reports whether Tempo is enabled.
func (s *MonitoringStackSpec) TempoEnabled() bool {
	if s == nil || s.Tempo == nil {
		return true
	}
	return ComponentEnabled(s.Tempo.Enabled)
}

// EffectivePrometheusBackend resolves the C2-A2 backend default.
func (s *MonitoringStackSpec) EffectivePrometheusBackend() PrometheusBackend {
	if s == nil || s.Prometheus == nil || s.Prometheus.Backend == "" {
		return PrometheusBackendPrometheus
	}
	return s.Prometheus.Backend
}

// EffectiveRetentionDays resolves spec.prometheus.retentionDays with the
// documented default when unset.
func (s *MonitoringStackSpec) EffectiveRetentionDays() int32 {
	if s == nil || s.Prometheus == nil || s.Prometheus.RetentionDays == nil {
		return DefaultPrometheusRetentionDays
	}
	return *s.Prometheus.RetentionDays
}

// Validate validates the MonitoringStack spec (Contract 2, C2-A1, C2-A2).
// Errors never contain secret values.
func (s *MonitoringStackSpec) Validate() error {
	if s == nil {
		return fmt.Errorf("spec is required")
	}
	switch s.Mode {
	case MonitoringStackModeManaged, MonitoringStackModeAttach:
	case "":
		return fmt.Errorf("spec.mode is required and must be managed or attach")
	default:
		return fmt.Errorf("spec.mode must be managed or attach, got %q", s.Mode)
	}
	if s.Prometheus != nil {
		switch s.Prometheus.Backend {
		case "", PrometheusBackendPrometheus, PrometheusBackendMimir:
		default:
			return fmt.Errorf("spec.prometheus.backend must be prometheus or mimir, got %q", s.Prometheus.Backend)
		}
		if s.Prometheus.RetentionDays != nil && *s.Prometheus.RetentionDays < PrometheusRetentionMinimumDays {
			return fmt.Errorf("spec.prometheus.retentionDays must be at least %d, got %d", PrometheusRetentionMinimumDays, *s.Prometheus.RetentionDays)
		}
	}
	for i, entry := range s.Dashboards {
		if strings.TrimSpace(entry) == "" {
			return fmt.Errorf("spec.dashboards[%d] must be non-empty", i)
		}
	}
	components := []struct {
		name    string
		enabled bool
		ep      string
		ref     *SecretReference
	}{
		{name: "grafana", enabled: s.GrafanaEnabled(), ep: s.grafanaEndpoint(), ref: s.grafanaRef()},
		{name: "prometheus", enabled: s.PrometheusEnabled(), ep: s.prometheusEndpoint(), ref: s.prometheusRef()},
		{name: "loki", enabled: s.LokiEnabled(), ep: s.lokiEndpoint(), ref: s.lokiRef()},
		{name: "tempo", enabled: s.TempoEnabled(), ep: s.tempoEndpoint(), ref: s.tempoRef()},
	}
	for _, c := range components {
		if err := ValidateSecretReference(c.name, c.ref); err != nil {
			return fmt.Errorf("spec.%s: %w", c.name, err)
		}
		if c.ep == "" {
			if s.Mode == MonitoringStackModeAttach && c.enabled {
				return fmt.Errorf("spec.%s.endpoint is required in attach mode", c.name)
			}
			continue
		}
		if err := validateHTTPSURL("spec."+c.name+".endpoint", c.ep); err != nil {
			return err
		}
	}
	if s.Mode == MonitoringStackModeAttach && !s.GrafanaEnabled() && !s.PrometheusEnabled() && !s.LokiEnabled() && !s.TempoEnabled() {
		return fmt.Errorf("spec.mode=attach requires at least one enabled component with an https endpoint")
	}
	return nil
}

func (s *MonitoringStackSpec) grafanaEndpoint() string {
	if s == nil || s.Grafana == nil {
		return ""
	}
	return s.Grafana.Endpoint
}

func (s *MonitoringStackSpec) prometheusEndpoint() string {
	if s == nil || s.Prometheus == nil {
		return ""
	}
	return s.Prometheus.Endpoint
}

func (s *MonitoringStackSpec) lokiEndpoint() string {
	if s == nil || s.Loki == nil {
		return ""
	}
	return s.Loki.Endpoint
}

func (s *MonitoringStackSpec) tempoEndpoint() string {
	if s == nil || s.Tempo == nil {
		return ""
	}
	return s.Tempo.Endpoint
}

func (s *MonitoringStackSpec) grafanaRef() *SecretReference {
	if s == nil || s.Grafana == nil {
		return nil
	}
	return s.Grafana.CredentialSecretRef
}

func (s *MonitoringStackSpec) prometheusRef() *SecretReference {
	if s == nil || s.Prometheus == nil {
		return nil
	}
	return s.Prometheus.CredentialSecretRef
}

func (s *MonitoringStackSpec) lokiRef() *SecretReference {
	if s == nil || s.Loki == nil {
		return nil
	}
	return s.Loki.CredentialSecretRef
}

func (s *MonitoringStackSpec) tempoRef() *SecretReference {
	if s == nil || s.Tempo == nil {
		return nil
	}
	return s.Tempo.CredentialSecretRef
}

// validateHTTPSURL enforces https:// endpoints with a host, no userinfo and a
// valid optional port (1-65535). Plain http:// is rejected: TLS is required for
// attach and managed endpoints (SD-3, NFR3.3).
func validateHTTPSURL(field, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("%s is not a valid URL", field)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("%s must use https:// (TLS is required; plain http is rejected)", field)
	}
	if u.Hostname() == "" {
		return fmt.Errorf("%s must include a host", field)
	}
	if u.User != nil {
		return fmt.Errorf("%s must not embed credentials in the URL; use credentialSecretRef", field)
	}
	if port := u.Port(); port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return fmt.Errorf("%s has an invalid port %q (must be 1-65535)", field, port)
		}
	}
	return nil
}
