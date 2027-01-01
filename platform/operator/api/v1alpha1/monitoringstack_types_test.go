package v1alpha1

import (
	"strings"
	"testing"
)

func boolPtr(v bool) *bool    { return &v }
func int32Ptr(v int32) *int32 { return &v }

func attachSpec() MonitoringStackSpec {
	return MonitoringStackSpec{
		Mode: MonitoringStackModeAttach,
		Grafana: &GrafanaComponent{
			Endpoint:            "https://grafana.example.internal:3000",
			CredentialSecretRef: &SecretReference{Name: MonitoringStackCredentialSecretName, Key: "grafana"},
		},
		Prometheus: &PrometheusComponent{
			Endpoint:            "https://prom.example.internal:8446",
			CredentialSecretRef: &SecretReference{Name: MonitoringStackCredentialSecretName, Key: "prometheus"},
		},
		Loki: &LokiComponent{
			Endpoint:            "https://loki.example.internal",
			CredentialSecretRef: &SecretReference{Name: MonitoringStackCredentialSecretName, Key: "loki"},
		},
		Tempo: &TempoComponent{
			Endpoint:            "https://tempo.example.internal:9443",
			CredentialSecretRef: &SecretReference{Name: MonitoringStackCredentialSecretName, Key: "tempo"},
		},
	}
}

func TestMonitoringStackSpecValidate(t *testing.T) {
	base := attachSpec()
	tests := []struct {
		name    string
		mutate  func(*MonitoringStackSpec)
		wantErr bool
		errPart string
	}{
		{"valid attach", func(s *MonitoringStackSpec) {}, false, ""},
		{"valid managed defaults", func(s *MonitoringStackSpec) { *s = MonitoringStackSpec{Mode: MonitoringStackModeManaged} }, false, ""},
		{"valid managed mimir", func(s *MonitoringStackSpec) {
			*s = MonitoringStackSpec{Mode: MonitoringStackModeManaged, Prometheus: &PrometheusComponent{Backend: PrometheusBackendMimir}}
		}, false, ""},
		{"missing mode rejected", func(s *MonitoringStackSpec) { s.Mode = "" }, true, "mode is required"},
		{"invalid mode rejected", func(s *MonitoringStackSpec) { s.Mode = "purge" }, true, "must be managed or attach"},
		{"invalid backend rejected", func(s *MonitoringStackSpec) {
			s.Prometheus.Backend = "thanos"
		}, true, "backend must be prometheus or mimir"},
		{"retention below minimum rejected", func(s *MonitoringStackSpec) { s.Prometheus.RetentionDays = int32Ptr(0) }, true, "retentionDays"},
		{"retention minimum 1 accepted", func(s *MonitoringStackSpec) { s.Prometheus.RetentionDays = int32Ptr(1) }, false, ""},
		{"attach missing endpoint rejected", func(s *MonitoringStackSpec) { s.Grafana.Endpoint = "" }, true, "grafana.endpoint is required in attach mode"},
		{"attach http endpoint rejected", func(s *MonitoringStackSpec) {
			s.Grafana.Endpoint = "http://grafana.example.internal:3000"
		}, true, "must use https"},
		{"endpoint with userinfo rejected", func(s *MonitoringStackSpec) {
			s.Grafana.Endpoint = "https://admin:pass@grafana.example.internal:3000"
		}, true, "must not embed credentials"},
		{"endpoint invalid port rejected", func(s *MonitoringStackSpec) {
			s.Grafana.Endpoint = "https://grafana.example.internal:99999"
		}, true, "invalid port"},
		{"endpoint without host rejected", func(s *MonitoringStackSpec) { s.Grafana.Endpoint = "https:///path" }, true, "must include a host"},
		{"disabled component endpoint optional", func(s *MonitoringStackSpec) {
			s.Grafana = &GrafanaComponent{Enabled: boolPtr(false)}
		}, false, ""},
		{"all components disabled attach rejected", func(s *MonitoringStackSpec) {
			s.Grafana.Enabled = boolPtr(false)
			s.Prometheus.Enabled = boolPtr(false)
			s.Loki.Enabled = boolPtr(false)
			s.Tempo.Enabled = boolPtr(false)
		}, true, "at least one enabled component"},
		{"credential secret fixed name rejected", func(s *MonitoringStackSpec) {
			s.Prometheus.CredentialSecretRef.Name = "other-secret"
		}, true, "monitoring-stack-credentials"},
		{"credential wrong key rejected", func(s *MonitoringStackSpec) {
			s.Loki.CredentialSecretRef.Key = "prometheus"
		}, true, "credentialSecretRef.key for loki"},
		{"credential empty key accepted", func(s *MonitoringStackSpec) {
			s.Tempo.CredentialSecretRef.Key = ""
		}, false, ""},
		{"empty dashboard entry rejected", func(s *MonitoringStackSpec) { s.Dashboards = []string{"node", " "} }, true, "dashboards[1]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := base
			spec.Grafana = cloneGrafana(spec.Grafana)
			spec.Prometheus = clonePrometheus(spec.Prometheus)
			spec.Loki = cloneLoki(spec.Loki)
			spec.Tempo = cloneTempo(spec.Tempo)
			spec.Dashboards = append([]string(nil), spec.Dashboards...)
			tt.mutate(&spec)
			err := spec.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.errPart != "" && !strings.Contains(err.Error(), tt.errPart) {
				t.Fatalf("Validate() error = %q, want substring %q", err.Error(), tt.errPart)
			}
		})
	}
	if err := (*MonitoringStackSpec)(nil).Validate(); err == nil {
		t.Fatal("nil spec must be rejected")
	}
}

