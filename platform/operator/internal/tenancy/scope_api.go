package tenancy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	authv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Default scope API rate limit: 100 req/s per client with burst 200,
// configurable via TENANCY_API_RATE_LIMIT_RPS.
const (
	DefaultRateLimitRPS   = 100.0
	DefaultRateLimitBurst = 200
	EnvRateLimitRPS       = "TENANCY_API_RATE_LIMIT_RPS"
)

// Scope API sentinel errors.
var (
	// ErrNotFound is returned when a requested tenant or namespace does not exist.
	ErrNotFound = errors.New("not found")
	// ErrUnauthenticated is returned for missing or invalid credentials.
	ErrUnauthenticated = errors.New("unauthenticated")
	// ErrForbiddenScope is returned when authorization or tenant isolation denies the request.
	ErrForbiddenScope = errors.New("forbidden")
	// ErrAuthorizerUnavailable is returned when the authorization backend cannot be reached.
	ErrAuthorizerUnavailable = errors.New("authorizer unavailable")
)

// TenantStatusSummary is one tenant entry in the Contract 8 response.
type TenantStatusSummary struct {
	Name       string   `json:"name"`
	Namespaces []string `json:"namespaces"`
}

// NamespaceMappingSummary is one mapping entry in the Contract 8 response.
type NamespaceMappingSummary struct {
	Namespace string `json:"namespace"`
	TenantId  string `json:"tenantId"`
}

// TenancyStatusResponse is the Contract 8 TenancyManager status metadata shape.
type TenancyStatusResponse struct {
	TenantStatus      string                       `json:"tenantStatus"`
	Tenants           []TenantStatusSummary        `json:"tenants"`
	NamespaceMappings []NamespaceMappingSummary    `json:"namespaceMappings"`
	Conditions        []v1alpha1.OperatorCondition `json:"conditions"`
}

// NamespaceOwnershipResponse is the Contract 22 namespace ownership shape.
type NamespaceOwnershipResponse struct {
	Namespace string                 `json:"namespace"`
	TenantId  string                 `json:"tenantId"`
	Owned     bool                   `json:"owned"`
	Quotas    map[string]interface{} `json:"quotas"`
	Labels    map[string]string      `json:"labels,omitempty"`
}

// RetentionScope is the Contract 26 retention shape.
type RetentionScope struct {
	MetricsDays int32 `json:"metricsDays"`
	LogsDays    int32 `json:"logsDays"`
	TracesDays  int32 `json:"tracesDays"`
}

// DeletionScope is the Contract 26 deletion shape.
type DeletionScope struct {
	Requested bool   `json:"requested"`
	Status    string `json:"status"`
}

// TenantScopeResponse is the Contract 26 tenant scope shape.
type TenantScopeResponse struct {
	TenantId           string         `json:"tenantId"`
	Namespaces         []string       `json:"namespaces"`
	Retention          RetentionScope `json:"retention"`
	Deletion           DeletionScope  `json:"deletion"`
	DataClassification []string       `json:"dataClassification"`
}

// ScopeProvider supplies read-only tenancy data for Contracts 8, 22 and 26.
type ScopeProvider interface {
	TenancyStatus(ctx context.Context) (*TenancyStatusResponse, error)
	NamespaceOwnership(ctx context.Context, namespace string) (*NamespaceOwnershipResponse, error)
	TenantScope(ctx context.Context, tenantId string) (*TenantScopeResponse, error)
}

// KubeScopeProvider is the Kubernetes-backed ScopeProvider.
type KubeScopeProvider struct {
	Reader client.Reader
}

// NewKubeScopeProvider constructs a Kubernetes-backed provider.
func NewKubeScopeProvider(reader client.Reader) *KubeScopeProvider {
	return &KubeScopeProvider{Reader: reader}
}

