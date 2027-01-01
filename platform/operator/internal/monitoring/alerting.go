package monitoring

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	sigsyaml "sigs.k8s.io/yaml"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Rule and Alertmanager ConfigMap names/annotations.
const (
	RulesConfigMapPrefix          = "monitoring-stack-%s-rules"
	AlertmanagerConfigMapPrefix   = "monitoring-stack-%s-alertmanager-config"
	RuleFileSuffix                = ".yaml"
	AlertmanagerConfigDataKey     = "alertmanager.yaml"
	AnnotationAppliedRuleHash     = "monitoring.platform.io/applied-rule-hash"
	AnnotationAppliedAMConfigHash = "monitoring.platform.io/applied-alertmanager-config-hash"
)

// RulesConfigMapName returns the per-stack rule ConfigMap name.
func RulesConfigMapName(stackName string) string {
	return fmt.Sprintf(RulesConfigMapPrefix, stackName)
}

// AlertmanagerConfigMapName returns the per-stack Alertmanager config
// ConfigMap name.
func AlertmanagerConfigMapName(stackName string) string {
	return fmt.Sprintf(AlertmanagerConfigMapPrefix, stackName)
}

// AlertingResult reports validation/apply status and hashes.
type AlertingResult struct {
	ValidationStatus          string // Valid or Invalid
	ValidationError           string
	AppliedRuleHash           string
	AlertmanagerHash          string
	AlertmanagerStatus        string
	Applied                   bool
	Changed                   bool
	RuleConfigMapName         string
	AlertmanagerConfigMapName string
}

// AlertingManager validates and applies per-tenant alerting rules and
// Alertmanager routing as ConfigMaps only (no PrometheusRule CRDs).
type AlertingManager struct {
	Client       client.Client
	Clock        ports.Clock
	Metrics      *Metrics
	Recorder     record.EventRecorder
	ReloadClient ReloadClient
	Log          logr.Logger
}

// ReloadClient reloads Prometheus/Mimir and Alertmanager configurations over
// TLS after ConfigMap updates. The stack is passed so implementations can
// resolve the per-stack endpoint and CA Secret.
type ReloadClient interface {
	Reload(ctx context.Context, stack *v1alpha1.MonitoringStack, component string) error
}

// ExecutorReloadClient submits reload jobs to the bounded external I/O
// executor (dedup key <namespace>/<stack>/alerting-reload-<component>).
type ExecutorReloadClient struct {
	Executor   *Executor
	ReloadFunc func(ctx context.Context, stack *v1alpha1.MonitoringStack, component string) error
	Timeout    time.Duration
}

// Reload implements ReloadClient.
func (c *ExecutorReloadClient) Reload(_ context.Context, stack *v1alpha1.MonitoringStack, component string) error {
	if c == nil || c.Executor == nil || c.ReloadFunc == nil || stack == nil {
		return fmt.Errorf("executor reload client is not configured")
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	stackCopy := stack.DeepCopy()
	job := ExternalJob{
		Key:       fmt.Sprintf("%s/%s/%s-%s", stack.Namespace, stack.Name, JobTypeAlertingReload, component),
		Namespace: stack.Namespace,
		StackName: stack.Name,
		JobType:   JobTypeAlertingReload,
		Timeout:   timeout,
		Fn: func(jctx context.Context) error {
			return c.ReloadFunc(jctx, stackCopy, component)
		},
	}
	if !c.Executor.Submit(job) {
		return fmt.Errorf("external I/O queue saturated; alerting reload for %s deferred", component)
	}
	return nil
}

// HTTPReloadClient posts to the component's /-/reload endpoint over HTTPS.
type HTTPReloadClient struct {
	ComponentURLs map[string]string
	Client        *http.Client
	Path          string
}

// NewHTTPReloadClient builds a reload client trusting caPEM (or system roots
// when empty).
func NewHTTPReloadClient(urls map[string]string, caPEM []byte, timeout time.Duration) *HTTPReloadClient {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(caPEM) > 0 {
		pool, err := systemPoolWith(caPEM)
		if err == nil {
			tlsConfig.RootCAs = pool
		}
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &HTTPReloadClient{
		ComponentURLs: urls,
		Client:        &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: tlsConfig}},
		Path:          "/-/reload",
	}
}

