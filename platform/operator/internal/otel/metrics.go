// Package otel implements U4 OTelPipeline: OTelCollector/Instrumentation/
// BatchJob controllers, collector rendering, telemetry attribution and tenant
// isolation, pluggable streaming adapters and batch backends, high-cardinality
// controls, auto-instrumentation mutation evaluation, and the Contract 10
// read-only status API (with additive C10-A1 adapters).
package otel

import (
	"sort"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Metric names from the U4 observability design (OD-1) and monitoring design.
const (
	MetricReconcileTotal            = "otel_pipeline_reconcile_total"
	MetricReconcileDuration         = "otel_pipeline_reconcile_duration_seconds"
	MetricCollectorReady            = "otel_collector_ready"
	MetricIngestEventsPerSecond     = "otel_ingest_events_per_second"
	MetricIngestBytesPerSecond      = "otel_ingest_bytes_per_second"
	MetricSpansSampledTotal         = "otel_spans_sampled_total"
	MetricSpansDroppedTotal         = "otel_spans_dropped_total"
	MetricSeriesDroppedTotal        = "otel_series_dropped_total"
	MetricCNISeriesIngestedTotal    = "otel_cni_series_ingested_total"
	MetricStreamingAdapterHealthy   = "otel_streaming_adapter_healthy"
	MetricAdapterFailuresTotal      = "otel_adapter_failures_total"
	MetricCNIAdapterStatus          = "otel_cni_adapter_status"
	MetricDLQMessagesTotal          = "otel_dlq_messages_total"
	MetricBatchJobsTotal            = "otel_batch_jobs_total"
	MetricBatchJobDuration          = "otel_batch_job_duration_seconds"
	MetricStatusAPIRequestsTotal    = "otel_status_api_requests_total"
	MetricStatusAPIRequestDuration  = "otel_status_api_request_duration_seconds"
	MetricStatusAPITooManyPipelines = "otel_status_api_too_many_pipelines_total"
	MetricInstrumentationTotal      = "otel_instrumentation_total"
	MetricCertExpirySeconds         = "otel_cert_expiry_seconds"
	MetricBufferUsageRatio          = "otel_buffer_usage_ratio"
	MetricQueueDepth                = "otel_queue_depth"
)

// Bounded label value sets. Any value outside the set collapses to "other" /
// "unknown" so tenant/stack ids never become label values (OD-1).
var (
	boundedSignals      = []string{"metrics", "logs", "traces", "profiles"}
	boundedControllers  = []string{"collector", "batchjob", "instrumentation"}
	boundedResults      = []string{"success", "error", "requeue"}
	boundedModes        = []string{"daemonset", "deployment", "sidecar"}
	boundedComponents   = []string{"agent", "gateway", "sidecar"}
	boundedStrategies   = []string{"head", "tail", "always_on", "always_off"}
	boundedReasons      = []string{"cardinality", "relabel", "sampling", "malformed", "limit", "policy"}
	boundedAdapterNames = []string{"cilium", "calico", "rook-ceph", "portworx", "other"}
	boundedAdapterTypes = []string{"none", "kafka", "kinesis", "cni", "csi"}
	boundedAdapterState = []string{"Healthy", "Degraded", "Failed", "Unsupported", "Unknown"}
	boundedSources      = []string{"streaming", "cni", "csi", "ebpf", "batchrecords"}
	boundedBatchStates  = []string{"Pending", "Running", "Succeeded", "Failed", "Retrying"}
	boundedBackends     = []string{"oss-default", "mimir", "prometheus", "clickhouse", "s3", "minio", "other"}
	boundedLanguages    = []string{"java", "python", "go", "rust", "other"}
	boundedSupported    = []string{"true", "false"}
	boundedCertKinds    = []string{"status", "collector", "broker"}
	boundedCertComp     = []string{"status-api", "otel-collector", "monitoring-kafka"}
	boundedQueues       = []string{"agent", "gateway", "sidecar", "broker", "dlq"}
	boundedCodes        = []string{"200", "400", "401", "403", "404", "405", "500", "503"}
)

func bound(value string, allowed []string, fallback string) string {
	for _, a := range allowed {
		if a == value {
			return value
		}
	}
	return fallback
}

// Metrics holds U4's Prometheus collectors. Helpers are nil-receiver safe.
type Metrics struct {
	ReconcileTotal            *prometheus.CounterVec
	ReconcileDuration         *prometheus.HistogramVec
	CollectorReady            *prometheus.GaugeVec
	IngestEventsPerSecond     *prometheus.GaugeVec
	IngestBytesPerSecond      *prometheus.GaugeVec
	SpansSampledTotal         *prometheus.CounterVec
	SpansDroppedTotal         *prometheus.CounterVec
	SeriesDroppedTotal        *prometheus.CounterVec
	CNISeriesIngestedTotal    *prometheus.CounterVec
	StreamingAdapterHealthy   *prometheus.GaugeVec
	AdapterFailuresTotal      *prometheus.CounterVec
	CNIAdapterStatus          *prometheus.GaugeVec
	DLQMessagesTotal          *prometheus.CounterVec
	BatchJobsTotal            *prometheus.CounterVec
	BatchJobDuration          *prometheus.HistogramVec
	StatusAPIRequestsTotal    *prometheus.CounterVec
	StatusAPIRequestDuration  prometheus.Histogram
	StatusAPITooManyPipelines prometheus.Counter
	InstrumentationTotal      *prometheus.CounterVec
	CertExpirySeconds         *prometheus.GaugeVec
	BufferUsageRatio          *prometheus.GaugeVec
	QueueDepth                *prometheus.GaugeVec
}

var (
	defaultOnce    sync.Once
	defaultMetrics *Metrics
)

// DefaultMetrics returns process-wide U4 metrics on the controller-runtime
// registry.
func DefaultMetrics() *Metrics {
	defaultOnce.Do(func() {
		defaultMetrics = NewMetrics(ctrlmetrics.Registry)
	})
	return defaultMetrics
}

// NewMetrics registers U4 collectors on reg, tolerating pre-registration.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		ReconcileTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricReconcileTotal, Help: "U4 reconciles by controller and result.",
		}, []string{"controller", "result"}),
		ReconcileDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: MetricReconcileDuration, Help: "U4 reconcile duration in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5},
		}, []string{"controller"}),
		CollectorReady: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricCollectorReady, Help: "Whether an OTelCollector component is ready (1/0).",
		}, []string{"mode", "component"}),
		IngestEventsPerSecond: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricIngestEventsPerSecond, Help: "Ingested events per second by signal.",
		}, []string{"signal"}),
		IngestBytesPerSecond: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricIngestBytesPerSecond, Help: "Ingested bytes per second by signal.",
		}, []string{"signal"}),
		SpansSampledTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricSpansSampledTotal, Help: "Spans sampled by strategy.",
		}, []string{"strategy"}),
		SpansDroppedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricSpansDroppedTotal, Help: "Spans dropped by bounded reason.",
		}, []string{"reason"}),
		SeriesDroppedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricSeriesDroppedTotal, Help: "Series dropped by bounded reason (aggregate; tenant detail in logs/conditions).",
		}, []string{"reason"}),
		CNISeriesIngestedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricCNISeriesIngestedTotal, Help: "CNI/CSI series ingested by bounded adapter name.",
		}, []string{"adapter"}),
		StreamingAdapterHealthy: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricStreamingAdapterHealthy, Help: "Whether a streaming adapter is healthy (1/0).",
		}, []string{"adapterType"}),
		AdapterFailuresTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricAdapterFailuresTotal, Help: "Streaming adapter failures by type and source.",
		}, []string{"adapterType", "source"}),
		CNIAdapterStatus: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricCNIAdapterStatus, Help: "CNI/CSI adapter status by bounded adapter and status.",
		}, []string{"adapter", "status"}),
		DLQMessagesTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricDLQMessagesTotal, Help: "Dead-lettered messages by bounded source.",
		}, []string{"source"}),
		BatchJobsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricBatchJobsTotal, Help: "Batch job state transitions by state.",
		}, []string{"state"}),
		BatchJobDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: MetricBatchJobDuration, Help: "Batch job execution duration by backend.",
			Buckets: []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 30, 120},
		}, []string{"backend"}),
		StatusAPIRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricStatusAPIRequestsTotal, Help: "Contract 10 status API requests by HTTP code.",
		}, []string{"code"}),
		StatusAPIRequestDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: MetricStatusAPIRequestDuration, Help: "Contract 10 status API request duration in seconds.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.2, 0.5, 1},
		}),
		StatusAPITooManyPipelines: prometheus.NewCounter(prometheus.CounterOpts{
			Name: MetricStatusAPITooManyPipelines, Help: "Contract 10 status requests rejected with TooManyPipelines.",
		}),
		InstrumentationTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: MetricInstrumentationTotal, Help: "Instrumentation reconciliations by language and supported flag.",
		}, []string{"language", "supported"}),
		CertExpirySeconds: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricCertExpirySeconds, Help: "Seconds until TLS certificate expiry by bounded kind/component.",
		}, []string{"kind", "component"}),
		BufferUsageRatio: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricBufferUsageRatio, Help: "Adapter/collector buffer usage ratio by bounded queue.",
		}, []string{"queue"}),
		QueueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: MetricQueueDepth, Help: "Adapter/collector queue depth by bounded queue.",
		}, []string{"queue"}),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{
			m.ReconcileTotal, m.ReconcileDuration, m.CollectorReady, m.IngestEventsPerSecond,
			m.IngestBytesPerSecond, m.SpansSampledTotal, m.SpansDroppedTotal, m.SeriesDroppedTotal,
			m.CNISeriesIngestedTotal, m.StreamingAdapterHealthy, m.AdapterFailuresTotal,
			m.CNIAdapterStatus, m.DLQMessagesTotal, m.BatchJobsTotal, m.BatchJobDuration,
			m.StatusAPIRequestsTotal, m.StatusAPIRequestDuration, m.StatusAPITooManyPipelines,
			m.InstrumentationTotal, m.CertExpirySeconds, m.BufferUsageRatio, m.QueueDepth,
		} {
			if err := reg.Register(c); err != nil {
				if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
					// Registration errors are non-fatal for test registries.
					continue
				}
			}
		}
	}
	return m
}

