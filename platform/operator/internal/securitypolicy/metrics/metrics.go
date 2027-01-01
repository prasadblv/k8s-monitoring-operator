// Package metrics defines the U5 SecurityPolicyEngine Prometheus collectors
// (functional spec §8.1). Label cardinality stays bounded: policy kind,
// decision, tenant scope, operation, result and evaluator name only — never
// workload names, pod names or secret material.
package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Metric names from functional spec §8.1.
const (
	MetricEvaluationsTotal      = "security_policy_evaluations_total"
	MetricEvaluationDuration    = "security_policy_evaluation_duration_seconds"
	MetricWebhookRequestsTotal  = "security_policy_webhook_requests_total"
	MetricCacheHitsTotal        = "security_policy_cache_hits_total"
	MetricEvaluatorHealth       = "security_policy_evaluator_health"
	MetricActivePolicies        = "security_policy_active_policies"
	MetricAuditAnchorWrites     = "security_policy_audit_anchor_writes_total"
	MetricAsyncPublishFailures  = "security_policy_async_publish_failures_total"
	MetricSPIEvaluationDuration = "security_policy_spi_evaluation_duration_seconds"
)

// Metrics holds the U5 collectors.
type Metrics struct {
	EvaluationsTotal      *prometheus.CounterVec
	EvaluationDuration    *prometheus.HistogramVec
	WebhookRequestsTotal  *prometheus.CounterVec
	CacheHitsTotal        prometheus.Counter
	EvaluatorHealth       *prometheus.GaugeVec
	ActivePolicies        *prometheus.GaugeVec
	AuditAnchorWrites     *prometheus.CounterVec
	AsyncPublishFailures  *prometheus.CounterVec
	SPIEvaluationDuration *prometheus.HistogramVec
}

var (
	defaultOnce    sync.Once
	defaultMetrics *Metrics
)

// DefaultMetrics returns process-wide U5 metrics registered on the
// controller-runtime registry.
func DefaultMetrics() *Metrics {
	defaultOnce.Do(func() {
		defaultMetrics = NewMetrics(ctrlmetrics.Registry)
	})
	return defaultMetrics
}

// NewMetrics registers the U5 collectors on reg, tolerating duplicate
// registration (a second registration leaves the first set in place).
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		EvaluationsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricEvaluationsTotal,
			Help: "Total policy evaluations by policy kind, decision and tenant scope.",
		}, []string{"policy_kind", "decision", "tenant_scope"}),
		EvaluationDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    MetricEvaluationDuration,
			Help:    "Policy evaluation latency by policy kind and evaluator.",
			Buckets: prometheus.DefBuckets,
		}, []string{"policy_kind", "evaluator"}),
		WebhookRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricWebhookRequestsTotal,
			Help: "AdmissionReview requests by operation and result.",
		}, []string{"operation", "result"}),
		CacheHitsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricCacheHitsTotal,
			Help: "Policy cache hits.",
		}),
		EvaluatorHealth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricEvaluatorHealth,
			Help: "SPI evaluator health: 1=healthy, 0=unhealthy.",
		}, []string{"evaluator_name"}),
		ActivePolicies: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricActivePolicies,
			Help: "Active SecurityPolicy count by scope and kind.",
		}, []string{"scope", "kind"}),
		AuditAnchorWrites: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricAuditAnchorWrites,
			Help: "Audit anchor writes by result.",
		}, []string{"result"}),
		AsyncPublishFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricAsyncPublishFailures,
			Help: "Async policy decision publish failures by target (retry, dlq, dropped).",
		}, []string{"target"}),
		SPIEvaluationDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    MetricSPIEvaluationDuration,
			Help:    "Contract 5 SPI endpoint evaluation latency by result.",
			Buckets: prometheus.DefBuckets,
		}, []string{"result"}),
	}
	for _, c := range []prometheus.Collector{
		m.EvaluationsTotal, m.EvaluationDuration, m.WebhookRequestsTotal,
		m.CacheHitsTotal, m.EvaluatorHealth, m.ActivePolicies,
		m.AuditAnchorWrites, m.AsyncPublishFailures, m.SPIEvaluationDuration,
	} {
		if reg != nil {
			_ = reg.Register(c)
		}
	}
	return m
}

// ObserveEvaluation records one policy evaluation outcome and latency.
func (m *Metrics) ObserveEvaluation(kind, decision, tenantScope string, d time.Duration) {
	if m == nil {
		return
	}
	m.EvaluationsTotal.WithLabelValues(kind, decision, tenantScope).Inc()
	m.EvaluationDuration.WithLabelValues(kind, "pipeline").Observe(d.Seconds())
}

// ObserveAdmission records one AdmissionReview request outcome.
func (m *Metrics) ObserveAdmission(operation, result string) {
	if m == nil {
		return
	}
	m.WebhookRequestsTotal.WithLabelValues(operation, result).Inc()
}

// ObserveCacheHit records a policy cache hit.
func (m *Metrics) ObserveCacheHit() {
	if m == nil {
		return
	}
	m.CacheHitsTotal.Inc()
}

// ObserveEvaluatorHealth implements spi.HealthObserver: 1=healthy, 0=unhealthy.
func (m *Metrics) ObserveEvaluatorHealth(name string, healthy bool) {
	if m == nil {
		return
	}
	v := 0.0
	if healthy {
		v = 1.0
	}
	m.EvaluatorHealth.WithLabelValues(name).Set(v)
}

// SetActivePolicies sets the active policy count for a scope/kind pair.
func (m *Metrics) SetActivePolicies(scope, kind string, n float64) {
	if m == nil {
		return
	}
	m.ActivePolicies.WithLabelValues(scope, kind).Set(n)
}

// ObserveAuditAnchor records an audit anchor write outcome.
func (m *Metrics) ObserveAuditAnchor(success bool) {
	if m == nil {
		return
	}
	result := "failure"
	if success {
		result = "success"
	}
	m.AuditAnchorWrites.WithLabelValues(result).Inc()
}

// ObserveAsyncPublishFailure records an async publish failure target.
func (m *Metrics) ObserveAsyncPublishFailure(target string) {
	if m == nil {
		return
	}
	m.AsyncPublishFailures.WithLabelValues(target).Inc()
}

// ObserveSPIEvaluation records a Contract 5 endpoint evaluation latency.
func (m *Metrics) ObserveSPIEvaluation(result string, d time.Duration) {
	if m == nil {
		return
	}
	m.SPIEvaluationDuration.WithLabelValues(result).Observe(d.Seconds())
}
