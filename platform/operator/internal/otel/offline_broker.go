package otel

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Offline broker framed-JSON protocol (operator-core --mode=offline-broker).
// Every frame is an 8-digit decimal byte length followed by a JSON document.
// This is the documented wire protocol of the in-cluster monitoring-kafka
// offline broker; it is not the Apache Kafka binary protocol.
const (
	BrokerProtocolVersion = "operator-core-offline-broker-framed-json-v1"
	maxBrokerFrameBytes   = 16 << 20
	defaultBrokerMaxTopic = 10000
	brokerFetchDefaultMax = 100
	brokerFetchHardMax    = 1000
	brokerRequestTimeout  = 5 * time.Second
)

type brokerRequest struct {
	Op      string `json:"op,omitempty"`
	Topic   string `json:"topic,omitempty"`
	Key     string `json:"key,omitempty"`
	Payload string `json:"payload,omitempty"` // base64-encoded bytes
	Offset  int64  `json:"offset,omitempty"`
	Max     int    `json:"max,omitempty"`
}

type brokerMessage struct {
	Offset  int64  `json:"offset"`
	Key     string `json:"key,omitempty"`
	Payload string `json:"payload"` // base64-encoded bytes
}

type brokerResponse struct {
	OK         bool            `json:"ok"`
	Error      string          `json:"error,omitempty"`
	Offset     int64           `json:"offset,omitempty"`
	Messages   []brokerMessage `json:"messages,omitempty"`
	NextOffset int64           `json:"nextOffset,omitempty"`
}

func writeFramedFrame(w io.Writer, v interface{}) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > maxBrokerFrameBytes {
		return fmt.Errorf("broker frame exceeds %d bytes", maxBrokerFrameBytes)
	}
	header := fmt.Sprintf("%08d", len(raw))
	if _, err := w.Write([]byte(header)); err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

