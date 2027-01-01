package otel

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Contract channel topics.
const (
	TopicTelemetrySummaries = "telemetry.summaries"
	TopicEbpfProfiles       = "ebpf.profiles"
	TopicCostMetrics        = "cost.metrics"
	TopicCNICSIMetrics      = "cni.csi.metrics"
)

// StreamMessage is one message for a streaming adapter.
type StreamMessage struct {
	ID        string            `json:"id"`
	Topic     string            `json:"topic"`
	Key       string            `json:"key,omitempty"`
	Payload   []byte            `json:"payload"`
	Headers   map[string]string `json:"headers,omitempty"`
	Timestamp time.Time         `json:"timestamp"`
	Attempt   int               `json:"attempt,omitempty"`
}

// StreamingAdapter is the pluggable transport port. Implementations include
// the offline default buffer, Kafka (in-cluster broker) and a Kinesis-compatible
// HTTP endpoint. OTLP receiver endpoints/API stay identical across switches.
type StreamingAdapter interface {
	Name() string
	Type() string
	Send(ctx context.Context, msgs []StreamMessage) error
	Healthy() bool
	Close() error
}

var (
	// ErrBufferFull signals bounded-buffer backpressure.
	ErrBufferFull = errors.New("adapter buffer full; applying backpressure")
	// ErrAdapterUnavailable signals the transport is unreachable.
	ErrAdapterUnavailable = errors.New("streaming adapter unavailable")
)

// SecretValueResolver resolves same-namespace credential Secret data without
// list/watch (direct get only). Values are never logged or written to status.
type SecretValueResolver interface {
	Resolve(ctx context.Context, namespace string, ref *v1alpha1.CredentialSecretRef) (map[string][]byte, error)
}

// KubeSecretResolver reads Secrets with the direct (uncached) client: RBAC
// grants get/create/update only, no list/watch.
type KubeSecretResolver struct {
	Client client.Client
}

// Resolve implements SecretValueResolver.
func (r KubeSecretResolver) Resolve(ctx context.Context, namespace string, ref *v1alpha1.CredentialSecretRef) (map[string][]byte, error) {
	if ref == nil {
		return nil, nil
	}
	if r.Client == nil {
		return nil, fmt.Errorf("secret resolver is not configured")
	}
	if err := v1alpha1.ValidateCredentialSecretRef("credentialSecretRef", ref); err != nil {
		return nil, err
	}
	sec := &corev1.Secret{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, sec); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("credential Secret %q not found", ref.Name)
		}
		return nil, fmt.Errorf("read credential Secret %q: %v", ref.Name, observability.Redact(err.Error()))
	}
	out := map[string][]byte{}
	if ref.Key != "" {
		v, ok := sec.Data[ref.Key]
		if !ok {
			return nil, fmt.Errorf("credential Secret %q has no key %q", ref.Name, ref.Key)
		}
		out[ref.Key] = append([]byte(nil), v...)
		return out, nil
	}
	for k, v := range sec.Data {
		out[k] = append([]byte(nil), v...)
	}
	return out, nil
}

// BoundedBuffer is a bounded in-memory FIFO used by the offline adapter and
// adapter manager for retry/backpressure. It never grows unbounded.
type BoundedBuffer struct {
	mu       sync.Mutex
	capacity int
	items    []StreamMessage
	bytes    int
	maxBytes int
	metrics  *Metrics
	queue    string
}

// NewBoundedBuffer builds a buffer bounded by message count and total bytes.
func NewBoundedBuffer(capacity int, metrics *Metrics, queue string) *BoundedBuffer {
	if capacity <= 0 {
		capacity = 1024
	}
	return &BoundedBuffer{
		capacity: capacity,
		maxBytes: 32 << 20, // 32 MiB bound
		metrics:  metrics,
		queue:    queue,
	}
}

