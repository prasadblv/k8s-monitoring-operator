package otel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/yaml"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// Ownership labels and names (infrastructure design).
const (
	LabelManagedBy   = "app.kubernetes.io/managed-by"
	ManagedByValue   = "operator-core-u4"
	LabelCollector   = "monitoring.platform.io/collector"
	LabelComponent   = "app.kubernetes.io/component"
	LabelName        = "app.kubernetes.io/name"
	CollectorPodName = "otel-collector"

	DefaultCollectorImage  = "registry.local/platform/otel-collector@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	DefaultGatewayReplicas = 3
	GatewayQueueSize       = "10Gi"
	AgentQueueSize         = "1Gi"
	ConfigKey              = "config.yaml"
	ConfigMountPath        = "/etc/otel-collector"
	QueueMountPath         = "/var/lib/otel-collector/queue"
	HealthCheckPort        = 13133
)

// RenderOptions supplies cluster-level context for deterministic rendering.
type RenderOptions struct {
	Namespace         string
	ClusterID         string
	U3Endpoints       map[string]string
	BrokerEndpoint    string
	TenancyURL        string
	GatewayReplicas   int32
	IngressRestricted bool
	AllowedCIDRs      []string
	AllowedNamespaces []string
	CollectorImage    string
	KafkaTopic        string
	KinesisEndpoint   string
}

func (o RenderOptions) namespace() string {
	if o.Namespace == "" {
		return "monitoring-system"
	}
	return o.Namespace
}

func (o RenderOptions) image() string {
	if strings.TrimSpace(o.CollectorImage) == "" {
		return DefaultCollectorImage
	}
	return o.CollectorImage
}

func (o RenderOptions) gatewayReplicas() int32 {
	if o.GatewayReplicas < 2 {
		if o.GatewayReplicas == 0 {
			return 3
		}
		return 2
	}
	return o.GatewayReplicas
}

func (o RenderOptions) broker() string {
	if strings.TrimSpace(o.BrokerEndpoint) == "" {
		return BrokerFQDN + ":9092"
	}
	return o.BrokerEndpoint
}

func (o RenderOptions) endpoint(signal string) string {
	if o.U3Endpoints != nil {
		if v := o.U3Endpoints[signal]; v != "" {
			return v
		}
		if v := o.U3Endpoints["otlp"]; v != "" {
			return v
		}
	}
	return fmt.Sprintf("monitoring-backend.%s.svc.cluster.local:8446", o.namespace())
}

// Labels returns the standard owned-resource labels.
func CollectorLabels(name, component string) map[string]string {
	l := map[string]string{
		LabelManagedBy: ManagedByValue,
		LabelCollector: name,
		LabelName:      CollectorPodName,
	}
	if component != "" {
		l[LabelComponent] = component
		l[LabelName] = CollectorPodName
	}
	return l
}

// CollectorResourceNames returns deterministic resource names for a collector.
func CollectorResourceNames(collector, name string) map[string]string {
	return map[string]string{
		"configmap":      fmt.Sprintf("otel-collector-%s-config", name),
		"daemonset":      fmt.Sprintf("otel-collector-%s-agent", name),
		"statefulset":    fmt.Sprintf("otel-collector-%s-gateway", name),
		"service":        fmt.Sprintf("otel-collector-%s", name),
		"gatewayService": fmt.Sprintf("otel-gateway-%s", name),
		"pdb":            fmt.Sprintf("otel-collector-%s-gateway", name),
		"networkpolicy":  fmt.Sprintf("otel-collector-%s", name),
		"serviceaccount": fmt.Sprintf("otel-collector-%s", name),
		"sidecarConfig":  fmt.Sprintf("otel-collector-%s-sidecar", name),
	}
}

func ownerRef(c *v1alpha1.OTelCollector) metav1.OwnerReference {
	controller := true
	block := true
	return metav1.OwnerReference{
		APIVersion:         v1alpha1.GroupVersion.String(),
		Kind:               "OTelCollector",
		Name:               c.Name,
		UID:                c.UID,
		Controller:         &controller,
		BlockOwnerDeletion: &block,
	}
}

func collectorObjectMeta(c *v1alpha1.OTelCollector, name, component string) metav1.ObjectMeta {
	ns := c.Namespace
	if ns == "" {
		ns = "monitoring-system"
	}
	return metav1.ObjectMeta{
		Name:            name,
		Namespace:       ns,
		Labels:          CollectorLabels(c.Name, component),
		OwnerReferences: []metav1.OwnerReference{ownerRef(c)},
	}
}

func podSecurityContext() *corev1.PodSecurityContext {
	nonRoot := true
	fsGroup := int64(65532)
	seccomp := corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
	return &corev1.PodSecurityContext{
		RunAsNonRoot:   &nonRoot,
		RunAsUser:      ptrInt64(65532),
		RunAsGroup:     ptrInt64(65532),
		FSGroup:        &fsGroup,
		SeccompProfile: &seccomp,
	}
}

