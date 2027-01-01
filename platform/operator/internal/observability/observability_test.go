package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"monitoring.platform.io/operator-core/internal/ports"
)

func TestRedactSecrets(t *testing.T) {
	privateKey := "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----"
	tests := []struct {
		name        string
		in          string
		mustNot     []string
		mustContain string
	}{
		{"empty", "", nil, ""},
		{"benign", "admission allowed for pods/default/web", nil, "admission allowed"},
		{"bearer token", "failed with Bearer abc.def-123", []string{"abc.def-123"}, Redacted},
		{"authorization header", "Authorization: Bearer topsecretvalue", []string{"topsecretvalue"}, Redacted},
		{"token key value", "error token=supersecret123 while evaluating", []string{"supersecret123"}, Redacted},
		{"password quoted", `password="hunter2pass"`, []string{"hunter2pass"}, Redacted},
		{"api key", "api_key: my-api-key-value", []string{"my-api-key-value"}, Redacted},
		{"secret assignment", "client_secret=shhh-secret", []string{"shhh-secret"}, Redacted},
		{"aws access key", "key AKIAIOSFODNN7EXAMPLE present", []string{"AKIAIOSFODNN7EXAMPLE"}, Redacted},
		{"jwt", "jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", []string{"eyJhbGciOiJIUzI1NiJ9"}, Redacted},
		{"private key pem", "material:\n" + privateKey + "\nend", []string{"MIIEowIBAAKCAQEA"}, Redacted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := Redact(tt.in)
			for _, secret := range tt.mustNot {
				if strings.Contains(out, secret) {
					t.Fatalf("secret %q leaked in %q", secret, out)
				}
			}
			if tt.mustContain != "" && !strings.Contains(out, tt.mustContain) {
				t.Fatalf("expected output to contain %q, got %q", tt.mustContain, out)
			}
			if again := Redact(out); again != out {
				t.Fatalf("Redact must be idempotent: %q -> %q", out, again)
			}
		})
	}
}

func TestRedactMapAndValue(t *testing.T) {
	if RedactMap(nil) != nil {
		t.Fatal("nil map should return nil")
	}
	in := map[string]string{
		"token":       "abc123",
		"apiKey":      "def456",
		"private_key": "ghi789",
		"safe":        "value with token=leakme",
		"plain":       "hello",
	}
	out := RedactMap(in)
	if out["token"] != Redacted || out["apiKey"] != Redacted || out["private_key"] != Redacted {
		t.Fatalf("sensitive keys not redacted: %+v", out)
	}
	if strings.Contains(out["safe"], "leakme") {
		t.Fatalf("value not redacted: %q", out["safe"])
	}
	if out["plain"] != "hello" {
		t.Fatalf("benign value altered: %q", out["plain"])
	}
	if in["token"] != "abc123" {
		t.Fatal("input map must not be mutated")
	}
	if s, ok := RedactValue(errors.New("failed token=secret999")).(string); !ok || strings.Contains(s, "secret999") {
		t.Fatalf("error value not redacted: %v", RedactValue(errors.New("failed token=secret999")))
	}
	if _, ok := RedactValue(42).(int); !ok {
		t.Fatal("non-string values pass through")
	}
	if m, ok := RedactValue(map[string]string{"password": "x"}).(map[string]string); !ok || m["password"] != Redacted {
		t.Fatal("map value should be redacted")
	}
}

func TestErrorKindClassification(t *testing.T) {
	gr := schema.GroupResource{Resource: "managedclusters"}
	tests := []struct {
		err  error
		want string
	}{
		{nil, ""},
		{context.DeadlineExceeded, "Timeout"},
		{context.Canceled, "Canceled"},
		{apierrors.NewForbidden(gr, "x", errors.New("no")), "Authorization"},
		{apierrors.NewUnauthorized("no"), "Authorization"},
		{apierrors.NewNotFound(gr, "x"), "NotFound"},
		{apierrors.NewConflict(gr, "x", errors.New("c")), "Conflict"},
		{apierrors.NewAlreadyExists(gr, "x"), "Conflict"},
		{apierrors.NewInvalid(schema.GroupKind{Kind: "X"}, "x", nil), "Validation"},
		{apierrors.NewBadRequest("bad"), "Validation"},
		{apierrors.NewTimeoutError("t", 1), "Transient"},
		{apierrors.NewServerTimeout(gr, "x", 1), "Transient"},
		{apierrors.NewTooManyRequests("slow", 1), "Transient"},
		{apierrors.NewServiceUnavailable("down"), "Transient"},
		{errors.New("something unexpected"), "Unexpected"},
	}
	for i, tt := range tests {
		if got := ErrorKind(tt.err); got != tt.want {
			t.Fatalf("case %d (%v): ErrorKind = %q, want %q", i, tt.err, got, tt.want)
		}
	}
}