// Push appends messages, returning ErrBufferFull if any would exceed bounds
// (no partial push and no silent drop).
func (b *BoundedBuffer) Push(msgs ...StreamMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	added := 0
	for _, m := range msgs {
		added += len(m.Payload)
	}
	if len(b.items)+len(msgs) > b.capacity || b.bytes+added > b.maxBytes {
		if b.metrics != nil {
			b.metrics.SetBufferUsage(b.queue, len(b.items), b.capacity)
		}
		return ErrBufferFull
	}
	cp := make([]StreamMessage, 0, len(msgs))
	for _, m := range msgs {
		mc := m
		mc.Payload = append([]byte(nil), m.Payload...)
		if m.Headers != nil {
			mc.Headers = map[string]string{}
			for k, v := range m.Headers {
				mc.Headers[k] = v
			}
		}
		cp = append(cp, mc)
	}
	b.items = append(b.items, cp...)
	b.bytes += added
	if b.metrics != nil {
		b.metrics.SetBufferUsage(b.queue, len(b.items), b.capacity)
	}
	return nil
}

// Pop removes and returns up to n oldest messages.
func (b *BoundedBuffer) Pop(n int) []StreamMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n <= 0 || len(b.items) == 0 {
		return nil
	}
	if n > len(b.items) {
		n = len(b.items)
	}
	out := append([]StreamMessage(nil), b.items[:n]...)
	b.items = append([]StreamMessage(nil), b.items[n:]...)
	for _, m := range out {
		b.bytes -= len(m.Payload)
	}
	if b.bytes < 0 {
		b.bytes = 0
	}
	if b.metrics != nil {
		b.metrics.SetBufferUsage(b.queue, len(b.items), b.capacity)
	}
	return out
}

// Len returns the number of buffered messages.
func (b *BoundedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.items)
}

// DLQEntry is a redacted dead-letter metadata entry (no raw payload).
type DLQEntry struct {
	MessageID string    `json:"messageId"`
	Topic     string    `json:"topic"`
	Source    string    `json:"source"`
	Reason    string    `json:"reason"`
	Timestamp time.Time `json:"timestamp"`
	Bytes     int       `json:"bytes"`
}

// DLQ is a bounded dead-letter list storing only redacted metadata (payload
// access stays controlled; no secret/PII is retained).
type DLQ struct {
	mu       sync.Mutex
	capacity int
	entries  []DLQEntry
	metrics  *Metrics
}

// NewDLQ builds a bounded DLQ.
func NewDLQ(capacity int, metrics *Metrics) *DLQ {
	if capacity <= 0 {
		capacity = 256
	}
	return &DLQ{capacity: capacity, metrics: metrics}
}

// Add records a redacted DLQ entry.
func (d *DLQ) Add(msg StreamMessage, source, reason string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.entries) >= d.capacity {
		d.entries = d.entries[1:]
	}
	d.entries = append(d.entries, DLQEntry{
		MessageID: msg.ID, Topic: msg.Topic, Source: source,
		Reason: observability.Redact(reason), Timestamp: time.Now().UTC(), Bytes: len(msg.Payload),
	})
	if d.metrics != nil {
		d.metrics.IncDLQ(source)
	}
}

// Entries returns a copy of the current DLQ entries.
func (d *DLQ) Entries() []DLQEntry {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]DLQEntry(nil), d.entries...)
}

// OfflineBufferAdapter is the default offline streaming adapter. It performs
// no external call and keeps messages in a bounded durable-style local buffer.
type OfflineBufferAdapter struct {
	mu      sync.Mutex
	buffer  *BoundedBuffer
	healthy bool
}

// NewOfflineBufferAdapter builds the none/offline adapter.
func NewOfflineBufferAdapter(capacity int, metrics *Metrics) *OfflineBufferAdapter {
	return &OfflineBufferAdapter{buffer: NewBoundedBuffer(capacity, metrics, "gateway"), healthy: true}
}

// Name implements StreamingAdapter.
func (a *OfflineBufferAdapter) Name() string { return "offline" }

// Type implements StreamingAdapter.
func (a *OfflineBufferAdapter) Type() string { return "none" }

// Send implements StreamingAdapter by buffering locally.
func (a *OfflineBufferAdapter) Send(_ context.Context, msgs []StreamMessage) error {
	if err := a.buffer.Push(msgs...); err != nil {
		return err
	}
	return nil
}