func containerSecurityContext() *corev1.SecurityContext {
	nonRoot := true
	noPriv := false
	readOnly := true
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: &noPriv,
		Privileged:               &noPriv,
		ReadOnlyRootFilesystem:   &readOnly,
		RunAsNonRoot:             &nonRoot,
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		AppArmorProfile:          &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeRuntimeDefault},
	}
}

func ptrInt64(v int64) *int64 { return &v }
func ptrInt32(v int32) *int32 { return &v }
func ptrBool(v bool) *bool    { return &v }

// Package-level parsed static quantities. These constants are validated by
// tests; no render helper parses an untrusted quantity with a panicking helper.
var (
	agentQueueQuantity    = resource.MustParse(AgentQueueSize)
	gatewayQueueQuantity  = resource.MustParse(GatewayQueueSize)
	brokerStorageQuantity = resource.MustParse(BrokerStorageSize)
	sidecarQueueQuantity  = resource.MustParse("1Gi")
	// initContainerResources is a static package-level value so mutation
	// evaluation never parses resource quantities at request time.
	initContainerResources = mustStaticResources("50m", "64Mi", "200m", "256Mi")
)

// mustStaticResources builds package-level constant resource requirements;
// invalid constant literals fail at package init/test time, never in request
// handling.
func mustStaticResources(reqCPU, reqMem, limCPU, limMem string) corev1.ResourceRequirements {
	rr, err := containerResources(reqCPU, reqMem, limCPU, limMem)
	if err != nil {
		panic(fmt.Sprintf("invalid static container resource constants: %v", err))
	}
	return rr
}

// parseResourceQuantity parses a Kubernetes resource quantity without
// panicking and returns an actionable error.
func parseResourceQuantity(field, raw string) (resource.Quantity, error) {
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return resource.Quantity{}, fmt.Errorf("%s resource quantity %q is invalid", field, raw)
	}
	return q, nil
}

// containerResources parses request/limit quantities returning an error rather
// than panicking (render helpers must never panic on input).
func containerResources(reqCPU, reqMem, limCPU, limMem string) (corev1.ResourceRequirements, error) {
	rqCPU, err := parseResourceQuantity("cpu request", reqCPU)
	if err != nil {
		return corev1.ResourceRequirements{}, err
	}
	rqMem, err := parseResourceQuantity("memory request", reqMem)
	if err != nil {
		return corev1.ResourceRequirements{}, err
	}
	lqCPU, err := parseResourceQuantity("cpu limit", limCPU)
	if err != nil {
		return corev1.ResourceRequirements{}, err
	}
	lqMem, err := parseResourceQuantity("memory limit", limMem)
	if err != nil {
		return corev1.ResourceRequirements{}, err
	}
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    rqCPU,
			corev1.ResourceMemory: rqMem,
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    lqCPU,
			corev1.ResourceMemory: lqMem,
		},
	}, nil
}

// applyResourceLimitOverrides applies spec.resourceLimits overrides, returning
// an error for an unparseable quantity.
func applyResourceLimitOverrides(base corev1.ResourceRequirements, limits *v1alpha1.ResourceLimits) (corev1.ResourceRequirements, error) {
	if limits == nil {
		return base, nil
	}
	if limits.CPU != "" {
		q, err := parseResourceQuantity("resourceLimits.cpu", limits.CPU)
		if err != nil {
			return corev1.ResourceRequirements{}, err
		}
		base.Limits[corev1.ResourceCPU] = q
	}
	if limits.Memory != "" {
		q, err := parseResourceQuantity("resourceLimits.memory", limits.Memory)
		if err != nil {
			return corev1.ResourceRequirements{}, err
		}
		base.Limits[corev1.ResourceMemory] = q
	}
	return base, nil
}

// RenderCollectorConfig renders a deterministic OpenTelemetry Collector stable
// configuration YAML for the collector spec. Invalid specs return an error and
// the caller preserves the previously applied healthy configuration.
func RenderCollectorConfig(c *v1alpha1.OTelCollector, opts RenderOptions) (string, error) {
	if c == nil {
		return "", fmt.Errorf("collector is required")
	}
	if err := ValidateOTelCollectorSpec(&c.Spec); err != nil {
		return "", err
	}
	cfg := buildCollectorConfig(c, opts)
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("marshal collector config: %w", err)
	}
	return string(raw), nil
}

