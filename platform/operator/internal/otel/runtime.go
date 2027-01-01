package otel

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Runtime defaults.
const (
	DefaultRuntimePollInterval      = 2 * time.Second
	DefaultRuntimeAggregateInterval = time.Minute
	DefaultRuntimeVendorInterval    = 5 * time.Minute
	DefaultRuntimeAdapterSync       = 30 * time.Second
	DefaultRuntimeBackoffMax        = 30 * time.Second
)

// SummaryProvider supplies bounded TelemetrySummary rows (Contract 19) for an
// aggregation window.
type SummaryProvider interface {
	Summaries(ctx context.Context, windowStart, windowEnd time.Time) ([]*TelemetrySummary, error)
}

// UsageProvider supplies container/node usage samples for one tenant scope and
// window. available=false yields an explicit usageUnknown CostMetrics row.
type UsageProvider interface {
	Usage(ctx context.Context, tenantID, clusterID, namespace string, start, end time.Time) ([]UsageSample, bool, error)
}

// EmptyUsageProvider reports usage as unavailable so Contract 21 rows are
// published with explicit usageUnknown=true instead of fabricated values.
type EmptyUsageProvider struct{}

// Usage implements UsageProvider.
func (EmptyUsageProvider) Usage(context.Context, string, string, string, time.Time, time.Time) ([]UsageSample, bool, error) {
	return nil, false, nil
}

// CollectorSummaryProvider builds per tenant/namespace TelemetrySummary rows
// from OTelCollector metadata resolved through U2 Contract 22/26 attribution.
// Quarantined/unmapped namespaces are never included.
type CollectorSummaryProvider struct {
	Reader    client.Reader
	Resolver  *AttributionResolver
	ClusterID string
	Clock     ports.Clock
}

