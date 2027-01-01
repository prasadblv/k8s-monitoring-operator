// Package monitoring implements U3 MonitoringStackManager: MonitoringStack
// validation and lifecycle reconciliation, hardened managed-stack rendering,
// attach validation, Grafana datasource/dashboard provisioning with drift
// detection, per-tenant alerting rules and Alertmanager routing,
// TenantQueryProxy tenant query enforcement, the Contract 9 read-only status
// API and U3 metrics/events.
package monitoring

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Metric names from the U3 infrastructure monitoring design (OD-1).
const (
	MetricReconcileTotal             = "monitoring_stack_reconcile_total"
	MetricReconcileDuration          = "monitoring_stack_reconcile_duration_seconds"
	MetricStackPhaseTotal            = "monitoring_stack_phase_total"
	MetricComponentReady             = "monitoring_component_ready"
	MetricGrafanaProvisioningTotal   = "monitoring_grafana_provisioning_total"
	MetricCatalogDrift               = "monitoring_catalog_drift"
	MetricAlertingRulesAppliedTotal  = "monitoring_alerting_rules_applied_total"
	MetricAttachValidationTotal      = "monitoring_attach_validation_total"
	MetricStatusAPIRequestsTotal     = "monitoring_status_api_requests_total"
	MetricStatusAPIRequestDuration   = "monitoring_status_api_request_duration_seconds"
	MetricStatusAPITooManyStacks     = "monitoring_status_api_too_many_stacks_total"
	MetricWorkerQueueDepth           = "monitoring_worker_queue_depth"
	MetricExternalQueueDepth         = "monitoring_external_queue_depth"
	MetricExternalQueueDroppedTotal  = "monitoring_external_queue_dropped_total"
	MetricStarterDashboardProvision  = "monitoring_starter_dashboard_provision_seconds"
	MetricCacheSize                  = "monitoring_cache_size"
	MetricCacheSyncDuration          = "monitoring_cache_sync_duration_seconds"
	MetricTenantProxyRequestsTotal   = "monitoring_tenant_proxy_requests_total"
	MetricTenantProxyDeniedTotal     = "monitoring_tenant_proxy_denied_total"
	MetricEntityTLSCertExpirySeconds = "monitoring_entity_tls_cert_expiry_seconds"
)

// Metrics holds U3's Prometheus collectors. All helper methods are nil-receiver
// safe so callers and tests may omit metrics. Label cardinality is bounded
// (controller, result, phase, component, kind, queue/jobType, code, reason).
type Metrics struct {
	ReconcileTotal            *prometheus.CounterVec
	ReconcileDuration         *prometheus.HistogramVec
	StackPhaseTotal           *prometheus.GaugeVec
	ComponentReady            *prometheus.GaugeVec
	GrafanaProvisioningTotal  *prometheus.CounterVec
	CatalogDrift              *prometheus.GaugeVec
	AlertingRulesAppliedTotal *prometheus.CounterVec
	AttachValidationTotal     *prometheus.CounterVec
	StatusAPIRequestsTotal    *prometheus.CounterVec
	StatusAPIRequestDuration  prometheus.Histogram
	StatusAPITooManyStacks    prometheus.Counter
	WorkerQueueDepth          *prometheus.GaugeVec
	ExternalQueueDepth        *prometheus.GaugeVec
	ExternalQueueDroppedTotal *prometheus.CounterVec
	StarterDashboardProvision prometheus.Histogram
	CacheSize                 *prometheus.GaugeVec
	CacheSyncDuration         prometheus.Histogram
	TenantProxyRequestsTotal  *prometheus.CounterVec
	TenantProxyDeniedTotal    *prometheus.CounterVec
	EntityTLSCertExpiry       *prometheus.GaugeVec
}

var (
	defaultOnce    sync.Once
	defaultMetrics *Metrics
)

// DefaultMetrics returns process-wide U3 metrics registered on the
// controller-runtime registry.
func DefaultMetrics() *Metrics {
	defaultOnce.Do(func() {
		defaultMetrics = NewMetrics(ctrlmetrics.Registry)
	})
	return defaultMetrics
}

