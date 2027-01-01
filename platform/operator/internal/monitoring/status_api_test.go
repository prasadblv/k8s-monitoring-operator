package monitoring

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func TestKubeStatusProvider(t *testing.T) {
	ctx := context.Background()
	// Zero stacks -> Unknown and condition.
	empty := &KubeStatusProvider{Reader: newFakeClient()}
	resp, err := empty.MonitoringStatus(ctx)
	if err != nil {
		t.Fatalf("empty status: %v", err)
	}
	if resp.StackStatus != "Unknown" || len(resp.Stacks) != 0 || len(resp.Conditions) != 1 {
		t.Fatalf("empty status wrong: %+v", resp)
	}
	// Multiple stacks: sorted, aggregated Degraded if any Failed, endpoints mapped.
	ready := managedStack("b-stack", "ns-b")
	ready.Status.Phase = "Ready"
	ready.Status.GrafanaEndpoint = "https://grafana"
	ready.Status.PrometheusEndpoint = "https://prom"
	ready.Status.LokiEndpoint = "https://loki"
	ready.Status.TempoEndpoint = "https://tempo"
	ready.Status.Conditions = []v1alpha1.OperatorCondition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Reconciled"}}
	failed := managedStack("a-stack", "ns-a")
	failed.Status.Phase = "Failed"
	failed.Status.Conditions = []v1alpha1.OperatorCondition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "ValidationFailed"}}
	cl := newFakeClient(ready, failed)
	provider := &KubeStatusProvider{Reader: cl}
	resp, err = provider.MonitoringStatus(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if resp.StackStatus != "Degraded" || len(resp.Stacks) != 2 {
		t.Fatalf("aggregate status wrong: %+v", resp)
	}
	if resp.Stacks[0].Name != "a-stack" || resp.Stacks[0].Ready || resp.Stacks[0].Mode != "managed" {
		t.Fatalf("stack ordering/fields wrong: %+v", resp.Stacks)
	}
	if !resp.Stacks[1].Ready || resp.Stacks[1].Endpoints["grafana"] != "https://grafana" || resp.Stacks[1].Endpoints["prometheus"] != "https://prom" {
		t.Fatalf("endpoint mapping wrong: %+v", resp.Stacks[1])
	}
	if len(resp.Conditions) != 2 {
		t.Fatalf("conditions not aggregated: %+v", resp.Conditions)
	}
	// Pending aggregate.
	pending := managedStack("c-stack", "ns-c")
	pending.Status.Phase = "Pending"
	resp, err = (&KubeStatusProvider{Reader: newFakeClient(ready, pending)}).MonitoringStatus(ctx)
	if err != nil || resp.StackStatus != "Pending" {
		t.Fatalf("pending aggregate: %+v err=%v", resp, err)
	}
	// Bound behaviour > 200 stacks returns ErrTooManyStacks.
	objs := make([]client.Object, 0, 201)
	for i := 0; i < 201; i++ {
		objs = append(objs, managedStack(fmt.Sprintf("stack-%03d", i), "ns"))
	}
	big := &KubeStatusProvider{Reader: newFakeClient(objs...)}
	if _, err := big.MonitoringStatus(ctx); !errors.Is(err, ErrTooManyStacks) {
		t.Fatalf("expected ErrTooManyStacks, got %v", err)
	}
	if resp, err := (&KubeStatusProvider{Reader: newFakeClient(objs[:200]...), MaxStacks: 200}).MonitoringStatus(ctx); err != nil || len(resp.Stacks) != 200 {
		t.Fatalf("200 stacks should be allowed: err=%v", err)
	}
	if _, err := (&KubeStatusProvider{}).MonitoringStatus(ctx); err == nil {
		t.Fatal("nil provider reader must fail")
	}
}

