package admission

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func freshMetrics() *observability.Metrics {
	return observability.NewMetrics(prometheus.NewRegistry())
}

func newHandlerForTest(opts Options, eval ports.DecisionEvaluator, store ports.AuditStore) (*Handler, *observability.Metrics) {
	if opts.Metrics == nil {
		opts.Metrics = freshMetrics()
	}
	if opts.Clock == nil {
		opts.Clock = ports.NewFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	}
	return NewHandler(opts, eval, store), opts.Metrics
}

func TestAdmissionAllowRecordsMandatoryAudit(t *testing.T) {
	eval := testutil.NewAllowEvaluator("image scanned clean")
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{}, eval, audit)
	req := testutil.AdmissionRequest("uid-allow", "default", "web", "registry.local/app:1.0.0")
	resp := h.HandleAdmission(context.Background(), req)
	if !resp.Allowed {
		t.Fatalf("expected allow, got deny: %+v", resp.Result)
	}
	if resp.UID != types.UID("uid-allow") || resp.Result == nil || resp.Result.Code != 200 {
		t.Fatalf("unexpected response: %+v result=%+v", resp, resp.Result)
	}
	if !strings.Contains(resp.Result.Message, "image scanned clean") {
		t.Fatalf("response message must explain decision: %q", resp.Result.Message)
	}
	entries := audit.Recorded()
	if len(entries) != 1 {
		t.Fatalf("expected exactly one mandatory audit record, got %d", len(entries))
	}
	e := entries[0]
	if e.DecisionType != string(v1alpha1.DecisionAdmissionAllow) || e.Outcome != string(v1alpha1.AuditOutcomeApproved) {
		t.Fatalf("unexpected audit decision: %+v", e)
	}
	if e.Reason != "image scanned clean" || e.Reason == "" {
		t.Fatalf("audit must record the decision reason, got %q", e.Reason)
	}
	if e.Actor != "system:serviceaccount:default:deployer" {
		t.Fatalf("unexpected actor: %q", e.Actor)
	}
	if !strings.Contains(e.Subject, "pods/default/web") {
		t.Fatalf("unexpected subject: %q", e.Subject)
	}
	if e.PolicyId != "policy-allow" || e.Consequences == "" || e.DecisionId == "" {
		t.Fatalf("audit record incomplete: %+v", e)
	}
	if eval.LastReq.ReviewUid != "uid-allow" || eval.LastReq.Operation != "CREATE" || eval.LastReq.Namespace != "default" {
		t.Fatalf("evaluator received wrong request: %+v", eval.LastReq)
	}
	if !h.Tracker().AuditHealthy() {
		t.Fatal("tracker must be audit-healthy after successful write")
	}
}

func TestAdmissionDenyRecordsMandatoryAudit(t *testing.T) {
	eval := testutil.NewDenyEvaluator("critical vulnerability CVE-2026-0001")
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{}, eval, audit)
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-deny", "default", "web", "registry.local/app:1.0.0"))
	if resp.Allowed {
		t.Fatal("expected deny")
	}
	if resp.Result == nil || resp.Result.Code != 403 || !strings.Contains(resp.Result.Message, "critical vulnerability") {
		t.Fatalf("unexpected deny response: %+v", resp.Result)
	}
	entries := audit.Recorded()
	if len(entries) != 1 {
		t.Fatalf("expected one audit record, got %d", len(entries))
	}
	e := entries[0]
	if e.DecisionType != string(v1alpha1.DecisionAdmissionDeny) || e.Outcome != string(v1alpha1.AuditOutcomeRejected) {
		t.Fatalf("unexpected audit decision: %+v", e)
	}
	if !strings.Contains(e.Reason, "critical vulnerability") || e.PolicyId != "policy-deny" {
		t.Fatalf("unexpected audit reason/policy: %+v", e)
	}
}

func TestAdmissionEvaluatorErrorFailsClosed(t *testing.T) {
	eval := &testutil.FakeEvaluator{Err: errors.New("policy engine unavailable")}
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{}, eval, audit)
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-err", "default", "web", "img:1"))
	if resp.Allowed {
		t.Fatal("evaluator error must deny fail closed")
	}
	if resp.Result.Code != 500 || !strings.Contains(string(resp.Result.Reason), "EvaluationFailed") || !strings.Contains(resp.Result.Message, "fail closed") {
		t.Fatalf("unexpected fail-closed response: %+v", resp.Result)
	}
	entries := audit.Recorded()
	if len(entries) != 1 || entries[0].DecisionType != string(v1alpha1.DecisionAdmissionDeny) {
		t.Fatalf("failed evaluation must still record a deny audit record: %+v", entries)
	}
	if !strings.Contains(entries[0].Reason, "EvaluationFailed") || !strings.Contains(entries[0].Reason, "policy engine unavailable") {
		t.Fatalf("audit reason must explain evaluation failure: %q", entries[0].Reason)
	}
}

