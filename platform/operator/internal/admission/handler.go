package admission

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Options configures the admission Handler.
type Options struct {
	// TimeoutSeconds mirrors the webhook registration timeoutSeconds (default
	// 10, clamped to [1, 30]).
	TimeoutSeconds int32
	// HandlerBudget overrides the derived handler budget. Intended for tests
	// and explicit tuning; production derives it from TimeoutSeconds with a
	// safety margin so the audit record and deny response fit inside the
	// webhook deadline.
	HandlerBudget time.Duration
	// CacheTTL enables the bounded LRU/TTL decision cache when > 0. Default 30s.
	CacheTTL time.Duration
	// CacheMaxEntries bounds the decision cache. Default 1024.
	CacheMaxEntries int
	Clock           ports.Clock
	Metrics         *observability.Metrics
	Logger          logr.Logger
}

// Handler implements the fail-closed admission webhook (Contract 4).
type Handler struct {
	opts         Options
	evaluator    ports.DecisionEvaluator
	audit        ports.AuditStore
	clock        ports.Clock
	metrics      *observability.Metrics
	cache        *DecisionCache
	tracker      *StatusTracker
	statusSrv    StatusProvider
	log          logr.Logger
	timeout      time.Duration
	budget       time.Duration
	auditReserve time.Duration
	decisionNo   atomic.Uint64
}

// NewHandler constructs the admission handler. A nil evaluator denies
// fail-closed; a nil audit store causes every decision to fail closed because
// no decision may be returned without a recorded auditable reason.
func NewHandler(opts Options, evaluator ports.DecisionEvaluator, auditStore ports.AuditStore) *Handler {
	if opts.Clock == nil {
		opts.Clock = ports.RealClock{}
	}
	if opts.Metrics == nil {
		opts.Metrics = observability.DefaultMetrics()
	}
	if opts.TimeoutSeconds == 0 {
		opts.TimeoutSeconds = v1alpha1.DefaultWebhookTimeout
	}
	if opts.TimeoutSeconds < v1alpha1.MinWebhookTimeout {
		opts.TimeoutSeconds = v1alpha1.MinWebhookTimeout
	}
	if opts.TimeoutSeconds > v1alpha1.MaxWebhookTimeout {
		opts.TimeoutSeconds = v1alpha1.MaxWebhookTimeout
	}
	if opts.CacheMaxEntries == 0 {
		opts.CacheMaxEntries = 1024
	}
	if opts.CacheTTL == 0 {
		opts.CacheTTL = 30 * time.Second
	}
	if evaluator == nil {
		evaluator = ports.DenyAllEvaluator{}
	}
	if auditStore == nil {
		auditStore = failingAuditStore{}
	}
	timeout := time.Duration(opts.TimeoutSeconds) * time.Second
	margin := timeout / 10
	if margin < 100*time.Millisecond {
		margin = 100 * time.Millisecond
	}
	if margin > 2*time.Second {
		margin = 2 * time.Second
	}
	budget := timeout - margin
	if opts.HandlerBudget > 0 {
		budget = opts.HandlerBudget
	}
	if budget >= timeout {
		budget = timeout - margin
	}
	// Reserve part of the single request budget for the mandatory audit append
	// so evaluation + audit together stay strictly inside timeoutSeconds.
	auditReserve := budget / 4
	return &Handler{
		opts:         opts,
		evaluator:    evaluator,
		audit:        auditStore,
		clock:        opts.Clock,
		metrics:      opts.Metrics,
		cache:        NewDecisionCache(opts.CacheMaxEntries, opts.CacheTTL, opts.Clock),
		tracker:      NewStatusTracker(),
		log:          opts.Logger,
		timeout:      timeout,
		budget:       budget,
		auditReserve: auditReserve,
	}
}

// SetStatusProvider attaches the Contract 7 read-only status provider.
func (h *Handler) SetStatusProvider(p StatusProvider) { h.statusSrv = p }

