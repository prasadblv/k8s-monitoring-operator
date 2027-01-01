package tenancy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func scopeProviderFixture() *bddScopeProvider {
	return &bddScopeProvider{
		status: &TenancyStatusResponse{
			TenantStatus: "Ready",
			Tenants: []TenantStatusSummary{
				{Name: "tenant-a", Namespaces: []string{"ns-a"}},
				{Name: "tenant-b", Namespaces: []string{"ns-b"}},
			},
			NamespaceMappings: []NamespaceMappingSummary{
				{Namespace: "ns-a", TenantId: "tenant-a"},
				{Namespace: "ns-b", TenantId: "tenant-b"},
			},
		},
		owner: &NamespaceOwnershipResponse{Namespace: "ns-a", TenantId: "tenant-a", Owned: true, Quotas: map[string]interface{}{"pods": int32(5)}},
		scope: &TenantScopeResponse{
			TenantId:           "tenant-a",
			Namespaces:         []string{"ns-a"},
			Retention:          RetentionScope{MetricsDays: 30, LogsDays: 14, TracesDays: 7},
			Deletion:           DeletionScope{Requested: false, Status: v1alpha1.DeletionStatusNotRequested},
			DataClassification: []string{"internal"},
		},
	}
}

func scopeAuthFixture() *bddAuthorizer {
	return &bddAuthorizer{principals: map[string]Principal{
		"alice": {Subject: "alice", Tenants: []string{"tenant-a"}},
		"admin": {Subject: "admin", AllTenants: true},
		"bob":   {Subject: "bob", Tenants: []string{"tenant-b"}},
	}}
}

func doScopeRequest(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestScopeAPIStatusOwnershipAndTenantScope(t *testing.T) {
	provider := scopeProviderFixture()
	api := NewScopeAPI(provider, scopeAuthFixture(), bddFreshMetrics())
	h := api.Handler()

	t.Run("status filtered for tenant principal", func(t *testing.T) {
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "alice")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "tenant-b") || !strings.Contains(rec.Body.String(), "tenant-a") {
			t.Fatalf("expected tenant filtering, body=%s", rec.Body.String())
		}
		if rec.Header().Get("X-Request-Id") == "" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("missing request id or cache-control headers")
		}
	})
	t.Run("status unfiltered for all-tenant principal", func(t *testing.T) {
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "admin")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tenant-b") {
			t.Fatalf("admin must see all tenants: code=%d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("ownership own tenant", func(t *testing.T) {
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/namespaces/ns-a/ownership", "alice")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tenantId":"tenant-a"`) || !strings.Contains(rec.Body.String(), `"owned":true`) {
			t.Fatalf("ownership response wrong: code=%d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("tenant scope own tenant", func(t *testing.T) {
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/tenants/tenant-a/scope", "alice")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"metricsDays":30`) || !strings.Contains(rec.Body.String(), `"internal"`) {
			t.Fatalf("tenant scope response wrong: code=%d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("cross tenant scope forbidden", func(t *testing.T) {
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/tenants/tenant-b/scope", "alice")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("cross-tenant scope must be 403, got %d", rec.Code)
		}
		assertScopeError(t, rec, "Forbidden")
	})
	t.Run("cross tenant ownership forbidden", func(t *testing.T) {
		other := scopeProviderFixture()
		other.owner = &NamespaceOwnershipResponse{Namespace: "ns-b", TenantId: "tenant-b", Owned: true, Quotas: map[string]interface{}{}}
		api2 := NewScopeAPI(other, scopeAuthFixture(), bddFreshMetrics())
		rec := doScopeRequest(api2.Handler(), http.MethodGet, "/api/v1/tenancy/namespaces/ns-b/ownership", "alice")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("cross-tenant ownership must be 403, got %d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("unauthenticated requests rejected", func(t *testing.T) {
		for _, path := range []string{"/api/v1/tenancy/status", "/api/v1/tenancy/namespaces/ns-a/ownership", "/api/v1/tenancy/tenants/tenant-a/scope"} {
			rec := doScopeRequest(h, http.MethodGet, path, "")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s without token = %d, want 401", path, rec.Code)
			}
			assertScopeError(t, rec, "Unauthorized")
		}
	})
	t.Run("unknown token forbidden", func(t *testing.T) {
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "unknown")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("unknown token = %d, want 403", rec.Code)
		}
	})
	t.Run("method not allowed with error schema", func(t *testing.T) {
		rec := doScopeRequest(h, http.MethodPost, "/api/v1/tenancy/status", "alice")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST = %d, want 405", rec.Code)
		}
		assertScopeError(t, rec, "MethodNotAllowed")
	})
	t.Run("invalid path parameters return 400", func(t *testing.T) {
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/namespaces/UPPER/ownership", "alice")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid namespace = %d, want 400", rec.Code)
		}
		assertScopeError(t, rec, "BadRequest")
		rec = doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/tenants/bad%20id/scope", "alice")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid tenant id = %d, want 400", rec.Code)
		}
	})
}

