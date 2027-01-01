package monitoring

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustTLSConfig(t *testing.T) *tls.Config {
	t.Helper()
	return &tls.Config{MinVersion: tls.VersionTLS12}
}

func TestEnforceTenantQuery(t *testing.T) {
	tests := []struct {
		name      string
		backend   string
		tenant    string
		query     string
		want      string
		wantErr   string
		wantCross bool
	}{
		{name: "prom bare metric", backend: ComponentPrometheus, tenant: "tenant-a", query: "up", want: `up{tenantId="tenant-a"}`},
		{name: "prom braced metric", backend: ComponentPrometheus, tenant: "tenant-a", query: `http_requests_total{job="api"}`, want: `http_requests_total{job="api",tenantId="tenant-a"}`},
		{name: "prom function range", backend: ComponentPrometheus, tenant: "tenant-a", query: `sum(rate(http_requests_total{job="api"}[5m]))`, want: `sum(rate(http_requests_total{job="api",tenantId="tenant-a"}[5m]))`},
		{name: "prom sum by grouping", backend: ComponentPrometheus, tenant: "tenant-a", query: `sum by (namespace) (rate(http_requests_total[5m]))`, want: `sum by (namespace) (rate(http_requests_total{tenantId="tenant-a"}[5m]))`},
		{name: "prom trailing by multi-label", backend: ComponentPrometheus, tenant: "tenant-a", query: `sum(rate(http_requests_total[5m])) by (namespace, pod)`, want: `sum(rate(http_requests_total{tenantId="tenant-a"}[5m])) by (namespace, pod)`},
		{name: "prom without grouping", backend: ComponentPrometheus, tenant: "tenant-a", query: `sum without (instance, job) (up)`, want: `sum without (instance, job) (up{tenantId="tenant-a"})`},
		{name: "prom vector matching on ignoring group_left", backend: ComponentPrometheus, tenant: "tenant-a", query: `up{job="a"} * on(instance, job) group_left(version) other_metric{job="b"}`, want: `up{job="a",tenantId="tenant-a"} * on(instance, job) group_left(version) other_metric{job="b",tenantId="tenant-a"}`},
		{name: "prom ignoring grouping", backend: ComponentPrometheus, tenant: "tenant-a", query: `rate(http_requests_total[5m]) / ignoring(code) rate(http_requests_total[5m])`, want: `rate(http_requests_total{tenantId="tenant-a"}[5m]) / ignoring(code) rate(http_requests_total{tenantId="tenant-a"}[5m])`},
		{name: "prom bare with range", backend: ComponentPrometheus, tenant: "tenant-a", query: `up[5m]`, want: `up{tenantId="tenant-a"}[5m]`},
		{name: "prom already scoped", backend: ComponentPrometheus, tenant: "tenant-a", query: `up{tenantId="tenant-a"}`, want: `up{tenantId="tenant-a"}`},
		{name: "prom cross tenant", backend: ComponentPrometheus, tenant: "tenant-a", query: `up{tenantId="tenant-b"}`, wantErr: "cross-tenant", wantCross: true},
		{name: "prom regex matcher rejected", backend: ComponentPrometheus, tenant: "tenant-a", query: `up{tenantId=~"tenant-.*"}`, wantErr: "cross-tenant", wantCross: true},
		{name: "prom unquoted cross tenant", backend: ComponentPrometheus, tenant: "tenant-a", query: `up{tenantId=tenant-b}`, wantErr: "cross-tenant", wantCross: true},
		{name: "prom malformed", backend: ComponentPrometheus, tenant: "tenant-a", query: `up{a="b"`, wantErr: "unbalanced"},
		{name: "loki selector", backend: ComponentLoki, tenant: "tenant-a", query: `{app="web"} |= "err"`, want: `{app="web",tenantId="tenant-a"} |= "err"`},
		{name: "loki empty selector", backend: ComponentLoki, tenant: "tenant-a", query: `{}`, want: `{tenantId="tenant-a"}`},
		{name: "loki no selector", backend: ComponentLoki, tenant: "tenant-a", query: `sum(rate(foo[5m]))`, wantErr: "label selector"},
		{name: "loki cross tenant", backend: ComponentLoki, tenant: "tenant-a", query: `{tenantId="tenant-b"}`, wantErr: "cross-tenant", wantCross: true},
		{name: "loki existing matcher", backend: ComponentLoki, tenant: "tenant-a", query: `{app="x",tenantId="tenant-a"}`, want: `{app="x",tenantId="tenant-a"}`},
		{name: "trace inject", backend: ComponentTempo, tenant: "tenant-a", query: `{ .service.name = "api" }`, want: `{.service.name = "api" && .tenantId = "tenant-a"}`},
		{name: "trace empty selector", backend: ComponentTempo, tenant: "tenant-a", query: `{}`, want: `{.tenantId = "tenant-a"}`},
		{name: "trace already scoped", backend: ComponentTempo, tenant: "tenant-a", query: `{ .tenantId = "tenant-a" }`, want: `{ .tenantId = "tenant-a" }`},
		{name: "trace cross tenant", backend: ComponentTempo, tenant: "tenant-a", query: `{ .tenantId = "tenant-b" }`, wantErr: "cross-tenant", wantCross: true},
		{name: "trace no selector", backend: ComponentTempo, tenant: "tenant-a", query: `{.service.name = "api"`, wantErr: "TraceQL"},
		{name: "empty query", backend: ComponentPrometheus, tenant: "tenant-a", query: "   ", wantErr: "empty query"},
		{name: "invalid tenant", backend: ComponentPrometheus, tenant: "bad tenant", query: "up", wantErr: "invalid tenantId"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := enforceTenantQuery(tt.backend, tt.tenant, tt.query)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				if tt.wantCross && !errors.Is(err, ErrCrossTenantQuery) {
					t.Fatalf("expected ErrCrossTenantQuery, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("rewritten = %q, want %q", got, tt.want)
			}
		})
	}
}