// TenancyStatus implements ScopeProvider (Contract 8).
func (p *KubeScopeProvider) TenancyStatus(ctx context.Context) (*TenancyStatusResponse, error) {
	if p == nil || p.Reader == nil {
		return nil, fmt.Errorf("scope provider has no Kubernetes reader")
	}
	tenantList := &v1alpha1.TenantList{}
	if err := p.Reader.List(ctx, tenantList); err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}
	mappingList := &v1alpha1.NamespaceMappingList{}
	if err := p.Reader.List(ctx, mappingList); err != nil {
		return nil, fmt.Errorf("list namespace mappings: %w", err)
	}
	sort.Slice(tenantList.Items, func(i, j int) bool { return tenantList.Items[i].Name < tenantList.Items[j].Name })
	sort.Slice(mappingList.Items, func(i, j int) bool { return mappingList.Items[i].Spec.Namespace < mappingList.Items[j].Spec.Namespace })

	out := &TenancyStatusResponse{
		TenantStatus:      "Ready",
		Tenants:           make([]TenantStatusSummary, 0, len(tenantList.Items)),
		NamespaceMappings: make([]NamespaceMappingSummary, 0, len(mappingList.Items)),
		Conditions:        []v1alpha1.OperatorCondition{},
	}
	for i := range tenantList.Items {
		t := &tenantList.Items[i]
		namespaces := append([]string{}, t.Spec.Namespaces...)
		out.Tenants = append(out.Tenants, TenantStatusSummary{Name: t.Name, Namespaces: namespaces})
		if t.Status.Phase == v1alpha1.TenantPhaseFailed {
			out.TenantStatus = "Degraded"
		}
	}
	for i := range mappingList.Items {
		m := &mappingList.Items[i]
		out.NamespaceMappings = append(out.NamespaceMappings, NamespaceMappingSummary{Namespace: m.Spec.Namespace, TenantId: m.Spec.TenantId})
		if m.Status.Status == string(v1alpha1.NamespaceMappingStatusConflict) {
			out.TenantStatus = "Degraded"
		}
	}
	condStatus := metav1.ConditionTrue
	reason := v1alpha1.ReasonReconciled
	message := "tenancy status available"
	if out.TenantStatus != "Ready" {
		condStatus = metav1.ConditionFalse
		reason = "Degraded"
		message = "one or more tenants or namespace mappings are degraded/conflicting"
	}
	out.Conditions = append(out.Conditions, v1alpha1.NewCondition(v1alpha1.ConditionReady, condStatus, reason, message, time.Now().UTC()))
	return out, nil
}

// NamespaceOwnership implements ScopeProvider (Contract 22).
func (p *KubeScopeProvider) NamespaceOwnership(ctx context.Context, namespace string) (*NamespaceOwnershipResponse, error) {
	if p == nil || p.Reader == nil {
		return nil, fmt.Errorf("scope provider has no Kubernetes reader")
	}
	ns := &corev1.Namespace{}
	if err := p.Reader.Get(ctx, client.ObjectKey{Name: namespace}, ns); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: namespace %q", ErrNotFound, namespace)
		}
		return nil, fmt.Errorf("get namespace %q: %w", namespace, err)
	}
	tenantList := &v1alpha1.TenantList{}
	if err := p.Reader.List(ctx, tenantList); err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}
	sort.Slice(tenantList.Items, func(i, j int) bool { return tenantList.Items[i].Name < tenantList.Items[j].Name })
	owner := ""
	owned := false
	for i := range tenantList.Items {
		for _, n := range tenantList.Items[i].Spec.Namespaces {
			if n == namespace {
				owner = tenantList.Items[i].Name
				owned = true
				break
			}
		}
		if owner != "" {
			break
		}
	}
	if owner == "" {
		mappingList := &v1alpha1.NamespaceMappingList{}
		if err := p.Reader.List(ctx, mappingList); err != nil {
			return nil, fmt.Errorf("list namespace mappings: %w", err)
		}
		sort.Slice(mappingList.Items, func(i, j int) bool { return mappingList.Items[i].Name < mappingList.Items[j].Name })
		for i := range mappingList.Items {
			m := &mappingList.Items[i]
			if m.Spec.Namespace != namespace {
				continue
			}
			if m.Status.Status == string(v1alpha1.NamespaceMappingStatusConflict) {
				continue
			}
			owner = m.Spec.TenantId
			owned = m.Spec.MappingType == v1alpha1.NamespaceMappingTypeOwned || m.Spec.OwnedByTenant
			break
		}
	}
	quotas := map[string]interface{}{}
	if owner != "" {
		tenant := &v1alpha1.Tenant{}
		if err := p.Reader.Get(ctx, client.ObjectKey{Name: owner}, tenant); err != nil {
			if !apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("get tenant %q: %w", owner, err)
			}
		} else if q := tenant.Spec.Quotas; q != nil {
			if q.CPU != "" {
				quotas["cpu"] = q.CPU
			}
			if q.Memory != "" {
				quotas["memory"] = q.Memory
			}
			if q.Pods != nil {
				quotas["pods"] = *q.Pods
			}
			if q.Storage != "" {
				quotas["storage"] = q.Storage
			}
		}
	}
	var labels map[string]string
	if len(ns.Labels) > 0 {
		labels = make(map[string]string, len(ns.Labels))
		for k, v := range ns.Labels {
			labels[k] = v
		}
	}
	return &NamespaceOwnershipResponse{
		Namespace: namespace,
		TenantId:  owner,
		Owned:     owned,
		Quotas:    quotas,
		Labels:    labels,
	}, nil
}

