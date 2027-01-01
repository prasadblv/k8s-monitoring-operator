package monitoring

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Attach probe bounds (PD-2).
const (
	DefaultAttachPerEndpointTimeout = 5 * time.Second
	DefaultAttachTotalTimeout       = 10 * time.Second
)

// AttachValidationRequest is the input to AttachValidator.Validate.
type AttachValidationRequest struct {
	Namespace string
	StackName string
	Spec      v1alpha1.MonitoringStackSpec
}

// ProbeResult is one attach endpoint probe outcome.
type ProbeResult struct {
	Component  string
	Endpoint   string
	Reachable  bool
	StatusCode int
	Reason     string
	Message    string
}

// AttachValidationResult is the terminal outcome applied to stack status.
type AttachValidationResult struct {
	Valid     bool
	Status    string // Connected or Failed
	Reason    string
	Message   string
	Results   []ProbeResult
	CheckedAt time.Time
}

// AttachValidator validates attach-mode endpoints and SecretReference
// credentials with bounded parallel probes. It never logs or returns secret
// values and never deploys a fallback managed stack (BR2.1/BR2.2, SD-3).
type AttachValidator struct {
	Secrets            SecretReader
	HTTPClient         *http.Client
	PerEndpointTimeout time.Duration
	TotalTimeout       time.Duration
	Clock              ports.Clock
	Metrics            *Metrics
}

type attachEndpoint struct {
	component string
	endpoint  string
	key       string
	token     string
}

var attachHealthPaths = map[string]string{
	ComponentGrafana:    "/api/health",
	ComponentPrometheus: "/-/healthy",
	ComponentLoki:       "/ready",
	ComponentTempo:      "/ready",
}

// Validate validates the attach stack endpoints and credentials.
func (v *AttachValidator) Validate(ctx context.Context, req AttachValidationRequest) AttachValidationResult {
	now := time.Now().UTC()
	if v != nil && v.Clock != nil {
		now = v.Clock.Now().UTC()
	}
	fail := func(reason, message string) AttachValidationResult {
		if v != nil {
			v.Metrics.IncAttachValidation("failure")
		}
		return AttachValidationResult{
			Valid:     false,
			Status:    "Failed",
			Reason:    reason,
			Message:   observability.Redact(message),
			CheckedAt: now,
		}
	}
	if err := ValidateMonitoringStackSpec(req.Spec); err != nil {
		reason := ReasonAttachInvalid
		if strings.Contains(err.Error(), "https") {
			reason = ReasonTLSRequired
		}
		return fail(reason, "attach validation failed: "+err.Error())
	}
	if req.Spec.Mode != v1alpha1.MonitoringStackModeAttach {
		return fail(ReasonAttachInvalid, "attach validation requires spec.mode=attach")
	}
	if v == nil || v.Secrets == nil {
		return fail(ReasonSecretUnavailable, "attach validation secret reader is not configured")
	}

	tokenByComponent := map[string]string{}
	endpoints := enabledAttachEndpoints(req.Spec)
	// Default credential keys are the component names; SecretReference may
	// explicitly name a component key (validated by the spec).
	for _, ep := range endpoints {
		key := ep.component
		switch ep.component {
		case ComponentGrafana:
			if req.Spec.Grafana != nil {
				key = req.Spec.Grafana.CredentialSecretRef.EffectiveKey(ComponentGrafana)
			}
		case ComponentPrometheus:
			if req.Spec.Prometheus != nil {
				key = req.Spec.Prometheus.CredentialSecretRef.EffectiveKey(ComponentPrometheus)
			}
		case ComponentLoki:
			if req.Spec.Loki != nil {
				key = req.Spec.Loki.CredentialSecretRef.EffectiveKey(ComponentLoki)
			}
		case ComponentTempo:
			if req.Spec.Tempo != nil {
				key = req.Spec.Tempo.CredentialSecretRef.EffectiveKey(ComponentTempo)
			}
		}
		tokenByComponent[ep.component] = key
	}

	secret, err := v.Secrets.GetSecret(ctx, req.Namespace, v1alpha1.MonitoringStackCredentialSecretName)
	if err != nil {
		return fail(ReasonSecretUnavailable, "attach credential Secret monitoring-stack-credentials is unavailable; create it in the stack namespace with the component keys")
	}
	if secret == nil {
		return fail(ReasonSecretUnavailable, "attach credential Secret monitoring-stack-credentials is unavailable")
	}
	for component, key := range tokenByComponent {
		if len(strings.TrimSpace(string(secret.Data[key]))) == 0 {
			reason := ReasonSecretUnavailable
			if _, present := secret.Data[key]; present {
				reason = ReasonAuthenticationFailed
			}
			return fail(reason, fmt.Sprintf("attach credential key %q for component %s is missing or empty in monitoring-stack-credentials", key, component))
		}
	}
	caPEM := secret.Data["ca.crt"]
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if len(caPEM) > 0 {
		if !pool.AppendCertsFromPEM(caPEM) {
			return fail(ReasonTLSValidationFailed, "monitoring-stack-credentials ca.crt is not a valid PEM certificate")
		}
	}
	tlsConfig.RootCAs = pool

	// Build probe list with resolved tokens.
	probes := make([]attachEndpoint, 0, len(endpoints))
	for _, ep := range endpoints {
		ep.key = tokenByComponent[ep.component]
		ep.token = strings.TrimSpace(string(secret.Data[ep.key]))
		probes = append(probes, ep)
	}

	perTimeout := v.PerEndpointTimeout
	if perTimeout <= 0 {
		perTimeout = DefaultAttachPerEndpointTimeout
	}
	totalTimeout := v.TotalTimeout
	if totalTimeout <= 0 {
		totalTimeout = DefaultAttachTotalTimeout
	}
	probeCtx, cancelTotal := context.WithTimeout(ctx, totalTimeout)
	defer cancelTotal()

	client := v.HTTPClient
	if client == nil {
		client = &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig}}
	} else {
		clone := *client
		if clone.Transport == nil {
			clone.Transport = &http.Transport{TLSClientConfig: tlsConfig}
		}
		client = &clone
	}

	results := make([]ProbeResult, len(probes))
	var wg sync.WaitGroup
	for i := range probes {
		wg.Add(1)
		go func(i int, ep attachEndpoint) {
			defer wg.Done()
			results[i] = v.probe(probeCtx, client, ep, perTimeout)
		}(i, probes[i])
	}
	wg.Wait()

	var failures []ProbeResult
	for _, res := range results {
		if !res.Reachable {
			failures = append(failures, res)
		}
	}
	if len(failures) == 0 {
		if v.Metrics != nil {
			v.Metrics.IncAttachValidation("success")
		}
		return AttachValidationResult{
			Valid:     true,
			Status:    "Connected",
			Reason:    ReasonAttachReady,
			Message:   "attach stack endpoints and credentials validated",
			Results:   results,
			CheckedAt: now,
		}
	}
	priority := map[string]int{
		ReasonAuthenticationFailed: 4,
		ReasonSecretUnavailable:    3,
		ReasonTLSValidationFailed:  2,
		ReasonAttachInvalid:        1,
		ReasonAttachUnreachable:    1,
	}
	best := failures[0]
	for _, f := range failures[1:] {
		if priority[f.Reason] > priority[best.Reason] {
			best = f
		}
	}
	parts := make([]string, 0, len(failures))
	for _, f := range failures {
		parts = append(parts, f.Component)
	}
	message := fmt.Sprintf("attach validation failed for %s: %s", strings.Join(parts, ", "), best.Message)
	result := fail(best.Reason, message)
	result.Results = results
	return result
}