// StatusProvider serves the read-only Contract 7 OperatorStatus projection.
type StatusProvider interface {
	GetOperatorStatus(ctx context.Context) (*v1alpha1.OperatorStatus, error)
}

// SetLogger attaches a redacting structured logger.
func (h *Handler) SetLogger(l logr.Logger) { h.log = l }

// Budget returns the effective whole-request budget (evaluation plus audit
// append plus response), always strictly below Timeout.
func (h *Handler) Budget() time.Duration { return h.budget }

// AuditReserve returns the portion of Budget reserved for the audit append.
func (h *Handler) AuditReserve() time.Duration { return h.auditReserve }

// Timeout returns the effective webhook timeout.
func (h *Handler) Timeout() time.Duration { return h.timeout }

// Tracker returns the audit/decision health tracker.
func (h *Handler) Tracker() *StatusTracker { return h.tracker }

// Cache returns the decision cache.
func (h *Handler) Cache() *DecisionCache { return h.cache }

// decision is the internal outcome of evaluating one admission request.
type decision struct {
	allowed    bool
	code       int32
	reasonCode string
	message    string
	reason     string
	policyID   string
	cached     bool
}

// MalformedAdmissionSubject is the synthetic audit subject recorded for a
// malformed AdmissionReview that cannot be attributed to a resource request.
const MalformedAdmissionSubject = "malformed AdmissionReview"

// auditWriteFailedMessage is returned whenever a decision cannot be audited.
const auditWriteFailedMessage = "admission decision denied fail closed: audit record could not be written (AuditWriteFailed); no decision is returned without an auditable reason"

// nextDecisionID returns a unique decision identifier.
func (h *Handler) nextDecisionID() string {
	return fmt.Sprintf("adm-%d-%s", h.decisionNo.Add(1), observability.NewID("d"))
}

