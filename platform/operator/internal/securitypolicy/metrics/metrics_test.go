package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
)

func TestNewMetrics_RegistersCollectors(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)

	assert.NotNil(t, m)
	assert.NotNil(t, m.EvaluationsTotal)
	assert.NotNil(t, m.EvaluationDuration)
	assert.NotNil(t, m.WebhookRequestsTotal)
	assert.NotNil(t, m.CacheHitsTotal)
	assert.NotNil(t, m.EvaluatorHealth)
	assert.NotNil(t, m.ActivePolicies)
	assert.NotNil(t, m.AuditAnchorWrites)
	assert.NotNil(t, m.AsyncPublishFailures)
	assert.NotNil(t, m.SPIEvaluationDuration)

	// Create some metrics so Vec collectors produce metric families
	m.EvaluationsTotal.WithLabelValues("PodSecurity", "ALLOW", "cluster").Inc()
	m.EvaluationDuration.WithLabelValues("PodSecurity", "pipeline").Observe(0.1)
	m.WebhookRequestsTotal.WithLabelValues("CREATE", "ALLOW").Inc()
	m.EvaluatorHealth.WithLabelValues("pod-security").Set(1)
	m.ActivePolicies.WithLabelValues("cluster", "PodSecurity").Set(5)
	m.AuditAnchorWrites.WithLabelValues("success").Inc()
	m.AsyncPublishFailures.WithLabelValues("retry").Inc()
	m.SPIEvaluationDuration.WithLabelValues("ALLOW").Observe(0.05)

	// Verify collectors are registered by gathering
	metricFamilies, err := reg.Gather()
	assert.NoError(t, err)
	assert.Len(t, metricFamilies, 9) // All 9 collectors
}

func TestNewMetrics_NilRegistry(t *testing.T) {
	m := NewMetrics(nil)
	assert.NotNil(t, m)
	assert.NotNil(t, m.EvaluationsTotal)
}

func TestNewMetrics_DuplicateRegistration(t *testing.T) {
	reg := prometheus.NewRegistry()
	m1 := NewMetrics(reg)
	m2 := NewMetrics(reg) // Second registration should not panic

	// Use metrics from both to ensure all collectors produce families
	m1.EvaluationsTotal.WithLabelValues("PodSecurity", "ALLOW", "cluster").Inc()
	m1.EvaluationDuration.WithLabelValues("PodSecurity", "pipeline").Observe(0.1)
	m1.WebhookRequestsTotal.WithLabelValues("CREATE", "ALLOW").Inc()
	m1.CacheHitsTotal.Inc()
	m1.EvaluatorHealth.WithLabelValues("pod-security").Set(1)
	m1.ActivePolicies.WithLabelValues("cluster", "PodSecurity").Set(5)
	m1.AuditAnchorWrites.WithLabelValues("success").Inc()
	m1.AsyncPublishFailures.WithLabelValues("retry").Inc()
	m1.SPIEvaluationDuration.WithLabelValues("ALLOW").Observe(0.05)

	// Second set should not add new metric families (registration fails silently)
	m2.EvaluationsTotal.WithLabelValues("PodSecurity", "DENY", "cluster").Inc()

	// Should have same number of metric families
	metricFamilies, err := reg.Gather()
	assert.NoError(t, err)
	assert.Len(t, metricFamilies, 9)
}

func TestDefaultMetrics_Singleton(t *testing.T) {
	m1 := DefaultMetrics()
	m2 := DefaultMetrics()
	assert.Same(t, m1, m2)
}

func TestMetrics_ObserveEvaluation(t *testing.T) {
	m := NewMetrics(nil)
	m.ObserveEvaluation("PodSecurity", "DENY", "cluster", 10*time.Millisecond)
	// No panic, metrics recorded
}

func TestMetrics_ObserveEvaluation_Nil(t *testing.T) {
	var m *Metrics
	m.ObserveEvaluation("PodSecurity", "DENY", "cluster", 10*time.Millisecond)
	// No panic on nil receiver
}