func assertScopeError(t *testing.T, rec *httptest.ResponseRecorder, wantCode string) ScopeErrorResponse {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("error content type = %q", ct)
	}
	var out ScopeErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	if out.Code != wantCode || out.Message == "" || out.RequestId == "" {
		t.Fatalf("error schema wrong: %+v (want code %s)", out, wantCode)
	}
	return out
}

func TestScopeAPIErrorPathsAndRedaction(t *testing.T) {
	t.Run("not found for missing namespace and tenant", func(t *testing.T) {
		provider := scopeProviderFixture()
		provider.ownerErr = ErrNotFound
		provider.scopeErr = ErrNotFound
		h := NewScopeAPI(provider, scopeAuthFixture(), bddFreshMetrics()).Handler()
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/namespaces/ns-a/ownership", "alice")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("missing namespace ownership = %d, want 404", rec.Code)
		}
		assertScopeError(t, rec, "NotFound")
		rec = doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/tenants/tenant-a/scope", "alice")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("missing tenant scope = %d, want 404", rec.Code)
		}
		assertScopeError(t, rec, "NotFound")
	})
	t.Run("provider failure returns 503 with redacted message", func(t *testing.T) {
		provider := scopeProviderFixture()
		provider.scopeErr = errors.New("backend exploded token=supersecret")
		provider.ownerErr = errors.New("backend exploded token=supersecret")
		h := NewScopeAPI(provider, scopeAuthFixture(), bddFreshMetrics()).Handler()
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/tenants/tenant-a/scope", "alice")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("provider error = %d, want 503", rec.Code)
		}
		out := assertScopeError(t, rec, "ScopeUnavailable")
		if strings.Contains(out.Message, "supersecret") {
			t.Fatalf("message must be redacted: %q", out.Message)
		}
		rec = doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/namespaces/ns-a/ownership", "alice")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("provider error ownership = %d, want 503", rec.Code)
		}
		out = assertScopeError(t, rec, "ScopeUnavailable")
		if strings.Contains(out.Message, "supersecret") {
			t.Fatalf("ownership message must be redacted: %q", out.Message)
		}
	})
	t.Run("nil provider returns 503", func(t *testing.T) {
		h := NewScopeAPI(nil, scopeAuthFixture(), bddFreshMetrics()).Handler()
		if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "alice"); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status with nil provider = %d, want 503", rec.Code)
		}
		if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/namespaces/ns-a/ownership", "alice"); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("ownership with nil provider = %d, want 503", rec.Code)
		}
		if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/tenants/tenant-a/scope", "alice"); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("scope with nil provider = %d, want 503", rec.Code)
		}
	})
	t.Run("provider nil responses return 503", func(t *testing.T) {
		provider := &bddScopeProvider{}
		h := NewScopeAPI(provider, scopeAuthFixture(), bddFreshMetrics()).Handler()
		if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "alice"); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil status = %d, want 503", rec.Code)
		}
		if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/namespaces/ns-a/ownership", "alice"); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil ownership = %d, want 503", rec.Code)
		}
		if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/tenants/tenant-a/scope", "alice"); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil scope = %d, want 503", rec.Code)
		}
	})
	t.Run("nil authorizer defaults to deny-all", func(t *testing.T) {
		h := NewScopeAPI(scopeProviderFixture(), nil, bddFreshMetrics()).Handler()
		if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("no credentials with default authorizer = %d, want 401", rec.Code)
		}
		if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "any-token"); rec.Code != http.StatusForbidden {
			t.Fatalf("valid-shaped credentials with default authorizer = %d, want 403", rec.Code)
		}
	})
	t.Run("authorizer unavailable fails closed 503", func(t *testing.T) {
		h := NewScopeAPI(scopeProviderFixture(), failingScopeAuthorizer{err: ErrAuthorizerUnavailable}, bddFreshMetrics()).Handler()
		rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "alice")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("authorizer unavailable = %d, want 503", rec.Code)
		}
		assertScopeError(t, rec, "AuthorizerUnavailable")
	})
}