type upstreamCapture struct {
	mu     sync.Mutex
	method string
	path   string
	query  string
	auth   string
	body   string
	repeat bool
	status int
	calls  int
}

func (u *upstreamCapture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls++
	u.method = r.Method
	u.path = r.URL.Path
	u.query = r.URL.RawQuery
	u.auth = r.Header.Get("Authorization")
	if raw, err := io.ReadAll(r.Body); err == nil {
		u.body = string(raw)
	}
	status := u.status
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"status":"success"}`))
}

func newProxyFixture(t *testing.T, upstreamStatus int) (*TenantQueryProxy, *httptest.Server, *upstreamCapture, *fakeScopeClient) {
	t.Helper()
	up := &upstreamCapture{status: upstreamStatus}
	upSrv := httptest.NewTLSServer(up)
	t.Cleanup(upSrv.Close)
	scope := &fakeScopeClient{tenants: map[string]TenantScopeInfo{
		"tenant-a": {TenantId: "tenant-a", Namespaces: []string{"ns-a"}},
		"tenant-b": {TenantId: "tenant-b", Namespaces: []string{"ns-b"}},
	}}
	proxy := NewTenantQueryProxy(ProxyConfig{
		StackName: "stack-a",
		Namespace: "ns-a",
		Mode:      "managed",
		Backends: map[string]string{
			ComponentPrometheus: upSrv.URL,
			ComponentLoki:       upSrv.URL,
			ComponentTempo:      upSrv.URL,
		},
		Token:   StaticTokenProvider{TokenValue: "proxy-token"},
		Scope:   scope,
		Client:  upSrv.Client(),
		Metrics: testMetrics(),
		Log:     testLogger(),
	})
	return proxy, upSrv, up, scope
}

func proxyRequest(t *testing.T, proxy *TenantQueryProxy, method, target, auth, contentType string, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(rec, req)
	return rec
}

func TestTenantQueryProxyEnforcementEndToEnd(t *testing.T) {
	proxy, _, up, scope := newProxyFixture(t, http.StatusOK)
	// GET success: path preserved, canonical matcher injected, upstream bearer
	// token never forwarded.
	rec := proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d body=%s", rec.Code, rec.Body.String())
	}
	if up.path != "/api/v1/query" || !strings.Contains(up.query, `query=up%7BtenantId%3D%22tenant-a%22%7D`) {
		t.Fatalf("upstream request wrong: path=%q query=%q", up.path, up.query)
	}
	if up.auth != "" {
		t.Fatalf("proxy bearer token must not be forwarded upstream, got %q", up.auth)
	}
	if scope.calls != 1 {
		t.Fatalf("scope calls = %d", scope.calls)
	}
	// POST form success for Loki with existing braces rewritten.
	rec = proxyRequest(t, proxy, http.MethodPost, "/tenants/tenant-a/loki/loki/api/v1/query_range", "Bearer proxy-token", "application/x-www-form-urlencoded", "query="+url.QueryEscape(`{app="web"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST status = %d body=%s", rec.Code, rec.Body.String())
	}
	if up.method != http.MethodPost || up.path != "/loki/api/v1/query_range" || !strings.Contains(up.body, `tenantId%3D%22tenant-a%22`) {
		t.Fatalf("upstream POST wrong: method=%s path=%s body=%s", up.method, up.path, up.body)
	}
	// Tempo q parameter.
	rec = proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/tempo/api/search?q="+url.QueryEscape(`{ .service.name = "api" }`), "Bearer proxy-token", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("tempo status = %d", rec.Code)
	}
	if !strings.Contains(up.query, "tenantId") {
		t.Fatalf("tempo query not scoped: %q", up.query)
	}

	denied := []struct {
		name        string
		method      string
		target      string
		auth        string
		contentType string
		body        string
		wantStatus  int
		wantCode    string
	}{
		{"missing token", http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "", "", "", 401, "Unauthorized"},
		{"wrong token", http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer wrong", "", "", 401, "Unauthorized"},
		{"non-bearer scheme", http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Basic abc", "", "", 401, "Unauthorized"},
		{"traversal path", http.MethodGet, "/tenants/tenant-a/prometheus/../tenant-b/api/v1/query?query=up", "Bearer proxy-token", "", "", 400, "QueryRejected"},
		{"encoded slash path", http.MethodGet, "/tenants/tenant-a/prometheus/a%2fb?query=up", "Bearer proxy-token", "", "", 400, "QueryRejected"},
		{"double slash", http.MethodGet, "/tenants/tenant-a/prometheus//api?query=up", "Bearer proxy-token", "", "", 400, "QueryRejected"},
		{"wrong prefix", http.MethodGet, "/api/v1/query?query=up", "Bearer proxy-token", "", "", 400, "BadRequest"},
		{"invalid tenant path", http.MethodGet, "/tenants/bad%20tenant/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", "", 400, "QueryRejected"},
		{"unknown backend", http.MethodGet, "/tenants/tenant-a/thanos/api/v1/query?query=up", "Bearer proxy-token", "", "", 400, "QueryRejected"},
		{"unknown tenant scope", http.MethodGet, "/tenants/tenant-x/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", "", 403, "Forbidden"},
		{"cross tenant label", http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=" + url.QueryEscape(`up{tenantId="tenant-b"}`), "Bearer proxy-token", "", "", 403, "Forbidden"},
		{"cross tenant regex", http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=" + url.QueryEscape(`up{tenantId=~"tenant-.*"}`), "Bearer proxy-token", "", "", 403, "Forbidden"},
		{"missing query param", http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?time=1", "Bearer proxy-token", "", "", 400, "QueryRejected"},
		{"method not allowed", http.MethodDelete, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", "", 405, "MethodNotAllowed"},
		{"post wrong content type", http.MethodPost, "/tenants/tenant-a/prometheus/api/v1/query", "Bearer proxy-token", "application/json", `{"query":"up"}`, 400, "QueryRejected"},
		{"post invalid form", http.MethodPost, "/tenants/tenant-a/prometheus/api/v1/query", "Bearer proxy-token", "application/x-www-form-urlencoded", "query=%zz", 400, "QueryRejected"},
		{"post missing query", http.MethodPost, "/tenants/tenant-a/prometheus/api/v1/query", "Bearer proxy-token", "application/x-www-form-urlencoded", "time=1", 400, "QueryRejected"},
	}
	for _, tt := range denied {
		t.Run(tt.name, func(t *testing.T) {
			rec := proxyRequest(t, proxy, tt.method, tt.target, tt.auth, tt.contentType, tt.body)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			var pe proxyError
			_ = json.Unmarshal(rec.Body.Bytes(), &pe)
			if pe.Code != tt.wantCode || pe.RequestId == "" {
				t.Fatalf("error body = %+v, want code %q", pe, tt.wantCode)
			}
			if rec.Header().Get("X-Request-Id") == "" {
				t.Fatal("X-Request-Id header missing")
			}
		})
	}
	// Scope mismatch and unavailable.
	scope.err = ErrScopeUnavailable
	if rec := proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", ""); rec.Code != 503 {
		t.Fatalf("scope unavailable status = %d", rec.Code)
	}
	scope.err = ErrTenantForbidden
	if rec := proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", ""); rec.Code != 403 {
		t.Fatalf("scope forbidden status = %d", rec.Code)
	}
	scope.err = nil
	scope.tenants["tenant-a"] = TenantScopeInfo{TenantId: "tenant-b"}
	if rec := proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", ""); rec.Code != 403 {
		t.Fatalf("scope mismatch status = %d", rec.Code)
	}
	scope.tenants["tenant-a"] = TenantScopeInfo{TenantId: "tenant-a"}
	// Backend not configured -> 503.
	unconfigured := NewTenantQueryProxy(ProxyConfig{
		Backends: map[string]string{}, Token: StaticTokenProvider{TokenValue: "proxy-token"},
		Scope: scope, Metrics: testMetrics(),
	})
	if rec := proxyRequest(t, unconfigured, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", ""); rec.Code != 503 {
		t.Fatalf("unconfigured backend status = %d", rec.Code)
	}
	// Missing scope client -> 503; token provider error -> 401.
	noScope := NewTenantQueryProxy(ProxyConfig{Backends: map[string]string{ComponentPrometheus: "https://x"}, Token: StaticTokenProvider{TokenValue: "proxy-token"}})
	if rec := proxyRequest(t, noScope, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", ""); rec.Code != 503 {
		t.Fatalf("missing scope status = %d", rec.Code)
	}
	if rec := proxyRequest(t, NewTenantQueryProxy(ProxyConfig{Backends: map[string]string{ComponentPrometheus: "https://x"}, Scope: scope}), http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer anything", "", ""); rec.Code != 401 {
		t.Fatalf("missing token provider status = %d", rec.Code)
	}
	// Oversized body -> 400.
	small := NewTenantQueryProxy(ProxyConfig{Backends: map[string]string{ComponentPrometheus: "https://x"}, Token: StaticTokenProvider{TokenValue: "proxy-token"}, Scope: scope, MaxBodyBytes: 4})
	if rec := proxyRequest(t, small, http.MethodPost, "/tenants/tenant-a/prometheus/api/v1/query", "Bearer proxy-token", "application/x-www-form-urlencoded", "query=up"); rec.Code != 400 {
		t.Fatalf("oversized body status = %d", rec.Code)
	}
}

func TestTenantQueryProxyUpstreamErrors(t *testing.T) {
	proxy, _, _, _ := newProxyFixture(t, http.StatusInternalServerError)
	rec := proxyRequest(t, proxy, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("upstream 500 status = %d", rec.Code)
	}
	// Unreachable upstream -> 502.
	dead := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	p := NewTenantQueryProxy(ProxyConfig{
		Backends: map[string]string{ComponentPrometheus: deadURL},
		Token:    StaticTokenProvider{TokenValue: "proxy-token"},
		Scope:    &fakeScopeClient{tenants: map[string]TenantScopeInfo{"tenant-a": {TenantId: "tenant-a"}}},
		Client:   &http.Client{Timeout: 200 * time.Millisecond, Transport: &http.Transport{TLSClientConfig: mustTLSConfig(t)}},
		Metrics:  testMetrics(),
	})
	if rec := proxyRequest(t, p, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("unreachable upstream status = %d body=%s", rec.Code, rec.Body.String())
	}
	// Invalid configured backend URL -> 502 or request error.
	badBase := NewTenantQueryProxy(ProxyConfig{
		Backends: map[string]string{ComponentPrometheus: "://bad"},
		Token:    StaticTokenProvider{TokenValue: "proxy-token"},
		Scope:    &fakeScopeClient{tenants: map[string]TenantScopeInfo{"tenant-a": {TenantId: "tenant-a"}}},
		Client:   http.DefaultClient,
	})
	rec = proxyRequest(t, badBase, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", "")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("invalid backend URL status = %d body=%s", rec.Code, rec.Body.String())
	}
	// Default upstream client path (Config.Client nil) - unreachable.
	noClient := NewTenantQueryProxy(ProxyConfig{
		Backends:  map[string]string{ComponentPrometheus: deadURL},
		Token:     StaticTokenProvider{TokenValue: "proxy-token"},
		Scope:     &fakeScopeClient{tenants: map[string]TenantScopeInfo{"tenant-a": {TenantId: "tenant-a"}}},
		TLSConfig: mustTLSConfig(t),
		Metrics:   testMetrics(),
	})
	if rec := proxyRequest(t, noClient, http.MethodGet, "/tenants/tenant-a/prometheus/api/v1/query?query=up", "Bearer proxy-token", "", ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("default client unreachable status = %d", rec.Code)
	}
}

func TestHTTPScopeClient(t *testing.T) {
	if _, err := NewHTTPScopeClient("http://tenancy", "token", nil, time.Second); err == nil {
		t.Fatal("http scope URL must be rejected")
	}
	if _, err := NewHTTPScopeClient("https://tenancy.internal", "token", nil, 0); err != nil {
		t.Fatalf("valid scope URL rejected: %v", err)
	}
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tenants/missing/scope"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasSuffix(r.URL.Path, "/tenants/forbidden/scope"):
			w.WriteHeader(http.StatusForbidden)
		case strings.HasSuffix(r.URL.Path, "/tenants/boom/scope"):
			w.WriteHeader(http.StatusInternalServerError)
		case strings.HasSuffix(r.URL.Path, "/tenants/mismatch/scope"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"tenantId": "other", "namespaces": []string{"x"}})
		default:
			if r.Header.Get("Authorization") != "Bearer scope-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"tenantId": "tenant-a", "namespaces": []string{"ns-a"}})
		}
	})
	tlsCfg, err := TLSConfigWithCA(caPEM)
	if err != nil {
		t.Fatalf("TLSConfigWithCA: %v", err)
	}
	client, err := NewHTTPScopeClient(srv.URL, "scope-token", tlsCfg, time.Second)
	if err != nil {
		t.Fatalf("scope client: %v", err)
	}
	info, err := client.TenantScope(context.Background(), "tenant-a")
	if err != nil || info.TenantId != "tenant-a" || len(info.Namespaces) != 1 {
		t.Fatalf("scope success: %+v err=%v", info, err)
	}
	if _, err := client.TenantScope(context.Background(), "missing"); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("404 error = %v", err)
	}
	if _, err := client.TenantScope(context.Background(), "forbidden"); !errors.Is(err, ErrTenantForbidden) {
		t.Fatalf("403 error = %v", err)
	}
	if _, err := client.TenantScope(context.Background(), "boom"); !errors.Is(err, ErrScopeUnavailable) {
		t.Fatalf("500 error = %v", err)
	}
	if _, err := client.TenantScope(context.Background(), "mismatch"); !errors.Is(err, ErrTenantForbidden) {
		t.Fatalf("mismatch error = %v", err)
	}
	if _, err := client.TenantScope(context.Background(), "bad tenant"); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("invalid tenant error = %v", err)
	}
	// Response without tenantId gets filled from path.
	srvNoID, noIDCA := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"namespaces":["ns"]}`))
	})
	cfg, _ := TLSConfigWithCA(noIDCA)
	c2, _ := NewHTTPScopeClient(srvNoID.URL, "t", cfg, time.Second)
	info, err = c2.TenantScope(context.Background(), "tenant-a")
	if err != nil || info.TenantId != "tenant-a" {
		t.Fatalf("scope without tenantId: %+v err=%v", info, err)
	}
	// Nil client / network error.
	if _, err := (&HTTPScopeClient{}).TenantScope(context.Background(), "tenant-a"); !errors.Is(err, ErrScopeUnavailable) {
		t.Fatalf("nil client error = %v", err)
	}
	badClient, _ := NewHTTPScopeClient("https://127.0.0.1:1", "t", tlsCfg, 100*time.Millisecond)
	if _, err := badClient.TenantScope(context.Background(), "tenant-a"); !errors.Is(err, ErrScopeUnavailable) {
		t.Fatalf("network error = %v", err)
	}
}