// Healthy implements StreamingAdapter.
func (a *OfflineBufferAdapter) Healthy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.healthy
}

// Close implements StreamingAdapter.
func (a *OfflineBufferAdapter) Close() error { return nil }

// Drain removes and returns buffered messages (tests and offline flush).
func (a *OfflineBufferAdapter) Drain() []StreamMessage {
	return a.buffer.Pop(a.buffer.Len())
}

// KafkaTransport is the minimal producer port for the Kafka adapter so tests
// can inject a stub and the offline broker needs no third-party SDK.
type KafkaTransport interface {
	Publish(ctx context.Context, broker, topic, key string, payload []byte) error
}

// TLSTransport talks the documented offline broker framed-JSON-over-TLS
// protocol (`--mode=offline-broker` in the operator-core image) with mTLS.
type TLSTransport struct {
	TLSConfig *tls.Config
	Timeout   time.Duration
}

// Publish implements KafkaTransport over the offline broker framed protocol
// with TLS/mTLS identity from client certificates.
func (t *TLSTransport) Publish(ctx context.Context, broker, topic, key string, payload []byte) error {
	if t == nil || t.TLSConfig == nil {
		return fmt.Errorf("%w: Kafka TLS config is not configured", ErrAdapterUnavailable)
	}
	if _, _, err := splitHostPortLoose(broker); err != nil {
		return err
	}
	req := brokerRequest{
		Op:      "produce",
		Topic:   topic,
		Key:     key,
		Payload: base64.StdEncoding.EncodeToString(payload),
	}
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = brokerRequestTimeout
	}
	if _, err := dialFramedBroker(ctx, broker, t.TLSConfig, req, timeout); err != nil {
		return err
	}
	return nil
}

func splitHostPortLoose(v string) (string, string, error) {
	if !strings.Contains(v, ":") {
		return "", "", fmt.Errorf("broker %q must be host:port", v)
	}
	i := strings.LastIndex(v, ":")
	if i == 0 || i == len(v)-1 {
		return "", "", fmt.Errorf("broker %q must be host:port", v)
	}
	return v[:i], v[i+1:], nil
}

// KafkaAdapterConfig configures the Kafka adapter.
type KafkaAdapterConfig struct {
	Broker         string
	Topic          string
	ClientCertFile string
	ClientKeyFile  string
	CAFile         string
	ServerName     string
	Principal      string
	Transport      KafkaTransport
	Resolver       SecretValueResolver
	Namespace      string
	CredentialRef  *v1alpha1.CredentialSecretRef
	Clock          ports.Clock
	Metrics        *Metrics
}

// KafkaAdapter publishes to the in-cluster Kafka-compatible broker over mTLS.
type KafkaAdapter struct {
	cfg       KafkaAdapterConfig
	transport KafkaTransport
	mu        sync.Mutex
	healthy   bool
	lastErr   error
}

// NewKafkaAdapter validates broker/TLS/mTLS configuration: the broker dial
// name is kafka:9092 or the FQDN, supported by certificate SANs. No SASL
// password is accepted; client identity is mTLS.
func NewKafkaAdapter(cfg KafkaAdapterConfig) (*KafkaAdapter, error) {
	if strings.TrimSpace(cfg.Broker) == "" {
		return nil, fmt.Errorf("kafka broker is required")
	}
	host, _, err := splitHostPortLoose(cfg.Broker)
	if err != nil {
		return nil, err
	}
	// Accept only known cluster broker names; reject arbitrary external hosts
	// in the offline default profile unless explicitly configured via endpoint.
	switch host {
	case "kafka", "kafka.monitoring-system", "kafka.monitoring-system.svc", "kafka.monitoring-system.svc.cluster.local",
		"kafka.svc", "kafka.svc.cluster.local":
	default:
		if !strings.HasSuffix(host, ".svc.cluster.local") && !strings.HasSuffix(host, ".svc") {
			return nil, fmt.Errorf("kafka broker %q must be the in-cluster monitoring-kafka service", cfg.Broker)
		}
	}
	if strings.TrimSpace(cfg.Topic) == "" {
		cfg.Topic = TopicTelemetrySummaries
	}
	if strings.TrimSpace(cfg.Principal) == "" {
		return nil, fmt.Errorf("kafka principal is required for ACL mapping")
	}
	tr := cfg.Transport
	if tr == nil {
		tlsCfg, err := buildKafkaTLSConfig(cfg)
		if err != nil {
			return nil, err
		}
		tr = &TLSTransport{TLSConfig: tlsCfg}
	}
	return &KafkaAdapter{cfg: cfg, transport: tr, healthy: true}, nil
}