// recordMalformedDeny writes the mandatory ADMISSION_DENY AuditDecisionRecord
// for a malformed AdmissionReview (nil request, missing uid or wire-level
// malformed payload). The record uses a synthetic subject and a redacted
// reason so every deny path is auditable before the deny/400 is returned.
func (h *Handler) recordMalformedDeny(ctx context.Context, decisionID, reason string) error {
	entry := ports.AuditEntry{
		DecisionId:   decisionID,
		DecisionType: string(v1alpha1.DecisionAdmissionDeny),
		Actor:        "unknown",
		Reason:       observability.Redact(reason),
		Consequences: "malformed AdmissionReview denied; Kubernetes API server rejects the request",
		Subject:      MalformedAdmissionSubject,
		PolicyId:     "MalformedAdmissionReview",
		Outcome:      string(v1alpha1.AuditOutcomeRejected),
		RequestedAt:  h.clock.Now().UTC(),
	}
	timeout := h.budget
	if timeout <= 0 || timeout > 2*time.Second {
		timeout = 2 * time.Second
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if _, err := h.audit.Append(auditCtx, entry); err != nil {
		h.tracker.RecordAuditFailure(decisionID, observability.Redact(err.Error()))
		h.logError(err, "mandatory audit record write for malformed AdmissionReview failed; request denied fail-closed",
			observability.RequestIDFromContext(ctx), nil)
		return err
	}
	h.tracker.RecordAuditSuccess()
	return nil
}

// HandleAdmission evaluates a Kubernetes AdmissionRequest and always returns a
// response. Every allow and deny decision (including malformed reviews) writes
// a mandatory AuditDecisionRecord before the response is returned; an audit
// write failure converts any decision to a fail-closed deny.
func (h *Handler) HandleAdmission(ctx context.Context, req *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse {
	start := time.Now()
	surface := "admission"
	requestID := observability.RequestIDFromContext(ctx)
	decisionID := h.nextDecisionID()

	if req == nil {
		reason := "MalformedAdmissionReview: request is missing; denied fail closed (Malformed)"
		h.metrics.AdmissionRequestsTotal.WithLabelValues("deny", surface).Inc()
		h.metrics.AdmissionDuration.WithLabelValues(surface).Observe(time.Since(start).Seconds())
		if err := h.recordMalformedDeny(ctx, decisionID, reason); err != nil {
			return denyResponse("", 500, v1alpha1.ReasonAuditWriteFailed, auditWriteFailedMessage)
		}
		return denyResponse("", 400, "Malformed", "malformed AdmissionReview: request is missing; denied fail closed (Malformed)")
	}
	if req.UID == "" {
		reason := "MalformedAdmissionReview: request.uid is required; denied fail closed (Malformed)"
		h.metrics.AdmissionRequestsTotal.WithLabelValues("deny", surface).Inc()
		h.metrics.AdmissionDuration.WithLabelValues(surface).Observe(time.Since(start).Seconds())
		if err := h.recordMalformedDeny(ctx, decisionID, reason); err != nil {
			return denyResponse("", 500, v1alpha1.ReasonAuditWriteFailed, auditWriteFailedMessage)
		}
		return denyResponse("", 400, "Malformed", "malformed AdmissionReview: request.uid is required; denied fail closed (Malformed)")
	}

	// One deadline for the whole request, strictly inside timeoutSeconds
	// (PD-2): evaluation gets budget minus the audit reserve, and the audit
	// append receives only the remaining time up to the same request deadline
	// (never a fresh budget).
	deadline := start.Add(h.budget)
	evalDeadline := deadline.Add(-h.auditReserve)
	evalCtx, evalCancel := context.WithDeadline(ctx, evalDeadline)
	dec, _ := h.evaluate(evalCtx, req)
	evalCancel()

	// Mandatory audit record BEFORE returning the decision.
	auditEntry := ports.AuditEntry{
		DecisionId:   decisionID,
		DecisionType: string(v1alpha1.DecisionAdmissionDeny),
		Actor:        observability.Redact(usernameOf(req)),
		Reason:       observability.Redact(dec.reason),
		Consequences: "admission request denied; Kubernetes API server rejects the request",
		Subject:      observability.Redact(subjectOf(req)),
		PolicyId:     observability.Redact(dec.policyID),
		Outcome:      string(v1alpha1.AuditOutcomeRejected),
		RequestedAt:  h.clock.Now().UTC(),
	}
	if dec.allowed {
		auditEntry.DecisionType = string(v1alpha1.DecisionAdmissionAllow)
		auditEntry.Consequences = "workload admitted; Kubernetes API server accepts the request"
		auditEntry.Outcome = string(v1alpha1.AuditOutcomeApproved)
	}
	auditCtx, auditCancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer auditCancel()
	if _, err := h.audit.Append(auditCtx, auditEntry); err != nil {
		h.tracker.RecordAuditFailure(decisionID, observability.Redact(err.Error()))
		h.logError(err, "mandatory audit record write failed; denying admission fail-closed", requestID, req)
		dec = decision{
			allowed:    false,
			code:       500,
			reasonCode: v1alpha1.ReasonAuditWriteFailed,
			reason:     v1alpha1.ReasonAuditWriteFailed,
			message:    auditWriteFailedMessage,
		}
	} else {
		h.tracker.RecordAuditSuccess()
	}

	outcomeLabel := "deny"
	if dec.allowed {
		outcomeLabel = "allow"
	}
	h.metrics.AdmissionRequestsTotal.WithLabelValues(outcomeLabel, surface).Inc()
	h.metrics.AdmissionDuration.WithLabelValues(surface).Observe(time.Since(start).Seconds())
	if h.log.GetSink() != nil {
		h.log.Info("admission decision", "requestId", requestID, "decisionId", decisionID, "allowed", dec.allowed, "reason", dec.reason, "errorKind", dec.reasonCode, "durationMs", time.Since(start).Milliseconds())
	}
	if dec.allowed {
		return allowResponse(req.UID, dec.message)
	}
	return denyResponse(req.UID, dec.code, dec.reasonCode, dec.message)
}

func (h *Handler) evaluate(ctx context.Context, req *admissionv1.AdmissionRequest) (decision, ports.EvaluationRequest) {
	evalReq, malformedErr := toEvaluationRequest(req)
	if malformedErr != nil {
		return decision{
			allowed:    false,
			code:       400,
			reasonCode: "Malformed",
			reason:     "MalformedAdmissionReview",
			message:    "malformed AdmissionReview: " + observability.Redact(malformedErr.Error()) + "; denied fail closed (Malformed)",
		}, evalReq
	}
	bypassCache := false
	if cb, ok := h.evaluator.(ports.CacheBypassEvaluator); ok && cb.BypassDecisionCache(evalReq) {
		bypassCache = true
	}
	key, keyErr := cacheKeyOf(req, h.policyVersion())
	if !bypassCache && keyErr == nil && h.cache.Enabled() {
		if res, ok := h.cache.Get(key); ok {
			h.metrics.AdmissionCacheHits.Inc()
			d := decisionFromResult(res, true)
			d.reason = "cached: " + res.Reason
			return d, evalReq
		}
		h.metrics.AdmissionCacheMisses.Inc()
	}

	type outcome struct {
		res ports.EvaluationResult
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- outcome{err: fmt.Errorf("evaluator panic: %v", observability.Redact(fmt.Sprint(r)))}
			}
		}()
		res, err := h.evaluator.Evaluate(ctx, evalReq)
		ch <- outcome{res: res, err: err}
	}()

	var out outcome
	select {
	case out = <-ch:
	case <-ctx.Done():
		return decision{
			allowed:    false,
			code:       504,
			reasonCode: "EvaluationTimeout",
			reason:     "EvaluationTimeout: admission evaluation did not complete within the handler deadline; denied fail closed",
			message:    "admission evaluation did not complete within the handler deadline; denied fail closed (EvaluationTimeout)",
		}, evalReq
	}
	if out.err != nil {
		return decision{
			allowed:    false,
			code:       500,
			reasonCode: "EvaluationFailed",
			reason:     "EvaluationFailed: " + observability.Redact(out.err.Error()) + "; denied fail closed",
			message:    "admission evaluation failed: " + observability.Redact(out.err.Error()) + "; denied fail closed (EvaluationFailed)",
		}, evalReq
	}
	d := decisionFromResult(out.res, false)
	if !bypassCache && keyErr == nil && h.cache.Enabled() {
		h.cache.Set(key, out.res)
		h.metrics.AdmissionCacheSize.Set(float64(h.cache.Len()))
	}
	return d, evalReq
}