// NewMetrics registers U3 collectors on reg, tolerating pre-registration. A
// nil reg returns unregistered collectors useful in tests.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		ReconcileTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricReconcileTotal,
			Help: "U3 MonitoringStack reconciles by controller and result.",
		}, []string{"controller", "result"}),
		ReconcileDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    MetricReconcileDuration,
			Help:    "U3 Kubernetes-object reconcile duration in seconds (external I/O excluded).",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5},
		}, []string{"controller"}),
		StackPhaseTotal: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricStackPhaseTotal,
			Help: "MonitoringStacks by lifecycle phase.",
		}, []string{"phase"}),
		ComponentReady: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricComponentReady,
			Help: "Whether a managed stack component is ready (1) or not (0).",
		}, []string{"component"}),
		GrafanaProvisioningTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricGrafanaProvisioningTotal,
			Help: "Grafana provisioning batches by result.",
		}, []string{"result"}),
		CatalogDrift: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricCatalogDrift,
			Help: "Whether catalog drift is outstanding by kind (1/0).",
		}, []string{"kind"}),
		AlertingRulesAppliedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricAlertingRulesAppliedTotal,
			Help: "Tenant alerting rule applications by result.",
		}, []string{"result"}),
		AttachValidationTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricAttachValidationTotal,
			Help: "Attach-mode endpoint/credential validations by result.",
		}, []string{"result"}),
		StatusAPIRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricStatusAPIRequestsTotal,
			Help: "Contract 9 monitoring status API requests by HTTP status code.",
		}, []string{"code"}),
		StatusAPIRequestDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    MetricStatusAPIRequestDuration,
			Help:    "Contract 9 monitoring status API request duration in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.2, 0.5, 1},
		}),
		StatusAPITooManyStacks: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricStatusAPITooManyStacks,
			Help: "Contract 9 status API requests rejected because more than 200 stacks exist.",
		}),
		WorkerQueueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricWorkerQueueDepth,
			Help: "U3 internal worker queue depth by queue.",
		}, []string{"queue"}),
		ExternalQueueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricExternalQueueDepth,
			Help: "U3 external I/O executor queue depth by queue.",
		}, []string{"queue"}),
		ExternalQueueDroppedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricExternalQueueDroppedTotal,
			Help: "U3 external I/O jobs dropped because the bounded queue was full, by job type.",
		}, []string{"jobType"}),
		StarterDashboardProvision: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    MetricStarterDashboardProvision,
			Help:    "Time from stack Ready + cache sync to starter dashboards provisioned in seconds.",
			Buckets: []float64{0.1, 0.5, 1, 5, 10, 30, 60},
		}),
		CacheSize: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricCacheSize,
			Help: "Observed informer cache sizes by kind.",
		}, []string{"kind"}),
		CacheSyncDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    MetricCacheSyncDuration,
			Help:    "Informer cache sync duration in seconds.",
			Buckets: []float64{0.1, 0.5, 1, 5, 10, 30, 60},
		}),
		TenantProxyRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricTenantProxyRequestsTotal,
			Help: "TenantQueryProxy requests by result.",
		}, []string{"result"}),
		TenantProxyDeniedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricTenantProxyDeniedTotal,
			Help: "TenantQueryProxy denied requests by reason.",
		}, []string{"reason"}),
		EntityTLSCertExpiry: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricEntityTLSCertExpirySeconds,
			Help: "Seconds until entity TLS certificate expiry (bounded labels: kind, component).",
		}, []string{"kind", "component"}),
	}
	if reg == nil {
		return m
	}
	for _, c := range m.collectors() {
		if err := reg.Register(c); err != nil {
			if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
				continue
			}
		}
	}
	return m
}

func (m *Metrics) collectors() []prometheus.Collector {
	return []prometheus.Collector{
		m.ReconcileTotal, m.ReconcileDuration, m.StackPhaseTotal, m.ComponentReady,
		m.GrafanaProvisioningTotal, m.CatalogDrift, m.AlertingRulesAppliedTotal,
		m.AttachValidationTotal, m.StatusAPIRequestsTotal, m.StatusAPIRequestDuration,
		m.StatusAPITooManyStacks, m.WorkerQueueDepth, m.ExternalQueueDepth,
		m.ExternalQueueDroppedTotal, m.StarterDashboardProvision, m.CacheSize,
		m.CacheSyncDuration, m.TenantProxyRequestsTotal, m.TenantProxyDeniedTotal,
		m.EntityTLSCertExpiry,
	}
}