func buildKafkaTLSConfig(cfg KafkaAdapterConfig) (*tls.Config, error) {
	if cfg.CAFile == "" && cfg.Resolver == nil {
		return nil, fmt.Errorf("kafka TLS CA is required (no plaintext broker access)")
	}
	if cfg.ClientCertFile == "" && cfg.Resolver == nil {
		return nil, fmt.Errorf("kafka mTLS client certificate is required")
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.ServerName != "" {
		tlsCfg.ServerName = cfg.ServerName
	}
	if cfg.Resolver != nil {
		if cfg.CredentialRef != nil {
			data, err := cfg.Resolver.Resolve(context.Background(), cfg.Namespace, cfg.CredentialRef)
			if err != nil {
				return nil, err
			}
			cert, err := tls.X509KeyPair(data["tls.crt"], data["tls.key"])
			if err != nil {
				return nil, fmt.Errorf("kafka client certificate is invalid")
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
			if ca, ok := data["ca.crt"]; ok {
				pool := x509.NewCertPool()
				if !pool.AppendCertsFromPEM(ca) {
					return nil, fmt.Errorf("kafka CA bundle is invalid")
				}
				tlsCfg.RootCAs = pool
			} else {
				return nil, fmt.Errorf("kafka CA bundle is required")
			}
			return tlsCfg, nil
		}
	}
	cert, err := tls.LoadX509KeyPair(cfg.ClientCertFile, cfg.ClientKeyFile)
	if err != nil {
		return nil, fmt.Errorf("load kafka client certificate: %w", err)
	}
	tlsCfg.Certificates = []tls.Certificate{cert}
	if cfg.CAFile != "" {
		ca, err := readFileBytes(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read kafka CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(ca) {
			return nil, fmt.Errorf("kafka CA bundle is invalid")
		}
		tlsCfg.RootCAs = pool
	}
	return tlsCfg, nil
}

// readFileBytes reads a certificate file.
var readFileBytes = os.ReadFile

// kafkaTLSConfigFromSecretData builds the mTLS client config from Secret data
// (tls.crt/tls.key/ca.crt). Values are never logged.
func kafkaTLSConfigFromSecretData(data map[string][]byte, serverName string) (*tls.Config, error) {
	cert, err := tls.X509KeyPair(data["tls.crt"], data["tls.key"])
	if err != nil {
		return nil, fmt.Errorf("kafka client certificate is invalid")
	}
	ca, ok := data["ca.crt"]
	if !ok || len(ca) == 0 {
		return nil, fmt.Errorf("kafka CA bundle is required")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("kafka CA bundle is invalid")
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   serverName,
	}, nil
}

// resolveKafkaClientTLS resolves the namespace-local broker client cert Secret
// through the direct (get-only, no list/watch) resolver.
func resolveKafkaClientTLS(ctx context.Context, resolver SecretValueResolver, namespace string, ref *v1alpha1.CredentialSecretRef, serverName string) (*tls.Config, error) {
	if resolver == nil {
		return nil, fmt.Errorf("kafka client TLS resolver is not configured")
	}
	if ref == nil {
		ref = &v1alpha1.CredentialSecretRef{Name: BrokerClientSecret}
	}
	data, err := resolver.Resolve(ctx, namespace, ref)
	if err != nil {
		return nil, err
	}
	return kafkaTLSConfigFromSecretData(data, serverName)
}

// Name implements StreamingAdapter.
func (a *KafkaAdapter) Name() string { return "kafka" }

// Type implements StreamingAdapter.
func (a *KafkaAdapter) Type() string { return "kafka" }

// Send implements StreamingAdapter.
func (a *KafkaAdapter) Send(ctx context.Context, msgs []StreamMessage) error {
	for _, m := range msgs {
		topic := m.Topic
		if topic == "" {
			topic = a.cfg.Topic
		}
		if err := a.transport.Publish(ctx, a.cfg.Broker, topic, m.Key, m.Payload); err != nil {
			a.mu.Lock()
			a.healthy = false
			a.lastErr = err
			a.mu.Unlock()
			if a.cfg.Metrics != nil {
				a.cfg.Metrics.IncAdapterFailure("kafka", "streaming")
				a.cfg.Metrics.SetStreamingAdapterHealthy("kafka", false)
			}
			return err
		}
	}
	a.mu.Lock()
	a.healthy = true
	a.lastErr = nil
	a.mu.Unlock()
	if a.cfg.Metrics != nil {
		a.cfg.Metrics.SetStreamingAdapterHealthy("kafka", true)
	}
	return nil
}

// Healthy implements StreamingAdapter.
func (a *KafkaAdapter) Healthy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.healthy
}

// Close implements StreamingAdapter.
func (a *KafkaAdapter) Close() error { return nil }

// KinesisAdapterConfig configures the Kinesis-compatible adapter. It targets a
// compatible HTTPS endpoint and signs requests with stdlib AWS Signature
// Version 4 (no AWS SDK and no required cloud call in the default profile).
type KinesisAdapterConfig struct {
	Endpoint      string
	Stream        string
	Region        string
	Namespace     string
	CredentialRef *v1alpha1.CredentialSecretRef
	Resolver      SecretValueResolver
	HTTPClient    *http.Client
	Clock         ports.Clock
	Metrics       *Metrics
}

// KinesisAdapter implements StreamingAdapter over a Kinesis-compatible
// PutRecords HTTPS API.
type KinesisAdapter struct {
	cfg     KinesisAdapterConfig
	mu      sync.Mutex
	healthy bool
	creds   map[string][]byte
}

// NewKinesisAdapter validates configuration. Credentials are optional for the
// offline compatible endpoint; when a SecretRef is declared it is resolved on
// send and never logged.
func NewKinesisAdapter(cfg KinesisAdapterConfig) (*KinesisAdapter, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, fmt.Errorf("kinesis-compatible endpoint is required")
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("kinesis-compatible endpoint is invalid")
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("kinesis-compatible endpoint must use https")
	}
	if cfg.Stream == "" {
		cfg.Stream = TopicTelemetrySummaries
	}
	if cfg.Region == "" {
		cfg.Region = "local"
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 5 * time.Second}
	}
	return &KinesisAdapter{cfg: cfg, healthy: true}, nil
}

