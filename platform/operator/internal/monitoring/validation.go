package monitoring

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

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

// Ownership labels used on every object U3 renders. The controller refuses to
// update or delete any object missing both markers (SD-1).
const (
	LabelManagedBy   = "app.kubernetes.io/managed-by"
	ManagedByValue   = "operator-core-u3"
	LabelStack       = "monitoring.platform.io/stack"
	LabelComponent   = "monitoring.platform.io/component"
	LabelRole        = "monitoring.platform.io/role"
	LabelTenant      = "monitoring.platform.io/tenant"
	LabelTenantCanon = "tenantId"
	ManagedRuleLabel = "managed_by"
	ManagedRuleValue = "monitoring-platform-u3"
)

var (
	tenantIdRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	nameRE     = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

// ValidTenantId reports whether tenantId is a valid tenant identifier.
func ValidTenantId(tenantId string) bool {
	return tenantId != "" && len(tenantId) <= 253 && tenantIdRE.MatchString(tenantId)
}

// ValidateMonitoringStackSpec validates a MonitoringStack spec, delegating to
// the API type's validation (Contract 2, C2-A1, C2-A2) with secret-free errors.
func ValidateMonitoringStackSpec(spec v1alpha1.MonitoringStackSpec) error {
	if err := spec.Validate(); err != nil {
		return fmt.Errorf("validate MonitoringStack spec: %w", err)
	}
	return nil
}

// ValidateSecretReference validates the C2-A1 refinement on a component
// credential reference.
func ValidateSecretReference(component string, ref *v1alpha1.SecretReference) error {
	return v1alpha1.ValidateSecretReference(component, ref)
}

// ---------------------------------------------------------------------------
// AlertingRule
// ---------------------------------------------------------------------------

// AlertingRule is a per-tenant Prometheus-compatible alerting rule set declared
// in MonitoringStack.spec.alertingRules.
type AlertingRule struct {
	RuleId           string            `json:"ruleId,omitempty"`
	TenantId         string            `json:"tenantId"`
	Namespace        string            `json:"namespace,omitempty"`
	Spec             *AlertingRuleSpec `json:"spec,omitempty"`
	Groups           []RuleGroup       `json:"groups,omitempty"`
	ValidationStatus string            `json:"validationStatus,omitempty"`
	ValidationError  string            `json:"validationError,omitempty"`
	AppliedRuleHash  string            `json:"appliedRuleHash,omitempty"`
}

// AlertingRuleSpec holds Prometheus rule groups.
type AlertingRuleSpec struct {
	Groups []RuleGroup `json:"groups"`
}

// RuleGroup is a Prometheus rule group.
type RuleGroup struct {
	Name     string     `json:"name"`
	Interval string     `json:"interval,omitempty"`
	Rules    []RuleSpec `json:"rules"`
}

// RuleSpec is one Prometheus alerting/recording rule.
type RuleSpec struct {
	Alert       string            `json:"alert,omitempty"`
	Record      string            `json:"record,omitempty"`
	Expr        string            `json:"expr"`
	For         string            `json:"for,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// EffectiveGroups returns the rule groups whether declared under spec.groups
// or directly at the top level.
func (r *AlertingRule) EffectiveGroups() []RuleGroup {
	if r == nil {
		return nil
	}
	if r.Spec != nil && len(r.Spec.Groups) > 0 {
		return r.Spec.Groups
	}
	return r.Groups
}

// ValidateAlertingRuleSet validates a single alerting rule set: tenantId is
// required and valid, rule groups/rules are non-empty, every rule has an alert
// name, a valid PromQL expression and a matching canonical tenantId label.
func ValidateAlertingRuleSet(set *AlertingRule) error {
	if set == nil {
		return fmt.Errorf("alerting rule set is missing")
	}
	if !ValidTenantId(set.TenantId) {
		return fmt.Errorf("alerting rule %q: tenantId is required and must be a valid identifier", set.RuleId)
	}
	groups := set.EffectiveGroups()
	if len(groups) == 0 {
		return fmt.Errorf("alerting rule set for tenant %q: at least one rule group is required", set.TenantId)
	}
	seenGroups := map[string]struct{}{}
	for gi, group := range groups {
		if strings.TrimSpace(group.Name) == "" {
			return fmt.Errorf("alerting rule set for tenant %q: groups[%d].name is required", set.TenantId, gi)
		}
		if _, dup := seenGroups[group.Name]; dup {
			return fmt.Errorf("alerting rule set for tenant %q: duplicate rule group name %q", set.TenantId, group.Name)
		}
		seenGroups[group.Name] = struct{}{}
		if len(group.Rules) == 0 {
			return fmt.Errorf("alerting rule set for tenant %q: group %q must contain at least one rule", set.TenantId, group.Name)
		}
		for ri, rule := range group.Rules {
			if strings.TrimSpace(rule.Alert) == "" && strings.TrimSpace(rule.Record) == "" {
				return fmt.Errorf("alerting rule set for tenant %q: group %q rules[%d] requires alert or record", set.TenantId, group.Name, ri)
			}
			if strings.TrimSpace(rule.Expr) == "" {
				return fmt.Errorf("alerting rule set for tenant %q: group %q rules[%d] requires expr", set.TenantId, group.Name, ri)
			}
			if err := ValidatePromQL(rule.Expr); err != nil {
				return fmt.Errorf("alerting rule set for tenant %q: group %q rules[%d] invalid PromQL: %v", set.TenantId, group.Name, ri, err)
			}
			if label, ok := rule.Labels[LabelTenantCanon]; ok && label != set.TenantId {
				return fmt.Errorf("alerting rule set for tenant %q: group %q rules[%d] carries cross-tenant label tenantId=%q", set.TenantId, group.Name, ri, label)
			}
		}
	}
	return nil
}

// ValidatePromQL performs a bounded syntactic check of a PromQL expression:
// balanced delimiters/quotes, non-empty expression, no dangling binary operator
// and no statement separators. Full semantic validation is performed by the
// Prometheus reload endpoint (a rejected reload becomes a terminal condition).
func ValidatePromQL(expr string) error {
	s := strings.TrimSpace(expr)
	if s == "" {
		return fmt.Errorf("expression is empty")
	}
	if strings.ContainsAny(s, ";\n\r") {
		return fmt.Errorf("expression contains a statement separator or newline")
	}
	if strings.HasPrefix(s, "{") && !strings.Contains(s, "}") {
		return fmt.Errorf("unbalanced braces")
	}
	var stack []rune
	inString := rune(0)
	escaped := false
	for _, r := range s {
		if inString != 0 {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == inString {
				inString = 0
			}
			continue
		}
		switch r {
		case '"', '\'', '`':
			inString = r
		case '(', '[', '{':
			stack = append(stack, r)
		case ')', ']', '}':
			if len(stack) == 0 {
				return fmt.Errorf("unbalanced delimiter %q", r)
			}
			open := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if (r == ')' && open != '(') || (r == ']' && open != '[') || (r == '}' && open != '{') {
				return fmt.Errorf("mismatched delimiter %q", r)
			}
		}
	}
	if inString != 0 {
		return fmt.Errorf("unterminated string literal")
	}
	if len(stack) != 0 {
		return fmt.Errorf("unbalanced delimiter %q", stack[len(stack)-1])
	}
	for _, op := range []string{"==", "!=", ">=", "<=", "=~", "!~", "+", "-", "*", "/", "%", "^", ">", "<", "="} {
		if strings.HasSuffix(s, op) {
			// "-" and "+" are not valid trailing tokens either; comparison and
			// arithmetic operators need a right-hand operand.
			return fmt.Errorf("expression ends with dangling operator %q", op)
		}
	}
	if strings.HasPrefix(s, "==") || strings.HasPrefix(s, "!=") || strings.HasPrefix(s, ">") || strings.HasPrefix(s, "<") {
		return fmt.Errorf("expression starts with a comparison operator")
	}
	return nil
}

