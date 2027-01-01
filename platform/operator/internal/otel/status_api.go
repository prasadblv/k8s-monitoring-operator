package otel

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

// Contract 10 status API constants.
const (
	StatusAPIPath           = "/api/v1/otel/status"
	DefaultMaxPipelines     = 200
	DefaultAuthTimeout      = 2 * time.Second
	StatusSecretName        = "operator-otel-tls"
	StatusServiceName       = "otel-pipeline"
	StatusPodPort           = 8447
	StatusServicePort       = 8443
	TooManyPipelinesMessage = "otel status supports at most 200 pipelines; use filtered endpoints/contact platform"
)

var (
	// ErrTooManyPipelines signals more than 200 OTelCollectors exist.
	ErrTooManyPipelines = errors.New("too many otel pipelines")
	// ErrOtelStatusUnauthenticated maps to HTTP 401.
	ErrOtelStatusUnauthenticated = errors.New("unauthenticated")
	// ErrOtelStatusForbidden maps to HTTP 403.
	ErrOtelStatusForbidden = errors.New("forbidden")
	// ErrOtelStatusUnavailable maps to HTTP 503 (fail closed).
	ErrOtelStatusUnavailable = errors.New("authorization/status backend unavailable")
)

// AdapterStatusSource supplies C10-A1 adapter statuses.
type AdapterStatusSource interface {
	AdapterStatuses() []v1alpha1.AdapterStatus
}

// IngestionMetricsSource supplies aggregate ingestion metrics for the status
// response (defaults to zero when absent).
type IngestionMetricsSource interface {
	IngestionMetrics() v1alpha1.IngestionMetrics
}

// StaticAdapterStatusSource adapts a slice of AdapterStatus values for the
// status API and is used when no live source is registered.
type StaticAdapterStatusSource struct {
	Statuses []v1alpha1.AdapterStatus
}

// AdapterStatuses implements AdapterStatusSource.
func (s StaticAdapterStatusSource) AdapterStatuses() []v1alpha1.AdapterStatus {
	if s.Statuses == nil {
		return []v1alpha1.AdapterStatus{}
	}
	return append([]v1alpha1.AdapterStatus(nil), s.Statuses...)
}

// NewAdapterStatusSource returns an empty status source; callers may register
// live trackers via AdapterStatusCollector.
func NewAdapterStatusSource(metrics *Metrics) AdapterStatusSource {
	return &AdapterStatusCollector{Metrics: metrics}
}

// AdapterStatusCollector aggregates adapter status sources. Live streaming
// adapter managers and CNI/CSI trackers register with it.
type AdapterStatusCollector struct {
	Metrics *Metrics
	sources []AdapterStatusSource
}

// Register adds a source.
func (c *AdapterStatusCollector) Register(s AdapterStatusSource) {
	if s != nil {
		c.sources = append(c.sources, s)
	}
}