// Name implements StreamingAdapter.
func (a *KinesisAdapter) Name() string { return "kinesis" }

// Type implements StreamingAdapter.
func (a *KinesisAdapter) Type() string { return "kinesis" }

// Send implements StreamingAdapter by posting a PutRecords-compatible JSON
// body with an HMAC-SHA256 signature header when credentials are configured.
func (a *KinesisAdapter) Send(ctx context.Context, msgs []StreamMessage) error {
	records := make([]map[string]interface{}, 0, len(msgs))
	for _, m := range msgs {
		records = append(records, map[string]interface{}{
			"Data":                    base64.StdEncoding.EncodeToString(m.Payload),
			"PartitionKey":            firstNonEmpty(m.Key, m.ID, "default"),
			"ExplicitHashKey":         "",
			"ExplicitHashKeyOptional": nil,
		})
	}
	body, err := json.Marshal(map[string]interface{}{
		"StreamName": a.cfg.Stream,
		"Records":    records,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "Kinesis_20131202.PutRecords")
	if a.cfg.CredentialRef != nil && a.cfg.Resolver != nil {
		data, err := a.cfg.Resolver.Resolve(ctx, a.cfg.Namespace, a.cfg.CredentialRef)
		if err != nil {
			a.markUnhealthy()
			return err
		}
		a.mu.Lock()
		a.creds = data
		a.mu.Unlock()
		accessKey := string(data["accessKeyId"])
		secretKey := string(data["secretAccessKey"])
		if (accessKey == "") != (secretKey == "") {
			a.markUnhealthy()
			return fmt.Errorf("kinesis-compatible credentials require both accessKeyId and secretAccessKey")
		}
		if accessKey != "" {
			now := time.Now().UTC()
			if a.cfg.Clock != nil {
				now = a.cfg.Clock.Now().UTC()
			}
			signAWSV4(req, body, accessKey, secretKey, string(data["sessionToken"]), a.cfg.Region, "kinesis", now)
		}
	}
	resp, err := a.cfg.HTTPClient.Do(req)
	if err != nil {
		a.markUnhealthy()
		return fmt.Errorf("%w: kinesis-compatible endpoint unreachable: %v", ErrAdapterUnavailable, observability.Redact(err.Error()))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		a.markUnhealthy()
		return fmt.Errorf("%w: kinesis-compatible endpoint returned status %d", ErrAdapterUnavailable, resp.StatusCode)
	}
	a.mu.Lock()
	a.healthy = true
	a.mu.Unlock()
	if a.cfg.Metrics != nil {
		a.cfg.Metrics.SetStreamingAdapterHealthy("kinesis", true)
	}
	return nil
}

func (a *KinesisAdapter) markUnhealthy() {
	a.mu.Lock()
	a.healthy = false
	a.mu.Unlock()
	if a.cfg.Metrics != nil {
		a.cfg.Metrics.IncAdapterFailure("kinesis", "streaming")
		a.cfg.Metrics.SetStreamingAdapterHealthy("kinesis", false)
	}
}

// Healthy implements StreamingAdapter.
func (a *KinesisAdapter) Healthy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.healthy
}