func TestJSONLoggerStructuredAndRedacted(t *testing.T) {
	var buf bytes.Buffer
	log := NewJSONLogger(&buf, 0)
	if log.GetSink() == nil {
		t.Fatal("logger must have a sink")
	}
	if log.V(1).Enabled() {
		t.Fatal("debug verbosity must be disabled at level 0")
	}
	log = log.WithName("admission").WithValues("component", "webhook", "token", "secret-token-value")
	log.Info("decision token=leakme password=hunter2", "requestId", "req-1", "password", "also-secret")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 log line, got %d: %q", len(lines), buf.String())
	}
	var record map[string]interface{}
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatalf("log line is not JSON: %v", err)
	}
	if record[FieldLevel] != "INFO" || record["component"] != "webhook" || record["requestId"] != "req-1" {
		t.Fatalf("unexpected log fields: %+v", record)
	}
	for _, secret := range []string{"leakme", "hunter2", "secret-token-value", "also-secret"} {
		if strings.Contains(lines[0], secret) {
			t.Fatalf("log line leaked %q: %s", secret, lines[0])
		}
	}
	if msg, _ := record[FieldMessage].(string); !strings.Contains(msg, Redacted) || strings.Count(msg, Redacted) < 2 {
		t.Fatalf("message not redacted: %v", record[FieldMessage])
	}
	if loggerName, ok := record["logger"].(string); !ok || loggerName != "admission" {
		t.Fatalf("logger name missing: %+v", record)
	}

	// Error logs carry redacted error text and classification.
	buf.Reset()
	log.Error(apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "web", errors.New("token=errsecret")), "reconcile failed")
	if err := json.Unmarshal(buf.Bytes(), &map[string]interface{}{}); err != nil {
		t.Fatalf("error log not JSON: %v", err)
	}
	if strings.Contains(buf.String(), "errsecret") {
		t.Fatalf("error log leaked secret: %s", buf.String())
	}
	var errRecord map[string]interface{}
	_ = json.Unmarshal(buf.Bytes(), &errRecord)
	if errRecord[FieldLevel] != "ERROR" || errRecord[FieldErrorKind] != "Authorization" || errRecord["error"] == "" {
		t.Fatalf("unexpected error fields: %+v", errRecord)
	}

	// Debug logger writes v field.
	buf.Reset()
	debug := NewJSONLogger(&buf, 2)
	if !debug.Enabled() {
		t.Fatal("debug logger must be enabled")
	}
	debug.V(2).Info("verbose")
	_ = json.Unmarshal(buf.Bytes(), &map[string]interface{}{})
	if !strings.Contains(buf.String(), `"v":2`) {
		t.Fatalf("expected verbosity field: %s", buf.String())
	}
	// Nil writer is safe.
	NewJSONLogger(nil, 0).Info("no writer")
}

func TestCorrelationIDHelpers(t *testing.T) {
	id1 := NewID("req")
	id2 := NewID("req")
	if !strings.HasPrefix(id1, "req-") || id1 == id2 {
		t.Fatalf("unexpected ids: %q %q", id1, id2)
	}
	if got := SanitizeID("a b/c?d_e-f"); got != "abcd_e-f" {
		t.Fatalf("SanitizeID = %q", got)
	}
	ctx := context.Background()
	genReq := RequestIDFromContext(ctx)
	if !strings.HasPrefix(genReq, "req-") {
		t.Fatalf("generated request id: %q", genReq)
	}
	ctx = WithRequestID(ctx, "req fixed/1")
	if got := RequestIDFromContext(ctx); got != "reqfixed1" {
		t.Fatalf("request id round-trip = %q", got)
	}
	genRec := ReconcileIDFromContext(ctx)
	if !strings.HasPrefix(genRec, "rec-") {
		t.Fatalf("generated reconcile id: %q", genRec)
	}
	ctx = WithReconcileID(ctx, "rec-123")
	if got := ReconcileIDFromContext(ctx); got != "rec-123" {
		t.Fatalf("reconcile id round-trip = %q", got)
	}
}