type ignoringContextEvaluator struct {
	release chan struct{}
}

func (e *ignoringContextEvaluator) Evaluate(context.Context, ports.EvaluationRequest) (ports.EvaluationResult, error) {
	<-e.release
	return ports.EvaluationResult{Allowed: true, Reason: "too late"}, nil
}

func TestAdmissionEvaluatorTimeoutFailsClosed(t *testing.T) {
	eval := &ignoringContextEvaluator{release: make(chan struct{})}
	defer close(eval.release)
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{TimeoutSeconds: 10, HandlerBudget: 30 * time.Millisecond}, eval, audit)
	start := time.Now()
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-timeout", "default", "web", "img:1"))
	elapsed := time.Since(start)
	if resp.Allowed {
		t.Fatal("evaluator timeout must deny fail closed")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("handler deadline not enforced; took %v", elapsed)
	}
	if resp.Result.Code != 504 || !strings.Contains(string(resp.Result.Reason), "EvaluationTimeout") {
		t.Fatalf("unexpected timeout response: %+v", resp.Result)
	}
	entries := audit.Recorded()
	if len(entries) != 1 || entries[0].DecisionType != string(v1alpha1.DecisionAdmissionDeny) {
		t.Fatalf("timeout must record a deny audit record: %+v", entries)
	}
}

func TestAdmissionEvaluatorPanicFailsClosed(t *testing.T) {
	eval := &testutil.FakeEvaluator{Panic: true}
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{}, eval, audit)
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-panic", "default", "web", "img:1"))
	if resp.Allowed {
		t.Fatal("evaluator panic must deny fail closed")
	}
	if !strings.Contains(resp.Result.Message, "fail closed") || !strings.Contains(resp.Result.Message, "panic") {
		t.Fatalf("unexpected panic response: %+v", resp.Result)
	}
	if len(audit.Recorded()) != 1 {
		t.Fatal("panic path must still record an audit denial")
	}
}

func TestAdmissionNilEvaluatorDeniesFailClosed(t *testing.T) {
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{}, nil, audit)
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-nil", "default", "web", "img:1"))
	if resp.Allowed {
		t.Fatal("nil evaluator must deny fail closed")
	}
	if !strings.Contains(resp.Result.Message, "fail closed") {
		t.Fatalf("expected fail-closed message, got %q", resp.Result.Message)
	}
	if len(audit.Recorded()) != 1 {
		t.Fatal("nil evaluator deny must be audited")
	}
}

func TestAdmissionAuditFailureDeniesAllow(t *testing.T) {
	eval := testutil.NewAllowEvaluator("clean image")
	audit := &testutil.FakeAuditStore{FailErr: errors.New("audit store unavailable")}
	h, metrics := newHandlerForTest(Options{}, eval, audit)
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-auditfail", "default", "web", "img:1"))
	if resp.Allowed {
		t.Fatal("audit write failure must convert an allow into a fail-closed deny")
	}
	if resp.Result.Code != 500 || !strings.Contains(string(resp.Result.Reason), "AuditWriteFailed") {
		t.Fatalf("expected AuditWriteFailed response, got %+v", resp.Result)
	}
	if !strings.Contains(resp.Result.Message, "audit") || strings.Contains(resp.Result.Message, "audit store unavailable") {
		t.Fatalf("message must be clear without leaking raw internals: %q", resp.Result.Message)
	}
	if h.Tracker().AuditHealthy() || h.Tracker().AuditFailureCount() != 1 {
		t.Fatalf("tracker must record audit failure: healthy=%v count=%d", h.Tracker().AuditHealthy(), h.Tracker().AuditFailureCount())
	}
	reason, id := h.Tracker().LastAuditFailure()
	if !strings.Contains(reason, "audit store unavailable") || id == "" {
		t.Fatalf("unexpected last failure: %q %q", reason, id)
	}
	// After the audit store recovers, admission allows again.
	audit.FailErr = nil
	resp2 := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-auditok", "default", "web2", "img:2"))
	if !resp2.Allowed {
		t.Fatalf("expected allow after audit recovery, got %+v", resp2.Result)
	}
	if !h.Tracker().AuditHealthy() {
		t.Fatal("tracker must recover audit health after successful write")
	}
	_ = metrics
}

