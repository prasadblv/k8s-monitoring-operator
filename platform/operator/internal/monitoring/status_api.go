package monitoring

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-logr/logr"
	authv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/certs"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Contract 9 status API constants.
const (
	StatusAPIPath        = "/api/v1/monitoring/status"
	DefaultMaxStacks     = 200
	DefaultAuthTimeout   = 2 * time.Second
	StatusSecretName     = "operator-stack-tls"
	StatusServiceName    = "monitoring-stack-manager"
	TooManyStacksMessage = "monitoring status supports at most 200 stacks; use filtered endpoints/contact platform"
)

var (
	// ErrTooManyStacks signals more than 200 MonitoringStacks exist.
	ErrTooManyStacks = errors.New("too many monitoring stacks")
	// ErrStatusUnauthenticated maps to HTTP 401.
	ErrStatusUnauthenticated = errors.New("unauthenticated")
	// ErrStatusForbidden maps to HTTP 403.
	ErrStatusForbidden = errors.New("forbidden")
	// ErrStatusAuthUnavailable maps to HTTP 503 (fail closed).
	ErrStatusAuthUnavailable = errors.New("authorization backend unavailable")
)

// StatusStackEntry is one stack in the Contract 9 response.
type StatusStackEntry struct {
	Name      string            `json:"name"`
	Mode      string            `json:"mode"`
	Ready     bool              `json:"ready"`
	Endpoints map[string]string `json:"endpoints"`
}

// MonitoringStatusResponse is the Contract 9 response shape.
type MonitoringStatusResponse struct {
	StackStatus string                       `json:"stackStatus"`
	Stacks      []StatusStackEntry           `json:"stacks"`
	Conditions  []v1alpha1.OperatorCondition `json:"conditions"`
}

// StatusErrorResponse is the Contract 9 error shape.
type StatusErrorResponse struct {
	Code      string                 `json:"code"`
	Message   string                 `json:"message"`
	RequestId string                 `json:"requestId"`
	Details   map[string]interface{} `json:"details,omitempty"`
}

// StatusProvider supplies the read-only stack status snapshot.
type StatusProvider interface {
	MonitoringStatus(ctx context.Context) (*MonitoringStatusResponse, error)
}

// KubeStatusProvider builds the status snapshot from the Kubernetes cache
// reader (no live external calls).
type KubeStatusProvider struct {
	Reader    client.Reader
	MaxStacks int
}

// MonitoringStatus implements StatusProvider.
func (p *KubeStatusProvider) MonitoringStatus(ctx context.Context) (*MonitoringStatusResponse, error) {
	if p == nil || p.Reader == nil {
		return nil, fmt.Errorf("status provider has no Kubernetes reader")
	}
	list := &v1alpha1.MonitoringStackList{}
	if err := p.Reader.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list MonitoringStacks: %w", err)
	}
	max := p.MaxStacks
	if max <= 0 {
		max = DefaultMaxStacks
	}
	if len(list.Items) > max {
		return nil, fmt.Errorf("%w: %d stacks exceeds bound %d", ErrTooManyStacks, len(list.Items), max)
	}
	items := append([]v1alpha1.MonitoringStack(nil), list.Items...)
	sort.Slice(items, func(i, j int) bool {
		if items[i].Namespace == items[j].Namespace {
			return items[i].Name < items[j].Name
		}
		return items[i].Namespace < items[j].Namespace
	})
	resp := &MonitoringStatusResponse{
		StackStatus: "Ready",
		Stacks:      make([]StatusStackEntry, 0, len(items)),
		Conditions:  []v1alpha1.OperatorCondition{},
	}
	if len(items) == 0 {
		resp.StackStatus = "Unknown"
		resp.Conditions = append(resp.Conditions, v1alpha1.NewCondition(ConditionReady, metav1.ConditionUnknown, "NoStacks", "no MonitoringStack resources exist", time.Now().UTC()))
		return resp, nil
	}
	anyDegraded := false
	allReady := true
	for i := range items {
		ms := &items[i]
		ready := ms.Status.Phase == "Ready"
		if !ready {
			allReady = false
		}
		if ms.Status.Phase == "Failed" || ms.Status.Phase == "Degraded" {
			anyDegraded = true
		}
		entry := StatusStackEntry{
			Name:      ms.Name,
			Mode:      string(ms.Spec.Mode),
			Ready:     ready,
			Endpoints: map[string]string{},
		}
		if ms.Status.GrafanaEndpoint != "" {
			entry.Endpoints[ComponentGrafana] = ms.Status.GrafanaEndpoint
		}
		if ms.Status.PrometheusEndpoint != "" {
			entry.Endpoints[ComponentPrometheus] = ms.Status.PrometheusEndpoint
		}
		if ms.Status.LokiEndpoint != "" {
			entry.Endpoints[ComponentLoki] = ms.Status.LokiEndpoint
		}
		if ms.Status.TempoEndpoint != "" {
			entry.Endpoints[ComponentTempo] = ms.Status.TempoEndpoint
		}
		resp.Stacks = append(resp.Stacks, entry)
		for _, c := range ms.Status.Conditions {
			resp.Conditions = append(resp.Conditions, *c.DeepCopy())
		}
	}
	switch {
	case anyDegraded:
		resp.StackStatus = "Degraded"
	case allReady:
		resp.StackStatus = "Ready"
	default:
		resp.StackStatus = "Pending"
	}
	return resp, nil
}