// TenantScope implements ScopeProvider (Contract 26).
func (p *KubeScopeProvider) TenantScope(ctx context.Context, tenantId string) (*TenantScopeResponse, error) {
	if p == nil || p.Reader == nil {
		return nil, fmt.Errorf("scope provider has no Kubernetes reader")
	}
	tenant := &v1alpha1.Tenant{}
	if err := p.Reader.Get(ctx, client.ObjectKey{Name: tenantId}, tenant); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: tenant %q", ErrNotFound, tenantId)
		}
		return nil, fmt.Errorf("get tenant %q: %w", tenantId, err)
	}
	namespaces := append([]string{}, tenant.Spec.Namespaces...)
	if len(namespaces) == 0 && len(tenant.Status.Namespaces) > 0 {
		namespaces = append([]string{}, tenant.Status.Namespaces...)
	}
	retention := RetentionOrDefault(tenant.Spec.Retention)
	deletionStatus := tenant.Status.DeletionStatus
	if deletionStatus == "" {
		if tenant.Spec.DeletionRequested {
			deletionStatus = v1alpha1.DeletionStatusRequested
		} else {
			deletionStatus = v1alpha1.DeletionStatusNotRequested
		}
	}
	classes := append([]string{}, tenant.Spec.DataClassification...)
	return &TenantScopeResponse{
		TenantId:   tenant.Name,
		Namespaces: namespaces,
		Retention: RetentionScope{
			MetricsDays: retention.MetricsDays,
			LogsDays:    retention.LogsDays,
			TracesDays:  retention.TracesDays,
		},
		Deletion: DeletionScope{
			Requested: tenant.Spec.DeletionRequested,
			Status:    deletionStatus,
		},
		DataClassification: classes,
	}, nil
}

// Principal is the authenticated subject and its tenant access scope.
type Principal struct {
	Subject    string
	AllTenants bool
	Tenants    []string
}

func principalAllows(p Principal, tenantId string) bool {
	if p.AllTenants {
		return true
	}
	for _, t := range p.Tenants {
		if t == tenantId {
			return true
		}
	}
	return false
}

// ScopeAuthorizer authenticates the request and authorizes access to
// targetTenantId ("" for cluster-wide status). Implementations fail closed.
type ScopeAuthorizer interface {
	Authorize(ctx context.Context, r *http.Request, targetTenantId string) (Principal, error)
}

// DenyAllAuthorizer denies every request fail-closed and is the default.
type DenyAllAuthorizer struct{}