func buildCollectorConfig(c *v1alpha1.OTelCollector, opts RenderOptions) map[string]interface{} {
	receivers := map[string]interface{}{}
	for _, r := range c.Spec.Receivers {
		t := componentType(r)
		switch {
		case r == "otlp" || r == "otlp/grpc":
			receivers[r] = map[string]interface{}{
				"protocols": map[string]interface{}{
					"grpc": map[string]interface{}{"endpoint": "0.0.0.0:4317"},
				},
			}
		case r == "otlp/http":
			receivers[r] = map[string]interface{}{
				"protocols": map[string]interface{}{
					"http": map[string]interface{}{"endpoint": "0.0.0.0:4318"},
				},
			}
		case t == "prometheus":
			receivers[r] = map[string]interface{}{"config": map[string]interface{}{"scrape_configs": []interface{}{}}}
		default:
			receivers[r] = map[string]interface{}{}
		}
	}

	processors := map[string]interface{}{
		"memory_limiter": map[string]interface{}{
			"check_interval":  "1s",
			"limit_mib":       400,
			"spike_limit_mib": 100,
		},
		// Loop-prevention guard: self-observability spans are dropped by
		// resource attribute so they can never be re-ingested recursively.
		"filter/self_trace": map[string]interface{}{
			"error_mode": "ignore",
			"traces": map[string]interface{}{
				"span": []interface{}{
					`resource.attributes["service.name"] == "otel-pipeline"`,
				},
			},
		},
	}
	procList := []string{"memory_limiter", "filter/self_trace"}
	if c.Spec.EffectiveBatchEnabled() {
		timeout := "5s"
		if c.Spec.Batch != nil && c.Spec.Batch.TimeoutMs != nil {
			timeout = fmt.Sprintf("%dms", *c.Spec.Batch.TimeoutMs)
		}
		batch := map[string]interface{}{"timeout": timeout, "send_batch_size": float64(8192)}
		if c.Spec.Batch != nil && c.Spec.Batch.BatchSize != nil {
			batch["send_batch_size"] = float64(*c.Spec.Batch.BatchSize)
		}
		processors["batch"] = batch
		procList = append(procList, "batch")
	} else {
		// Explicitly disabled; still add a pass-through batch processor name is
		// not added to the pipeline.
	}
	if c.Spec.TraceSampling != nil {
		switch c.Spec.TraceSampling.Strategy {
		case "head":
			pct := 10.0
			if c.Spec.TraceSampling.Percentage != nil {
				pct = *c.Spec.TraceSampling.Percentage
			}
			processors["probabilistic_sampler"] = map[string]interface{}{"sampling_percentage": pct}
			procList = append(procList, "probabilistic_sampler")
		case "tail":
			pct := 10.0
			if c.Spec.TraceSampling.Percentage != nil {
				pct = *c.Spec.TraceSampling.Percentage
			}
			processors["tail_sampling"] = map[string]interface{}{
				"decision_wait": "10s",
				"num_traces":    float64(50000),
				"policies": []interface{}{
					map[string]interface{}{"name": "sampling", "type": "probabilistic", "percentage": pct},
				},
			}
			procList = append(procList, "tail_sampling")
		case "always_off":
			processors["probabilistic_sampler"] = map[string]interface{}{"sampling_percentage": 0.0}
			procList = append(procList, "probabilistic_sampler")
		}
		if len(c.Spec.TraceSampling.CorrelationKeys) > 0 {
			attrs := make([]interface{}, 0, len(c.Spec.TraceSampling.CorrelationKeys))
			for _, k := range c.Spec.TraceSampling.CorrelationKeys {
				attrs = append(attrs, map[string]interface{}{"key": k, "action": "upsert"})
			}
			processors["resource/correlation"] = map[string]interface{}{"attributes": attrs}
			procList = append(procList, "resource/correlation")
		}
	}
	resourceAttrs := []interface{}{}
	if opts.ClusterID != "" {
		resourceAttrs = append(resourceAttrs, map[string]interface{}{"key": "clusterId", "value": opts.ClusterID, "action": "upsert"})
	}
	if resourceAttrs != nil {
		processors["resource/enrich"] = map[string]interface{}{
			"attributes": append(resourceAttrs, map[string]interface{}{"key": "enrichTenantId", "value": fmt.Sprintf("%t", c.Spec.EffectiveEnrichTenantID()), "action": "upsert"}),
		}
		procList = append(procList, "resource/enrich")
	}
	if len(c.Spec.RelabelingRules) > 0 {
		processors["relabel"] = map[string]interface{}{"rules": relabelRuleConfig(c.Spec.RelabelingRules)}
		procList = append(procList, "relabel")
	}
	if len(c.Spec.Downsampling) > 0 {
		rules := make([]interface{}, 0, len(c.Spec.Downsampling))
		for _, d := range c.Spec.Downsampling {
			rules = append(rules, map[string]interface{}{
				"match":              d.Match,
				"min_age_seconds":    d.MinAgeSeconds,
				"resolution_seconds": d.ResolutionSeconds,
				"aggregation":        d.Aggregation,
			})
		}
		processors["downsample"] = map[string]interface{}{"rules": rules}
		procList = append(procList, "downsample")
	}
	if c.Spec.CardinalityLimits != nil {
		limitCfg := map[string]interface{}{
			"overflow_action":  string(c.Spec.EffectiveOverflowAction()),
			"tenant_isolation": effectiveTenantIsolation(c.Spec.CardinalityLimits),
		}
		if c.Spec.CardinalityLimits.MaxSeriesPerTenant != nil {
			limitCfg["max_series_per_tenant"] = *c.Spec.CardinalityLimits.MaxSeriesPerTenant
		}
		if c.Spec.CardinalityLimits.MaxLabelCardinality != nil {
			limitCfg["max_label_cardinality"] = *c.Spec.CardinalityLimits.MaxLabelCardinality
		}
		processors["cardinality"] = limitCfg
		procList = append(procList, "cardinality")
	}
	if len(c.Spec.RetentionTiers) > 0 {
		tiers := make([]interface{}, 0, len(c.Spec.RetentionTiers))
		for _, t := range c.Spec.RetentionTiers {
			entry := map[string]interface{}{"name": t.Name, "days": t.Days}
			if t.ResolutionSeconds != nil {
				entry["resolution_seconds"] = *t.ResolutionSeconds
			}
			if t.ExportTarget != "" {
				entry["export_target"] = t.ExportTarget
			}
			tiers = append(tiers, entry)
		}
		processors["retention"] = map[string]interface{}{"tiers": tiers, "handoff": "C2-A3-open-u3-storage-aging"}
		procList = append(procList, "retention")
	}
	// Include any user-declared processors that are not already configured.
	for _, p := range c.Spec.Processors {
		if _, exists := processors[p]; exists {
			continue
		}
		t := componentType(p)
		switch t {
		case "batch":
			processors[p] = map[string]interface{}{"timeout": "5s"}
		case "memory_limiter":
			processors[p] = map[string]interface{}{"check_interval": "1s", "limit_mib": 400}
		case "tail_sampling":
			processors[p] = map[string]interface{}{"decision_wait": "10s"}
		case "probabilistic_sampler":
			processors[p] = map[string]interface{}{"sampling_percentage": 10.0}
		case "resource":
			processors[p] = map[string]interface{}{"attributes": []interface{}{}}
		default:
			processors[p] = map[string]interface{}{}
		}
		procList = append(procList, p)
	}

	exporters := map[string]interface{}{}
	exportNames := make([]string, 0, len(c.Spec.Exporters)+1)
	for _, e := range c.Spec.Exporters {
		t := componentType(e)
		switch t {
		case "otlp":
			exporters[e] = map[string]interface{}{
				"endpoint": opts.endpoint("otlp"),
				"tls":      map[string]interface{}{"insecure": false, "ca_file": "/etc/otel-collector/ca/ca.crt"},
			}
		case "otlphttp":
			exporters[e] = map[string]interface{}{
				"endpoint": "https://" + opts.endpoint("otlp"),
				"tls":      map[string]interface{}{"ca_file": "/etc/otel-collector/ca/ca.crt"},
			}
		case "prometheus":
			exporters[e] = map[string]interface{}{"endpoint": "0.0.0.0:8889"}
		case "prometheusremotewrite":
			exporters[e] = map[string]interface{}{
				"endpoint": "https://" + opts.endpoint("prometheus") + "/api/v1/write",
				"tls":      map[string]interface{}{"ca_file": "/etc/otel-collector/ca/ca.crt"},
			}
		case "kafka":
			exporters[e] = map[string]interface{}{
				"brokers": []string{opts.broker()},
				"topic":   kafkaTopic(opts),
				"tls": map[string]interface{}{
					"ca_file":   "/etc/otel-collector/kafka/ca.crt",
					"cert_file": "/etc/otel-collector/kafka/tls.crt",
					"key_file":  "/etc/otel-collector/kafka/tls.key",
				},
			}
		case "kinesis":
			endpoint := c.Spec.Streaming
			ep := opts.KinesisEndpoint
			if endpoint != nil && endpoint.Endpoint != "" {
				ep = endpoint.Endpoint
			}
			exporters[e] = map[string]interface{}{
				"endpoint": ep,
				"stream":   kafkaTopic(opts),
				"tls":      map[string]interface{}{"ca_file": "/etc/otel-collector/ca/ca.crt"},
			}
		case "file":
			exporters[e] = map[string]interface{}{"path": "/dev/stdout"}
		default:
			exporters[e] = map[string]interface{}{}
		}
		exportNames = append(exportNames, e)
	}
	if c.Spec.EffectiveStreamingBackend() == "kafka" {
		if !containsString(exportNames, "kafka/streaming") {
			exporters["kafka/streaming"] = map[string]interface{}{
				"brokers": []string{opts.broker()},
				"topic":   kafkaTopic(opts),
				"tls": map[string]interface{}{
					"ca_file":   "/etc/otel-collector/kafka/ca.crt",
					"cert_file": "/etc/otel-collector/kafka/tls.crt",
					"key_file":  "/etc/otel-collector/kafka/tls.key",
				},
			}
			exportNames = append(exportNames, "kafka/streaming")
		}
	}
	if c.Spec.EffectiveStreamingBackend() == "kinesis" {
		if !containsString(exportNames, "kinesis/streaming") {
			ep := ""
			if c.Spec.Streaming != nil {
				ep = c.Spec.Streaming.Endpoint
			}
			exporters["kinesis/streaming"] = map[string]interface{}{
				"endpoint": ep,
				"stream":   kafkaTopic(opts),
				"tls":      map[string]interface{}{"ca_file": "/etc/otel-collector/ca/ca.crt"},
			}
			exportNames = append(exportNames, "kinesis/streaming")
		}
	}
	if len(exportNames) == 0 {
		exportNames = []string{"logging"}
		exporters["logging"] = map[string]interface{}{}
	}
	receiverNames := make([]string, 0, len(c.Spec.Receivers))
	for _, r := range c.Spec.Receivers {
		receiverNames = append(receiverNames, r)
	}
	sort.Strings(receiverNames)
	sort.Strings(procList)
	sort.Strings(exportNames)
	// keep deterministic primary ordering with memory_limiter first
	procList = orderedProcessors(procList)

	pipelines := map[string]interface{}{
		"traces": map[string]interface{}{
			"receivers":  receiverNames,
			"processors": procList,
			"exporters":  exportNames,
		},
		"metrics": map[string]interface{}{
			"receivers":  receiverNames,
			"processors": procList,
			"exporters":  exportNames,
		},
		"logs": map[string]interface{}{
			"receivers":  receiverNames,
			"processors": procList,
			"exporters":  exportNames,
		},
	}
	return map[string]interface{}{
		"extensions": map[string]interface{}{
			"health_check": map[string]interface{}{"endpoint": fmt.Sprintf("0.0.0.0:%d", HealthCheckPort)},
		},
		"receivers":  receivers,
		"processors": processors,
		"exporters":  exporters,
		"service": map[string]interface{}{
			"extensions": []string{"health_check"},
			"pipelines":  pipelines,
		},
	}
}