// Close implements StreamingAdapter.
func (a *KinesisAdapter) Close() error { return nil }

// signAWSV4 signs req with AWS Signature Version 4 using stdlib HMAC-SHA256.
// It sets X-Amz-Date, X-Amz-Content-Sha256, optional X-Amz-Security-Token and
// the Authorization header using the canonical request/string-to-sign chain.
func signAWSV4(req *http.Request, body []byte, accessKey, secretKey, sessionToken, region, service string, now time.Time) {
	if region == "" {
		region = "local"
	}
	if service == "" {
		service = "kinesis"
	}
	amzDate := now.UTC().Format("20060102T150405Z")
	date := now.UTC().Format("20060102")
	payloadHash := sha256Hex(body)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", sessionToken)
	}
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	type hv struct{ name, value string }
	headers := []hv{
		{"content-type", req.Header.Get("Content-Type")},
		{"host", host},
		{"x-amz-content-sha256", payloadHash},
		{"x-amz-date", amzDate},
		{"x-amz-target", req.Header.Get("X-Amz-Target")},
	}
	if sessionToken != "" {
		headers = append(headers, hv{"x-amz-security-token", sessionToken})
	}
	sort.Slice(headers, func(i, j int) bool { return headers[i].name < headers[j].name })
	var canonicalHeaders strings.Builder
	names := make([]string, 0, len(headers))
	for _, h := range headers {
		names = append(names, h.name)
		canonicalHeaders.WriteString(h.name)
		canonicalHeaders.WriteString(":")
		canonicalHeaders.WriteString(strings.TrimSpace(h.value))
		canonicalHeaders.WriteString("\n")
	}
	signedHeaders := strings.Join(names, ";")
	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := req.URL.Query().Encode()
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	scope := date + "/" + region + "/" + service + "/aws4_request"
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")
	signingKey := hmacSHA256([]byte("AWS4"+secretKey), []byte(date))
	signingKey = hmacSHA256(signingKey, []byte(region))
	signingKey = hmacSHA256(signingKey, []byte(service))
	signingKey = hmacSHA256(signingKey, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, scope, signedHeaders, signature))
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// AdapterRegistry maps adapter identifiers to constructors and validates
// selection. Switching the adapter leaves the OTLP receiver API unchanged.
type AdapterRegistry struct {
	mu        sync.RWMutex
	adapters  map[string]StreamingAdapter
	factories map[string]func(*v1alpha1.Streaming) (StreamingAdapter, error)
}