// AdapterStatuses returns merged statuses sorted by adapter name.
func (c *AdapterStatusCollector) AdapterStatuses() []v1alpha1.AdapterStatus {
	out := []v1alpha1.AdapterStatus{}
	for _, s := range c.sources {
		out = append(out, s.AdapterStatuses()...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// StatusProvider supplies the read-only pipeline status snapshot.
type StatusProvider interface {
	PipelineStatus(ctx context.Context) (*v1alpha1.OTelPipelineStatusResponse, error)
}

// KubeStatusProvider builds the Contract 10 snapshot from the Kubernetes cache
// reader (no live external calls). It lists at most MaxPipelines (200) objects.
type KubeStatusProvider struct {
	Reader       client.Reader
	MaxPipelines int
	Adapters     AdapterStatusSource
	Ingestion    IngestionMetricsSource
	Clock        ports.Clock
}

func (p *KubeStatusProvider) clock() ports.Clock {
	if p == nil || p.Clock == nil {
		return ports.RealClock{}
	}
	return p.Clock
}

// PipelineStatus implements StatusProvider.
func (p *KubeStatusProvider) PipelineStatus(ctx context.Context) (*v1alpha1.OTelPipelineStatusResponse, error) {
	if p == nil || p.Reader == nil {
		return nil, fmt.Errorf("status provider has no Kubernetes reader")
	}
	list := &v1alpha1.OTelCollectorList{}
	if err := p.Reader.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list OTelCollectors: %w", err)
	}
	max := p.MaxPipelines
	if max <= 0 {
		max = DefaultMaxPipelines
	}
	if len(list.Items) > max {
		return nil, fmt.Errorf("%w: %d pipelines exceeds bound %d", ErrTooManyPipelines, len(list.Items), max)
	}
	items := append([]v1alpha1.OTelCollector(nil), list.Items...)
	sort.Slice(items, func(i, j int) bool {
		if items[i].Namespace == items[j].Namespace {
			return items[i].Name < items[j].Name
		}
		return items[i].Namespace < items[j].Namespace
	})
	resp := &v1alpha1.OTelPipelineStatusResponse{
		PipelineStatus: "Ready",
		Collectors:     make([]v1alpha1.CollectorStatusEntry, 0, len(items)),
		Adapters:       []v1alpha1.AdapterStatus{},
		Conditions:     []v1alpha1.OperatorCondition{},
	}
	if p.Ingestion != nil {
		resp.IngestionMetrics = p.Ingestion.IngestionMetrics()
	}
	if len(items) == 0 {
		resp.PipelineStatus = "Unknown"
		resp.Conditions = append(resp.Conditions, v1alpha1.NewCondition("Ready", metav1.ConditionUnknown, "NoPipelines", "no OTelCollector resources exist", p.clock().Now().UTC()))
		return resp, nil
	}
	anyDegraded, allReady := false, true
	for i := range items {
		c := &items[i]
		ready := c.Status.Phase == "Ready"
		if !ready {
			allReady = false
		}
		if c.Status.Phase == "Degraded" || c.Status.Phase == "Failed" {
			anyDegraded = true
		}
		resp.Collectors = append(resp.Collectors, v1alpha1.CollectorStatusEntry{
			Name: c.Name, Namespace: c.Namespace, Mode: string(c.Spec.Mode), Ready: ready,
		})
		for j := range c.Status.Conditions {
			resp.Conditions = append(resp.Conditions, *c.Status.Conditions[j].DeepCopy())
		}
	}
	switch {
	case anyDegraded:
		resp.PipelineStatus = "Degraded"
	case allReady:
		resp.PipelineStatus = "Ready"
	default:
		resp.PipelineStatus = "Pending"
	}
	if p.Adapters != nil {
		resp.Adapters = p.Adapters.AdapterStatuses()
		if resp.Adapters == nil {
			resp.Adapters = []v1alpha1.AdapterStatus{}
		}
	}
	// Surface failed/unsupported adapter conditions (C10-A1).
	for _, a := range resp.Adapters {
		if a.Status == "Failed" || a.Status == "Unsupported" {
			condType := "AdapterFailed"
			if a.Status == "Unsupported" {
				condType = "AdapterUnsupported"
			}
			resp.Conditions = append(resp.Conditions, v1alpha1.NewCondition(condType, metav1.ConditionFalse, "Adapter"+a.Status, fmt.Sprintf("adapter %s is %s", a.Name, a.Status), p.clock().Now().UTC()))
		}
	}
	return resp, nil
}

// StatusAuthorizer authenticates and authorizes a Contract 10 request.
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
	return "", fmt.Errorf("%w: authorization is denied by default", ErrOtelStatusForbidden)
}

// KubeStatusAuthorizer authenticates bearer/OIDC tokens via Kubernetes
// TokenReview and authorizes cluster-wide OTelCollector list via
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
		return "", fmt.Errorf("%w: Kubernetes authorizer is not configured", ErrOtelStatusUnavailable)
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
		return "", fmt.Errorf("%w: token review failed: %s", ErrOtelStatusUnavailable, observability.Redact(err.Error()))
	}
	if !review.Status.Authenticated {
		return "", fmt.Errorf("%w: token is not authenticated", ErrOtelStatusUnauthenticated)
	}
	username := review.Status.User.Username
	sar := &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   username,
			Groups: append([]string(nil), review.Status.User.Groups...),
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Group:    v1alpha1.GroupVersion.Group,
				Resource: "otelcollectors",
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
		return "", fmt.Errorf("%w: subject access review failed: %s", ErrOtelStatusUnavailable, observability.Redact(err.Error()))
	}
	if !res.Status.Allowed {
		return "", fmt.Errorf("%w: subject %q is not authorized to list otelcollectors", ErrOtelStatusForbidden, username)
	}
	return username, nil
}

func statusBearerToken(r *http.Request) (string, error) {
	if r == nil {
		return "", fmt.Errorf("%w: missing request", ErrOtelStatusUnauthenticated)
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return "", fmt.Errorf("%w: missing Authorization bearer token", ErrOtelStatusUnauthenticated)
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
		return "", fmt.Errorf("%w: Authorization must be a Bearer token", ErrOtelStatusUnauthenticated)
	}
	return strings.TrimSpace(parts[1]), nil
}

// StatusAPI serves the Contract 10 read-only status endpoint.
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

