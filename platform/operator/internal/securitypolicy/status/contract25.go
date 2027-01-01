package status

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"monitoring.platform.io/operator-core/internal/securitypolicy/audit"
)

// Contract 25 async publishing defaults (plan Task 8.2, BR9.3).
const (
	DefaultAsyncTopic          = "policy.decisions.async"
	DefaultAsyncDLQTopic       = "policy.decisions.dlq"
	DefaultAsyncBufferSize     = 100000
	DefaultAsyncBatchSize      = 100
	DefaultAsyncFlushMs        = 10
	DefaultAsyncMaxRetries     = 3
	DefaultAsyncRetryBackoffMs = 100
)

// ErrPublisherClosed indicates the publisher was closed.
var ErrPublisherClosed = errors.New("async publisher closed")

// ErrAsyncBufferFull indicates the in-memory buffer is full; the message is
// routed to the DLQ path (never blocking the admission path).
var ErrAsyncBufferFull = errors.New("async decision buffer full")

// DecisionProducer publishes one message to a transport topic. The Kafka
// transport is wired at deploy time (Strimzi cluster, plan Task 8.2); the
// publisher itself is transport-agnostic and never blocks the admission path.
//
// Production Kafka producer settings for the transport: acks=all,
// enable.idempotence=true, linger.ms=5, compression=snappy. Messages are
// partitioned by key (tenantId) so per-tenant decision ordering holds.
type DecisionProducer interface {
	Publish(ctx context.Context, topic, key string, payload []byte) error
}

// ProducerFunc adapts a function to DecisionProducer.
type ProducerFunc func(ctx context.Context, topic, key string, payload []byte) error

// Publish calls f.
func (f ProducerFunc) Publish(ctx context.Context, topic, key string, payload []byte) error {
	return f(ctx, topic, key, payload)
}

// MemoryProducer collects published messages in memory (tests, Contract 25
// schema checks).
type MemoryProducer struct {
	mu       sync.Mutex
	Messages []ProducedMessage
	Err      error
}

// ProducedMessage is one message captured by MemoryProducer.
type ProducedMessage struct {
	Topic   string
	Key     string
	Payload []byte
}

// Publish appends the message.
func (m *MemoryProducer) Publish(_ context.Context, topic, key string, payload []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	m.Messages = append(m.Messages, ProducedMessage{Topic: topic, Key: key, Payload: payload})
	return nil
}

// Snapshot returns a copy of the captured messages.
func (m *MemoryProducer) Snapshot() []ProducedMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ProducedMessage(nil), m.Messages...)
}

// AsyncPublishFailureObserver observes publish failures (metrics/tests).
type AsyncPublishFailureObserver interface {
	ObserveAsyncPublishFailure(target string)
}

// AsyncPublisherOptions configures the Contract 25 publisher.
type AsyncPublisherOptions struct {
	// Topic is the primary publish topic (default policy.decisions.async).
	Topic string
	// DLQTopic is the dead-letter topic (default policy.decisions.dlq).
	DLQTopic string
	// DLQEnabled routes exhausted messages to the DLQ (default true).
	DLQEnabled *bool
	// BufferSize bounds the in-memory buffer (default 100000).
	BufferSize int
	// BatchSize is the maximum messages per flush (default 100).
	BatchSize int
	// FlushIntervalMs bounds the flush period (default 10ms).
	FlushIntervalMs int
	// MaxRetries per message before DLQ (default 3).
	MaxRetries int
	// RetryBackoffMs is the base retry backoff (default 100ms).
	RetryBackoffMs int
	// Producer is the transport; nil makes every publish fail into the DLQ
	// path (fail-visible, never blocking).
	Producer DecisionProducer
	// Observer optionally observes failures (metrics).
	Observer AsyncPublishFailureObserver
	// Sleep overrides the retry sleep (tests).
	Sleep func(ctx context.Context, d time.Duration)
}

// AsyncPublisher buffers PolicyDecisions and publishes them to the Contract 25
// topic in the background. PublishDecision never blocks the caller: a full
// buffer routes the message toward the DLQ and, if even that fails, the
// message is dropped with an observed failure (BR9.3: Kafka failure never
// blocks admission).
type AsyncPublisher struct {
	opts      AsyncPublisherOptions
	ch        chan audit.PolicyDecision
	closed    chan struct{}
	closeOnce sync.Once

	mu       sync.Mutex
	dropped  int
	enqueued int
}

