package tenancy

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Metric names required by the U2 infrastructure monitoring design.
const (
	MetricReconcileTotal               = "tenancy_reconcile_total"
	MetricReconcileDuration            = "tenancy_reconcile_duration_seconds"
	MetricTenantTotal                  = "tenancy_tenant_total"
	MetricNamespaceMappingsTotal       = "tenancy_namespace_mappings_total"
	MetricConflictsTotal               = "tenancy_conflicts_total"
	MetricRBACSyncTotal                = "tenancy_rbac_sync_total"
	MetricQuotaStatusTotal             = "tenancy_quota_status_total"
	MetricRateLimitStatusTotal         = "tenancy_rate_limit_status_total"
	MetricDeletionRequestsTotal        = "tenancy_deletion_requests_total"
	MetricIndexSize                    = "tenancy_index_size"
	MetricScopeAPIRequestsTotal        = "tenancy_scope_api_requests_total"
	MetricScopeAPIRequestDuration      = "tenancy_scope_api_request_duration_seconds"
	MetricScopeAPIRateLimitedTotal     = "tenancy_scope_api_rate_limited_total"
	MetricEbpfPolicyValidationFailures = "tenancy_ebpf_policy_validation_failures_total"
)

// Metrics holds U2's Prometheus collectors. All helpers are nil-receiver safe
// so tests may omit metrics (no-op recorder) without branching in callers.
type Metrics struct {
	ReconcileTotal               *prometheus.CounterVec
	ReconcileDuration            *prometheus.HistogramVec
	TenantTotal                  *prometheus.GaugeVec
	NamespaceMappingsTotal       *prometheus.GaugeVec
	ConflictsTotal               *prometheus.CounterVec
	RBACSyncTotal                *prometheus.CounterVec
	QuotaStatusTotal             *prometheus.CounterVec
	RateLimitStatusTotal         *prometheus.CounterVec
	DeletionRequestsTotal        *prometheus.CounterVec
	IndexSize                    prometheus.Gauge
	ScopeAPIRequestsTotal        *prometheus.CounterVec
	ScopeAPIRequestDuration      *prometheus.HistogramVec
	ScopeAPIRateLimitedTotal     prometheus.Counter
	EbpfPolicyValidationFailures prometheus.Counter
}

var (
	defaultOnce    sync.Once
	defaultMetrics *Metrics
)

// DefaultMetrics returns process-wide metrics registered on the
// controller-runtime registry.
func DefaultMetrics() *Metrics {
	defaultOnce.Do(func() {
		defaultMetrics = NewMetrics(ctrlmetrics.Registry)
	})
	return defaultMetrics
}

// NewMetrics registers U2 collectors on reg, tolerating pre-registration. A
// nil reg returns unregistered collectors useful in tests.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		ReconcileTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricReconcileTotal,
			Help: "U2 tenancy reconciles by result.",
		}, []string{"result"}),
		ReconcileDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    MetricReconcileDuration,
			Help:    "U2 tenancy reconcile duration in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5},
		}, []string{"controller"}),
		TenantTotal: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricTenantTotal,
			Help: "Tenants by lifecycle phase.",
		}, []string{"phase"}),
		NamespaceMappingsTotal: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricNamespaceMappingsTotal,
			Help: "NamespaceMappings by mapping type and status.",
		}, []string{"type", "status"}),
		ConflictsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricConflictsTotal,
			Help: "Namespace/ownership conflict rejections by kind.",
		}, []string{"kind"}),
		RBACSyncTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricRBACSyncTotal,
			Help: "Tenant RBAC binding syncs by result.",
		}, []string{"result"}),
		QuotaStatusTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricQuotaStatusTotal,
			Help: "Quota enforcement status observations by status.",
		}, []string{"status"}),
		RateLimitStatusTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricRateLimitStatusTotal,
			Help: "Rate-limit enforcement status observations by status.",
		}, []string{"status"}),
		DeletionRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricDeletionRequestsTotal,
			Help: "Deletion workflow transitions by status.",
		}, []string{"status"}),
		IndexSize: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: MetricIndexSize,
			Help: "Number of namespaces tracked in the ownership index.",
		}),
		ScopeAPIRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricScopeAPIRequestsTotal,
			Help: "Contract 8/22/26 tenant scope API requests by result.",
		}, []string{"result"}),
		ScopeAPIRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    MetricScopeAPIRequestDuration,
			Help:    "Tenant scope API request duration in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1},
		}, []string{"path"}),
		ScopeAPIRateLimitedTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricScopeAPIRateLimitedTotal,
			Help: "Tenant scope API requests rejected by the per-client rate limiter.",
		}),
		EbpfPolicyValidationFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricEbpfPolicyValidationFailures,
			Help: "eBPF agent policy validation failures.",
		}),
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
		m.ReconcileTotal, m.ReconcileDuration, m.TenantTotal, m.NamespaceMappingsTotal,
		m.ConflictsTotal, m.RBACSyncTotal, m.QuotaStatusTotal, m.RateLimitStatusTotal,
		m.DeletionRequestsTotal, m.IndexSize, m.ScopeAPIRequestsTotal, m.ScopeAPIRequestDuration,
		m.ScopeAPIRateLimitedTotal, m.EbpfPolicyValidationFailures,
	}
}

