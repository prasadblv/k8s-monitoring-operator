// Package external implements the SPI external adapter clients: the shared
// HTTP/mTLS client with circuit breaker and retry, the CRD-registered generic
// external evaluator and the build-tag-gated OPA Gatekeeper / Kyverno
// adapters (plan Tasks 6.2-6.5).
package external

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// Adapter defaults (plan Task 6.2).
const (
	DefaultCallTimeout     = 5 * time.Second
	DefaultMaxRetries      = 5
	DefaultRetryBackoff    = 100 * time.Millisecond
	DefaultMaxRetryBackoff = 2 * time.Second
	// CircuitBreakerThreshold consecutive failures open the breaker.
	CircuitBreakerThreshold = 5
	// CircuitBreakerOpenTimeout is how long the breaker stays open.
	CircuitBreakerOpenTimeout = 30 * time.Second
	// CircuitBreakerHalfOpenRequests probes allowed while half-open.
	CircuitBreakerHalfOpenRequests = 3
	// MaxBodyBytes bounds adapter response bodies.
	MaxBodyBytes = 4 << 20
)

// ErrAdapterNotCompiled indicates an adapter is not compiled into this
// binary (its build tag was not set).
var ErrAdapterNotCompiled = errors.New("adapter is not compiled into this binary")

// ErrCircuitOpen indicates the adapter circuit breaker is open.
var ErrCircuitOpen = errors.New("adapter circuit breaker open")

// TLSMaterial holds resolved mTLS material for an adapter endpoint. The
// SecurityPolicyEvaluator CRD references CA bundles and client certificate
// Secrets by name; the caller resolves them into PEM bytes before building
// the client. Never log these values.
type TLSMaterial struct {
	CAPEM   []byte
	CertPEM []byte
	KeyPEM  []byte
}

// TLSConfig builds the TLS client config for the material. An empty CA falls
// back to the system pool.
func (t TLSMaterial) TLSConfig() (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(t.CAPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(t.CAPEM) {
			return nil, errors.New("adapter CA bundle is not valid PEM")
		}
		cfg.RootCAs = pool
	}
	if len(t.CertPEM) > 0 && len(t.KeyPEM) > 0 {
		pair, err := tls.X509KeyPair(t.CertPEM, t.KeyPEM)
		if err != nil {
			return nil, fmt.Errorf("adapter client certificate keypair is invalid: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}

// circuitBreaker is a counting breaker: it opens after Threshold consecutive
// failures, then admits HalfOpenRequests probes per OpenTimeout window.
type circuitBreaker struct {
	mu            sync.Mutex
	failures      int
	openedAt      time.Time
	halfOpenInUse int
	threshold     int
	openTimeout   time.Duration
	halfOpenMax   int
	now           func() time.Time
}

func newCircuitBreaker() *circuitBreaker {
	return &circuitBreaker{
		threshold:   CircuitBreakerThreshold,
		openTimeout: CircuitBreakerOpenTimeout,
		halfOpenMax: CircuitBreakerHalfOpenRequests,
		now:         time.Now,
	}
}

// allow reports whether a request may proceed, reserving a half-open probe
// when the breaker is half-open.
func (c *circuitBreaker) allow() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failures < c.threshold {
		return true
	}
	if c.openedAt.IsZero() {
		c.openedAt = c.now()
	}
	if c.now().Sub(c.openedAt) < c.openTimeout {
		return false
	}
	// Half-open window: admit a bounded number of probes.
	if c.halfOpenInUse >= c.halfOpenMax {
		return false
	}
	c.halfOpenInUse++
	return true
}

// recordSuccess closes the breaker.
func (c *circuitBreaker) recordSuccess() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures = 0
	c.openedAt = time.Time{}
	c.halfOpenInUse = 0
}

// recordFailure opens the breaker once the threshold is reached.
func (c *circuitBreaker) recordFailure() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.halfOpenInUse = 0
	c.failures++
	if c.failures >= c.threshold {
		c.openedAt = c.now()
	}
}

// HTTPAdapterClient is the shared HTTP/mTLS client for external adapters with
// a circuit breaker and bounded retry with exponential backoff and jitter.
type HTTPAdapterClient struct {
	http       *http.Client
	breaker    *circuitBreaker
	timeout    time.Duration
	maxRetries int
	backoff    time.Duration
	maxBackoff time.Duration
	jitter     bool
}

// ClientOptions configures HTTPAdapterClient.
type ClientOptions struct {
	TLS        TLSMaterial
	Timeout    time.Duration
	MaxRetries int
	// NoJitter disables backoff jitter (tests).
	NoJitter bool
	// Transport overrides the HTTP transport (tests).
	Transport http.RoundTripper
}

// NewHTTPAdapterClient builds the client. TLS material is required for https
// endpoints; the client enforces TLS 1.2+ and verifies the adapter certificate.
func NewHTTPAdapterClient(opts ClientOptions) (*HTTPAdapterClient, error) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}
	retries := opts.MaxRetries
	if retries < 0 {
		retries = DefaultMaxRetries
	}
	transport := opts.Transport
	if transport == nil {
		tlsCfg, err := opts.TLS.TLSConfig()
		if err != nil {
			return nil, err
		}
		transport = &http.Transport{
			TLSClientConfig:     tlsCfg,
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
		}
	}
	return &HTTPAdapterClient{
		http:       &http.Client{Transport: transport, Timeout: timeout},
		breaker:    newCircuitBreaker(),
		timeout:    timeout,
		maxRetries: retries,
		backoff:    DefaultRetryBackoff,
		maxBackoff: DefaultMaxRetryBackoff,
		jitter:     !opts.NoJitter,
	}, nil
}

