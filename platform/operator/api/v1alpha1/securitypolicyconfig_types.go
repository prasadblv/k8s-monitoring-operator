package v1alpha1

import (
	"fmt"
	"strings"
)

// SecurityPolicyEngineConfig is the OperatorConfig.securityPolicyEngine
// section (U5 SecurityPolicyEngine).
// +kubebuilder:validation:XValidation:rule="!has(self.webhook) || !has(self.evaluation) || !has(self.webhook.timeoutSeconds) || !has(self.evaluation.maxTotalTimeoutSeconds) || self.webhook.timeoutSeconds >= self.evaluation.maxTotalTimeoutSeconds",message="webhook.timeoutSeconds must be >= evaluation.maxTotalTimeoutSeconds"
type SecurityPolicyEngineConfig struct {
	Webhook          *SecurityPolicyWebhookConfig          `json:"webhook,omitempty"`
	Evaluation       *SecurityPolicyEvaluationConfig       `json:"evaluation,omitempty"`
	SPI              *SecurityPolicySPIConfig              `json:"spi,omitempty"`
	DefaultPolicies  *SecurityPolicyDefaultsConfig         `json:"defaultPolicies,omitempty"`
	Audit            *SecurityPolicyAuditConfig            `json:"audit,omitempty"`
	AsyncPublishing  *SecurityPolicyAsyncPublishingConfig  `json:"asyncPublishing,omitempty"`
	Tracing          *SecurityPolicyTracingConfig          `json:"tracing,omitempty"`
	TopologySpread   *SecurityPolicyTopologySpreadConfig   `json:"topologySpread,omitempty"`
	AdapterResources *SecurityPolicyAdapterResourcesConfig `json:"adapterResources,omitempty"`
	WasmSandbox      *SecurityPolicyWasmSandboxConfig      `json:"wasmSandbox,omitempty"`
	NetworkPolicy    *SecurityPolicyNetworkPolicyConfig    `json:"networkPolicy,omitempty"`
}

