package observability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"math/big"
	"sync"
	"time"

	"monitoring.platform.io/operator-core/internal/ports"
)

// SpanData is a finished span queued for export.
type SpanData struct {
	Name         string
	TraceID      string
	SpanID       string
	ParentSpanID string
	Start        time.Time
	End          time.Time
	Attributes   map[string]string
	Status       string
}

// SpanExporter ships finished spans. It must honour ctx.
type SpanExporter interface {
	ExportSpans(ctx context.Context, spans []SpanData) error
}

// TracingOptions configures the bounded, non-blocking tracer.
type TracingOptions struct {
	ServiceName    string
	ServiceVersion string
	ClusterID      string
	Environment    string
	SampleRatio    float64
	QueueSize      int
	ExportTimeout  time.Duration
	Clock          ports.Clock
	Metrics        *Metrics
}

// TracerProvider records spans and exports them asynchronously. A full queue
// or exporter failure drops spans and increments metrics; it never blocks the
// reconciliation or admission path (OD-6).
type TracerProvider struct {
	opts      TracingOptions
	exporter  SpanExporter
	queue     chan SpanData
	clock     ports.Clock
	metrics   *Metrics
	mu        sync.Mutex
	closed    bool
	startOnce sync.Once
	done      chan struct{}
	wg        sync.WaitGroup
}

// NewTracerProvider creates a provider. exporter may be nil (spans are
// sampled and dropped without export, which is the local/air-gapped default).
func NewTracerProvider(opts TracingOptions, exporter SpanExporter) *TracerProvider {
	if opts.QueueSize <= 0 {
		opts.QueueSize = 256
	}
	if opts.ExportTimeout <= 0 {
		opts.ExportTimeout = 2 * time.Second
	}
	if opts.Clock == nil {
		opts.Clock = ports.RealClock{}
	}
	if opts.Metrics == nil {
		opts.Metrics = DefaultMetrics()
	}
	if opts.SampleRatio < 0 {
		opts.SampleRatio = 0
	}
	if opts.SampleRatio > 1 || opts.SampleRatio == 0 && opts.ClusterID == "" {
		// Explicit 0 disables sampling; default keeps 0 as "disabled" only when
		// no ratio was set. Callers that want all spans set 1.
		if opts.SampleRatio == 0 {
			opts.SampleRatio = 0
		}
	}
	p := &TracerProvider{
		opts:     opts,
		exporter: exporter,
		queue:    make(chan SpanData, opts.QueueSize),
		clock:    opts.Clock,
		metrics:  opts.Metrics,
		done:     make(chan struct{}),
	}
	return p
}

// Start launches the single background export worker.
func (p *TracerProvider) Start() {
	p.startOnce.Do(func() {
		if p.exporter == nil && p.opts.SampleRatio == 0 {
			return
		}
		p.wg.Add(1)
		go p.worker()
	})
}

func (p *TracerProvider) worker() {
	defer p.wg.Done()
	for span := range p.queue {
		p.exportBatch([]SpanData{span})
	}
	close(p.done)
}

func (p *TracerProvider) exportBatch(batch []SpanData) {
	if p.exporter == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.opts.ExportTimeout)
	defer cancel()
	if err := p.exporter.ExportSpans(ctx, batch); err != nil {
		if p.metrics != nil && p.metrics.ObservabilityExportFailures != nil {
			p.metrics.ObservabilityExportFailures.WithLabelValues("tracing").Inc()
		}
	}
}

// Shutdown drains queued spans until ctx expires.
func (p *TracerProvider) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.queue)
	}
	p.mu.Unlock()
	finished := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Span is an in-flight trace span.
type Span struct {
	provider *TracerProvider
	data     SpanData
	ended    bool
	mu       sync.Mutex
}

type spanContextKey struct{}

// StartSpan starts a span. Parent ids are taken from ctx when present.
func (p *TracerProvider) StartSpan(ctx context.Context, name string, attrs map[string]string) (context.Context, *Span) {
	span := &Span{
		provider: p,
		data: SpanData{
			Name:       name,
			TraceID:    newHexID(16),
			SpanID:     newHexID(8),
			Start:      p.clock.Now(),
			Attributes: map[string]string{},
		},
	}
	span.data.Attributes["service.name"] = p.opts.ServiceName
	if p.opts.ServiceVersion != "" {
		span.data.Attributes["service.version"] = p.opts.ServiceVersion
	}
	if p.opts.ClusterID != "" {
		span.data.Attributes["clusterId"] = p.opts.ClusterID
	}
	if p.opts.Environment != "" {
		span.data.Attributes["deployment.environment"] = p.opts.Environment
	}
	if parent, ok := ctx.Value(spanContextKey{}).(*Span); ok && parent != nil {
		span.data.TraceID = parent.data.TraceID
		span.data.ParentSpanID = parent.data.SpanID
	}
	for k, v := range attrs {
		span.data.Attributes[k] = v
	}
	return context.WithValue(ctx, spanContextKey{}, span), span
}

// SpanFromContext returns the active span when present.
func SpanFromContext(ctx context.Context) *Span {
	s, _ := ctx.Value(spanContextKey{}).(*Span)
	return s
}

// End finishes the span and queues it for non-blocking export.
func (s *Span) End() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	s.mu.Unlock()
	p := s.provider
	if p == nil {
		return
	}
	s.data.End = p.clock.Now()
	if !p.sampled() {
		return
	}
	p.Start()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	select {
	case p.queue <- s.data:
	default:
		// Bounded queue full: drop the span and record the drop.
		if p.metrics != nil && p.metrics.ObservabilityExportFailures != nil {
			p.metrics.ObservabilityExportFailures.WithLabelValues("tracing").Inc()
		}
	}
}

// SetAttributes adds attributes before End.
func (s *Span) SetAttributes(attrs map[string]string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range attrs {
		s.data.Attributes[k] = v
	}
}

// SetStatus sets the span status.
func (s *Span) SetStatus(status string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Status = status
}

// Data returns a copy of the span data (for tests).
func (s *Span) Data() SpanData {
	if s == nil {
		return SpanData{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.data
	cp.Attributes = make(map[string]string, len(s.data.Attributes))
	for k, v := range s.data.Attributes {
		cp.Attributes[k] = v
	}
	return cp
}

func (p *TracerProvider) sampled() bool {
	if p.opts.SampleRatio >= 1 {
		return true
	}
	if p.opts.SampleRatio <= 0 {
		return false
	}
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return false
	}
	return float64(n.Int64())/10000.0 < p.opts.SampleRatio
}

func newHexID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "0000000000000000"
	}
	return hex.EncodeToString(b)
}
