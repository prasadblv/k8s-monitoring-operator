package monitoring

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestMetricsNilSafeAndRegistration(t *testing.T) {
	var nilMetrics *Metrics
	nilMetrics.RecordReconcile("monitoring-stack", nil, 0.1)
	nilMetrics.SetPhase("Ready", 1)
	nilMetrics.SetComponentReady("grafana", true)
	nilMetrics.IncGrafanaProvisioning("success")
	nilMetrics.SetCatalogDrift("dashboard", true)
	nilMetrics.IncAlertRulesApplied("success")
	nilMetrics.IncAttachValidation("success")
	nilMetrics.IncStatusAPI("200", 0.01)
	nilMetrics.IncTooManyStacks()
	nilMetrics.SetQueueDepth("external", 1)
	nilMetrics.IncExternalQueueDropped(JobTypeComponentHealth)
	nilMetrics.ObserveStarterDashboard(0.5)
	nilMetrics.SetCacheSize("pods", 10)
	nilMetrics.ObserveCacheSync(0.2)
	nilMetrics.IncTenantProxyRequest("success")
	nilMetrics.IncTenantProxyDenied("token")
	nilMetrics.SetCertExpiry("status", "status-api", 3600)

	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	if len(m.collectors()) == 0 {
		t.Fatal("no collectors registered")
	}
	// Second registration on the same registry must tolerate AlreadyRegistered.
	m2 := NewMetrics(reg)
	if m2 == nil {
		t.Fatal("second NewMetrics returned nil")
	}
	// Exercise every helper on a live registry.
	m.RecordReconcile("monitoring-stack", nil, 0.01)
	m.RecordReconcile("monitoring-stack", errBoom, 0.02)
	m.SetPhase("Ready", 1)
	m.SetComponentReady("grafana", true)
	m.SetComponentReady("loki", false)
	m.IncGrafanaProvisioning("success")
	m.SetCatalogDrift("dashboard", false)
	m.IncAlertRulesApplied("invalid")
	m.IncAttachValidation("failure")
	m.IncStatusAPI("503", 0.1)
	m.IncTooManyStacks()
	m.SetQueueDepth("external", 5)
	m.IncExternalQueueDropped(JobTypeAttachValidation)
	m.ObserveStarterDashboard(1)
	m.SetCacheSize("nodes", 500)
	m.ObserveCacheSync(2)
	m.IncTenantProxyRequest("denied")
	m.IncTenantProxyDenied("cross_tenant")
	m.SetCertExpiry("component", "prometheus", 7200)
}

type errBoomType struct{}

func (errBoomType) Error() string { return "boom" }

var errBoom = errBoomType{}
