package otel

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Batch backend profiles. oss-default is the offline default (Mimir/Prometheus,
// ClickHouse, S3-compatible MinIO) with no cloud-managed service requirement.
const (
	BatchBackendOSSDefault    = "oss-default"
	BatchDefaultMaxConcurrent = 2
	BatchDefaultMaxAttempts   = 3
	BatchDefaultBackoff       = 30 * time.Second
)

var (
	// ErrBackendUnavailable indicates a transient backend/network failure.
	ErrBackendUnavailable = errors.New("batch backend unavailable")
	// ErrInvalidOutputRef indicates an unsupported output reference scheme.
	ErrInvalidOutputRef = errors.New("invalid output reference")
	// ErrBackendCapacity indicates backpressure (max concurrent reached).
	ErrBackendCapacity = errors.New("batch backend at capacity (backpressure)")
)

// BatchResult is the backend query result.
type BatchResult struct {
	Rows     []map[string]interface{}
	RowCount int
	Summary  string
}

// OutputWrite is the derived batch output.
type OutputWrite struct {
	Ref    string
	Bytes  int
	Format string
}

// BatchBackend is the pluggable query/derived-output port. Swapping the backend
// changes configuration/adapter selection only; APIs stay unchanged.
type BatchBackend interface {
	Name() string
	Query(ctx context.Context, query string) (BatchResult, error)
	Write(ctx context.Context, outputRef string, result BatchResult) (OutputWrite, error)
	Healthy(ctx context.Context) error
	RetentionParams() map[string]string
}

// BatchBackendConfig configures a concrete backend adapter.
type BatchBackendConfig struct {
	Backend     string
	Endpoint    string            // base endpoint (in-cluster)
	OutputRef   string            // default output scheme/prefix
	Credentials map[string]string // resolved credential values (never logged)
	CAFile      string
	CAPEM       []byte // in-memory CA bundle from Secret/ConfigMap
	TLSConfig   *tls.Config
	HTTPClient  *http.Client
	// DialContext optionally overrides the transport dialer (tests route an
	// in-cluster endpoint to a loopback TLS test server).
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
	Now         func() time.Time
}

func validateInClusterEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("batch backend endpoint %q is invalid", raw)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("batch backend endpoint must be http or https")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return nil, fmt.Errorf("batch backend endpoint must be an in-cluster service, not loopback")
	}
	if !strings.HasSuffix(host, ".svc.cluster.local") && !strings.HasSuffix(host, ".svc") &&
		!strings.HasSuffix(host, ".svc.cluster.local.") && !strings.Contains(host, ".svc") {
		// Permit short in-cluster service names only when they do not look like
		// public FQDNs (containing a dot).
		if strings.Contains(host, ".") {
			return nil, fmt.Errorf("batch backend endpoint must be in-cluster (.svc or service name), not %q", host)
		}
	}
	return u, nil
}

// ValidateOutputRef accepts only in-cluster/backend/bucket schemes.
func ValidateOutputRef(ref string) error {
	if strings.TrimSpace(ref) == "" {
		return fmt.Errorf("%w: outputRef is required", ErrInvalidOutputRef)
	}
	i := strings.Index(ref, "://")
	if i <= 0 {
		return fmt.Errorf("%w: outputRef must include a scheme", ErrInvalidOutputRef)
	}
	scheme := strings.ToLower(ref[:i])
	switch scheme {
	case "s3", "oss", "minio", "clickhouse", "mimir", "prometheus", "prom":
	default:
		return fmt.Errorf("%w: scheme %q is not an allowed in-cluster backend output", ErrInvalidOutputRef, scheme)
	}
	rest := ref[i+3:]
	if strings.Contains(rest, "..") || strings.ContainsAny(rest, "\r\n`$") {
		return fmt.Errorf("%w: outputRef contains forbidden characters", ErrInvalidOutputRef)
	}
	return nil
}

// HTTPBatchBackend is a generic in-cluster HTTP backend adapter used for the
// oss-default profile (Prometheus/Mimir query API, ClickHouse HTTP query,
// S3-compatible object write). It performs no shell execution and is air-gap
// usable.
type HTTPBatchBackend struct {
	cfg    BatchBackendConfig
	client *http.Client
	name   string
}

