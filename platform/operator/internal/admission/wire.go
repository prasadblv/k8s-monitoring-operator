package admission

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// MaxAdmissionBodyBytes bounds wire request bodies (4 MiB).
const MaxAdmissionBodyBytes = 4 << 20

// ErrorResponse is the Contract 4 error schema.
type ErrorResponse struct {
	Code      string                 `json:"code"`
	Message   string                 `json:"message"`
	RequestId string                 `json:"requestId"`
	Details   map[string]interface{} `json:"details,omitempty"`
}

// ServeAdmission is the HTTPS handler for POST /api/v1/admission/validate.
// Malformed payloads are rejected with HTTP 400 and a mandatory ADMISSION_DENY
// AuditDecisionRecord (synthetic subject, redacted reason) is written before
// the 400 is returned; every valid AdmissionReview receives a response with
// apiVersion, kind, response.uid, allowed and status, and a mandatory
// AuditDecisionRecord is written before the decision is returned. Protocol
// rejections for a wrong method (405) or content type (415) are not admission
// decisions and are not audited.
func (h *Handler) ServeAdmission(w http.ResponseWriter, r *http.Request) {
	start := nowHandler(h)
	requestID := observability.RequestIDFromContext(r.Context())
	w.Header().Set("X-Request-Id", requestID)
	ctx := observability.WithRequestID(r.Context(), requestID)

	rejectMalformed := func(message string) {
		_ = h.recordMalformedDeny(ctx, h.nextDecisionID(), message)
		writeError(w, http.StatusBadRequest, "BadRequest", message, requestID)
	}

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "admission webhook accepts POST only", requestID)
		return
	}
	contentType := r.Header.Get("Content-Type")
	if contentType != "" && !strings.HasPrefix(contentType, "application/json") && !strings.HasPrefix(contentType, "application/kubernetes.admission.v1") {
		writeError(w, http.StatusUnsupportedMediaType, "UnsupportedMediaType", "content type must be application/json or application/kubernetes.admission.v1", requestID)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxAdmissionBodyBytes))
	if err != nil {
		rejectMalformed("failed to read AdmissionReview body: " + observability.Redact(err.Error()))
		return
	}
	if len(body) == 0 {
		rejectMalformed("AdmissionReview body is empty")
		return
	}
	review := &admissionv1.AdmissionReview{}
	if err := json.Unmarshal(body, review); err != nil {
		rejectMalformed("malformed AdmissionReview JSON: " + observability.Redact(err.Error()))
		return
	}
	if review.APIVersion != "" && review.APIVersion != "admission.k8s.io/v1" {
		rejectMalformed("apiVersion must be admission.k8s.io/v1")
		return
	}
	if review.Kind != "" && review.Kind != "AdmissionReview" {
		rejectMalformed("kind must be AdmissionReview")
		return
	}
	if review.Request == nil {
		rejectMalformed("AdmissionReview.request is required")
		return
	}
	if review.Request.UID == "" {
		rejectMalformed("AdmissionReview.request.uid is required")
		return
	}
	response := h.HandleAdmission(ctx, review.Request)
	out := &admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Response: response,
	}
	writeJSON(w, http.StatusOK, out)
	_ = start
}

// toEvaluationRequest validates and normalises an AdmissionRequest into the
// Contract 4 domain shape and the evaluator port request.
func toEvaluationRequest(req *admissionv1.AdmissionRequest) (ports.EvaluationRequest, error) {
	contract := ToContractReview(req)
	if err := contract.Validate(); err != nil {
		return ports.EvaluationRequest{}, err
	}
	var obj, oldObj map[string]interface{}
	if len(req.Object.Raw) > 0 {
		if err := json.Unmarshal(req.Object.Raw, &obj); err != nil {
			return contractToPort(contract), fmt.Errorf("object is not valid JSON")
		}
	}
	if len(req.OldObject.Raw) > 0 {
		if err := json.Unmarshal(req.OldObject.Raw, &oldObj); err != nil {
			return contractToPort(contract), fmt.Errorf("oldObject is not valid JSON")
		}
	}
	contract.Object = obj
	contract.OldObject = oldObj
	return contractToPort(contract), nil
}

// ToContractReview converts a wire AdmissionRequest to the Contract 4 domain
// AdmissionReview shape.
func ToContractReview(req *admissionv1.AdmissionRequest) v1alpha1.AdmissionReview {
	userInfo := map[string]interface{}{}
	if req.UserInfo.Username != "" {
		userInfo["username"] = req.UserInfo.Username
	}
	if len(req.UserInfo.Groups) > 0 {
		userInfo["groups"] = append([]string(nil), req.UserInfo.Groups...)
	}
	return v1alpha1.AdmissionReview{
		APIVersion: "admission.k8s.io/v1",
		Kind:       "AdmissionReview",
		RequestUid: string(req.UID),
		Operation:  v1alpha1.AdmissionOperation(req.Operation),
		Name:       req.Name,
		Namespace:  req.Namespace,
		DryRun:     req.DryRun != nil && *req.DryRun,
		UserInfo:   userInfo,
	}
}

func contractToPort(c v1alpha1.AdmissionReview) ports.EvaluationRequest {
	clusterID := ""
	if c.Object != nil {
		if labels, ok := c.Object["metadata"].(map[string]interface{}); ok {
			if l, ok := labels["labels"].(map[string]interface{}); ok {
				if v, ok := l["monitoring.platform.io/cluster-id"].(string); ok {
					clusterID = v
				}
			}
		}
	}
	return ports.EvaluationRequest{
		ReviewUid: c.RequestUid,
		Operation: string(c.Operation),
		Namespace: c.Namespace,
		Name:      c.Name,
		Object:    c.Object,
		OldObject: c.OldObject,
		UserInfo:  c.UserInfo,
		ClusterId: clusterID,
	}
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message, requestID string) {
	if requestID == "" {
		requestID = observability.NewID("req")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", requestID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ErrorResponse{
		Code:      code,
		Message:   observability.Redact(message),
		RequestId: requestID,
	})
}

var errStatusProviderMissing = errors.New("status provider not configured")

func nowHandler(h *Handler) int64 {
	if h == nil || h.clock == nil {
		return 0
	}
	return h.clock.Now().Unix()
}