func TestAdmissionNilAuditStoreDenies(t *testing.T) {
	h, _ := newHandlerForTest(Options{}, testutil.NewAllowEvaluator("clean"), nil)
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-noaudit", "default", "web", "img:1"))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "AuditWriteFailed") {
		t.Fatalf("nil audit store must deny fail closed with AuditWriteFailed: %+v", resp.Result)
	}
}

func TestAdmissionSecretRedaction(t *testing.T) {
	secretReason := "denied: token=supersecret123 password=hunter2 Authorization: Bearer abc.def.ghi"
	eval := testutil.NewDenyEvaluator(secretReason)
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{}, eval, audit)
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-secret", "default", "web", "img:1"))
	for _, leaked := range []string{"supersecret123", "hunter2", "abc.def.ghi"} {
		if strings.Contains(resp.Result.Message, leaked) {
			t.Fatalf("response leaked secret %q: %q", leaked, resp.Result.Message)
		}
		if strings.Contains(audit.Recorded()[0].Reason, leaked) {
			t.Fatalf("audit record leaked secret %q: %q", leaked, audit.Recorded()[0].Reason)
		}
	}
	if !strings.Contains(audit.Recorded()[0].Reason, observability.Redacted) {
		t.Fatalf("expected redaction marker in audit reason: %q", audit.Recorded()[0].Reason)
	}

	// Evaluator errors containing secrets are also redacted.
	errEval := &testutil.FakeEvaluator{Err: errors.New("upstream failed with Bearer topsecrettoken")}
	audit2 := &testutil.FakeAuditStore{}
	h2, _ := newHandlerForTest(Options{}, errEval, audit2)
	resp2 := h2.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-secret2", "default", "web", "img:1"))
	if strings.Contains(resp2.Result.Message, "topsecrettoken") || strings.Contains(audit2.Recorded()[0].Reason, "topsecrettoken") {
		t.Fatalf("secret leaked from evaluator error: %q / %q", resp2.Result.Message, audit2.Recorded()[0].Reason)
	}
}

func TestAdmissionCacheHitMissAndStillAudited(t *testing.T) {
	eval := testutil.NewDenyEvaluator("blocked")
	audit := &testutil.FakeAuditStore{}
	clock := ports.NewFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	h, metrics := newHandlerForTest(Options{CacheTTL: time.Minute, CacheMaxEntries: 8, Clock: clock}, eval, audit)
	req := testutil.AdmissionRequest("uid-cache-1", "default", "web", "img:1")
	resp1 := h.HandleAdmission(context.Background(), req)
	resp2 := h.HandleAdmission(context.Background(), req)
	if resp1.Allowed || resp2.Allowed {
		t.Fatal("cached deny decision must stay denied")
	}
	if eval.Calls != 1 {
		t.Fatalf("cache hit must avoid a second evaluator call, got %d calls", eval.Calls)
	}
	if len(audit.Recorded()) != 2 {
		t.Fatalf("every cached decision must still be audited, got %d records", len(audit.Recorded()))
	}
	if !strings.HasPrefix(audit.Recorded()[1].Reason, "cached:") {
		t.Fatalf("cached audit reason should note cache use: %q", audit.Recorded()[1].Reason)
	}
	_ = metrics
	if hits, _ := metricValue(metrics.AdmissionCacheHits); hits != 1 {
		t.Fatalf("expected 1 cache hit, got %v", hits)
	}
	if misses, _ := metricValue(metrics.AdmissionCacheMisses); misses != 1 {
		t.Fatalf("expected 1 cache miss, got %v", misses)
	}
	// A different request misses the cache.
	resp3 := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-cache-2", "default", "web2", "img:2"))
	if resp3.Allowed || eval.Calls != 2 {
		t.Fatalf("different request must miss cache; calls=%d", eval.Calls)
	}
	// After TTL expiry the original request misses again.
	clock.Advance(2 * time.Minute)
	_ = h.HandleAdmission(context.Background(), req)
	if eval.Calls != 3 {
		t.Fatalf("expired cache entry must miss; calls=%d", eval.Calls)
	}
}

func metricValue(c prometheus.Counter) (float64, error) {
	m := &dto.Metric{}
	if err := c.Write(m); err != nil {
		return 0, err
	}
	return m.GetCounter().GetValue(), nil
}

func runtimeRaw(s string) runtime.RawExtension {
	return runtime.RawExtension{Raw: []byte(s)}
}

func ptrBool(b bool) *bool { return &b }

