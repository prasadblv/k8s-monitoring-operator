// Package status implements the Contract 11 SecurityPolicyEngine status API.
package status

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/audit"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
)

// QueryLimits bound Contract 11 limit parameter.
const (
	DefaultLimit = 100
	MaxLimit     = 1000
)

// DecisionQuerier queries recorded policy decisions.
type DecisionQuerier interface {
	Query(tenantID, clusterID string, since time.Time, limit int) []audit.PolicyDecision
	CountsByPolicy(since time.Time) map[string]int
}

// StatusOptions configures the status service.
type StatusOptions struct {
	Cache          *evaluation.PolicyCache
	Decisions      DecisionQuerier
	Clock          ports.Clock
	Conditions     func() []v1alpha1.OperatorCondition
	PolicyStatusFn func() string
}

// Service renders Contract 11 responses.
type Service struct {
	opts StatusOptions
}

// NewService creates a status service.
func NewService(opts StatusOptions) *Service {
	if opts.Clock == nil {
		opts.Clock = ports.RealClock{}
	}
	return &Service{opts: opts}
}

// PolicySummary is one entry in the Contract 11 policies array.
type PolicySummary struct {
	Name          string `json:"name"`
	DecisionMode  string `json:"decisionMode"`
	Phase         string `json:"phase,omitempty"`
	VerdictsToday int    `json:"verdictsToday"`
}

// Response is the Contract 11 response body.
type Response struct {
	PolicyStatus    string                       `json:"policyStatus"`
	Policies        []PolicySummary              `json:"policies"`
	PolicyDecisions []audit.PolicyDecision       `json:"policyDecisions"`
	Conditions      []v1alpha1.OperatorCondition `json:"conditions"`
}

// ErrorBody is the shared Contract error shape.
type ErrorBody struct {
	Code      string                 `json:"code"`
	Message   string                 `json:"message"`
	RequestID string                 `json:"requestId"`
	Details   map[string]interface{} `json:"details,omitempty"`
}

// Build assembles the response for the given filters. limit is clamped to
// [1, MaxLimit] with an error when invalid.
func (s *Service) Build(tenantID, clusterID string, since time.Time, limit int) (Response, error) {
	if limit < 0 || limit > MaxLimit {
		return Response{}, fmt.Errorf("limit must be between 1 and %d", MaxLimit)
	}
	if limit == 0 {
		limit = DefaultLimit
	}
	resp := Response{
		PolicyStatus:    "Ready",
		Policies:        []PolicySummary{},
		PolicyDecisions: []audit.PolicyDecision{},
		Conditions:      []v1alpha1.OperatorCondition{},
	}
	if s.opts.PolicyStatusFn != nil {
		if st := s.opts.PolicyStatusFn(); st != "" {
			resp.PolicyStatus = st
		}
	}
	if s.opts.Conditions != nil {
		if c := s.opts.Conditions(); c != nil {
			resp.Conditions = c
		}
	}
	dayStart := s.opts.Clock.Now().UTC().Truncate(24 * time.Hour)
	var counts map[string]int
	if s.opts.Decisions != nil {
		counts = s.opts.Decisions.CountsByPolicy(dayStart)
		resp.PolicyDecisions = s.opts.Decisions.Query(tenantID, clusterID, since, limit)
		if resp.PolicyDecisions == nil {
			resp.PolicyDecisions = []audit.PolicyDecision{}
		}
	}
	if s.opts.Cache != nil {
		for _, p := range s.opts.Cache.ListActive() {
			mode := string(p.Spec.DecisionMode)
			if mode == "" {
				mode = string(v1alpha1.DecisionModeEnforce)
			}
			phase := string(p.Status.Phase)
			if phase == "" {
				phase = string(v1alpha1.PolicyPhaseActive)
			}
			resp.Policies = append(resp.Policies, PolicySummary{
				Name:          p.Name,
				DecisionMode:  mode,
				Phase:         phase,
				VerdictsToday: counts[p.PolicyUID()],
			})
		}
	}
	return resp, nil
}

// Handle serves GET /api/v1/security/policy-status.
func (s *Service) Handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed", "req", nil)
		return
	}
	q := r.URL.Query()
	tenantID := q.Get("tenantId")
	clusterID := q.Get("clusterId")
	var since time.Time
	if raw := q.Get("since"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			WriteError(w, http.StatusBadRequest, "bad_request", "invalid since parameter: must be RFC3339", "req", nil)
			return
		}
		since = t
	}
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > MaxLimit {
			WriteError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("invalid limit parameter: must be 1..%d", MaxLimit), "req", nil)
			return
		}
		limit = n
	}
	resp, err := s.Build(tenantID, clusterID, since, limit)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", err.Error(), "req", nil)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

// WriteError writes the Contract error body.
func WriteError(w http.ResponseWriter, statusCode int, code, message, requestID string, details map[string]interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(ErrorBody{Code: code, Message: message, RequestID: requestID, Details: details})
}