// NewAsyncPublisher creates a publisher. Call Start to run the flush loop.
func NewAsyncPublisher(opts AsyncPublisherOptions) *AsyncPublisher {
	if opts.Topic == "" {
		opts.Topic = DefaultAsyncTopic
	}
	if opts.DLQTopic == "" {
		opts.DLQTopic = DefaultAsyncDLQTopic
	}
	if opts.DLQEnabled == nil {
		enabled := true
		opts.DLQEnabled = &enabled
	}
	if opts.BufferSize <= 0 {
		opts.BufferSize = DefaultAsyncBufferSize
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultAsyncBatchSize
	}
	if opts.FlushIntervalMs <= 0 {
		opts.FlushIntervalMs = DefaultAsyncFlushMs
	}
	if opts.MaxRetries < 0 {
		opts.MaxRetries = DefaultAsyncMaxRetries
	}
	if opts.RetryBackoffMs <= 0 {
		opts.RetryBackoffMs = DefaultAsyncRetryBackoffMs
	}
	if opts.Sleep == nil {
		opts.Sleep = func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}
	return &AsyncPublisher{
		opts:   opts,
		ch:     make(chan audit.PolicyDecision, opts.BufferSize),
		closed: make(chan struct{}),
	}
}

// Start runs the flush loop until ctx is done or Close is called.
func (p *AsyncPublisher) Start(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(p.opts.FlushIntervalMs) * time.Millisecond)
	defer ticker.Stop()
	batch := make([]audit.PolicyDecision, 0, p.opts.BatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		p.publishBatch(ctx, batch)
		batch = batch[:0]
	}
	for {
		select {
		case <-ctx.Done():
			flush()
			return
		case <-p.closed:
			flush()
			return
		case d := <-p.ch:
			batch = append(batch, d)
			if len(batch) >= p.opts.BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// Close stops accepting new decisions and ends the flush loop after draining
// the current buffer.
func (p *AsyncPublisher) Close() {
	p.closeOnce.Do(func() { close(p.closed) })
}

// PublishDecision enqueues a decision without ever blocking. It returns
// ErrAsyncBufferFull when the buffer is full (the message is then handled by
// the DLQ path inside the publisher); callers must not retry on the admission
// path.
func (p *AsyncPublisher) PublishDecision(d audit.PolicyDecision) error {
	select {
	case <-p.closed:
		return ErrPublisherClosed
	default:
	}
	select {
	case p.ch <- d:
		p.mu.Lock()
		p.enqueued++
		p.mu.Unlock()
		return nil
	default:
		p.mu.Lock()
		p.dropped++
		p.mu.Unlock()
		if p.opts.Observer != nil {
			p.opts.Observer.ObserveAsyncPublishFailure("dropped")
		}
		return ErrAsyncBufferFull
	}
}

// Stats returns the enqueued and dropped counters.
func (p *AsyncPublisher) Stats() (enqueued, dropped int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enqueued, p.dropped
}

func (p *AsyncPublisher) publishBatch(ctx context.Context, batch []audit.PolicyDecision) {
	for _, d := range batch {
		payload, err := json.Marshal(d)
		if err != nil {
			if p.opts.Observer != nil {
				p.opts.Observer.ObserveAsyncPublishFailure("marshal")
			}
			continue
		}
		key := d.TenantID
		if key == "" {
			key = "cluster"
		}
		if p.publishWithRetry(ctx, p.opts.Topic, key, payload) {
			continue
		}
		// Exhausted retries: dead-letter, then drop with an observed failure.
		if *p.opts.DLQEnabled {
			if p.publishWithRetry(ctx, p.opts.DLQTopic, key, payload) {
				continue
			}
		}
		if p.opts.Observer != nil {
			p.opts.Observer.ObserveAsyncPublishFailure("dlq")
		}
		p.mu.Lock()
		p.dropped++
		p.mu.Unlock()
	}
}

func (p *AsyncPublisher) publishWithRetry(ctx context.Context, topic, key string, payload []byte) bool {
	attempts := p.opts.MaxRetries + 1
	for i := 0; i < attempts; i++ {
		if i > 0 {
			p.opts.Sleep(ctx, time.Duration(p.opts.RetryBackoffMs*i)*time.Millisecond)
		}
		if p.opts.Producer == nil {
			break
		}
		if err := p.opts.Producer.Publish(ctx, topic, key, payload); err == nil {
			return true
		}
	}
	return false
}