// Authorize implements ScopeAuthorizer.
func (DenyAllAuthorizer) Authorize(_ context.Context, r *http.Request, _ string) (Principal, error) {
	if _, err := bearerToken(r); err != nil {
		return Principal{}, err
	}
	return Principal{}, fmt.Errorf("%w: authorization is denied by default", ErrForbiddenScope)
}

// KubeAuthorizer authenticates bearer tokens with Kubernetes TokenReview and
// authorizes tenancy reads with SubjectAccessReview. Any backend error fails
// closed.
type KubeAuthorizer struct {
	Client kubernetes.Interface
}

// NewKubeAuthorizer constructs a Kubernetes-backed authorizer.
func NewKubeAuthorizer(c kubernetes.Interface) *KubeAuthorizer {
	return &KubeAuthorizer{Client: c}
}

// Authorize implements ScopeAuthorizer.
func (a *KubeAuthorizer) Authorize(ctx context.Context, r *http.Request, targetTenantId string) (Principal, error) {
	token, err := bearerToken(r)
	if err != nil {
		return Principal{}, err
	}
	if a == nil || a.Client == nil {
		return Principal{}, fmt.Errorf("%w: Kubernetes authorizer is not configured", ErrAuthorizerUnavailable)
	}
	review, err := a.Client.AuthenticationV1().TokenReviews().Create(ctx, &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{Token: token},
	}, metav1.CreateOptions{})
	if err != nil {
		return Principal{}, fmt.Errorf("%w: token review failed: %s", ErrAuthorizerUnavailable, observability.Redact(err.Error()))
	}
	if !review.Status.Authenticated {
		return Principal{}, fmt.Errorf("%w: token is not authenticated", ErrUnauthenticated)
	}
	username := review.Status.User.Username
	sar := &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   username,
			Groups: append([]string(nil), review.Status.User.Groups...),
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Group:    v1alpha1.GroupVersion.Group,
				Resource: "tenants",
				Verb:     "get",
				Name:     targetTenantId,
			},
		},
	}
	if len(review.Status.User.Extra) > 0 {
		sar.Spec.Extra = make(map[string]authorizationv1.ExtraValue, len(review.Status.User.Extra))
		for k, v := range review.Status.User.Extra {
			sar.Spec.Extra[k] = append([]string(nil), v...)
		}
	}
	if targetTenantId == "" {
		sar.Spec.ResourceAttributes.Verb = "list"
		sar.Spec.ResourceAttributes.Name = ""
	}
	res, err := a.Client.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return Principal{}, fmt.Errorf("%w: subject access review failed: %s", ErrAuthorizerUnavailable, observability.Redact(err.Error()))
	}
	if !res.Status.Allowed {
		return Principal{}, fmt.Errorf("%w: subject %q is not authorized for tenant %q", ErrForbiddenScope, username, targetTenantId)
	}
	if targetTenantId == "" {
		return Principal{Subject: username, AllTenants: true}, nil
	}
	return Principal{Subject: username, Tenants: []string{targetTenantId}}, nil
}

func bearerToken(r *http.Request) (string, error) {
	if r == nil {
		return "", fmt.Errorf("%w: missing request credentials", ErrUnauthenticated)
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return "", fmt.Errorf("%w: missing Authorization bearer token", ErrUnauthenticated)
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
		return "", fmt.Errorf("%w: Authorization must be a Bearer token", ErrUnauthenticated)
	}
	return strings.TrimSpace(parts[1]), nil
}

// ScopeErrorResponse is the Contract 8/22/26 error schema.
type ScopeErrorResponse struct {
	Code      string                 `json:"code"`
	Message   string                 `json:"message"`
	RequestId string                 `json:"requestId"`
	Details   map[string]interface{} `json:"details,omitempty"`
}

type bucket struct {
	tokens float64
	last   time.Time
}

type tokenBucketLimiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	now     func() time.Time
	buckets map[string]*bucket
}