func decisionFromResult(res ports.EvaluationResult, cached bool) decision {
	reason := res.Reason
	if reason == "" {
		if res.Allowed {
			reason = "Allowed by evaluator"
		} else {
			reason = "Denied by policy"
		}
	}
	reason = observability.Redact(reason)
	d := decision{
		allowed:  res.Allowed,
		reason:   reason,
		policyID: res.PolicyId,
		cached:   cached,
	}
	if res.Allowed {
		d.code = 200
		d.reasonCode = "Allowed"
		d.message = "allowed: " + reason
	} else {
		d.code = 403
		d.reasonCode = "Denied"
		d.message = "denied by policy: " + reason
	}
	return d
}

func usernameOf(req *admissionv1.AdmissionRequest) string {
	if req.UserInfo.Username != "" {
		return req.UserInfo.Username
	}
	return "unknown"
}

func subjectOf(req *admissionv1.AdmissionRequest) string {
	resource := req.Resource.Resource
	if resource == "" {
		resource = req.Kind.Kind
	}
	name := req.Name
	if name == "" {
		name = "<generated>"
	}
	if req.Namespace != "" {
		return fmt.Sprintf("%s %s/%s/%s", req.Operation, resource, req.Namespace, name)
	}
	return fmt.Sprintf("%s %s/%s", req.Operation, resource, name)
}

// policyVersion returns the evaluator's policy version when the evaluator
// implements ports.PolicyVersionProvider, so a policy change invalidates
// cached decisions instead of serving a stale allow for the TTL.
func (h *Handler) policyVersion() string {
	if pv, ok := h.evaluator.(ports.PolicyVersionProvider); ok {
		return pv.PolicyVersion()
	}
	return ""
}

