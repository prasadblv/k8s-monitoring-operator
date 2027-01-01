package observability

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Metric names from OD-1. Label cardinality is bounded (controller, kind,
// result, surface) — never tenant/namespace/pod identifiers.
const (
	MetricReconcileTotal             = "controller_reconcile_total"
	MetricReconcileDuration          = "controller_reconcile_duration_seconds"
	MetricWorkqueueDepth             = "controller_workqueue_depth"
	MetricWorkqueueRetriesTotal      = "controller_workqueue_retries_total"
	MetricWorkqueueUnfinishedSeconds = "controller_workqueue_unfinished_work_seconds"
	MetricAdmissionRequestsTotal     = "admission_requests_total"
	MetricAdmissionDuration          = "admission_duration_seconds"
	MetricAdmissionCacheHits         = "admission_cache_hits_total"
	MetricAdmissionCacheMisses       = "admission_cache_misses_total"
	MetricAdmissionCacheSize         = "admission_cache_size"
	MetricAuditDecisionWrites        = "audit_decision_writes_total"
	MetricAuditWriteDuration         = "audit_write_duration_seconds"
	MetricAuditTamperDetected        = "audit_tamper_detected_total"
	MetricAuditAnchorLagSeconds      = "audit_anchor_lag_seconds"
	MetricAuditAnchorFailures        = "audit_anchor_failures_total"
	MetricDiscoverySyncDuration      = "discovery_sync_duration_seconds"
	MetricDiscoveryResources         = "discovery_resources_total"
	MetricDiscoveryUnknownComponents = "discovery_unknown_components"
	MetricUpgradeOperations          = "upgrade_operations_total"
	MetricUpgradeSmokeCheckSuccess   = "upgrade_smoke_check_success"
	MetricOperatorReady              = "operator_ready"
	MetricLeaderElectionStatus       = "leader_election_status"
	MetricWebhookTLSCertExpiry       = "webhook_tls_cert_expiry_seconds"
	MetricCertRotationTotal          = "cert_rotation_total"
	MetricHTTPRequestDuration        = "http_request_duration_seconds"
	MetricObservabilityExportFailure = "observability_export_failures_total"
)

// Metrics holds U1's Prometheus collectors.
type Metrics struct {
	ReconcileTotal              *prometheus.CounterVec
	ReconcileDuration           *prometheus.HistogramVec
	AdmissionRequestsTotal      *prometheus.CounterVec
	AdmissionDuration           *prometheus.HistogramVec
	AdmissionCacheHits          prometheus.Counter
	AdmissionCacheMisses        prometheus.Counter
	AdmissionCacheSize          prometheus.Gauge
	AuditDecisionWrites         *prometheus.CounterVec
	AuditWriteDuration          prometheus.Histogram
	AuditTamperDetected         prometheus.Counter
	AuditAnchorLagSeconds       prometheus.Gauge
	AuditAnchorFailures         prometheus.Counter
	DiscoverySyncDuration       prometheus.Histogram
	DiscoveryResources          *prometheus.GaugeVec
	DiscoveryUnknownComponents  prometheus.Gauge
	UpgradeOperations           *prometheus.CounterVec
	UpgradeSmokeCheckSuccess    prometheus.Gauge
	OperatorReady               prometheus.Gauge
	LeaderElectionStatus        prometheus.Gauge
	WebhookTLSCertExpirySeconds prometheus.Gauge
	CertRotationTotal           *prometheus.CounterVec
	HTTPRequestDuration         *prometheus.HistogramVec
	ObservabilityExportFailures *prometheus.CounterVec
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

// NewMetrics registers U1 collectors on reg, tolerating pre-registration.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		ReconcileTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricReconcileTotal,
			Help: "Total controller reconciles by controller and result.",
		}, []string{"controller", "result"}),
		ReconcileDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    MetricReconcileDuration,
			Help:    "Controller reconcile duration in seconds.",
			Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		}, []string{"controller"}),
		AdmissionRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricAdmissionRequestsTotal,
			Help: "Admission requests by decision and surface.",
		}, []string{"decision", "surface"}),
		AdmissionDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    MetricAdmissionDuration,
			Help:    "Admission handler duration in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1},
		}, []string{"surface"}),
		AdmissionCacheHits: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricAdmissionCacheHits,
			Help: "Admission decision cache hits.",
		}),
		AdmissionCacheMisses: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricAdmissionCacheMisses,
			Help: "Admission decision cache misses.",
		}),
		AdmissionCacheSize: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: MetricAdmissionCacheSize,
			Help: "Current admission decision cache entries.",
		}),
		AuditDecisionWrites: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricAuditDecisionWrites,
			Help: "Audit decision record writes by result.",
		}, []string{"result"}),
		AuditWriteDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    MetricAuditWriteDuration,
			Help:    "Audit append duration in seconds.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1},
		}),
		AuditTamperDetected: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricAuditTamperDetected,
			Help: "Audit tamper detections.",
		}),
		AuditAnchorLagSeconds: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: MetricAuditAnchorLagSeconds,
			Help: "Seconds since the last sealed audit anchor.",
		}),
		AuditAnchorFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricAuditAnchorFailures,
			Help: "Audit anchor sealing failures.",
		}),
		DiscoverySyncDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    MetricDiscoverySyncDuration,
			Help:    "Discovery sync duration in seconds.",
			Buckets: []float64{0.01, 0.05, 0.1, 0.5, 1, 5},
		}),
		DiscoveryResources: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricDiscoveryResources,
			Help: "Discovered resources by kind.",
		}, []string{"kind"}),
		DiscoveryUnknownComponents: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: MetricDiscoveryUnknownComponents,
			Help: "Unknown (unsupported) CNI/CSI components detected.",
		}),
		UpgradeOperations: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricUpgradeOperations,
			Help: "Upgrade operations by result.",
		}, []string{"result"}),
		UpgradeSmokeCheckSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: MetricUpgradeSmokeCheckSuccess,
			Help: "Whether the last upgrade smoke check succeeded (1/0).",
		}),
		OperatorReady: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: MetricOperatorReady,
			Help: "Whether the operator replica is ready (1/0).",
		}),
		LeaderElectionStatus: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: MetricLeaderElectionStatus,
			Help: "Whether this replica holds leadership (1/0).",
		}),
		WebhookTLSCertExpirySeconds: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: MetricWebhookTLSCertExpiry,
			Help: "Seconds until the webhook TLS certificate expires.",
		}),
		CertRotationTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricCertRotationTotal,
			Help: "Certificate rotations by result.",
		}, []string{"result"}),
		HTTPRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    MetricHTTPRequestDuration,
			Help:    "Internal HTTP endpoint duration in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1},
		}, []string{"method", "path", "code"}),
		ObservabilityExportFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricObservabilityExportFailure,
			Help: "Observability export failures by exporter.",
		}, []string{"exporter"}),
	}
	if reg == nil {
		return m
	}
	for _, c := range m.collectors() {
		if err := reg.Register(c); err != nil {
			if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
				// Registration failures must never crash the operator; metrics
				// degrade gracefully.
				continue
			}
		}
	}
	return m
}

func (m *Metrics) collectors() []prometheus.Collector {
	return []prometheus.Collector{
		m.ReconcileTotal, m.ReconcileDuration,
		m.AdmissionRequestsTotal, m.AdmissionDuration, m.AdmissionCacheHits, m.AdmissionCacheMisses, m.AdmissionCacheSize,
		m.AuditDecisionWrites, m.AuditWriteDuration, m.AuditTamperDetected, m.AuditAnchorLagSeconds, m.AuditAnchorFailures,
		m.DiscoverySyncDuration, m.DiscoveryResources, m.DiscoveryUnknownComponents,
		m.UpgradeOperations, m.UpgradeSmokeCheckSuccess,
		m.OperatorReady, m.LeaderElectionStatus, m.WebhookTLSCertExpirySeconds, m.CertRotationTotal,
		m.HTTPRequestDuration, m.ObservabilityExportFailures,
	}
}