func (v *AttachValidator) probe(ctx context.Context, client *http.Client, ep attachEndpoint, perTimeout time.Duration) ProbeResult {
	res := ProbeResult{Component: ep.component, Endpoint: ep.endpoint}
	pctx, cancel := context.WithTimeout(ctx, perTimeout)
	defer cancel()
	target := strings.TrimRight(ep.endpoint, "/")
	if path, ok := attachHealthPaths[ep.component]; ok {
		target += path
	}
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, target, nil)
	if err != nil {
		res.Reason = ReasonAttachInvalid
		res.Message = "invalid attach endpoint URL"
		return res
	}
	req.Header.Set("Authorization", "Bearer "+ep.token)
	resp, err := client.Do(req)
	if err != nil {
		res.Reason = classifyProbeError(err)
		res.Message = observability.Redact(err.Error())
		if strings.Contains(res.Message, ep.token) && ep.token != "" {
			res.Message = strings.ReplaceAll(res.Message, ep.token, "[REDACTED]")
		}
		return res
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	res.StatusCode = resp.StatusCode
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		res.Reachable = true
		res.Reason = ReasonAttachReady
		return res
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		res.Reason = ReasonAuthenticationFailed
		res.Message = fmt.Sprintf("endpoint rejected credentials with HTTP %d", resp.StatusCode)
		return res
	}
	res.Reason = ReasonAttachUnreachable
	res.Message = fmt.Sprintf("endpoint returned HTTP %d", resp.StatusCode)
	return res
}

func classifyProbeError(err error) string {
	var unknownAuthority x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	if errors.As(err, &unknownAuthority) || errors.As(err, &hostnameErr) || errors.As(err, &certInvalid) {
		return ReasonTLSValidationFailed
	}
	var recordHeader tls.RecordHeaderError
	if errors.As(err, &recordHeader) {
		return ReasonTLSValidationFailed
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "x509") || strings.Contains(msg, "certificate") || strings.Contains(msg, "tls") {
		return ReasonTLSValidationFailed
	}
	return ReasonAttachUnreachable
}

func enabledAttachEndpoints(spec v1alpha1.MonitoringStackSpec) []attachEndpoint {
	var out []attachEndpoint
	if spec.GrafanaEnabled() && spec.Grafana != nil && spec.Grafana.Endpoint != "" {
		out = append(out, attachEndpoint{component: ComponentGrafana, endpoint: spec.Grafana.Endpoint})
	}
	if spec.PrometheusEnabled() && spec.Prometheus != nil && spec.Prometheus.Endpoint != "" {
		out = append(out, attachEndpoint{component: ComponentPrometheus, endpoint: spec.Prometheus.Endpoint})
	}
	if spec.LokiEnabled() && spec.Loki != nil && spec.Loki.Endpoint != "" {
		out = append(out, attachEndpoint{component: ComponentLoki, endpoint: spec.Loki.Endpoint})
	}
	if spec.TempoEnabled() && spec.Tempo != nil && spec.Tempo.Endpoint != "" {
		out = append(out, attachEndpoint{component: ComponentTempo, endpoint: spec.Tempo.Endpoint})
	}
	return out
}