// SecurityPolicyWebhookConfig configures the U5 admission webhook.
type SecurityPolicyWebhookConfig struct {
	// +kubebuilder:default=2
	// +kubebuilder:validation:Minimum=2
	// +optional
	Replicas int32 `json:"replicas,omitempty"`
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`
	// +kubebuilder:default=8443
	// +optional
	Port int32 `json:"port,omitempty"`
	// +kubebuilder:default=/api/v1/admission/security-policy
	// +optional
	Path string `json:"path,omitempty"`
}

// SecurityPolicyEvaluationConfig configures the evaluation pipeline.
type SecurityPolicyEvaluationConfig struct {
	// +kubebuilder:default=5
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	// +optional
	DefaultTimeoutSeconds int32 `json:"defaultTimeoutSeconds,omitempty"`
	// +kubebuilder:default=30
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	// +optional
	MaxTimeoutSeconds int32 `json:"maxTimeoutSeconds,omitempty"`
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +optional
	CacheTTLSeconds int32 `json:"cacheTTLSeconds,omitempty"`
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	// +optional
	MaxTotalTimeoutSeconds int32 `json:"maxTotalTimeoutSeconds,omitempty"`
	// Tenant rate limit mode: per-pod (default), redis, k8s-priority.
	// +kubebuilder:validation:Enum=per-pod;redis;k8s-priority
	// +kubebuilder:default=per-pod
	// +optional
	RateLimitMode string `json:"rateLimitMode,omitempty"`
	// +kubebuilder:default=500
	// +kubebuilder:validation:Minimum=1
	// +optional
	TenantRateLimitPerSecond int32 `json:"tenantRateLimitPerSecond,omitempty"`
	// +kubebuilder:default=1000
	// +kubebuilder:validation:Minimum=1
	// +optional
	TenantRateLimitBurst int32 `json:"tenantRateLimitBurst,omitempty"`
}

// ExternalAdapterToggle configures an optional external adapter.
type ExternalAdapterToggle struct {
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// +optional
	Config map[string]string `json:"config,omitempty"`
}

// SecurityPolicySPIConfig configures the SPI registry and external adapters.
type SecurityPolicySPIConfig struct {
	// +kubebuilder:default=30
	// +kubebuilder:validation:Minimum=1
	// +optional
	HealthCheckIntervalSeconds int32 `json:"healthCheckIntervalSeconds,omitempty"`
	// +optional
	BuiltInEvaluators []string `json:"builtInEvaluators,omitempty"`
	// +optional
	OPAGatekeeper *ExternalAdapterToggle `json:"opaGatekeeper,omitempty"`
	// +optional
	Kyverno *ExternalAdapterToggle `json:"kyverno,omitempty"`
}

// DefaultPodSecurityPolicyConfig configures the secure-by-default PodSecurity policy.
type DefaultPodSecurityPolicyConfig struct {
	// +kubebuilder:default=true
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// +kubebuilder:validation:Enum=restricted;baseline;privileged
	// +kubebuilder:default=restricted
	// +optional
	Level string `json:"level,omitempty"`
}

// DefaultImageProvenancePolicyConfig configures the default provenance policy.
type DefaultImageProvenancePolicyConfig struct {
	// +kubebuilder:default=true
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// +kubebuilder:default=true
	// +optional
	RequireSignatures bool `json:"requireSignatures,omitempty"`
	// +kubebuilder:default=false
	// +optional
	AllowUnsigned bool `json:"allowUnsigned,omitempty"`
}

// DefaultRegistryAllowlistPolicyConfig configures the default registry allowlist.
type DefaultRegistryAllowlistPolicyConfig struct {
	// +kubebuilder:default=true
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// +optional
	Allowlist []string `json:"allowlist,omitempty"`
}

// SecurityPolicyDefaultsConfig configures secure-by-default policies.
type SecurityPolicyDefaultsConfig struct {
	// +optional
	PodSecurity *DefaultPodSecurityPolicyConfig `json:"podSecurity,omitempty"`
	// +optional
	ImageProvenance *DefaultImageProvenancePolicyConfig `json:"imageProvenance,omitempty"`
	// +optional
	RegistryAllowlist *DefaultRegistryAllowlistPolicyConfig `json:"registryAllowlist,omitempty"`
}

// SecurityPolicyAuditConfig configures audit decision recording.
type SecurityPolicyAuditConfig struct {
	// +kubebuilder:default=true
	// +optional
	SanitizeInputs *bool `json:"sanitizeInputs,omitempty"`
	// +kubebuilder:default=true
	// +optional
	AnchorChainEnabled *bool `json:"anchorChainEnabled,omitempty"`
	// +kubebuilder:default=90
	// +kubebuilder:validation:Minimum=1
	// +optional
	RetentionDays int32 `json:"retentionDays,omitempty"`
}

// SecurityPolicyDLQConfig configures the async dead-letter queue.
type SecurityPolicyDLQConfig struct {
	// +kubebuilder:default=true
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// +kubebuilder:default=policy.decisions.dlq
	// +optional
	Topic string `json:"topic,omitempty"`
}

// SecurityPolicyAsyncPublishingConfig configures Contract 25 async publishing.
type SecurityPolicyAsyncPublishingConfig struct {
	// +kubebuilder:default=policy.decisions.async
	// +optional
	KafkaTopic string `json:"kafkaTopic,omitempty"`
	// +kubebuilder:default=100000
	// +kubebuilder:validation:Minimum=1
	// +optional
	BufferSize int32 `json:"bufferSize,omitempty"`
	// +kubebuilder:default=100
	// +kubebuilder:validation:Minimum=1
	// +optional
	BatchSize int32 `json:"batchSize,omitempty"`
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +optional
	FlushIntervalMs int32 `json:"flushIntervalMs,omitempty"`
	// +kubebuilder:default=3
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxRetries int32 `json:"maxRetries,omitempty"`
	// +kubebuilder:default=100
	// +kubebuilder:validation:Minimum=1
	// +optional
	RetryBackoffMs int32 `json:"retryBackoffMs,omitempty"`
	// +optional
	DLQ *SecurityPolicyDLQConfig `json:"dlq,omitempty"`
}

// SecurityPolicyTLSOptions configures OTLP exporter TLS.
type SecurityPolicyTLSOptions struct {
	// +optional
	Insecure bool `json:"insecure,omitempty"`
	// +optional
	CertFile string `json:"certFile,omitempty"`
	// +optional
	KeyFile string `json:"keyFile,omitempty"`
	// +optional
	CAFile string `json:"caFile,omitempty"`
}

// SecurityPolicyOTLPExporterConfig configures OTLP trace export.
type SecurityPolicyOTLPExporterConfig struct {
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
	// +optional
	Insecure bool `json:"insecure,omitempty"`
	// +optional
	CertFile string `json:"certFile,omitempty"`
	// +optional
	KeyFile string `json:"keyFile,omitempty"`
	// +optional
	CAFile string `json:"caFile,omitempty"`
	// +optional
	TLS *SecurityPolicyTLSOptions `json:"tls,omitempty"`
}

// SecurityPolicyTracingExporterConfig wraps the OTLP exporter.
type SecurityPolicyTracingExporterConfig struct {
	// +optional
	OTLP *SecurityPolicyOTLPExporterConfig `json:"otlp,omitempty"`
}

// SecurityPolicySamplingConfig configures trace sampling.
type SecurityPolicySamplingConfig struct {
	// +optional
	ErrorRate float64 `json:"errorRate,omitempty"`
	// +optional
	SuccessRate float64 `json:"successRate,omitempty"`
}

// SecurityPolicyTracingConfig configures distributed tracing.
type SecurityPolicyTracingConfig struct {
	// +kubebuilder:default=true
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// +optional
	Sampling *SecurityPolicySamplingConfig `json:"sampling,omitempty"`
	// +optional
	Exporter *SecurityPolicyTracingExporterConfig `json:"exporter,omitempty"`
}

// SecurityPolicyLabelSelector selects pods by label.
type SecurityPolicyLabelSelector struct {
	// +optional
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
}

// SecurityPolicyTopologySpreadConfig configures pod topology spread.
type SecurityPolicyTopologySpreadConfig struct {
	// +kubebuilder:default=1
	// +optional
	MaxSkew int32 `json:"maxSkew,omitempty"`
	// +kubebuilder:default=topology.kubernetes.io/zone
	// +optional
	TopologyKey string `json:"topologyKey,omitempty"`
	// +kubebuilder:validation:Enum=DoNotSchedule;ScheduleAnyway
	// +kubebuilder:default=ScheduleAnyway
	// +optional
	WhenUnsatisfiable string `json:"whenUnsatisfiable,omitempty"`
	// +optional
	LabelSelector *SecurityPolicyLabelSelector `json:"labelSelector,omitempty"`
}

// ResourceQuantities configures cpu/memory requests/limits.
type ResourceQuantities struct {
	// +optional
	CPU string `json:"cpu,omitempty"`
	// +optional
	Memory string `json:"memory,omitempty"`
}

// AdapterResourceRequirements configures per-adapter resources.
type AdapterResourceRequirements struct {
	// +optional
	Requests *ResourceQuantities `json:"requests,omitempty"`
	// +optional
	Limits *ResourceQuantities `json:"limits,omitempty"`
}

// OptionalAdapterResources configures an optional adapter's resources.
type OptionalAdapterResources struct {
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// +optional
	Requests *ResourceQuantities `json:"requests,omitempty"`
	// +optional
	Limits *ResourceQuantities `json:"limits,omitempty"`
}

// SecurityPolicyAdapterResourcesConfig configures component resources.
type SecurityPolicyAdapterResourcesConfig struct {
	// +optional
	Webhook *AdapterResourceRequirements `json:"webhook,omitempty"`
	// +optional
	AuditWriter *AdapterResourceRequirements `json:"auditWriter,omitempty"`
	// +optional
	OPAGatekeeperAdapter *OptionalAdapterResources `json:"opaGatekeeperAdapter,omitempty"`
	// +optional
	KyvernoAdapter *OptionalAdapterResources `json:"kyvernoAdapter,omitempty"`
}

// SecurityPolicyWasmSandboxConfig configures the optional WASM sandbox.
type SecurityPolicyWasmSandboxConfig struct {
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// +kubebuilder:default=wasmtime
	// +optional
	Runtime string `json:"runtime,omitempty"`
}

// SecurityPolicyNetworkPolicyConfig toggles shipped NetworkPolicies.
type SecurityPolicyNetworkPolicyConfig struct {
	// +kubebuilder:default=true
	// +optional
	WebhookIngress *bool `json:"webhookIngress,omitempty"`
	// +kubebuilder:default=true
	// +optional
	WebhookEgress *bool `json:"webhookEgress,omitempty"`
	// +kubebuilder:default=true
	// +optional
	AdapterIngress *bool `json:"adapterIngress,omitempty"`
	// +kubebuilder:default=true
	// +optional
	AdapterEgress *bool `json:"adapterEgress,omitempty"`
}

// DefaultSecurityPolicyEngineConfig returns the BR10.1 configuration defaults.
func DefaultSecurityPolicyEngineConfig() *SecurityPolicyEngineConfig {
	trueVal := true
	return &SecurityPolicyEngineConfig{
		Webhook: &SecurityPolicyWebhookConfig{
			Replicas: 2, TimeoutSeconds: 10, Port: 8443, Path: SecurityPolicyAdmissionPath,
		},
		Evaluation: &SecurityPolicyEvaluationConfig{
			DefaultTimeoutSeconds: 5, MaxTimeoutSeconds: 30, CacheTTLSeconds: 10,
			MaxTotalTimeoutSeconds: 10, RateLimitMode: "per-pod",
			TenantRateLimitPerSecond: 500, TenantRateLimitBurst: 1000,
		},
		SPI: &SecurityPolicySPIConfig{
			HealthCheckIntervalSeconds: 30,
			BuiltInEvaluators:          append([]string(nil), BuiltinEvaluatorNames...),
			OPAGatekeeper:              &ExternalAdapterToggle{Enabled: false},
			Kyverno:                    &ExternalAdapterToggle{Enabled: false},
		},
		DefaultPolicies: &SecurityPolicyDefaultsConfig{
			PodSecurity:       &DefaultPodSecurityPolicyConfig{Enabled: true, Level: "restricted"},
			ImageProvenance:   &DefaultImageProvenancePolicyConfig{Enabled: true, RequireSignatures: true, AllowUnsigned: false},
			RegistryAllowlist: &DefaultRegistryAllowlistPolicyConfig{Enabled: true},
		},
		Audit: &SecurityPolicyAuditConfig{SanitizeInputs: &trueVal, AnchorChainEnabled: &trueVal, RetentionDays: 90},
		AsyncPublishing: &SecurityPolicyAsyncPublishingConfig{
			KafkaTopic: "policy.decisions.async", BufferSize: 100000, BatchSize: 100,
			FlushIntervalMs: 10, MaxRetries: 3, RetryBackoffMs: 100,
			DLQ: &SecurityPolicyDLQConfig{Enabled: true, Topic: "policy.decisions.dlq"},
		},
		Tracing: &SecurityPolicyTracingConfig{
			Enabled:  true,
			Sampling: &SecurityPolicySamplingConfig{ErrorRate: 1.0, SuccessRate: 0.1},
			Exporter: &SecurityPolicyTracingExporterConfig{
				OTLP: &SecurityPolicyOTLPExporterConfig{Endpoint: "${OTEL_EXPORTER_OTLP_ENDPOINT:otel-collector:4317}"},
			},
		},
		TopologySpread: &SecurityPolicyTopologySpreadConfig{
			MaxSkew: 1, TopologyKey: "topology.kubernetes.io/zone", WhenUnsatisfiable: "ScheduleAnyway",
			LabelSelector: &SecurityPolicyLabelSelector{MatchLabels: map[string]string{"app": "security-policy-engine-webhook"}},
		},
		AdapterResources: &SecurityPolicyAdapterResourcesConfig{
			Webhook: &AdapterResourceRequirements{
				Requests: &ResourceQuantities{CPU: "100m", Memory: "256Mi"},
				Limits:   &ResourceQuantities{CPU: "500m", Memory: "512Mi"},
			},
			AuditWriter: &AdapterResourceRequirements{
				Requests: &ResourceQuantities{CPU: "50m", Memory: "128Mi"},
				Limits:   &ResourceQuantities{CPU: "100m", Memory: "256Mi"},
			},
			OPAGatekeeperAdapter: &OptionalAdapterResources{
				Enabled:  false,
				Requests: &ResourceQuantities{CPU: "100m", Memory: "256Mi"},
				Limits:   &ResourceQuantities{CPU: "500m", Memory: "512Mi"},
			},
			KyvernoAdapter: &OptionalAdapterResources{
				Enabled:  false,
				Requests: &ResourceQuantities{CPU: "100m", Memory: "256Mi"},
				Limits:   &ResourceQuantities{CPU: "500m", Memory: "512Mi"},
			},
		},
		WasmSandbox: &SecurityPolicyWasmSandboxConfig{Enabled: false, Runtime: "wasmtime"},
		NetworkPolicy: &SecurityPolicyNetworkPolicyConfig{
			WebhookIngress: &trueVal, WebhookEgress: &trueVal, AdapterIngress: &trueVal, AdapterEgress: &trueVal,
		},
	}
}

// ApplyDefaults fills zero values with BR10.1 defaults.
func (c *SecurityPolicyEngineConfig) ApplyDefaults() {
	if c == nil {
		return
	}
	d := DefaultSecurityPolicyEngineConfig()
	if c.Webhook == nil {
		c.Webhook = d.Webhook
	} else {
		if c.Webhook.Replicas == 0 {
			c.Webhook.Replicas = d.Webhook.Replicas
		}
		if c.Webhook.TimeoutSeconds == 0 {
			c.Webhook.TimeoutSeconds = d.Webhook.TimeoutSeconds
		}
		if c.Webhook.Port == 0 {
			c.Webhook.Port = d.Webhook.Port
		}
		if c.Webhook.Path == "" {
			c.Webhook.Path = d.Webhook.Path
		}
	}
	if c.Evaluation == nil {
		c.Evaluation = d.Evaluation
	} else {
		if c.Evaluation.DefaultTimeoutSeconds == 0 {
			c.Evaluation.DefaultTimeoutSeconds = d.Evaluation.DefaultTimeoutSeconds
		}
		if c.Evaluation.MaxTimeoutSeconds == 0 {
			c.Evaluation.MaxTimeoutSeconds = d.Evaluation.MaxTimeoutSeconds
		}
		if c.Evaluation.CacheTTLSeconds == 0 {
			c.Evaluation.CacheTTLSeconds = d.Evaluation.CacheTTLSeconds
		}
		if c.Evaluation.MaxTotalTimeoutSeconds == 0 {
			c.Evaluation.MaxTotalTimeoutSeconds = d.Evaluation.MaxTotalTimeoutSeconds
		}
		if c.Evaluation.RateLimitMode == "" {
			c.Evaluation.RateLimitMode = d.Evaluation.RateLimitMode
		}
		if c.Evaluation.TenantRateLimitPerSecond == 0 {
			c.Evaluation.TenantRateLimitPerSecond = d.Evaluation.TenantRateLimitPerSecond
		}
		if c.Evaluation.TenantRateLimitBurst == 0 {
			c.Evaluation.TenantRateLimitBurst = d.Evaluation.TenantRateLimitBurst
		}
	}
	if c.SPI == nil {
		c.SPI = d.SPI
	} else {
		if c.SPI.HealthCheckIntervalSeconds == 0 {
			c.SPI.HealthCheckIntervalSeconds = d.SPI.HealthCheckIntervalSeconds
		}
		if len(c.SPI.BuiltInEvaluators) == 0 {
			c.SPI.BuiltInEvaluators = d.SPI.BuiltInEvaluators
		}
	}
	if c.DefaultPolicies == nil {
		c.DefaultPolicies = d.DefaultPolicies
	}
	if c.Audit == nil {
		c.Audit = d.Audit
	}
	if c.AsyncPublishing == nil {
		c.AsyncPublishing = d.AsyncPublishing
	}
	if c.NetworkPolicy == nil {
		c.NetworkPolicy = d.NetworkPolicy
	}
}

// Validate checks cross-section configuration invariants.
func (c *SecurityPolicyEngineConfig) Validate() error {
	if c == nil {
		return nil
	}
	if c.Webhook != nil {
		if c.Webhook.Replicas != 0 && c.Webhook.Replicas < MinWebhookReplicas {
			return fmt.Errorf("webhook.replicas %d: at least %d replicas are required", c.Webhook.Replicas, MinWebhookReplicas)
		}
		if c.Webhook.TimeoutSeconds < 0 || c.Webhook.TimeoutSeconds > MaxWebhookTimeout {
			return fmt.Errorf("webhook.timeoutSeconds %d out of range [1,%d]", c.Webhook.TimeoutSeconds, MaxWebhookTimeout)
		}
		if c.Webhook.Path != "" && c.Webhook.Path != AdmissionPath && c.Webhook.Path != SecurityPolicyAdmissionPath {
			return fmt.Errorf("webhook.path %q is invalid", c.Webhook.Path)
		}
	}
	if c.Evaluation != nil {
		if c.Evaluation.DefaultTimeoutSeconds < 0 || c.Evaluation.DefaultTimeoutSeconds > MaxEvaluationTimeoutSeconds {
			return fmt.Errorf("evaluation.defaultTimeoutSeconds %d out of range [1,%d]", c.Evaluation.DefaultTimeoutSeconds, MaxEvaluationTimeoutSeconds)
		}
		if c.Evaluation.MaxTimeoutSeconds < 0 || c.Evaluation.MaxTimeoutSeconds > MaxEvaluationTimeoutSeconds {
			return fmt.Errorf("evaluation.maxTimeoutSeconds %d out of range [1,%d]", c.Evaluation.MaxTimeoutSeconds, MaxEvaluationTimeoutSeconds)
		}
		switch c.Evaluation.RateLimitMode {
		case "", "per-pod", "redis", "k8s-priority":
		default:
			return fmt.Errorf("evaluation.rateLimitMode %q is invalid", c.Evaluation.RateLimitMode)
		}
	}
	if c.Webhook != nil && c.Evaluation != nil &&
		c.Webhook.TimeoutSeconds > 0 && c.Evaluation.MaxTotalTimeoutSeconds > 0 &&
		c.Webhook.TimeoutSeconds < c.Evaluation.MaxTotalTimeoutSeconds {
		return fmt.Errorf("webhook.timeoutSeconds %d must be >= evaluation.maxTotalTimeoutSeconds %d",
			c.Webhook.TimeoutSeconds, c.Evaluation.MaxTotalTimeoutSeconds)
	}
	if c.SPI != nil {
		for _, name := range c.SPI.BuiltInEvaluators {
			if !IsBuiltinEvaluatorName(name) {
				return fmt.Errorf("spi.builtInEvaluators contains unknown built-in %q", name)
			}
		}
	}
	if c.Audit != nil && c.Audit.RetentionDays < 0 {
		return fmt.Errorf("audit.retentionDays must be >= 0")
	}
	if c.AsyncPublishing != nil {
		if c.AsyncPublishing.KafkaTopic == "" {
			return fmt.Errorf("asyncPublishing.kafkaTopic is required")
		}
		if strings.TrimSpace(c.AsyncPublishing.KafkaTopic) != c.AsyncPublishing.KafkaTopic {
			return fmt.Errorf("asyncPublishing.kafkaTopic must not have surrounding whitespace")
		}
	}
	if c.WasmSandbox != nil && c.WasmSandbox.Enabled && !strings.EqualFold(c.WasmSandbox.Runtime, "wasmtime") {
		return fmt.Errorf("wasmSandbox.runtime %q is not supported", c.WasmSandbox.Runtime)
	}
	return nil
}