func TestMetrics_ObserveAdmission(t *testing.T) {
	m := NewMetrics(nil)
	m.ObserveAdmission("CREATE", "ALLOW")
	m.ObserveAdmission("UPDATE", "DENY")
}

func TestMetrics_ObserveAdmission_Nil(t *testing.T) {
	var m *Metrics
	m.ObserveAdmission("CREATE", "ALLOW")
	// No panic on nil receiver
}

func TestMetrics_ObserveCacheHit(t *testing.T) {
	m := NewMetrics(nil)
	m.ObserveCacheHit()
	m.ObserveCacheHit()
}

func TestMetrics_ObserveCacheHit_Nil(t *testing.T) {
	var m *Metrics
	m.ObserveCacheHit()
	// No panic on nil receiver
}

func TestMetrics_ObserveEvaluatorHealth(t *testing.T) {
	m := NewMetrics(nil)
	m.ObserveEvaluatorHealth("pod-security", true)
	m.ObserveEvaluatorHealth("opa-gatekeeper", false)
}

func TestMetrics_ObserveEvaluatorHealth_Nil(t *testing.T) {
	var m *Metrics
	m.ObserveEvaluatorHealth("test", true)
	// No panic on nil receiver
}

func TestMetrics_SetActivePolicies(t *testing.T) {
	m := NewMetrics(nil)
	m.SetActivePolicies("cluster", "PodSecurity", 5)
	m.SetActivePolicies("tenant", "RegistryAllowlist", 3)
}

func TestMetrics_SetActivePolicies_Nil(t *testing.T) {
	var m *Metrics
	m.SetActivePolicies("cluster", "PodSecurity", 5)
	// No panic on nil receiver
}

func TestMetrics_ObserveAuditAnchor(t *testing.T) {
	m := NewMetrics(nil)
	m.ObserveAuditAnchor(true)
	m.ObserveAuditAnchor(false)
}

func TestMetrics_ObserveAuditAnchor_Nil(t *testing.T) {
	var m *Metrics
	m.ObserveAuditAnchor(true)
	// No panic on nil receiver
}

func TestMetrics_ObserveAsyncPublishFailure(t *testing.T) {
	m := NewMetrics(nil)
	m.ObserveAsyncPublishFailure("retry")
	m.ObserveAsyncPublishFailure("dlq")
	m.ObserveAsyncPublishFailure("dropped")
}

func TestMetrics_ObserveAsyncPublishFailure_Nil(t *testing.T) {
	var m *Metrics
	m.ObserveAsyncPublishFailure("retry")
	// No panic on nil receiver
}

func TestMetrics_ObserveSPIEvaluation(t *testing.T) {
	m := NewMetrics(nil)
	m.ObserveSPIEvaluation("ALLOW", 50*time.Millisecond)
	m.ObserveSPIEvaluation("DENY", 100*time.Millisecond)
}

func TestMetrics_ObserveSPIEvaluation_Nil(t *testing.T) {
	var m *Metrics
	m.ObserveSPIEvaluation("ALLOW", 50*time.Millisecond)
	// No panic on nil receiver
}

func TestMetricNames(t *testing.T) {
	assert.Equal(t, "security_policy_evaluations_total", MetricEvaluationsTotal)
	assert.Equal(t, "security_policy_evaluation_duration_seconds", MetricEvaluationDuration)
	assert.Equal(t, "security_policy_webhook_requests_total", MetricWebhookRequestsTotal)
	assert.Equal(t, "security_policy_cache_hits_total", MetricCacheHitsTotal)
	assert.Equal(t, "security_policy_evaluator_health", MetricEvaluatorHealth)
	assert.Equal(t, "security_policy_active_policies", MetricActivePolicies)
	assert.Equal(t, "security_policy_audit_anchor_writes_total", MetricAuditAnchorWrites)
	assert.Equal(t, "security_policy_async_publish_failures_total", MetricAsyncPublishFailures)
	assert.Equal(t, "security_policy_spi_evaluation_duration_seconds", MetricSPIEvaluationDuration)
}