func effectiveTenantIsolation(c *v1alpha1.CardinalityLimits) bool {
	if c == nil || c.TenantIsolation == nil {
		return true
	}
	return *c.TenantIsolation
}

func kafkaTopic(opts RenderOptions) string {
	if strings.TrimSpace(opts.KafkaTopic) != "" {
		return opts.KafkaTopic
	}
	return "telemetry.ingest"
}

func orderedProcessors(sorted []string) []string {
	priority := map[string]int{"memory_limiter": 0, "filter/self_trace": 1, "batch": 90}
	out := append([]string(nil), sorted...)
	sort.SliceStable(out, func(i, j int) bool {
		pi, iok := priority[out[i]]
		pj, jok := priority[out[j]]
		if !iok {
			pi = 50
		}
		if !jok {
			pj = 50
		}
		if pi == pj {
			return out[i] < out[j]
		}
		return pi < pj
	})
	return out
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func relabelRuleConfig(rules []v1alpha1.RelabelingRule) []interface{} {
	out := make([]interface{}, 0, len(rules))
	for _, r := range rules {
		entry := map[string]interface{}{
			"action":        r.Action,
			"source_labels": append([]string(nil), r.SourceLabels...),
		}
		if r.Regex != "" {
			entry["regex"] = r.Regex
		}
		if r.TargetLabel != "" {
			entry["target_label"] = r.TargetLabel
		}
		if r.Replacement != "" {
			entry["replacement"] = r.Replacement
		}
		if r.Modulus != nil {
			entry["modulus"] = *r.Modulus
		}
		out = append(out, entry)
	}
	return out
}

// ConfigHash returns a deterministic hash of the rendered config YAML.
func ConfigHash(configYAML string) string {
	sum := sha256.Sum256([]byte(configYAML))
	return hex.EncodeToString(sum[:])
}

// SidecarTemplate is the sidecar collector injection template for sidecar
// mode (applied by the U1 mutating webhook via the U4 mutation evaluator).
type SidecarTemplate struct {
	Container corev1.Container
	Volume    corev1.Volume
	MountPath string
}

// RenderedCollector is the deterministic set of owned resources for one
// OTelCollector.
type RenderedCollector struct {
	Collector           *v1alpha1.OTelCollector
	ConfigYAML          string
	ConfigHash          string
	ConfigMap           *corev1.ConfigMap
	ServiceAccount      *corev1.ServiceAccount
	DaemonSet           *appsv1.DaemonSet
	StatefulSet         *appsv1.StatefulSet
	Service             *corev1.Service
	GatewayService      *corev1.Service
	PodDisruptionBudget *policyv1.PodDisruptionBudget
	NetworkPolicy       *networkingv1.NetworkPolicy
	Sidecar             *SidecarTemplate
}

// RenderCollector renders every owned object for the collector including the
// mode-specific workload. It never mutates the input.
func RenderCollector(c *v1alpha1.OTelCollector, opts RenderOptions) (*RenderedCollector, error) {
	if c == nil {
		return nil, fmt.Errorf("collector is required")
	}
	cfgYAML, err := RenderCollectorConfig(c, opts)
	if err != nil {
		return nil, err
	}
	if opts.Namespace == "" {
		opts.Namespace = c.Namespace
	}
	if opts.Namespace == "" {
		opts.Namespace = "monitoring-system"
	}
	names := CollectorResourceNames(c.Name, c.Name)
	out := &RenderedCollector{
		Collector:  c,
		ConfigYAML: cfgYAML,
		ConfigHash: ConfigHash(cfgYAML),
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: collectorObjectMeta(c, names["configmap"], "config"),
		Data:       map[string]string{ConfigKey: cfgYAML},
	}
	cm.ObjectMeta.Annotations = map[string]string{"monitoring.platform.io/config-hash": out.ConfigHash}
	out.ConfigMap = cm

	sa := &corev1.ServiceAccount{
		ObjectMeta:                   collectorObjectMeta(c, names["serviceaccount"], "collector"),
		AutomountServiceAccountToken: ptrBool(false),
	}
	out.ServiceAccount = sa

	out.Service = renderCollectorService(c, nameFor(c, "service"), opts, false)
	out.NetworkPolicy = renderCollectorNetworkPolicy(c, nameFor(c, "networkpolicy"), opts)

	switch c.Spec.Mode {
	case v1alpha1.OTelCollectorModeDaemonSet:
		ds, derr := renderAgentDaemonSet(c, nameFor(c, "daemonset"), opts)
		if derr != nil {
			return nil, derr
		}
		out.DaemonSet = ds
	case v1alpha1.OTelCollectorModeDeployment:
		sts, serr := renderGatewayStatefulSet(c, nameFor(c, "statefulset"), opts)
		if serr != nil {
			return nil, serr
		}
		out.StatefulSet = sts
		out.GatewayService = renderCollectorService(c, nameFor(c, "gatewayService"), opts, true)
		out.PodDisruptionBudget = renderGatewayPDB(c, nameFor(c, "pdb"))
	case v1alpha1.OTelCollectorModeSidecar:
		tmpl, terr := renderSidecarTemplate(c, nameFor(c, "sidecarConfig"), opts)
		if terr != nil {
			return nil, terr
		}
		out.Sidecar = tmpl
	}
	return out, nil
}

func nameFor(c *v1alpha1.OTelCollector, key string) string {
	return CollectorResourceNames(c.Name, c.Name)[key]
}

func renderCollectorService(c *v1alpha1.OTelCollector, name string, opts RenderOptions, gateway bool) *corev1.Service {
	component := "agent"
	if gateway {
		component = "gateway"
	}
	return &corev1.Service{
		ObjectMeta: collectorObjectMeta(c, name, component+"-service"),
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: CollectorLabels(c.Name, component),
			Ports: []corev1.ServicePort{
				{Name: "otlp-grpc", Port: 4317, TargetPort: intstr.FromInt32(4317), Protocol: corev1.ProtocolTCP},
				{Name: "otlp-http", Port: 4318, TargetPort: intstr.FromInt32(4318), Protocol: corev1.ProtocolTCP},
			},
		},
	}
}