// NewAdapterRegistry builds a registry pre-registered with the offline
// default.
func NewAdapterRegistry(offline StreamingAdapter) *AdapterRegistry {
	r := &AdapterRegistry{adapters: map[string]StreamingAdapter{}, factories: map[string]func(*v1alpha1.Streaming) (StreamingAdapter, error){}}
	if offline != nil {
		r.adapters["offline"] = offline
		r.adapters["none"] = offline
	}
	return r
}

// Register registers an adapter under id.
func (r *AdapterRegistry) Register(id string, a StreamingAdapter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adapters[id] = a
}

// RegisterFactory registers a constructor for a backend type.
func (r *AdapterRegistry) RegisterFactory(backendType string, f func(*v1alpha1.Streaming) (StreamingAdapter, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factories[backendType] = f
}

// ForSpec selects the adapter for a Streaming spec: adapterId first, then
// backend, defaulting to the offline adapter for none/empty. A switch changes
// the returned adapter only; receiver API stays identical.
func (r *AdapterRegistry) ForSpec(s *v1alpha1.Streaming) (StreamingAdapter, error) {
	backend := "none"
	adapterID := ""
	if s != nil {
		if s.Backend != "" {
			backend = s.Backend
		}
		adapterID = s.AdapterId
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if adapterID != "" {
		if a, ok := r.adapters[adapterID]; ok {
			return a, nil
		}
	}
	if backend == "none" {
		if a, ok := r.adapters["none"]; ok {
			return a, nil
		}
		return r.adapters["offline"], nil
	}
	if f, ok := r.factories[backend]; ok {
		return f(s)
	}
	if a, ok := r.adapters[backend]; ok {
		return a, nil
	}
	return nil, fmt.Errorf("no streaming adapter registered for backend %q", backend)
}

// AdapterManager wraps a StreamingAdapter with bounded buffering, retry with
// backoff, DLQ and health status reporting. On send failure it buffers data
// and reports Degraded without dropping buffered data; recovery flushes the
// buffer idempotently.
type AdapterManager struct {
	Adapter     StreamingAdapter
	Buffer      *BoundedBuffer
	DLQ         *DLQ
	MaxAttempts int
	Backoff     time.Duration
	Clock       ports.Clock
	Metrics     *Metrics
	Log         interface{ Info(string, ...interface{}) }

	mu       sync.Mutex
	status   v1alpha1.AdapterStatus
	flushing bool
}

// NewAdapterManager builds the reliability wrapper.
func NewAdapterManager(adapter StreamingAdapter, bufferSize int, metrics *Metrics) *AdapterManager {
	m := &AdapterManager{
		Adapter:     adapter,
		Buffer:      NewBoundedBuffer(bufferSize, metrics, "dlq"),
		DLQ:         NewDLQ(256, metrics),
		MaxAttempts: 3,
		Backoff:     time.Second,
		Clock:       ports.RealClock{},
		Metrics:     metrics,
	}
	name, typ := "unknown", "none"
	if adapter != nil {
		name, typ = adapter.Name(), adapter.Type()
	}
	m.status = v1alpha1.AdapterStatus{Name: name, Type: typ, Status: "Healthy"}
	return m
}

func (m *AdapterManager) clock() ports.Clock {
	if m == nil || m.Clock == nil {
		return ports.RealClock{}
	}
	return m.Clock
}

// Status returns the current AdapterStatus (C10-A1).
func (m *AdapterManager) Status() v1alpha1.AdapterStatus {
	if m == nil {
		return v1alpha1.AdapterStatus{Name: "unknown", Status: "Unknown"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.status
	now := m.clock().Now().UTC()
	t := metav1.NewTime(now)
	cp.LastHeartbeat = &t
	return cp
}

// Send delivers messages, buffering on failure with bounded backpressure and
// retrying buffered messages with backoff. When retries are exhausted messages
// go to the DLQ (never silently dropped).
func (m *AdapterManager) Send(ctx context.Context, msgs []StreamMessage) error {
	if m == nil || m.Adapter == nil {
		return fmt.Errorf("%w: adapter not configured", ErrAdapterUnavailable)
	}
	// Try flushing previously buffered messages first (idempotent).
	if m.Buffer.Len() > 0 {
		_ = m.flush(ctx)
	}
	err := m.sendWithRetry(ctx, msgs)
	if err == nil {
		m.setStatus("Healthy", "")
		if m.Metrics != nil {
			m.Metrics.SetStreamingAdapterHealthy(m.Adapter.Type(), true)
		}
		return nil
	}
	// Buffer for retry; if buffer is full apply backpressure (ErrBufferFull).
	if berr := m.Buffer.Push(msgs...); berr != nil {
		m.setStatus("Degraded", "buffer full; backpressure applied")
		if m.Metrics != nil {
			m.Metrics.IncAdapterFailure(m.Adapter.Type(), "streaming")
			m.Metrics.SetBufferUsage("dlq", m.Buffer.Len(), 1)
		}
		return berr
	}
	m.setStatus("Degraded", "adapter unavailable; buffered for retry")
	if m.Metrics != nil {
		m.Metrics.IncAdapterFailure(m.Adapter.Type(), "streaming")
		m.Metrics.SetStreamingAdapterHealthy(m.Adapter.Type(), false)
	}
	return nil
}

func (m *AdapterManager) sendWithRetry(ctx context.Context, msgs []StreamMessage) error {
	attempts := m.MaxAttempts
	if attempts <= 0 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		lastErr = m.Adapter.Send(ctx, msgs)
		if lastErr == nil {
			return nil
		}
		if i < attempts-1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(m.Backoff):
			}
		}
	}
	return lastErr
}

func (m *AdapterManager) flush(ctx context.Context) error {
	m.mu.Lock()
	if m.flushing {
		m.mu.Unlock()
		return nil
	}
	m.flushing = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.flushing = false
		m.mu.Unlock()
	}()
	for m.Buffer.Len() > 0 {
		batch := m.Buffer.Pop(m.Buffer.Len())
		if len(batch) == 0 {
			return nil
		}
		if err := m.sendWithRetry(ctx, batch); err != nil {
			// Put back for next retry; if full, DLQ oldest to avoid spin.
			if perr := m.Buffer.Push(batch...); perr != nil {
				for _, msg := range batch {
					m.DLQ.Add(msg, "streaming", "flush retry exhausted")
				}
			}
			return err
		}
	}
	m.setStatus("Healthy", "")
	if m.Metrics != nil {
		m.Metrics.SetStreamingAdapterHealthy(m.Adapter.Type(), true)
	}
	return nil
}

