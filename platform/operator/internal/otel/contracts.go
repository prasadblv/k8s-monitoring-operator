package otel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Contract payload versions.
const (
	ContractPayloadVersion = "v1"
	MaxProfileBytes        = 512 << 10
)

// TelemetrySummary is the Contract 19 payload published to U10 on
// telemetry.summaries. Bounded aggregates only; no raw secrets/PII.
type TelemetrySummary struct {
	Version     string           `json:"version"`
	SummaryID   string           `json:"summaryId"`
	TenantID    string           `json:"tenantId"`
	ClusterID   string           `json:"clusterId"`
	Namespace   string           `json:"namespace"`
	WindowStart time.Time        `json:"windowStart"`
	WindowEnd   time.Time        `json:"windowEnd"`
	Counts      map[string]int64 `json:"counts"`
	TopSeries   []string         `json:"topSeries,omitempty"`
	GeneratedAt time.Time        `json:"generatedAt"`
}

// ValidateTelemetrySummary checks bounded fields and secret-free content.
func ValidateTelemetrySummary(s *TelemetrySummary) error {
	if s == nil {
		return fmt.Errorf("telemetry summary is required")
	}
	if s.Version != ContractPayloadVersion {
		return fmt.Errorf("unsupported telemetry summary version %q", s.Version)
	}
	if strings.TrimSpace(s.SummaryID) == "" {
		return fmt.Errorf("telemetry summary summaryId is required")
	}
	if s.TenantID == "" || s.TenantID == QuarantineTenant {
		return fmt.Errorf("telemetry summary requires a tenant scope")
	}
	if s.ClusterID == "" {
		return fmt.Errorf("telemetry summary clusterId is required")
	}
	if s.WindowEnd.Before(s.WindowStart) {
		return fmt.Errorf("telemetry summary window is invalid")
	}
	if len(s.Counts) > 128 {
		return fmt.Errorf("telemetry summary counts exceed bound")
	}
	if len(s.TopSeries) > MaxTopSeries {
		return fmt.Errorf("telemetry summary topSeries exceeds %d", MaxTopSeries)
	}
	for i, t := range s.TopSeries {
		if len(t) > 256 {
			return fmt.Errorf("telemetry summary topSeries[%d] exceeds 256 characters", i)
		}
	}
	return nil
}

// CostMetrics is the Contract 21 payload published to U12 on cost.metrics.
type CostMetrics struct {
	Version        string    `json:"version"`
	MetricID       string    `json:"metricId"`
	TenantID       string    `json:"tenantId"`
	ClusterID      string    `json:"clusterId"`
	Namespace      string    `json:"namespace"`
	Workload       string    `json:"workload"`
	WindowStart    time.Time `json:"windowStart"`
	WindowEnd      time.Time `json:"windowEnd"`
	CPUHours       float64   `json:"cpuHours"`
	MemGbHours     float64   `json:"memGbHours"`
	StorageGbHours float64   `json:"storageGbHours,omitempty"`
	UsageUnknown   bool      `json:"usageUnknown"`
	ZeroUsage      bool      `json:"zeroUsage"`
}

// ValidateCostMetrics checks Contract 21 validity; zero/unknown usage must be
// explicit.
func ValidateCostMetrics(c *CostMetrics) error {
	if c == nil {
		return fmt.Errorf("cost metrics are required")
	}
	if c.Version != ContractPayloadVersion {
		return fmt.Errorf("unsupported cost metrics version %q", c.Version)
	}
	if strings.TrimSpace(c.MetricID) == "" {
		return fmt.Errorf("cost metrics metricId is required")
	}
	if c.TenantID == "" || c.TenantID == QuarantineTenant {
		return fmt.Errorf("cost metrics requires a tenant scope")
	}
	if c.ClusterID == "" {
		return fmt.Errorf("cost metrics clusterId is required")
	}
	if c.CPUHours < 0 || c.MemGbHours < 0 || c.StorageGbHours < 0 {
		return fmt.Errorf("cost metrics usage must be non-negative")
	}
	if c.CPUHours == 0 && c.MemGbHours == 0 && !c.ZeroUsage && !c.UsageUnknown {
		return fmt.Errorf("zero usage must be flagged explicitly (zeroUsage or usageUnknown)")
	}
	if c.UsageUnknown && (c.CPUHours != 0 || c.MemGbHours != 0) {
		return fmt.Errorf("unknown usage must not carry fabricated values")
	}
	return nil
}

