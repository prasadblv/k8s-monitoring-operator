package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"monitoring.platform.io/operator-core/internal/securitypolicy/audit"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// spiEvaluateRequest is the Contract 5 PolicyEvaluationRequest.
type spiEvaluateRequest struct {
	Workload    map[string]interface{} `json:"workload"`
	TenantScope string                 `json:"tenantScope"`
	Image       string                 `json:"image,omitempty"`
	Annotations map[string]string      `json:"annotations,omitempty"`
}

// handleSPIEvaluation serves POST /api/v1/policies/{policyId}/evaluate.
func (s *Server) handleSPIEvaluation(w http.ResponseWriter, r *http.Request) {
	policyID, ok := requestPathIs(r, EvaluationPrefix)
	if !ok || !strings.HasSuffix(policyID, "/evaluate") {
		writeError(w, http.StatusNotFound, "not_found", "unknown path")
		return
	}
	policyID = strings.TrimSuffix(policyID, "/evaluate")
	if policyID == "" || strings.Contains(policyID, "/") {
		writeError(w, http.StatusNotFound, "not_found", "policy id required")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "failed to read request body")
		return
	}
	var req spiEvaluateRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "malformed PolicyEvaluationRequest")
		return
	}
	if req.Workload == nil || req.TenantScope == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "workload and tenantScope are required")
		return
	}
	// Authorization (plan Task 3.4): the requesting principal must be
	// permitted to evaluate this policy. The principal is carried by the
	// mTLS-protected hop (X-Forwarded-User / client certificate CN resolved
	// by the front proxy).
	username := r.Header.Get("X-Forwarded-User")
	if !s.opts.SPIAuthorizer.CanEvaluate(r.Context(), username, nil, policyID) {
		writeError(w, http.StatusForbidden, "forbidden", "principal is not authorized to evaluate this policy")
		return
	}
	s.spiCallsTotal.Add(1)
	start := time.Now()
	defer func() {
		if s.opts.Metrics != nil {
			s.opts.Metrics.ObserveSPIEvaluation("completed", time.Since(start))
		}
	}()

	evalCtx, cancel := context.WithTimeout(r.Context(), s.opts.WebhookTimeout)
	defer cancel()
	evalReq := spi.EvalRequest{
		TenantScope: req.TenantScope,
		TenantID:    req.TenantScope,
		ClusterID:   s.clusterID(),
		Workload:    req.Workload,
		Image:       req.Image,
		Annotations: req.Annotations,
		PolicyID:    policyID,
	}
	res, evalErr, found := s.opts.Pipeline.EvaluateByIDDetailed(evalCtx, policyID, evalReq)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "policy not found or not active")
		return
	}
	if evalErr != nil {
		if errors.Is(evalErr, evaluation.ErrEvaluationTimeout) {
			writeError(w, http.StatusGatewayTimeout, "timeout", "policy evaluation timed out")
			return
		}
		if errors.Is(evalErr, evaluation.ErrEvaluatorUnhealthy) || errors.Is(evalErr, spi.ErrUnknownEvaluator) {
			writeError(w, http.StatusServiceUnavailable, "evaluator_unavailable", "policy evaluator unavailable")
			return
		}
	}
	// Audit the SPI evaluation outcome; audit failure fails closed. The same
	// record is fanned out to the Contract 25 async topic.
	d := s.buildSPIDecision(policyID, req, res)
	if err := s.auditSPIDecision(r.Context(), d); err != nil {
		writeError(w, http.StatusServiceUnavailable, "audit_failed", "policy decision could not be audited")
		return
	}
	if s.opts.Async != nil {
		_ = s.opts.Async.PublishDecision(d)
	}
	if s.opts.Metrics != nil {
		kind := "Custom"
		if s.opts.Cache != nil {
			if p, ok := s.opts.Cache.Get(policyID); ok {
				kind = string(p.Spec.Kind)
			}
		}
		s.opts.Metrics.ObserveEvaluation(kind, res.Decision, req.TenantScope, time.Since(start))
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) buildSPIDecision(policyID string, req spiEvaluateRequest, res spi.EvalResult) audit.PolicyDecision {
	ts := s.opts.Clock.Now().UTC()
	tenant := req.TenantScope
	if tenant == "" {
		tenant = "cluster"
	}
	d := audit.PolicyDecision{
		TenantID:    tenant,
		ClusterID:   s.clusterID(),
		Namespace:   metadataString(req.Workload, "namespace"),
		Workload:    workloadName(req.Workload, ""),
		Actor:       audit.Actor{Kind: "Service", Name: "security-policy-spi"},
		PolicyID:    policyID,
		Action:      "evaluate",
		Decision:    res.Decision,
		Reason:      res.Reason,
		Timestamp:   ts,
		DecisionUID: audit.NewUUIDv7(ts),
		Inputs:      res.Metadata,
	}
	return audit.SanitizeDecision(d)
}

func (s *Server) auditSPIDecision(ctx context.Context, d audit.PolicyDecision) error {
	if s.opts.DecisionSink == nil {
		return errors.New("audit sink not configured")
	}
	return s.opts.DecisionSink.Write(ctx, d)
}