func TestAdmissionDeadlineDerivation(t *testing.T) {
	tests := []struct {
		name        string
		opts        Options
		wantTimeout time.Duration
		wantBudget  time.Duration
	}{
		{"default 10s timeout keeps margin", Options{TimeoutSeconds: 10}, 10 * time.Second, 9 * time.Second},
		{"1s timeout keeps 100ms margin", Options{TimeoutSeconds: 1}, time.Second, 900 * time.Millisecond},
		{"timeout capped at 30s with 2s margin", Options{TimeoutSeconds: 99}, 30 * time.Second, 28 * time.Second},
		{"zero defaults to 10s", Options{}, 10 * time.Second, 9 * time.Second},
		{"negative clamped to 1s", Options{TimeoutSeconds: -5}, time.Second, 900 * time.Millisecond},
		{"explicit handler budget override", Options{TimeoutSeconds: 10, HandlerBudget: 25 * time.Millisecond}, 10 * time.Second, 25 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _ := newHandlerForTest(tt.opts, nil, &testutil.FakeAuditStore{})
			if h.Timeout() != tt.wantTimeout {
				t.Fatalf("timeout = %v, want %v", h.Timeout(), tt.wantTimeout)
			}
			if h.Budget() != tt.wantBudget {
				t.Fatalf("budget = %v, want %v", h.Budget(), tt.wantBudget)
			}
			if h.Budget() >= h.Timeout() {
				t.Fatal("handler budget must be strictly below webhook timeout")
			}
		})
	}
}

func TestDecisionCacheLRUAndTTL(t *testing.T) {
	clock := ports.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	c := NewDecisionCache(2, time.Minute, clock)
	if !c.Enabled() {
		t.Fatal("cache should be enabled")
	}
	c.Set("a", ports.EvaluationResult{Allowed: true, Reason: "A", Inputs: map[string]string{"k": "v"}})
	c.Set("b", ports.EvaluationResult{Allowed: false, Reason: "B"})
	if c.Len() != 2 {
		t.Fatalf("expected 2 entries, got %d", c.Len())
	}
	if r, ok := c.Get("a"); !ok || r.Reason != "A" {
		t.Fatal("expected cache hit for a (refreshes LRU)")
	}
	c.Set("c", ports.EvaluationResult{Allowed: true, Reason: "C"})
	if _, ok := c.Get("b"); ok {
		t.Fatal("least-recently-used entry b should have been evicted")
	}
	if _, ok := c.Get("a"); !ok {
		t.Fatal("recently used entry a should remain")
	}
	clock.Advance(2 * time.Minute)
	if _, ok := c.Get("a"); ok {
		t.Fatal("expired entry must not be returned")
	}
	c.Set("d", ports.EvaluationResult{Allowed: true})
	clock.Advance(2 * time.Minute)
	c.Set("e", ports.EvaluationResult{Allowed: true})
	c.PurgeExpired() // e remains, d expired
	if _, ok := c.Get("d"); ok {
		t.Fatal("purge must drop expired entries")
	}
	if c.Len() != 1 {
		t.Fatalf("expected 1 live entry, got %d", c.Len())
	}
	disabled := NewDecisionCache(0, 0, clock)
	if disabled.Enabled() {
		t.Fatal("zero cache config must be disabled")
	}
	disabled.Set("x", ports.EvaluationResult{Allowed: true})
	if _, ok := disabled.Get("x"); ok {
		t.Fatal("disabled cache must never hit")
	}
}

func TestDecisionCacheResultIsolation(t *testing.T) {
	clock := ports.NewFakeClock(time.Now())
	c := NewDecisionCache(4, time.Minute, clock)
	original := ports.EvaluationResult{Allowed: true, Inputs: map[string]string{"a": "1"}}
	c.Set("k", original)
	original.Inputs["a"] = "mutated"
	got, ok := c.Get("k")
	if !ok || got.Inputs["a"] != "1" {
		t.Fatalf("cache must keep an independent copy, got %+v", got)
	}
	got.Inputs["b"] = "2"
	again, _ := c.Get("k")
	if _, exists := again.Inputs["b"]; exists {
		t.Fatal("returned result must be a copy")
	}
}

func TestAdmissionHTTPWirePaths(t *testing.T) {
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{}, testutil.NewAllowEvaluator("clean"), audit)

	// Valid AdmissionReview request/response.
	review := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request:  testutil.AdmissionRequest("uid-wire", "default", "web", "img:1"),
	}
	body, _ := json.Marshal(review)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, v1alpha1.AdmissionPath, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h.ServeAdmission(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out admissionv1.AdmissionReview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.APIVersion != "admission.k8s.io/v1" || out.Kind != "AdmissionReview" {
		t.Fatalf("response must carry apiVersion/kind: %+v", out.TypeMeta)
	}
	if out.Response == nil || !out.Response.Allowed || out.Response.UID != types.UID("uid-wire") || out.Response.Result == nil {
		t.Fatalf("unexpected wire response: %+v", out.Response)
	}
	if len(audit.Recorded()) != 1 {
		t.Fatal("wire allow must be audited")
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("request id header must be set")
	}
}