// Handler returns the HTTP handler for GET /api/v1/otel/status.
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
		writeOtelStatusError(w, code, "MethodNotAllowed", "otel status is read-only and accepts GET only", requestID)
		return
	}
	if a.Authorizer == nil {
		code = http.StatusForbidden
		writeOtelStatusError(w, code, "Forbidden", "authorization denied", requestID)
		return
	}
	if _, err := a.Authorizer.Authorize(r.Context(), r); err != nil {
		code = writeOtelStatusAuthError(w, err, requestID)
		if a.Logger.GetSink() != nil {
			a.Logger.Info("otel status request rejected", "code", code, "errorKind", observability.Redact(err.Error()))
		}
		return
	}
	if a.Provider == nil {
		code = http.StatusServiceUnavailable
		writeOtelStatusError(w, code, "StatusUnavailable", "otel status provider is not configured", requestID)
		return
	}
	resp, err := a.Provider.PipelineStatus(r.Context())
	if err != nil {
		code = http.StatusServiceUnavailable
		if errors.Is(err, ErrTooManyPipelines) {
			if a.Metrics != nil {
				a.Metrics.IncTooManyPipelines()
			}
			writeOtelStatusError(w, code, "TooManyPipelines", TooManyPipelinesMessage, requestID)
			return
		}
		writeOtelStatusError(w, code, "StatusUnavailable", "otel status unavailable: "+observability.Redact(err.Error()), requestID)
		return
	}
	if resp == nil {
		code = http.StatusServiceUnavailable
		writeOtelStatusError(w, code, "StatusUnavailable", "otel status returned no data", requestID)
		return
	}
	if resp.Collectors == nil {
		resp.Collectors = []v1alpha1.CollectorStatusEntry{}
	}
	if resp.Conditions == nil {
		resp.Conditions = []v1alpha1.OperatorCondition{}
	}
	if resp.Adapters == nil {
		resp.Adapters = []v1alpha1.AdapterStatus{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

func writeOtelStatusAuthError(w http.ResponseWriter, err error, requestID string) int {
	switch {
	case errors.Is(err, ErrOtelStatusUnauthenticated):
		writeOtelStatusError(w, http.StatusUnauthorized, "Unauthorized", "authentication required", requestID)
		return http.StatusUnauthorized
	case errors.Is(err, ErrOtelStatusUnavailable):
		writeOtelStatusError(w, http.StatusServiceUnavailable, "AuthUnavailable", "authorization backend unavailable; denied fail closed", requestID)
		return http.StatusServiceUnavailable
	default:
		writeOtelStatusError(w, http.StatusForbidden, "Forbidden", "authorization denied", requestID)
		return http.StatusForbidden
	}
}

func writeOtelStatusError(w http.ResponseWriter, status int, code, message, requestID string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", requestID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v1alpha1.OTelStatusErrorResponse{
		Code: code, Message: observability.Redact(message), RequestId: requestID,
	})
}

// NewStatusCertManager builds the U1 internal/certs manager for the Contract
// 10 operator-otel-tls Secret with SANs otel-pipeline, otel-pipeline.<ns>,
// .svc and .svc.cluster.local, plus otel-pipeline.svc[.cluster.local].
func NewStatusCertManager(client client.Client, namespace string, metrics *observability.Metrics, useCertManager bool, canRotate func() bool) (*certs.Manager, error) {
	if namespace == "" {
		namespace = BrokerNamespace
	}
	return certs.NewManager(certs.Options{
		Name:        StatusSecretName,
		ServiceName: StatusServiceName,
		Namespace:   namespace,
		DNSNames: []string{
			StatusServiceName,
			fmt.Sprintf("%s.%s", StatusServiceName, namespace),
			StatusServiceName + ".svc",
			StatusServiceName + ".svc.cluster.local",
		},
		Clock:              ports.RealClock{},
		Store:              certs.NewKubeStore(client, namespace),
		Metrics:            metrics,
		UseCertManager:     useCertManager,
		CertManagerPresent: certs.DetectCertManager(client),
		CanRotate:          canRotate,
	})
}

// NewKafkaCertManager builds the U1 internal/certs manager for the broker
// serving certificate monitoring-kafka-tls with the required SANs.
func NewKafkaCertManager(client client.Client, namespace string, metrics *observability.Metrics, useCertManager bool, canRotate func() bool) (*certs.Manager, error) {
	if namespace == "" {
		namespace = BrokerNamespace
	}
	return certs.NewManager(certs.Options{
		Name:               BrokerTLSSecret,
		ServiceName:        BrokerServiceName,
		Namespace:          namespace,
		DNSNames:           BrokerSANames(namespace),
		Clock:              ports.RealClock{},
		Store:              certs.NewKubeStore(client, namespace),
		Metrics:            metrics,
		UseCertManager:     useCertManager,
		CertManagerPresent: certs.DetectCertManager(client),
		CanRotate:          canRotate,
	})
}
