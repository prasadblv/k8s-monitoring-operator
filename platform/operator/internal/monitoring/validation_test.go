package monitoring

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func rawExt(s string) runtime.RawExtension { return runtime.RawExtension{Raw: []byte(s)} }

func TestValidateMonitoringStackSpec(t *testing.T) {
	validAttach := v1alpha1.MonitoringStackSpec{
		Mode: v1alpha1.MonitoringStackModeAttach,
		Grafana: &v1alpha1.GrafanaComponent{
			Endpoint:            "https://grafana.internal:3000",
			CredentialSecretRef: &v1alpha1.SecretReference{Name: v1alpha1.MonitoringStackCredentialSecretName, Key: "grafana"},
		},
		Prometheus: &v1alpha1.PrometheusComponent{Endpoint: "https://prom.internal"},
		Loki:       &v1alpha1.LokiComponent{Endpoint: "https://loki.internal:8446"},
		Tempo:      &v1alpha1.TempoComponent{Endpoint: "https://tempo.internal"},
	}
	tests := []struct {
		name    string
		spec    v1alpha1.MonitoringStackSpec
		wantErr string
	}{
		{"managed default valid", v1alpha1.MonitoringStackSpec{Mode: v1alpha1.MonitoringStackModeManaged}, ""},
		{"attach valid", validAttach, ""},
		{"attach missing endpoint", v1alpha1.MonitoringStackSpec{Mode: v1alpha1.MonitoringStackModeAttach}, "grafana.endpoint is required"},
		{"attach http rejected", v1alpha1.MonitoringStackSpec{
			Mode:    v1alpha1.MonitoringStackModeAttach,
			Grafana: &v1alpha1.GrafanaComponent{Endpoint: "http://grafana.internal"},
		}, "must use https"},
		{"bad secret name", v1alpha1.MonitoringStackSpec{
			Mode: v1alpha1.MonitoringStackModeManaged,
			Grafana: &v1alpha1.GrafanaComponent{
				CredentialSecretRef: &v1alpha1.SecretReference{Name: "other"},
			},
		}, "monitoring-stack-credentials"},
		{"mimir backend valid managed", v1alpha1.MonitoringStackSpec{
			Mode:       v1alpha1.MonitoringStackModeManaged,
			Prometheus: &v1alpha1.PrometheusComponent{Backend: v1alpha1.PrometheusBackendMimir},
		}, ""},
		{"invalid backend", v1alpha1.MonitoringStackSpec{
			Mode:       v1alpha1.MonitoringStackModeManaged,
			Prometheus: &v1alpha1.PrometheusComponent{Backend: "thanos"},
		}, "backend must be prometheus or mimir"},
		{"retention below min", v1alpha1.MonitoringStackSpec{
			Mode:       v1alpha1.MonitoringStackModeManaged,
			Prometheus: &v1alpha1.PrometheusComponent{RetentionDays: testInt32(0)},
		}, "retentionDays"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateMonitoringStackSpec(tt.spec)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
				}
			}
		})
	}
}

func TestSecretReferenceValidation(t *testing.T) {
	if err := ValidateSecretReference("grafana", nil); err != nil {
		t.Fatalf("nil ref should be valid: %v", err)
	}
	if err := ValidateSecretReference("grafana", &v1alpha1.SecretReference{Name: v1alpha1.MonitoringStackCredentialSecretName}); err != nil {
		t.Fatalf("default key should be valid: %v", err)
	}
	if err := ValidateSecretReference("grafana", &v1alpha1.SecretReference{Name: "wrong"}); err == nil {
		t.Fatal("wrong Secret name must be rejected")
	}
	if err := ValidateSecretReference("loki", &v1alpha1.SecretReference{Name: v1alpha1.MonitoringStackCredentialSecretName, Key: "tempo"}); err == nil {
		t.Fatal("wrong component key must be rejected")
	}
}

func TestValidatePromQL(t *testing.T) {
	tests := []struct {
		name string
		expr string
		ok   bool
	}{
		{"bare metric", "up", true},
		{"selector", `up{job="api"} == 0`, true},
		{"aggregation", `sum(rate(http_requests_total{job="api"}[5m])) by (instance) > 100`, true},
		{"empty", "   ", false},
		{"unbalanced paren", "sum(rate(http_requests_total[5m])", false},
		{"unbalanced brace", `up{job="api"`, false},
		{"unterminated string", `up{job="api}`, false},
		{"dangling operator", "up ==", false},
		{"leading comparison", "== 1", false},
		{"statement separator", "up; down", false},
		{"mismatched delimiter", "sum(up]", false},
		{"unexpected closing", "up)", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePromQL(tt.expr)
			if (err == nil) != tt.ok {
				t.Fatalf("ValidatePromQL(%q) err = %v, want ok=%v", tt.expr, err, tt.ok)
			}
		})
	}
}