func (m *Metrics) RecordReconcile(controllerName string, err error, seconds float64) {
	if m == nil {
		return
	}
	result := "success"
	if err != nil {
		result = "error"
	}
	if m.ReconcileTotal != nil {
		m.ReconcileTotal.WithLabelValues(controllerName, result).Inc()
	}
	if m.ReconcileDuration != nil {
		m.ReconcileDuration.WithLabelValues(controllerName).Observe(seconds)
	}
}

func (m *Metrics) SetPhase(phase string, count float64) {
	if m == nil || m.StackPhaseTotal == nil {
		return
	}
	m.StackPhaseTotal.WithLabelValues(phase).Set(count)
}

func (m *Metrics) SetComponentReady(component string, ready bool) {
	if m == nil || m.ComponentReady == nil {
		return
	}
	v := 0.0
	if ready {
		v = 1
	}
	m.ComponentReady.WithLabelValues(component).Set(v)
}

func (m *Metrics) IncGrafanaProvisioning(result string) {
	if m == nil || m.GrafanaProvisioningTotal == nil {
		return
	}
	m.GrafanaProvisioningTotal.WithLabelValues(result).Inc()
}

func (m *Metrics) SetCatalogDrift(kind string, drifted bool) {
	if m == nil || m.CatalogDrift == nil {
		return
	}
	v := 0.0
	if drifted {
		v = 1
	}
	m.CatalogDrift.WithLabelValues(kind).Set(v)
}

func (m *Metrics) IncAlertRulesApplied(result string) {
	if m == nil || m.AlertingRulesAppliedTotal == nil {
		return
	}
	m.AlertingRulesAppliedTotal.WithLabelValues(result).Inc()
}

func (m *Metrics) IncAttachValidation(result string) {
	if m == nil || m.AttachValidationTotal == nil {
		return
	}
	m.AttachValidationTotal.WithLabelValues(result).Inc()
}

func (m *Metrics) IncStatusAPI(code string, seconds float64) {
	if m == nil {
		return
	}
	if m.StatusAPIRequestsTotal != nil {
		m.StatusAPIRequestsTotal.WithLabelValues(code).Inc()
	}
	if m.StatusAPIRequestDuration != nil {
		m.StatusAPIRequestDuration.Observe(seconds)
	}
}

func (m *Metrics) IncTooManyStacks() {
	if m == nil || m.StatusAPITooManyStacks == nil {
		return
	}
	m.StatusAPITooManyStacks.Inc()
}

func (m *Metrics) SetQueueDepth(queue string, n int) {
	if m == nil {
		return
	}
	if m.WorkerQueueDepth != nil {
		m.WorkerQueueDepth.WithLabelValues(queue).Set(float64(n))
	}
	if m.ExternalQueueDepth != nil {
		m.ExternalQueueDepth.WithLabelValues(queue).Set(float64(n))
	}
}

func (m *Metrics) IncExternalQueueDropped(jobType string) {
	if m == nil || m.ExternalQueueDroppedTotal == nil {
		return
	}
	m.ExternalQueueDroppedTotal.WithLabelValues(jobType).Inc()
}

func (m *Metrics) ObserveStarterDashboard(seconds float64) {
	if m == nil || m.StarterDashboardProvision == nil {
		return
	}
	m.StarterDashboardProvision.Observe(seconds)
}

func (m *Metrics) SetCacheSize(kind string, n int) {
	if m == nil || m.CacheSize == nil {
		return
	}
	m.CacheSize.WithLabelValues(kind).Set(float64(n))
}

func (m *Metrics) ObserveCacheSync(seconds float64) {
	if m == nil || m.CacheSyncDuration == nil {
		return
	}
	m.CacheSyncDuration.Observe(seconds)
}

func (m *Metrics) IncTenantProxyRequest(result string) {
	if m == nil || m.TenantProxyRequestsTotal == nil {
		return
	}
	m.TenantProxyRequestsTotal.WithLabelValues(result).Inc()
}

func (m *Metrics) IncTenantProxyDenied(reason string) {
	if m == nil || m.TenantProxyDeniedTotal == nil {
		return
	}
	m.TenantProxyDeniedTotal.WithLabelValues(reason).Inc()
}

func (m *Metrics) SetCertExpiry(kind, component string, seconds float64) {
	if m == nil || m.EntityTLSCertExpiry == nil {
		return
	}
	m.EntityTLSCertExpiry.WithLabelValues(kind, component).Set(seconds)
}