// StatusAuthorizer authenticates and authorizes a Contract 9 request.
type StatusAuthorizer interface {
	Authorize(ctx context.Context, r *http.Request) (string, error)
}

// DenyAllStatusAuthorizer denies every request fail-closed and is the default.
type DenyAllStatusAuthorizer struct{}

// Authorize implements StatusAuthorizer.
func (DenyAllStatusAuthorizer) Authorize(_ context.Context, r *http.Request) (string, error) {
	if _, err := statusBearerToken(r); err != nil {
		return "", err
	}
	return "", fmt.Errorf("%w: authorization is denied by default", ErrStatusForbidden)
}

// KubeStatusAuthorizer authenticates bearer/OIDC tokens via Kubernetes
// TokenReview and authorizes cluster-wide MonitoringStack list via
// SubjectAccessReview. Every backend error fails closed (503).
type KubeStatusAuthorizer struct {
	Client  kubernetes.Interface
	Timeout time.Duration
}

// NewKubeStatusAuthorizer builds the Kubernetes-backed authorizer.
func NewKubeStatusAuthorizer(c kubernetes.Interface) *KubeStatusAuthorizer {
	return &KubeStatusAuthorizer{Client: c, Timeout: DefaultAuthTimeout}
}

// Authorize implements StatusAuthorizer.
func (a *KubeStatusAuthorizer) Authorize(ctx context.Context, r *http.Request) (string, error) {
	token, err := statusBearerToken(r)
	if err != nil {
		return "", err
	}
	if a == nil || a.Client == nil {
		return "", fmt.Errorf("%w: Kubernetes authorizer is not configured", ErrStatusAuthUnavailable)
	}
	timeout := a.Timeout
	if timeout <= 0 {
		timeout = DefaultAuthTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	review, err := a.Client.AuthenticationV1().TokenReviews().Create(ctx, &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{Token: token},
	}, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("%w: token review failed: %s", ErrStatusAuthUnavailable, observability.Redact(err.Error()))
	}
	if !review.Status.Authenticated {
		return "", fmt.Errorf("%w: token is not authenticated", ErrStatusUnauthenticated)
	}
	username := review.Status.User.Username
	sar := &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   username,
			Groups: append([]string(nil), review.Status.User.Groups...),
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Group:    v1alpha1.GroupVersion.Group,
				Resource: "monitoringstacks",
				Verb:     "list",
			},
		},
	}
	if len(review.Status.User.Extra) > 0 {
		sar.Spec.Extra = make(map[string]authorizationv1.ExtraValue, len(review.Status.User.Extra))
		for k, v := range review.Status.User.Extra {
			sar.Spec.Extra[k] = append([]string(nil), v...)
		}
	}
	res, err := a.Client.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("%w: subject access review failed: %s", ErrStatusAuthUnavailable, observability.Redact(err.Error()))
	}
	if !res.Status.Allowed {
		return "", fmt.Errorf("%w: subject %q is not authorized to list monitoringstacks", ErrStatusForbidden, username)
	}
	return username, nil
}

func statusBearerToken(r *http.Request) (string, error) {
	if r == nil {
		return "", fmt.Errorf("%w: missing request", ErrStatusUnauthenticated)
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return "", fmt.Errorf("%w: missing Authorization bearer token", ErrStatusUnauthenticated)
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
		return "", fmt.Errorf("%w: Authorization must be a Bearer token", ErrStatusUnauthenticated)
	}
	return strings.TrimSpace(parts[1]), nil
}

// StatusAPI serves the Contract 9 read-only status endpoint.
type StatusAPI struct {
	Provider   StatusProvider
	Authorizer StatusAuthorizer
	Metrics    *Metrics
	Logger     logr.Logger
	Clock      ports.Clock
}