func renderCollectorNetworkPolicy(c *v1alpha1.OTelCollector, name string, opts RenderOptions) *networkingv1.NetworkPolicy {
	component, _ := modeComponent(c.Spec.Mode)
	// Default: any cluster pod may send OTLP. Restricted mode narrows to
	// explicit CIDRs and/or namespaces.
	peers := []networkingv1.NetworkPolicyPeer{}
	if opts.IngressRestricted {
		for _, cidr := range opts.AllowedCIDRs {
			cidrCopy := cidr
			peers = append(peers, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidrCopy}})
		}
		for _, ns := range opts.AllowedNamespaces {
			peers = append(peers, networkingv1.NetworkPolicyPeer{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": ns}}})
		}
		if len(peers) == 0 {
			// Restricted with no allowed sources admits nobody.
			peers = []networkingv1.NetworkPolicyPeer{}
		}
	} else {
		peers = append(peers, networkingv1.NetworkPolicyPeer{NamespaceSelector: &metav1.LabelSelector{}})
	}
	ingress := []networkingv1.NetworkPolicyIngressRule{}
	if len(peers) > 0 {
		ingress = append(ingress, networkingv1.NetworkPolicyIngressRule{
			From: peers,
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptrProtocol(corev1.ProtocolTCP), Port: ptrIntOrString(4317)},
				{Protocol: ptrProtocol(corev1.ProtocolTCP), Port: ptrIntOrString(4318)},
			},
		})
	}
	return &networkingv1.NetworkPolicy{
		ObjectMeta: collectorObjectMeta(c, name, "networkpolicy"),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: CollectorLabels(c.Name, component)},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:     ingress,
		},
	}
}