func newTokenBucketLimiter(rate float64, burst int, now func() time.Time) *tokenBucketLimiter {
	if rate <= 0 {
		rate = DefaultRateLimitRPS
	}
	if burst <= 0 {
		burst = DefaultRateLimitBurst
	}
	if now == nil {
		now = time.Now
	}
	return &tokenBucketLimiter{rate: rate, burst: float64(burst), now: now, buckets: map[string]*bucket{}}
}

func (l *tokenBucketLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * l.rate
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func clientKey(r *http.Request) string {
	if r == nil {
		return "addr:unknown"
	}
	if token, err := bearerToken(r); err == nil {
		sum := sha256.Sum256([]byte(token))
		return "token:" + hex.EncodeToString(sum[:])
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		return "addr:" + host
	}
	return "addr:" + r.RemoteAddr
}

// ScopeAPI serves the Contract 8/22/26 read-only HTTP API.
type ScopeAPI struct {
	Provider           ScopeProvider
	Authorizer         ScopeAuthorizer
	Metrics            *Metrics
	Clock              ports.Clock
	RateLimitPerSecond float64
	RateLimitBurst     int
	Logger             logr.Logger
}

// NewScopeAPI constructs the scope API with fail-closed defaults: a
// DenyAllAuthorizer and a 100 req/s burst-200 per-client rate limiter
// (configurable with TENANCY_API_RATE_LIMIT_RPS).
func NewScopeAPI(provider ScopeProvider, authorizer ScopeAuthorizer, metrics *Metrics) *ScopeAPI {
	if authorizer == nil {
		authorizer = DenyAllAuthorizer{}
	}
	rate := DefaultRateLimitRPS
	if env := strings.TrimSpace(os.Getenv(EnvRateLimitRPS)); env != "" {
		if v, err := strconv.ParseFloat(env, 64); err == nil && v > 0 {
			rate = v
		}
	}
	return &ScopeAPI{
		Provider:           provider,
		Authorizer:         authorizer,
		Metrics:            metrics,
		Clock:              ports.RealClock{},
		RateLimitPerSecond: rate,
		RateLimitBurst:     DefaultRateLimitBurst,
	}
}

var (
	namespaceNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	tenantIdRE      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
)

func validNamespaceName(s string) bool {
	return s != "" && len(s) <= 63 && namespaceNameRE.MatchString(s)
}

func validTenantId(s string) bool {
	return s != "" && len(s) <= 253 && tenantIdRE.MatchString(s)
}

// Handler builds the HTTP handler for the three Contract 8/22/26 endpoints.
func (a *ScopeAPI) Handler() http.Handler {
	clock := a.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	rate := a.RateLimitPerSecond
	if rate <= 0 {
		rate = DefaultRateLimitRPS
	}
	burst := a.RateLimitBurst
	if burst <= 0 {
		burst = DefaultRateLimitBurst
	}
	limiter := newTokenBucketLimiter(rate, burst, func() time.Time { return clock.Now().UTC() })

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/tenancy/status", func(w http.ResponseWriter, r *http.Request) {
		a.serve(w, r, "/api/v1/tenancy/status", limiter, func(w http.ResponseWriter, r *http.Request, requestID string) string {
			return a.handleStatus(w, r, requestID)
		})
	})
	mux.HandleFunc("/api/v1/tenancy/namespaces/{namespace}/ownership", func(w http.ResponseWriter, r *http.Request) {
		a.serve(w, r, "/api/v1/tenancy/namespaces/{namespace}/ownership", limiter, func(w http.ResponseWriter, r *http.Request, requestID string) string {
			return a.handleOwnership(w, r, requestID, r.PathValue("namespace"))
		})
	})
	mux.HandleFunc("/api/v1/tenancy/tenants/{tenantId}/scope", func(w http.ResponseWriter, r *http.Request) {
		a.serve(w, r, "/api/v1/tenancy/tenants/{tenantId}/scope", limiter, func(w http.ResponseWriter, r *http.Request, requestID string) string {
			return a.handleTenantScope(w, r, requestID, r.PathValue("tenantId"))
		})
	})
	return mux
}