// NewStatusAPI builds the status API with fail-closed defaults.
func NewStatusAPI(provider StatusProvider, authorizer StatusAuthorizer, metrics *Metrics) *StatusAPI {
	if authorizer == nil {
		authorizer = DenyAllStatusAuthorizer{}
	}
	return &StatusAPI{Provider: provider, Authorizer: authorizer, Metrics: metrics, Clock: ports.RealClock{}}
}

// Handler returns the HTTP handler for GET /api/v1/monitoring/status.
func (a *StatusAPI) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(StatusAPIPath, a.serveStatus)
	return mux
}

func (a *StatusAPI) serveStatus(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	requestID := observability.RequestIDFromContext(r.Context())
	if requestID == "" {
		requestID = observability.NewID("req")
	}
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("Cache-Control", "no-store")
	code := http.StatusOK
	defer func() {
		if a.Metrics != nil {
			a.Metrics.IncStatusAPI(fmt.Sprintf("%d", code), time.Since(start).Seconds())
		}
	}()
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		code = http.StatusMethodNotAllowed
		writeStatusError(w, code, "MethodNotAllowed", "monitoring status is read-only and accepts GET only", requestID, nil)
		return
	}
	if a.Authorizer == nil {
		code = http.StatusForbidden
		writeStatusError(w, code, "Forbidden", "authorization denied", requestID, nil)
		return
	}
	if _, err := a.Authorizer.Authorize(r.Context(), r); err != nil {
		code = writeStatusAuthError(w, err, requestID)
		if a.Logger.GetSink() != nil {
			a.Logger.Info("monitoring status request rejected", "code", code, "errorKind", observability.Redact(err.Error()))
		}
		return
	}
	if a.Provider == nil {
		code = http.StatusServiceUnavailable
		writeStatusError(w, code, "StatusUnavailable", "monitoring status provider is not configured", requestID, nil)
		return
	}
	resp, err := a.Provider.MonitoringStatus(r.Context())
	if err != nil {
		if errors.Is(err, ErrTooManyStacks) {
			code = http.StatusServiceUnavailable
			if a.Metrics != nil {
				a.Metrics.IncTooManyStacks()
			}
			writeStatusError(w, code, "TooManyStacks", TooManyStacksMessage, requestID, nil)
			return
		}
		code = http.StatusServiceUnavailable
		writeStatusError(w, code, "StatusUnavailable", "monitoring status unavailable: "+observability.Redact(err.Error()), requestID, nil)
		return
	}
	if resp == nil {
		code = http.StatusServiceUnavailable
		writeStatusError(w, code, "StatusUnavailable", "monitoring status returned no data", requestID, nil)
		return
	}
	if resp.Stacks == nil {
		resp.Stacks = []StatusStackEntry{}
	}
	if resp.Conditions == nil {
		resp.Conditions = []v1alpha1.OperatorCondition{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

func writeStatusAuthError(w http.ResponseWriter, err error, requestID string) int {
	switch {
	case errors.Is(err, ErrStatusUnauthenticated):
		writeStatusError(w, http.StatusUnauthorized, "Unauthorized", "authentication required", requestID, nil)
		return http.StatusUnauthorized
	case errors.Is(err, ErrStatusAuthUnavailable):
		writeStatusError(w, http.StatusServiceUnavailable, "AuthUnavailable", "authorization backend unavailable; denied fail closed", requestID, nil)
		return http.StatusServiceUnavailable
	default:
		writeStatusError(w, http.StatusForbidden, "Forbidden", "authorization denied", requestID, nil)
		return http.StatusForbidden
	}
}

func writeStatusError(w http.ResponseWriter, status int, code, message, requestID string, details map[string]interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", requestID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(StatusErrorResponse{
		Code:      code,
		Message:   observability.Redact(message),
		RequestId: requestID,
		Details:   details,
	})
}

// NewStatusCertManager builds the U1 internal/certs manager for the Contract 9
// operator-stack-tls Secret with SANs monitoring-stack-manager,
// monitoring-stack-manager.<namespace>, .svc and .svc.cluster.local (RD-5).
func NewStatusCertManager(client client.Client, namespace string, metrics *observability.Metrics, useCertManager bool, canRotate func() bool) (*certs.Manager, error) {
	if namespace == "" {
		namespace = "monitoring-system"
	}
	return certs.NewManager(certs.Options{
		Name:        StatusSecretName,
		ServiceName: StatusServiceName,
		Namespace:   namespace,
		DNSNames: []string{
			StatusServiceName,
			fmt.Sprintf("%s.%s", StatusServiceName, namespace),
		},
		Clock:              ports.RealClock{},
		Store:              certs.NewKubeStore(client, namespace),
		Metrics:            metrics,
		UseCertManager:     useCertManager,
		CertManagerPresent: certs.DetectCertManager(client),
		CanRotate:          canRotate,
	})
}