func ptrProtocol(p corev1.Protocol) *corev1.Protocol { return &p }
func ptrIntOrString(v int32) *intstr.IntOrString {
	x := intstr.FromInt32(v)
	return &x
}

func modeComponent(mode v1alpha1.OTelCollectorMode) (string, string) {
	switch mode {
	case v1alpha1.OTelCollectorModeDeployment:
		return "gateway", "gateway"
	case v1alpha1.OTelCollectorModeSidecar:
		return "sidecar", "sidecar"
	default:
		return "agent", "daemonset"
	}
}

func collectorVolumes(c *v1alpha1.OTelCollector, gateway bool) []corev1.Volume {
	agentLimit := agentQueueQuantity.DeepCopy()
	queue := corev1.Volume{
		Name: "queue",
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &agentLimit},
		},
	}
	if gateway {
		// StatefulSet volumeClaimTemplate "queue" supplies the volume.
		queue = corev1.Volume{Name: "queue"}
	}
	return []corev1.Volume{
		{
			Name: "config",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: nameFor(c, "configmap")},
				},
			},
		},
		{
			Name: "ca",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: "monitoring-backend-ca"},
					Optional:             ptrBool(true),
				},
			},
		},
		{
			Name: "kafka-client",
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: "monitoring-kafka-client-tls",
					Optional:   ptrBool(true),
				},
			},
		},
		queue,
	}
}