type failingScopeAuthorizer struct{ err error }

func (f failingScopeAuthorizer) Authorize(context.Context, *http.Request, string) (Principal, error) {
	return Principal{}, f.err
}

func TestScopeAPIRateLimiting(t *testing.T) {
	clock := bddClock()
	metrics := bddFreshMetrics()
	api := NewScopeAPI(scopeProviderFixture(), scopeAuthFixture(), metrics)
	api.Clock = clock
	api.RateLimitPerSecond = 1
	api.RateLimitBurst = 1
	h := api.Handler()

	if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "alice"); rec.Code != http.StatusOK {
		t.Fatalf("first request = %d, want 200", rec.Code)
	}
	rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "alice")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second immediate request = %d, want 429 body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 response must include Retry-After")
	}
	assertScopeError(t, rec, "RateLimited")
	// Another client has its own bucket.
	if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "bob"); rec.Code != http.StatusOK {
		t.Fatalf("other client must have separate bucket, got %d", rec.Code)
	}
	clock.Advance(time.Second)
	if rec := doScopeRequest(h, http.MethodGet, "/api/v1/tenancy/status", "alice"); rec.Code != http.StatusOK {
		t.Fatalf("bucket must recover after clock advance, got %d", rec.Code)
	}
}

func TestScopeAPIRateLimitEnvConfig(t *testing.T) {
	t.Setenv(EnvRateLimitRPS, "42")
	api := NewScopeAPI(nil, nil, nil)
	if api.RateLimitPerSecond != 42 {
		t.Fatalf("env override not applied: %v", api.RateLimitPerSecond)
	}
	if api.RateLimitBurst != DefaultRateLimitBurst {
		t.Fatalf("burst default wrong: %d", api.RateLimitBurst)
	}
	t.Setenv(EnvRateLimitRPS, "not-a-number")
	if got := NewScopeAPI(nil, nil, nil).RateLimitPerSecond; got != DefaultRateLimitRPS {
		t.Fatalf("invalid env must fall back to default: %v", got)
	}
	t.Setenv(EnvRateLimitRPS, "-5")
	if got := NewScopeAPI(nil, nil, nil).RateLimitPerSecond; got != DefaultRateLimitRPS {
		t.Fatalf("negative env must fall back to default: %v", got)
	}
}

func TestDenyAllAuthorizer(t *testing.T) {
	auth := DenyAllAuthorizer{}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if _, err := auth.Authorize(context.Background(), req, ""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("missing token must be unauthenticated: %v", err)
	}
	req.Header.Set("Authorization", "Basic abc")
	if _, err := auth.Authorize(context.Background(), req, ""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("non-bearer auth must be unauthenticated: %v", err)
	}
	req.Header.Set("Authorization", "Bearer token")
	if _, err := auth.Authorize(context.Background(), req, "tenant-a"); !errors.Is(err, ErrForbiddenScope) {
		t.Fatalf("deny-all must forbid any authenticated request: %v", err)
	}
	if _, err := auth.Authorize(context.Background(), nil, ""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("nil request must be unauthenticated: %v", err)
	}
}

