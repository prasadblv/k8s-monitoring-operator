// Package webhook implements the SecurityPolicyEngine admission webhooks,
// Contract 5 SPI evaluation endpoint and Contract 11 status endpoint.
package webhook

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/audit"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
	secpolicymetrics "monitoring.platform.io/operator-core/internal/securitypolicy/metrics"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
	"monitoring.platform.io/operator-core/internal/securitypolicy/status"
)

// Routes served by the U5 webhook server.
const (
	AdmissionPath    = "/api/v1/admission/security-policy"
	EvaluationPrefix = "/api/v1/policies/"
	StatusPath       = "/api/v1/security/policy-status"
	HealthzPath      = "/healthz"
	ReadyzPath       = "/readyz"
	MetricsPath      = "/metrics"
)

// DecisionSink persists audited policy decisions.
type DecisionSink = audit.DecisionSink

// TenantResolver maps a namespace to its tenant UID. ok=false means the
// namespace has no tenant mapping (cluster-scoped policies still evaluate).
type TenantResolver func(namespace string) (tenantID string, ok bool)

// Authorizer gates privileged fields such as allowIncompleteCheck.
type Authorizer interface {
	CanSetAllowIncompleteCheck(ctx context.Context, username string, groups []string) bool
}

// AllowAllAuthorizer permits every principal (used when an upstream
// authenticating proxy already enforces authorization).
type AllowAllAuthorizer struct{}

// CanSetAllowIncompleteCheck always returns true.
func (AllowAllAuthorizer) CanSetAllowIncompleteCheck(context.Context, string, []string) bool {
	return true
}

// DenyAllAuthorizer rejects every principal (fail closed default).
type DenyAllAuthorizer struct{}

// CanSetAllowIncompleteCheck always returns false.
func (DenyAllAuthorizer) CanSetAllowIncompleteCheck(context.Context, string, []string) bool {
	return false
}

// SPIAuthorizer gates the Contract 5 SPI evaluation endpoint (plan Task 3.4):
// only principals with RBAC permission to evaluate the policy may call it.
// Implementations typically map username/groups to a SubjectAccessReview.
type SPIAuthorizer interface {
	CanEvaluate(ctx context.Context, username string, groups []string, policyID string) bool
}

// AllowAllSPIAuthorizer permits every principal. It is the default because
// the endpoint is cluster-internal and mTLS-protected at the transport layer;
// production wiring should replace it with a SubjectAccessReview-backed
// authorizer.
type AllowAllSPIAuthorizer struct{}

// CanEvaluate always returns true.
func (AllowAllSPIAuthorizer) CanEvaluate(context.Context, string, []string, string) bool {
	return true
}

// DenyAllSPIAuthorizer rejects every principal (fail closed).
type DenyAllSPIAuthorizer struct{}

// CanEvaluate always returns false.
func (DenyAllSPIAuthorizer) CanEvaluate(context.Context, string, []string, string) bool {
	return false
}

// ServerOptions configures the webhook Server.
type ServerOptions struct {
	Pipeline        *evaluation.Pipeline
	Cache           *evaluation.PolicyCache
	Wrapper         *evaluation.FailClosedWrapper
	Registry        *spi.Registry
	DecisionSink    DecisionSink
	Authorizer      Authorizer
	SPIAuthorizer   SPIAuthorizer
	TenantResolver  TenantResolver
	AllowIncomplete func(map[string]interface{}) bool
	Clock           ports.Clock
	ClusterID       string
	// WebhookTimeout bounds one admission evaluation (default 10s).
	WebhookTimeout time.Duration
	// DecisionQuerier optionally backs the status endpoint decision list.
	DecisionQuerier status.DecisionQuerier
	// StatusService optionally overrides the Contract 11 status handler.
	StatusService *status.Service
	// MetricsHandler optionally overrides /metrics.
	MetricsHandler http.Handler
	// RequireReadiness makes /readyz fail until the policy cache is synced.
	RequireReadiness bool
	// Metrics optionally records U5 Prometheus metrics (plan Task 9.2).
	Metrics *secpolicymetrics.Metrics
	// Async optionally fans every audited decision out to the Contract 25
	// async topic. It never blocks the admission path.
	Async *status.AsyncPublisher
}

