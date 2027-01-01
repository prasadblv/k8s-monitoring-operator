package status

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/audit"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockDecisionQuerier implements DecisionQuerier for testing.
type mockDecisionQuerier struct {
	decisions []audit.PolicyDecision
	counts    map[string]int
}

func (m *mockDecisionQuerier) Query(tenantID, clusterID string, since time.Time, limit int) []audit.PolicyDecision {
	var filtered []audit.PolicyDecision
	for _, d := range m.decisions {
		if (tenantID == "" || d.TenantID == tenantID) && (clusterID == "" || d.ClusterID == clusterID) {
			if since.IsZero() || !d.Timestamp.Before(since) {
				filtered = append(filtered, d)
				if len(filtered) == limit {
					break
				}
			}
		}
	}
	return filtered
}

func (m *mockDecisionQuerier) CountsByPolicy(since time.Time) map[string]int {
	return m.counts
}

// mockDecisionQuerier implements DecisionQuerier for testing.

func TestService_Build_Basic(t *testing.T) {
	mockQuerier := &mockDecisionQuerier{
		decisions: []audit.PolicyDecision{
			{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW"},
			{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "DENY"},
		},
		counts: map[string]int{"pol-1": 5, "pol-2": 3},
	}
	cache := evaluation.NewPolicyCache(evaluation.CacheOptions{Capacity: 100})
	// Add policies to cache
	cache.Upsert(v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "pol-1", UID: "pol-1"},
		Spec: v1alpha1.SecurityPolicySpec{
			DecisionMode: v1alpha1.DecisionModeEnforce,
		},
		Status: v1alpha1.SecurityPolicyStatus{Phase: v1alpha1.PolicyPhaseActive},
	})
	cache.Upsert(v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "pol-2", UID: "pol-2"},
		Spec: v1alpha1.SecurityPolicySpec{
			DecisionMode: v1alpha1.DecisionModeWarn,
		},
		Status: v1alpha1.SecurityPolicyStatus{Phase: v1alpha1.PolicyPhaseActive},
	})

	svc := NewService(StatusOptions{
		Cache:     cache,
		Decisions: mockQuerier,
		Clock:     ports.RealClock{},
	})

	resp, err := svc.Build("tenant-a", "cluster-1", time.Time{}, 100)
	require.NoError(t, err)

	assert.Equal(t, "Ready", resp.PolicyStatus)
	assert.Len(t, resp.Policies, 2)
	assert.Len(t, resp.PolicyDecisions, 2)
	assert.Equal(t, 5, resp.Policies[0].VerdictsToday)
	assert.Equal(t, 3, resp.Policies[1].VerdictsToday)
}

func TestService_Build_LimitClamping(t *testing.T) {
	svc := NewService(StatusOptions{})
	_, err := svc.Build("", "", time.Time{}, 0)
	require.NoError(t, err) // 0 becomes DefaultLimit

	_, err = svc.Build("", "", time.Time{}, MaxLimit)
	require.NoError(t, err)

	_, err = svc.Build("", "", time.Time{}, MaxLimit+1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "limit must be between")

	_, err = svc.Build("", "", time.Time{}, -1)
	require.Error(t, err)
}

func TestService_Build_PolicyStatusFn(t *testing.T) {
	svc := NewService(StatusOptions{
		PolicyStatusFn: func() string { return "Degraded" },
	})
	resp, err := svc.Build("", "", time.Time{}, 100)
	require.NoError(t, err)
	assert.Equal(t, "Degraded", resp.PolicyStatus)
}

func TestService_Build_Conditions(t *testing.T) {
	conds := []v1alpha1.OperatorCondition{
		{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Test", Message: "OK"},
	}
	svc := NewService(StatusOptions{
		Conditions: func() []v1alpha1.OperatorCondition { return conds },
	})
	resp, err := svc.Build("", "", time.Time{}, 100)
	require.NoError(t, err)
	assert.Len(t, resp.Conditions, 1)
	assert.Equal(t, "Test", resp.Conditions[0].Reason)
}

func TestService_Build_FiltersDecisions(t *testing.T) {
	now := time.Now().UTC()
	mockQuerier := &mockDecisionQuerier{
		decisions: []audit.PolicyDecision{
			{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW", Timestamp: now},
			{TenantID: "tenant-b", ClusterID: "cluster-1", Decision: "DENY", Timestamp: now},
		},
	}

	svc := NewService(StatusOptions{Decisions: mockQuerier})
	resp, err := svc.Build("tenant-a", "cluster-1", time.Time{}, 100)
	require.NoError(t, err)
	// Should only return decisions for tenant-a
	assert.Len(t, resp.PolicyDecisions, 1)
	assert.Equal(t, "tenant-a", resp.PolicyDecisions[0].TenantID)
}

func TestService_Handle_GetOnly(t *testing.T) {
	svc := NewService(StatusOptions{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/security/policy-status", nil)
	w := httptest.NewRecorder()
	svc.Handle(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestService_Handle_ValidRequest(t *testing.T) {
	svc := NewService(StatusOptions{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security/policy-status?tenantId=tenant-a&clusterId=cluster-1&limit=50", nil)
	w := httptest.NewRecorder()
	svc.Handle(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	var resp Response
	err := json.NewDecoder(w.Body).Decode(&resp)
	require.NoError(t, err)
	assert.Equal(t, "Ready", resp.PolicyStatus)
}

func TestService_Handle_InvalidSince(t *testing.T) {
	svc := NewService(StatusOptions{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security/policy-status?since=invalid", nil)
	w := httptest.NewRecorder()
	svc.Handle(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestService_Handle_InvalidLimit(t *testing.T) {
	svc := NewService(StatusOptions{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security/policy-status?limit=0", nil)
	w := httptest.NewRecorder()
	svc.Handle(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/security/policy-status?limit=2000", nil)
	w = httptest.NewRecorder()
	svc.Handle(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestService_Handle_InvalidLimitNonNumeric(t *testing.T) {
	svc := NewService(StatusOptions{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security/policy-status?limit=abc", nil)
	w := httptest.NewRecorder()
	svc.Handle(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestWriteError(t *testing.T) {
	w := httptest.NewRecorder()
	WriteError(w, http.StatusBadRequest, "test_code", "test message", "req-123", map[string]interface{}{"detail": "value"})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	var errBody ErrorBody
	err := json.NewDecoder(w.Body).Decode(&errBody)
	require.NoError(t, err)
	assert.Equal(t, "test_code", errBody.Code)
	assert.Equal(t, "test message", errBody.Message)
	assert.Equal(t, "req-123", errBody.RequestID)
	assert.Equal(t, "value", errBody.Details["detail"])
}