func TestKubeAuthorizer(t *testing.T) {
	ctx := context.Background()
	newReq := func(token string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req
	}
	t.Run("authenticated and tenant scoped allowed", func(t *testing.T) {
		client := k8sfake.NewSimpleClientset()
		client.PrependReactor("create", "tokenreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{
				Authenticated: true,
				User:          authv1.UserInfo{Username: "alice", Groups: []string{"devs"}, Extra: map[string]authv1.ExtraValue{"k": {"v"}}},
			}}, nil
		})
		client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
			if sar.Spec.ResourceAttributes.Name != "tenant-a" || sar.Spec.ResourceAttributes.Verb != "get" || sar.Spec.User != "alice" {
				return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: false}}, nil
			}
			if len(sar.Spec.Extra) != 1 {
				return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: false}}, nil
			}
			return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: true}}, nil
		})
		principal, err := NewKubeAuthorizer(client).Authorize(ctx, newReq("tok"), "tenant-a")
		if err != nil {
			t.Fatalf("authorize: %v", err)
		}
		if principal.Subject != "alice" || principal.AllTenants || len(principal.Tenants) != 1 || principal.Tenants[0] != "tenant-a" {
			t.Fatalf("unexpected principal: %+v", principal)
		}
	})
	t.Run("list access allows all tenants", func(t *testing.T) {
		client := k8sfake.NewSimpleClientset()
		client.PrependReactor("create", "tokenreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: true, User: authv1.UserInfo{Username: "admin"}}}, nil
		})
		client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
			if sar.Spec.ResourceAttributes.Verb != "list" || sar.Spec.ResourceAttributes.Name != "" {
				return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: false}}, nil
			}
			return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: true}}, nil
		})
		principal, err := NewKubeAuthorizer(client).Authorize(ctx, newReq("tok"), "")
		if err != nil || !principal.AllTenants || principal.Subject != "admin" {
			t.Fatalf("list authorization wrong: principal=%+v err=%v", principal, err)
		}
	})
	t.Run("unauthenticated token", func(t *testing.T) {
		client := k8sfake.NewSimpleClientset()
		client.PrependReactor("create", "tokenreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: false}}, nil
		})
		if _, err := NewKubeAuthorizer(client).Authorize(ctx, newReq("bad"), "tenant-a"); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("invalid token must be unauthenticated: %v", err)
		}
	})
	t.Run("denied subject access review", func(t *testing.T) {
		client := k8sfake.NewSimpleClientset()
		client.PrependReactor("create", "tokenreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: true, User: authv1.UserInfo{Username: "alice"}}}, nil
		})
		client.PrependReactor("create", "subjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: false}}, nil
		})
		if _, err := NewKubeAuthorizer(client).Authorize(ctx, newReq("tok"), "tenant-b"); !errors.Is(err, ErrForbiddenScope) {
			t.Fatalf("denied SAR must forbid: %v", err)
		}
	})
	t.Run("backend errors fail closed", func(t *testing.T) {
		client := k8sfake.NewSimpleClientset()
		client.PrependReactor("create", "tokenreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("auth backend down token=secret")
		})
		_, err := NewKubeAuthorizer(client).Authorize(ctx, newReq("tok"), "tenant-a")
		if !errors.Is(err, ErrAuthorizerUnavailable) {
			t.Fatalf("token review error must be ErrAuthorizerUnavailable: %v", err)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("error must be redacted: %v", err)
		}
		client2 := k8sfake.NewSimpleClientset()
		client2.PrependReactor("create", "tokenreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: true, User: authv1.UserInfo{Username: "alice"}}}, nil
		})
		client2.PrependReactor("create", "subjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("sar backend down")
		})
		if _, err := NewKubeAuthorizer(client2).Authorize(ctx, newReq("tok"), "tenant-a"); !errors.Is(err, ErrAuthorizerUnavailable) {
			t.Fatalf("SAR error must be ErrAuthorizerUnavailable: %v", err)
		}
	})
	t.Run("missing token and nil client fail closed", func(t *testing.T) {
		if _, err := NewKubeAuthorizer(nil).Authorize(ctx, newReq(""), "tenant-a"); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("missing token must be unauthenticated: %v", err)
		}
		if _, err := NewKubeAuthorizer(nil).Authorize(ctx, newReq("tok"), "tenant-a"); !errors.Is(err, ErrAuthorizerUnavailable) {
			t.Fatalf("nil client must be unavailable: %v", err)
		}
	})
}