// ObserveReconcile records a reconcile result and duration.
func (m *Metrics) ObserveReconcile(controller, result string, seconds float64) {
	if m == nil {
		return
	}
	c := bound(controller, boundedControllers, "collector")
	r := bound(result, boundedResults, "error")
	m.ReconcileTotal.WithLabelValues(c, r).Inc()
	if m.ReconcileDuration != nil {
		m.ReconcileDuration.WithLabelValues(c).Observe(seconds)
	}
}

// SetCollectorReady sets readiness for a mode/component pair.
func (m *Metrics) SetCollectorReady(mode, component string, ready bool) {
	if m == nil || m.CollectorReady == nil {
		return
	}
	v := 0.0
	if ready {
		v = 1
	}
	m.CollectorReady.WithLabelValues(bound(mode, boundedModes, "daemonset"), bound(component, boundedComponents, "agent")).Set(v)
}

// SetIngest sets ingestion rate gauges for a signal.
func (m *Metrics) SetIngest(signal string, eventsPerSecond, bytesPerSecond float64) {
	if m == nil {
		return
	}
	s := bound(signal, boundedSignals, "metrics")
	if m.IngestEventsPerSecond != nil {
		m.IngestEventsPerSecond.WithLabelValues(s).Set(eventsPerSecond)
	}
	if m.IngestBytesPerSecond != nil {
		m.IngestBytesPerSecond.WithLabelValues(s).Set(bytesPerSecond)
	}
}