func (a *ScopeAPI) serve(w http.ResponseWriter, r *http.Request, path string, limiter *tokenBucketLimiter, next func(http.ResponseWriter, *http.Request, string) string) {
	start := time.Now()
	requestID := observability.RequestIDFromContext(r.Context())
	if requestID == "" {
		requestID = observability.NewID("req")
	}
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("Cache-Control", "no-store")
	result := "success"
	switch {
	case r.Method != http.MethodGet:
		w.Header().Set("Allow", http.MethodGet)
		writeScopeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "tenancy scope endpoints are read-only and accept GET only", requestID, nil)
		result = "bad_request"
	case !limiter.allow(clientKey(r)):
		a.Metrics.incScopeRateLimited()
		w.Header().Set("Retry-After", "1")
		writeScopeError(w, http.StatusTooManyRequests, "RateLimited", "per-client rate limit exceeded; retry later", requestID, nil)
		result = "rate_limited"
	default:
		result = next(w, r, requestID)
	}
	a.Metrics.incScopeRequest(result, path, time.Since(start).Seconds())
}

func (a *ScopeAPI) handleStatus(w http.ResponseWriter, r *http.Request, requestID string) string {
	ctx := r.Context()
	principal, err := a.authorize(ctx, r, "")
	if err != nil {
		return writeScopeAuthError(w, err, requestID)
	}
	if a.Provider == nil {
		writeScopeError(w, http.StatusServiceUnavailable, "ServiceUnavailable", "tenancy scope provider is not configured", requestID, nil)
		return "error"
	}
	resp, err := a.Provider.TenancyStatus(ctx)
	if err != nil {
		writeScopeError(w, http.StatusServiceUnavailable, "ScopeUnavailable", observability.Redact(err.Error()), requestID, nil)
		return "error"
	}
	if resp == nil {
		writeScopeError(w, http.StatusServiceUnavailable, "ScopeUnavailable", "tenancy status returned no data", requestID, nil)
		return "error"
	}
	writeScopeJSON(w, http.StatusOK, filterStatusResponse(resp, principal))
	return "success"
}

func filterStatusResponse(resp *TenancyStatusResponse, p Principal) *TenancyStatusResponse {
	out := &TenancyStatusResponse{
		TenantStatus:      resp.TenantStatus,
		Tenants:           make([]TenantStatusSummary, 0, len(resp.Tenants)),
		NamespaceMappings: make([]NamespaceMappingSummary, 0, len(resp.NamespaceMappings)),
		Conditions:        append([]v1alpha1.OperatorCondition{}, resp.Conditions...),
	}
	for _, t := range resp.Tenants {
		if p.AllTenants || principalAllows(p, t.Name) {
			out.Tenants = append(out.Tenants, t)
		}
	}
	for _, m := range resp.NamespaceMappings {
		if p.AllTenants || principalAllows(p, m.TenantId) {
			out.NamespaceMappings = append(out.NamespaceMappings, m)
		}
	}
	return out
}

func (a *ScopeAPI) handleOwnership(w http.ResponseWriter, r *http.Request, requestID, namespace string) string {
	if !validNamespaceName(namespace) {
		writeScopeError(w, http.StatusBadRequest, "BadRequest", "namespace path parameter is not a valid Kubernetes namespace name", requestID, nil)
		return "bad_request"
	}
	if a.Provider == nil {
		writeScopeError(w, http.StatusServiceUnavailable, "ServiceUnavailable", "tenancy scope provider is not configured", requestID, nil)
		return "error"
	}
	ctx := r.Context()
	resp, err := a.Provider.NamespaceOwnership(ctx, namespace)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// Authenticate before revealing existence.
			if _, aerr := a.authorize(ctx, r, ""); aerr != nil {
				return writeScopeAuthError(w, aerr, requestID)
			}
			writeScopeError(w, http.StatusNotFound, "NotFound", "namespace ownership not found", requestID, nil)
			return "not_found"
		}
		if _, aerr := a.authorize(ctx, r, ""); aerr != nil {
			return writeScopeAuthError(w, aerr, requestID)
		}
		writeScopeError(w, http.StatusServiceUnavailable, "ScopeUnavailable", observability.Redact(err.Error()), requestID, nil)
		return "error"
	}
	if resp == nil {
		writeScopeError(w, http.StatusServiceUnavailable, "ScopeUnavailable", "namespace ownership returned no data", requestID, nil)
		return "error"
	}
	principal, aerr := a.authorize(ctx, r, resp.TenantId)
	if aerr != nil {
		return writeScopeAuthError(w, aerr, requestID)
	}
	if resp.TenantId != "" && !principalAllows(principal, resp.TenantId) {
		writeScopeError(w, http.StatusForbidden, "Forbidden", "authorization or tenant isolation denied namespace ownership", requestID, nil)
		return "forbidden"
	}
	writeScopeJSON(w, http.StatusOK, resp)
	return "success"
}