func cacheKeyOf(req *admissionv1.AdmissionRequest, policyVersion string) (string, error) {
	payload := struct {
		PolicyVersion string          `json:"policyVersion,omitempty"`
		Operation     string          `json:"operation"`
		Namespace     string          `json:"namespace"`
		Name          string          `json:"name"`
		Resource      string          `json:"resource"`
		Object        json.RawMessage `json:"object,omitempty"`
		OldObject     json.RawMessage `json:"oldObject,omitempty"`
		DryRun        *bool           `json:"dryRun,omitempty"`
		User          string          `json:"user,omitempty"`
		Groups        []string        `json:"groups,omitempty"`
	}{
		PolicyVersion: policyVersion,
		Operation:     string(req.Operation),
		Namespace:     req.Namespace,
		Name:          req.Name,
		Resource:      req.Resource.String(),
		Object:        req.Object.Raw,
		OldObject:     req.OldObject.Raw,
		DryRun:        req.DryRun,
		User:          req.UserInfo.Username,
		Groups:        req.UserInfo.Groups,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (h *Handler) logError(err error, msg, requestID string, req *admissionv1.AdmissionRequest) {
	if h.log.GetSink() == nil {
		return
	}
	uid := ""
	name := ""
	if req != nil {
		uid = string(req.UID)
		name = req.Name
	}
	h.log.Error(err, msg, "requestId", requestID, "uid", uid, "name", name)
}

func allowResponse(uid types.UID, message string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		UID:     uid,
		Allowed: true,
		Result: &metav1.Status{
			Code:    200,
			Message: observability.Redact(message),
		},
	}
}

func denyResponse(uid types.UID, code int32, reason, message string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		UID:     uid,
		Allowed: false,
		Result: &metav1.Status{
			Code:    code,
			Message: observability.Redact(message),
			Reason:  metav1.StatusReason(reason),
		},
	}
}

// failingAuditStore always fails, forcing fail-closed behaviour when no audit
// store is wired.
type failingAuditStore struct{}

func (failingAuditStore) Append(context.Context, ports.AuditEntry) (ports.AuditReceipt, error) {
	return ports.AuditReceipt{}, fmt.Errorf("%w: audit store not configured", ports.ErrAuditWriteFailed)
}

func (failingAuditStore) Verify(context.Context) error {
	return fmt.Errorf("%w: audit store not configured", ports.ErrAuditWriteFailed)
}

// StatusTracker tracks audit-writer and admission health for readiness.
type StatusTracker struct {
	mu                 sync.RWMutex
	lastAuditFailure   string
	lastAuditFailureID string
	auditFailureCount  int64
	lastAuditSuccess   time.Time
	auditHealthy       bool
}

// NewStatusTracker returns a tracker that starts audit-healthy.
func NewStatusTracker() *StatusTracker {
	return &StatusTracker{auditHealthy: true}
}

// RecordAuditFailure marks audit writes unhealthy and records the failure.
func (t *StatusTracker) RecordAuditFailure(decisionID, reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.auditFailureCount++
	t.lastAuditFailure = reason
	t.lastAuditFailureID = decisionID
	t.auditHealthy = false
}

// RecordAuditSuccess marks audit writes healthy again.
func (t *StatusTracker) RecordAuditSuccess() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastAuditSuccess = time.Now().UTC()
	t.auditHealthy = true
}

// AuditHealthy reports whether the last audit write succeeded.
func (t *StatusTracker) AuditHealthy() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.auditHealthy
}

// AuditFailureCount returns the number of failed audit writes.
func (t *StatusTracker) AuditFailureCount() int64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.auditFailureCount
}

// LastAuditFailure returns the last failure reason and decision id.
func (t *StatusTracker) LastAuditFailure() (string, string) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.lastAuditFailure, t.lastAuditFailureID
}
