package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"monitoring.platform.io/operator-core/internal/securitypolicy/audit"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

var supportedWorkloadKinds = map[string]bool{
	"Pod": true, "Deployment": true, "StatefulSet": true, "DaemonSet": true,
	"Job": true, "CronJob": true, "ReplicaSet": true,
}

// handleSecurityPolicyAdmission serves POST /api/v1/admission/security-policy.
func (s *Server) handleSecurityPolicyAdmission(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "failed to read request body")
		return
	}
	var review admissionv1.AdmissionReview
	if err := json.Unmarshal(body, &review); err != nil || review.Request == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "malformed AdmissionReview")
		return
	}
	s.admissionsTotal.Add(1)
	resp := s.reviewAdmission(r.Context(), review.Request)
	out := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Response: resp,
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) reviewAdmission(ctx context.Context, req *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse {
	allow := admissionv1.AdmissionResponse{UID: req.UID, Allowed: true}
	kind := req.Kind.Kind
	if kind == "" {
		kind = req.Resource.Resource
	}
	if kind != "" && !supportedWorkloadKinds[kind] {
		return &allow
	}
	// Deletes do not admit a new workload.
	if req.Operation == admissionv1.Delete {
		return &allow
	}
	raw := req.Object.Raw
	obj := map[string]interface{}{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &obj); err != nil {
			return denyResponse(req.UID, 400, "malformed workload object in AdmissionReview")
		}
	}
	if _, ok := obj["kind"]; !ok && kind != "" {
		obj["kind"] = kind
	}
	namespace := req.Namespace
	if namespace == "" {
		namespace = metadataString(obj, "namespace")
	}
	if md, ok := obj["metadata"].(map[string]interface{}); ok {
		if _, ok := md["namespace"]; !ok && namespace != "" {
			md["namespace"] = namespace
		}
	}
	tenantID, tenantOK := "", false
	if s.opts.TenantResolver != nil && namespace != "" {
		tenantID, tenantOK = s.opts.TenantResolver(namespace)
	}
	tenantScope := ""
	if tenantOK {
		tenantScope = tenantID
	}
	evalReq := spi.EvalRequest{
		RequestID:   string(req.UID),
		TenantScope: tenantScope,
		TenantID:    tenantScope,
		ClusterID:   s.clusterID(),
		Namespace:   namespace,
		Workload:    obj,
		Operation:   string(req.Operation),
		Actor: spi.Actor{
			Kind: "User",
			Name: actorName(req),
		},
	}

	evalCtx, cancel := context.WithTimeout(ctx, s.opts.WebhookTimeout)
	defer cancel()
	result := s.opts.Pipeline.Evaluate(evalCtx, evalReq)

	decision := result.Decision
	reason := result.Reason
	allowed := result.Allowed

	// Audit every decision before returning it; audit write failure fails
	// closed regardless of the evaluation outcome. The same decision record
	// is fanned out to the Contract 25 async topic (same decisionUid).
	decisionRecord := s.buildDecision(req, obj, namespace, tenantID, tenantOK, result)
	sinkErr := s.auditDecision(ctx, decisionRecord)
	if sinkErr != nil {
		s.auditFailTotal.Add(1)
		allowed = false
		decision = spi.DecisionDeny
		reason = "admission denied: audit record could not be persisted"
	} else if s.opts.Async != nil {
		// Contract 25 async fan-out: never blocks the admission path.
		_ = s.opts.Async.PublishDecision(decisionRecord)
	}
	if s.opts.Metrics != nil {
		outcome := "allow"
		if !allowed {
			outcome = "deny"
		}
		s.opts.Metrics.ObserveAdmission(string(req.Operation), outcome)
	}
	if !allowed {
		s.deniedTotal.Add(1)
		return denyResponse(req.UID, 403, reason)
	}
	if len(result.Annotations) > 0 {
		if patch, err := annotationPatch(obj, result.Annotations); err == nil {
			patchType := admissionv1.PatchTypeJSONPatch
			allow.PatchType = &patchType
			allow.Patch = patch
			allow.Warnings = annotationWarnings(result.Annotations)
		}
	}
	_ = decision
	return &allow
}