func TestValidateAlertingRuleSet(t *testing.T) {
	valid := &AlertingRule{
		RuleId:   "r1",
		TenantId: "tenant-a",
		Spec: &AlertingRuleSpec{Groups: []RuleGroup{{
			Name: "availability",
			Rules: []RuleSpec{{
				Alert:  "HighErrorRate",
				Expr:   `sum(rate(http_errors_total[5m])) > 5`,
				Labels: map[string]string{"severity": "critical"},
			}},
		}}},
	}
	if err := ValidateAlertingRuleSet(valid); err != nil {
		t.Fatalf("valid rule rejected: %v", err)
	}
	cases := []struct {
		name string
		rule *AlertingRule
		want string
	}{
		{"nil rule", nil, "missing"},
		{"missing tenantId", &AlertingRule{Spec: valid.Spec}, "tenantId is required"},
		{"no groups", &AlertingRule{TenantId: "t"}, "at least one rule group"},
		{"empty group name", &AlertingRule{TenantId: "t", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: " ", Rules: valid.Spec.Groups[0].Rules}}}}, "groups[0].name"},
		{"duplicate group", &AlertingRule{TenantId: "t", Spec: &AlertingRuleSpec{Groups: []RuleGroup{valid.Spec.Groups[0], valid.Spec.Groups[0]}}}, "duplicate rule group"},
		{"no rules", &AlertingRule{TenantId: "t", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: "g"}}}}, "at least one rule"},
		{"missing alert/record", &AlertingRule{TenantId: "t", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: "g", Rules: []RuleSpec{{Expr: "up"}}}}}}, "requires alert or record"},
		{"missing expr", &AlertingRule{TenantId: "t", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: "g", Rules: []RuleSpec{{Alert: "A"}}}}}}, "requires expr"},
		{"bad expr", &AlertingRule{TenantId: "t", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: "g", Rules: []RuleSpec{{Alert: "A", Expr: "sum(up"}}}}}}, "invalid PromQL"},
		{"cross tenant label", &AlertingRule{TenantId: "t", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: "g", Rules: []RuleSpec{{Alert: "A", Expr: "up", Labels: map[string]string{"tenantId": "other"}}}}}}}, "cross-tenant label"},
		{"flat groups valid", &AlertingRule{TenantId: "t", Groups: valid.Spec.Groups}, ""},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateAlertingRuleSet(tt.rule)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestValidateAlertmanagerConfig(t *testing.T) {
	valid := &AlertmanagerConfig{
		ReceiverId:   "ops-webhook",
		StackId:      "stack-a",
		TenantId:     "tenant-a",
		ReceiverType: "webhook",
		ReceiverURL:  "https://alerts.internal/hook",
		Route: &AlertmanagerRoute{
			Matchers: []string{`tenantId="tenant-a"`},
			Receiver: "tenant-tenant-a-ops-webhook",
			Routes: []AlertmanagerRoute{{
				Matchers: []string{`severity="critical"`},
				Receiver: "tenant-tenant-a-ops-webhook",
			}},
		},
	}
	if err := ValidateAlertmanagerConfig(valid); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := []struct {
		name string
		mut  func(*AlertmanagerConfig)
		want string
	}{
		{"nil", nil, "missing"},
		{"missing tenantId", func(c *AlertmanagerConfig) { c.TenantId = "" }, "tenantId is required"},
		{"missing stackId", func(c *AlertmanagerConfig) { c.StackId = "" }, "stackId is required"},
		{"bad receiverId", func(c *AlertmanagerConfig) { c.ReceiverId = "Bad Receiver" }, "receiverId"},
		{"bad receiverType", func(c *AlertmanagerConfig) { c.ReceiverType = "sms" }, "unsupported receiverType"},
		{"http receiver url", func(c *AlertmanagerConfig) { c.ReceiverURL = "http://alerts.internal" }, "must use https"},
		{"missing route", func(c *AlertmanagerConfig) { c.Route = nil }, "route is required"},
		{"missing matcher", func(c *AlertmanagerConfig) { c.Route.Matchers = nil }, "must contain required matcher"},
		{"wrong tenant matcher", func(c *AlertmanagerConfig) { c.Route.Matchers = []string{`tenantId="tenant-b"`} }, "does not match required tenant isolation matcher"},
		{"receiver wrong prefix", func(c *AlertmanagerConfig) { c.Route.Receiver = "ops-webhook" }, "must be prefixed"},
		{"continue true", func(c *AlertmanagerConfig) { c.Route.Continue = true }, "continue must be false"},
		{"child cross tenant", func(c *AlertmanagerConfig) { c.Route.Routes[0].Matchers = []string{`tenantId="tenant-b"`} }, "cross-tenant"},
		{"child receiver wrong prefix", func(c *AlertmanagerConfig) { c.Route.Routes[0].Receiver = "tenant-b-x" }, "must be prefixed"},
		{"child empty", func(c *AlertmanagerConfig) { c.Route.Routes = []AlertmanagerRoute{{Continue: false}} }, "must reference a tenant receiver"},
		{"credential missing name", func(c *AlertmanagerConfig) { c.CredentialSecretRef = &SecretRef{} }, "credentialSecretRef.name is required"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg := *valid
			route := *valid.Route
			route.Matchers = append([]string(nil), valid.Route.Matchers...)
			if len(valid.Route.Routes) > 0 {
				route.Routes = []AlertmanagerRoute{valid.Route.Routes[0]}
			}
			cfg.Route = &route
			if tt.mut == nil {
				err := ValidateAlertmanagerConfig(nil)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("nil error = %v, want %q", err, tt.want)
				}
				return
			}
			tt.mut(&cfg)
			err := ValidateAlertmanagerConfig(&cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
	// Empty child with receiver/matcher passes validation.
	childOK := *valid
	routeOK := *valid.Route
	routeOK.Routes = []AlertmanagerRoute{{Receiver: "tenant-tenant-a-ops-webhook"}}
	childOK.Route = &routeOK
	if err := ValidateAlertmanagerConfig(&childOK); err != nil {
		t.Fatalf("child route with receiver should be valid: %v", err)
	}
}

func TestParseAlertingInputs(t *testing.T) {
	ruleJSON := `{"ruleId":"r1","tenantId":"tenant-a","spec":{"groups":[{"name":"g","rules":[{"alert":"A","expr":"up == 0"}]}]}}`
	amJSON := `{"receiverId":"hook","stackId":"stack-a","tenantId":"tenant-a","receiverType":"webhook","receiverURL":"https://alerts.internal","route":{"matchers":["tenantId=\"tenant-a\""],"receiver":"tenant-tenant-a-hook"}}`
	rules, configs, err := ParseAlertingInputs([]runtime.RawExtension{rawExt(ruleJSON), rawExt(amJSON)})
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(rules) != 1 || len(configs) != 1 {
		t.Fatalf("got %d rules %d configs", len(rules), len(configs))
	}
	if _, _, err := ParseAlertingInputs([]runtime.RawExtension{{Raw: []byte("not-json")}}); err == nil {
		t.Fatal("invalid JSON must fail")
	}
	if _, _, err := ParseAlertingInputs([]runtime.RawExtension{{}}); err == nil {
		t.Fatal("empty raw extension must fail")
	}
	if _, _, err := ParseAlertingInputs([]runtime.RawExtension{rawExt(`{"route":{}}`)}); err == nil {
		t.Fatal("invalid AlertmanagerConfig must fail")
	}
	if _, _, err := ParseAlertingInputs([]runtime.RawExtension{rawExt(`{"tenantId":""}`)}); err == nil {
		t.Fatal("invalid AlertingRule must fail")
	}
}

func TestDashboardCatalogValidation(t *testing.T) {
	dashboards, err := ValidateDashboardCatalog([]string{"node", "cluster", `{"dashboardId":"d1","title":"Tenant A","hierarchyLevel":"tenant","tenantId":"tenant-a","datasource":"tenant-tenant-a-prometheus","queries":[{"datasource":"tenant-tenant-a-loki","expr":"{}"}]}`})
	if err != nil {
		t.Fatalf("valid catalog rejected: %v", err)
	}
	if len(dashboards) != 3 {
		t.Fatalf("got %d dashboards", len(dashboards))
	}
	if dashboards[0].UID != "node" || dashboards[0].Folder == "" || !dashboards[0].Starter {
		t.Fatalf("starter dashboard shape wrong: %+v", dashboards[0])
	}
	if dashboards[2].Folder != "tenant-tenant-a" {
		t.Fatalf("tenant folder = %q", dashboards[2].Folder)
	}
	cases := []struct {
		name string
		in   []string
		want string
	}{
		{"empty entry", []string{" "}, "is empty"},
		{"unknown plain name", []string{"bogus"}, "neither a dashboard JSON document"},
		{"invalid JSON", []string{"{bad"}, "not a valid dashboard catalog JSON"},
		{"missing title", []string{`{"dashboardId":"d","hierarchyLevel":"node"}`}, "title is required"},
		{"bad hierarchy", []string{`{"dashboardId":"d","title":"t","hierarchyLevel":"galaxy"}`}, "hierarchyLevel"},
		{"bad tenant", []string{`{"dashboardId":"d","title":"t","hierarchyLevel":"tenant","tenantId":"bad tenant"}`}, "tenantId"},
		{"cross tenant datasource", []string{`{"dashboardId":"d","title":"t","hierarchyLevel":"tenant","tenantId":"tenant-a","datasource":"tenant-tenant-b-prometheus"}`}, "cross-tenant reference rejected"},
		{"tenant datasource without tenant", []string{`{"dashboardId":"d","title":"t","hierarchyLevel":"cluster","datasource":"tenant-tenant-a-prometheus"}`}, "has no tenantId"},
		{"unknown datasource", []string{`{"dashboardId":"d","title":"t","hierarchyLevel":"cluster","datasource":"loki2"}`}, "unknown datasource"},
		{"bad tenant backend", []string{`{"dashboardId":"d","title":"t","hierarchyLevel":"tenant","tenantId":"tenant-a","datasource":"tenant-tenant-a-promtail"}`}, "unsupported tenant backend"},
		{"duplicate dashboard id", []string{"node", "node"}, "declared more than once"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseDashboardCatalog(tt.in)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}