func cloneGrafana(in *GrafanaComponent) *GrafanaComponent {
	out := *in
	if in.CredentialSecretRef != nil {
		ref := *in.CredentialSecretRef
		out.CredentialSecretRef = &ref
	}
	return &out
}

func clonePrometheus(in *PrometheusComponent) *PrometheusComponent {
	out := *in
	if in.CredentialSecretRef != nil {
		ref := *in.CredentialSecretRef
		out.CredentialSecretRef = &ref
	}
	return &out
}

func cloneLoki(in *LokiComponent) *LokiComponent {
	out := *in
	if in.CredentialSecretRef != nil {
		ref := *in.CredentialSecretRef
		out.CredentialSecretRef = &ref
	}
	return &out
}

func cloneTempo(in *TempoComponent) *TempoComponent {
	out := *in
	if in.CredentialSecretRef != nil {
		ref := *in.CredentialSecretRef
		out.CredentialSecretRef = &ref
	}
	return &out
}

func TestMonitoringStackDefaultsAndHelpers(t *testing.T) {
	spec := MonitoringStackSpec{Mode: MonitoringStackModeManaged}
	if !spec.GrafanaEnabled() || !spec.PrometheusEnabled() || !spec.LokiEnabled() || !spec.TempoEnabled() {
		t.Fatal("components must default enabled")
	}
	if spec.EffectivePrometheusBackend() != PrometheusBackendPrometheus {
		t.Fatalf("default backend = %q", spec.EffectivePrometheusBackend())
	}
	if spec.EffectiveRetentionDays() != DefaultPrometheusRetentionDays {
		t.Fatalf("default retention = %d", spec.EffectiveRetentionDays())
	}
	enabled := false
	spec.Grafana = &GrafanaComponent{Enabled: &enabled}
	spec.Prometheus = &PrometheusComponent{Backend: PrometheusBackendMimir, RetentionDays: int32Ptr(7)}
	if spec.GrafanaEnabled() {
		t.Fatal("explicit false must disable component")
	}
	if spec.EffectivePrometheusBackend() != PrometheusBackendMimir {
		t.Fatal("explicit backend must be honored")
	}
	if spec.EffectiveRetentionDays() != 7 {
		t.Fatal("explicit retention must be honored")
	}
	if (*MonitoringStackSpec)(nil).EffectivePrometheusBackend() != PrometheusBackendPrometheus {
		t.Fatal("nil spec must default backend")
	}
	if (*MonitoringStackSpec)(nil).EffectiveRetentionDays() != DefaultPrometheusRetentionDays {
		t.Fatal("nil spec must default retention")
	}
	if !ComponentEnabled(nil) || ComponentEnabled(&enabled) {
		t.Fatal("ComponentEnabled default/enabled broken")
	}
}

func TestSecretReferenceHelpers(t *testing.T) {
	var nilRef *SecretReference
	if nilRef.EffectiveKey("loki") != "loki" {
		t.Fatal("nil ref key must default to component")
	}
	ref := &SecretReference{Name: MonitoringStackCredentialSecretName}
	if ref.EffectiveKey("tempo") != "tempo" {
		t.Fatal("empty key must default to component")
	}
	ref.Key = "grafana"
	if ref.EffectiveKey("grafana") != "grafana" {
		t.Fatal("explicit key must be returned")
	}
	if err := ValidateSecretReference("grafana", nil); err != nil {
		t.Fatalf("nil ref must be valid: %v", err)
	}
	if err := ValidateSecretReference("grafana", &SecretReference{Name: "bad"}); err == nil {
		t.Fatal("wrong secret name must be rejected")
	}
	if err := ValidateSecretReference("grafana", &SecretReference{Name: MonitoringStackCredentialSecretName, Key: "loki"}); err == nil {
		t.Fatal("mismatched component key must be rejected")
	}
}