func TestAdmissionHTTPMalformedAndMethodRejection(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		body       string
		contentTyp string
		wantStatus int
		wantCode   string
		wantAudit  bool
	}{
		{"malformed json", http.MethodPost, "{not json", "application/json", http.StatusBadRequest, "BadRequest", true},
		{"empty body", http.MethodPost, "", "application/json", http.StatusBadRequest, "BadRequest", true},
		{"missing request", http.MethodPost, `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview"}`, "application/json", http.StatusBadRequest, "BadRequest", true},
		{"missing uid", http.MethodPost, `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","request":{"operation":"CREATE"}}`, "application/json", http.StatusBadRequest, "BadRequest", true},
		{"wrong api version", http.MethodPost, `{"apiVersion":"admission.k8s.io/v1beta1","kind":"AdmissionReview","request":{"uid":"u","operation":"CREATE"}}`, "application/json", http.StatusBadRequest, "BadRequest", true},
		{"wrong kind", http.MethodPost, `{"apiVersion":"admission.k8s.io/v1","kind":"Pod","request":{"uid":"u","operation":"CREATE"}}`, "application/json", http.StatusBadRequest, "BadRequest", true},
		{"wrong method", http.MethodGet, "", "", http.StatusMethodNotAllowed, "MethodNotAllowed", false},
		{"unsupported content type", http.MethodPost, `{}`, "text/plain", http.StatusUnsupportedMediaType, "UnsupportedMediaType", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			audit := &testutil.FakeAuditStore{}
			h, _ := newHandlerForTest(Options{}, testutil.NewAllowEvaluator("clean"), audit)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, v1alpha1.AdmissionPath, strings.NewReader(tt.body))
			if tt.contentTyp != "" {
				req.Header.Set("Content-Type", tt.contentTyp)
			}
			h.ServeAdmission(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			var errResp ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("error response not JSON: %v", err)
			}
			if errResp.Code != tt.wantCode || errResp.Message == "" || errResp.RequestId == "" {
				t.Fatalf("unexpected error response: %+v", errResp)
			}
			entries := audit.Recorded()
			if !tt.wantAudit {
				if len(entries) != 0 {
					t.Fatalf("protocol rejection must not create an admission decision, got %d", len(entries))
				}
				return
			}
			if len(entries) != 1 {
				t.Fatalf("malformed AdmissionReview HTTP 400 must write one ADMISSION_DENY audit record, got %d", len(entries))
			}
			e := entries[0]
			if e.DecisionType != string(v1alpha1.DecisionAdmissionDeny) || e.Outcome != string(v1alpha1.AuditOutcomeRejected) {
				t.Fatalf("malformed review must be audited as deny: %+v", e)
			}
			if e.Subject != MalformedAdmissionSubject || e.Actor != "unknown" || e.PolicyId != "MalformedAdmissionReview" {
				t.Fatalf("malformed review audit must use synthetic subject/actor/policy: %+v", e)
			}
			if !strings.Contains(e.Reason, "malformed") && !strings.Contains(e.Reason, "AdmissionReview") && !strings.Contains(e.Reason, "apiVersion") && !strings.Contains(e.Reason, "kind") && !strings.Contains(e.Reason, "body") {
				t.Fatalf("malformed review audit reason must explain the rejection: %q", e.Reason)
			}
			if e.DecisionId == "" || e.RequestedAt.IsZero() {
				t.Fatalf("malformed review audit record incomplete: %+v", e)
			}
		})
	}
}

func TestAdmissionMalformedOperationAndObjectDeniedAndAudited(t *testing.T) {
	tests := []struct {
		name string
		req  *admissionv1.AdmissionRequest
	}{
		{"invalid operation", &admissionv1.AdmissionRequest{UID: "uid-bad-op", Operation: "PATCH"}},
		{"malformed object json", &admissionv1.AdmissionRequest{
			UID: "uid-bad-obj", Operation: admissionv1.Create,
			Object: runtimeRaw(`"not-an-object"`),
		}},
		{"nil request", nil},
		{"empty uid", &admissionv1.AdmissionRequest{Operation: admissionv1.Create}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			audit := &testutil.FakeAuditStore{}
			h, _ := newHandlerForTest(Options{}, testutil.NewAllowEvaluator("clean"), audit)
			resp := h.HandleAdmission(context.Background(), tt.req)
			if resp.Allowed {
				t.Fatal("malformed request must be denied")
			}
			if resp.Result == nil || resp.Result.Code != 400 {
				t.Fatalf("expected 400 malformed status, got %+v", resp.Result)
			}
			// Every malformed review deny path, including nil request and
			// missing uid, is audited as an ADMISSION_DENY decision.
			entries := audit.Recorded()
			if len(entries) != 1 || entries[0].DecisionType != string(v1alpha1.DecisionAdmissionDeny) {
				t.Fatalf("malformed review must be audited as deny: %+v", entries)
			}
			if entries[0].Subject == "" || entries[0].Reason == "" {
				t.Fatalf("malformed review audit must carry synthetic subject and reason: %+v", entries[0])
			}
			if (tt.req == nil || tt.req.UID == "") && entries[0].Subject != MalformedAdmissionSubject {
				t.Fatalf("wire-level malformed resolve must use synthetic subject %q, got %q", MalformedAdmissionSubject, entries[0].Subject)
			}
		})
	}
}