// BreakerState exposes breaker state for status/metrics (open, failures).
func (c *HTTPAdapterClient) BreakerState() (open bool, failures int) {
	c.breaker.mu.Lock()
	defer c.breaker.mu.Unlock()
	return c.breaker.failures >= c.breaker.threshold && c.breaker.now().Sub(c.breaker.openedAt) < c.breaker.openTimeout, c.breaker.failures
}

// Do performs one logical adapter call: POST body as JSON to target, decode
// the JSON response into out. It retries transient failures (network errors,
// 429, 5xx) up to MaxRetries with exponential backoff and jitter, and is
// guarded by the circuit breaker. Non-retryable responses and valid payloads
// are returned without retry.
func (c *HTTPAdapterClient) Do(ctx context.Context, target string, body []byte, out interface{}) error {
	if !c.breaker.allow() {
		return fmt.Errorf("%w: target %s", ErrCircuitOpen, target)
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("invalid adapter target %q", target)
	}
	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			delay := c.backoffFor(attempt)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		status, raw, err := c.roundTrip(ctx, target, body)
		if err != nil {
			lastErr = err
			c.breaker.recordFailure()
			continue
		}
		switch {
		case status == http.StatusTooManyRequests || status >= 500:
			lastErr = fmt.Errorf("adapter returned HTTP %d", status)
			c.breaker.recordFailure()
			continue
		case status >= 400:
			c.breaker.recordSuccess()
			return fmt.Errorf("adapter returned HTTP %d: %s", status, truncate(string(raw), 256))
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				c.breaker.recordFailure()
				return fmt.Errorf("decode adapter response: %w", err)
			}
		}
		c.breaker.recordSuccess()
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("adapter call failed")
	}
	return lastErr
}

func (c *HTTPAdapterClient) roundTrip(ctx context.Context, target string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBodyBytes))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