// ---------------------------------------------------------------------------
// AlertmanagerConfig
// ---------------------------------------------------------------------------

// SecretRef is a generic same-namespace Secret key reference used by
// Alertmanager receiver configuration (never an inline credential).
type SecretRef struct {
	Name string `json:"name"`
	Key  string `json:"key,omitempty"`
}

// AlertmanagerConfig is a tenant-scoped Alertmanager routing/receiver
// declaration.
type AlertmanagerConfig struct {
	ReceiverId          string             `json:"receiverId"`
	StackId             string             `json:"stackId"`
	TenantId            string             `json:"tenantId"`
	ReceiverType        string             `json:"receiverType"`
	ReceiverURL         string             `json:"receiverURL,omitempty"`
	Route               *AlertmanagerRoute `json:"route"`
	CredentialSecretRef *SecretRef         `json:"credentialSecretRef,omitempty"`
	Status              string             `json:"status,omitempty"`
}

// AlertmanagerRoute is a tenant-scoped Alertmanager route.
type AlertmanagerRoute struct {
	Matchers       []string            `json:"matchers,omitempty"`
	Receiver       string              `json:"receiver,omitempty"`
	Continue       bool                `json:"continue,omitempty"`
	GroupBy        []string            `json:"groupBy,omitempty"`
	GroupWait      string              `json:"groupWait,omitempty"`
	GroupInterval  string              `json:"groupInterval,omitempty"`
	RepeatInterval string              `json:"repeatInterval,omitempty"`
	Routes         []AlertmanagerRoute `json:"routes,omitempty"`
}