func TestAdmissionContractConversion(t *testing.T) {
	req := testutil.AdmissionRequest("uid-conv", "tenant-a", "web", "img:1")
	req.DryRun = ptrBool(true)
	req.UserInfo.Username = "alice"
	req.UserInfo.Groups = []string{"devs"}
	review := ToContractReview(req)
	if err := review.Validate(); err != nil {
		t.Fatalf("converted review invalid: %v", err)
	}
	if review.RequestUid != "uid-conv" || review.Operation != v1alpha1.AdmissionOperationCreate || !review.DryRun || review.Namespace != "tenant-a" {
		t.Fatalf("unexpected conversion: %+v", review)
	}
	if review.UserInfo["username"] != "alice" {
		t.Fatalf("userInfo not mapped: %+v", review.UserInfo)
	}
	if _, err := toEvaluationRequest(req); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	bad := &admissionv1.AdmissionRequest{UID: "u", Operation: admissionv1.Create, Object: runtimeRaw(`{"metadata":`)}
	if _, err := toEvaluationRequest(bad); err == nil {
		t.Fatal("malformed object must fail conversion")
	}
}

func TestAdmissionNilRequestAndOperationErrorPaths(t *testing.T) {
	audit := &testutil.FakeAuditStore{}
	h, _ := newHandlerForTest(Options{}, nil, audit)
	resp := h.HandleAdmission(context.Background(), nil)
	if resp.Allowed || resp.Result.Code != 400 {
		t.Fatalf("nil request must be denied with 400: %+v", resp.Result)
	}
	entries := audit.Recorded()
	if len(entries) != 1 || entries[0].DecisionType != string(v1alpha1.DecisionAdmissionDeny) ||
		entries[0].Subject != MalformedAdmissionSubject {
		t.Fatalf("nil request deny must be audited with synthetic subject: %+v", entries)
	}
	methodRec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, v1alpha1.AdmissionPath, nil)
	h.ServeAdmission(methodRec, req)
	if methodRec.Code != http.StatusMethodNotAllowed || methodRec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("expected 405 with Allow POST, got %d allow=%q", methodRec.Code, methodRec.Header().Get("Allow"))
	}
	if len(audit.Recorded()) != 1 {
		t.Fatalf("405 protocol rejection must not add an audit record: %+v", audit.Recorded())
	}
}

func TestAdmissionMalformedDenyAuditFailureFailsClosed(t *testing.T) {
	audit := &testutil.FakeAuditStore{FailErr: errors.New("audit store unavailable")}
	h, _ := newHandlerForTest(Options{}, testutil.NewAllowEvaluator("clean"), audit)
	resp := h.HandleAdmission(context.Background(), nil)
	if resp.Allowed || resp.Result.Code != 500 || !strings.Contains(string(resp.Result.Reason), v1alpha1.ReasonAuditWriteFailed) {
		t.Fatalf("malformed deny with audit failure must fail closed as AuditWriteFailed: %+v", resp.Result)
	}
	if h.Tracker().AuditHealthy() {
		t.Fatal("audit failure on malformed deny must mark audit unhealthy")
	}
	// Wire-level malformed requests are still rejected with 400 even when the
	// audit write fails, and the failure is tracked.
	audit2 := &testutil.FakeAuditStore{FailErr: errors.New("audit store unavailable")}
	h2, _ := newHandlerForTest(Options{}, testutil.NewAllowEvaluator("clean"), audit2)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, v1alpha1.AdmissionPath, strings.NewReader("{not json"))
	req.Header.Set("Content-Type", "application/json")
	h2.ServeAdmission(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("wire malformed request status = %d, want 400", rec.Code)
	}
	if h2.Tracker().AuditHealthy() {
		t.Fatal("wire malformed audit failure must mark audit unhealthy")
	}
}