func TestMetricsRegistrationAndNames(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	if m == nil {
		t.Fatal("NewMetrics returned nil")
	}
	// Re-registering on the same registry must not panic.
	m2 := NewMetrics(reg)
	if m2 == nil {
		t.Fatal("second NewMetrics returned nil")
	}
	// Touch labelled collectors so Prometheus exposes their families.
	m.ReconcileTotal.WithLabelValues("c", "success")
	m.ReconcileDuration.WithLabelValues("c")
	m.AdmissionRequestsTotal.WithLabelValues("allow", "admission")
	m.AdmissionDuration.WithLabelValues("admission")
	m.AuditDecisionWrites.WithLabelValues("success")
	m.DiscoveryResources.WithLabelValues("Node")
	m.UpgradeOperations.WithLabelValues("success")
	m.CertRotationTotal.WithLabelValues("success")
	m.HTTPRequestDuration.WithLabelValues("GET", "/x", "200")
	m.ObservabilityExportFailures.WithLabelValues("tracing")
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	names := map[string]bool{}
	for _, f := range families {
		names[f.GetName()] = true
	}
	required := []string{
		MetricReconcileTotal, MetricReconcileDuration, MetricAdmissionRequestsTotal, MetricAdmissionDuration,
		MetricAdmissionCacheHits, MetricAdmissionCacheMisses, MetricAdmissionCacheSize,
		MetricAuditDecisionWrites, MetricAuditWriteDuration, MetricAuditTamperDetected,
		MetricAuditAnchorLagSeconds, MetricAuditAnchorFailures,
		MetricDiscoverySyncDuration, MetricDiscoveryResources, MetricDiscoveryUnknownComponents,
		MetricUpgradeOperations, MetricUpgradeSmokeCheckSuccess, MetricOperatorReady,
		MetricLeaderElectionStatus, MetricWebhookTLSCertExpiry, MetricCertRotationTotal,
		MetricHTTPRequestDuration, MetricObservabilityExportFailure,
	}
	for _, name := range required {
		if !names[name] {
			t.Fatalf("metric %q not registered", name)
		}
	}
	// DefaultMetrics is a singleton.
	if DefaultMetrics() != DefaultMetrics() {
		t.Fatal("DefaultMetrics must return the same instance")
	}
	if NewMetrics(nil) == nil {
		t.Fatal("nil registerer must still construct metrics")
	}
}

type captureExporter struct {
	mu      sync.Mutex
	spans   []SpanData
	err     error
	block   chan struct{}
	started chan struct{}
}