func collectorVolumeMounts() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		{Name: "config", MountPath: ConfigMountPath, ReadOnly: true},
		{Name: "ca", MountPath: "/etc/otel-collector/ca", ReadOnly: true},
		{Name: "kafka-client", MountPath: "/etc/otel-collector/kafka", ReadOnly: true},
		{Name: "queue", MountPath: QueueMountPath},
	}
}

func collectorContainer(c *v1alpha1.OTelCollector, name string, opts RenderOptions, resources corev1.ResourceRequirements) corev1.Container {
	return corev1.Container{
		Name:            "collector",
		Image:           opts.image(),
		ImagePullPolicy: corev1.PullIfNotPresent,
		Args:            []string{"--config=" + ConfigMountPath + "/" + ConfigKey},
		Ports: []corev1.ContainerPort{
			{Name: "otlp-grpc", ContainerPort: 4317, Protocol: corev1.ProtocolTCP},
			{Name: "otlp-http", ContainerPort: 4318, Protocol: corev1.ProtocolTCP},
			{Name: "health", ContainerPort: HealthCheckPort, Protocol: corev1.ProtocolTCP},
		},
		SecurityContext: containerSecurityContext(),
		Resources:       resources,
		VolumeMounts:    collectorVolumeMounts(),
		LivenessProbe: &corev1.Probe{
			ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intstr.FromInt32(HealthCheckPort)}},
			InitialDelaySeconds: 15, PeriodSeconds: 20, TimeoutSeconds: 3, FailureThreshold: 3,
		},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intstr.FromInt32(HealthCheckPort)}},
			InitialDelaySeconds: 5, PeriodSeconds: 10, TimeoutSeconds: 3, FailureThreshold: 3,
		},
	}
}

func podSpecForCollector(c *v1alpha1.OTelCollector, opts RenderOptions, container corev1.Container, gateway bool) corev1.PodSpec {
	spec := corev1.PodSpec{
		ServiceAccountName:            nameFor(c, "serviceaccount"),
		AutomountServiceAccountToken:  ptrBool(false),
		TerminationGracePeriodSeconds: ptrInt64(30),
		SecurityContext:               podSecurityContext(),
		Containers:                    []corev1.Container{container},
		Volumes:                       collectorVolumes(c, gateway),
	}
	if len(c.Spec.NodePlacement) > 0 {
		spec.NodeSelector = map[string]string{}
		for k, v := range c.Spec.NodePlacement {
			spec.NodeSelector[k] = v
		}
	}
	return spec
}

func renderAgentDaemonSet(c *v1alpha1.OTelCollector, name string, opts RenderOptions) (*appsv1.DaemonSet, error) {
	base, err := containerResources("200m", "256Mi", "1", "1Gi")
	if err != nil {
		return nil, err
	}
	resources, err := applyResourceLimitOverrides(base, c.Spec.ResourceLimits)
	if err != nil {
		return nil, err
	}
	container := collectorContainer(c, "agent", opts, resources)
	podSpec := podSpecForCollector(c, opts, container, false)
	podSpec.Tolerations = []corev1.Toleration{{Operator: corev1.TolerationOpExists}}
	labels := CollectorLabels(c.Name, "agent")
	return &appsv1.DaemonSet{
		ObjectMeta: collectorObjectMeta(c, name, "agent"),
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{"monitoring.platform.io/config-hash": ConfigHash(mustConfig(c, opts))}},
				Spec:       podSpec,
			},
		},
	}, nil
}