var supportedReceiverTypes = map[string]bool{
	"webhook": true, "email": true, "slack": true, "pagerduty": true, "opsgenie": true, "teams": true,
}

// TenantMatcher is the canonical Alertmanager matcher for a tenant.
func TenantMatcher(tenantId string) string {
	return fmt.Sprintf(`tenantId="%s"`, tenantId)
}

// ValidateAlertmanagerConfig validates a tenant-scoped AlertmanagerConfig:
// tenantId/stackId/receiverId required, supported receiver type, route
// carry the canonical tenantId="<tenantId>" matcher, receiver names prefixed
// tenant-<tenantId>-, continue:false and no cross-tenant references.
func ValidateAlertmanagerConfig(cfg *AlertmanagerConfig) error {
	if cfg == nil {
		return fmt.Errorf("AlertmanagerConfig is missing")
	}
	if !ValidTenantId(cfg.TenantId) {
		return fmt.Errorf("AlertmanagerConfig: tenantId is required and must be a valid identifier")
	}
	if strings.TrimSpace(cfg.StackId) == "" {
		return fmt.Errorf("AlertmanagerConfig for tenant %q: stackId is required", cfg.TenantId)
	}
	if strings.TrimSpace(cfg.ReceiverId) == "" || !nameRE.MatchString(cfg.ReceiverId) {
		return fmt.Errorf("AlertmanagerConfig for tenant %q: receiverId is required and must be a lowercase identifier", cfg.TenantId)
	}
	if !supportedReceiverTypes[cfg.ReceiverType] {
		return fmt.Errorf("AlertmanagerConfig for tenant %q: unsupported receiverType %q", cfg.TenantId, cfg.ReceiverType)
	}
	if cfg.CredentialSecretRef != nil {
		if strings.TrimSpace(cfg.CredentialSecretRef.Name) == "" {
			return fmt.Errorf("AlertmanagerConfig for tenant %q: credentialSecretRef.name is required", cfg.TenantId)
		}
	}
	if strings.TrimSpace(cfg.ReceiverURL) != "" {
		isURL := strings.Contains(cfg.ReceiverURL, "://") || cfg.ReceiverType == "webhook" || cfg.ReceiverType == "teams"
		if isURL {
			if err := validateHTTPSURL("AlertmanagerConfig.receiverURL", cfg.ReceiverURL); err != nil {
				return fmt.Errorf("AlertmanagerConfig for tenant %q: %w", cfg.TenantId, err)
			}
		}
	}
	if cfg.Route == nil {
		return fmt.Errorf("AlertmanagerConfig for tenant %q: route is required", cfg.TenantId)
	}
	if err := validateAlertmanagerRoute(cfg.Route, cfg.TenantId, true); err != nil {
		return fmt.Errorf("AlertmanagerConfig for tenant %q: %w", cfg.TenantId, err)
	}
	return nil
}