// NewHTTPBatchBackend builds an in-cluster HTTP batch backend.
func NewHTTPBatchBackend(name string, cfg BatchBackendConfig) (*HTTPBatchBackend, error) {
	if name == "" {
		name = BatchBackendOSSDefault
	}
	switch name {
	case BatchBackendOSSDefault, "mimir", "prometheus", "clickhouse", "s3", "minio":
	default:
		return nil, fmt.Errorf("unsupported batch backend %q", name)
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, fmt.Errorf("batch backend %q requires an endpoint", name)
	}
	if _, err := validateInClusterEndpoint(cfg.Endpoint); err != nil {
		return nil, err
	}
	client := cfg.HTTPClient
	if client == nil {
		tlsCfg := cfg.TLSConfig
		if tlsCfg == nil {
			tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
			ca := cfg.CAPEM
			if len(ca) == 0 && cfg.CAFile != "" {
				var err error
				ca, err = readFileBytes(cfg.CAFile)
				if err != nil {
					return nil, fmt.Errorf("read batch backend CA: %w", err)
				}
			}
			if len(ca) > 0 {
				pool := x509.NewCertPool()
				if !pool.AppendCertsFromPEM(ca) {
					return nil, fmt.Errorf("batch backend CA bundle is invalid")
				}
				tlsCfg.RootCAs = pool
			}
		}
		tr := &http.Transport{TLSClientConfig: tlsCfg}
		if cfg.DialContext != nil {
			tr.DialContext = cfg.DialContext
		}
		client = &http.Client{Timeout: 10 * time.Second, Transport: tr}
	}
	return &HTTPBatchBackend{cfg: cfg, client: client, name: name}, nil
}

// Name implements BatchBackend.
func (b *HTTPBatchBackend) Name() string { return b.name }