// EbpfProfileRecord is the Contract 20 payload consumed on ebpf.profiles.
type EbpfProfileRecord struct {
	Version     string            `json:"version"`
	MessageID   string            `json:"messageId"`
	ClusterID   string            `json:"clusterId"`
	Namespace   string            `json:"namespace"`
	TenantID    string            `json:"tenantId,omitempty"`
	Service     string            `json:"service,omitempty"`
	Workload    string            `json:"workload,omitempty"`
	Pod         string            `json:"pod,omitempty"`
	Language    string            `json:"language,omitempty"`
	ProfileData string            `json:"profileData"`
	Timestamp   time.Time         `json:"timestamp"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// ValidateEbpfProfileRecord validates a Contract 20 record. Unsupported
// message versions are rejected for DLQ without failing the pipeline.
func ValidateEbpfProfileRecord(r *EbpfProfileRecord) error {
	if r == nil {
		return fmt.Errorf("ebpf profile record is required")
	}
	if r.Version != ContractPayloadVersion {
		return fmt.Errorf("unsupported ebpf profile message version %q", r.Version)
	}
	if strings.TrimSpace(r.MessageID) == "" {
		return fmt.Errorf("ebpf profile messageId is required")
	}
	if len(r.ProfileData) == 0 {
		return fmt.Errorf("ebpf profile profileData is required")
	}
	if len(r.ProfileData) > MaxProfileBytes {
		return fmt.Errorf("ebpf profile profileData exceeds %d bytes", MaxProfileBytes)
	}
	if r.Namespace == "" {
		return fmt.Errorf("ebpf profile namespace is required")
	}
	if err := ValidateLabels(r.Labels); err != nil {
		return err
	}
	return nil
}

// CNICSIMetricRecord is the Contract 23 payload consumed on cni.csi.metrics.
type CNICSIMetricRecord struct {
	Version    string            `json:"version"`
	MessageID  string            `json:"messageId"`
	Adapter    string            `json:"adapter"`
	Source     string            `json:"source,omitempty"` // cni or csi
	Vendor     string            `json:"vendor,omitempty"`
	ClusterID  string            `json:"clusterId,omitempty"`
	TenantID   string            `json:"tenantId,omitempty"`
	Namespace  string            `json:"namespace,omitempty"`
	Workload   string            `json:"workload,omitempty"`
	Pod        string            `json:"pod,omitempty"`
	Node       string            `json:"node,omitempty"`
	MetricName string            `json:"metricName"`
	Value      float64           `json:"value"`
	Timestamp  time.Time         `json:"timestamp"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// ValidateCNICSIMetricRecord validates a Contract 23 record.
func ValidateCNICSIMetricRecord(r *CNICSIMetricRecord) error {
	if r == nil {
		return fmt.Errorf("cni/csi record is required")
	}
	if r.Version != ContractPayloadVersion {
		return fmt.Errorf("unsupported cni/csi message version %q", r.Version)
	}
	if strings.TrimSpace(r.MessageID) == "" {
		return fmt.Errorf("cni/csi messageId is required")
	}
	if strings.TrimSpace(r.Adapter) == "" {
		return fmt.Errorf("cni/csi adapter is required")
	}
	if strings.TrimSpace(r.MetricName) == "" {
		return fmt.Errorf("cni/csi metricName is required")
	}
	if math.IsNaN(r.Value) || math.IsInf(r.Value, 0) {
		return fmt.Errorf("cni/csi value must be finite")
	}
	if err := ValidateLabels(r.Labels); err != nil {
		return err
	}
	return nil
}

// UsageSample is one container/node CPU and memory usage observation.
type UsageSample struct {
	Namespace    string
	Workload     string
	TenantID     string
	ClusterID    string
	CPUCores     float64
	MemoryBytes  float64
	StorageBytes float64
	Duration     time.Duration
}

// UsageAggregator computes CostMetrics cpuHours/memGbHours over a period from
// OTel container/node usage samples. Missing usage produces an explicit
// zero/unknown row.
type UsageAggregator struct {
	Metrics *Metrics
	Clock   ports.Clock
	Now     func() time.Time
}

func (a *UsageAggregator) clock() ports.Clock {
	if a == nil || a.Clock == nil {
		return ports.RealClock{}
	}
	return a.Clock
}

// Aggregate computes a CostMetrics row for one namespace/workload scope.
// When samples is empty the row is explicit zeroUsage with usageUnknown only
// when the aggregator was told metric data is missing.
func (a *UsageAggregator) Aggregate(metricID, tenantID, clusterID, namespace, workload string, windowStart, windowEnd time.Time, samples []UsageSample, metricsAvailable bool) (CostMetrics, error) {
	if strings.TrimSpace(metricID) == "" {
		return CostMetrics{}, fmt.Errorf("metricID is required")
	}
	if tenantID == "" || tenantID == QuarantineTenant {
		return CostMetrics{}, fmt.Errorf("tenantID is required for cost aggregation")
	}
	out := CostMetrics{
		Version: ContractPayloadVersion, MetricID: metricID,
		TenantID: tenantID, ClusterID: clusterID, Namespace: namespace, Workload: workload,
		WindowStart: windowStart, WindowEnd: windowEnd,
	}
	if !metricsAvailable {
		out.UsageUnknown = true
		return out, nil
	}
	var cpuHours, memGbHours, storageGbHours float64
	for _, s := range samples {
		if s.TenantID != "" && s.TenantID != tenantID {
			// Never aggregate another tenant's usage into this cost row.
			continue
		}
		hours := s.Duration.Hours()
		if hours <= 0 {
			continue
		}
		cpuHours += s.CPUCores * hours
		memGbHours += (s.MemoryBytes / (1024 * 1024 * 1024)) * hours
		storageGbHours += (s.StorageBytes / (1024 * 1024 * 1024)) * hours
	}
	out.CPUHours = round6(cpuHours)
	out.MemGbHours = round6(memGbHours)
	out.StorageGbHours = round6(storageGbHours)
	if len(samples) == 0 || (out.CPUHours == 0 && out.MemGbHours == 0) {
		out.ZeroUsage = true
	}
	return out, nil
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// PayloadPublisher publishes contract payloads through the streaming adapter
// with idempotency by payload id and DLQ on exhaustion.
type PayloadPublisher struct {
	Adapter  StreamingAdapter
	DLQ      *DLQ
	Clock    ports.Clock
	Metrics  *Metrics
	MaxBytes int

	mu    sync.Mutex
	seen  map[string]struct{}
	order []string
}

// NewPayloadPublisher builds a bounded idempotent publisher.
func NewPayloadPublisher(adapter StreamingAdapter, dlq *DLQ, clock ports.Clock, metrics *Metrics) *PayloadPublisher {
	return &PayloadPublisher{Adapter: adapter, DLQ: dlq, Clock: clock, Metrics: metrics, MaxBytes: MaxMessageBytes, seen: map[string]struct{}{}}
}

// Publish sends a payload to topic with idempotency key id and kind ("summary"
// or "cost"). Duplicate ids are acknowledged without re-publishing.
func (p *PayloadPublisher) Publish(ctx context.Context, kind, id, topic string, payload []byte) error {
	if p == nil || p.Adapter == nil {
		return fmt.Errorf("%w: publisher adapter not configured", ErrAdapterUnavailable)
	}
	if len(payload) > MaxMessageBytes {
		return fmt.Errorf("payload exceeds %d bytes", MaxMessageBytes)
	}
	p.mu.Lock()
	if _, ok := p.seen[kind+"/"+id]; ok {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()
	msg := StreamMessage{ID: id, Topic: topic, Key: id, Payload: payload, Timestamp: p.now()}
	if err := p.Adapter.Send(ctx, []StreamMessage{msg}); err != nil {
		if p.DLQ != nil {
			p.DLQ.Add(msg, "streaming", "publish failed")
		}
		return err
	}
	p.mu.Lock()
	p.seen[kind+"/"+id] = struct{}{}
	p.order = append(p.order, kind+"/"+id)
	if len(p.order) > 4096 {
		delete(p.seen, p.order[0])
		p.order = p.order[1:]
	}
	p.mu.Unlock()
	return nil
}

func (p *PayloadPublisher) now() time.Time {
	if p.Clock == nil {
		return time.Now().UTC()
	}
	return p.Clock.Now().UTC()
}

// PublishSummary validates and publishes a TelemetrySummary (Contract 19).
func (p *PayloadPublisher) PublishSummary(ctx context.Context, s *TelemetrySummary) error {
	if err := ValidateTelemetrySummary(s); err != nil {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return p.Publish(ctx, "summary", s.SummaryID, TopicTelemetrySummaries, raw)
}

// PublishCostMetrics validates and publishes CostMetrics (Contract 21).
func (p *PayloadPublisher) PublishCostMetrics(ctx context.Context, c *CostMetrics) error {
	if err := ValidateCostMetrics(c); err != nil {
		return err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return p.Publish(ctx, "cost", c.MetricID, TopicCostMetrics, raw)
}

// AdapterStatusTracker records per-adapter CNI/CSI/streaming statuses with
// isolation: a failure on one adapter never changes another adapter's status.
type AdapterStatusTracker struct {
	mu       sync.Mutex
	statuses map[string]v1alpha1.AdapterStatus
	Metrics  *Metrics
	Clock    ports.Clock
}

// NewAdapterStatusTracker builds an empty tracker.
func NewAdapterStatusTracker(metrics *Metrics, clock ports.Clock) *AdapterStatusTracker {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &AdapterStatusTracker{statuses: map[string]v1alpha1.AdapterStatus{}, Metrics: metrics, Clock: clock}
}

// Set records the status for adapter name (bounded via NormalizeAdapterName).
func (t *AdapterStatusTracker) Set(name, adapterType, status, message string) {
	if t == nil {
		return
	}
	bounded := NormalizeAdapterName(name)
	t.mu.Lock()
	existing := t.statuses[bounded]
	if existing.Name == "" {
		existing.Name = bounded
	}
	existing.Type = adapterType
	existing.Status = status
	existing.Message = observability.Redact(message)
	now := metav1.NewTime(t.Clock.Now().UTC())
	existing.LastHeartbeat = &now
	t.statuses[bounded] = existing
	t.mu.Unlock()
	if t.Metrics != nil {
		t.Metrics.SetCNIAdapterStatus(bounded, status)
	}
}

// Get returns one adapter status.
func (t *AdapterStatusTracker) Get(name string) (v1alpha1.AdapterStatus, bool) {
	if t == nil {
		return v1alpha1.AdapterStatus{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.statuses[NormalizeAdapterName(name)]
	return s, ok
}

// AdapterStatuses implements AdapterStatusSource for the Contract 10
// C10-A1 adapters[] array.
func (t *AdapterStatusTracker) AdapterStatuses() []v1alpha1.AdapterStatus { return t.All() }

// All returns statuses sorted by name.
func (t *AdapterStatusTracker) All() []v1alpha1.AdapterStatus {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]v1alpha1.AdapterStatus, 0, len(t.statuses))
	for _, s := range t.statuses {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// EnsembleVendorDiscovery abstracts read-only cluster metadata discovery for
// CNI/CSI vendor signatures.
type VendorDiscovery interface {
	DetectVendors(ctx context.Context) ([]VendorDetection, error)
}

// VendorDetection is one detected CNI/CSI vendor.
type VendorDetection struct {
	Vendor  string
	Adapter string
	Source  string // cni or csi
	Kind    string
}

// KubeVendorDiscovery uses read-only metadata informers/client reads
// (DaemonSets, StorageClasses, CRD presence). No write RBAC to those objects.
type KubeVendorDiscovery struct {
	Reader client.Reader
}

// DetectVendors implements VendorDiscovery.
func (d KubeVendorDiscovery) DetectVendors(ctx context.Context) ([]VendorDetection, error) {
	if d.Reader == nil {
		return nil, fmt.Errorf("vendor discovery reader is not configured")
	}
	var out []VendorDetection
	dsList := &appsv1.DaemonSetList{}
	if err := d.Reader.List(ctx, dsList); err != nil {
		return nil, fmt.Errorf("list DaemonSets for vendor detection: %w", err)
	}
	names := map[string]bool{}
	for _, ds := range dsList.Items {
		names[ds.Namespace+"/"+ds.Name] = true
		names[ds.Name] = true
		k8sApp := ""
		if ds.Labels != nil {
			k8sApp = strings.ToLower(ds.Labels["k8s-app"])
		}
		lowerName := strings.ToLower(ds.Name)
		if strings.Contains(k8sApp, "cilium") || strings.Contains(lowerName, "cilium") {
			out = append(out, VendorDetection{Vendor: "cilium", Adapter: "cilium", Source: "cni", Kind: "DaemonSet/" + ds.Name})
		}
		if strings.Contains(lowerName, "calico") || strings.Contains(k8sApp, "calico") {
			out = append(out, VendorDetection{Vendor: "calico", Adapter: "calico", Source: "cni", Kind: "DaemonSet/" + ds.Name})
		}
		if strings.Contains(lowerName, "rook") || strings.Contains(lowerName, "ceph") {
			out = append(out, VendorDetection{Vendor: "rook-ceph", Adapter: "rook-ceph", Source: "csi", Kind: "DaemonSet/" + ds.Name})
		}
		if strings.Contains(lowerName, "portworx") {
			out = append(out, VendorDetection{Vendor: "portworx", Adapter: "other", Source: "csi", Kind: "DaemonSet/" + ds.Name})
		}
	}
	scList := &storagev1.StorageClassList{}
	if err := d.Reader.List(ctx, scList); err == nil {
		for _, sc := range scList.Items {
			prov := strings.ToLower(sc.Provisioner)
			switch {
			case strings.Contains(prov, "ceph") || strings.Contains(prov, "rbd") || strings.Contains(prov, "rook"):
				out = append(out, VendorDetection{Vendor: "rook-ceph", Adapter: "rook-ceph", Source: "csi", Kind: "StorageClass/" + sc.Name})
			case strings.Contains(prov, "pxd") || strings.Contains(prov, "portworx"):
				out = append(out, VendorDetection{Vendor: "portworx", Adapter: "other", Source: "csi", Kind: "StorageClass/" + sc.Name})
			case strings.Contains(prov, "cilium"):
				out = append(out, VendorDetection{Vendor: "cilium", Adapter: "cilium", Source: "cni", Kind: "StorageClass/" + sc.Name})
			}
		}
	}
	// Deduplicate by vendor/adapter.
	seen := map[string]bool{}
	deduped := out[:0]
	for _, v := range out {
		key := v.Vendor + "/" + v.Adapter + "/" + v.Source
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, v)
	}
	return deduped, nil
}

// SupportedVendors maps vendors with a U13 adapter implementation.
var SupportedVendors = map[string]bool{
	"cilium": true, "tetragon": true, "calico": true, "rook-ceph": true,
}

// CNIIngestionBoundary consumes Contract 23 and Contract 20 messages, validates
// and attributes them, isolates per-adapter failures, tracks idempotency and
// reports AdapterStatus (C10-A1).
type CNIIngestionBoundary struct {
	Resolver    *AttributionResolver
	Tracker     *AdapterStatusTracker
	DLQ         *DLQ
	Metrics     *Metrics
	Clock       ports.Clock
	Discovery   VendorDiscovery
	Ingested    []TelemetryRecord
	Quarantined []TelemetryRecord
	Profiles    []TelemetryRecord

	mu      sync.Mutex
	seenIDs map[string]struct{}
	order   []string
}

// NewCNIIngestionBoundary builds the ingestion boundary.
func NewCNIIngestionBoundary(resolver *AttributionResolver, tracker *AdapterStatusTracker, dlq *DLQ, metrics *Metrics, discovery VendorDiscovery) *CNIIngestionBoundary {
	return &CNIIngestionBoundary{
		Resolver: resolver, Tracker: tracker, DLQ: dlq, Metrics: metrics,
		Clock: ports.RealClock{}, Discovery: discovery, seenIDs: map[string]struct{}{},
	}
}

func (b *CNIIngestionBoundary) duplicate(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.seenIDs[id]; ok {
		return true
	}
	b.seenIDs[id] = struct{}{}
	b.order = append(b.order, id)
	if len(b.order) > 8192 {
		delete(b.seenIDs, b.order[0])
		b.order = b.order[1:]
	}
	return false
}

// IngestCNI parses, validates, attributes and stores one Contract 23 record.
// Malformed messages go to the DLQ and mark only that adapter Failed; other
// adapters continue unaffected.
func (b *CNIIngestionBoundary) IngestCNI(ctx context.Context, raw []byte) (TelemetryRecord, error) {
	if len(raw) == 0 || len(raw) > MaxMessageBytes {
		if b.DLQ != nil {
			b.DLQ.Add(StreamMessage{ID: "oversize"}, "cni", "message empty or oversize")
		}
		return TelemetryRecord{}, fmt.Errorf("cni/csi message is empty or exceeds bounds")
	}
	var rec CNICSIMetricRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		if b.DLQ != nil {
			b.DLQ.Add(StreamMessage{}, "cni", "malformed message json")
		}
		if b.Tracker != nil {
			b.Tracker.Set("other", "cni", "Failed", "malformed message received")
		}
		return TelemetryRecord{}, fmt.Errorf("malformed cni/csi message: %v", observability.Redact(err.Error()))
	}
	adapter := NormalizeAdapterName(rec.Adapter)
	if err := ValidateCNICSIMetricRecord(&rec); err != nil {
		if b.DLQ != nil {
			b.DLQ.Add(StreamMessage{ID: rec.MessageID, Topic: TopicCNICSIMetrics}, firstNonEmpty(rec.Source, "cni"), observability.Redact(err.Error()))
		}
		if b.Tracker != nil {
			b.Tracker.Set(adapter, firstNonEmpty(rec.Source, "cni"), "Failed", err.Error())
		}
		if b.Metrics != nil {
			b.Metrics.IncAdapterFailure("cni", firstNonEmpty(rec.Source, "cni"))
		}
		return TelemetryRecord{}, err
	}
	if b.duplicate(rec.MessageID) {
		return TelemetryRecord{TenantID: "", Attributes: map[string]string{"duplicate": "true"}}, nil
	}
	tel := TelemetryRecord{
		Signal: "metrics", ClusterID: rec.ClusterID, Namespace: rec.Namespace,
		TenantID: rec.TenantID, Workload: rec.Workload, Pod: rec.Pod, Node: rec.Node,
		Attributes: map[string]string{
			"metricName": rec.MetricName, "adapter": rec.Adapter, "value": fmt.Sprintf("%g", rec.Value),
		},
	}
	for k, v := range rec.Labels {
		tel.Attributes[k] = v
	}
	if b.Resolver != nil {
		if _, err := b.Resolver.Resolve(ctx, &tel); err != nil {
			if b.DLQ != nil {
				b.DLQ.Add(StreamMessage{ID: rec.MessageID, Topic: TopicCNICSIMetrics}, firstNonEmpty(rec.Source, "cni"), "attribution failed")
			}
			return TelemetryRecord{}, err
		}
	}
	if tel.TenantID == QuarantineTenant {
		b.mu.Lock()
		b.Quarantined = append(b.Quarantined, tel)
		b.mu.Unlock()
	} else {
		b.mu.Lock()
		b.Ingested = append(b.Ingested, tel)
		b.mu.Unlock()
	}
	if b.Tracker != nil {
		b.Tracker.Set(adapter, firstNonEmpty(rec.Source, "cni"), "Healthy", "")
	}
	if b.Metrics != nil {
		b.Metrics.IncCNISeriesIngested(adapter, 1)
	}
	return tel, nil
}

// IngestEbpfProfile parses, validates, attributes and stores one Contract 20
// eBPF profile record. Malformed/unknown-version messages go to DLQ without
// failing the collector pipeline.
func (b *CNIIngestionBoundary) IngestEbpfProfile(ctx context.Context, raw []byte) (TelemetryRecord, error) {
	if len(raw) == 0 || len(raw) > MaxMessageBytes {
		if b.DLQ != nil {
			b.DLQ.Add(StreamMessage{}, "ebpf", "profile empty or oversize")
		}
		return TelemetryRecord{}, fmt.Errorf("ebpf profile message is empty or exceeds bounds")
	}
	var rec EbpfProfileRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		if b.DLQ != nil {
			b.DLQ.Add(StreamMessage{}, "ebpf", "malformed profile json")
		}
		return TelemetryRecord{}, fmt.Errorf("malformed ebpf profile message: %v", observability.Redact(err.Error()))
	}
	if err := ValidateEbpfProfileRecord(&rec); err != nil {
		if b.DLQ != nil {
			b.DLQ.Add(StreamMessage{ID: rec.MessageID, Topic: TopicEbpfProfiles}, "ebpf", observability.Redact(err.Error()))
		}
		return TelemetryRecord{}, err
	}
	if b.duplicate(rec.MessageID) {
		return TelemetryRecord{Attributes: map[string]string{"duplicate": "true"}}, nil
	}
	tel := TelemetryRecord{
		Signal: "profiles", ClusterID: rec.ClusterID, Namespace: rec.Namespace,
		TenantID: rec.TenantID, Workload: rec.Workload, Pod: rec.Pod, Language: rec.Language,
		ProfileData: []byte(rec.ProfileData),
		Attributes:  map[string]string{"service": rec.Service, "language": rec.Language},
	}
	for k, v := range rec.Labels {
		tel.Attributes[k] = v
	}
	if b.Resolver != nil {
		if _, err := b.Resolver.Resolve(ctx, &tel); err != nil {
			if b.DLQ != nil {
				b.DLQ.Add(StreamMessage{ID: rec.MessageID, Topic: TopicEbpfProfiles}, "ebpf", "attribution failed")
			}
			return TelemetryRecord{}, err
		}
	}
	if tel.TenantID == QuarantineTenant {
		b.mu.Lock()
		b.Quarantined = append(b.Quarantined, tel)
		b.mu.Unlock()
	} else {
		b.mu.Lock()
		b.Profiles = append(b.Profiles, tel)
		b.mu.Unlock()
	}
	return tel, nil
}

// DetectVendors runs read-only vendor detection and records AdapterStatus:
// supported vendors with adapters are Healthy/Unknown until a feed is seen;
// detected unsupported vendors (for example Portworx) are reported Unsupported
// without failing the stack.
func (b *CNIIngestionBoundary) DetectVendors(ctx context.Context) ([]v1alpha1.AdapterStatus, error) {
	if b.Discovery == nil {
		if b.Tracker != nil {
			b.Tracker.Set("other", "cni", "Unknown", "vendor discovery unavailable")
		}
		return b.trackerAll(), nil
	}
	detections, err := b.Discovery.DetectVendors(ctx)
	if err != nil {
		if b.Tracker != nil {
			b.Tracker.Set("other", "cni", "Unknown", "vendor discovery unavailable")
		}
		return b.trackerAll(), fmt.Errorf("vendor discovery failed: %w", err)
	}
	for _, d := range detections {
		adapter := NormalizeAdapterName(d.Adapter)
		if SupportedVendors[strings.ToLower(d.Vendor)] {
			if b.Tracker != nil {
				if existing, ok := b.Tracker.Get(adapter); !ok || existing.Status == "Unknown" || existing.Status == "Unsupported" {
					b.Tracker.Set(adapter, d.Source, "Unknown", "supported vendor detected; awaiting feed")
				}
			}
			continue
		}
		if b.Tracker != nil {
			b.Tracker.Set(adapter, d.Source, "Unsupported", fmt.Sprintf("detected vendor %s has no adapter; stack unaffected", d.Vendor))
		}
		if b.Metrics != nil {
			b.Metrics.SetCNIAdapterStatus(adapter, "Unsupported")
		}
	}
	return b.trackerAll(), nil
}

func (b *CNIIngestionBoundary) trackerAll() []v1alpha1.AdapterStatus {
	if b.Tracker == nil {
		return nil
	}
	return b.Tracker.All()
}

// Status returns all adapter statuses.
func (b *CNIIngestionBoundary) Status() []v1alpha1.AdapterStatus { return b.trackerAll() }

// ErrNoRecords signals an empty ingestion payload validation scenario.
var ErrNoRecords = errors.New("no records")