func validateAlertmanagerRoute(route *AlertmanagerRoute, tenantId string, isRoot bool) error {
	if route == nil {
		return fmt.Errorf("route is missing")
	}
	if route.Continue {
		return fmt.Errorf("route continue must be false so alerts cannot fall through to another tenant or default receiver")
	}
	hasCanonical := false
	for _, m := range route.Matchers {
		mm := strings.ReplaceAll(strings.TrimSpace(m), " ", "")
		if strings.HasPrefix(mm, "tenantId") {
			want := TenantMatcher(tenantId)
			if mm != want {
				return fmt.Errorf("route matcher %q does not match required tenant isolation matcher %q", m, want)
			}
			hasCanonical = true
		}
	}
	if isRoot && !hasCanonical {
		return fmt.Errorf("route must contain required matcher %q", TenantMatcher(tenantId))
	}
	if route.Receiver != "" {
		prefix := fmt.Sprintf("tenant-%s-", tenantId)
		if !strings.HasPrefix(route.Receiver, prefix) {
			return fmt.Errorf("route receiver %q must be prefixed %q", route.Receiver, prefix)
		}
	}
	for i := range route.Routes {
		child := &route.Routes[i]
		if child.Receiver == "" && len(child.Matchers) == 0 {
			return fmt.Errorf("routes[%d] must reference a tenant receiver or tenant matcher", i)
		}
		// Matchers on child routes must also be tenant scoped if present.
		for _, m := range child.Matchers {
			mm := strings.ReplaceAll(strings.TrimSpace(m), " ", "")
			if strings.HasPrefix(mm, "tenantId") && mm != TenantMatcher(tenantId) {
				return fmt.Errorf("routes[%d] matcher %q is cross-tenant", i, m)
			}
		}
		if child.Receiver != "" {
			prefix := fmt.Sprintf("tenant-%s-", tenantId)
			if !strings.HasPrefix(child.Receiver, prefix) {
				return fmt.Errorf("routes[%d] receiver %q must be prefixed %q", i, child.Receiver, prefix)
			}
		}
		if child.Continue {
			return fmt.Errorf("routes[%d] continue must be false", i)
		}
		if err := validateAlertmanagerRoute(child, tenantId, false); err != nil {
			return fmt.Errorf("routes[%d]: %w", i, err)
		}
	}
	return nil
}

// ParseAlertingInputs decodes MonitoringStack.spec.alertingRules entries into
// AlertingRule sets and AlertmanagerConfig declarations. An entry carrying
// receiverId/route is an AlertmanagerConfig; otherwise it is an AlertingRule.
func ParseAlertingInputs(raw []runtime.RawExtension) ([]AlertingRule, []AlertmanagerConfig, error) {
	var rules []AlertingRule
	var configs []AlertmanagerConfig
	for i, entry := range raw {
		if len(entry.Raw) == 0 {
			return nil, nil, fmt.Errorf("alertingRules[%d] is empty", i)
		}
		var probe map[string]interface{}
		if err := json.Unmarshal(entry.Raw, &probe); err != nil {
			return nil, nil, fmt.Errorf("alertingRules[%d] is not valid JSON", i)
		}
		if _, isAM := probe["receiverId"]; isAM {
			var cfg AlertmanagerConfig
			if err := json.Unmarshal(entry.Raw, &cfg); err != nil {
				return nil, nil, fmt.Errorf("alertingRules[%d] invalid AlertmanagerConfig: %v", i, err)
			}
			if err := ValidateAlertmanagerConfig(&cfg); err != nil {
				return nil, nil, err
			}
			configs = append(configs, cfg)
			continue
		}
		if _, hasRoute := probe["route"]; hasRoute {
			var cfg AlertmanagerConfig
			if err := json.Unmarshal(entry.Raw, &cfg); err != nil {
				return nil, nil, fmt.Errorf("alertingRules[%d] invalid AlertmanagerConfig: %v", i, err)
			}
			if err := ValidateAlertmanagerConfig(&cfg); err != nil {
				return nil, nil, err
			}
			configs = append(configs, cfg)
			continue
		}
		var rule AlertingRule
		if err := json.Unmarshal(entry.Raw, &rule); err != nil {
			return nil, nil, fmt.Errorf("alertingRules[%d] invalid AlertingRule: %v", i, err)
		}
		if err := ValidateAlertingRuleSet(&rule); err != nil {
			return nil, nil, err
		}
		rules = append(rules, rule)
	}
	return rules, configs, nil
}

