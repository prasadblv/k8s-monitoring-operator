package webhook

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// conversionReview mirrors apiextensions.k8s.io/v1 ConversionReview without
// pulling the apiextensions API package into the operator binary.
type conversionReview struct {
	APIVersion string              `json:"apiVersion,omitempty"`
	Kind       string              `json:"kind,omitempty"`
	Request    *conversionRequest  `json:"request,omitempty"`
	Response   *conversionResponse `json:"response,omitempty"`
}

type conversionRequest struct {
	UID               string                 `json:"uid"`
	DesiredAPIVersion string                 `json:"desiredAPIVersion"`
	Objects           []runtime.RawExtension `json:"objects"`
}

type conversionResponse struct {
	UID              string                 `json:"uid"`
	ConvertedObjects []runtime.RawExtension `json:"convertedObjects"`
	Result           conversionStatus       `json:"result"`
}

type conversionStatus struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type anchorV1Beta1Wire struct {
	APIVersion string                          `json:"apiVersion,omitempty"`
	Kind       string                          `json:"kind,omitempty"`
	Metadata   metav1.ObjectMeta               `json:"metadata,omitempty"`
	Spec       v1alpha1.AuditAnchorV1Beta1Spec `json:"spec"`
}

// handleAuditAnchorConversion serves ConversionReview for AuditAnchor
// v1alpha1 <-> v1beta1 preserving chain integrity (plan Task 11.3).
func (s *Server) handleAuditAnchorConversion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "failed to read request body")
		return
	}
	var review conversionReview
	if err := json.Unmarshal(body, &review); err != nil || review.Request == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "malformed ConversionReview")
		return
	}
	resp := &conversionResponse{
		UID:              review.Request.UID,
		ConvertedObjects: make([]runtime.RawExtension, 0, len(review.Request.Objects)),
		Result:           conversionStatus{Status: "Success"},
	}
	desired := review.Request.DesiredAPIVersion
	for i, obj := range review.Request.Objects {
		converted, err := convertAnchorRaw(obj.Raw, desired)
		if err != nil {
			resp.Result = conversionStatus{Status: "Failure", Message: fmt.Sprintf("object %d: %v", i, err)}
			break
		}
		resp.ConvertedObjects = append(resp.ConvertedObjects, runtime.RawExtension{Raw: converted})
	}
	out := conversionReview{
		APIVersion: "apiextensions.k8s.io/v1",
		Kind:       "ConversionReview",
		Response:   resp,
	}
	writeJSON(w, http.StatusOK, out)
}

func convertAnchorRaw(raw []byte, desiredAPIVersion string) ([]byte, error) {
	var probe struct {
		APIVersion string `json:"apiVersion"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, err
	}
	switch desiredAPIVersion {
	case v1alpha1.GroupName + "/v1beta1":
		var in v1alpha1.AuditAnchor
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		conv := v1alpha1.ConvertAuditAnchorV1Alpha1ToV1Beta1(in)
		wire := anchorV1Beta1Wire{
			APIVersion: v1alpha1.GroupName + "/v1beta1",
			Kind:       "AuditAnchor",
			Metadata:   conv.ObjectMeta,
			Spec:       conv.Spec,
		}
		return json.Marshal(wire)
	case v1alpha1.GroupName + "/v1alpha1":
		var in anchorV1Beta1Wire
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		conv := v1alpha1.ConvertAuditAnchorV1Beta1ToV1Alpha1(v1alpha1.AuditAnchorV1Beta1{
			ObjectMeta: in.Metadata,
			Spec:       in.Spec,
		})
		return json.Marshal(conv)
	default:
		return nil, fmt.Errorf("unsupported desiredAPIVersion %q", desiredAPIVersion)
	}
}