type fakeStatusProvider struct {
	status *v1alpha1.OperatorStatus
	err    error
	calls  int
}

func (f *fakeStatusProvider) GetOperatorStatus(context.Context) (*v1alpha1.OperatorStatus, error) {
	f.calls++
	return f.status, f.err
}

func TestStatusEndpointReadOnlyGET(t *testing.T) {
	h, _ := newHandlerForTest(Options{}, nil, &testutil.FakeAuditStore{})
	provider := &fakeStatusProvider{status: &v1alpha1.OperatorStatus{
		OperatorVersion: "0.1.0-alpha.1",
		OperatorStatus:  "Ready",
		Leader:          true,
		ClusterId:       "cluster-1",
		CrdObjects: v1alpha1.CRDObjects{
			Tenants: []map[string]interface{}{}, MonitoringStacks: []map[string]interface{}{},
			OtelCollectors: []map[string]interface{}{}, SecurityPolicies: []map[string]interface{}{},
			VulnerabilityGatePolicies: []map[string]interface{}{},
		},
		Clusters:   []v1alpha1.ClusterStatus{{ClusterId: "cluster-1", Name: "cluster", Status: "Ready"}},
		Workloads:  []v1alpha1.WorkloadStatus{},
		Conditions: []v1alpha1.OperatorCondition{},
	}}
	h.SetStatusProvider(provider)
	rec := httptest.NewRecorder()
	h.ServeStatus(rec, httptest.NewRequest(http.MethodGet, v1alpha1.OperatorStatusPath, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200 with no-store, got %d", rec.Code)
	}
	var got v1alpha1.OperatorStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if got.OperatorStatus != "Ready" || got.ClusterId != "cluster-1" || len(got.Clusters) != 1 {
		t.Fatalf("unexpected status payload: %+v", got)
	}
	if provider.calls != 1 {
		t.Fatalf("expected one provider call, got %d", provider.calls)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := httptest.NewRecorder()
		h.ServeStatus(rec, httptest.NewRequest(method, v1alpha1.OperatorStatusPath, strings.NewReader(`{}`)))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
			t.Fatalf("%s must be rejected with 405 Allow GET, got %d", method, rec.Code)
		}
	}
	if provider.calls != 1 {
		t.Fatal("non-GET requests must not call the status provider")
	}
}