func TestKubeScopeProvider(t *testing.T) {
	ctx := context.Background()
	metricsDays := int32(45)
	classes := []string{"pii"}
	tenantA := &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
		Spec: v1alpha1.TenantSpec{
			Namespaces:          []string{"ns-a"},
			Quotas:              &v1alpha1.TenantQuotas{CPU: "2", Memory: "4Gi", Pods: int32Ptr(10), Storage: "50Gi"},
			Retention:           &v1alpha1.TenantRetentionPolicy{MetricsDays: &metricsDays},
			DataClassification:  classes,
			DeletionRequested:   true,
			DeletionDecisionRef: "decision-1",
		},
		Status: v1alpha1.TenantStatus{Phase: v1alpha1.TenantPhaseActive, DeletionStatus: v1alpha1.DeletionStatusCompleted},
	}
	tenantB := &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "team-b"},
		Spec:       v1alpha1.TenantSpec{Namespaces: []string{"ns-b"}},
		Status:     v1alpha1.TenantStatus{Phase: v1alpha1.TenantPhaseFailed},
	}
	nsA := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-a", Labels: map[string]string{"env": "prod"}}}
	nsMapped := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-m"}}
	nsUnmapped := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns-u"}}
	mappingMapped := &v1alpha1.NamespaceMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "map-m"},
		Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "team-b", Namespace: "ns-m", MappingType: v1alpha1.NamespaceMappingTypeMapped},
		Status:     v1alpha1.NamespaceMappingStatus{Status: string(v1alpha1.NamespaceMappingStatusActive)},
	}
	mappingConflict := &v1alpha1.NamespaceMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "map-conflict"},
		Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "team-a", Namespace: "ns-conflict", MappingType: v1alpha1.NamespaceMappingTypeMapped},
		Status:     v1alpha1.NamespaceMappingStatus{Status: string(v1alpha1.NamespaceMappingStatusConflict)},
	}
	cl := bddClient(tenantA, tenantB, nsA, nsMapped, nsUnmapped, mappingMapped, mappingConflict)
	provider := NewKubeScopeProvider(cl)

	status, err := provider.TenancyStatus(ctx)
	if err != nil {
		t.Fatalf("TenancyStatus: %v", err)
	}
	if status.TenantStatus != "Degraded" {
		t.Fatalf("failed tenant must degrade status: %q", status.TenantStatus)
	}
	if len(status.Tenants) != 2 || status.Tenants[0].Name != "team-a" || status.Tenants[1].Name != "team-b" {
		t.Fatalf("tenants must be sorted: %+v", status.Tenants)
	}
	if len(status.NamespaceMappings) != 2 || status.NamespaceMappings[0].Namespace != "ns-conflict" || status.NamespaceMappings[1].Namespace != "ns-m" {
		t.Fatalf("mappings must be sorted by namespace: %+v", status.NamespaceMappings)
	}
	if len(status.Conditions) != 1 || status.Conditions[0].Type != ConditionReady || status.Conditions[0].Status != metav1.ConditionFalse {
		t.Fatalf("degraded condition missing: %+v", status.Conditions)
	}

	// Ready status with healthy tenants.
	healthyStatus, err := NewKubeScopeProvider(bddClient(&v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "team-ok"},
		Spec:       v1alpha1.TenantSpec{Namespaces: []string{"ns-ok"}},
		Status:     v1alpha1.TenantStatus{Phase: v1alpha1.TenantPhaseActive},
	})).TenancyStatus(ctx)
	if err != nil || healthyStatus.TenantStatus != "Ready" || healthyStatus.Conditions[0].Status != metav1.ConditionTrue {
		t.Fatalf("healthy tenancy must be Ready: status=%+v err=%v", healthyStatus, err)
	}

	owner, err := provider.NamespaceOwnership(ctx, "ns-a")
	if err != nil {
		t.Fatalf("NamespaceOwnership ns-a: %v", err)
	}
	if !owner.Owned || owner.TenantId != "team-a" || owner.Quotas["cpu"] != "2" || owner.Quotas["pods"] != int32(10) || owner.Labels["env"] != "prod" {
		t.Fatalf("owned namespace response wrong: %+v", owner)
	}
	mapped, err := provider.NamespaceOwnership(ctx, "ns-m")
	if err != nil {
		t.Fatalf("NamespaceOwnership ns-m: %v", err)
	}
	if mapped.Owned || mapped.TenantId != "team-b" {
		t.Fatalf("mapped namespace response wrong: %+v", mapped)
	}
	unmapped, err := provider.NamespaceOwnership(ctx, "ns-u")
	if err != nil {
		t.Fatalf("NamespaceOwnership ns-u: %v", err)
	}
	if unmapped.Owned || unmapped.TenantId != "" || len(unmapped.Quotas) != 0 {
		t.Fatalf("unmapped namespace response wrong: %+v", unmapped)
	}
	if _, err := provider.NamespaceOwnership(ctx, "missing-ns"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing namespace must be ErrNotFound: %v", err)
	}

	scopeA, err := provider.TenantScope(ctx, "team-a")
	if err != nil {
		t.Fatalf("TenantScope team-a: %v", err)
	}
	if scopeA.Retention.MetricsDays != 45 || scopeA.Retention.LogsDays != 30 || scopeA.Retention.TracesDays != 30 {
		t.Fatalf("retention defaults not applied: %+v", scopeA.Retention)
	}
	if !scopeA.Deletion.Requested || scopeA.Deletion.Status != v1alpha1.DeletionStatusCompleted {
		t.Fatalf("deletion scope wrong: %+v", scopeA.Deletion)
	}
	if len(scopeA.DataClassification) != 1 || scopeA.DataClassification[0] != "pii" {
		t.Fatalf("data classification wrong: %+v", scopeA.DataClassification)
	}
	scopeB, err := provider.TenantScope(ctx, "team-b")
	if err != nil {
		t.Fatalf("TenantScope team-b: %v", err)
	}
	if scopeB.Deletion.Requested || scopeB.Deletion.Status != v1alpha1.DeletionStatusNotRequested || scopeB.Retention.MetricsDays != 90 {
		t.Fatalf("default scope wrong: %+v", scopeB)
	}
	if _, err := provider.TenantScope(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing tenant must be ErrNotFound: %v", err)
	}

	// Provider errors propagate.
	if _, err := (&KubeScopeProvider{}).TenancyStatus(ctx); err == nil {
		t.Fatal("provider without reader must error")
	}
	if _, err := (&KubeScopeProvider{}).NamespaceOwnership(ctx, "ns"); err == nil {
		t.Fatal("provider without reader must error")
	}
	if _, err := (&KubeScopeProvider{}).TenantScope(ctx, "t"); err == nil {
		t.Fatal("provider without reader must error")
	}
	failing := NewKubeScopeProvider(failingReader{getErr: errors.New("down"), listErr: errors.New("down")})
	if _, err := failing.TenancyStatus(ctx); err == nil {
		t.Fatal("list failure must error")
	}
	if _, err := failing.NamespaceOwnership(ctx, "ns"); err == nil {
		t.Fatal("get failure must error")
	}
	if _, err := failing.TenantScope(ctx, "t"); err == nil {
		t.Fatal("get failure must error")
	}
}