func (m *Metrics) recordReconcile(controller string, err error, seconds float64) {
	if m == nil {
		return
	}
	result := "success"
	if err != nil {
		result = "error"
	}
	if m.ReconcileTotal != nil {
		m.ReconcileTotal.WithLabelValues(result).Inc()
	}
	if m.ReconcileDuration != nil {
		m.ReconcileDuration.WithLabelValues(controller).Observe(seconds)
	}
}

func (m *Metrics) observeReconcile(controller string, seconds float64) {
	if m == nil || m.ReconcileDuration == nil {
		return
	}
	m.ReconcileDuration.WithLabelValues(controller).Observe(seconds)
}

func (m *Metrics) incConflict(kind string) {
	if m == nil || m.ConflictsTotal == nil {
		return
	}
	m.ConflictsTotal.WithLabelValues(kind).Inc()
}

func (m *Metrics) incRBACSync(result string) {
	if m == nil || m.RBACSyncTotal == nil {
		return
	}
	m.RBACSyncTotal.WithLabelValues(result).Inc()
}

func (m *Metrics) incQuotaStatus(status string) {
	if m == nil || m.QuotaStatusTotal == nil || status == "" {
		return
	}
	m.QuotaStatusTotal.WithLabelValues(status).Inc()
}

func (m *Metrics) incRateLimitStatus(status string) {
	if m == nil || m.RateLimitStatusTotal == nil || status == "" {
		return
	}
	m.RateLimitStatusTotal.WithLabelValues(status).Inc()
}

func (m *Metrics) incDeletionStatus(status string) {
	if m == nil || m.DeletionRequestsTotal == nil || status == "" {
		return
	}
	m.DeletionRequestsTotal.WithLabelValues(status).Inc()
}

func (m *Metrics) setIndexSize(n int) {
	if m == nil || m.IndexSize == nil {
		return
	}
	m.IndexSize.Set(float64(n))
}

func (m *Metrics) incScopeRequest(result, path string, seconds float64) {
	if m == nil {
		return
	}
	if m.ScopeAPIRequestsTotal != nil {
		m.ScopeAPIRequestsTotal.WithLabelValues(result).Inc()
	}
	if m.ScopeAPIRequestDuration != nil {
		m.ScopeAPIRequestDuration.WithLabelValues(path).Observe(seconds)
	}
}

func (m *Metrics) incScopeRateLimited() {
	if m == nil || m.ScopeAPIRateLimitedTotal == nil {
		return
	}
	m.ScopeAPIRateLimitedTotal.Inc()
}

func (m *Metrics) incEbpfValidationFailure() {
	if m == nil || m.EbpfPolicyValidationFailures == nil {
		return
	}
	m.EbpfPolicyValidationFailures.Inc()
}