// ---------------------------------------------------------------------------
// Dashboard catalog
// ---------------------------------------------------------------------------

// Dashboard is a declarative Grafana dashboard catalog entry.
type Dashboard struct {
	DashboardId    string              `json:"dashboardId"`
	Title          string              `json:"title"`
	HierarchyLevel string              `json:"hierarchyLevel"`
	TenantId       string              `json:"tenantId,omitempty"`
	CatalogRef     string              `json:"catalogRef,omitempty"`
	Folder         string              `json:"folder,omitempty"`
	Datasource     string              `json:"datasource,omitempty"`
	Queries        []DashboardQuery    `json:"queries,omitempty"`
	Variables      []DashboardVariable `json:"variables,omitempty"`
	Starter        bool                `json:"starter,omitempty"`
	DriftStatus    string              `json:"driftStatus,omitempty"`
	UID            string              `json:"uid,omitempty"`
}

// DashboardQuery is one panel query in a dashboard catalog entry.
type DashboardQuery struct {
	Datasource string `json:"datasource,omitempty"`
	Expr       string `json:"expr,omitempty"`
}

// DashboardVariable is a template variable (for drill-down hierarchy).
type DashboardVariable struct {
	Name   string   `json:"name"`
	Query  string   `json:"query,omitempty"`
	Values []string `json:"values,omitempty"`
}

// StarterHierarchyLevels are the starter dashboard hierarchy levels (BR3.1).
var StarterHierarchyLevels = []string{
	"node", "cluster", "namespace", "workload", "service", "pod", "container", "control-plane", "pipeline-health",
}

var hierarchyLevels = map[string]bool{
	"node": true, "cluster": true, "namespace": true, "tenant": true, "workload": true,
	"service": true, "pod": true, "container": true, "control-plane": true, "pipeline-health": true,
}

// StarterFolder returns the Grafana folder for a dashboard: tenant-scoped
// dashboards live in folder tenant-<tenantId>.
func StarterFolder(tenantId string) string {
	if tenantId == "" {
		return "monitoring-stack"
	}
	return "tenant-" + tenantId
}

// ValidateDashboard validates one dashboard catalog entry: hierarchy level,
// tenant id, valid datasource references and no cross-tenant references.
func ValidateDashboard(d *Dashboard) error {
	if d == nil {
		return fmt.Errorf("dashboard is missing")
	}
	if strings.TrimSpace(d.DashboardId) == "" {
		return fmt.Errorf("dashboardId is required")
	}
	if strings.TrimSpace(d.Title) == "" {
		return fmt.Errorf("dashboard %q: title is required", d.DashboardId)
	}
	if !hierarchyLevels[d.HierarchyLevel] {
		return fmt.Errorf("dashboard %q: hierarchyLevel %q is not one of node, cluster, namespace, tenant, workload, service, pod, container, control-plane, pipeline-health", d.DashboardId, d.HierarchyLevel)
	}
	if d.TenantId != "" && !ValidTenantId(d.TenantId) {
		return fmt.Errorf("dashboard %q: tenantId %q is not valid", d.DashboardId, d.TenantId)
	}
	for _, ref := range append([]string{d.Datasource}, queryDatasources(d.Queries)...) {
		if err := validateDatasourceRef(d.TenantId, ref); err != nil {
			return fmt.Errorf("dashboard %q: %w", d.DashboardId, err)
		}
	}
	return nil
}