// IncSpanSampled counts sampled spans by bounded strategy.
func (m *Metrics) IncSpanSampled(strategy string, n float64) {
	if m == nil || m.SpansSampledTotal == nil {
		return
	}
	m.SpansSampledTotal.WithLabelValues(bound(strategy, boundedStrategies, "head")).Add(n)
}

// IncSpanDropped counts dropped spans by bounded reason.
func (m *Metrics) IncSpanDropped(reason string, n float64) {
	if m == nil || m.SpansDroppedTotal == nil {
		return
	}
	m.SpansDroppedTotal.WithLabelValues(bound(reason, boundedReasons, "policy")).Add(n)
}

// IncSeriesDropped counts dropped/sampled series by bounded reason.
func (m *Metrics) IncSeriesDropped(reason string, n float64) {
	if m == nil || m.SeriesDroppedTotal == nil {
		return
	}
	m.SeriesDroppedTotal.WithLabelValues(bound(reason, boundedReasons, "cardinality")).Add(n)
}

// IncCNISeriesIngested counts ingested CNI/CSI series by bounded adapter name.
func (m *Metrics) IncCNISeriesIngested(adapter string, n float64) {
	if m == nil || m.CNISeriesIngestedTotal == nil {
		return
	}
	m.CNISeriesIngestedTotal.WithLabelValues(bound(adapter, boundedAdapterNames, "other")).Add(n)
}

// SetStreamingAdapterHealthy sets adapter health gauge.
func (m *Metrics) SetStreamingAdapterHealthy(adapterType string, healthy bool) {
	if m == nil || m.StreamingAdapterHealthy == nil {
		return
	}
	v := 0.0
	if healthy {
		v = 1
	}
	m.StreamingAdapterHealthy.WithLabelValues(bound(adapterType, boundedAdapterTypes, "none")).Set(v)
}

// IncAdapterFailure counts adapter failures.
func (m *Metrics) IncAdapterFailure(adapterType, source string) {
	if m == nil || m.AdapterFailuresTotal == nil {
		return
	}
	m.AdapterFailuresTotal.WithLabelValues(
		bound(adapterType, boundedAdapterTypes, "none"),
		bound(source, boundedSources, "streaming"),
	).Inc()
}