func mustConfig(c *v1alpha1.OTelCollector, opts RenderOptions) string {
	y, err := RenderCollectorConfig(c, opts)
	if err != nil {
		return ""
	}
	return y
}

func renderGatewayStatefulSet(c *v1alpha1.OTelCollector, name string, opts RenderOptions) (*appsv1.StatefulSet, error) {
	base, err := containerResources("500m", "512Mi", "2", "2Gi")
	if err != nil {
		return nil, err
	}
	resources, err := applyResourceLimitOverrides(base, c.Spec.ResourceLimits)
	if err != nil {
		return nil, err
	}
	container := collectorContainer(c, "gateway", opts, resources)
	replicas := opts.gatewayReplicas()
	podSpec := podSpecForCollector(c, opts, container, true)
	podSpec.Affinity = &corev1.Affinity{
		PodAntiAffinity: &corev1.PodAntiAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
				Weight: 100,
				PodAffinityTerm: corev1.PodAffinityTerm{
					TopologyKey:   "kubernetes.io/hostname",
					LabelSelector: &metav1.LabelSelector{MatchLabels: CollectorLabels(c.Name, "gateway")},
				},
			}},
		},
	}
	labels := CollectorLabels(c.Name, "gateway")
	return &appsv1.StatefulSet{
		ObjectMeta: collectorObjectMeta(c, name, "gateway"),
		Spec: appsv1.StatefulSetSpec{
			ServiceName: nameFor(c, "gatewayService"),
			Replicas:    ptrInt32(replicas),
			Selector:    &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{"monitoring.platform.io/config-hash": ConfigHash(mustConfig(c, opts))}},
				Spec:       podSpec,
			},
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{{
				ObjectMeta: metav1.ObjectMeta{Name: "queue", Labels: labels},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: gatewayQueueQuantity.DeepCopy()},
					},
				},
			}},
		},
	}, nil
}

func renderGatewayPDB(c *v1alpha1.OTelCollector, name string) *policyv1.PodDisruptionBudget {
	minAvail := intstr.FromInt32(1)
	return &policyv1.PodDisruptionBudget{
		ObjectMeta: collectorObjectMeta(c, name, "gateway"),
		Spec: policyv1.PodDisruptionBudgetSpec{
			MinAvailable: &minAvail,
			Selector:     &metav1.LabelSelector{MatchLabels: CollectorLabels(c.Name, "gateway")},
		},
	}
}

func renderSidecarTemplate(c *v1alpha1.OTelCollector, configName string, opts RenderOptions) (*SidecarTemplate, error) {
	image := opts.image()
	resources, err := containerResources("100m", "128Mi", "500m", "512Mi")
	if err != nil {
		return nil, err
	}
	container := corev1.Container{
		Name:            "otel-collector-sidecar",
		Image:           image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Args:            []string{"--config=" + ConfigMountPath + "/" + ConfigKey},
		Ports: []corev1.ContainerPort{
			{Name: "otlp-grpc", ContainerPort: 4317, Protocol: corev1.ProtocolTCP},
			{Name: "otlp-http", ContainerPort: 4318, Protocol: corev1.ProtocolTCP},
		},
		SecurityContext: containerSecurityContext(),
		Resources:       resources,
		VolumeMounts: []corev1.VolumeMount{
			{Name: "otel-sidecar-config", MountPath: ConfigMountPath, ReadOnly: true},
			{Name: "otel-sidecar-queue", MountPath: QueueMountPath},
		},
	}
	volume := corev1.Volume{
		Name: "otel-sidecar-config",
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: configName},
			},
		},
	}
	return &SidecarTemplate{Container: container, Volume: volume, MountPath: ConfigMountPath}, nil
}

// OwnedObjects returns every rendered object for ownership reconciliation.
func (r *RenderedCollector) OwnedObjects() []interface{} {
	out := []interface{}{r.ConfigMap, r.ServiceAccount, r.Service, r.NetworkPolicy}
	if r.DaemonSet != nil {
		out = append(out, r.DaemonSet)
	}
	if r.StatefulSet != nil {
		out = append(out, r.StatefulSet)
	}
	if r.GatewayService != nil {
		out = append(out, r.GatewayService)
	}
	if r.PodDisruptionBudget != nil {
		out = append(out, r.PodDisruptionBudget)
	}
	return out
}

// HasOwnershipMarkers reports whether obj carries the U4 managed-by label and
// the expected collector label, used by the owner guard before any mutation.
func HasOwnershipMarkers(labels map[string]string, collector string) bool {
	if labels == nil {
		return false
	}
	if labels[LabelManagedBy] != ManagedByValue {
		return false
	}
	if collector != "" && labels[LabelCollector] != collector {
		return false
	}
	return true
}

// debugConfigJSON renders the config as canonical JSON for hash stability
// tests.
func debugConfigJSON(cfg map[string]interface{}) string {
	b, _ := json.Marshal(cfg)
	return string(b)
}