func TestStatusAPIHandlerAuthFailClosed(t *testing.T) {
	okResp := &MonitoringStatusResponse{
		StackStatus: "Ready",
		Stacks:      []StatusStackEntry{{Name: "stack-a", Mode: "managed", Ready: true, Endpoints: map[string]string{"prometheus": "https://prom"}}},
		Conditions:  []v1alpha1.OperatorCondition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Reconciled"}},
	}
	tests := []struct {
		name       string
		authorizer StatusAuthorizer
		provider   StatusProvider
		header     string
		method     string
		wantStatus int
		wantCode   string
	}{
		{"authorized success", &fakeStatusAuthorizer{user: "u1"}, &fakeStatusProvider{resp: okResp}, "Bearer tok", http.MethodGet, 200, ""},
		{"unauthenticated", &fakeStatusAuthorizer{err: ErrStatusUnauthenticated}, &fakeStatusProvider{resp: okResp}, "", http.MethodGet, 401, "Unauthorized"},
		{"forbidden", &fakeStatusAuthorizer{err: ErrStatusForbidden}, &fakeStatusProvider{resp: okResp}, "Bearer tok", http.MethodGet, 403, "Forbidden"},
		{"auth backend unavailable", &fakeStatusAuthorizer{err: ErrStatusAuthUnavailable}, &fakeStatusProvider{resp: okResp}, "Bearer tok", http.MethodGet, 503, "AuthUnavailable"},
		{"provider nil", &fakeStatusAuthorizer{}, nil, "Bearer tok", http.MethodGet, 503, "StatusUnavailable"},
		{"provider error", &fakeStatusAuthorizer{}, &fakeStatusProvider{err: errors.New("boom")}, "Bearer tok", http.MethodGet, 503, "StatusUnavailable"},
		{"provider nil response", &fakeStatusAuthorizer{}, &fakeStatusProvider{}, "Bearer tok", http.MethodGet, 503, "StatusUnavailable"},
		{"too many stacks", &fakeStatusAuthorizer{}, &fakeStatusProvider{err: ErrTooManyStacks}, "Bearer tok", http.MethodGet, 503, "TooManyStacks"},
		{"method not allowed", &fakeStatusAuthorizer{}, &fakeStatusProvider{resp: okResp}, "Bearer tok", http.MethodPost, 405, "MethodNotAllowed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := NewStatusAPI(tt.provider, tt.authorizer, testMetrics())
			req := httptest.NewRequest(tt.method, StatusAPIPath, nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			rec := httptest.NewRecorder()
			api.Handler().ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if rec.Header().Get("X-Request-Id") == "" {
				t.Fatal("X-Request-Id missing")
			}
			if tt.wantCode != "" {
				var er StatusErrorResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &er); err != nil {
					t.Fatalf("decode error body: %v", err)
				}
				if er.Code != tt.wantCode || er.RequestId == "" || er.Message == "" {
					t.Fatalf("error body = %+v", er)
				}
				if tt.wantCode == "TooManyStacks" && er.Message != TooManyStacksMessage {
					t.Fatalf("TooManyStacks message = %q", er.Message)
				}
			} else {
				var got MonitoringStatusResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("decode success body: %v", err)
				}
				if got.StackStatus != "Ready" || len(got.Stacks) != 1 || len(got.Conditions) != 1 {
					t.Fatalf("response body = %+v", got)
				}
			}
		})
	}
	// Default authorizer is DenyAll fail-closed.
	api := NewStatusAPI(&fakeStatusProvider{resp: okResp}, nil, nil)
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, StatusAPIPath, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("deny-all without credentials = %d, want 401", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("deny-all with credentials = %d, want 403", rec.Code)
	}
	// Nil response slices are normalized to empty arrays.
	api = NewStatusAPI(&fakeStatusProvider{resp: &MonitoringStatusResponse{StackStatus: "Unknown"}}, &fakeStatusAuthorizer{}, testMetrics())
	rec = httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, StatusAPIPath, nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"stacks":[]`) || !strings.Contains(rec.Body.String(), `"conditions":[]`) {
		t.Fatalf("empty arrays not normalized: %s", rec.Body.String())
	}
}

func TestKubeStatusAuthorizer(t *testing.T) {
	ctx := context.Background()
	newAuthorizer := func(authStatus *authv1.TokenReviewStatus, authErr error, allowed bool, sarErr error, capture *authorizationv1.SubjectAccessReview) (*KubeStatusAuthorizer, *k8sfake.Clientset) {
		cs := k8sfake.NewSimpleClientset()
		cs.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			if authErr != nil {
				return true, nil, authErr
			}
			return true, &authv1.TokenReview{
				Status: *authStatus,
			}, nil
		})
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			if sarErr != nil {
				return true, nil, sarErr
			}
			sar, _ := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
			if capture != nil {
				*capture = *sar
			}
			return true, &authorizationv1.SubjectAccessReview{Status: authorizationv1.SubjectAccessReviewStatus{Allowed: allowed}}, nil
		})
		return NewKubeStatusAuthorizer(cs), cs
	}
	authOK := &authv1.TokenReviewStatus{
		Authenticated: true,
		User: authv1.UserInfo{
			Username: "system:serviceaccount:monitoring-system:u7",
			Groups:   []string{"system:serviceaccounts", "grp"},
			Extra:    map[string]authv1.ExtraValue{"extra": {"v"}},
		},
	}
	var captured authorizationv1.SubjectAccessReview
	authz, _ := newAuthorizer(authOK, nil, true, nil, &captured)
	req := httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
	req.Header.Set("Authorization", "Bearer tok")
	user, err := authz.Authorize(ctx, req)
	if err != nil || user != "system:serviceaccount:monitoring-system:u7" {
		t.Fatalf("authorized user = %q err=%v", user, err)
	}
	ra := captured.Spec.ResourceAttributes
	if ra == nil || ra.Group != "monitoring.platform.io" || ra.Resource != "monitoringstacks" || ra.Verb != "list" || ra.Name != "" {
		t.Fatalf("SAR resource attributes wrong: %+v", ra)
	}
	if len(captured.Spec.Groups) != 2 || captured.Spec.Extra["extra"][0] != "v" {
		t.Fatalf("SAR user copies wrong: %+v", captured.Spec)
	}
	// Missing/invalid bearer header -> 401 (token review never called).
	for _, header := range []string{"", "Basic abc", "Bearer   "} {
		req := httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		if _, err := authz.Authorize(ctx, req); !errors.Is(err, ErrStatusUnauthenticated) {
			t.Fatalf("header %q error = %v", header, err)
		}
	}
	validReq := httptest.NewRequest(http.MethodGet, StatusAPIPath, nil)
	validReq.Header.Set("Authorization", "Bearer tok")
	if _, err := (&KubeStatusAuthorizer{}).Authorize(ctx, validReq); !errors.Is(err, ErrStatusAuthUnavailable) {
		t.Fatalf("nil client error = %v", err)
	}
	// Unauthenticated token -> 401.
	authz, _ = newAuthorizer(&authv1.TokenReviewStatus{Authenticated: false}, nil, true, nil, nil)
	if _, err := authz.Authorize(ctx, validReq); !errors.Is(err, ErrStatusUnauthenticated) {
		t.Fatalf("unauthenticated error = %v", err)
	}
	// TokenReview error -> 503.
	authz, _ = newAuthorizer(nil, errors.New("api down"), true, nil, nil)
	if _, err := authz.Authorize(ctx, validReq); !errors.Is(err, ErrStatusAuthUnavailable) {
		t.Fatalf("tokenreview error = %v", err)
	}
	// SAR denied -> 403.
	authz, _ = newAuthorizer(authOK, nil, false, nil, nil)
	if _, err := authz.Authorize(ctx, validReq); !errors.Is(err, ErrStatusForbidden) {
		t.Fatalf("SAR denied error = %v", err)
	}
	// SAR backend error -> 503.
	authz, _ = newAuthorizer(authOK, nil, false, errors.New("sar down"), nil)
	if _, err := authz.Authorize(ctx, validReq); !errors.Is(err, ErrStatusAuthUnavailable) {
		t.Fatalf("SAR error = %v", err)
	}
	// Timeout defaults applied.
	a := NewKubeStatusAuthorizer(k8sfake.NewSimpleClientset())
	if a.Timeout != DefaultAuthTimeout {
		t.Fatalf("default auth timeout = %v", a.Timeout)
	}
}

func TestStatusCertManagerAndTLSServing(t *testing.T) {
	ctx := context.Background()
	fake := newFakeClient()
	certMgr, err := NewStatusCertManager(fake, "", nil, false, nil)
	if err != nil {
		t.Fatalf("NewStatusCertManager: %v", err)
	}
	if certMgr.Ready() {
		t.Fatal("cert manager must not be ready before Ensure")
	}
	if _, gerr := certMgr.GetCertificate(nil); gerr == nil {
		t.Fatal("missing certificate must be refused")
	}
	bundle, err := certMgr.Ensure(ctx)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	requiredSANs := []string{
		"monitoring-stack-manager",
		"monitoring-stack-manager.monitoring-system",
		"monitoring-stack-manager.monitoring-system.svc",
		"monitoring-stack-manager.monitoring-system.svc.cluster.local",
	}
	for _, want := range requiredSANs {
		found := false
		for _, got := range bundle.DNSNames {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("status cert SAN %q missing from %v", want, bundle.DNSNames)
		}
	}
	sec := &corev1.Secret{}
	if err := fake.Get(ctx, types.NamespacedName{Namespace: "monitoring-system", Name: "operator-stack-tls"}, sec); err != nil {
		t.Fatalf("operator-stack-tls Secret missing: %v", err)
	}
	for _, key := range []string{"tls.crt", "tls.key", "ca.crt"} {
		if len(sec.Data[key]) == 0 {
			t.Fatalf("operator-stack-tls missing key %s", key)
		}
	}
	// Serve the status API over TLS using the manager's certificate and verify
	// the SANs with a client trusting the manager CA.
	api := NewStatusAPI(&fakeStatusProvider{resp: &MonitoringStatusResponse{StackStatus: "Ready"}}, &fakeStatusAuthorizer{user: "u"}, testMetrics())
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(bundle.CAPEM) {
		t.Fatal("CA PEM invalid")
	}
	serverTLS := certMgr.TLSConfig()
	serverTLS.GetCertificate = certMgr.GetCertificate
	srv := httptest.NewUnstartedServer(api.Handler())
	srv.TLS = serverTLS
	srv.StartTLS()
	defer srv.Close()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
		ServerName: "monitoring-stack-manager.monitoring-system.svc.cluster.local",
	}}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+StatusAPIPath, nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("TLS request with CA verification failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"stackStatus":"Ready"`) {
		t.Fatalf("TLS status response = %d %s", resp.StatusCode, body)
	}
	// Client without trust fails handshake (TLS verified).
	badClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
	if _, err := badClient.Do(req); err == nil {
		t.Fatal("untrusted client must not complete TLS handshake")
	}
	// Cert-manager option path constructs without error.
	if _, err := NewStatusCertManager(fake, "monitoring-system", nil, true, func() bool { return false }); err != nil {
		t.Fatalf("cert-manager status cert manager: %v", err)
	}
	// Reload adopts the stored bundle.
	if _, err := certMgr.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
}