// SetCNIAdapterStatus sets one CNI/CSI adapter status gauge to 1 and clears the
// other status values for that adapter so only the current state is 1.
func (m *Metrics) SetCNIAdapterStatus(adapter, status string) {
	if m == nil || m.CNIAdapterStatus == nil {
		return
	}
	a := bound(adapter, boundedAdapterNames, "other")
	st := bound(status, boundedAdapterState, "Unknown")
	for _, s := range boundedAdapterState {
		v := 0.0
		if s == st {
			v = 1
		}
		m.CNIAdapterStatus.WithLabelValues(a, s).Set(v)
	}
}

// IncDLQ counts dead-lettered messages by bounded source.
func (m *Metrics) IncDLQ(source string) {
	if m == nil || m.DLQMessagesTotal == nil {
		return
	}
	m.DLQMessagesTotal.WithLabelValues(bound(source, boundedSources, "streaming")).Inc()
}

// IncBatchJobState counts batch job state transitions.
func (m *Metrics) IncBatchJobState(state string) {
	if m == nil || m.BatchJobsTotal == nil {
		return
	}
	m.BatchJobsTotal.WithLabelValues(bound(state, boundedBatchStates, "Pending")).Inc()
}

// ObserveBatchJobDuration records batch job execution duration.
func (m *Metrics) ObserveBatchJobDuration(backend string, seconds float64) {
	if m == nil || m.BatchJobDuration == nil {
		return
	}
	m.BatchJobDuration.WithLabelValues(bound(backend, boundedBackends, "other")).Observe(seconds)
}

// IncStatusAPI counts a status API request by bounded HTTP code.
func (m *Metrics) IncStatusAPI(code string, seconds float64) {
	if m == nil {
		return
	}
	c := bound(code, boundedCodes, "500")
	if m.StatusAPIRequestsTotal != nil {
		m.StatusAPIRequestsTotal.WithLabelValues(c).Inc()
	}
	if m.StatusAPIRequestDuration != nil {
		m.StatusAPIRequestDuration.Observe(seconds)
	}
}

// IncTooManyPipelines counts TooManyPipelines responses.
func (m *Metrics) IncTooManyPipelines() {
	if m == nil || m.StatusAPITooManyPipelines == nil {
		return
	}
	m.StatusAPITooManyPipelines.Inc()
}

// IncInstrumentation counts an Instrumentation reconciliation.
func (m *Metrics) IncInstrumentation(language string, supported bool) {
	if m == nil || m.InstrumentationTotal == nil {
		return
	}
	sup := "false"
	if supported {
		sup = "true"
	}
	m.InstrumentationTotal.WithLabelValues(bound(language, boundedLanguages, "other"), sup).Inc()
}

// SetCertExpiry sets certificate expiry seconds with bounded labels.
func (m *Metrics) SetCertExpiry(kind, component string, seconds float64) {
	if m == nil || m.CertExpirySeconds == nil {
		return
	}
	m.CertExpirySeconds.WithLabelValues(
		bound(kind, boundedCertKinds, "status"),
		bound(component, boundedCertComp, "status-api"),
	).Set(seconds)
}

// SetBufferUsage sets buffer usage and queue depth gauges.
func (m *Metrics) SetBufferUsage(queue string, used, capacity int) {
	if m == nil {
		return
	}
	q := bound(queue, boundedQueues, "agent")
	ratio := 0.0
	if capacity > 0 {
		ratio = float64(used) / float64(capacity)
	}
	if m.BufferUsageRatio != nil {
		m.BufferUsageRatio.WithLabelValues(q).Set(ratio)
	}
	if m.QueueDepth != nil {
		m.QueueDepth.WithLabelValues(q).Set(float64(used))
	}
}

// BoundedLabelValues exposes the bounded label sets for tests.
func BoundedLabelValues() map[string][]string {
	out := map[string][]string{}
	for k, v := range map[string][]string{
		"signal": boundedSignals, "controller": boundedControllers, "result": boundedResults,
		"mode": boundedModes, "component": boundedComponents, "strategy": boundedStrategies,
		"reason": boundedReasons, "adapter": boundedAdapterNames, "adapterType": boundedAdapterTypes,
		"adapterStatus": boundedAdapterState, "source": boundedSources, "batchState": boundedBatchStates,
		"backend": boundedBackends, "language": boundedLanguages, "supported": boundedSupported,
		"certKind": boundedCertKinds, "certComponent": boundedCertComp, "queue": boundedQueues,
		"code": boundedCodes,
	} {
		cp := append([]string(nil), v...)
		sort.Strings(cp)
		out[k] = cp
	}
	return out
}

// NormalizeAdapterName maps a vendor/adapter name to the bounded label value.
func NormalizeAdapterName(name string) string {
	return bound(strings.ToLower(strings.TrimSpace(name)), boundedAdapterNames, "other")
}