// Query implements BatchBackend by POSTing the bounded query JSON to the
// backend query endpoint.
func (b *HTTPBatchBackend) Query(ctx context.Context, query string) (BatchResult, error) {
	if _, err := ParseQuery(query); err != nil {
		return BatchResult{}, err
	}
	body, _ := json.Marshal(map[string]interface{}{"query": query, "backend": b.name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(b.cfg.Endpoint, "/")+"/api/v1/query", bytes.NewReader(body))
	if err != nil {
		return BatchResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := b.cfg.Credentials["token"]; tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return BatchResult{}, fmt.Errorf("%w: %v", ErrBackendUnavailable, observability.Redact(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return BatchResult{}, fmt.Errorf("%w: backend returned status %d", ErrBackendUnavailable, resp.StatusCode)
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return BatchResult{}, fmt.Errorf("batch query rejected with status %d", resp.StatusCode)
	}
	var out struct {
		Rows  []map[string]interface{} `json:"rows"`
		Count int                      `json:"rowCount"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			// Non-JSON 2xx response is treated as a summary-only result.
			out.Count = 0
		}
	}
	if out.Count == 0 && len(out.Rows) > 0 {
		out.Count = len(out.Rows)
	}
	return BatchResult{Rows: out.Rows, RowCount: out.Count}, nil
}

// Write implements BatchBackend by PUTting the derived output JSON.
func (b *HTTPBatchBackend) Write(ctx context.Context, outputRef string, result BatchResult) (OutputWrite, error) {
	ref := outputRef
	if strings.TrimSpace(ref) == "" {
		ref = b.cfg.OutputRef
	}
	if ref == "" {
		ref = "s3://batch-output/" + b.name
	}
	if err := ValidateOutputRef(ref); err != nil {
		return OutputWrite{}, err
	}
	payload, err := json.Marshal(map[string]interface{}{
		"outputRef": ref, "rowCount": result.RowCount, "rows": result.Rows,
	})
	if err != nil {
		return OutputWrite{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, strings.TrimRight(b.cfg.Endpoint, "/")+"/api/v1/output", bytes.NewReader(payload))
	if err != nil {
		return OutputWrite{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Output-Ref", ref)
	if tok := b.cfg.Credentials["token"]; tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return OutputWrite{}, fmt.Errorf("%w: output write failed: %v", ErrBackendUnavailable, observability.Redact(err.Error()))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return OutputWrite{}, fmt.Errorf("%w: output write returned status %d", ErrBackendUnavailable, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OutputWrite{}, fmt.Errorf("output write rejected with status %d", resp.StatusCode)
	}
	return OutputWrite{Ref: ref, Bytes: len(payload), Format: "json"}, nil
}

// Healthy implements BatchBackend.
func (b *HTTPBatchBackend) Healthy(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(b.cfg.Endpoint, "/")+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBackendUnavailable, observability.Redact(err.Error()))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: health status %d", ErrBackendUnavailable, resp.StatusCode)
	}
	return nil
}

// RetentionParams implements BatchBackend (pipeline retention parameters;
// storage aging is owned by U3, C2-A3 open).
func (b *HTTPBatchBackend) RetentionParams() map[string]string {
	return map[string]string{"handoff": "C2-A3-open-u3-storage-aging", "profile": b.name}
}

// BatchBackendRegistry resolves backend selection by name/config. Default
// profile oss-default is always registered via config.
type BatchBackendRegistry struct {
	mu       sync.RWMutex
	backends map[string]BatchBackend
}

// NewBatchBackendRegistry builds an empty registry.
func NewBatchBackendRegistry() *BatchBackendRegistry {
	return &BatchBackendRegistry{backends: map[string]BatchBackend{}}
}

// Register registers a backend under name.
func (r *BatchBackendRegistry) Register(name string, b BatchBackend) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.backends[name] = b
}

// Get returns the backend for name, falling back to oss-default for empty
// names. Unknown names return an actionable error.
func (r *BatchBackendRegistry) Get(name string) (BatchBackend, error) {
	if strings.TrimSpace(name) == "" {
		name = BatchBackendOSSDefault
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	b, ok := r.backends[name]
	if !ok {
		return nil, fmt.Errorf("batch backend %q is not configured", name)
	}
	return b, nil
}

// OperatorOTelConfigMapName is the operator settings ConfigMap for U4 batch
// backend endpoints/credentials/CA (optional).
const OperatorOTelConfigMapName = "operator-otel-config"

// BatchBackendSettings carries operator settings for batch backend profiles.
type BatchBackendSettings struct {
	Endpoints     map[string]string
	CredentialRef map[string]*v1alpha1.CredentialSecretRef
	CAConfigMaps  map[string]string
}

// LoadBatchBackendSettings reads optional operator settings keys from the
// operator-otel-config ConfigMap (namespace = operator namespace):
// batch.backend.<name>.endpoint, batch.backend.<name>.credentialSecret,
// batch.backend.<name>.credentialKey, batch.backend.<name>.caConfigMap.
func LoadBatchBackendSettings(ctx context.Context, reader client.Reader, namespace string) (*BatchBackendSettings, error) {
	s := &BatchBackendSettings{
		Endpoints: map[string]string{}, CredentialRef: map[string]*v1alpha1.CredentialSecretRef{}, CAConfigMaps: map[string]string{},
	}
	if reader == nil {
		return s, nil
	}
	if namespace == "" {
		namespace = BrokerNamespace
	}
	cm := &corev1.ConfigMap{}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: OperatorOTelConfigMapName}, cm); err != nil {
		if isNotFound(err) {
			return s, nil
		}
		return s, err
	}
	for k, v := range cm.Data {
		parts := strings.Split(k, ".")
		if len(parts) < 4 || parts[0] != "batch" || parts[1] != "backend" {
			continue
		}
		name := parts[2]
		field := strings.Join(parts[3:], ".")
		switch field {
		case "endpoint":
			if strings.TrimSpace(v) != "" {
				s.Endpoints[name] = strings.TrimSpace(v)
			}
		case "credentialSecret":
			ref := s.CredentialRef[name]
			if ref == nil {
				ref = &v1alpha1.CredentialSecretRef{}
				s.CredentialRef[name] = ref
			}
			ref.Name = strings.TrimSpace(v)
		case "credentialKey":
			ref := s.CredentialRef[name]
			if ref == nil {
				ref = &v1alpha1.CredentialSecretRef{}
				s.CredentialRef[name] = ref
			}
			ref.Key = strings.TrimSpace(v)
		case "caConfigMap":
			if strings.TrimSpace(v) != "" {
				s.CAConfigMaps[name] = strings.TrimSpace(v)
			}
		}
	}
	return s, nil
}

// DefaultBatchEndpoint returns the default in-cluster endpoint for an allowed
// backend profile.
func DefaultBatchEndpoint(backend, namespace string) string {
	if namespace == "" {
		namespace = BrokerNamespace
	}
	switch backend {
	case "prometheus":
		return fmt.Sprintf("https://prometheus.%s.svc.cluster.local:8446", namespace)
	case "clickhouse":
		return fmt.Sprintf("https://clickhouse.%s.svc.cluster.local:8443", namespace)
	case "s3", "minio":
		return fmt.Sprintf("https://minio.%s.svc.cluster.local:9000", namespace)
	default: // oss-default, mimir
		return fmt.Sprintf("https://mimir.%s.svc.cluster.local:8446", namespace)
	}
}

// BatchBackendResolver resolves a BatchBackendRef into a configured
// HTTPBatchBackend using per-job endpoint/credentialSecretRef and operator
// settings (CA ConfigMap/secret, credential Secret) with guarded Secret get.
type BatchBackendResolver struct {
	Settings *BatchBackendSettings
	Secrets  SecretValueResolver
	Reader   client.Reader
	// OperatorNamespace holds operator settings and CA ConfigMaps.
	OperatorNamespace string
	DialContext       func(ctx context.Context, network, addr string) (net.Conn, error)
	Metrics           *Metrics
}

// Resolve builds the backend for ref in namespace. Unknown backend names
// return a clear terminal error.
func (r *BatchBackendResolver) Resolve(ctx context.Context, namespace string, ref *v1alpha1.BatchBackendRef) (BatchBackend, error) {
	name := ref.EffectiveBackend()
	switch name {
	case BatchBackendOSSDefault, "mimir", "prometheus", "clickhouse", "s3", "minio":
	default:
		return nil, fmt.Errorf("batch backend %q is not a supported profile (allowed: oss-default, mimir, prometheus, clickhouse, s3, minio)", name)
	}
	if err := ValidateBatchBackendRef(ref, "backend"); err != nil {
		return nil, err
	}
	opNS := BrokerNamespace
	if r != nil && r.OperatorNamespace != "" {
		opNS = r.OperatorNamespace
	}
	settings := &BatchBackendSettings{}
	if r != nil && r.Settings != nil {
		settings = r.Settings
	}
	endpoint := ""
	if ref != nil {
		endpoint = ref.Endpoint
	}
	if endpoint == "" {
		if v := settings.Endpoints[name]; v != "" {
			endpoint = v
		}
	}
	if endpoint == "" {
		endpoint = DefaultBatchEndpoint(name, opNS)
	}
	var credRef *v1alpha1.CredentialSecretRef
	if ref != nil && ref.CredentialSecretRef != nil {
		credRef = ref.CredentialSecretRef
	} else if sref := settings.CredentialRef[name]; sref != nil && sref.Name != "" {
		credRef = sref
	}
	credentials := map[string]string{}
	var caPEM []byte
	if r != nil && r.Secrets != nil && credRef != nil {
		resolvedNS := namespace
		if namespace == "" {
			resolvedNS = opNS
		}
		data, err := r.Secrets.Resolve(ctx, resolvedNS, credRef)
		if err != nil {
			return nil, fmt.Errorf("resolve batch backend credentials: %w", err)
		}
		for k, v := range data {
			if k == "ca.crt" {
				caPEM = append([]byte(nil), v...)
				continue
			}
			credentials[k] = string(v)
		}
	}
	if len(caPEM) == 0 && settings.CAConfigMaps[name] != "" && r != nil && r.Reader != nil {
		cm := &corev1.ConfigMap{}
		if err := r.Reader.Get(ctx, client.ObjectKey{Namespace: opNS, Name: settings.CAConfigMaps[name]}, cm); err != nil {
			return nil, fmt.Errorf("read batch backend CA ConfigMap %q: %s", settings.CAConfigMaps[name], observability.Redact(err.Error()))
		}
		if ca := cm.Data["ca.crt"]; ca != "" {
			caPEM = []byte(ca)
		}
	}
	cfg := BatchBackendConfig{
		Backend: name, Endpoint: endpoint, Credentials: credentials, CAPEM: caPEM,
		OutputRef: fmt.Sprintf("s3://batch-output/%s", name),
	}
	if r != nil {
		cfg.DialContext = r.DialContext
	}
	// TLS CA verification: when the endpoint is https without CA configured,
	// system roots are used (in-cluster private CA should be configured).
	return NewHTTPBatchBackend(name, cfg)
}

// SM-4 state constants.
const (
	BatchStatePending   = "Pending"
	BatchStateRunning   = "Running"
	BatchStateSucceeded = "Succeeded"
	BatchStateFailed    = "Failed"
	BatchStateRetrying  = "Retrying"
)

// NextBatchState implements the SM-4 state machine transition table.
func NextBatchState(current, event string) string {
	switch event {
	case "created", "schedule":
		return BatchStatePending
	case "start":
		if current == BatchStatePending || current == BatchStateRetrying {
			return BatchStateRunning
		}
	case "succeed":
		if current == BatchStateRunning || current == BatchStateRetrying {
			return BatchStateSucceeded
		}
	case "transient_failure":
		if current == BatchStateRunning {
			return BatchStateRetrying
		}
	case "retries_exhausted", "invalid":
		return BatchStateFailed
	case "retry":
		if current == BatchStateRetrying {
			return BatchStateRunning
		}
	}
	if current == "" {
		return BatchStatePending
	}
	return current
}

// BatchJobRunner executes a validated BatchJob through a BatchBackend with
// per-backend concurrency backpressure, rate limiting, retries and idempotent
// output writes keyed by jobId/runId.
type BatchJobRunner struct {
	Registry    *BatchBackendRegistry
	Resolver    *BatchBackendResolver
	Clock       ports.Clock
	Metrics     *Metrics
	DLQ         *DLQ
	MaxAttempts int
	Backoff     time.Duration

	mu         sync.Mutex
	semaphores map[string]chan struct{}
	rateWindow map[string][]time.Time
	idempotent map[string]OutputWrite
}

// NewBatchJobRunner builds the runner with default retry/backoff settings.
func NewBatchJobRunner(reg *BatchBackendRegistry, clock ports.Clock, metrics *Metrics, dlq *DLQ) *BatchJobRunner {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &BatchJobRunner{
		Registry: reg, Clock: clock, Metrics: metrics, DLQ: dlq,
		MaxAttempts: BatchDefaultMaxAttempts, Backoff: BatchDefaultBackoff,
		semaphores: map[string]chan struct{}{}, rateWindow: map[string][]time.Time{},
		idempotent: map[string]OutputWrite{},
	}
}

func (r *BatchJobRunner) backendSemaphore(backend string, max int) chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if max < 1 {
		max = BatchDefaultMaxConcurrent
	}
	if ch, ok := r.semaphores[backend]; ok {
		return ch
	}
	ch := make(chan struct{}, max)
	r.semaphores[backend] = ch
	return ch
}

func (r *BatchJobRunner) allowRate(backend string, perMinute int, now time.Time) bool {
	if perMinute < 1 {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff := now.Add(-time.Minute)
	window := r.rateWindow[backend]
	kept := window[:0]
	for _, t := range window {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= perMinute {
		r.rateWindow[backend] = kept
		return false
	}
	r.rateWindow[backend] = append(kept, now)
	return true
}

// ExecutionResult reports one job execution outcome.
type ExecutionResult struct {
	JobID     string
	RunID     string
	State     string
	Attempts  int
	OutputRef string
	Error     string
}

// ExecuteJob runs job through the selected registered backend by name.
func (r *BatchJobRunner) ExecuteJob(ctx context.Context, jobID, runID, backendName string, query string, maxConcurrent, rateLimit int, outputRef string) (ExecutionResult, error) {
	backendName = firstNonEmpty(backendName, BatchBackendOSSDefault)
	var backend BatchBackend
	if r.Registry != nil {
		if b, err := r.Registry.Get(backendName); err == nil {
			backend = b
		}
	}
	return r.executeJob(ctx, jobID, runID, backendName, backend, query, maxConcurrent, rateLimit, outputRef)
}

// ExecuteJobWithRef resolves the per-job backend profile (endpoint,
// credentialSecretRef, CA) through the resolver and executes the job. Swapping
// the backend/config changes only resolution; APIs stay unchanged.
func (r *BatchJobRunner) ExecuteJobWithRef(ctx context.Context, jobID, runID, namespace string, ref *v1alpha1.BatchBackendRef, query string, maxConcurrent, rateLimit int, outputRef string) (ExecutionResult, error) {
	backendName := ref.EffectiveBackend()
	var backend BatchBackend
	if r.Resolver != nil {
		b, err := r.Resolver.Resolve(ctx, namespace, ref)
		if err != nil {
			res := ExecutionResult{JobID: jobID, RunID: runID, State: BatchStateFailed, Error: observability.Redact(err.Error())}
			if r.Metrics != nil {
				r.Metrics.IncBatchJobState(BatchStateFailed)
			}
			return res, nil
		}
		backend = b
	} else if r.Registry != nil {
		b, err := r.Registry.Get(backendName)
		if err != nil {
			res := ExecutionResult{JobID: jobID, RunID: runID, State: BatchStateFailed, Error: observability.Redact(err.Error())}
			if r.Metrics != nil {
				r.Metrics.IncBatchJobState(BatchStateFailed)
			}
			return res, nil
		}
		backend = b
	}
	return r.executeJob(ctx, jobID, runID, backendName, backend, query, maxConcurrent, rateLimit, outputRef)
}

func (r *BatchJobRunner) executeJob(ctx context.Context, jobID, runID, backendName string, backend BatchBackend, query string, maxConcurrent, rateLimit int, outputRef string) (ExecutionResult, error) {
	res := ExecutionResult{JobID: jobID, RunID: runID}
	key := jobID + "/" + runID
	r.mu.Lock()
	if out, ok := r.idempotent[key]; ok {
		r.mu.Unlock()
		res.State = BatchStateSucceeded
		res.OutputRef = out.Ref
		return res, nil
	}
	r.mu.Unlock()

	if _, err := ParseQuery(query); err != nil {
		res.State = BatchStateFailed
		res.Error = observability.Redact(err.Error())
		if r.Metrics != nil {
			r.Metrics.IncBatchJobState(BatchStateFailed)
		}
		return res, nil
	}
	backendName = firstNonEmpty(backendName, BatchBackendOSSDefault)
	if backend == nil {
		res.State = BatchStateFailed
		res.Error = fmt.Sprintf("batch backend %q is not configured", backendName)
		if r.Metrics != nil {
			r.Metrics.IncBatchJobState(BatchStateFailed)
		}
		return res, nil
	}
	now := r.Clock.Now()
	if !r.allowRate(backendName, rateLimit, now) {
		res.State = BatchStateRetrying
		res.Error = "rate limit backpressure"
		return res, ErrBackendCapacity
	}
	sem := r.backendSemaphore(backendName, maxConcurrent)
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		res.State = BatchStateRetrying
		res.Error = "concurrent query backpressure"
		return res, ErrBackendCapacity
	}

	attempts := r.MaxAttempts
	if attempts < 1 {
		attempts = 1
	}
	start := r.Clock.Now()
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		res.Attempts = attempt
		if err := ctx.Err(); err != nil {
			lastErr = err
			break
		}
		result, qerr := backend.Query(ctx, query)
		if qerr == nil {
			out, werr := backend.Write(ctx, outputRef, result)
			if werr == nil {
				res.State = BatchStateSucceeded
				res.OutputRef = out.Ref
				r.mu.Lock()
				r.idempotent[key] = out
				r.mu.Unlock()
				if r.Metrics != nil {
					r.Metrics.IncBatchJobState(BatchStateSucceeded)
					r.Metrics.ObserveBatchJobDuration(backendName, r.Clock.Now().Sub(start).Seconds())
				}
				return res, nil
			}
			lastErr = werr
		} else {
			lastErr = qerr
		}
		// Terminal (non-transient) errors do not retry.
		if !errors.Is(lastErr, ErrBackendUnavailable) && !errors.Is(lastErr, ErrInvalidOutputRef) {
			break
		}
	}
	if lastErr != nil && errors.Is(lastErr, ErrInvalidOutputRef) {
		res.State = BatchStateFailed
		res.Error = observability.Redact(lastErr.Error())
		if r.Metrics != nil {
			r.Metrics.IncBatchJobState(BatchStateFailed)
		}
		return res, nil
	}
	if lastErr != nil {
		res.State = BatchStateFailed
		res.Error = observability.Redact(lastErr.Error())
		if r.DLQ != nil {
			r.DLQ.Add(StreamMessage{ID: key, Topic: "batch.jobs"}, "batch", res.Error)
		}
		if r.Metrics != nil {
			r.Metrics.IncBatchJobState(BatchStateFailed)
			r.Metrics.ObserveBatchJobDuration(backendName, r.Clock.Now().Sub(start).Seconds())
		}
		return res, nil
	}
	res.State = BatchStateRetrying
	return res, lastErr
}