// Reload implements ReloadClient.
func (c *HTTPReloadClient) Reload(ctx context.Context, _ *v1alpha1.MonitoringStack, component string) error {
	if c == nil {
		return fmt.Errorf("reload client is not configured")
	}
	base := strings.TrimRight(c.ComponentURLs[component], "/")
	if base == "" {
		return fmt.Errorf("no reload endpoint configured for component %s", component)
	}
	path := c.Path
	if path == "" {
		path = "/-/reload"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, nil)
	if err != nil {
		return fmt.Errorf("build reload request: %w", err)
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return fmt.Errorf("reload %s: %s", component, observability.Redact(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("reload %s returned HTTP %d", component, resp.StatusCode)
	}
	return nil
}

// Apply parses, validates and applies rule and Alertmanager ConfigMaps. An
// invalid rule/config is rejected terminally while the previously applied
// ConfigMaps and hashes remain unchanged (BR4.2).
func (m *AlertingManager) Apply(ctx context.Context, stack *v1alpha1.MonitoringStack, raw []runtime.RawExtension) (AlertingResult, error) {
	res := AlertingResult{
		ValidationStatus:          "Valid",
		AlertmanagerStatus:        "Valid",
		RuleConfigMapName:         RulesConfigMapName(stack.Name),
		AlertmanagerConfigMapName: AlertmanagerConfigMapName(stack.Name),
	}
	if m == nil || m.Client == nil {
		return res, fmt.Errorf("alerting manager client is not configured")
	}
	existingRules, rulesHash, err := m.readExistingConfigMap(ctx, stack, RulesConfigMapName(stack.Name), AnnotationAppliedRuleHash)
	if err != nil {
		return res, err
	}
	existingAM, amHash, err := m.readExistingConfigMap(ctx, stack, AlertmanagerConfigMapName(stack.Name), AnnotationAppliedAMConfigHash)
	if err != nil {
		return res, err
	}
	res.AppliedRuleHash = rulesHash
	res.AlertmanagerHash = amHash

	rules, configs, parseErr := ParseAlertingInputs(raw)
	if parseErr != nil {
		res.ValidationStatus = "Invalid"
		res.AlertmanagerStatus = "Invalid"
		res.ValidationError = observability.Redact(parseErr.Error())
		m.Metrics.IncAlertRulesApplied("invalid")
		if strings.Contains(parseErr.Error(), "AlertmanagerConfig") {
			m.emit(stack, "Warning", EventAlertmanagerConfigFail, "Alertmanager configuration rejected: "+res.ValidationError)
		} else {
			m.emit(stack, "Warning", EventAlertRuleInvalid, "Alerting configuration rejected: "+res.ValidationError)
		}
		if m.Log.GetSink() != nil {
			m.Log.Info("alerting configuration rejected; previous rules preserved", "stack", stack.Name, "namespace", stack.Namespace)
		}
		return res, nil
	}
	if len(rules) == 0 && len(configs) == 0 {
		// Ensure Alertmanager always has a valid base configuration ConfigMap
		// to mount even when no tenant routes are declared yet.
		if existingAM == nil {
			cm, berr := BuildAlertmanagerConfigMap(stack, nil)
			if berr != nil {
				return res, berr
			}
			hash := hashConfigMapData(cm.Data)
			cm.Annotations[AnnotationAppliedAMConfigHash] = hash
			applied, aerr := m.applyConfigMap(ctx, stack, cm, existingAM)
			if aerr != nil {
				m.Metrics.IncAlertRulesApplied("failure")
				return res, aerr
			}
			res.AlertmanagerHash = hash
			res.Applied = true
			res.Changed = applied
			if applied {
				m.Metrics.IncAlertRulesApplied("success")
				m.emit(stack, "Normal", EventAlertmanagerConfigOK, "Base Alertmanager configuration applied")
			}
		}
		return res, nil
	}
	changed := false
	if len(rules) > 0 {
		cm := BuildRulesConfigMap(stack, rules)
		hash := hashConfigMapData(cm.Data)
		cm.Annotations[AnnotationAppliedRuleHash] = hash
		if rulesHash != hash || existingRules == nil {
			applied, applyErr := m.applyConfigMap(ctx, stack, cm, existingRules)
			if applyErr != nil {
				m.Metrics.IncAlertRulesApplied("failure")
				m.emit(stack, "Warning", EventAlertmanagerConfigFail, "Alerting rule apply failed: "+observability.Redact(applyErr.Error()))
				return res, applyErr
			}
			if applied {
				changed = true
			}
			res.AppliedRuleHash = hash
		} else {
			res.AppliedRuleHash = hash
		}
		if existingRules == nil || rulesHash != hash {
			res.Changed = res.Changed || changed
		}
	}
	if len(configs) > 0 {
		cm, buildErr := BuildAlertmanagerConfigMap(stack, configs)
		if buildErr != nil {
			res.ValidationStatus = "Invalid"
			res.AlertmanagerStatus = "Invalid"
			res.ValidationError = observability.Redact(buildErr.Error())
			m.Metrics.IncAlertRulesApplied("invalid")
			m.emit(stack, "Warning", EventAlertmanagerConfigFail, "Alertmanager configuration rejected: "+res.ValidationError)
			return res, nil
		}
		hash := hashConfigMapData(cm.Data)
		cm.Annotations[AnnotationAppliedAMConfigHash] = hash
		if amHash != hash || existingAM == nil {
			applied, applyErr := m.applyConfigMap(ctx, stack, cm, existingAM)
			if applyErr != nil {
				m.Metrics.IncAlertRulesApplied("failure")
				m.emit(stack, "Warning", EventAlertmanagerConfigFail, "Alertmanager config apply failed: "+observability.Redact(applyErr.Error()))
				return res, applyErr
			}
			if applied {
				changed = true
			}
			res.AlertmanagerHash = hash
		} else {
			res.AlertmanagerHash = hash
		}
	}
	res.Applied = true
	res.Changed = changed
	if changed {
		m.Metrics.IncAlertRulesApplied("success")
		if m.Recorder != nil {
			m.emit(stack, "Normal", EventAlertRuleApplied, "Tenant alerting rules applied as ConfigMap rule files")
			if len(configs) > 0 {
				m.emit(stack, "Normal", EventAlertmanagerConfigOK, "Tenant-scoped Alertmanager routes applied")
			}
		}
		if m.ReloadClient != nil {
			if len(rules) > 0 {
				if err := m.ReloadClient.Reload(ctx, stack, ComponentPrometheus); err != nil {
					m.emit(stack, "Warning", EventGrafanaProvisioning, "Prometheus rule reload failed: "+observability.Redact(err.Error()))
					return res, fmt.Errorf("reload Prometheus rules: %w", err)
				}
			}
			if len(configs) > 0 {
				if err := m.ReloadClient.Reload(ctx, stack, ComponentAlertmanager); err != nil {
					m.emit(stack, "Warning", EventAlertmanagerConfigFail, "Alertmanager reload failed: "+observability.Redact(err.Error()))
					return res, fmt.Errorf("reload Alertmanager config: %w", err)
				}
			}
		}
	}
	return res, nil
}

func (m *AlertingManager) emit(stack *v1alpha1.MonitoringStack, eventType, reason, message string) {
	if m.Recorder == nil || stack == nil {
		return
	}
	m.Recorder.Event(stack, eventType, reason, observability.Redact(message))
}

func (m *AlertingManager) readExistingConfigMap(ctx context.Context, stack *v1alpha1.MonitoringStack, name, hashAnnotation string) (*corev1.ConfigMap, string, error) {
	cm := &corev1.ConfigMap{}
	err := m.Client.Get(ctx, client.ObjectKey{Namespace: stack.Namespace, Name: name}, cm)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("get ConfigMap %s/%s: %w", stack.Namespace, name, err)
	}
	hash := ""
	if cm.Annotations != nil {
		hash = cm.Annotations[hashAnnotation]
	}
	if hash == "" {
		hash = hashConfigMapData(cm.Data)
	}
	return cm, hash, nil
}

func (m *AlertingManager) applyConfigMap(ctx context.Context, stack *v1alpha1.MonitoringStack, desired *corev1.ConfigMap, existing *corev1.ConfigMap) (bool, error) {
	if existing != nil {
		// Strict two-marker guard: never overwrite an unlabeled, foreign or
		// other-stack ConfigMap.
		if !isOwnedByStack(existing.Labels, stack.Name) {
			return false, fmt.Errorf("refusing to update ConfigMap %s/%s: missing %s=%s/%s=%s ownership markers", stack.Namespace, desired.Name, LabelManagedBy, ManagedByValue, LabelStack, stack.Name)
		}
		// Preserve previous applied hashes unless desired carries its own.
		if desired.Annotations == nil {
			desired.Annotations = map[string]string{}
		}
		for _, key := range []string{AnnotationAppliedRuleHash, AnnotationAppliedAMConfigHash} {
			if desired.Annotations[key] == "" && existing.Annotations != nil && existing.Annotations[key] != "" {
				desired.Annotations[key] = existing.Annotations[key]
			}
		}
		if configMapsEqual(existing, desired) {
			return false, nil
		}
		updated := existing.DeepCopy()
		updated.Labels = desired.Labels
		updated.Data = desired.Data
		updated.Annotations = desired.Annotations
		if err := m.Client.Update(ctx, updated); err != nil {
			return false, fmt.Errorf("update ConfigMap %s/%s: %w", stack.Namespace, desired.Name, err)
		}
		return true, nil
	}
	if err := m.Client.Create(ctx, desired); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return false, nil
		}
		return false, fmt.Errorf("create ConfigMap %s/%s: %w", stack.Namespace, desired.Name, err)
	}
	return true, nil
}