// Health performs GET target and reports health: 200 is healthy, anything
// else (including timeouts) is unhealthy.
func (c *HTTPAdapterClient) Health(ctx context.Context, target string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("adapter health returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (c *HTTPAdapterClient) backoffFor(attempt int) time.Duration {
	d := time.Duration(float64(c.backoff) * math.Pow(2, float64(attempt-1)))
	if d > c.maxBackoff {
		d = c.maxBackoff
	}
	if c.jitter && d > 0 {
		d = time.Duration(rand.Int63n(int64(d)) + int64(d)/2)
	}
	return d
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...[truncated]"
}

// AdapterOptions configures an adapter instance.
type AdapterOptions struct {
	// Name is the evaluator name (SecurityPolicyEvaluator metadata.name).
	Name string
	// Endpoint is the adapter base URL (https).
	Endpoint string
	// TLS is the resolved mTLS material.
	TLS TLSMaterial
	// Config is adapter-specific configuration from the CRD spec.
	Config map[string]string
	// TimeoutSeconds bounds each call (default 5, max 30).
	TimeoutSeconds int32
	// Client optionally shares one HTTP client across adapters (tests/wiring).
	Client *HTTPAdapterClient
}

// callTimeout resolves the per-call timeout.
func (o AdapterOptions) callTimeout() time.Duration {
	if o.TimeoutSeconds > 0 {
		return time.Duration(o.TimeoutSeconds) * time.Second
	}
	return DefaultCallTimeout
}

// EvaluateWireRequest is the Contract 5 PolicyEvaluationRequest wire shape
// sent to external adapters.
type EvaluateWireRequest struct {
	Workload    map[string]interface{} `json:"workload"`
	TenantScope string                 `json:"tenantScope"`
	Image       string                 `json:"image,omitempty"`
	Annotations map[string]string      `json:"annotations,omitempty"`
	PolicyID    string                 `json:"policyId,omitempty"`
	RequestID   string                 `json:"requestId,omitempty"`
}

// EvaluateWireResult is the Contract 5 policy evaluation result wire shape
// returned by external adapters. An empty or invalid decision fails closed
// (DENY).
type EvaluateWireResult struct {
	Decision         string            `json:"decision"`
	Reason           string            `json:"reason"`
	PolicyID         string            `json:"policyId,omitempty"`
	Severity         string            `json:"severity,omitempty"`
	AffectedPackages []string          `json:"affectedPackages,omitempty"`
	EvaluatorName    string            `json:"evaluatorName,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// ToSPI converts the wire result to the SPI result, failing closed on an
// unknown decision.
func (r EvaluateWireResult) ToSPI() spi.EvalResult {
	switch r.Decision {
	case spi.DecisionAllow, spi.DecisionDeny, spi.DecisionWaived:
	default:
		r.Decision = spi.DecisionDeny
		if r.Reason == "" {
			r.Reason = "adapter returned an invalid decision; denied fail closed"
		}
	}
	return spi.EvalResult{
		Decision:         r.Decision,
		Reason:           r.Reason,
		PolicyID:         r.PolicyID,
		Severity:         r.Severity,
		AffectedPackages: r.AffectedPackages,
		EvaluatorName:    r.EvaluatorName,
		Metadata:         r.Metadata,
	}
}

// ExternalEvaluator is the generic CRD-registered external evaluator: it
// POSTs the Contract 5 request to <endpoint>/evaluate and GETs
// <endpoint>/health for health checks (plan Tasks 2.2, 6.1).
type ExternalEvaluator struct {
	name     string
	endpoint string
	client   *HTTPAdapterClient
	kind     string
}

// NewExternalEvaluator builds the generic external evaluator for a
// SecurityPolicyEvaluator CRD.
func NewExternalEvaluator(opts AdapterOptions, client *HTTPAdapterClient) (*ExternalEvaluator, error) {
	if strings.TrimSpace(opts.Name) == "" {
		return nil, errors.New("external evaluator name is required")
	}
	if v1alpha1.IsBuiltinEvaluatorName(opts.Name) {
		return nil, fmt.Errorf("%w: %s", spi.ErrBuiltinOverride, opts.Name)
	}
	u, err := url.Parse(opts.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("external evaluator endpoint %q must be an https URL", opts.Endpoint)
	}
	if client == nil {
		client, err = NewHTTPAdapterClient(ClientOptions{TLS: opts.TLS, Timeout: opts.callTimeout()})
		if err != nil {
			return nil, err
		}
	}
	kind := "Custom"
	return &ExternalEvaluator{name: opts.Name, endpoint: strings.TrimRight(opts.Endpoint, "/"), client: client, kind: kind}, nil
}

// Name returns the evaluator name.
func (e *ExternalEvaluator) Name() string { return e.name }

// Kind returns the policy kind handled (external evaluators serve Custom).
func (e *ExternalEvaluator) Kind() string { return e.kind }

// ValidateConfig accepts adapter-specific configuration keys.
func (e *ExternalEvaluator) ValidateConfig(map[string]string) error { return nil }

// HealthCheck GETs <endpoint>/health (functional spec §8.6).
func (e *ExternalEvaluator) HealthCheck(ctx context.Context) error {
	return e.client.Health(ctx, e.endpoint+"/health")
}

// Evaluate POSTs the Contract 5 request to <endpoint>/evaluate.
func (e *ExternalEvaluator) Evaluate(ctx context.Context, req spi.EvalRequest) (spi.EvalResult, error) {
	body, err := json.Marshal(EvaluateWireRequest{
		Workload:    req.Workload,
		TenantScope: req.TenantScope,
		Image:       req.Image,
		Annotations: req.Annotations,
		PolicyID:    req.PolicyID,
		RequestID:   req.RequestID,
	})
	if err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "encode evaluation request: " + err.Error()}, err
	}
	var wire EvaluateWireResult
	if err := e.client.Do(ctx, e.endpoint+"/evaluate", body, &wire); err != nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "external evaluation failed: " + err.Error(), EvaluatorName: e.name}, err
	}
	res := wire.ToSPI()
	if res.PolicyID == "" {
		res.PolicyID = req.PolicyID
	}
	res.EvaluatorName = e.name
	return res, nil
}