// buildDecision assembles the audited PolicyDecision for one admission
// (shared by the audit sink and the Contract 25 async fan-out).
func (s *Server) buildDecision(req *admissionv1.AdmissionRequest, obj map[string]interface{}, namespace, tenantID string, tenantOK bool, result spi.PipelineResult) audit.PolicyDecision {
	ts := s.opts.Clock.Now().UTC()
	policyID := ""
	for _, r := range result.Results {
		if policyID == "" || r.Decision == spi.DecisionDeny {
			policyID = r.PolicyID
			if r.Decision == spi.DecisionDeny {
				break
			}
		}
	}
	tenant := "cluster"
	if tenantOK && tenantID != "" {
		tenant = tenantID
	}
	decision := audit.PolicyDecision{
		TenantID:    tenant,
		ClusterID:   s.clusterID(),
		Namespace:   namespace,
		Workload:    workloadName(obj, req.Name),
		Actor:       audit.Actor{Kind: "User", Name: actorName(req)},
		PolicyID:    policyID,
		Action:      string(req.Operation),
		Decision:    result.Decision,
		Reason:      result.Reason,
		Timestamp:   ts,
		DecisionUID: audit.NewUUIDv7(ts),
		Inputs: map[string]string{
			"kind":      workloadKindOf(obj, req),
			"operation": string(req.Operation),
		},
	}
	if s.opts.Cache != nil && policyID != "" {
		if p, ok := s.opts.Cache.Get(policyID); ok && p.Spec.Version != "" {
			decision.PolicyVersion = p.Spec.Version
		}
	}
	return audit.SanitizeDecision(decision)
}

func (s *Server) auditDecision(ctx context.Context, d audit.PolicyDecision) error {
	if s.opts.DecisionSink == nil {
		return fmt.Errorf("audit sink not configured")
	}
	return s.opts.DecisionSink.Write(ctx, d)
}

// inspectSPIResultDecision returns the decision string for audit responses
// that are not a single policy (kept for future multi-policy auditing).

func (s *Server) clusterID() string {
	if s.opts.ClusterID != "" {
		return s.opts.ClusterID
	}
	return "cluster"
}

func actorName(req *admissionv1.AdmissionRequest) string {
	if req.UserInfo.Username != "" {
		return req.UserInfo.Username
	}
	return "unknown"
}

func metadataString(obj map[string]interface{}, key string) string {
	md, ok := obj["metadata"].(map[string]interface{})
	if !ok {
		return ""
	}
	v, _ := md[key].(string)
	return v
}

func workloadName(obj map[string]interface{}, fallback string) string {
	if n := metadataString(obj, "name"); n != "" {
		return n
	}
	if n := metadataString(obj, "generateName"); n != "" {
		return n
	}
	if fallback != "" {
		return fallback
	}
	return "unknown"
}

func workloadKindOf(obj map[string]interface{}, req *admissionv1.AdmissionRequest) string {
	if k, ok := obj["kind"].(string); ok && k != "" {
		return k
	}
	return req.Kind.Kind
}

func denyResponse(uid types.UID, code int32, message string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		UID:     uid,
		Allowed: false,
		Result: &metav1.Status{
			Status:  metav1.StatusFailure,
			Code:    code,
			Reason:  metav1.StatusReasonForbidden,
			Message: message,
		},
	}
}

func annotationPatch(obj map[string]interface{}, annotations map[string]string) ([]byte, error) {
	merged := map[string]string{}
	if md, ok := obj["metadata"].(map[string]interface{}); ok {
		if existing, ok := md["annotations"].(map[string]interface{}); ok {
			for k, v := range existing {
				if s, ok := v.(string); ok {
					merged[k] = s
				}
			}
		}
	}
	for k, v := range annotations {
		merged[k] = v
	}
	patch := []map[string]interface{}{
		{"op": "add", "path": "/metadata/annotations", "value": merged},
	}
	return json.Marshal(patch)
}

func annotationWarnings(annotations map[string]string) []string {
	out := make([]string, 0, len(annotations))
	for k, v := range annotations {
		if strings.HasPrefix(k, evaluation.WarningAnnotationPrefix) {
			out = append(out, fmt.Sprintf("%s: %s", k, v))
		}
	}
	return out
}