func (p *CollectorSummaryProvider) now() time.Time {
	if p != nil && p.Clock != nil {
		return p.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

// Summaries implements SummaryProvider.
func (p *CollectorSummaryProvider) Summaries(ctx context.Context, windowStart, windowEnd time.Time) ([]*TelemetrySummary, error) {
	if p == nil || p.Reader == nil {
		return nil, fmt.Errorf("summary provider reader is not configured")
	}
	list := &v1alpha1.OTelCollectorList{}
	if err := p.Reader.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list OTelCollectors for summaries: %w", err)
	}
	type agg struct {
		tenantID string
		ns       string
		count    int64
		ready    int64
		names    []string
	}
	groups := map[string]*agg{}
	for i := range list.Items {
		c := &list.Items[i]
		tenant := ""
		if p.Resolver != nil {
			rec := &TelemetryRecord{Signal: "metrics", Namespace: c.Namespace, ClusterID: p.ClusterID,
				Attributes: map[string]string{"collector": c.Name}}
			res, err := p.Resolver.Resolve(ctx, rec)
			if err != nil || res.Quarantined || res.TenantID == "" || res.TenantID == QuarantineTenant {
				continue
			}
			tenant = res.TenantID
		} else {
			continue
		}
		key := tenant + "|" + c.Namespace
		a := groups[key]
		if a == nil {
			a = &agg{tenantID: tenant, ns: c.Namespace}
			groups[key] = a
		}
		a.count++
		if c.Status.Phase == "Ready" {
			a.ready++
		}
		a.names = append(a.names, c.Name)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*TelemetrySummary, 0, len(keys))
	cluster := p.ClusterID
	if cluster == "" {
		cluster = SentinelUnknown
	}
	for _, k := range keys {
		a := groups[k]
		sort.Strings(a.names)
		if len(a.names) > MaxTopSeries {
			a.names = a.names[:MaxTopSeries]
		}
		id := "sum-" + shortHash(fmt.Sprintf("%s|%s|%s|%d|%d", cluster, a.tenantID, a.ns, windowStart.Unix(), windowEnd.Unix()))
		out = append(out, &TelemetrySummary{
			Version: ContractPayloadVersion, SummaryID: id,
			TenantID: a.tenantID, ClusterID: cluster, Namespace: a.ns,
			WindowStart: windowStart, WindowEnd: windowEnd,
			Counts:    map[string]int64{"collectors": a.count, "readyCollectors": a.ready},
			TopSeries: a.names, GeneratedAt: p.now(),
		})
	}
	return out, nil
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// BrokerPublisher publishes contract messages to the offline monitoring-kafka
// broker using the framed-JSON TLS protocol and the namespace-local
// monitoring-kafka-client-tls Secret resolved per send (rotation-safe, no
// list/watch).
type BrokerPublisher struct {
	Broker        string
	Secrets       SecretValueResolver
	Namespace     string
	CredentialRef *v1alpha1.CredentialSecretRef
	Metrics       *Metrics
	Timeout       time.Duration
}

// Name implements StreamingAdapter.
func (p *BrokerPublisher) Name() string { return "offline-broker" }

// Type implements StreamingAdapter.
func (p *BrokerPublisher) Type() string { return "kafka" }

// Healthy implements StreamingAdapter.
func (p *BrokerPublisher) Healthy() bool { return true }

// Close implements StreamingAdapter.
func (p *BrokerPublisher) Close() error { return nil }

// Send implements StreamingAdapter.
func (p *BrokerPublisher) Send(ctx context.Context, msgs []StreamMessage) error {
	if p == nil {
		return fmt.Errorf("%w: broker publisher is not configured", ErrAdapterUnavailable)
	}
	ref := p.CredentialRef
	if ref == nil {
		ref = &v1alpha1.CredentialSecretRef{Name: BrokerClientSecret}
	}
	tlsCfg, err := resolveKafkaClientTLS(ctx, p.Secrets, p.Namespace, ref, "")
	if err != nil {
		if p.Metrics != nil {
			p.Metrics.IncAdapterFailure("kafka", "streaming")
			p.Metrics.SetStreamingAdapterHealthy("kafka", false)
		}
		return fmt.Errorf("%w: %v", ErrAdapterUnavailable, observability.Redact(err.Error()))
	}
	if p.Metrics != nil {
		p.Metrics.SetStreamingAdapterHealthy("kafka", true)
	}
	for _, m := range msgs {
		topic := firstNonEmpty(m.Topic, TopicTelemetrySummaries)
		_, err := dialFramedBroker(ctx, p.Broker, tlsCfg, brokerRequest{
			Op: "produce", Topic: topic, Key: m.Key, Payload: base64.StdEncoding.EncodeToString(m.Payload),
		}, p.Timeout)
		if err != nil {
			if p.Metrics != nil {
				p.Metrics.IncAdapterFailure("kafka", "streaming")
				p.Metrics.SetStreamingAdapterHealthy("kafka", false)
			}
			return err
		}
	}
	return nil
}

// RuntimeOptions configures the U4 runtime runnable that wires streaming
// adapters, CNI/CSI and eBPF ingestion, aggregation/publishing and C10-A1
// status sources into the shared operator manager.
type RuntimeOptions struct {
	Namespace         string
	ClusterID         string
	BrokerEndpoint    string
	Reader            client.Reader
	Secrets           SecretValueResolver
	Metrics           *Metrics
	Clock             ports.Clock
	Log               logr.Logger
	Status            *AdapterStatusCollector
	Resolver          *AttributionResolver
	Registry          *AdapterRegistry
	Consumer          TopicConsumer
	Publisher         StreamingAdapter
	Summaries         SummaryProvider
	Usage             UsageProvider
	VendorDiscovery   VendorDiscovery
	PollInterval      time.Duration
	AggregateInterval time.Duration
	VendorInterval    time.Duration
	AdapterSync       time.Duration
	BackoffMax        time.Duration
}

// Runtime is a manager.Runnable wiring the runtime data plane. All loops are
// timer/ticker driven with bounded exponential backoff on error (no busy loop).
type Runtime struct {
	opts       RuntimeOptions
	tracker    *AdapterStatusTracker
	boundary   *CNIIngestionBoundary
	registry   *AdapterRegistry
	publisher  *PayloadPublisher
	aggregator *UsageAggregator
	dlq        *DLQ
	summaries  SummaryProvider
	usage      UsageProvider
	consumer   TopicConsumer

	mu       sync.Mutex
	managers map[string]*AdapterManager
	offsets  map[string]int64
}

// NewRuntime constructs the runtime wiring and registers live C10-A1 adapter
// status sources (streaming adapters + CNI/CSI tracker) with the status
// collector.
func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	if opts.Namespace == "" {
		opts.Namespace = BrokerNamespace
	}
	if opts.BrokerEndpoint == "" {
		opts.BrokerEndpoint = BrokerFQDN + ":9092"
	}
	if opts.Clock == nil {
		opts.Clock = ports.RealClock{}
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = DefaultRuntimePollInterval
	}
	if opts.AggregateInterval <= 0 {
		opts.AggregateInterval = DefaultRuntimeAggregateInterval
	}
	if opts.VendorInterval <= 0 {
		opts.VendorInterval = DefaultRuntimeVendorInterval
	}
	if opts.AdapterSync <= 0 {
		opts.AdapterSync = DefaultRuntimeAdapterSync
	}
	if opts.BackoffMax <= 0 {
		opts.BackoffMax = DefaultRuntimeBackoffMax
	}
	if opts.Status == nil {
		opts.Status = &AdapterStatusCollector{Metrics: opts.Metrics}
	}
	r := &Runtime{
		opts:     opts,
		managers: map[string]*AdapterManager{},
		offsets:  map[string]int64{},
		dlq:      NewDLQ(256, opts.Metrics),
	}
	r.tracker = NewAdapterStatusTracker(opts.Metrics, opts.Clock)
	discovery := opts.VendorDiscovery
	if discovery == nil && opts.Reader != nil {
		discovery = KubeVendorDiscovery{Reader: opts.Reader}
	}
	r.boundary = NewCNIIngestionBoundary(opts.Resolver, r.tracker, r.dlq, opts.Metrics, discovery)
	r.registry = opts.Registry
	if r.registry == nil {
		r.registry = NewAdapterRegistry(NewOfflineBufferAdapter(256, opts.Metrics))
		r.registerDefaultAdapterFactories()
	}
	r.consumer = opts.Consumer
	if r.consumer == nil {
		r.consumer = &FramedBrokerConsumer{
			Broker: opts.BrokerEndpoint,
			TLSConfig: func(ctx context.Context) (*tls.Config, error) {
				return resolveKafkaClientTLS(ctx, opts.Secrets, opts.Namespace,
					&v1alpha1.CredentialSecretRef{Name: BrokerClientSecret}, "")
			},
		}
	}
	publisherAdapter := opts.Publisher
	if publisherAdapter == nil {
		publisherAdapter = &BrokerPublisher{
			Broker: opts.BrokerEndpoint, Secrets: opts.Secrets, Namespace: opts.Namespace,
			CredentialRef: &v1alpha1.CredentialSecretRef{Name: BrokerClientSecret}, Metrics: opts.Metrics,
		}
	}
	r.publisher = NewPayloadPublisher(publisherAdapter, r.dlq, opts.Clock, opts.Metrics)
	r.aggregator = &UsageAggregator{Metrics: opts.Metrics, Clock: opts.Clock}
	r.summaries = opts.Summaries
	if r.summaries == nil {
		r.summaries = &CollectorSummaryProvider{Reader: opts.Reader, Resolver: opts.Resolver, ClusterID: opts.ClusterID, Clock: opts.Clock}
	}
	r.usage = opts.Usage
	if r.usage == nil {
		r.usage = EmptyUsageProvider{}
	}
	// Register live C10-A1 adapter status sources (streaming + CNI/CSI).
	opts.Status.Register(r.tracker)
	opts.Status.Register(r)
	return r, nil
}

func (r *Runtime) registerDefaultAdapterFactories() {
	secrets := r.opts.Secrets
	metrics := r.opts.Metrics
	reg := r.registry
	reg.RegisterFactory("kafka", func(s *v1alpha1.Streaming) (StreamingAdapter, error) {
		broker := r.opts.BrokerEndpoint
		var credRef *v1alpha1.CredentialSecretRef
		if s != nil {
			if s.Endpoint != "" {
				broker = s.Endpoint
			}
			credRef = s.CredentialSecretRef
		}
		if credRef == nil {
			credRef = &v1alpha1.CredentialSecretRef{Name: BrokerClientSecret}
		}
		return NewKafkaAdapter(KafkaAdapterConfig{
			Broker: broker, Topic: "telemetry.ingest", Principal: "u4-manager",
			Namespace: r.opts.Namespace, CredentialRef: credRef,
			Resolver: secrets, Metrics: metrics, Clock: r.opts.Clock,
		})
	})
	reg.RegisterFactory("kinesis", func(s *v1alpha1.Streaming) (StreamingAdapter, error) {
		if s == nil || s.Endpoint == "" {
			return nil, fmt.Errorf("kinesis-compatible endpoint is required")
		}
		return NewKinesisAdapter(KinesisAdapterConfig{
			Endpoint: s.Endpoint, Stream: "telemetry.ingest", Region: "local",
			Namespace: r.opts.Namespace, CredentialRef: s.CredentialSecretRef,
			Resolver: secrets, Metrics: metrics, Clock: r.opts.Clock,
		})
	})
}

// StatusSource returns the AdapterStatusSource containing live streaming and
// CNI/CSI adapter statuses for the Contract 10 C10-A1 adapters[] field.
func (r *Runtime) StatusSource() AdapterStatusSource {
	if r == nil {
		return StaticAdapterStatusSource{}
	}
	return r.opts.Status
}

// AdapterStatuses implements AdapterStatusSource for streaming adapter
// managers (deduplicated by adapter name/type, sorted).
func (r *Runtime) AdapterStatuses() []v1alpha1.AdapterStatus {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]bool{}
	out := make([]v1alpha1.AdapterStatus, 0, len(r.managers))
	for _, m := range r.managers {
		st := m.Status()
		key := st.Name + "|" + st.Type
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SyncAdapters builds/refreshes a StreamingAdapter manager for every
// OTelCollector's streaming configuration from the adapter registry.
func (r *Runtime) SyncAdapters(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if r.opts.Reader == nil {
		return nil
	}
	list := &v1alpha1.OTelCollectorList{}
	if err := r.opts.Reader.List(ctx, list); err != nil {
		r.tracker.Set("other", "streaming", "Unknown", "collector list unavailable")
		return err
	}
	managers := map[string]*AdapterManager{}
	for i := range list.Items {
		c := &list.Items[i]
		key := c.Namespace + "/" + c.Name
		adapter, err := r.registry.ForSpec(c.Spec.Streaming)
		if err != nil {
			r.tracker.Set(NormalizeAdapterName(c.Spec.EffectiveStreamingBackend()), "streaming", "Failed", err.Error())
			if r.opts.Metrics != nil {
				r.opts.Metrics.SetStreamingAdapterHealthy(c.Spec.EffectiveStreamingBackend(), false)
			}
			continue
		}
		mgr := NewAdapterManager(adapter, 256, r.opts.Metrics)
		mgr.Clock = r.opts.Clock
		managers[key] = mgr
		if r.opts.Metrics != nil {
			r.opts.Metrics.SetStreamingAdapterHealthy(adapter.Type(), adapter.Healthy())
		}
	}
	r.mu.Lock()
	r.managers = managers
	r.mu.Unlock()
	return nil
}

// PollOnce consumes Contract 20 (ebpf.profiles) and Contract 23
// (cni.csi.metrics) messages from the broker consumer, validates/attributes
// them through the ingestion boundary, and advances offsets. Malformed
// messages are DLQ'd by the boundary without failing other adapters.
func (r *Runtime) PollOnce(ctx context.Context) error {
	if r == nil || r.consumer == nil {
		return nil
	}
	for _, topic := range []string{TopicCNICSIMetrics, TopicEbpfProfiles} {
		r.mu.Lock()
		offset := r.offsets[topic]
		r.mu.Unlock()
		msgs, next, err := r.consumer.Fetch(ctx, topic, offset, 100)
		if err != nil {
			return err
		}
		for _, m := range msgs {
			switch topic {
			case TopicCNICSIMetrics:
				_, _ = r.boundary.IngestCNI(ctx, m.Payload)
			case TopicEbpfProfiles:
				_, _ = r.boundary.IngestEbpfProfile(ctx, m.Payload)
			}
		}
		r.mu.Lock()
		r.offsets[topic] = next
		r.mu.Unlock()
	}
	return nil
}

// DetectVendorsOnce runs read-only CNI/CSI vendor detection and records
// AdapterStatus (supported Unknown/Healthy, unsupported Unsupported).
func (r *Runtime) DetectVendorsOnce(ctx context.Context) error {
	if r == nil {
		return nil
	}
	_, err := r.boundary.DetectVendors(ctx)
	return err
}

// AggregateOnce computes and publishes Contract 19 TelemetrySummary and
// Contract 21 CostMetrics payloads for the current aggregation window.
func (r *Runtime) AggregateOnce(ctx context.Context) error {
	if r == nil {
		return nil
	}
	now := r.opts.Clock.Now().UTC()
	windowEnd := now.Truncate(r.opts.AggregateInterval)
	if windowEnd.IsZero() || windowEnd.After(now) {
		windowEnd = now
	}
	windowStart := windowEnd.Add(-r.opts.AggregateInterval)
	summaries, err := r.summaries.Summaries(ctx, windowStart, windowEnd)
	if err != nil {
		return err
	}
	for _, s := range summaries {
		if s == nil {
			continue
		}
		if s.Version == "" {
			s.Version = ContractPayloadVersion
		}
		if s.SummaryID == "" {
			s.SummaryID = "sum-" + shortHash(fmt.Sprintf("%s|%s|%s|%d|%d", s.ClusterID, s.TenantID, s.Namespace, windowStart.Unix(), windowEnd.Unix()))
		}
		if s.GeneratedAt.IsZero() {
			s.GeneratedAt = now
		}
		if err := r.publisher.PublishSummary(ctx, s); err != nil {
			return err
		}
		samples, available, uerr := r.usage.Usage(ctx, s.TenantID, s.ClusterID, s.Namespace, windowStart, windowEnd)
		if uerr != nil {
			available = false
			samples = nil
		}
		cm, err := r.aggregator.Aggregate("cost-"+s.SummaryID, s.TenantID, s.ClusterID, s.Namespace, "otel-pipeline", windowStart, windowEnd, samples, available)
		if err != nil {
			return err
		}
		if err := r.publisher.PublishCostMetrics(ctx, &cm); err != nil {
			return err
		}
	}
	return nil
}

// Start implements manager.Runnable: it runs adapter sync, contract ingestion
// polling, vendor detection and aggregation on timers with bounded exponential
// backoff on errors. It never busy-loops and returns cleanly on ctx cancel.
func (r *Runtime) Start(ctx context.Context) error {
	if r == nil {
		return nil
	}
	_ = r.SyncAdapters(ctx)
	_ = r.DetectVendorsOnce(ctx)
	pollBase := r.opts.PollInterval
	aggBase := r.opts.AggregateInterval
	vendorBase := r.opts.VendorInterval
	syncBase := r.opts.AdapterSync
	pollDelay, aggDelay, vendorDelay, syncDelay := pollBase, aggBase, vendorBase, syncBase
	pollTimer := time.NewTimer(pollDelay)
	aggTimer := time.NewTimer(aggDelay)
	vendorTimer := time.NewTimer(vendorDelay)
	syncTimer := time.NewTimer(syncDelay)
	defer pollTimer.Stop()
	defer aggTimer.Stop()
	defer vendorTimer.Stop()
	defer syncTimer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-pollTimer.C:
			err := r.PollOnce(ctx)
			pollDelay, pollBase = nextBackoffDelay(pollDelay, pollBase, r.opts.BackoffMax, err != nil)
			pollTimer.Reset(pollDelay)
		case <-aggTimer.C:
			err := r.AggregateOnce(ctx)
			aggDelay, aggBase = nextBackoffDelay(aggDelay, aggBase, r.opts.BackoffMax, err != nil)
			aggTimer.Reset(aggDelay)
		case <-vendorTimer.C:
			err := r.DetectVendorsOnce(ctx)
			vendorDelay, vendorBase = nextBackoffDelay(vendorDelay, vendorBase, r.opts.BackoffMax, err != nil)
			vendorTimer.Reset(vendorDelay)
		case <-syncTimer.C:
			err := r.SyncAdapters(ctx)
			syncDelay, syncBase = nextBackoffDelay(syncDelay, syncBase, r.opts.BackoffMax, err != nil)
			syncTimer.Reset(syncDelay)
		}
	}
}

func nextBackoffDelay(current, base, max time.Duration, failed bool) (time.Duration, time.Duration) {
	if base < time.Millisecond {
		base = time.Millisecond
	}
	if max <= 0 {
		max = DefaultRuntimeBackoffMax
	}
	if failed {
		next := current * 2
		if next < base {
			next = base
		}
		if next > max {
			next = max
		}
		return next, base
	}
	return base, base
}

// ParseBoolSetting parses common bool strings for operator settings.
func ParseBoolSetting(v string) bool {
	b, err := strconv.ParseBool(v)
	return err == nil && b
}