func (a *ScopeAPI) handleTenantScope(w http.ResponseWriter, r *http.Request, requestID, tenantId string) string {
	if !validTenantId(tenantId) {
		writeScopeError(w, http.StatusBadRequest, "BadRequest", "tenantId path parameter is not a valid tenant identifier", requestID, nil)
		return "bad_request"
	}
	ctx := r.Context()
	principal, err := a.authorize(ctx, r, tenantId)
	if err != nil {
		return writeScopeAuthError(w, err, requestID)
	}
	if !principalAllows(principal, tenantId) {
		writeScopeError(w, http.StatusForbidden, "Forbidden", "authorization or tenant isolation denied tenant scope", requestID, nil)
		return "forbidden"
	}
	if a.Provider == nil {
		writeScopeError(w, http.StatusServiceUnavailable, "ServiceUnavailable", "tenancy scope provider is not configured", requestID, nil)
		return "error"
	}
	resp, err := a.Provider.TenantScope(ctx, tenantId)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeScopeError(w, http.StatusNotFound, "NotFound", "tenant scope not found", requestID, nil)
			return "not_found"
		}
		writeScopeError(w, http.StatusServiceUnavailable, "ScopeUnavailable", observability.Redact(err.Error()), requestID, nil)
		return "error"
	}
	if resp == nil {
		writeScopeError(w, http.StatusServiceUnavailable, "ScopeUnavailable", "tenant scope returned no data", requestID, nil)
		return "error"
	}
	writeScopeJSON(w, http.StatusOK, resp)
	return "success"
}

func (a *ScopeAPI) authorize(ctx context.Context, r *http.Request, targetTenantId string) (Principal, error) {
	if a.Authorizer == nil {
		return Principal{}, fmt.Errorf("%w: no authorizer configured", ErrForbiddenScope)
	}
	return a.Authorizer.Authorize(ctx, r, targetTenantId)
}

func writeScopeAuthError(w http.ResponseWriter, err error, requestID string) string {
	switch {
	case errors.Is(err, ErrUnauthenticated):
		writeScopeError(w, http.StatusUnauthorized, "Unauthorized", "authentication required: "+observability.Redact(err.Error()), requestID, nil)
		return "unauthorized"
	case errors.Is(err, ErrAuthorizerUnavailable):
		writeScopeError(w, http.StatusServiceUnavailable, "AuthorizerUnavailable", "authorization backend unavailable; denied fail closed: "+observability.Redact(err.Error()), requestID, nil)
		return "error"
	default:
		writeScopeError(w, http.StatusForbidden, "Forbidden", "authorization or tenant isolation denied: "+observability.Redact(err.Error()), requestID, nil)
		return "forbidden"
	}
}

func writeScopeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeScopeError(w http.ResponseWriter, status int, code, message, requestID string, details map[string]interface{}) {
	if requestID == "" {
		requestID = observability.NewID("req")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", requestID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ScopeErrorResponse{
		Code:      code,
		Message:   observability.Redact(message),
		RequestId: requestID,
		Details:   details,
	})
}