func (e *captureExporter) ExportSpans(ctx context.Context, spans []SpanData) error {
	if e.started != nil {
		select {
		case e.started <- struct{}{}:
		default:
		}
	}
	if e.block != nil {
		select {
		case <-e.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if e.err != nil {
		return e.err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.spans = append(e.spans, spans...)
	return nil
}

func (e *captureExporter) SpanCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.spans)
}

func gaugeValue(t *testing.T, g interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	d := &dto.Metric{}
	if err := g.Write(d); err != nil {
		t.Fatalf("read gauge: %v", err)
	}
	return d.GetGauge().GetValue()
}

func TestTracingSpansAttributesAndSampling(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	exp := &captureExporter{}
	metrics := NewMetrics(prometheus.NewRegistry())
	p := NewTracerProvider(TracingOptions{
		ServiceName: "operator-core", ServiceVersion: "0.1.0-alpha.1", ClusterID: "cluster-1",
		Environment: "test", SampleRatio: 1, QueueSize: 8, Clock: ports.NewFakeClock(now), Metrics: metrics,
	}, exp)
	p.Start()
	ctx, span := p.StartSpan(context.Background(), "reconcile", map[string]string{"controller": "managedcluster"})
	if SpanFromContext(ctx) != span {
		t.Fatal("span must be attached to context")
	}
	span.SetAttributes(map[string]string{"namespace": "default"})
	span.SetStatus("ok")
	_, child := p.StartSpan(ctx, "child", nil)
	childData := child.Data()
	parentData := span.Data()
	if childData.TraceID != parentData.TraceID || childData.ParentSpanID != parentData.SpanID {
		t.Fatalf("child span lineage wrong: parent=%+v child=%+v", parentData, childData)
	}
	if parentData.Attributes["service.version"] != "0.1.0-alpha.1" || parentData.Attributes["clusterId"] != "cluster-1" || parentData.Attributes["deployment.environment"] != "test" {
		t.Fatalf("resource attributes missing: %+v", parentData.Attributes)
	}
	child.End()
	span.End()
	span.End() // idempotent
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if nonNull := SpanFromContext(context.Background()); nonNull != nil {
		t.Fatal("context without span must return nil")
	}
	if exp.SpanCount() != 2 {
		t.Fatalf("expected 2 exported spans, got %d", exp.SpanCount())
	}
	// Sampling ratio 0 never exports.
	exp2 := &captureExporter{}
	p0 := NewTracerProvider(TracingOptions{ServiceName: "s", SampleRatio: 0, QueueSize: 4, Clock: ports.NewFakeClock(now), Metrics: metrics}, exp2)
	p0.Start()
	_, s0 := p0.StartSpan(context.Background(), "unsampled", nil)
	s0.End()
	_ = p0.Shutdown(context.Background())
	if exp2.SpanCount() != 0 {
		t.Fatalf("unsampled provider exported %d spans", exp2.SpanCount())
	}
	// Nil exporter with sampling enabled is a safe no-op.
	pNil := NewTracerProvider(TracingOptions{ServiceName: "s", SampleRatio: 1, QueueSize: 4, Clock: ports.NewFakeClock(now), Metrics: metrics}, nil)
	pNil.Start()
	_, sn := pNil.StartSpan(context.Background(), "nil-exporter", nil)
	sn.End()
	if err := pNil.Shutdown(context.Background()); err != nil {
		t.Fatalf("nil exporter shutdown: %v", err)
	}
	var zero *Span
	zero.End()
	zero.SetAttributes(map[string]string{"a": "b"})
	zero.SetStatus("ok")
	if zero.Data().Name != "" {
		t.Fatal("nil span data should be zero")
	}
}

func TestTracingExportFailureNonBlocking(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	metrics := NewMetrics(prometheus.NewRegistry())
	exp := &captureExporter{err: errors.New("collector unavailable")}
	p := NewTracerProvider(TracingOptions{ServiceName: "s", SampleRatio: 1, QueueSize: 4, Clock: ports.NewFakeClock(now), Metrics: metrics}, exp)
	p.Start()
	start := time.Now()
	_, span := p.StartSpan(context.Background(), "fail", nil)
	span.End()
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("End must not block on exporter failure, took %v", elapsed)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		v := readCounter(t, metrics.ObservabilityExportFailures.WithLabelValues("tracing"))
		if v >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if v := readCounter(t, metrics.ObservabilityExportFailures.WithLabelValues("tracing")); v < 1 {
		t.Fatalf("export failure metric not incremented: %v", v)
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestTracingBoundedQueueDropsSpans(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	metrics := NewMetrics(prometheus.NewRegistry())
	release := make(chan struct{})
	exp := &captureExporter{block: release, started: make(chan struct{}, 1)}
	p := NewTracerProvider(TracingOptions{ServiceName: "s", SampleRatio: 1, QueueSize: 1, ExportTimeout: 5 * time.Second, Clock: ports.NewFakeClock(now), Metrics: metrics}, exp)
	p.Start()
	// First span occupies the worker (blocked in exporter); further spans fill the
	// queue and are then dropped without blocking End.
	for i := 0; i < 20; i++ {
		_, s := p.StartSpan(context.Background(), fmt.Sprintf("span-%d", i), nil)
		s.End()
	}
	select {
	case <-exp.started:
	default:
	}
	// End calls returned immediately; failures recorded for dropped spans.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if readCounter(t, metrics.ObservabilityExportFailures.WithLabelValues("tracing")) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if v := readCounter(t, metrics.ObservabilityExportFailures.WithLabelValues("tracing")); v == 0 {
		t.Fatal("expected dropped span export failure metric")
	}
	close(release)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	// Shutdown after close is safe.
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("second shutdown: %v", err)
	}
}

func TestTracingShutdownWithBlockedExporterTimesOut(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	metrics := NewMetrics(prometheus.NewRegistry())
	release := make(chan struct{})
	defer close(release)
	exp := &captureExporter{block: release, started: make(chan struct{}, 1)}
	p := NewTracerProvider(TracingOptions{
		ServiceName: "s", SampleRatio: 1, QueueSize: 2, ExportTimeout: 10 * time.Second,
		Clock: ports.NewFakeClock(now), Metrics: metrics,
	}, exp)
	p.Start()
	_, s := p.StartSpan(context.Background(), "stuck", nil)
	s.End()
	<-exp.started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := p.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected shutdown deadline error, got %v", err)
	}
	if v := gaugeValue(t, metrics.OperatorReady); v != 0 {
		// metric sanity: untouched gauge stays 0
		t.Fatalf("unexpected gauge value %v", v)
	}
}

func readCounter(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	d := &dto.Metric{}
	if err := c.Write(d); err != nil {
		t.Fatalf("read counter: %v", err)
	}
	return d.GetCounter().GetValue()
}
