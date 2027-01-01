//go:build bdd

package webhook_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/audit"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi/builtin"
	"monitoring.platform.io/operator-core/internal/securitypolicy/webhook"
)

type bddDecisionSink struct {
	decisions []audit.PolicyDecision
	err       error
}

func (s *bddDecisionSink) Write(_ context.Context, d audit.PolicyDecision) error {
	if s.err != nil {
		return s.err
	}
	s.decisions = append(s.decisions, d)
	return nil
}

func bddWebhookServer(t *testing.T, sink webhook.DecisionSink, policies ...v1alpha1.SecurityPolicy) (*webhook.Server, *evaluation.PolicyCache) {
	t.Helper()
	reg := spi.NewRegistry()
	_ = reg.RegisterBuiltin(builtin.NewPodSecurityEvaluator())
	_ = reg.RegisterBuiltin(builtin.NewWorkloadAdmissionEvaluator())
	_ = reg.RegisterBuiltin(builtin.NewRegistryAllowlistEvaluator())
	_ = reg.RegisterBuiltin(builtin.NewImageProvenanceEvaluator())
	cache := evaluation.NewPolicyCache(evaluation.CacheOptions{Capacity: 128})
	for _, p := range policies {
		cache.Upsert(p)
	}
	router := evaluation.NewRouter(reg)
	wrapper := evaluation.NewFailClosedWrapper(evaluation.WrapperOptions{Router: router})
	pipeline := evaluation.NewPipeline(evaluation.PipelineOptions{
		Cache: cache, Registry: reg, Wrapper: wrapper,
		Limiter: evaluation.NewTenantRateLimiter(evaluation.RateLimitOptions{}), Clock: ports.RealClock{},
	})
	srv := webhook.NewServer(webhook.ServerOptions{
		Pipeline:        pipeline,
		Cache:           cache,
		Wrapper:         wrapper,
		Registry:        reg,
		DecisionSink:    sink,
		Authorizer:      webhook.AllowAllAuthorizer{},
		TenantResolver:  func(ns string) (string, bool) { return "tenant-a", true },
		AllowIncomplete: func(map[string]interface{}) bool { return false },
		Clock:           ports.RealClock{},
	})
	return srv, cache
}

func bddReviewRequest(t *testing.T, path string, review admissionv1.AdmissionReview) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	body, err := json.Marshal(review)
	if err != nil {
		t.Fatalf("marshal review: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	return req, rec
}

func bddAdmissionReview(uid string, object map[string]interface{}) admissionv1.AdmissionReview {
	raw, _ := json.Marshal(object)
	return admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request: &admissionv1.AdmissionRequest{
			UID:       types.UID(uid),
			Operation: admissionv1.Create,
			Namespace: "tenant-a-ns",
			Name:      "workload",
			Kind:      metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"},
			Resource:  metav1.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"},
			UserInfo:  authenticationv1.UserInfo{Username: "alice@example.com"},
			Object:    runtime.RawExtension{Raw: raw},
		},
	}
}