func configMapsEqual(a, b *corev1.ConfigMap) bool {
	if len(a.Data) != len(b.Data) {
		return false
	}
	for k, v := range a.Data {
		bv, ok := b.Data[k]
		if !ok || bv != v {
			return false
		}
	}
	return true
}

func hashConfigMapData(data map[string]string) string {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(data[k]))
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func isOwnedByStack(labels map[string]string, stackName string) bool {
	return labels != nil && labels[LabelManagedBy] == ManagedByValue && labels[LabelStack] == stackName
}

// renderedRule / renderedGroup are the Prometheus rule file structures.
type renderedGroup struct {
	Name     string         `json:"name"`
	Interval string         `json:"interval,omitempty"`
	Rules    []renderedRule `json:"rules"`
}

type renderedRule struct {
	Alert       string            `json:"alert,omitempty"`
	Record      string            `json:"record,omitempty"`
	Expr        string            `json:"expr"`
	For         string            `json:"for,omitempty"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type renderedRuleFile struct {
	Groups []renderedGroup `json:"groups"`
}

// BuildRulesConfigMap builds monitoring-stack-<stack>-rules with one
// <tenantId>.yaml key per tenant and the canonical tenantId label on every
// rule (SD-4). Multiple rule sets for one tenant merge groups.
func BuildRulesConfigMap(stack *v1alpha1.MonitoringStack, rules []AlertingRule) *corev1.ConfigMap {
	byTenant := map[string][]renderedGroup{}
	for _, set := range rules {
		for _, group := range set.EffectiveGroups() {
			rg := renderedGroup{Name: group.Name, Interval: group.Interval}
			for _, rule := range group.Rules {
				labels := map[string]string{}
				for k, v := range rule.Labels {
					labels[k] = v
				}
				labels[LabelTenantCanon] = set.TenantId
				labels[ManagedRuleLabel] = ManagedRuleValue
				ann := map[string]string{}
				for k, v := range rule.Annotations {
					ann[k] = v
				}
				rg.Rules = append(rg.Rules, renderedRule{
					Alert: rule.Alert, Record: rule.Record, Expr: rule.Expr, For: rule.For,
					Labels: labels, Annotations: ann,
				})
			}
			byTenant[set.TenantId] = append(byTenant[set.TenantId], rg)
		}
	}
	tenants := make([]string, 0, len(byTenant))
	for t := range byTenant {
		tenants = append(tenants, t)
	}
	sort.Strings(tenants)
	data := map[string]string{}
	for _, tenant := range tenants {
		doc := renderedRuleFile{Groups: byTenant[tenant]}
		raw, err := sigsyaml.Marshal(doc)
		if err != nil {
			// Marshal of our own plain structs cannot fail; keep deterministic.
			raw = []byte("groups: []\n")
		}
		data[tenant+RuleFileSuffix] = string(raw)
	}
	return &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      RulesConfigMapName(stack.Name),
			Namespace: stack.Namespace,
			Labels: map[string]string{
				LabelManagedBy: ManagedByValue,
				LabelStack:     stack.Name,
				LabelComponent: "rules",
			},
			OwnerReferences: ownerRefs(stack),
			Annotations:     map[string]string{},
		},
		Data: data,
	}
}

// BuildAlertmanagerConfigMap builds monitoring-stack-<stack>-alertmanager-config
// with per-tenant sub-routes carrying the canonical tenantId="<tenantId>"
// matcher, continue:false and receiver names prefixed tenant-<tenantId>-
// (no secret values are written; credentials reference mounted Secret files).
func BuildAlertmanagerConfigMap(stack *v1alpha1.MonitoringStack, configs []AlertmanagerConfig) (*corev1.ConfigMap, error) {
	sorted := append([]AlertmanagerConfig(nil), configs...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].TenantId == sorted[j].TenantId {
			return sorted[i].ReceiverId < sorted[j].ReceiverId
		}
		return sorted[i].TenantId < sorted[j].TenantId
	})
	routes := make([]map[string]interface{}, 0, len(sorted))
	receivers := make([]map[string]interface{}, 0, len(sorted)+1)
	receivers = append(receivers, map[string]interface{}{"name": "default-noop"})
	for _, cfg := range sorted {
		if err := ValidateAlertmanagerConfig(&cfg); err != nil {
			return nil, err
		}
		receiverName := fmt.Sprintf("tenant-%s-%s", cfg.TenantId, cfg.ReceiverId)
		routes = append(routes, map[string]interface{}{
			"receiver": receiverName,
			"matchers": []string{TenantMatcher(cfg.TenantId)},
			"continue": false,
		})
		receivers = append(receivers, renderReceiver(cfg, receiverName))
	}
	root := map[string]interface{}{
		"receiver": "default-noop",
		"routes":   routes,
	}
	doc := map[string]interface{}{
		"route":     root,
		"receivers": receivers,
	}
	raw, err := sigsyaml.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("render Alertmanager config: %w", err)
	}
	return &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      AlertmanagerConfigMapName(stack.Name),
			Namespace: stack.Namespace,
			Labels: map[string]string{
				LabelManagedBy: ManagedByValue,
				LabelStack:     stack.Name,
				LabelComponent: "alertmanager-config",
			},
			OwnerReferences: ownerRefs(stack),
			Annotations:     map[string]string{},
		},
		Data: map[string]string{AlertmanagerConfigDataKey: string(raw)},
	}, nil
}

func renderReceiver(cfg AlertmanagerConfig, receiverName string) map[string]interface{} {
	credPath := ""
	if cfg.CredentialSecretRef != nil {
		key := cfg.CredentialSecretRef.Key
		if key == "" {
			key = "credentials"
		}
		credPath = fmt.Sprintf("/etc/alertmanager/secrets/%s/%s", cfg.CredentialSecretRef.Name, key)
	}
	out := map[string]interface{}{"name": receiverName}
	switch cfg.ReceiverType {
	case "webhook":
		wh := map[string]interface{}{}
		if cfg.ReceiverURL != "" {
			wh["url"] = cfg.ReceiverURL
		}
		if credPath != "" {
			wh["http_config"] = map[string]interface{}{
				"authorization": map[string]interface{}{"credentials_file": credPath},
			}
		}
		out["webhook_configs"] = []interface{}{wh}
	case "email":
		em := map[string]interface{}{}
		if cfg.ReceiverURL != "" {
			em["to"] = cfg.ReceiverURL
		}
		out["email_configs"] = []interface{}{em}
	case "slack":
		sl := map[string]interface{}{}
		if credPath != "" {
			sl["api_url_file"] = credPath
		}
		out["slack_configs"] = []interface{}{sl}
	case "pagerduty":
		pd := map[string]interface{}{}
		if credPath != "" {
			pd["service_key_file"] = credPath
		}
		out["pagerduty_configs"] = []interface{}{pd}
	case "opsgenie":
		og := map[string]interface{}{}
		if credPath != "" {
			og["api_key_file"] = credPath
		}
		out["opsgenie_configs"] = []interface{}{og}
	case "teams":
		mt := map[string]interface{}{}
		if cfg.ReceiverURL != "" {
			mt["webhook_url"] = cfg.ReceiverURL
		}
		out["msteams_configs"] = []interface{}{mt}
	}
	return out
}

// MarshalAlertingRuleForTest is a helper exposing canonical rule YAML for
// tests without re-implementing rendering.
func MarshalAlertingRuleForTest(stack *v1alpha1.MonitoringStack, rules []AlertingRule) map[string]string {
	return BuildRulesConfigMap(stack, rules).Data
}
