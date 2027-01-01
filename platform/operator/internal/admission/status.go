package admission

import (
	"net/http"

	"monitoring.platform.io/operator-core/internal/observability"
)

// ServeStatus is the GET-only read-only Contract 7 endpoint at
// /api/v1/operator/status. It never mutates state and never exposes secrets.
func (h *Handler) ServeStatus(w http.ResponseWriter, r *http.Request) {
	requestID := observability.RequestIDFromContext(r.Context())
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "operator status endpoint is read-only and accepts GET only", requestID)
		return
	}
	if h.statusSrv == nil {
		writeError(w, http.StatusServiceUnavailable, "ServiceUnavailable", errStatusProviderMissing.Error(), requestID)
		return
	}
	status, err := h.statusSrv.GetOperatorStatus(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "StatusUnavailable", "operator status projection unavailable: "+observability.Redact(err.Error()), requestID)
		return
	}
	if status == nil {
		writeError(w, http.StatusServiceUnavailable, "StatusUnavailable", "operator status projection returned no data", requestID)
		return
	}
	writeJSON(w, http.StatusOK, status)
}