func queryDatasources(queries []DashboardQuery) []string {
	out := make([]string, 0, len(queries))
	for _, q := range queries {
		out = append(out, q.Datasource)
	}
	return out
}

// validateDatasourceRef enforces dashboard datasource references: known
// base datasources, or tenant-prefixed tenant-<tenantId>-* matching the
// dashboard's tenantId. A tenant dashboard can never reference another
// tenant's datasource.
func validateDatasourceRef(tenantId, ref string) error {
	if ref == "" {
		return nil
	}
	switch ref {
	case "prometheus", "loki", "tempo":
		return nil
	}
	if strings.HasPrefix(ref, "tenant-") {
		if tenantId == "" {
			return fmt.Errorf("datasource %q is tenant-scoped but dashboard has no tenantId", ref)
		}
		prefix := "tenant-" + tenantId + "-"
		if !strings.HasPrefix(ref, prefix) {
			return fmt.Errorf("datasource %q is not scoped to tenant %q (cross-tenant reference rejected)", ref, tenantId)
		}
		suffix := strings.TrimPrefix(ref, prefix)
		switch suffix {
		case "prometheus", "loki", "tempo":
			return nil
		}
		return fmt.Errorf("datasource %q has unsupported tenant backend %q", ref, suffix)
	}
	return fmt.Errorf("unknown datasource %q (use prometheus, loki, tempo or tenant-%s-<backend>)", ref, tenantId)
}

// ParseDashboardCatalog parses MonitoringStack.spec.dashboards entries, which
// are either JSON dashboard catalog documents or starter hierarchy level names.
func ParseDashboardCatalog(entries []string) ([]Dashboard, error) {
	out := make([]Dashboard, 0, len(entries))
	seen := map[string]bool{}
	for i, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			return nil, fmt.Errorf("dashboards[%d] is empty", i)
		}
		var d Dashboard
		if strings.HasPrefix(trimmed, "{") {
			if err := json.Unmarshal([]byte(trimmed), &d); err != nil {
				return nil, fmt.Errorf("dashboards[%d] is not a valid dashboard catalog JSON document", i)
			}
		} else {
			if !hierarchyLevels[trimmed] {
				return nil, fmt.Errorf("dashboards[%d] %q is neither a dashboard JSON document nor a valid hierarchy level", i, trimmed)
			}
			d = Dashboard{
				DashboardId:    trimmed,
				Title:          starterTitle(trimmed),
				HierarchyLevel: trimmed,
				CatalogRef:     trimmed,
				Starter:        true,
				Datasource:     defaultDatasourceForLevel(trimmed),
			}
		}
		if err := ValidateDashboard(&d); err != nil {
			return nil, err
		}
		if d.UID == "" {
			d.UID = d.DashboardId
		}
		if d.Folder == "" {
			d.Folder = StarterFolder(d.TenantId)
		}
		if d.DriftStatus == "" {
			d.DriftStatus = "Pending"
		}
		if seen[d.DashboardId] {
			return nil, fmt.Errorf("dashboard id %q is declared more than once", d.DashboardId)
		}
		seen[d.DashboardId] = true
		out = append(out, d)
	}
	return out, nil
}

// ValidateDashboardCatalog parses and validates a dashboard catalog list.
func ValidateDashboardCatalog(entries []string) ([]Dashboard, error) {
	return ParseDashboardCatalog(entries)
}

func starterTitle(level string) string {
	switch level {
	case "node":
		return "Nodes"
	case "cluster":
		return "Cluster Overview"
	case "namespace":
		return "Namespaces"
	case "tenant":
		return "Tenants"
	case "workload":
		return "Workloads"
	case "service":
		return "Services"
	case "pod":
		return "Pods"
	case "container":
		return "Containers"
	case "control-plane":
		return "Control Plane"
	case "pipeline-health":
		return "Observability Pipeline Health"
	}
	return level
}

func defaultDatasourceForLevel(level string) string {
	switch level {
	case "pipeline-health":
		return "prometheus"
	case "pod", "container", "namespace", "control-plane":
		return "prometheus"
	default:
		return "prometheus"
	}
}