func (m *AdapterManager) setStatus(status, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.Status = status
	m.status.Message = observability.Redact(message)
}

// Flush attempts to flush buffered messages (used by tests/recovery loops).
func (m *AdapterManager) Flush(ctx context.Context) error { return m.flush(ctx) }

// Name implements StreamingAdapter so the manager can be used as a publisher.
func (m *AdapterManager) Name() string {
	if m == nil || m.Adapter == nil {
		return "unknown"
	}
	return m.Adapter.Name()
}

// Type implements StreamingAdapter.
func (m *AdapterManager) Type() string {
	if m == nil || m.Adapter == nil {
		return "none"
	}
	return m.Adapter.Type()
}

// Healthy implements StreamingAdapter.
func (m *AdapterManager) Healthy() bool {
	if m == nil || m.Adapter == nil {
		return false
	}
	return m.Adapter.Healthy()
}

// Close implements StreamingAdapter.
func (m *AdapterManager) Close() error {
	if m == nil || m.Adapter == nil {
		return nil
	}
	return m.Adapter.Close()
}

// StreamAdapterStatuses returns bounded adapter statuses for the status API.
type StreamAdapterStatuses struct {
	Adapters []*AdapterManager
}

// AdapterStatuses returns current statuses in deterministic order.
func (s StreamAdapterStatuses) AdapterStatuses() []v1alpha1.AdapterStatus {
	out := make([]v1alpha1.AdapterStatus, 0, len(s.Adapters))
	for _, a := range s.Adapters {
		if a != nil {
			out = append(out, a.Status())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
