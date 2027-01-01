package webhook

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/audit"
)

// decodeReview reads an AdmissionReview from the request body.
func decodeReview(r *http.Request) (*admissionv1.AdmissionReview, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var review admissionv1.AdmissionReview
	if err := json.Unmarshal(body, &review); err != nil {
		return nil, err
	}
	if review.Request == nil {
		return nil, fmt.Errorf("AdmissionReview missing request")
	}
	return &review, nil
}

// writeReview writes an AdmissionReview response.
func writeReview(w http.ResponseWriter, _ types.UID, resp *admissionv1.AdmissionResponse) {
	out := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Response: resp,
	}
	writeJSON(w, http.StatusOK, out)
}

// handleSecurityPolicyCRD validates SecurityPolicy specs and enforces the
// allowIncompleteCheck RBAC rule (plan Task 4.5).
func (s *Server) handleSecurityPolicyCRD(w http.ResponseWriter, r *http.Request) {
	review, err := decodeReview(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req := review.Request
	resp := &admissionv1.AdmissionResponse{UID: req.UID, Allowed: true}
	if req.Operation == admissionv1.Delete {
		writeReview(w, req.UID, resp)
		return
	}
	var policy v1alpha1.SecurityPolicy
	if err := json.Unmarshal(req.Object.Raw, &policy); err != nil {
		*resp = *denyResponse(req.UID, 400, "malformed SecurityPolicy object")
		writeReview(w, req.UID, resp)
		return
	}
	if err := policy.Spec.Validate(); err != nil {
		*resp = *denyResponse(req.UID, 403, "invalid SecurityPolicy: "+err.Error())
		writeReview(w, req.UID, resp)
		return
	}
	// BR1.2: priority must be unique per (scope, tenantRef, kind) among other
	// active policies. The controller re-checks this as defense in depth.
	if conflict := s.priorityConflict(&policy); conflict != nil {
		*resp = *denyResponse(req.UID, 403, fmt.Sprintf(
			"priority %d for kind %q scope %q tenant %q is already used by SecurityPolicy %q",
			policy.Spec.Priority, policy.Spec.Kind, policy.Spec.Scope, policy.Spec.TenantRef, conflict.Name))
		writeReview(w, req.UID, resp)
		return
	}
	if policy.Spec.AllowIncompleteCheck {
		authorized := false
		if s.opts.AllowIncomplete != nil {
			var obj map[string]interface{}
			if err := json.Unmarshal(req.Object.Raw, &obj); err == nil && s.opts.AllowIncomplete(obj) {
				authorized = true
			}
		}
		if !authorized {
			username := ""
			var groups []string
			if req.UserInfo.Username != "" {
				username = req.UserInfo.Username
				groups = req.UserInfo.Groups
			}
			authorized = s.opts.Authorizer.CanSetAllowIncompleteCheck(r.Context(), username, groups)
		}
		if !authorized {
			*resp = *denyResponse(req.UID, 403, "allowIncompleteCheck requires security-policy-admin or cluster-admin")
		}
	}
	writeReview(w, req.UID, resp)
}

// priorityConflict reports another active SecurityPolicy sharing the same
// (scope, tenantRef, kind, priority) tuple (BR1.2). It returns nil when the
// policy cache is unavailable (the controller enforces uniqueness as defense
// in depth) or no conflict exists.
func (s *Server) priorityConflict(policy *v1alpha1.SecurityPolicy) *v1alpha1.SecurityPolicy {
	if s.opts.Cache == nil {
		return nil
	}
	for _, other := range s.opts.Cache.List() {
		if other.Name == policy.Name && other.UID == policy.UID {
			continue
		}
		if other.Status.Phase != "" && other.Status.Phase != v1alpha1.PolicyPhaseActive {
			continue
		}
		if other.Spec.Kind == policy.Spec.Kind &&
			other.Spec.Scope == policy.Spec.Scope &&
			other.Spec.TenantRef == policy.Spec.TenantRef &&
			other.Spec.Priority == policy.Spec.Priority {
			found := other
			return &found
		}
	}
	return nil
}

// handleVulnerabilityGatePolicyCRD validates Contract 6 securityPolicyRef
// linkage (plan Task 11.1).
func (s *Server) handleVulnerabilityGatePolicyCRD(w http.ResponseWriter, r *http.Request) {
	review, err := decodeReview(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req := review.Request
	resp := &admissionv1.AdmissionResponse{UID: req.UID, Allowed: true}
	if req.Operation == admissionv1.Delete {
		writeReview(w, req.UID, resp)
		return
	}
	var policy v1alpha1.VulnerabilityGatePolicy
	if err := json.Unmarshal(req.Object.Raw, &policy); err != nil {
		*resp = *denyResponse(req.UID, 400, "malformed VulnerabilityGatePolicy object")
		writeReview(w, req.UID, resp)
		return
	}
	if policy.Spec.SecurityPolicyRef != "" {
		if s.opts.Cache == nil {
			*resp = *denyResponse(req.UID, 403, "securityPolicyRef cannot be verified: policy cache unavailable")
			writeReview(w, req.UID, resp)
			return
		}
		if _, ok := s.opts.Cache.GetActive(policy.Spec.SecurityPolicyRef); !ok {
			*resp = *denyResponse(req.UID, 403, fmt.Sprintf("securityPolicyRef %q does not reference an active SecurityPolicy", policy.Spec.SecurityPolicyRef))
		}
	}
	writeReview(w, req.UID, resp)
}

// handleSecurityPolicyEvaluatorCRD enforces built-in evaluator override
// protection and spec validation (plan Task 11.2).
func (s *Server) handleSecurityPolicyEvaluatorCRD(w http.ResponseWriter, r *http.Request) {
	review, err := decodeReview(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req := review.Request
	resp := &admissionv1.AdmissionResponse{UID: req.UID, Allowed: true}
	if req.Operation == admissionv1.Delete {
		writeReview(w, req.UID, resp)
		return
	}
	var ev v1alpha1.SecurityPolicyEvaluator
	if err := json.Unmarshal(req.Object.Raw, &ev); err != nil {
		*resp = *denyResponse(req.UID, 400, "malformed SecurityPolicyEvaluator object")
		writeReview(w, req.UID, resp)
		return
	}
	if v1alpha1.IsBuiltinEvaluatorName(ev.Name) {
		*resp = *denyResponse(req.UID, 403, fmt.Sprintf("evaluator name %q is a built-in evaluator and cannot be overridden", ev.Name))
		writeReview(w, req.UID, resp)
		return
	}
	if err := ev.Validate(); err != nil {
		*resp = *denyResponse(req.UID, 403, "invalid SecurityPolicyEvaluator: "+err.Error())
	}
	writeReview(w, req.UID, resp)
}

// handleAuditAnchorCRD rejects AuditAnchor deletion and enforces chain field
// immutability (plan Task 7.1).
func (s *Server) handleAuditAnchorCRD(w http.ResponseWriter, r *http.Request) {
	review, err := decodeReview(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req := review.Request
	resp := &admissionv1.AdmissionResponse{UID: req.UID, Allowed: true}
	switch req.Operation {
	case admissionv1.Delete:
		*resp = *denyResponse(req.UID, 403, "AuditAnchor records are immutable and cannot be deleted")
	case admissionv1.Update:
		var oldAnchor, newAnchor v1alpha1.AuditAnchor
		if err := json.Unmarshal(req.Object.Raw, &newAnchor); err != nil {
			*resp = *denyResponse(req.UID, 400, "malformed AuditAnchor object")
			break
		}
		if len(req.OldObject.Raw) > 0 {
			if err := json.Unmarshal(req.OldObject.Raw, &oldAnchor); err != nil {
				*resp = *denyResponse(req.UID, 400, "malformed old AuditAnchor object")
				break
			}
			if err := audit.ValidateAnchorTransition(oldAnchor.Spec, newAnchor.Spec); err != nil {
				*resp = *denyResponse(req.UID, 403, err.Error())
			}
		}
	case admissionv1.Create:
		var anchor v1alpha1.AuditAnchor
		if err := json.Unmarshal(req.Object.Raw, &anchor); err != nil {
			*resp = *denyResponse(req.UID, 400, "malformed AuditAnchor object")
			break
		}
		if anchor.Spec.PayloadHash == "" || anchor.Spec.DecisionUid == "" || anchor.Spec.Sequence < 1 {
			*resp = *denyResponse(req.UID, 403, "AuditAnchor requires payloadHash, decisionUid and sequence >= 1")
		}
	}
	writeReview(w, req.UID, resp)
}