func TestStatusEndpointErrorPaths(t *testing.T) {
	h, _ := newHandlerForTest(Options{}, nil, &testutil.FakeAuditStore{})
	// No provider configured.
	rec := httptest.NewRecorder()
	h.ServeStatus(rec, httptest.NewRequest(http.MethodGet, v1alpha1.OperatorStatusPath, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 without provider, got %d", rec.Code)
	}
	// Provider error redacts secrets.
	h.SetStatusProvider(&fakeStatusProvider{err: errors.New("backend error token=verysecretvalue")})
	rec = httptest.NewRecorder()
	h.ServeStatus(rec, httptest.NewRequest(http.MethodGet, v1alpha1.OperatorStatusPath, nil))
	if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "verysecretvalue") {
		t.Fatalf("expected redacted 503, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Provider returns nil status.
	h.SetStatusProvider(&fakeStatusProvider{status: nil})
	rec = httptest.NewRecorder()
	h.ServeStatus(rec, httptest.NewRequest(http.MethodGet, v1alpha1.OperatorStatusPath, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for nil status, got %d", rec.Code)
	}
}

func TestTwoReplicaAdmissionAvailability(t *testing.T) {
	// Two admission replicas share the durable audit log. One replica cannot
	// complete evaluation (fails closed); the surviving replica still serves.
	audit := &testutil.FakeAuditStore{}
	replicaA, _ := newHandlerForTest(Options{}, &testutil.FakeEvaluator{Err: errors.New("evaluator unreachable")}, audit)
	replicaB, _ := newHandlerForTest(Options{}, testutil.NewAllowEvaluator("clean"), audit)

	respA := replicaA.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-replica-a", "default", "web-a", "img:a"))
	if respA.Allowed {
		t.Fatal("failing replica must deny fail closed")
	}
	respB := replicaB.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-replica-b", "default", "web-b", "img:b"))
	if !respB.Allowed {
		t.Fatalf("surviving replica must keep admitting valid workloads: %+v", respB.Result)
	}
	entries := audit.Recorded()
	if len(entries) != 2 {
		t.Fatalf("both decisions must be audited, got %d entries", len(entries))
	}
	types := map[string]bool{}
	for _, e := range entries {
		types[e.DecisionType] = true
	}
	if !types[string(v1alpha1.DecisionAdmissionDeny)] || !types[string(v1alpha1.DecisionAdmissionAllow)] {
		t.Fatalf("expected one deny and one allow audit record, got %+v", entries)
	}
}

func TestAdmissionStatusTrackerTransitions(t *testing.T) {
	tracker := NewStatusTracker()
	if !tracker.AuditHealthy() || tracker.AuditFailureCount() != 0 {
		t.Fatal("new tracker must be healthy with zero failures")
	}
	tracker.RecordAuditFailure("dec-1", "disk full")
	if tracker.AuditHealthy() || tracker.AuditFailureCount() != 1 {
		t.Fatal("failure must mark tracker unhealthy")
	}
	reason, id := tracker.LastAuditFailure()
	if reason != "disk full" || id != "dec-1" {
		t.Fatalf("unexpected last failure %q %q", reason, id)
	}
	tracker.RecordAuditSuccess()
	if !tracker.AuditHealthy() || tracker.AuditFailureCount() != 1 {
		t.Fatal("success must restore health while retaining failure count")
	}
}

func TestAdmissionWorstCaseEvaluationPlusAuditWithinTimeout(t *testing.T) {
	// Slow evaluator followed by slow audit store: both share one request
	// deadline strictly below timeoutSeconds, so the response completes before
	// the webhook timeout even in the worst case.
	eval := &testutil.FakeEvaluator{Result: ports.EvaluationResult{Allowed: true, Reason: "would allow"}, Delay: 5 * time.Second}
	audit := &testutil.FakeAuditStore{Delay: 5 * time.Second}
	h, _ := newHandlerForTest(Options{TimeoutSeconds: 1, HandlerBudget: 200 * time.Millisecond}, eval, audit)
	if h.Budget() >= h.Timeout() {
		t.Fatalf("budget %v must stay below timeout %v", h.Budget(), h.Timeout())
	}
	if h.AuditReserve() <= 0 || h.AuditReserve() >= h.Budget() {
		t.Fatalf("audit reserve %v must be a positive slice of budget %v", h.AuditReserve(), h.Budget())
	}
	start := time.Now()
	resp := h.HandleAdmission(context.Background(), testutil.AdmissionRequest("uid-worst-case", "default", "web", "img:1"))
	elapsed := time.Since(start)
	if resp.Allowed {
		t.Fatal("slow evaluation + slow audit must deny fail closed")
	}
	if resp.Result == nil || !strings.Contains(string(resp.Result.Reason), "AuditWriteFailed") && !strings.Contains(string(resp.Result.Reason), "EvaluationFailed") && !strings.Contains(string(resp.Result.Reason), "EvaluationTimeout") {
		t.Fatalf("unexpected worst-case response: %+v", resp.Result)
	}
	if elapsed >= time.Second {
		t.Fatalf("worst-case handler time %v exceeded timeoutSeconds 1s (budget=%v)", elapsed, h.Budget())
	}
	if elapsed > h.Budget()+250*time.Millisecond {
		t.Fatalf("worst-case handler time %v not bounded by request budget %v", elapsed, h.Budget())
	}
}

type versionedEvaluator struct {
	*testutil.FakeEvaluator
	version string
}

func (v *versionedEvaluator) PolicyVersion() string { return v.version }

func TestAdmissionCacheInvalidatedOnPolicyVersionChange(t *testing.T) {
	eval := &versionedEvaluator{FakeEvaluator: testutil.NewAllowEvaluator("clean"), version: "policy-v1"}
	audit := &testutil.FakeAuditStore{}
	clock := ports.NewFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	h, _ := newHandlerForTest(Options{CacheTTL: time.Minute, CacheMaxEntries: 8, Clock: clock}, eval, audit)
	req := testutil.AdmissionRequest("uid-policy", "default", "web", "img:1")
	if resp := h.HandleAdmission(context.Background(), req); !resp.Allowed {
		t.Fatalf("first request denied: %+v", resp.Result)
	}
	if resp := h.HandleAdmission(context.Background(), req); !resp.Allowed {
		t.Fatalf("cached request denied: %+v", resp.Result)
	}
	if got := eval.Calls; got != 1 {
		t.Fatalf("same policy version should hit cache, evaluator calls=%d", got)
	}
	// Same request, same clock, but the evaluator reports a new policy version.
	eval.version = "policy-v2"
	if resp := h.HandleAdmission(context.Background(), req); !resp.Allowed {
		t.Fatalf("request after policy change denied: %+v", resp.Result)
	}
	if got := eval.Calls; got != 2 {
		t.Fatalf("policy version change must invalidate the cached decision, evaluator calls=%d", got)
	}
	if len(audit.Recorded()) != 3 {
		t.Fatalf("every decision must still be audited, got %d", len(audit.Recorded()))
	}
}