func readFramedFrame(r io.Reader, out interface{}) error {
	header := make([]byte, 8)
	if _, err := io.ReadFull(r, header); err != nil {
		return err
	}
	size, err := strconv.Atoi(string(header))
	if err != nil || size < 0 || size > maxBrokerFrameBytes {
		return fmt.Errorf("invalid broker frame length %q", string(header))
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(r, raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// dialFramedBroker connects to the offline broker with TLS and sends one
// framed request, returning the decoded response.
func dialFramedBroker(ctx context.Context, broker string, tlsCfg *tls.Config, req brokerRequest, timeout time.Duration) (brokerResponse, error) {
	if strings.TrimSpace(broker) == "" {
		return brokerResponse{}, fmt.Errorf("%w: broker endpoint is required", ErrAdapterUnavailable)
	}
	if tlsCfg == nil {
		return brokerResponse{}, fmt.Errorf("%w: broker TLS config is required", ErrAdapterUnavailable)
	}
	if timeout <= 0 {
		timeout = brokerRequestTimeout
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := &tls.Dialer{Config: tlsCfg, NetDialer: &net.Dialer{}}
	conn, err := dialer.DialContext(dctx, "tcp", broker)
	if err != nil {
		return brokerResponse{}, fmt.Errorf("%w: broker dial failed: %v", ErrAdapterUnavailable, observability.Redact(err.Error()))
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := writeFramedFrame(conn, req); err != nil {
		return brokerResponse{}, fmt.Errorf("%w: broker write failed: %v", ErrAdapterUnavailable, observability.Redact(err.Error()))
	}
	var resp brokerResponse
	if err := readFramedFrame(conn, &resp); err != nil {
		return brokerResponse{}, fmt.Errorf("%w: broker response failed: %v", ErrAdapterUnavailable, observability.Redact(err.Error()))
	}
	if !resp.OK {
		return resp, fmt.Errorf("%w: broker rejected request: %s", ErrAdapterUnavailable, observability.Redact(resp.Error))
	}
	return resp, nil
}

// OfflineBrokerConfig configures the in-cluster offline broker runnable.
type OfflineBrokerConfig struct {
	Addr                string
	TLSConfig           *tls.Config
	DataDir             string
	MaxMessagesPerTopic int
	Clock               ports.Clock
	Metrics             *Metrics
	Log                 interface {
		Info(string, ...interface{})
		Error(error, string, ...interface{})
	}
}

// OfflineBroker is the framed-JSON TLS broker runnable hosted in the
// operator-core image (`--mode=offline-broker`) and deployed as the
// monitoring-kafka StatefulSet. It persists produced records under DataDir when
// configured and serves bounded produce/fetch requests over mTLS.
type OfflineBroker struct {
	cfg OfflineBrokerConfig

	mu          sync.Mutex
	topics      map[string][]brokerMessage
	nextOffsets map[string]int64
	logFile     *os.File
	listener    net.Listener
	addr        string
	ready       chan struct{}
	readyOnce   sync.Once
	closed      bool
}

// NewOfflineBroker constructs the broker; Start binds and serves.
func NewOfflineBroker(cfg OfflineBrokerConfig) *OfflineBroker {
	if cfg.Addr == "" {
		cfg.Addr = ":9092"
	}
	if cfg.MaxMessagesPerTopic <= 0 {
		cfg.MaxMessagesPerTopic = defaultBrokerMaxTopic
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	return &OfflineBroker{
		cfg:         cfg,
		topics:      map[string][]brokerMessage{},
		nextOffsets: map[string]int64{},
		ready:       make(chan struct{}),
	}
}

// Ready is closed once the listener is bound.
func (b *OfflineBroker) Ready() <-chan struct{} { return b.ready }

// Addr returns the bound listener address (usable after Ready is closed).
func (b *OfflineBroker) Addr() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.addr
}

func (b *OfflineBroker) loadPersisted() error {
	if b.cfg.DataDir == "" {
		return nil
	}
	if err := os.MkdirAll(b.cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("create broker data dir: %w", err)
	}
	path := filepath.Join(b.cfg.DataDir, "broker.log")
	f, err := os.Open(path)
	if err == nil {
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 1024*1024), maxBrokerFrameBytes)
		for scanner.Scan() {
			var rec struct {
				Topic   string `json:"topic"`
				Key     string `json:"key"`
				Payload string `json:"payload"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil || rec.Topic == "" {
				continue
			}
			if _, err := b.produceLocked(rec.Topic, rec.Key, rec.Payload, false); err != nil {
				continue
			}
		}
		_ = f.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("open broker log: %w", err)
	}
	logFile, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open broker log for append: %w", err)
	}
	b.logFile = logFile
	return nil
}

// Start binds the TLS listener and serves until ctx is cancelled.
func (b *OfflineBroker) Start(ctx context.Context) error {
	if err := b.loadPersisted(); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", b.cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen offline broker on %s: %w", b.cfg.Addr, err)
	}
	if b.cfg.TLSConfig != nil {
		ln = tls.NewListener(ln, b.cfg.TLSConfig)
	}
	b.mu.Lock()
	b.listener = ln
	b.addr = ln.Addr().String()
	b.mu.Unlock()
	b.readyOnce.Do(func() { close(b.ready) })
	if b.cfg.Log != nil {
		b.cfg.Log.Info("offline broker listening", "addr", b.Addr(), "protocol", BrokerProtocolVersion)
	}
	go func() {
		<-ctx.Done()
		_ = b.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			b.mu.Lock()
			closed := b.closed
			b.mu.Unlock()
			if closed || ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return fmt.Errorf("offline broker accept: %w", err)
		}
		go b.handleConn(conn)
	}
}

// Close stops the broker and closes the persisted log.
func (b *OfflineBroker) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	var err error
	if b.listener != nil {
		err = b.listener.Close()
	}
	if b.logFile != nil {
		if cerr := b.logFile.Close(); err == nil {
			err = cerr
		}
	}
	return err
}

func (b *OfflineBroker) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	var req brokerRequest
	if err := readFramedFrame(conn, &req); err != nil {
		_ = writeFramedFrame(conn, brokerResponse{OK: false, Error: "malformed request frame"})
		return
	}
	resp := b.handleRequest(req)
	if err := writeFramedFrame(conn, resp); err != nil && b.cfg.Log != nil {
		b.cfg.Log.Error(err, "offline broker response write failed")
	}
}

func (b *OfflineBroker) handleRequest(req brokerRequest) brokerResponse {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if op == "" {
		op = "produce"
	}
	switch op {
	case "health":
		return brokerResponse{OK: true}
	case "produce":
		if strings.TrimSpace(req.Topic) == "" {
			return brokerResponse{OK: false, Error: "topic is required"}
		}
		raw, err := base64.StdEncoding.DecodeString(req.Payload)
		if err != nil {
			return brokerResponse{OK: false, Error: "payload must be base64"}
		}
		if len(raw) > MaxMessageBytes {
			return brokerResponse{OK: false, Error: "payload exceeds maximum message size"}
		}
		offset, err := b.produce(req.Topic, req.Key, req.Payload)
		if err != nil {
			return brokerResponse{OK: false, Error: observability.Redact(err.Error())}
		}
		if b.cfg.Metrics != nil {
			b.cfg.Metrics.SetBufferUsage("broker", b.topicLen(req.Topic), b.cfg.MaxMessagesPerTopic)
		}
		return brokerResponse{OK: true, Offset: offset}
	case "fetch":
		if strings.TrimSpace(req.Topic) == "" {
			return brokerResponse{OK: false, Error: "topic is required"}
		}
		msgs, next := b.fetch(req.Topic, req.Offset, req.Max)
		return brokerResponse{OK: true, Messages: msgs, NextOffset: next}
	default:
		return brokerResponse{OK: false, Error: "unsupported op"}
	}
}

func (b *OfflineBroker) produce(topic, key, payloadBase64 string) (int64, error) {
	raw, err := base64.StdEncoding.DecodeString(payloadBase64)
	if err != nil {
		return 0, fmt.Errorf("decode payload: %w", err)
	}
	if len(raw) > MaxMessageBytes {
		return 0, fmt.Errorf("payload exceeds maximum message size")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.produceLocked(topic, key, payloadBase64, true)
}

func (b *OfflineBroker) produceLocked(topic, key, payloadBase64 string, persist bool) (int64, error) {
	offset := b.nextOffsets[topic]
	msg := brokerMessage{Offset: offset, Key: key, Payload: payloadBase64}
	msgs := append(b.topics[topic], msg)
	if len(msgs) > b.cfg.MaxMessagesPerTopic {
		msgs = msgs[len(msgs)-b.cfg.MaxMessagesPerTopic:]
	}
	b.topics[topic] = msgs
	b.nextOffsets[topic] = offset + 1
	if persist && b.logFile != nil {
		line, _ := json.Marshal(map[string]string{"topic": topic, "key": key, "payload": payloadBase64})
		_, _ = b.logFile.Write(append(line, '\n'))
		_ = b.logFile.Sync()
	}
	return offset, nil
}

func (b *OfflineBroker) topicLen(topic string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.topics[topic])
}

func (b *OfflineBroker) fetch(topic string, offset int64, max int) ([]brokerMessage, int64) {
	if max <= 0 {
		max = brokerFetchDefaultMax
	}
	if max > brokerFetchHardMax {
		max = brokerFetchHardMax
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []brokerMessage
	msgs := b.topics[topic]
	for _, m := range msgs {
		if m.Offset < offset {
			continue
		}
		if len(out) >= max {
			break
		}
		out = append(out, m)
	}
	next := offset
	if len(out) > 0 {
		next = out[len(out)-1].Offset + 1
	} else if next < 0 {
		next = 0
	}
	return out, next
}

// ConsumerMessage is one message fetched from a contract topic.
type ConsumerMessage struct {
	Offset  int64
	Key     string
	Payload []byte
}

// TopicConsumer consumes records from a contract topic starting at an offset.
type TopicConsumer interface {
	Fetch(ctx context.Context, topic string, offset int64, max int) ([]ConsumerMessage, int64, error)
}

// FramedBrokerConsumer implements TopicConsumer over the offline broker TLS
// framed protocol. TLSConfig is resolved per fetch so a rotated client
// certificate is picked up without restarting the manager.
type FramedBrokerConsumer struct {
	Broker    string
	TLSConfig func(ctx context.Context) (*tls.Config, error)
	Timeout   time.Duration
}

// Fetch implements TopicConsumer.
func (c *FramedBrokerConsumer) Fetch(ctx context.Context, topic string, offset int64, max int) ([]ConsumerMessage, int64, error) {
	if c == nil || c.TLSConfig == nil {
		return nil, offset, fmt.Errorf("%w: consumer TLS config provider is not configured", ErrAdapterUnavailable)
	}
	tlsCfg, err := c.TLSConfig(ctx)
	if err != nil {
		return nil, offset, err
	}
	resp, err := dialFramedBroker(ctx, c.Broker, tlsCfg, brokerRequest{Op: "fetch", Topic: topic, Offset: offset, Max: max}, c.Timeout)
	if err != nil {
		return nil, offset, err
	}
	out := make([]ConsumerMessage, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		payload, derr := base64.StdEncoding.DecodeString(m.Payload)
		if derr != nil {
			continue
		}
		out = append(out, ConsumerMessage{Offset: m.Offset, Key: m.Key, Payload: payload})
	}
	return out, resp.NextOffset, nil
}
