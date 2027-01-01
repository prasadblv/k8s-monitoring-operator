package tenancy

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func gatherNames(t *testing.T, reg *prometheus.Registry) map[string]*dto.MetricFamily {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	out := make(map[string]*dto.MetricFamily, len(families))
	for _, f := range families {
		out[f.GetName()] = f
	}
	return out
}

func TestMetricsRegistrationAndExposition(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	m.recordReconcile("tenancy-tenant", nil, 0.05)
	m.recordReconcile("tenancy-tenant", errForMetricsTest, 0.1)
	m.observeReconcile("tenancy-namespacemapping", 0.02)
	m.TenantTotal.WithLabelValues("Active").Set(2)
	m.TenantTotal.WithLabelValues("Suspended").Set(1)
	m.NamespaceMappingsTotal.WithLabelValues("owned", "Active").Set(3)
	m.NamespaceMappingsTotal.WithLabelValues("mapped", "Conflict").Set(1)
	m.incConflict("tenant")
	m.incConflict("namespacemapping")
	m.incRBACSync("success")
	m.incRBACSync("error")
	m.incQuotaStatus("Exceeded")
	m.incRateLimitStatus("Throttled")
	m.incDeletionStatus("Completed")
	m.setIndexSize(7)
	m.incScopeRequest("success", "/api/v1/tenancy/status", 0.01)
	m.incScopeRequest("forbidden", "/api/v1/tenancy/tenants/{tenantId}/scope", 0.02)
	m.incScopeRateLimited()
	m.incEbpfValidationFailure()

	families := gatherNames(t, reg)
	for _, name := range []string{
		MetricReconcileTotal, MetricReconcileDuration, MetricTenantTotal,
		MetricNamespaceMappingsTotal, MetricConflictsTotal, MetricRBACSyncTotal,
		MetricQuotaStatusTotal, MetricRateLimitStatusTotal, MetricDeletionRequestsTotal,
		MetricIndexSize, MetricScopeAPIRequestsTotal, MetricScopeAPIRequestDuration,
		MetricScopeAPIRateLimitedTotal, MetricEbpfPolicyValidationFailures,
	} {
		if _, ok := families[name]; !ok {
			t.Errorf("metric %q not exposed", name)
		}
	}
	// Label values carry the required dimensions.
	assertLabelSample(t, families[MetricReconcileTotal], map[string]string{"result": "success"}, 1)
	assertLabelSample(t, families[MetricReconcileTotal], map[string]string{"result": "error"}, 1)
	assertLabelSample(t, families[MetricTenantTotal], map[string]string{"phase": "Active"}, 2)
	assertLabelSample(t, families[MetricNamespaceMappingsTotal], map[string]string{"type": "owned", "status": "Active"}, 3)
	assertLabelSample(t, families[MetricConflictsTotal], map[string]string{"kind": "tenant"}, 1)
	assertLabelSample(t, families[MetricConflictsTotal], map[string]string{"kind": "namespacemapping"}, 1)
	assertLabelSample(t, families[MetricRBACSyncTotal], map[string]string{"result": "error"}, 1)
	assertLabelSample(t, families[MetricQuotaStatusTotal], map[string]string{"status": "Exceeded"}, 1)
	assertLabelSample(t, families[MetricRateLimitStatusTotal], map[string]string{"status": "Throttled"}, 1)
	assertLabelSample(t, families[MetricDeletionRequestsTotal], map[string]string{"status": "Completed"}, 1)
	assertLabelSample(t, families[MetricScopeAPIRequestsTotal], map[string]string{"result": "success"}, 1)
	assertLabelSample(t, families[MetricScopeAPIRequestDuration], map[string]string{"path": "/api/v1/tenancy/status"}, 1)
	if got := families[MetricIndexSize].GetMetric()[0].GetGauge().GetValue(); got != 7 {
		t.Fatalf("index size gauge = %v, want 7", got)
	}
	if got := families[MetricScopeAPIRateLimitedTotal].GetMetric()[0].GetCounter().GetValue(); got != 1 {
		t.Fatalf("rate limited counter = %v, want 1", got)
	}
	if got := families[MetricEbpfPolicyValidationFailures].GetMetric()[0].GetCounter().GetValue(); got != 1 {
		t.Fatalf("ebpf failure counter = %v, want 1", got)
	}
}

func assertLabelSample(t *testing.T, family *dto.MetricFamily, labels map[string]string, want float64) {
	t.Helper()
	if family == nil {
		t.Fatalf("missing metric family for labels %v", labels)
	}
	for _, metric := range family.GetMetric() {
		matched := true
		got := map[string]string{}
		for _, lp := range metric.GetLabel() {
			got[lp.GetName()] = lp.GetValue()
		}
		for k, v := range labels {
			if got[k] != v {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		var value float64
		if metric.GetCounter() != nil {
			value = metric.GetCounter().GetValue()
		} else if metric.GetGauge() != nil {
			value = metric.GetGauge().GetValue()
		} else if metric.GetHistogram() != nil {
			value = float64(metric.GetHistogram().GetSampleCount())
		}
		if value != want {
			t.Fatalf("metric %s labels %v = %v, want %v", family.GetName(), labels, value, want)
		}
		return
	}
	t.Fatalf("no sample for metric %s with labels %v", family.GetName(), labels)
}

func TestMetricsNilSafetyAndDuplicateRegistration(t *testing.T) {
	// Nil metrics receiver helpers must be no-ops (no panic).
	var nilM *Metrics
	nilM.recordReconcile("c", nil, 0)
	nilM.observeReconcile("c", 0)
	nilM.incConflict("kind")
	nilM.incRBACSync("success")
	nilM.incQuotaStatus("Enforced")
	nilM.incRateLimitStatus("Enforced")
	nilM.incDeletionStatus("Requested")
	nilM.setIndexSize(1)
	nilM.incScopeRequest("success", "/p", 0)
	nilM.incScopeRateLimited()
	nilM.incEbpfValidationFailure()

	// NewMetrics(nil) still returns usable collectors.
	unregistered := NewMetrics(nil)
	if unregistered.ReconcileTotal == nil || unregistered.ScopeAPIRateLimitedTotal == nil {
		t.Fatal("NewMetrics(nil) must return collectors")
	}
	unregistered.incScopeRateLimited()
	unregistered.incConflict("x")

	// Registering the same metric names twice on one registry must not panic.
	reg := prometheus.NewRegistry()
	first := NewMetrics(reg)
	first.incConflict("first")
	second := NewMetrics(reg)
	if first == nil || second == nil {
		t.Fatal("duplicate registration must be tolerated")
	}
	second.incConflict("second")
	families := gatherNames(t, reg)
	if _, ok := families[MetricConflictsTotal]; !ok {
		t.Fatal("metrics must remain registered after duplicate attempt")
	}
	assertLabelSample(t, families[MetricConflictsTotal], map[string]string{"kind": "first"}, 1)
	// Empty-label counters map to label-free invocation after first use.
	if !strings.Contains(MetricConflictsTotal, "tenancy_") {
		t.Fatalf("unexpected metric name %q", MetricConflictsTotal)
	}
	// DefaultMetrics returns a stable process-wide instance.
	d1 := DefaultMetrics()
	d2 := DefaultMetrics()
	if d1 == nil || d1 != d2 {
		t.Fatalf("DefaultMetrics must return the same instance: %p vs %p", d1, d2)
	}
	if DefaultMetrics() == nil {
		t.Fatal("DefaultMetrics must be non-nil")
	}
}

var errForMetricsTest = errMetricsTest{}

type errMetricsTest struct{}

func (errMetricsTest) Error() string { return "test error" }