// Scenario US5.1+US5.4: admission webhook enforces policy and audits every decision.
func TestBDDAdmissionWebhookEnforcesAndAudits(t *testing.T) {
	sink := &bddDecisionSink{}
	policy := v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "restricted", UID: "pol-1"},
		Spec: v1alpha1.SecurityPolicySpec{
			Kind: v1alpha1.PolicyKindPodSecurity, Scope: v1alpha1.PolicyScopeTenant, TenantRef: "tenant-a",
			DecisionMode: v1alpha1.DecisionModeEnforce, Priority: 100,
			Spec: v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}},
		},
	}
	srv, _ := bddWebhookServer(t, sink, policy)
	handler := srv.Handler()

	privPod := map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": "evil", "namespace": "tenant-a-ns"},
		"spec": map[string]interface{}{
			"containers": []interface{}{
				map[string]interface{}{"name": "app", "image": "ghcr.io/org/app:1", "securityContext": map[string]interface{}{"privileged": true}},
			},
		},
	}
	req, rec := bddReviewRequest(t, v1alpha1.SecurityPolicyAdmissionPath, bddAdmissionReview("uid-deny", privPod))
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("http status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out admissionv1.AdmissionReview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode review: %v", err)
	}
	if out.Response == nil || out.Response.Allowed {
		t.Fatalf("expected denied admission response, got %+v", out.Response)
	}
	if out.Response.Result == nil || out.Response.Result.Message == "" {
		t.Fatalf("deny response must include status message: %+v", out.Response)
	}
	if len(sink.decisions) == 0 {
		t.Fatal("every decision must be audited")
	}
	last := sink.decisions[len(sink.decisions)-1]
	if last.Decision != spi.DecisionDeny || last.PolicyID != "pol-1" || last.TenantID != "tenant-a" || last.Timestamp.IsZero() {
		t.Fatalf("unexpected audit decision: %+v", last)
	}
}

// Scenario US5.3: audit write failure denies admission fail-closed.
func TestBDDAdmissionAuditFailureFailsClosed(t *testing.T) {
	sink := &bddDecisionSink{err: context.DeadlineExceeded}
	srv, _ := bddWebhookServer(t, sink)
	req, rec := bddReviewRequest(t, v1alpha1.SecurityPolicyAdmissionPath, bddAdmissionReview("uid-audit-fail", map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod", "metadata": map[string]interface{}{"name": "ok", "namespace": "tenant-a-ns"},
		"spec": map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "app", "image": "ghcr.io/org/app:1"}}},
	}))
	srv.Handler().ServeHTTP(rec, req)
	var out admissionv1.AdmissionReview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Response == nil || out.Response.Allowed {
		t.Fatalf("audit write failure must deny admission, got %+v", out.Response)
	}
}

// Scenario US5.4: Contract 5 SPI evaluation endpoint returns decision JSON.
func TestBDDSPIEvaluationEndpoint(t *testing.T) {
	sink := &bddDecisionSink{}
	policy := v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "restricted", UID: "pol-1"},
		Spec: v1alpha1.SecurityPolicySpec{
			Kind: v1alpha1.PolicyKindPodSecurity, Scope: v1alpha1.PolicyScopeCluster,
			DecisionMode: v1alpha1.DecisionModeEnforce, Priority: 100,
			Spec: v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}},
		},
		Status: v1alpha1.SecurityPolicyStatus{Phase: v1alpha1.PolicyPhaseActive},
	}
	srv, _ := bddWebhookServer(t, sink, policy)
	body, _ := json.Marshal(map[string]interface{}{
		"tenantScope": "cluster",
		"workload": map[string]interface{}{
			"kind": "Pod",
			"spec": map[string]interface{}{"containers": []interface{}{
				map[string]interface{}{"name": "app", "image": "ghcr.io/org/app:1", "securityContext": map[string]interface{}{"privileged": true}},
			}},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/policies/pol-1/evaluate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("SPI endpoint status=%d body=%s", rec.Code, rec.Body.String())
	}
	var result spi.EvalResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode SPI result: %v", err)
	}
	if result.Decision != spi.DecisionDeny || result.PolicyID != "pol-1" || result.Reason == "" {
		t.Fatalf("unexpected SPI result: %+v", result)
	}
	// Unknown policy is 404.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/policies/missing/evaluate", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown policy status=%d, want 404", rec.Code)
	}
}

// Scenario US5.4: Contract 11 status endpoint returns policy status shape.
func TestBDDStatusEndpoint(t *testing.T) {
	sink := &bddDecisionSink{}
	srv, _ := bddWebhookServer(t, sink)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security/policy-status?limit=10", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status endpoint status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	for _, key := range []string{"policyStatus", "policies", "policyDecisions", "conditions"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("Contract 11 response missing %q: %v", key, payload)
		}
	}
}