// Server holds the U5 HTTP endpoints and counters.
type Server struct {
	opts   ServerOptions
	mux    *http.ServeMux
	status *status.Service
	ready  atomic.Bool

	admissionsTotal atomic.Int64
	deniedTotal     atomic.Int64
	auditFailTotal  atomic.Int64
	spiCallsTotal   atomic.Int64
}

// NewServer creates the webhook server and routes.
func NewServer(opts ServerOptions) *Server {
	if opts.Clock == nil {
		opts.Clock = ports.RealClock{}
	}
	if opts.Authorizer == nil {
		opts.Authorizer = DenyAllAuthorizer{}
	}
	if opts.SPIAuthorizer == nil {
		opts.SPIAuthorizer = AllowAllSPIAuthorizer{}
	}
	if opts.WebhookTimeout <= 0 {
		opts.WebhookTimeout = evaluation.DefaultWebhookTimeout
	}
	if opts.Registry == nil && opts.Pipeline != nil {
		opts.Registry = opts.Pipeline.Registry()
	}
	if opts.Cache == nil && opts.Pipeline != nil {
		opts.Cache = opts.Pipeline.Cache()
	}
	if opts.Wrapper == nil && opts.Pipeline != nil {
		opts.Wrapper = opts.Pipeline.Wrapper()
	}
	s := &Server{opts: opts, mux: http.NewServeMux()}
	if opts.StatusService != nil {
		s.status = opts.StatusService
	} else {
		decisions := opts.DecisionQuerier
		if decisions == nil {
			if q, ok := opts.DecisionSink.(status.DecisionQuerier); ok {
				decisions = q
			}
		}
		s.status = status.NewService(status.StatusOptions{
			Cache:     opts.Cache,
			Decisions: decisions,
			Clock:     opts.Clock,
			PolicyStatusFn: func() string {
				if s.ready.Load() {
					return "Ready"
				}
				return "Progressing"
			},
		})
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	s.mux.HandleFunc(AdmissionPath, s.handleSecurityPolicyAdmission)
	s.mux.HandleFunc(EvaluationPrefix, s.handleSPIEvaluation)
	s.mux.HandleFunc(StatusPath, s.status.Handle)
	s.mux.HandleFunc("/api/v1/securitypolicy/validate", s.handleSecurityPolicyCRD)
	s.mux.HandleFunc("/api/v1/vulnerabilitygatepolicy/validate", s.handleVulnerabilityGatePolicyCRD)
	s.mux.HandleFunc("/api/v1/securitypolicyevaluator/validate", s.handleSecurityPolicyEvaluatorCRD)
	s.mux.HandleFunc("/api/v1/auditanchor/validate", s.handleAuditAnchorCRD)
	s.mux.HandleFunc("/api/v1/auditanchor/convert", s.handleAuditAnchorConversion)
	s.mux.HandleFunc(HealthzPath, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	s.mux.HandleFunc(ReadyzPath, func(w http.ResponseWriter, _ *http.Request) {
		if s.opts.RequireReadiness && !s.ready.Load() {
			http.Error(w, "policy cache not yet synced", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	metricsHandler := s.opts.MetricsHandler
	if metricsHandler == nil {
		metricsHandler = promhttp.Handler()
	}
	s.mux.Handle(MetricsPath, metricsHandler)
}

// Handler returns the HTTP handler for all U5 routes.
func (s *Server) Handler() http.Handler { return s.mux }

// SetReady marks the policy cache as synced for /readyz.
func (s *Server) SetReady(ready bool) { s.ready.Store(ready) }

// Stats returns atomic counters for tests/monitoring.
func (s *Server) Stats() (admissions, denied, auditFailures, spiCalls int64) {
	return s.admissionsTotal.Load(), s.deniedTotal.Load(), s.auditFailTotal.Load(), s.spiCallsTotal.Load()
}

// writeJSON writes a JSON body with the given HTTP status.
func writeJSON(w http.ResponseWriter, code int, body interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// writeError writes the Contract error body.
func writeError(w http.ResponseWriter, code int, errCode, message string) {
	status.WriteError(w, code, errCode, message, "", nil)
}

func requestPathIs(r *http.Request, prefix string) (string, bool) {
	p := strings.TrimPrefix(r.URL.Path, prefix)
	if p == r.URL.Path || p == "" {
		return "", false
	}
	return p, true
}
